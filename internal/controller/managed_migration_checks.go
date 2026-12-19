package controller

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"net/netip"

	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// Only the controller operator can provision probe targets and expected results.
// Never take marker paths, hashes or claims of success from the move request.
type moveChecks struct {
	Dashboard  string      `json:"dashboard"`
	Routes     []moveRoute `json:"routes"`
	DenySHA256 string      `json:"crowdSecDenySHA256,omitempty"`
}

type moveRoute struct {
	Hostname string `json:"hostname"`
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Peer     string `json:"newtPeerSHA256,omitempty"`
}

func parseMoveChecks(raw string, d *state.RehearsalDraft) (moveChecks, bool) {
	var checks moveChecks
	ip, err := netip.ParseAddr(d.Selection.DestinationIPv4)
	if err != nil || d.RecoveryReference == nil || len(raw) > migration.MaxRouteRosterBytes ||
		jsonv2.Unmarshal([]byte(raw), &checks, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(checks.Routes) == 0 || len(checks.Routes) > 8 {
		return checks, false
	}
	switch d.RecoveryReference.Profile {
	case rescueproof.Profile:
		if !isRetentionDigest(checks.DenySHA256) {
			return checks, false
		}
	case rescueproof.ProfileWithoutCrowdSec:
		if checks.DenySHA256 != "" {
			return checks, false
		}
	default:
		return checks, false
	}
	covered := map[string]bool{}
	for _, record := range d.Records {
		covered[record.Name] = record.Name == checks.Dashboard
	}
	if !covered[checks.Dashboard] {
		return checks, false
	}
	seen := map[[2]string]bool{}
	newt := false
	for _, r := range checks.Routes {
		key := [2]string{r.Hostname, r.Path}
		check := migration.StagedHTTPSCheck{Hostname: r.Hostname, Path: r.Path, SHA256: r.SHA256, Endpoint: netip.AddrPortFrom(ip, 443)}
		if _, ok := covered[r.Hostname]; !ok || r.Hostname == checks.Dashboard || !check.Valid() || seen[key] {
			return checks, false
		}
		seen[key], covered[r.Hostname] = true, true
		if r.Peer != "" {
			if !isRetentionDigest(r.Peer) {
				return checks, false
			}
			newt = true
		}
	}
	for _, ok := range covered {
		if !ok {
			return checks, false
		}
	}
	return checks, newt
}

// A healthy dashboard cannot substitute for a connected, enrolled WireGuard
// peer. Check against each host's own clock and the actual Compose services.
const checkPeers = `cd /opt/pangolin
python3 -I -c '
import hashlib,json,subprocess,sys,time
def compose(*args):
    return subprocess.check_output(["docker","compose",*args], text=True, timeout=12)
checks=json.load(sys.stdin)
services=json.loads(compose("config","--format","json"))["services"]
running=set(compose("ps","--status","running","--services").splitlines())
if set(services)!=running: sys.exit(1)
guards=[k for k,v in services.items() if k=="crowdsec" or "crowdsecurity/crowdsec" in v.get("image","")]
if guards != (["crowdsec"] if checks.get("crowdSecDenySHA256") else []): sys.exit(1)
rows=compose("exec","-T","gerbil","wg","show","wg0","latest-handshakes")
now=int(time.time())
peers={hashlib.sha256(k.encode()).hexdigest() for k,t in (line.split() for line in rows.splitlines()) if 0 <= now-int(t) <= 180}
for r in checks["routes"]:
    if r.get("newtPeerSHA256") and r["newtPeerSHA256"] not in peers: sys.exit(1)
'`

// The old VPS is a separately provisioned denied client. Pin the destination
// address while retaining the original Host and SNI. Do not follow redirects.
const checkDenial = `python3 -I -c '
import hashlib,http.client,json,socket,ssl,sys
ip,source,checks=json.load(sys.stdin)
for r in checks["routes"]:
    host=r["hostname"]
    with socket.create_connection((ip,443),timeout=6,source_address=(source,0)) as sock:
        with ssl.create_default_context().wrap_socket(sock,server_hostname=host) as tls:
            tls.sendall(("GET "+r["path"]+" HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n").encode("ascii"))
            res=http.client.HTTPResponse(tls)
            res.begin()
            body=res.read(262145)
            if res.status!=403 or not 0<len(body)<=262144 or hashlib.sha256(body).hexdigest()!=checks["crowdSecDenySHA256"]: sys.exit(1)
'`

func (p movePlan) verify(ctx context.Context, ip string, host moveHost) bool {
	c := p.checks
	if p.marker == nil || len(c.Routes) == 0 {
		return false
	}
	for _, r := range c.Routes {
		check := migration.StagedHTTPSCheck{Hostname: r.Hostname, Path: r.Path, SHA256: r.SHA256, Endpoint: netip.AddrPortFrom(netip.MustParseAddr(ip), 443)}
		if p.marker(ctx, check) != nil {
			return false
		}
	}
	data, err := json.Marshal(c)
	return err == nil && host.run(checkPeers, bytes.NewReader(data), nil) == nil
}

func (c moveChecks) verifyDenial(src moveHost, source, destination string) bool {
	if c.DenySHA256 == "" {
		return true
	}
	data, err := json.Marshal([]any{destination, source, c})
	return err == nil && src.run(checkDenial, bytes.NewReader(data), nil) == nil
}

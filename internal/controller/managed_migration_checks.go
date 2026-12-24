package controller

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"net/netip"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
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
const checkPeers = hostops.CheckPeers

// The old VPS is a separately provisioned denied client. Pin the destination
// address while retaining the original Host and SNI. Do not follow redirects.
const checkDenial = hostops.CheckDenial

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

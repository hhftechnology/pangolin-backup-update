package backup

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const PangolinRescueImage = "docker.io/fosrl/pangolin:1.28.3@sha256:4c584321065bf8b3be177a30592f91e28e088c50ea5b2e3649438c463a13edc3"
const TraefikRescueImage = "docker.io/library/traefik:3.8.2@sha256:941d9c397e4e3a22376d0c7d188c441375f42ff6314330a67ab9ea5a21c32968"

const rescueCertPath = "config/tls/server.pem"
const rescueKeyPath = "config/tls/server.key"
const rescueTLSLimit = 64 << 10

var rescueServerSecret = regexp.MustCompile(`^[A-Za-z0-9_+/=-]{16,256}$`)
var rescueHostnameLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type HTTPSRescueProfile struct {
	Origin            string
	BaseDomain        string
	LeafSHA256        string
	ServerSecret      string
	Roots             *x509.CertPool
	Relay             *RescueRelay
	FixtureMarker     string
	CrowdSec          bool
	Enforcement       bool
	RequireNoCrowdSec bool
}

// PrepareHTTPSRescue builds only an isolated rehearsal project. It never uses
// archived Compose, service configuration, scripts, mounts, or image choices.
// The operator supplies the unchanged origin and an independent leaf pin.
func PrepareHTTPSRescue(ctx context.Context, source io.Reader, dest string, profile HTTPSRescueProfile, identity, digest string) (resultErr error) {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return errors.New("HTTPS rehearsal preparation requires a non-root Linux operator")
	}
	hostname, err := validateHTTPSRescueProfile(profile)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest {
		return errors.New("HTTPS rehearsal destination must be an absolute normalized path")
	}
	parent, err := canonicalDirectory(filepath.Dir(dest), true)
	if err != nil {
		return errors.New("HTTPS rehearsal destination parent must be private and symlink-free")
	}
	if err := requireAbsent(dest); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".pabu-https-")
	if err != nil {
		return fmt.Errorf("create HTTPS rehearsal workspace: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(work)) }()
	extracted := filepath.Join(work, "checked")
	manifest, err := PreparePangolinRescue(ctx, source, extracted, Limits{MaxBytes: 128 << 20, MaxFiles: 1000}, identity, digest)
	if err != nil {
		return err
	}
	if profile.RequireNoCrowdSec {
		if err := validateNoCrowdSecArchive(profile, manifest); err != nil {
			return err
		}
	}
	cert, key, err := readRescuePair(extracted, manifest)
	if err != nil {
		return err
	}
	if err := verifyRescuePair(hostname, profile, cert, key); err != nil {
		return err
	}
	var relayKey []byte
	if profile.Relay != nil {
		relayKey, err = readVerifiedRelayKey(extracted, manifest, *profile.Relay)
		if err != nil {
			return err
		}
	}
	project := filepath.Join(work, "project")
	if err := writeHTTPSProject(project, extracted, hostname, profile, cert, key, relayKey); err != nil {
		return err
	}
	if profile.CrowdSec {
		if err := stageCrowdSecDB(ctx, extracted, project, manifest); err != nil {
			return err
		}
	}
	if profile.Enforcement {
		if err := stageGuardConfig(project, hostname); err != nil {
			return fmt.Errorf("stage the fixed guard rehearsal configuration: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = publishSyncedTree(project, dest)
	return err
}

func validateHTTPSRescueProfile(profile HTTPSRescueProfile) (string, error) {
	bad := errors.New("expected an unchanged HTTPS origin, its exact base domain, and a lowercase leaf SHA-256")
	if !rescueServerSecret.MatchString(profile.ServerSecret) {
		return "", errors.New("the rehearsal requires the original Pangolin server secret in the supported printable format")
	}
	if len(profile.Origin) > 269 || !validRescueDNSName(profile.BaseDomain) {
		return "", bad
	}
	origin, err := url.Parse(profile.Origin)
	if err != nil || origin.Scheme != "https" || profile.Origin != "https://"+origin.Host ||
		!validRescueDNSName(origin.Hostname()) || !strings.HasSuffix(origin.Hostname(), "."+profile.BaseDomain) {
		return "", bad
	}
	if port := origin.Port(); origin.Host != origin.Hostname() {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
			return "", bad
		}
	}
	pin, err := hex.DecodeString(profile.LeafSHA256)
	if err != nil || len(pin) != sha256.Size || hex.EncodeToString(pin) != profile.LeafSHA256 {
		return "", bad
	}
	if profile.Relay != nil {
		if !validRescueDNSName(profile.Relay.Hostname) || profile.Relay.Hostname == origin.Hostname() {
			return "", errors.New("relay rehearsal requires a separate unchanged relay hostname")
		}
		if _, err := decodeWireGuardKey(profile.Relay.PublicKey); err != nil {
			return "", errors.New("relay rehearsal requires the original relay public key")
		}
	}
	if profile.Enforcement && (!profile.CrowdSec || profile.FixtureMarker == "") {
		return "", errors.New("HTTP enforcement rehearsal requires both CrowdSec and the isolated Newt fixture")
	}
	if profile.FixtureMarker != "" && (!rescueMarkerPattern.MatchString(profile.FixtureMarker) ||
		profile.Relay == nil || profile.Roots == nil) {
		return "", errors.New("the Newt marker rehearsal requires a trusted CA and the original relay")
	}
	return origin.Hostname(), nil
}

// rescuePrivatePort is the isolated rehearsal listener. Every verifier
// client reaches it with an explicit connection override, never through
// DNS or a published port.
const rescuePrivatePort = "8443"

// RescueOriginPort is the external port of an HTTPS origin: its explicit
// port, or 443 when it names none. The rehearsal keeps that origin, its
// hostname, SNI and port unchanged: Newt, which dials the origin itself,
// reaches the isolated edge on this port inside the internal network.
func RescueOriginPort(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || u.Port() == "" {
		return "443"
	}
	return u.Port()
}

// originEntryPoint returns the extra Traefik listener the rehearsal edge
// needs for an origin whose external port is not the private one, and
// whether that port is below 1024.
func originEntryPoint(origin string) (port string, extra, privileged bool) {
	port = RescueOriginPort(origin)
	if port == rescuePrivatePort {
		return port, false, false
	}
	n, err := strconv.Atoi(port)
	return port, true, err == nil && n < 1024
}

func validRescueDNSName(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") || !strings.ContainsAny(name[strings.LastIndexByte(name, '.')+1:], "abcdefghijklmnopqrstuvwxyz") {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !rescueHostnameLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func readRescuePair(root string, manifest Manifest) (cert, key []byte, err error) {
	for _, entry := range manifest.Entries {
		if entry.Path != rescueCertPath && entry.Path != rescueKeyPath {
			continue
		}
		if entry.Directory || entry.Size <= 0 || entry.Size > rescueTLSLimit {
			return nil, nil, errors.New("the archived HTTPS certificate and key must be bounded files")
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(entry.Path)))
		if err != nil || int64(len(raw)) != entry.Size {
			return nil, nil, errors.New("could not read the checked HTTPS certificate or key")
		}
		if entry.Path == rescueCertPath {
			cert = raw
		} else {
			key = raw
		}
	}
	if len(cert) == 0 || len(key) == 0 {
		return nil, nil, errors.New("HTTPS rehearsal needs archived config/tls/server.pem and config/tls/server.key")
	}
	return cert, key, nil
}

func verifyRescuePair(hostname string, profile HTTPSRescueProfile, cert, key []byte) error {
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil || pair.Leaf == nil {
		return errors.New("the archived HTTPS certificate and key do not match")
	}
	sum := sha256.Sum256(pair.Leaf.Raw)
	if hex.EncodeToString(sum[:]) != profile.LeafSHA256 {
		return errors.New("the archived leaf certificate does not match the independent pin")
	}
	intermediates := x509.NewCertPool()
	for _, raw := range pair.Certificate[1:] {
		parsed, err := x509.ParseCertificate(raw)
		if err != nil {
			return errors.New("the archived HTTPS chain is not valid")
		}
		intermediates.AddCert(parsed)
	}
	if _, err := pair.Leaf.Verify(x509.VerifyOptions{
		DNSName: hostname, Roots: profile.Roots, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return errors.New("the archived certificate is not trusted for the supplied HTTPS hostname")
	}
	return nil
}

func writeHTTPSProject(root, extracted, hostname string, profile HTTPSRescueProfile, cert, key, relayKey []byte) error {
	for _, dir := range []string{"pangolin/config/db", "edge/tls"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0700); err != nil {
			return fmt.Errorf("create isolated project directory: %w", err)
		}
	}
	database := filepath.Join(root, "pangolin", filepath.FromSlash(pangolinSQLiteRelative))
	if err := os.Rename(filepath.Join(extracted, filepath.FromSlash(pangolinSQLiteRelative)), database); err != nil {
		return fmt.Errorf("stage verified rehearsal database: %w", err)
	}
	relayHost := "relay.rescue.invalid"
	if profile.Relay != nil {
		relayHost = profile.Relay.Hostname
		if err := os.Mkdir(filepath.Join(root, "gerbil"), 0700); err != nil {
			return fmt.Errorf("create private relay directory: %w", err)
		}
		if err := writeRescueFile(filepath.Join(root, "gerbil", rescueRelayKey), relayKey); err != nil {
			return fmt.Errorf("stage verified relay key: %w", err)
		}
		if err := syncDirectory(filepath.Join(root, "gerbil")); err != nil {
			return fmt.Errorf("sync the relay directory: %w", err)
		}
	}
	pangolin := fmt.Sprintf(`gerbil:
  base_endpoint: %q
app:
  dashboard_url: %q
  telemetry:
    anonymous_usage: false
domains:
  rehearsal:
    base_domain: %q
server:
  secret: %q
  cors:
    origins: [%q]
    credentials: true
flags:
  require_email_verification: false
`, relayHost, profile.Origin, profile.BaseDomain, profile.ServerSecret, profile.Origin)
	if profile.FixtureMarker != "" {
		pangolin += "  allow_raw_resources: true\n"
	}
	entryPoints := `["secure"]`
	if _, extra, _ := originEntryPoint(profile.Origin); extra {
		entryPoints = `["secure", "origin"]`
	}
	apiRule := fmt.Sprintf("Host(\x60%s\x60) && PathPrefix(\x60/api/v1\x60)", hostname)
	uiRule := fmt.Sprintf("Host(\x60%s\x60)", hostname)
	edge := fmt.Sprintf(`http:
  routers:
    api:
      rule: %q
      entryPoints: %s
      service: api
      tls: {}
    dashboard:
      rule: %q
      entryPoints: %s
      service: dashboard
      tls: {}
  services:
    api:
      loadBalancer:
        servers:
          - url: "http://pangolin:3000"
    dashboard:
      loadBalancer:
        servers:
          - url: "http://pangolin:3002"
tls:
  certificates:
    - certFile: "/rehearsal/tls/server.pem"
      keyFile: "/rehearsal/tls/server.key"
`, apiRule, entryPoints, uiRule, entryPoints)
	layout, err := httpsRescueCompose(hostname, fmt.Sprintf("%d:%d", os.Geteuid(), os.Getegid()), profile)
	if err != nil {
		return err
	}
	for name, body := range map[string][]byte{
		"compose.json": layout, "pangolin/config/config.yml": []byte(pangolin),
		"edge/dynamic.yml": []byte(edge), "edge/tls/server.pem": cert, "edge/tls/server.key": key,
	} {
		if err := writeRescueFile(filepath.Join(root, filepath.FromSlash(name)), body); err != nil {
			return fmt.Errorf("write private generated rehearsal file: %w", err)
		}
	}
	for _, dir := range []string{"pangolin/config/db", "pangolin/config", "pangolin", "edge/tls", "edge"} {
		if err := syncDirectory(filepath.Join(root, filepath.FromSlash(dir))); err != nil {
			return fmt.Errorf("sync generated rehearsal directory: %w", err)
		}
	}
	return nil
}

func writeRescueFile(name string, body []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	return errors.Join(err, f.Sync(), f.Close())
}

func httpsRescueCompose(hostname, uid string, profile HTTPSRescueProfile) ([]byte, error) {
	service := func(image, mount string, aliases []string) map[string]any {
		return map[string]any{
			"image": image, "pull_policy": "never", "user": uid,
			"logging":  map[string]string{"driver": "none"},
			"cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"},
			"volumes": []string{mount}, "networks": map[string]any{"rehearsal": map[string]any{"aliases": aliases}},
		}
	}
	app := service(PangolinRescueImage, "./pangolin/config:/app/config", []string{"pangolin"})
	app["environment"] = map[string]string{"HOME": "/tmp", "NEXT_TELEMETRY_DISABLED": "1"}
	edge := service(TraefikRescueImage, "./edge:/rehearsal:ro", []string{hostname})
	edge["command"] = []string{"--entrypoints.secure.address=:" + rescuePrivatePort, "--providers.file.filename=/rehearsal/dynamic.yml"}
	// The origin's own port inside the internal network only. A port below
	// 1024 needs the unprivileged-port sysctl, which is scoped to this
	// container's network namespace; no capability is added and no host
	// port is published.
	if port, extra, privileged := originEntryPoint(profile.Origin); extra {
		edge["command"] = append(edge["command"].([]string), "--entrypoints.origin.address=:"+port)
		if privileged {
			edge["sysctls"] = map[string]string{"net.ipv4.ip_unprivileged_port_start": port}
		}
	}
	services := map[string]any{"pangolin": app, "traefik": edge}
	if profile.Relay != nil {
		app["healthcheck"] = map[string]any{
			"test":     []string{"CMD", "curl", "-qfsS", "--max-time", "2", "--noproxy", "*", "http://127.0.0.1:3000/api/v1/"},
			"interval": "1s", "timeout": "3s", "retries": 30,
		}
		services["gerbil"] = gerbilRescueService(*profile.Relay)
	}
	networks := map[string]any{"rehearsal": map[string]bool{"internal": true}}
	if profile.FixtureMarker != "" {
		addNewtFixture(services, networks, uid, profile.Origin, profile.FixtureMarker)
	}
	if profile.CrowdSec {
		services["crowdsec"] = crowdSecRescueService()
	}
	if profile.Enforcement {
		addGuardFixture(services, networks, uid)
	}
	spec := map[string]any{"services": services, "networks": networks}
	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode generated rehearsal project: %w", err)
	}
	return append(data, '\n'), nil
}

// Only the explicitly enrolled transport profile uses this check. The
// supported CrowdSec archive layout is never silently omitted from a receipt.
func validateNoCrowdSecArchive(profile HTTPSRescueProfile, manifest Manifest) error {
	if profile.CrowdSec || profile.Enforcement {
		return errors.New("the no-CrowdSec rehearsal must not enable CrowdSec")
	}
	for _, entry := range manifest.Entries {
		for _, part := range strings.Split(strings.ToLower(entry.Path), "/") {
			if part == "crowdsec" || part == "crowdsec.db" {
				return errors.New("CrowdSec state is present; use the enrolled CrowdSec recovery profile")
			}
		}
	}
	return nil
}

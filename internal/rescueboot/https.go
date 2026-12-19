package rescueboot

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

type HTTPSReport struct {
	ArchiveSHA256      string `json:"archiveSha256"`
	LeafSHA256         string `json:"leafSha256"`
	Origin             string `json:"origin"`
	SetupComplete      bool   `json:"setupComplete"`
	AccountPresent     bool   `json:"accountPresent"`
	RelayVerified      bool   `json:"relayVerified,omitempty"`
	TunnelVerified     bool   `json:"tunnelVerified,omitempty"`
	CrowdSecVerified   bool   `json:"crowdSecDecisionsVerified,omitempty"`
	HTTPGuardVerified  bool   `json:"crowdSecHTTPVerified,omitempty"`
	HTTPGuardLifecycle bool   `json:"crowdSecLifecycleVerified,omitempty"`
	NoCrowdSecState    bool   `json:"noCrowdSecStateVerified,omitempty"`
	CanCutOver         bool   `json:"canCutOver"`
}

// RunHTTPS regenerates the pinned private profile in-process. It never runs
// an operator-supplied Compose file or publishes a host port. Account evidence
// comes from the verified database, not from a login or a browser session.
func RunHTTPS(ctx context.Context, archive io.Reader, profile backup.HTTPSRescueProfile, ca []byte, identity, digest, account string, newt *NewtFixtureCredential, crowdsec *CrowdSecFixture, bouncerArchive []byte) (_ HTTPSReport, resultErr error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Geteuid() == 0 {
		return HTTPSReport{}, errors.New("HTTPS rescue boot requires a non-root Linux amd64 operator on a disposable local Docker host")
	}
	if !digestPattern.MatchString(digest) || !digestPattern.MatchString(account) {
		return HTTPSReport{}, errors.New("trusted archive and account ID SHA-256 values are required")
	}
	profile.Roots = nil
	profile.FixtureMarker = ""
	profile.CrowdSec = crowdsec != nil
	profile.Enforcement = len(bouncerArchive) != 0
	if profile.Enforcement && (newt == nil || crowdsec == nil || crowdsec.DeniedIP != backup.RescueGuardDeniedIP ||
		crowdsec.UnlistedIP != backup.RescueGuardUnlistedIP) {
		return HTTPSReport{}, errors.New("HTTP enforcement needs the isolated Newt fixture and fixed denied and unlisted client addresses")
	}
	if crowdsec != nil && !crowdsec.valid() {
		return HTTPSReport{}, errors.New("the CrowdSec fixture needs its original bouncer key and distinct IPv4 decision checks")
	}
	if newt != nil {
		if profile.Relay == nil || len(ca) == 0 || !newt.valid() {
			return HTTPSReport{}, errors.New("the Newt rehearsal requires the original relay, trusted CA and a valid private fixture credential")
		}
		profile.FixtureMarker = strings.ToLower(rand.Text())
	}
	if len(ca) != 0 {
		profile.Roots = x509.NewCertPool()
		if len(ca) > 64<<10 || !profile.Roots.AppendCertsFromPEM(ca) {
			return HTTPSReport{}, errors.New("invalid trusted CA bundle")
		}
	}
	docker, err := findDocker()
	if err != nil {
		return HTTPSReport{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	work, err := os.MkdirTemp("/tmp", "pabu-https-boot-")
	if err != nil {
		return HTTPSReport{}, fmt.Errorf("create private boot workspace: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(work)) }()
	project := filepath.Join(work, "project")
	if err := func() error {
		prepCtx, cancelPrep := context.WithTimeout(ctx, 25*time.Second)
		defer cancelPrep()
		return backup.PrepareHTTPSRescue(prepCtx, archive, project, profile, identity, digest)
	}(); err != nil {
		return HTTPSReport{}, err
	}
	if profile.Enforcement {
		if err := stagePinnedBouncer(bouncerArchive, project); err != nil {
			return HTTPSReport{}, err
		}
	}
	database := filepath.Join(project, "pangolin", "config", "db", "db.sqlite")
	if err := checkAccount(ctx, database, account); err != nil {
		return HTTPSReport{}, err
	}
	pin, err := localCertificatePin(filepath.Join(project, "edge", "tls", "server.pem"))
	if err != nil {
		return HTTPSReport{}, err
	}
	engine := localDocker{bin: docker, conf: filepath.Join(work, "docker")}
	if err := os.Mkdir(engine.conf, 0700); err != nil {
		return HTTPSReport{}, fmt.Errorf("create private Docker CLI configuration: %w", err)
	}
	name := "pabu-https-" + strings.ToLower(rand.Text())
	compose := func(ctx context.Context, deadline time.Duration, input io.Reader, args ...string) ([]byte, error) {
		prefix := []string{"compose", "-p", name, "-f", filepath.Join(project, "compose.json"), "--env-file", "/dev/null"}
		return engine.callInput(ctx, deadline, input, append(prefix, args...)...)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 25*time.Second)
		defer stop()
		if _, err := compose(cleanup, 24*time.Second, nil, "down", "--timeout", "6"); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("could not confirm cleanup of isolated HTTPS project %s", name))
		}
	}()
	if _, err := compose(ctx, 30*time.Second, nil, "up", "-d", "--pull", "never", "--no-build"); err != nil {
		return HTTPSReport{}, errors.New("could not start the generated local HTTPS project with its pinned images")
	}
	if profile.Relay != nil {
		key, err := os.ReadFile(filepath.Join(project, "gerbil", "gerbil.key"))
		if err != nil || len(key) != 45 {
			return HTTPSReport{}, errors.New("could not read the verified local relay key")
		}
		if _, err := compose(ctx, 8*time.Second, bytes.NewReader(key), "exec", "-T", "gerbil", "sh", "-ec",
			"umask 077; cat > /run/pabu-gerbil.pending; mv /run/pabu-gerbil.pending /run/pabu-gerbil.key"); err != nil {
			return HTTPSReport{}, errors.New("could not stage the relay key in private container memory")
		}
	}
	if crowdsec != nil {
		if err := stageCrowdSec(ctx, project, compose); err != nil {
			return HTTPSReport{}, err
		}
	}
	if profile.Enforcement {
		if err := stageGuardInputs(ctx, compose, ca, crowdsec.BouncerKey); err != nil {
			return HTTPSReport{}, err
		}
	}
	const caPath = "/tmp/pabu-rehearsal-ca.pem"
	if len(ca) > 0 {
		if _, err := compose(ctx, 8*time.Second, bytes.NewReader(ca), "exec", "-T", "pangolin",
			"sh", "-ec", "umask 077; cat > "+caPath); err != nil {
			return HTTPSReport{}, errors.New("could not stage the public CA for the isolated HTTPS check")
		}
	}
	curl, err := httpsProbeArgs(profile.Origin, pin, len(ca) != 0)
	if err != nil {
		return HTTPSReport{}, err
	}
	if err := func() error {
		httpsCtx, cancelHTTPS := context.WithTimeout(ctx, 35*time.Second)
		defer cancelHTTPS()
		return waitHTTPS(httpsCtx, func(ctx context.Context, path string) ([]byte, error) {
			return compose(ctx, 8*time.Second, nil, append(append([]string(nil), curl...), profile.Origin+path)...)
		})
	}(); err != nil {
		return HTTPSReport{}, err
	}
	if profile.Relay != nil {
		relayCtx, cancelRelay := context.WithTimeout(ctx, 25*time.Second)
		err := waitRelay(relayCtx, profile.Relay.PublicKey, func(ctx context.Context, field string) ([]byte, error) {
			return compose(ctx, 8*time.Second, nil, "exec", "-T", "gerbil", "wg", "show", "wg0", field)
		})
		cancelRelay()
		if err != nil {
			return HTTPSReport{}, err
		}
	}
	if crowdsec != nil {
		csCtx, cancelCS := context.WithTimeout(ctx, 25*time.Second)
		err := verifyCrowdSec(csCtx, *crowdsec, compose)
		cancelCS()
		if err != nil {
			return HTTPSReport{}, err
		}
	}
	if newt != nil {
		var whileConnected func(context.Context) error
		if profile.Enforcement {
			whileConnected = func(ctx context.Context) error {
				return verifyGuard(ctx, compose, profile.Origin, pin, profile.FixtureMarker)
			}
		}
		newtCtx, cancelNewt := context.WithTimeout(ctx, 35*time.Second)
		err := rehearseNewt(newtCtx, compose, *newt, ca, profile.FixtureMarker, whileConnected)
		cancelNewt()
		if err != nil {
			return HTTPSReport{}, err
		}
	}
	if _, err := compose(ctx, 20*time.Second, nil, "stop", "--timeout", "6"); err != nil {
		return HTTPSReport{}, errors.New("could not stop the isolated HTTPS project for its database check")
	}
	if err := checkAccount(ctx, database, account); err != nil {
		return HTTPSReport{}, err
	}
	return HTTPSReport{
		ArchiveSHA256: digest, LeafSHA256: profile.LeafSHA256, Origin: profile.Origin, SetupComplete: true, AccountPresent: true, RelayVerified: profile.Relay != nil, TunnelVerified: newt != nil, CrowdSecVerified: crowdsec != nil, HTTPGuardVerified: profile.Enforcement, HTTPGuardLifecycle: profile.Enforcement, NoCrowdSecState: profile.RequireNoCrowdSec,
	}, nil
}

// findDocker locates the trusted Docker CLI. Tests replace it with a fake.
var findDocker = rescueDocker

func rescueDocker() (string, error) {
	socket, err := os.Lstat("/var/run/docker.sock")
	if err != nil || socket.Mode()&os.ModeSocket == 0 {
		return "", errors.New("the explicit local Docker socket is not available")
	}
	for _, path := range []string{"/usr/bin/docker", "/usr/local/bin/docker"} {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0100 != 0 {
			return path, nil
		}
	}
	return "", errors.New("a trusted system Docker CLI was not found")
}

func localCertificatePin(name string) (string, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return "", errors.New("could not read the verified certificate")
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("could not decode the verified certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", errors.New("could not parse the verified certificate")
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256//" + base64.StdEncoding.EncodeToString(sum[:]), nil
}

func httpsProbeArgs(origin, pin string, customCA bool) ([]string, error) {
	uri, err := url.Parse(origin)
	if err != nil || uri.Hostname() == "" {
		return nil, errors.New("could not use the verified HTTPS origin")
	}
	port := uri.Port()
	if port == "" {
		port = "443"
	}
	host := uri.Hostname()
	dial := host + ":" + port + ":" + host + ":8443"
	args := []string{"exec", "-T", "pangolin", "curl", "-qfsS", "--max-time", "4", "--noproxy", "*",
		"--max-filesize", "16384", "--pinnedpubkey", pin, "--connect-to", dial, "-H", "Origin: " + origin}
	if customCA {
		args = append(args, "--cacert", "/tmp/pabu-rehearsal-ca.pem")
	}
	return args, nil
}

func waitHTTPS(ctx context.Context, request func(context.Context, string) ([]byte, error)) error {
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		health, err := request(ctx, "/api/v1/")
		var h struct{ Message string }
		if err == nil && json.Unmarshal(health, &h) == nil && h.Message == "Healthy" {
			setup, err := request(ctx, "/api/v1/auth/initial-setup-complete")
			var state struct {
				Success bool
				Data    struct{ Complete bool }
			}
			if err == nil && json.Unmarshal(setup, &state) == nil && state.Success && state.Data.Complete {
				return nil
			}
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return errors.New("the generated HTTPS project did not report healthy and setup complete with the expected TLS identity")
}

func waitRelay(ctx context.Context, expected string, observe func(context.Context, string) ([]byte, error)) error {
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		key, err := observe(ctx, "public-key")
		identity := strings.TrimSpace(string(key))
		// WireGuard reports "(none)" while an interface exists but no
		// key is installed. A different observed identity still fails.
		if err == nil && identity != "" && identity != "(none)" {
			if identity != expected {
				return errors.New("the running relay does not match the original WireGuard public key")
			}
			port, err := observe(ctx, "listen-port")
			if err == nil && strings.TrimSpace(string(port)) == "51820" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return errors.New("the isolated relay did not become ready with the original WireGuard identity")
}

//go:build linux

package backup

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

// rescueArchive is an encrypted backup holding a Pangolin database, a
// matching HTTPS pair, and whatever extra files a test adds.
type rescueArchive struct {
	profile  HTTPSRescueProfile
	parent   string
	identity string
	sealed   []byte
	digest   string
	relayPub string
}

func (a rescueArchive) prepare(t *testing.T, target string, profile HTTPSRescueProfile) error {
	t.Helper()
	return PrepareHTTPSRescue(t.Context(), bytes.NewReader(a.sealed), target, profile, a.identity, a.digest)
}

func rescueWireGuardPair(t *testing.T) (private, public string) {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(key.Bytes()), base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
}

func standaloneSQLite(t *testing.T, name string) []byte {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteSnapshotURI(name, "rwc"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE decisions (value TEXT); INSERT INTO decisions VALUES ('ban')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// newRescueArchive builds the archive. omit names archived files to leave out;
// extra adds files (nil body means "an empty directory").
func newRescueArchive(t *testing.T, extra map[string][]byte, omit ...string) rescueArchive {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rehearsal preparation refuses root")
	}
	source, _ := fixturePangolinSQLite(t)
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(parent, "stage")
	if err := StagePangolinSQLite(t.Context(), source, stage); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(7), DNSNames: []string{"pangolin.fixture.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	profile := HTTPSRescueProfile{
		Origin: "https://pangolin.fixture.test:8443", BaseDomain: "fixture.test",
		ServerSecret: strings.Repeat("B", 32), LeafSHA256: hex.EncodeToString(sum[:]),
		Roots: x509.NewCertPool(),
	}
	profile.Roots.AddCert(leaf)
	relayPrivate, relayPublic := rescueWireGuardPair(t)
	files := map[string][]byte{
		rescueCertPath:      pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		rescueKeyPath:       pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		rescueRelayKey:      []byte(relayPrivate + "\n"),
		"compose.yaml":      []byte("services: {}\n"),
		"config/config.yml": []byte("app: {}\n"),
	}
	for name, body := range extra {
		files[name] = body
	}
	for _, name := range omit {
		delete(files, name)
	}
	for name, body := range files {
		path := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if body == nil {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var sealed bytes.Buffer
	if _, err := CreateEncrypted(&sealed, stage, DefaultLimits(), identity.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(sealed.Bytes())
	return rescueArchive{
		profile: profile, parent: parent, identity: identity.String(),
		sealed: sealed.Bytes(), digest: hex.EncodeToString(digest[:]), relayPub: relayPublic,
	}
}

func TestHTTPSRescueStagesRelayCrowdSecAndGuard(t *testing.T) {
	db := standaloneSQLite(t, filepath.Join(t.TempDir(), "crowdsec.db"))
	archive := newRescueArchive(t, map[string][]byte{archivedCrowdSecDB: db})
	profile := archive.profile
	profile.Relay = &RescueRelay{Hostname: "relay.fixture.test", PublicKey: archive.relayPub}
	profile.CrowdSec = true
	profile.Enforcement = true
	profile.FixtureMarker = strings.Repeat("a", 26)
	target := filepath.Join(archive.parent, "prepared")
	if err := archive.prepare(t, target, profile); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(target, "compose.json"))
	if err != nil {
		t.Fatal(err)
	}
	var layout struct{ Services map[string]map[string]any }
	if err := json.Unmarshal(body, &layout); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pangolin", "traefik", "gerbil", "crowdsec"} {
		if layout.Services[name] == nil {
			t.Errorf("generated project has no %s service: %s", name, body)
		}
	}
	if layout.Services["crowdsec"]["image"] != CrowdSecRescueImage {
		t.Fatalf("CrowdSec service used another image: %v", layout.Services["crowdsec"]["image"])
	}
	staged, err := os.ReadFile(filepath.Join(target, CrowdSecRescueDB))
	if err != nil || !bytes.Equal(staged, db) {
		t.Fatalf("verified CrowdSec database was not staged: %v", err)
	}
	key, err := os.ReadFile(filepath.Join(target, "gerbil", rescueRelayKey))
	if err != nil || len(key) < 44 {
		t.Fatalf("relay key was not staged: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(target, "pangolin/config/config.yml"))
	if err != nil || !bytes.Contains(config, []byte("relay.fixture.test")) || !bytes.Contains(config, []byte("allow_raw_resources: true")) {
		t.Fatalf("generated config ignored the relay and fixture: %s", config)
	}
}

func TestHTTPSRescueRefusesBadCrowdSecState(t *testing.T) {
	db := standaloneSQLite(t, filepath.Join(t.TempDir(), "crowdsec.db"))
	for name, extra := range map[string]map[string][]byte{
		"missing":    nil,
		"tiny":       {archivedCrowdSecDB: []byte("too small")},
		"with WAL":   {archivedCrowdSecDB: db, archivedCrowdSecDB + "-wal": []byte("pending pages")},
		"not SQLite": {archivedCrowdSecDB: bytes.Repeat([]byte("x"), 4096)},
	} {
		t.Run(name, func(t *testing.T) {
			archive := newRescueArchive(t, extra)
			profile := archive.profile
			profile.CrowdSec = true
			target := filepath.Join(archive.parent, "prepared")
			if err := archive.prepare(t, target, profile); err == nil || !os.IsNotExist(statError(target)) {
				t.Fatalf("prepared a CrowdSec rehearsal from bad state: %v", err)
			}
		})
	}
}

func TestHTTPSRescueNoCrowdSecProfileRefusesProtectionState(t *testing.T) {
	db := standaloneSQLite(t, filepath.Join(t.TempDir(), "crowdsec.db"))
	archive := newRescueArchive(t, map[string][]byte{archivedCrowdSecDB: db})
	profile := archive.profile
	profile.RequireNoCrowdSec = true
	if err := archive.prepare(t, filepath.Join(archive.parent, "prepared"), profile); err == nil ||
		!strings.Contains(err.Error(), "CrowdSec state is present") {
		t.Fatalf("no-CrowdSec rehearsal accepted CrowdSec state: %v", err)
	}
	clean := newRescueArchive(t, nil)
	profile = clean.profile
	profile.RequireNoCrowdSec = true
	if err := clean.prepare(t, filepath.Join(clean.parent, "prepared"), profile); err != nil {
		t.Fatalf("no-CrowdSec rehearsal refused a clean archive: %v", err)
	}
}

func TestHTTPSRescueRelayKeyChecks(t *testing.T) {
	archive := newRescueArchive(t, nil, rescueRelayKey)
	profile := archive.profile
	profile.Relay = &RescueRelay{Hostname: "relay.fixture.test", PublicKey: archive.relayPub}
	if err := archive.prepare(t, filepath.Join(archive.parent, "prepared"), profile); err == nil ||
		!strings.Contains(err.Error(), "gerbil.key") {
		t.Fatalf("relay rehearsal accepted an archive without a relay key: %v", err)
	}
	mismatched := newRescueArchive(t, nil)
	_, otherPublic := rescueWireGuardPair(t)
	profile = mismatched.profile
	profile.Relay = &RescueRelay{Hostname: "relay.fixture.test", PublicKey: otherPublic}
	if err := mismatched.prepare(t, filepath.Join(mismatched.parent, "prepared"), profile); err == nil ||
		!strings.Contains(err.Error(), "does not match") {
		t.Fatalf("relay rehearsal accepted a key for another relay: %v", err)
	}
}

func TestHTTPSRescueCertificateChecks(t *testing.T) {
	missing := newRescueArchive(t, nil, rescueKeyPath)
	if err := missing.prepare(t, filepath.Join(missing.parent, "prepared"), missing.profile); err == nil ||
		!strings.Contains(err.Error(), "server.key") {
		t.Fatalf("accepted an archive without a TLS key: %v", err)
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherDER, err := x509.MarshalECPrivateKey(other)
	if err != nil {
		t.Fatal(err)
	}
	wrong := newRescueArchive(t, map[string][]byte{
		rescueKeyPath: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: otherDER}),
	})
	if err := wrong.prepare(t, filepath.Join(wrong.parent, "prepared"), wrong.profile); err == nil ||
		!strings.Contains(err.Error(), "do not match") {
		t.Fatalf("accepted a certificate with another key: %v", err)
	}
	directory := newRescueArchive(t, map[string][]byte{rescueCertPath: nil})
	if err := directory.prepare(t, filepath.Join(directory.parent, "prepared"), directory.profile); err == nil ||
		!strings.Contains(err.Error(), "bounded files") {
		t.Fatalf("accepted a directory as the certificate: %v", err)
	}
}

func TestHTTPSRescueDestinationChecks(t *testing.T) {
	archive := newRescueArchive(t, nil)
	if err := archive.prepare(t, "relative/prepared", archive.profile); err == nil {
		t.Fatal("accepted a relative destination")
	}
	if err := archive.prepare(t, archive.parent+"/x/../prepared", archive.profile); err == nil {
		t.Fatal("accepted an unnormalized destination")
	}
	shared := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(shared, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0777); err != nil {
		t.Fatal(err)
	}
	if err := archive.prepare(t, filepath.Join(shared, "prepared"), archive.profile); err == nil {
		t.Fatal("accepted a world-writable destination parent")
	}
	bad := archive.profile
	bad.ServerSecret = "short"
	if err := archive.prepare(t, filepath.Join(archive.parent, "prepared"), bad); err == nil {
		t.Fatal("accepted a malformed server secret")
	}
	cancelled := archive.profile
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := PrepareHTTPSRescue(ctx, bytes.NewReader(archive.sealed), filepath.Join(archive.parent, "cancelled"), cancelled, archive.identity, archive.digest); err == nil {
		t.Fatal("prepared a project after cancellation")
	}
}

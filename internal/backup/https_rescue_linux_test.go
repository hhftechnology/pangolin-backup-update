//go:build linux

package backup

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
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

func TestHTTPSRescuePublishesOnlyGeneratedIsolatedProject(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("generated project must not run containers as root")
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
	if err := os.Mkdir(filepath.Join(stage, "config", "tls"), 0700); err != nil {
		t.Fatal(err)
	}
	profile := HTTPSRescueProfile{
		Origin: "https://pangolin.fixture.test:8443", BaseDomain: "fixture.test",
		ServerSecret: strings.Repeat("A", 32),
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"pangolin.fixture.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	profile.Roots = x509.NewCertPool()
	profile.Roots.AddCert(leaf)
	sum := sha256.Sum256(der)
	profile.LeafSHA256 = hex.EncodeToString(sum[:])
	keyBytes, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		rescueCertPath:      pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		rescueKeyPath:       pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes}),
		"compose.yaml":      []byte("services: {untrusted: {privileged: true}}"),
		"config/config.yml": []byte("untrusted config marker"),
		"config/plugin.sh":  []byte("not for execution"),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(stage, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	if _, err := CreateEncrypted(&encrypted, stage, DefaultLimits(), identity.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	sum = sha256.Sum256(encrypted.Bytes())
	digest := hex.EncodeToString(sum[:])
	run := func(p HTTPSRescueProfile, target, hash string) error {
		return PrepareHTTPSRescue(t.Context(), bytes.NewReader(encrypted.Bytes()), target, p, identity.String(), hash)
	}
	for name, bad := range map[string]HTTPSRescueProfile{
		"wrong-pin":  {Origin: profile.Origin, BaseDomain: profile.BaseDomain, LeafSHA256: strings.Repeat("0", 64), ServerSecret: profile.ServerSecret},
		"wrong-host": {Origin: "https://different.fixture.test", BaseDomain: profile.BaseDomain, LeafSHA256: profile.LeafSHA256, ServerSecret: profile.ServerSecret, Roots: profile.Roots},
		"wrong-ca":   {Origin: profile.Origin, BaseDomain: profile.BaseDomain, LeafSHA256: profile.LeafSHA256, ServerSecret: profile.ServerSecret, Roots: x509.NewCertPool()},
	} {
		target := filepath.Join(parent, name)
		if err := run(bad, target, digest); err == nil || !os.IsNotExist(statError(target)) {
			t.Fatalf("%s produced an unchecked project: %v", name, err)
		}
	}
	target := filepath.Join(parent, "prepared")
	if err := run(profile, target, strings.Repeat("0", 64)); err == nil || !os.IsNotExist(statError(target)) {
		t.Fatalf("bad archive digest published: %v", err)
	}
	if err := run(profile, target, digest); err != nil {
		t.Fatal(err)
	}
	if err := run(profile, target, digest); err == nil {
		t.Fatal("accepted existing generated project")
	}
	body, err := os.ReadFile(filepath.Join(target, "compose.json"))
	if err != nil {
		t.Fatal(err)
	}
	var layout struct {
		Services map[string]map[string]any
		Networks map[string]map[string]bool
	}
	if err := json.Unmarshal(body, &layout); err != nil {
		t.Fatal(err)
	}
	if len(layout.Services) != 2 || !layout.Networks["rehearsal"]["internal"] || layout.Services["pangolin"]["image"] != PangolinRescueImage ||
		layout.Services["traefik"]["image"] != TraefikRescueImage || bytes.Contains(body, []byte("untrusted")) {
		t.Fatalf("unexpected isolated layout: %s", body)
	}
	for _, service := range layout.Services {
		if service["ports"] != nil || service["privileged"] != nil || service["network_mode"] != nil || service["pull_policy"] != "never" {
			t.Fatal("generated service crosses isolation boundary")
		}
	}
	config, err := os.ReadFile(filepath.Join(target, "pangolin/config/config.yml"))
	if err != nil || !bytes.Contains(config, []byte(profile.Origin)) || bytes.Contains(config, []byte("untrusted")) {
		t.Fatal("generated config did not keep the enrolled origin")
	}
	if !os.IsNotExist(statError(filepath.Join(target, "pangolin/config/plugin.sh"))) {
		t.Fatal("copied an archived script into the generated project")
	}
}

func statError(path string) error {
	_, err := os.Lstat(path)
	return err
}

func TestNoCrowdSecArchiveRejectsKnownProtectionState(t *testing.T) {
	profile := HTTPSRescueProfile{RequireNoCrowdSec: true}
	if err := validateNoCrowdSecArchive(profile, Manifest{Entries: []Entry{{Path: "config/db/db.sqlite"}}}); err != nil {
		t.Fatal(err)
	}
	for _, artifact := range []string{"crowdsec/data/crowdsec.db", "config/CrowdSec/etc/config.yaml", "security/crowdsec.db"} {
		if err := validateNoCrowdSecArchive(profile, Manifest{Entries: []Entry{{Path: artifact}}}); err == nil {
			t.Errorf("known protection state ignored: %s", artifact)
		}
	}
}

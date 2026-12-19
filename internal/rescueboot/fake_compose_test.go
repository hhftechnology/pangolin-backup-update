//go:build linux

package rescueboot

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

// fakeCompose answers "docker compose" calls for the generated HTTPS
// project. mode names the step that fails: up, ca, unhealthy, stop, down or ok.
func fakeCompose(t *testing.T, mode string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	bin = filepath.Join(dir, "docker")
	script := `#!/bin/sh
shift 3
echo "$*" >> ` + log + `
mode=` + mode + `
case "$*" in
*" up -d "*) [ "$mode" = up ] && exit 1; exit 0 ;;
*" stop --timeout "*) [ "$mode" = stop ] && exit 1; exit 0 ;;
*" down --timeout "*) [ "$mode" = down ] && exit 1; exit 0 ;;
*pabu-rehearsal-ca.pem*curl*|*curl*pabu-rehearsal-ca.pem*)
  [ "$mode" = unhealthy ] && exit 1
  case "$*" in
  *initial-setup-complete*) echo '{"success":true,"data":{"complete":true}}' ;;
  *) echo '{"message":"Healthy"}' ;;
  esac
  exit 0 ;;
*"cat > /tmp/pabu-rehearsal-ca.pem"*) cat > /dev/null; [ "$mode" = ca ] && exit 1; exit 0 ;;
esac
exit 2
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

type httpsBundle struct {
	archive  []byte
	identity string
	digest   string
	account  string
	ca       []byte
	profile  backup.HTTPSRescueProfile
}

func newHTTPSBundle(t *testing.T) httpsBundle {
	t.Helper()
	return newHTTPSBundleWith(t, nil)
}

// newHTTPSBundleWith adds extra archived files, such as a relay key or a
// CrowdSec database, to the encrypted recovery bundle.
func newHTTPSBundleWith(t *testing.T, extra map[string][]byte) httpsBundle {
	t.Helper()
	root := filepath.Join(t.TempDir(), "compose")
	file := filepath.Join(root, "config", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode = DELETE; CREATE TABLE "user" (id TEXT PRIMARY KEY); INSERT INTO "user" VALUES ('admin-account')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(parent, "stage")
	if err := backup.StagePangolinSQLite(t.Context(), root, stage); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(stage, "config", "tls"), 0700); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"pangolin.fixture.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	files := map[string][]byte{
		"config/tls/server.pem": certPEM,
		"config/tls/server.key": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		"compose.yaml":          []byte("services: {}\n"),
		"config/config.yml":     []byte("app: {}\n"),
	}
	for name, body := range extra {
		files[name] = body
	}
	for name, body := range files {
		path := filepath.Join(stage, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	if _, err := backup.CreateEncrypted(&encrypted, stage, backup.DefaultLimits(), identity.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	archiveSum := sha256.Sum256(encrypted.Bytes())
	leafSum := sha256.Sum256(der)
	accountSum := sha256.Sum256([]byte("admin-account"))
	return httpsBundle{
		archive: encrypted.Bytes(), identity: identity.String(), digest: hex.EncodeToString(archiveSum[:]),
		account: hex.EncodeToString(accountSum[:]), ca: certPEM,
		profile: backup.HTTPSRescueProfile{
			Origin: "https://pangolin.fixture.test", BaseDomain: "fixture.test",
			LeafSHA256: hex.EncodeToString(leafSum[:]), ServerSecret: strings.Repeat("S", 32),
		},
	}
}

func TestRunHTTPSWithFakeCompose(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rescue refuses root")
	}
	b := newHTTPSBundle(t)
	bin, log := fakeCompose(t, "ok")
	useFakeDocker(t, bin)
	report, err := RunHTTPS(context.Background(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, b.account, nil, nil, nil)
	if err != nil || !report.SetupComplete || !report.AccountPresent || report.Origin != b.profile.Origin || report.RelayVerified {
		t.Fatalf("report %+v %v", report, err)
	}
	calls, _ := os.ReadFile(log)
	for _, want := range []string{"up -d --pull never --no-build", "--pinnedpubkey sha256//", "--connect-to pangolin.fixture.test:443:pangolin.fixture.test:8443", "stop --timeout 6", "down --timeout 6"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("missing %q in:\n%s", want, calls)
		}
	}
	for _, line := range strings.Split(string(calls), "\n") {
		if strings.Contains(line, "--publish") || strings.Contains(line, " -p 0.0.0.0") {
			t.Fatalf("published a host port: %s", line)
		}
	}
}

func TestRunHTTPSFailures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rescue refuses root")
	}
	b := newHTTPSBundle(t)
	for mode, want := range map[string]string{
		"up":   "could not start the generated",
		"ca":   "could not stage the public CA",
		"stop": "could not stop the isolated HTTPS project",
		"down": "could not confirm cleanup",
	} {
		t.Run(mode, func(t *testing.T) {
			bin, _ := fakeCompose(t, mode)
			useFakeDocker(t, bin)
			_, err := RunHTTPS(context.Background(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, b.account, nil, nil, nil)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
	bin, _ := fakeCompose(t, "ok")
	useFakeDocker(t, bin)
	if _, err := RunHTTPS(context.Background(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, strings.Repeat("c", 64), nil, nil, nil); err == nil {
		t.Fatal("unknown account accepted")
	}
	if _, err := RunHTTPS(context.Background(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, strings.Repeat("0", 64), b.account, nil, nil, nil); err == nil {
		t.Fatal("wrong archive digest accepted")
	}
}

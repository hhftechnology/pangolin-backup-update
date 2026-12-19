//go:build linux

package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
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

type cliHTTPSBundle struct {
	dir, archive, identity, secret, ca, digest, leaf string
}

func newCLIHTTPSBundle(t *testing.T) cliHTTPSBundle {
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
	if _, err := db.Exec(`PRAGMA journal_mode = DELETE; CREATE TABLE "user" (id TEXT PRIMARY KEY); INSERT INTO "user" VALUES ('admin')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, "stage")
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
	for name, body := range map[string][]byte{
		"config/tls/server.pem": certPEM,
		"config/tls/server.key": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		"compose.yaml":          []byte("services: {}\n"),
		"config/config.yml":     []byte("app: {}\n"),
	} {
		if err := os.WriteFile(filepath.Join(stage, name), body, 0600); err != nil {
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
	write := func(name string, body []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	archiveSum := sha256.Sum256(encrypted.Bytes())
	leafSum := sha256.Sum256(der)
	return cliHTTPSBundle{
		dir: dir, archive: write("bundle.age", encrypted.Bytes()), identity: write("identity", []byte(identity.String()+"\n")),
		secret: write("secret", []byte(strings.Repeat("S", 32)+"\n")), ca: write("ca.pem", certPEM),
		digest: hex.EncodeToString(archiveSum[:]), leaf: hex.EncodeToString(leafSum[:]),
	}
}

func (b cliHTTPSBundle) args(extra ...string) []string {
	return append([]string{"--source-version", "1.28.3", "--archive", b.archive, "--identity-file", b.identity,
		"--server-secret-file", b.secret, "--expected-sha256", b.digest, "--leaf-sha256", b.leaf,
		"--origin", "https://pangolin.fixture.test", "--base-domain", "fixture.test"}, extra...)
}

func TestPrepareHTTPSRescueCommand(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rehearsal preparation refuses root")
	}
	b := newCLIHTTPSBundle(t)
	dest := filepath.Join(b.dir, "project")
	var out bytes.Buffer
	if err := httpsRescueCommand(t.Context(), b.args("--destination", dest, "--ca-file", b.ca), &out, false); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if !strings.Contains(out.String(), "No services started") {
		t.Fatalf("unexpected output %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(dest, "compose.json")); err != nil {
		t.Fatal("generated project missing", err)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	notPEM := filepath.Join(b.dir, "notpem")
	if err := os.WriteFile(notPEM, []byte("nope"), 0600); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(b.dir, "shared-secret")
	if err := os.WriteFile(shared, []byte(strings.Repeat("S", 32)), 0644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"relay half":       {b.args("--destination", filepath.Join(b.dir, "a"), "--relay-hostname", "relay.fixture.test"), "specify both relay"},
		"relay on prepare": {b.args("--destination", filepath.Join(b.dir, "a"), "--relay-hostname", "relay.fixture.test", "--relay-public-key", key), "only supported by the isolated"},
		"shared secret":    {append(b.args("--destination", filepath.Join(b.dir, "a")), "--server-secret-file", shared), "server secret"},
		"bad ca":           {b.args("--destination", filepath.Join(b.dir, "a"), "--ca-file", notPEM), "no usable certificate"},
		"existing dest":    {b.args("--destination", dest), ""},
		"wrong digest":     {append(b.args("--destination", filepath.Join(b.dir, "b")), "--expected-sha256", strings.Repeat("0", 64)), ""},
	} {
		out.Reset()
		if err := httpsRescueCommand(t.Context(), c.args, &out, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

func TestRehearseHTTPSRescueArgumentChecks(t *testing.T) {
	b := newCLIHTTPSBundle(t)
	account := strings.Repeat("a", 64)
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	base := func(extra ...string) []string {
		return b.args(append([]string{"--isolated-local-docker", "--account-sha256", account}, extra...)...)
	}
	write := func(name, body string, mode os.FileMode) string {
		path := filepath.Join(b.dir, name)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	badNewt := write("newt.json", `{"id":"a","secret":"b","extra":1}`, 0600)
	badCrowdSec := write("crowdsec.json", `{"other":1}`, 0600)
	emptyBouncer := write("bouncer.tgz", "", 0600)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"stage without relay":    {base("--stage-enrollment", "e", "--stage-job", "j"), "staged-job rehearsal"},
		"receipt without inputs": {base("--receipt-challenge-file", "c"), "receipt signing requires"},
		"bad newt":               {base("--newt-fixture-file", badNewt), "Newt fixture"},
		"bad crowdsec":           {base("--crowdsec-fixture-file", badCrowdSec), "CrowdSec fixture"},
		"empty bouncer":          {base("--crowdsec-bouncer-source", emptyBouncer), "bouncer package"},
		"missing ca":             {base("--ca-file", filepath.Join(b.dir, "none")), "trusted rehearsal CA"},
		"relay pair":             {base("--relay-public-key", key), "specify both relay"},
	} {
		var out bytes.Buffer
		if err := httpsRescueCommand(t.Context(), c.args, &out, true); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

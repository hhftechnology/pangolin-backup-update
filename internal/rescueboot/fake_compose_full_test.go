//go:build linux

package rescueboot

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

const (
	fixtureDeniedIP   = "198.51.100.7"
	fixtureUnlistedIP = "198.51.100.8"
)

// fakeFullCompose answers the relay, CrowdSec and Newt steps of the HTTPS
// rehearsal as well as the base boot. The Newt route only returns the marker
// between staging the credential and stopping Newt, like the real fixture.
// fail names one step that misbehaves; "" means none.
func fakeFullCompose(t *testing.T, relayPublic, fail string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	bin = filepath.Join(dir, "docker")
	connected := filepath.Join(dir, "newt-connected")
	script := `#!/bin/sh
shift 3
file=$5
echo "$*" >> ` + log + `
fail=` + fail + `
marker=$(sed -n 's/.*"PABU_MARKER": "\([a-z2-7]*\)".*/\1/p' "$file")
case "$*" in
*" up -d "*) exit 0 ;;
*"stop --timeout 4 newt"*) rm -f ` + connected + `; [ "$fail" = newt-stop ] && exit 1; exit 0 ;;
*" stop --timeout "*|*" down --timeout "*) exit 0 ;;
*"exec -T gerbil sh -ec"*) cat > /dev/null; [ "$fail" = relay-key ] && exit 1; exit 0 ;;
*"wg show wg0 public-key"*) [ "$fail" = relay-identity ] && { echo 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE='; exit 0; }; echo '` + relayPublic + `' ;;
*"wg show wg0 listen-port"*) echo 51820 ;;
*"exec -T crowdsec sh -ec"*) cat > /dev/null; [ "$fail" = crowdsec-stage ] && exit 1; exit 0 ;;
*"crowdsec:8080"*)
  cat > /dev/null
  case "$*" in
  *http_code*) [ "$fail" = crowdsec-open ] && { printf 200; exit 0; }; printf 403 ;;
  *) [ "$fail" = crowdsec-empty ] && { echo '{"new":[]}'; exit 0; }
     echo '{"new":[{"scope":"Ip","value":"` + fixtureDeniedIP + `","type":"ban"}]}' ;;
  esac ;;
*"exec -T newt sh -ec"*"pabu-ca.pem"*) cat > /dev/null; [ "$fail" = newt-ca ] && exit 1; exit 0 ;;
*"exec -T newt sh -ec"*) cat > /dev/null; [ "$fail" = newt-credential ] && exit 1; touch ` + connected + `; exit 0 ;;
*"exec -T origin-proof curl"*) printf %s "$marker" ;;
*"exec -T pangolin curl"*"` + backup.RescueMarkerAddress + `"*) [ "$fail" = marker-leak ] && { printf %s "$marker"; exit 0; }; exit 7 ;;
*"exec -T pangolin curl"*"gerbil:` + backup.RescueTunnelPort + `"*)
  [ "$fail" = route-open ] && { printf %s "$marker"; exit 0; }
  [ -f ` + connected + ` ] || exit 7
  printf %s "$marker" ;;
*"cat > /tmp/pabu-rehearsal-ca.pem"*) cat > /dev/null; exit 0 ;;
*--pinnedpubkey*)
  case "$*" in
  *initial-setup-complete*) echo '{"success":true,"data":{"complete":true}}' ;;
  *) echo '{"message":"Healthy"}' ;;
  esac ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

type fullBundle struct {
	httpsBundle
	relayPublic string
	newt        NewtFixtureCredential
	crowdsec    CrowdSecFixture
}

func newFullBundle(t *testing.T) fullBundle {
	t.Helper()
	relay, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "crowdsec.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE decisions (value TEXT); INSERT INTO decisions VALUES ('` + fixtureDeniedIP + `')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	crowdsecDB, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	b := newHTTPSBundleWith(t, map[string][]byte{
		"gerbil.key":                []byte(base64.StdEncoding.EncodeToString(relay.Bytes()) + "\n"),
		"crowdsec/data/crowdsec.db": crowdsecDB,
	})
	b.profile.Origin = "https://pangolin.fixture.test:8443"
	public := base64.StdEncoding.EncodeToString(relay.PublicKey().Bytes())
	b.profile.Relay = &backup.RescueRelay{Hostname: "relay.fixture.test", PublicKey: public}
	return fullBundle{
		httpsBundle: b, relayPublic: public,
		newt:     NewtFixtureCredential{ID: "fixturenewt", Secret: strings.Repeat("s", 24)},
		crowdsec: CrowdSecFixture{BouncerKey: strings.Repeat("k", 24), DeniedIP: fixtureDeniedIP, UnlistedIP: fixtureUnlistedIP},
	}
}

func (b fullBundle) run(t *testing.T) (HTTPSReport, error) {
	t.Helper()
	newt, crowdsec := b.newt, b.crowdsec
	return RunHTTPS(context.Background(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, b.account, &newt, &crowdsec, nil)
}

func TestRunHTTPSVerifiesRelayCrowdSecAndNewt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rescue refuses root")
	}
	b := newFullBundle(t)
	bin, log := fakeFullCompose(t, b.relayPublic, "")
	useFakeDocker(t, bin)
	report, err := b.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if !report.RelayVerified || !report.TunnelVerified || !report.CrowdSecVerified || report.HTTPGuardVerified {
		t.Fatalf("report %+v", report)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"wg show wg0 public-key", "crowdsec:8080", "stop --timeout 4 newt", "exec -T origin-proof curl"} {
		if !bytes.Contains(calls, []byte(want)) {
			t.Errorf("rehearsal skipped %q", want)
		}
	}
	if bytes.Contains(calls, []byte(b.crowdsec.BouncerKey)) || bytes.Contains(calls, []byte(b.newt.Secret)) {
		t.Fatal("a fixture secret was passed on the command line instead of standard input")
	}
}

func TestRunHTTPSStopsOnEachFailedProof(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rescue refuses root")
	}
	b := newFullBundle(t)
	for fail, want := range map[string]string{
		"relay-key":       "stage the relay key",
		"relay-identity":  "does not match the original WireGuard public key",
		"crowdsec-stage":  "stage the verified CrowdSec database",
		"crowdsec-empty":  "bounded archived decision list",
		"crowdsec-open":   "did not reject an invalid bouncer key",
		"newt-ca":         "stage the trusted CA in private Newt memory",
		"newt-credential": "stage the existing credential",
		"marker-leak":     "reachable outside its dedicated network",
		"route-open":      "open before the isolated Newt connected",
		"newt-stop":       "could not stop the isolated Newt",
	} {
		t.Run(fail, func(t *testing.T) {
			bin, _ := fakeFullCompose(t, b.relayPublic, fail)
			useFakeDocker(t, bin)
			if _, err := b.run(t); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
		})
	}
}

func TestRunHTTPSRejectsBadFixtures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rescue refuses root")
	}
	b := newFullBundle(t)
	bin, _ := fakeFullCompose(t, b.relayPublic, "")
	useFakeDocker(t, bin)
	newt, crowdsec := b.newt, b.crowdsec
	badCrowdSec := crowdsec
	badCrowdSec.UnlistedIP = badCrowdSec.DeniedIP
	badNewt := newt
	badNewt.Secret = "short"
	for name, call := range map[string]func() error{
		"same comparison addresses": func() error {
			_, err := RunHTTPS(t.Context(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, b.account, &newt, &badCrowdSec, nil)
			return err
		},
		"short Newt secret": func() error {
			_, err := RunHTTPS(t.Context(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, b.account, &badNewt, &crowdsec, nil)
			return err
		},
		"Newt without CA": func() error {
			_, err := RunHTTPS(t.Context(), bytes.NewReader(b.archive), b.profile, nil, b.identity, b.digest, b.account, &newt, &crowdsec, nil)
			return err
		},
		"guard without fixed addresses": func() error {
			_, err := RunHTTPS(t.Context(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, b.digest, b.account, &newt, &crowdsec, []byte("bouncer"))
			return err
		},
		"bad CA bundle": func() error {
			_, err := RunHTTPS(t.Context(), bytes.NewReader(b.archive), b.profile, []byte("not a certificate"), b.identity, b.digest, b.account, nil, nil, nil)
			return err
		},
		"short digest": func() error {
			_, err := RunHTTPS(t.Context(), bytes.NewReader(b.archive), b.profile, b.ca, b.identity, "abc", b.account, nil, nil, nil)
			return err
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s: rehearsal started", name)
		}
	}
}

package rescueboot

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

func TestRunHTTPSChecksInputsBeforeDocker(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("HTTPS rescue refuses root before checking its inputs")
	}
	digest := strings.Repeat("a", 64)
	relay := &backup.RescueRelay{Hostname: "relay.fixture.test", PublicKey: "x"}
	goodCrowdSec := &CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: backup.RescueGuardDeniedIP, UnlistedIP: backup.RescueGuardUnlistedIP}
	goodNewt := &NewtFixtureCredential{ID: "newt1", Secret: strings.Repeat("s", 16)}
	cases := map[string]struct {
		profile  backup.HTTPSRescueProfile
		ca       []byte
		digest   string
		account  string
		newt     *NewtFixtureCredential
		crowdsec *CrowdSecFixture
		bouncer  []byte
		want     string
	}{
		"bad digest":           {digest: "x", account: digest, want: "SHA-256"},
		"bad account":          {digest: digest, account: "x", want: "SHA-256"},
		"guard without newt":   {digest: digest, account: digest, crowdsec: goodCrowdSec, bouncer: []byte("tar"), want: "HTTP enforcement"},
		"guard wrong address":  {digest: digest, account: digest, newt: goodNewt, crowdsec: &CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "8.8.8.8", UnlistedIP: "8.8.4.4"}, bouncer: []byte("tar"), want: "HTTP enforcement"},
		"bad crowdsec":         {digest: digest, account: digest, crowdsec: &CrowdSecFixture{BouncerKey: "short", DeniedIP: "8.8.8.8", UnlistedIP: "8.8.4.4"}, want: "CrowdSec fixture"},
		"newt without relay":   {digest: digest, account: digest, ca: []byte("ca"), newt: goodNewt, want: "Newt rehearsal"},
		"newt without ca":      {digest: digest, account: digest, profile: backup.HTTPSRescueProfile{Relay: relay}, newt: goodNewt, want: "Newt rehearsal"},
		"newt bad credential":  {digest: digest, account: digest, ca: []byte("ca"), profile: backup.HTTPSRescueProfile{Relay: relay}, newt: &NewtFixtureCredential{ID: "UPPER", Secret: "x"}, want: "Newt rehearsal"},
		"ca not a certificate": {digest: digest, account: digest, ca: []byte("not pem"), want: "invalid trusted CA"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := RunHTTPS(context.Background(), strings.NewReader(""), c.profile, c.ca, "identity", c.digest, c.account, c.newt, c.crowdsec, c.bouncer)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
		})
	}
}

func TestFixtureCredentialChecks(t *testing.T) {
	for name, c := range map[string]struct {
		fixture CrowdSecFixture
		want    bool
	}{
		"valid":        {CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "8.8.8.8", UnlistedIP: "8.8.4.4"}, true},
		"same address": {CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "8.8.8.8", UnlistedIP: "8.8.8.8"}, false},
		"placeholder":  {CrowdSecFixture{BouncerKey: invalidBouncerKey, DeniedIP: "8.8.8.8", UnlistedIP: "8.8.4.4"}, false},
		"ipv6":         {CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "2001:db8::1", UnlistedIP: "8.8.4.4"}, false},
		"loopback":     {CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "127.0.0.1", UnlistedIP: "8.8.4.4"}, false},
		"padded":       {CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "008.8.8.8", UnlistedIP: "8.8.4.4"}, false},
	} {
		if got := c.fixture.valid(); got != c.want {
			t.Errorf("%s: valid=%t", name, got)
		}
	}
	if (NewtFixtureCredential{ID: "abc", Secret: strings.Repeat("s", 15)}).valid() {
		t.Error("short Newt secret accepted")
	}
	if !(NewtFixtureCredential{ID: "abc", Secret: strings.Repeat("s", 16)}).valid() {
		t.Error("valid Newt credential refused")
	}
}

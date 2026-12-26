package backup

import (
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"
)

func TestHTTPSRescueProfileValidation(t *testing.T) {
	pin := strings.Repeat("a", 64)
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	relay := &RescueRelay{Hostname: "relay.fixture.test", PublicKey: key}
	base := func() HTTPSRescueProfile {
		return HTTPSRescueProfile{Origin: "https://pangolin.fixture.test", BaseDomain: "fixture.test", LeafSHA256: pin, ServerSecret: strings.Repeat("S", 32)}
	}
	if host, err := validateHTTPSRescueProfile(base()); err != nil || host != "pangolin.fixture.test" {
		t.Fatalf("valid profile: %q %v", host, err)
	}
	withPort := base()
	withPort.Origin = "https://pangolin.fixture.test:8443"
	if _, err := validateHTTPSRescueProfile(withPort); err != nil {
		t.Fatalf("explicit port: %v", err)
	}
	marker := withPort
	marker.FixtureMarker, marker.Relay, marker.Roots = strings.Repeat("a", 26), relay, x509.NewCertPool()
	if _, err := validateHTTPSRescueProfile(marker); err != nil {
		t.Fatalf("marker profile: %v", err)
	}
	// F10: the Newt rehearsal keeps a standard origin, default or explicit 443.
	for _, origin := range []string{"https://pangolin.fixture.test", "https://pangolin.fixture.test:443", "https://pangolin.fixture.test:9443"} {
		m := marker
		m.Origin = origin
		if _, err := validateHTTPSRescueProfile(m); err != nil {
			t.Fatalf("marker profile on %s: %v", origin, err)
		}
	}
	cases := map[string]func(*HTTPSRescueProfile){
		"short secret":     func(p *HTTPSRescueProfile) { p.ServerSecret = "short" },
		"long origin":      func(p *HTTPSRescueProfile) { p.Origin = "https://" + strings.Repeat("a", 270) + ".test" },
		"bad base domain":  func(p *HTTPSRescueProfile) { p.BaseDomain = "localhost" },
		"http origin":      func(p *HTTPSRescueProfile) { p.Origin = "http://pangolin.fixture.test" },
		"origin with path": func(p *HTTPSRescueProfile) { p.Origin = "https://pangolin.fixture.test/app" },
		"other domain":     func(p *HTTPSRescueProfile) { p.Origin = "https://pangolin.other.test" },
		"ip origin":        func(p *HTTPSRescueProfile) { p.Origin = "https://192.0.2.1"; p.BaseDomain = "0.2.1" },
		"zero port":        func(p *HTTPSRescueProfile) { p.Origin = "https://pangolin.fixture.test:0" },
		"padded port":      func(p *HTTPSRescueProfile) { p.Origin = "https://pangolin.fixture.test:0443" },
		"uppercase pin":    func(p *HTTPSRescueProfile) { p.LeafSHA256 = strings.ToUpper(pin) },
		"short pin":        func(p *HTTPSRescueProfile) { p.LeafSHA256 = "abcd" },
		"relay same host":  func(p *HTTPSRescueProfile) { p.Relay = &RescueRelay{Hostname: "pangolin.fixture.test", PublicKey: key} },
		"relay bad host":   func(p *HTTPSRescueProfile) { p.Relay = &RescueRelay{Hostname: "relay", PublicKey: key} },
		"relay bad key": func(p *HTTPSRescueProfile) {
			p.Relay = &RescueRelay{Hostname: "relay.fixture.test", PublicKey: "bm9wZQ=="}
		},
		"enforcement alone": func(p *HTTPSRescueProfile) { p.Enforcement = true },
		"marker without CA": func(p *HTTPSRescueProfile) {
			p.FixtureMarker, p.Relay = strings.Repeat("a", 26), relay
		},
		"marker without relay": func(p *HTTPSRescueProfile) {
			p.FixtureMarker, p.Roots = strings.Repeat("a", 26), x509.NewCertPool()
		},
		"marker bad format": func(p *HTTPSRescueProfile) {
			p.Origin = "https://pangolin.fixture.test:8443"
			p.FixtureMarker = "UPPER"
		},
	}
	for name, change := range cases {
		p := base()
		change(&p)
		if _, err := validateHTTPSRescueProfile(p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRescueDNSNames(t *testing.T) {
	for name, want := range map[string]bool{
		"pangolin.example.org":            true,
		"a-b.example.org":                 true,
		"example":                         false,
		"192.0.2.1":                       false,
		"example.123":                     false,
		"-bad.example.org":                false,
		"UPPER.example.org":               false,
		strings.Repeat("a.", 127) + "org": false,
	} {
		if got := validRescueDNSName(name); got != want {
			t.Errorf("validRescueDNSName(%q) = %t", name, got)
		}
	}
}

func TestNoCrowdSecArchiveCheck(t *testing.T) {
	plain := Manifest{Entries: []Entry{{Path: "config/db/db.sqlite"}}}
	if err := validateNoCrowdSecArchive(HTTPSRescueProfile{}, plain); err != nil {
		t.Fatalf("plain archive: %v", err)
	}
	if err := validateNoCrowdSecArchive(HTTPSRescueProfile{CrowdSec: true}, plain); err == nil {
		t.Fatal("profile with CrowdSec accepted")
	}
	for _, path := range []string{"config/crowdsec/acquis.yaml", "data/CrowdSec.db"} {
		if err := validateNoCrowdSecArchive(HTTPSRescueProfile{}, Manifest{Entries: []Entry{{Path: path}}}); err == nil {
			t.Errorf("CrowdSec state at %s accepted", path)
		}
	}
}

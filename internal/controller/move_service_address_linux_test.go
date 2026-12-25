//go:build linux

package controller

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/dnsobserve"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// An enrollment may pin the public IPv4 that serves Pangolin, separately from
// its SSH address. Only a distinct public IPv4 is accepted.
func TestEnrollmentServiceAddress(t *testing.T) {
	parsed, err := parseEnrollments(privateMoveEnrollments)
	if err != nil || parsed["src_key"].ServiceIPv4 != "93.184.216.34" || parsed["dst_key"].ServiceIPv4 != "9.9.9.9" {
		t.Fatalf("parse: %v %+v", err, parsed)
	}
	for name, raw := range map[string]string{
		"private service address": strings.Replace(privateMoveEnrollments, "93.184.216.34", "10.1.1.1", 1),
		"shared service address":  strings.Replace(privateMoveEnrollments, "93.184.216.34", "100.64.1.1", 1),
		"IPv6 service address":    strings.Replace(privateMoveEnrollments, `"93.184.216.34"`, `"2001:db8::1"`, 1),
		"not an address":          strings.Replace(privateMoveEnrollments, "93.184.216.34", "example.org", 1),
		"duplicate service":       strings.Replace(privateMoveEnrollments, "9.9.9.9", "93.184.216.34", 1),
	} {
		if _, err := parseEnrollments(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	host := state.Host{IP: "10.0.0.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin, CredentialRef: "src_key"}
	if got := serviceAddress(host, parsed); got != "93.184.216.34" {
		t.Fatalf("enrolled private host service address %q", got)
	}
	public := state.Host{IP: "93.184.216.40", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin}
	if got := serviceAddress(public, parsed); got != "93.184.216.40" {
		t.Fatalf("public host service address %q", got)
	}
	without := map[string]enrollment{"src_key": {Address: "10.0.0.1:22", SSHUser: "pabu", HostKeyFingerprint: fixturePin}}
	for name, c := range map[string]struct {
		h  state.Host
		en map[string]enrollment
	}{
		"private, not enrolled":       {state.Host{IP: "10.0.0.1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin}, parsed},
		"enrolled, no service":        {host, without},
		"enrollment port differs":     {state.Host{IP: "10.0.0.1", SSHPort: 2222, SSHUser: "pabu", HostKeyFingerprint: fixturePin, CredentialRef: "src_key"}, parsed},
		"public IPv6 without service": {state.Host{IP: "2001:4860::1", SSHPort: 22, SSHUser: "pabu", HostKeyFingerprint: fixturePin}, parsed},
	} {
		if got := serviceAddress(c.h, c.en); got != "" {
			t.Errorf("%s: service address %q", name, got)
		}
	}
}

// Moves over private SSH use the enrolled public addresses for every public
// check and DNS target, and the private addresses only for SSH.
func TestPrivateSSHMoveUsesServiceAddresses(t *testing.T) {
	f := newMigrationFlow(t, true)
	destinationFacts := strings.Replace(readyHostFacts, "stack=present", "stack=absent", 1)
	source := newFakeSSH(t, moveHostAnswer(readyHostFacts, true, true))
	destination := newFakeSSH(t, moveHostAnswer(destinationFacts, true, true))
	redirectMoves(t, map[string]*fakeSSH{"10.0.0.1": source, "10.0.0.2": destination})
	var observed []netip.Addr
	previous := observeDNS
	observeDNS = func(_ context.Context, _ dnsobserve.Resolver, _ string, expected netip.Addr) (dnsobserve.Observation, error) {
		observed = append(observed, expected)
		return dnsobserve.Observation{Status: "mismatch"}, nil
	}
	t.Cleanup(func() { observeDNS = previous })

	gate := f.gate(t)
	draft, err := f.e.db.Rehearsal(t.Context())
	if err != nil || draft == nil {
		t.Fatal(err)
	}
	f.e.jobs.Lock()
	review := f.e.jobs.review
	f.e.jobs.Unlock()
	plan, ok := f.e.movePlan(t.Context(), draft, review, f.dashboard)
	if !ok || plan.srcIP != "93.184.216.34" || plan.dstIP != "9.9.9.9" || plan.src.IP != "10.0.0.1" || plan.dst.IP != "10.0.0.2" {
		t.Fatalf("plan %v %+v", ok, plan)
	}

	keys := map[string]any{"planSha256": gate.PlanSHA256, "dashboard": f.dashboard, "sourceKey": source.clientPEM, "destinationKey": destination.clientPEM}
	w := f.post(t, "/preflight", keys)
	var access moveAccess
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &access) != nil {
		t.Fatalf("preflight returned %d %s", w.Code, w.Body.String())
	}
	keys["confirmation"], keys["confirmedAccess"], keys["token"] = "MOVE 9.9.9.9", access, "cf-token"
	if w := f.post(t, "", keys); w.Code != 202 {
		t.Fatalf("move returned %d %s", w.Code, w.Body.String())
	}
	done := waitForMove(t, f)
	if done.Outcome != "unchanged" || !strings.Contains(done.Stage, "Public source DNS") {
		t.Fatalf("unexpected result %+v", done)
	}
	if len(observed) == 0 || observed[0] != netip.MustParseAddr("93.184.216.34") {
		t.Fatalf("public DNS was checked against %v, not the service address", observed)
	}
}

// Without an enrolled service address, a private SSH host cannot be moved.
func TestPrivateSSHMoveNeedsEnrolledServiceAddress(t *testing.T) {
	f := newMigrationFlow(t, true)
	f.gate(t)
	draft, err := f.e.db.Rehearsal(t.Context())
	if err != nil || draft == nil {
		t.Fatal(err)
	}
	f.e.jobs.Lock()
	review := f.e.jobs.review
	f.e.jobs.Unlock()
	for name, change := range map[string]func(map[string]enrollment){
		"no destination service": func(m map[string]enrollment) { p := m["dst_key"]; p.ServiceIPv4 = ""; m["dst_key"] = p },
		"no source service":      func(m map[string]enrollment) { p := m["src_key"]; p.ServiceIPv4 = ""; m["src_key"] = p },
		"destination moved IP":   func(m map[string]enrollment) { p := m["dst_key"]; p.ServiceIPv4 = "9.9.9.10"; m["dst_key"] = p },
		"source moved IP":        func(m map[string]enrollment) { p := m["src_key"]; p.ServiceIPv4 = "93.184.216.35"; m["src_key"] = p },
		"source not enrolled":    func(m map[string]enrollment) { delete(m, "src_key") },
	} {
		enrollments, err := parseEnrollments(privateMoveEnrollments)
		if err != nil {
			t.Fatal(err)
		}
		change(enrollments)
		f.e.enrollments = enrollments
		if _, ok := f.e.movePlan(t.Context(), draft, review, f.dashboard); ok {
			t.Errorf("%s: built a move plan", name)
		}
	}
}

// The host list reports each host's service address, and a domain matching
// the enrolled service address is not flagged as differing from its VPS.
func TestHostListReportsServiceAddresses(t *testing.T) {
	f := newMigrationFlow(t, true)
	w := inventoryRequest(t, f.h, "GET", "/hosts", nil, "", true)
	var hosts struct {
		Services map[string]string `json:"serviceIpv4"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &hosts) != nil {
		t.Fatalf("hosts returned %d %s", w.Code, w.Body.String())
	}
	if hosts.Services[itoa(f.src.ID)] != "93.184.216.34" || hosts.Services[itoa(f.dst.ID)] != "9.9.9.9" {
		t.Fatalf("service addresses %+v", hosts.Services)
	}
	if body := inventoryRequest(t, f.h, "GET", "/domains", nil, "", true).Body.String(); strings.Contains(body, "hostIpMismatch") {
		t.Fatalf("enrolled service address flagged as a mismatch: %s", body)
	}
}

// An AAAA record matching an enrolled IPv6 SSH address is not flagged just
// because the enrollment also names a public serviceIPv4 for A records.
func TestDomainMismatchUsesTheRightAddress(t *testing.T) {
	enrollments := `{"v6_key":{"address":"[2001:4860::1]:22","sshUser":"pabu","hostKeyFingerprint":"` + fixturePin + `","serviceIPv4":"93.184.216.34"}}`
	h, _ := inventoryFixture(t, InventoryOptions{EnrollmentsJSON: enrollments})
	req := func(method, path string, body any) *httptest.ResponseRecorder {
		return inventoryRequest(t, h, method, path, body, inventoryOrigin, true)
	}
	host := fixtureHost()
	host.IP, host.CredentialRef = "2001:4860::1", "v6_key"
	saved := assertDecoded[state.Host](t, req("POST", "/hosts", host), 201)
	for _, d := range []domainPayload{
		{Name: "six.example.org", Provider: "manual", HostID: saved.ID, RecordType: "AAAA", ExpectedIP: "2001:4860::1"},
		{Name: "four.example.org", Provider: "manual", HostID: saved.ID, RecordType: "A", ExpectedIP: "93.184.216.34"},
		{Name: "stale.example.org", Provider: "manual", HostID: saved.ID, RecordType: "A", ExpectedIP: "93.184.216.99"},
	} {
		assertStatus(t, req("POST", "/domains", d), 201)
	}
	var got struct {
		Domains []struct {
			Name     string `json:"name"`
			Mismatch bool   `json:"hostIpMismatch"`
		} `json:"domains"`
	}
	w := req("GET", "/domains", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	flagged := map[string]bool{}
	for _, d := range got.Domains {
		flagged[d.Name] = d.Mismatch
	}
	if flagged["six.example.org"] || flagged["four.example.org"] || !flagged["stale.example.org"] {
		t.Fatalf("mismatch flags %v", flagged)
	}
}

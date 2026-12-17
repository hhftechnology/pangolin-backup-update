package dnsplan

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func fixture() (Authority, Snapshot, []Change) {
	a := Authority{Provider: "cloudflare", ZoneID: "zone-1", Zone: "example.test", Nameservers: []string{"NS2.example.test.", "ns1.example.test"}}
	snapshot := Snapshot{Authority: a, Complete: true, Records: []Record{
		{ID: "web-v4", Name: "app.example.test", Type: "A", Target: "192.0.2.25", TTL: 1, Proxied: true, Revision: "r1"},
		{ID: "web-v6", Name: "app.example.test", Type: "AAAA", Target: "2001:db8::25", TTL: 3600},
		{ID: "acme", Name: "_acme-challenge.app.example.test", Type: "TXT", Target: "fixture", TTL: 300},
	}}
	changes := []Change{{ID: "web-v4", Name: "App.example.test.", Type: "A", From: "192.0.2.25", To: "198.51.100.10"}}
	return a, snapshot, changes
}

func TestBuildPreservesPolicyAndOnlyChangesExplicitRecord(t *testing.T) {
	a, s, c := fixture()
	p, err := Build(a, s, c)
	if err != nil {
		t.Fatal(err)
	}
	want := s.Records[0]
	want.Target = c[0].To
	if edits := p.Edits(); len(edits) != 1 || edits[0].Before != s.Records[0] || edits[0].After != want {
		t.Fatalf("wrong edit: %#v", edits)
	}
	if retained := p.Unchanged(); len(retained) != 1 || retained[0] != s.Records[1] {
		t.Fatalf("wrong retained: %#v", retained)
	}
	p.Edits()[0] = Edit{}
	p.Unchanged()[0] = Record{}
	a.Nameservers[0] = "other.example.test"
	s.Authority.Nameservers = []string{"ns1.example.test", "ns2.example.test"}
	if err := p.Recheck(s); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRequiresReadbackAndPreservedPolicy(t *testing.T) {
	a, s, c := fixture()
	p, err := Build(a, s, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Verify(s); !errors.Is(err, ErrUnverified) {
		t.Fatalf("unapplied verification: %v", err)
	}
	s.Records[0].Target = c[0].To
	s.Records[0].Revision = "r2"
	if err := p.Verify(s); err != nil {
		t.Fatal(err)
	}
	s.Records[0].Proxied = false
	if err := p.Verify(s); !errors.Is(err, ErrUnverified) {
		t.Fatalf("changed proxy mode accepted: %v", err)
	}
}

func TestAuthorityAndConcurrentChangesRequireFreshPlan(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Snapshot)
	}{
		{"provider changed", func(s *Snapshot) { s.Authority.Provider = "porkbun" }},
		{"zone ID changed", func(s *Snapshot) { s.Authority.ZoneID = "zone-2" }},
		{"delegation changed", func(s *Snapshot) { s.Authority.Nameservers = []string{"ns.other.test"} }},
		{"address changed", func(s *Snapshot) { s.Records[0].Target = "192.0.2.26" }},
		{"TTL changed", func(s *Snapshot) { s.Records[0].TTL = 300 }},
		{"revision changed", func(s *Snapshot) { s.Records[0].Revision = "r2" }},
		{"chosen record removed", func(s *Snapshot) { s.Records = s.Records[1:] }},
		{"unchanged family removed", func(s *Snapshot) { s.Records = append(s.Records[:1], s.Records[2:]...) }},
		{"collateral added", func(s *Snapshot) {
			s.Records = append(s.Records, Record{ID: "extra", Name: s.Records[0].Name, Type: "TXT", Target: "updated"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, c := fixture()
			p, err := Build(a, s, c)
			if err != nil {
				t.Fatal(err)
			}
			tc.edit(&s)
			if err := p.Recheck(s); !errors.Is(err, ErrConflict) {
				t.Fatalf("want conflict; got %v", err)
			}
		})
	}
	a, s, c := fixture()
	p, err := Build(a, s, c)
	if err != nil {
		t.Fatal(err)
	}
	s.Records[2].Target = "unrelated update"
	if err := p.Recheck(s); err != nil {
		t.Fatalf("unrelated record blocked: %v", err)
	}
}

func TestInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel func(*Snapshot, *[]Change)
	}{
		{"incomplete", func(s *Snapshot, _ *[]Change) { s.Complete = false }},
		{"duplicate record IDs", func(s *Snapshot, _ *[]Change) { s.Records = append(s.Records, s.Records[0]) }},
		{"outside zone", func(s *Snapshot, _ *[]Change) { s.Records[0].Name = "notexample.test" }},
		{"ambiguous A RRset", func(s *Snapshot, _ *[]Change) {
			extra := s.Records[0]
			extra.ID = "other"
			s.Records = append(s.Records, extra)
		}},
		{"CNAME at same owner", func(s *Snapshot, _ *[]Change) {
			s.Records = append(s.Records, Record{ID: "cname", Name: s.Records[0].Name, Type: "CNAME", Target: "other.test"})
		}},
		{"family mismatch", func(_ *Snapshot, c *[]Change) { (*c)[0].To = "2001:db8::10" }},
		{"mapped IPv6", func(_ *Snapshot, c *[]Change) { (*c)[0].To = "::ffff:192.0.2.88" }},
		{"loopback", func(_ *Snapshot, c *[]Change) { (*c)[0].To = "127.0.0.1" }},
		{"not a hostname", func(_ *Snapshot, c *[]Change) { (*c)[0].Name = "app.example.test/extra" }},
		{"Unicode label", func(_ *Snapshot, c *[]Change) { (*c)[0].Name = "\u212a.example.test" }},
		{"unexpected ID", func(_ *Snapshot, c *[]Change) { (*c)[0].ID = "not-found" }},
		{"duplicate change", func(_ *Snapshot, c *[]Change) { *c = append(*c, (*c)[0]) }},
		{"no-op", func(_ *Snapshot, c *[]Change) { (*c)[0].To = (*c)[0].From }},
		{"empty", func(_ *Snapshot, c *[]Change) { *c = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, c := fixture()
			tc.cancel(&s, &c)
			if _, err := Build(a, s, c); !errors.Is(err, ErrInvalid) {
				t.Fatalf("want invalid; got %v", err)
			}
		})
	}
}

func TestIPv6CanonicalAndWildcard(t *testing.T) {
	a, s, _ := fixture()
	s.Records[1].Name = "*.example.test"
	c := []Change{{ID: "web-v6", Name: "*.example.test", Type: "AAAA", From: "2001:0db8:0:0::25", To: "2001:0db8::99"}}
	p, err := Build(a, s, c)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Edits()[0].After.Target; got != "2001:db8::99" {
		t.Fatal(got)
	}
}

func TestPlanRequiresValidApprovalBasis(t *testing.T) {
	a, s, c := fixture()
	s.Authority.Nameservers = append(slices.Clone(s.Authority.Nameservers), "ns1.example.test.")
	if _, err := Build(a, s, c); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate delegation: %v", err)
	}
	if err := (Plan{}).Recheck(s); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero plan: %v", err)
	}
	a, s, c = fixture()
	c[0].From = "192.0.2.26"
	if _, err := Build(a, s, c); !errors.Is(err, ErrConflict) {
		t.Fatalf("source mismatch: %v", err)
	}
	a, s, c = fixture()
	for i := range maxRecords {
		s.Records = append(s.Records, Record{ID: fmt.Sprintf("id-%d", i)})
	}
	if _, err := Build(a, s, c); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized snapshot: %v", err)
	}
}

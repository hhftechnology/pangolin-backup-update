package state

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryLimitsAndRevisions(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "inventory.sqlite"))
	ctx := t.Context()
	var first Host
	for i := range maxHosts {
		h := stateHostFixture()
		h.Name = fmt.Sprintf("Host %02d", i)
		h.IP = fmt.Sprintf("8.8.%d.%d", i/200, i%200+1)
		h.HostKeyFingerprint = "SHA256:" + strings.Repeat(string(rune('A'+i%26)), 42) + string(rune('a'+i/26))
		saved, err := s.PutHost(ctx, h)
		if err != nil {
			t.Fatalf("host %d: %v", i, err)
		}
		if i == 0 {
			first = saved
		}
	}
	extra := stateHostFixture()
	extra.Name, extra.IP = "One too many", "9.9.9.9"
	if _, err := s.PutHost(ctx, extra); !errors.Is(err, ErrInventoryLimit) {
		t.Fatalf("host beyond the limit: %v", err)
	}

	domain, err := s.PutDomain(ctx, Domain{Name: "app.example.org", Provider: "manual", HostID: first.ID, RecordType: "A", ExpectedIP: first.IP})
	if err != nil {
		t.Fatal(err)
	}
	stale := domain
	stale.Revision = domain.Revision + 5
	stale.ExpectedIP = "1.1.1.1"
	if _, err := s.PutDomain(ctx, stale); !errors.Is(err, ErrInventoryRevision) {
		t.Errorf("domain edit at a stale revision: %v", err)
	}
	for name, err := range map[string]error{
		"host delete at stale revision":   s.DeleteHostAtRevision(ctx, first.ID, first.Revision+1),
		"host delete at negative":         s.DeleteHostAtRevision(ctx, first.ID, -1),
		"domain delete at stale revision": s.DeleteDomainAtRevision(ctx, domain.ID, domain.Revision+1),
		"domain delete at negative":       s.DeleteDomainAtRevision(ctx, domain.ID, -1),
	} {
		if !errors.Is(err, ErrInventoryRevision) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.DeleteHostAtRevision(ctx, first.ID, first.Revision); !errors.Is(err, ErrInventoryInUse) {
		t.Errorf("deleted a host that a domain still uses: %v", err)
	}
	if err := s.DeleteDomainAtRevision(ctx, domain.ID, domain.Revision); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteHostAtRevision(ctx, first.ID, first.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutHost(ctx, extra); err != nil {
		t.Fatalf("host after freeing a slot: %v", err)
	}
}

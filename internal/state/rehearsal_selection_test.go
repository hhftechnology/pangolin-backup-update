package state

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSaveRehearsalRefusesBadSelections(t *testing.T) {
	s := openTestStore(t, filepath.Join(privateTempDir(t), "rehearsal.sqlite"))
	ctx := t.Context()
	source, err := s.PutHost(ctx, stateHostFixture())
	if err != nil {
		t.Fatal(err)
	}
	other := stateHostFixture()
	other.Name, other.IP, other.Role, other.HostKeyFingerprint = "Destination", "9.9.9.9", "destination", "SHA256:"+strings.Repeat("B", 43)
	dest, err := s.PutHost(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	twin := stateHostFixture()
	twin.Name, twin.IP = "Same key", "1.1.1.1"
	sameKey, err := s.PutHost(ctx, twin)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := s.PutDomain(ctx, Domain{Name: "app.example.org", Provider: "manual", HostID: source.ID, RecordType: "A", ExpectedIP: "9.9.9.9"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.PutDomain(ctx, Domain{Name: "other.example.org", Provider: "manual", HostID: dest.ID, RecordType: "A", ExpectedIP: "9.9.9.9"})
	if err != nil {
		t.Fatal(err)
	}
	ok := RehearsalSelection{SourceID: source.ID, DestinationID: dest.ID, DomainIDs: []int64{owned.ID}, DestinationIPv4: "9.9.9.9"}
	for name, c := range map[string]struct {
		change func(*RehearsalSelection)
		want   error
	}{
		"no source":           {func(s *RehearsalSelection) { s.SourceID = 0 }, ErrRehearsalSelection},
		"same host":           {func(s *RehearsalSelection) { s.DestinationID = s.SourceID }, ErrRehearsalSelection},
		"no records":          {func(s *RehearsalSelection) { s.DomainIDs = nil }, ErrRehearsalSelection},
		"repeated record":     {func(s *RehearsalSelection) { s.DomainIDs = []int64{owned.ID, owned.ID} }, ErrRehearsalSelection},
		"negative record":     {func(s *RehearsalSelection) { s.DomainIDs = []int64{-1} }, ErrRehearsalSelection},
		"missing source":      {func(s *RehearsalSelection) { s.SourceID = 99 }, nil},
		"missing destination": {func(s *RehearsalSelection) { s.DestinationID = 99 }, nil},
		"roles swapped":       {func(s *RehearsalSelection) { s.SourceID, s.DestinationID = dest.ID, source.ID }, ErrRehearsalSelection},
		"shared host key":     {func(s *RehearsalSelection) { s.DestinationID = sameKey.ID }, ErrRehearsalSelection},
		"private target":      {func(s *RehearsalSelection) { s.DestinationIPv4 = "10.1.2.3" }, ErrRehearsalSelection},
		"IPv6 target":         {func(s *RehearsalSelection) { s.DestinationIPv4 = "2001:db8::1" }, ErrRehearsalSelection},
		"other host's record": {func(s *RehearsalSelection) { s.DomainIDs = []int64{foreign.ID} }, ErrRehearsalSelection},
		"unknown record":      {func(s *RehearsalSelection) { s.DomainIDs = []int64{owned.ID, 99} }, ErrInventoryMissing},
	} {
		selection := ok
		selection.DomainIDs = slices.Clone(ok.DomainIDs)
		c.change(&selection)
		_, err := s.SaveRehearsal(ctx, 0, selection)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	draft, err := s.SaveRehearsal(ctx, 0, ok)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"record_already_points_to_candidate", "manual_dns_record"} {
		if !slices.Contains(draft.Blockers, want) {
			t.Errorf("draft missing blocker %s: %v", want, draft.Blockers)
		}
	}
}

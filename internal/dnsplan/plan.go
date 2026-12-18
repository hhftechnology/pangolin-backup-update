// Package dnsplan computes and checks DNS changes without making network calls.
package dnsplan

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

var (
	ErrInvalid    = errors.New("invalid DNS plan input")
	ErrConflict   = errors.New("DNS state changed; refresh and approve a new plan")
	ErrUnverified = errors.New("DNS provider readback did not match plan")
)

const (
	maxRecords     = 10000
	maxChanges     = 256
	maxNameservers = 32
)

// Authority identifies a provider's authoritative zone. Nameservers must be
// the independently verified live delegation, not merely the provider's list.
// The adapter must require those two lists to match before creating a Snapshot.
type Authority struct {
	Provider    string
	ZoneID      string
	Zone        string
	Nameservers []string
}

// Record is the adapter's normalized representation. An adapter must retain
// additional provider-specific metadata when patching, rather than overwrite
// the entire record. Revision, if available, captures provider-side changes.
type Record struct {
	ID       string
	Name     string
	Type     string
	Target   string
	TTL      uint32
	Proxied  bool
	Revision string
}

// Snapshot lists all records for the candidate owners, across all provider
// pages. Partial snapshots are rejected rather than assumed complete.
type Snapshot struct {
	Authority Authority
	Records   []Record
	Complete  bool
}

// Change explicitly identifies one existing address record and approved source
// and destination addresses. This package never adds or removes records.
type Change struct {
	ID   string
	Name string
	Type string
	From string
	To   string
}

type Edit struct {
	Before Record
	After  Record
}

// Plan is immutable outside this package. Keep it server-side between preview
// and authorization; never treat a client-supplied plan as already approved.
type Plan struct {
	authority Authority
	edits     []Edit
	unchanged []Record
}

func (p Plan) Edits() []Edit { return slices.Clone(p.edits) }

// Unchanged returns modeled collateral at touched owners for the preview.
// In particular, show untouched A/AAAA records as a possible split cutover.
func (p Plan) Unchanged() []Record { return slices.Clone(p.unchanged) }

func Build(expected Authority, snapshot Snapshot, changes []Change) (Plan, error) {
	if len(changes) == 0 || len(changes) > maxChanges {
		return Plan{}, invalid("change count")
	}
	want, err := authority(expected)
	if err != nil {
		return Plan{}, err
	}
	got, records, err := normalize(snapshot)
	if err != nil {
		return Plan{}, err
	}
	if !sameAuthority(want, got) {
		return Plan{}, ErrConflict
	}

	p := Plan{authority: want}
	seen := make(map[string]bool, len(changes))
	owners := make(map[string]bool, len(changes))
	for i, c := range changes {
		cType := strings.ToUpper(strings.TrimSpace(c.Type))
		name, valid := hostname(c.Name, true)
		current, found := records[c.ID]
		if !valid || !found || current.Name != name || current.Type != cType || seen[c.ID] {
			return Plan{}, fmt.Errorf("%w: record identity for change %d", ErrInvalid, i+1)
		}
		from, f := address(cType, c.From)
		to, t := address(cType, c.To)
		if !f || !t || from == to {
			return Plan{}, fmt.Errorf("%w: addresses for change %d", ErrInvalid, i+1)
		}
		if current.Target != from {
			return Plan{}, ErrConflict
		}
		next := current
		next.Target = to
		p.edits = append(p.edits, Edit{Before: current, After: next})
		seen[c.ID], owners[name] = true, true
	}
	touched := make(map[[2]string]int)
	for _, r := range records {
		if !owners[r.Name] {
			continue
		}
		if r.Type == "CNAME" {
			return Plan{}, invalid("address owner also contains a CNAME")
		}
		if r.Type == "A" || r.Type == "AAAA" {
			touched[[2]string{r.Name, r.Type}]++
		}
		if !seen[r.ID] {
			p.unchanged = append(p.unchanged, r)
		}
	}
	for _, e := range p.edits {
		if touched[[2]string{e.Before.Name, e.Before.Type}] != 1 {
			return Plan{}, invalid("ambiguous address RRset")
		}
	}
	slices.SortFunc(p.unchanged, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	return p, nil
}

// Recheck compares the current provider state with the approved preview.
// It is not atomic with a provider write. Callers must use conditional writes
// where available and stop and report any partial/unknown outcome.
func (p Plan) Recheck(snapshot Snapshot) error { return p.check(snapshot, false) }

// Verify checks provider readback, not public DNS convergence. In particular,
// a proxied record will not expose its origin address in public DNS; use a
// separate authoritative/recursive and service verification in orchestration.
func (p Plan) Verify(snapshot Snapshot) error { return p.check(snapshot, true) }

func (p Plan) check(snapshot Snapshot, after bool) error {
	if len(p.edits) == 0 {
		return invalid("empty plan")
	}
	got, actual, err := normalize(snapshot)
	if err != nil {
		return err
	}
	problem := ErrConflict
	if after {
		problem = ErrUnverified
	}
	if !sameAuthority(p.authority, got) {
		return problem
	}

	owners := make(map[string]bool, len(p.edits))
	for _, e := range p.edits {
		want := e.Before
		owners[want.Name] = true
		record, ok := actual[want.ID]
		if after {
			want = e.After
			record.Revision = want.Revision
		}
		if !ok || record != want {
			return problem
		}
		delete(actual, want.ID)
	}
	for _, want := range p.unchanged {
		if record, ok := actual[want.ID]; !ok || record != want {
			return problem
		}
		delete(actual, want.ID)
	}
	for _, r := range actual {
		if owners[r.Name] {
			return problem
		}
	}
	return nil
}

func normalize(s Snapshot) (Authority, map[string]Record, error) {
	a, err := authority(s.Authority)
	if err != nil {
		return Authority{}, nil, err
	}
	if !s.Complete || len(s.Records) > maxRecords {
		return Authority{}, nil, invalid("incomplete or oversized snapshot")
	}
	records := make(map[string]Record, len(s.Records))
	for _, r := range s.Records {
		rType := strings.ToUpper(strings.TrimSpace(r.Type))
		name, ok := hostname(r.Name, true)
		if !ok || (name != a.Zone && !strings.HasSuffix(name, "."+a.Zone)) ||
			!identifier(r.ID, 256) || !identifier(rType, 16) || len(r.Target) > 4096 || len(r.Revision) > 256 {
			return Authority{}, nil, invalid("record metadata")
		}
		r.Type = rType
		if _, duplicate := records[r.ID]; duplicate {
			return Authority{}, nil, invalid("duplicate record ID")
		}
		r.Name = name
		if r.Type == "A" || r.Type == "AAAA" {
			target, ok := address(r.Type, r.Target)
			if !ok || r.TTL == 0 {
				return Authority{}, nil, invalid("record address or TTL")
			}
			r.Target = target
		}
		records[r.ID] = r
	}
	return a, records, nil
}

func authority(a Authority) (Authority, error) {
	zone, valid := hostname(a.Zone, false)
	if !valid || !identifier(a.Provider, 64) || !identifier(a.ZoneID, 256) ||
		len(a.Nameservers) == 0 || len(a.Nameservers) > maxNameservers {
		return Authority{}, invalid("authority identity")
	}
	a.Zone = zone
	a.Nameservers = slices.Clone(a.Nameservers)
	for i, n := range a.Nameservers {
		v, ok := hostname(n, false)
		if !ok {
			return Authority{}, invalid("nameserver name")
		}
		a.Nameservers[i] = v
	}
	slices.Sort(a.Nameservers)
	if len(slices.Compact(slices.Clone(a.Nameservers))) != len(a.Nameservers) {
		return Authority{}, invalid("duplicate nameserver")
	}
	return a, nil
}

func sameAuthority(a, b Authority) bool {
	return a.Provider == b.Provider && a.ZoneID == b.ZoneID && a.Zone == b.Zone &&
		slices.Equal(a.Nameservers, b.Nameservers)
}

func hostname(s string, owner bool) (string, bool) {
	if len(s) > 254 {
		return "", false
	}
	for i := range len(s) {
		if s[i] >= 128 {
			return "", false
		}
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if s == "" || len(s) > 253 {
		return "", false
	}
	for i, label := range strings.Split(s, ".") {
		if owner && i == 0 && label == "*" {
			continue
		}
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for j := range len(label) {
			c := label[j]
			// Non-address owners may include _acme-challenge and SRV labels.
			valid := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || owner && c == '_'
			if !valid {
				return "", false
			}
		}
	}
	return s, true
}

var nonPublicAddressRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func address(kind, s string) (string, bool) {
	if len(s) > 45 {
		return "", false
	}
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsUnspecified() ||
		ip.IsMulticast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsPrivate() ||
		(kind != "A" || !ip.Is4()) && (kind != "AAAA" || !ip.Is6()) {
		return "", false
	}
	for _, prefix := range nonPublicAddressRanges {
		if prefix.Contains(ip) {
			return "", false
		}
	}
	return ip.String(), true
}

func identifier(s string, max int) bool {
	if len(s) == 0 || len(s) > max {
		return false
	}
	for i := range len(s) {
		c := s[i]
		valid := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
		if !valid {
			return false
		}
	}
	return true
}

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }

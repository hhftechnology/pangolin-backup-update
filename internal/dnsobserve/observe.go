// Package dnsobserve compares a saved host address to its DNS address family.
// A match is a resolver observation, never proof of provider authority, TLS,
// origin routing or successful cutover.
package dnsobserve

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

const maxAnswers = 32

var (
	labelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	nonPublic    = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
	errInput  = errors.New("public host name and address required")
	errLookup = errors.New("DNS lookup unavailable")
)

// Resolver is implemented by net.Resolver.
type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

type Observation struct {
	Status     string   `json:"status"`
	ExpectedIP string   `json:"expectedIp"`
	Answers    []string `json:"answers"`
}

// Check uses one address family and an absolute name, avoiding search suffix
// expansion. Callers must supply only previously saved and authorized domains.
func Check(ctx context.Context, resolver Resolver, fqdn string, expectedIP netip.Addr) (Observation, error) {
	name := strings.TrimSuffix(strings.ToLower(fqdn), ".")
	if !validName(name) || !validIP(expectedIP) {
		return Observation{}, errInput
	}
	if resolver == nil {
		resolver = &net.Resolver{PreferGo: true}
	}
	checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	family := "ip6"
	if expectedIP.Is4() {
		family = "ip4"
	}
	out := Observation{ExpectedIP: expectedIP.String(), Answers: []string{}}
	answers, err := resolver.LookupNetIP(checkCtx, family, name+".")
	if err != nil {
		var kind *net.DNSError
		if errors.As(err, &kind) && kind.IsNotFound && !kind.IsTimeout && !kind.IsTemporary {
			out.Status = "not_found"
			return out, nil
		}
		return Observation{}, errLookup
	}
	if checkCtx.Err() != nil || len(answers) > maxAnswers {
		return Observation{}, errLookup
	}
	unique := make(map[netip.Addr]struct{}, len(answers))
	for _, answer := range answers {
		answer = answer.Unmap()
		if !answer.IsValid() || answer.Zone() != "" || answer.Is4() != expectedIP.Is4() {
			return Observation{}, errLookup
		}
		unique[answer] = struct{}{}
	}
	for answer := range unique {
		out.Answers = append(out.Answers, answer.String())
	}
	slices.Sort(out.Answers)
	switch len(out.Answers) {
	case 0:
		out.Status = "not_found"
	case 1:
		out.Status = "different"
		if out.Answers[0] == out.ExpectedIP {
			out.Status = "match"
		}
	default:
		out.Status = "multiple"
	}
	return out, nil
}

func validName(name string) bool {
	if len(name) > 253 {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	switch labels[len(labels)-1] {
	case "local", "localhost", "internal", "test", "invalid", "onion", "example", "arpa":
		return false
	}
	for _, label := range labels {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

func validIP(ip netip.Addr) bool {
	return ip.IsValid() && !ip.Is4In6() && ip.Zone() == "" && ip.IsGlobalUnicast() &&
		!ip.IsPrivate() && !slices.ContainsFunc(nonPublic, func(prefix netip.Prefix) bool { return prefix.Contains(ip) })
}

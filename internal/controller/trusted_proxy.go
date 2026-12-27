package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

const (
	// Shortest prefixes accepted as trusted proxies. A wider range would let
	// most of the Internet set the client address the sign-in limit counts.
	minTrustedIPv4Bits = 8
	minTrustedIPv6Bits = 32
	maxTrustedProxies  = 16
	// Longest X-Forwarded-For chain read. A longer one is not believed.
	maxForwardedHops  = 16
	maxForwardedBytes = 1024
)

// ParseTrustedProxies reads PABU_TRUSTED_PROXIES: a comma-separated list of
// proxy addresses or CIDR ranges. It refuses unbounded trust such as
// 0.0.0.0/0, ::/0 or any IPv4 range wider than /8 and IPv6 wider than /32.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []netip.Prefix
	for item := range strings.SplitSeq(raw, ",") {
		part := strings.TrimSpace(item)
		if part == "" {
			continue
		}
		var prefix netip.Prefix
		if strings.Contains(part, "/") {
			p, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("invalid PABU_TRUSTED_PROXIES entry %q", part)
			}
			prefix = p
		} else {
			addr, err := netip.ParseAddr(part)
			if err != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("invalid PABU_TRUSTED_PROXIES address %q", part)
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		prefix, err := boundedProxyPrefix(prefix)
		if err != nil {
			return nil, fmt.Errorf("PABU_TRUSTED_PROXIES entry %q: %w", part, err)
		}
		out = append(out, prefix)
	}
	if len(out) > maxTrustedProxies {
		return nil, fmt.Errorf("PABU_TRUSTED_PROXIES lists more than %d entries", maxTrustedProxies)
	}
	return out, nil
}

// boundedProxyPrefix normalizes an IPv4-mapped prefix to IPv4 and refuses
// a range too wide to name a known proxy.
func boundedProxyPrefix(p netip.Prefix) (netip.Prefix, error) {
	addr, bits := p.Addr(), p.Bits()
	if addr.Is4In6() {
		if bits < 96 {
			return netip.Prefix{}, errors.New("an IPv4-mapped range must be /96 or narrower")
		}
		addr, bits = addr.Unmap(), bits-96
	}
	if !addr.IsValid() || addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
		return netip.Prefix{}, errors.New("name the proxy's own address or a bounded range")
	}
	minimum := minTrustedIPv6Bits
	if addr.Is4() {
		minimum = minTrustedIPv4Bits
	}
	if bits < minimum {
		return netip.Prefix{}, fmt.Errorf("range wider than /%d trusts addresses that are not your proxy", minimum)
	}
	return netip.PrefixFrom(addr, bits).Masked(), nil
}

func validTrustedProxies(prefixes []netip.Prefix) bool {
	if len(prefixes) > maxTrustedProxies {
		return false
	}
	for _, p := range prefixes {
		if bounded, err := boundedProxyPrefix(p); err != nil || bounded != p.Masked() {
			return false
		}
	}
	return true
}

// clientAddress is the address of the client that sent the request. It
// believes X-Forwarded-For only when the direct peer is a trusted proxy,
// reads the whole chain from right to left (the hops trusted proxies
// added), and stops at the first address that is not a trusted proxy. A
// chain it cannot read in full counts as coming from the nearest trusted
// proxy, so a forged or garbled header never yields a fresh identity.
func clientAddress(r *http.Request, trustedProxies []netip.Prefix) string {
	remote := remoteAddrIP(r.RemoteAddr)
	if !remote.IsValid() {
		return "unknown"
	}
	addr, _ := resolveClient(r, remote, trustedProxies)
	return addr.String()
}

// resolvedClientAddress is the client address for authorization. It
// reports false when clientAddress fell back to the nearest trusted proxy:
// that fallback is a safe identity to rate-limit, but the proxy's own
// private address must never let a public client pass a private-only gate.
func resolvedClientAddress(r *http.Request, trustedProxies []netip.Prefix) (netip.Addr, bool) {
	remote := remoteAddrIP(r.RemoteAddr)
	if !remote.IsValid() {
		return netip.Addr{}, false
	}
	return resolveClient(r, remote, trustedProxies)
}

// resolveClient walks the forwarded chain behind a valid remote peer. The
// bool is false when the chain could not be read in full and the address
// returned is only the nearest trusted proxy.
func resolveClient(r *http.Request, remote netip.Addr, trustedProxies []netip.Prefix) (netip.Addr, bool) {
	if len(trustedProxies) == 0 || !ipInPrefixes(remote, trustedProxies) {
		return remote, true
	}
	values := r.Header.Values("X-Forwarded-For")
	joined := strings.Join(values, ",")
	if len(values) == 0 || len(joined) > maxForwardedBytes {
		return remote, false
	}
	parts := strings.Split(joined, ",")
	if len(parts) > maxForwardedHops {
		return remote, false
	}
	nearest := remote
	for i := len(parts) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil || addr.Zone() != "" {
			return nearest, false
		}
		addr = addr.Unmap()
		if !ipInPrefixes(addr, trustedProxies) {
			return addr, true
		}
		nearest = addr
	}
	return nearest, true
}

// limiterIdentity is the key the sign-in limit counts failures under: the
// client's IPv4 address, or its IPv6 /64, since one host usually holds a
// whole /64 and could otherwise pick a new address for every guess.
func limiterIdentity(r *http.Request, trustedProxies []netip.Prefix) string {
	address := clientAddress(r, trustedProxies)
	addr, err := netip.ParseAddr(address)
	if err != nil || !addr.Is6() {
		return address
	}
	return netip.PrefixFrom(addr, 64).Masked().String()
}

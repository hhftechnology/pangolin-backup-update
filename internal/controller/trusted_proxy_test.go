package controller

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestParseTrustedProxiesRefusesUnboundedTrust(t *testing.T) {
	got, err := ParseTrustedProxies(" 10.0.0.0/8, ,172.16.0.0/12, ::ffff:192.0.2.7 ,2400:cb00::/32, 10.1.2.3/16")
	if err != nil || len(got) != 5 {
		t.Fatalf("bounded list: %v %v", got, err)
	}
	if got[2].String() != "192.0.2.7/32" || got[4].String() != "10.1.0.0/16" {
		t.Fatalf("not normalized: %v", got)
	}
	if got, err := ParseTrustedProxies("  "); err != nil || got != nil {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, bad := range []string{
		"0.0.0.0/0", "::/0", "0.0.0.0/1", "128.0.0.0/1", "1.0.0.0/7", "2000::/3", "2001::/31",
		"::ffff:0.0.0.0/96", "::ffff:0.0.0.0/80", "0.0.0.0", "::", "224.0.0.1", "ff02::1",
		"fe80::1%eth0", "10.0.0.0/33", "nope", "10.0.0.0/8,0.0.0.0/0",
		strings.Repeat("10.0.0.1,", 17),
	} {
		if got, err := ParseTrustedProxies(bad); err == nil {
			t.Fatalf("%q accepted as %v", bad, got)
		}
	}
	if validTrustedProxies([]netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}) ||
		!validTrustedProxies([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}) {
		t.Fatal("validTrustedProxies disagrees with the parser")
	}
}

// A controller built with unbounded trust is refused even when the list
// did not come through ParseTrustedProxies.
func TestWithSettingsRefusesUnboundedTrust(t *testing.T) {
	_, err := WithSettings(files, Overview{}, secret, "", testHTTPState(t), InventoryOptions{
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")},
	})
	if err == nil || !strings.Contains(err.Error(), "PABU_TRUSTED_PROXIES") {
		t.Fatalf("unbounded trust accepted: %v", err)
	}
}

func TestClientAddressReadsOnlyTrustedHops(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/32")}
	req := func(remote string, forwarded ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://controller.example.org/", nil)
		r.RemoteAddr = remote
		for _, v := range forwarded {
			r.Header.Add("X-Forwarded-For", v)
		}
		return r
	}
	for name, c := range map[string]struct {
		r    *http.Request
		want string
	}{
		"forged left entries ignored":   {req("10.0.0.2:1", "1.1.1.1, 2.2.2.2, 198.51.100.7"), "198.51.100.7"},
		"two header lines read in full": {req("10.0.0.2:1", "1.1.1.1", "198.51.100.7, 10.0.0.9"), "198.51.100.7"},
		"garbage stops at nearest":      {req("10.0.0.2:1", "198.51.100.7, not-an-ip, 10.0.0.9"), "10.0.0.9"},
		"garbage at the end":            {req("10.0.0.2:1", "198.51.100.7, bogus"), "10.0.0.2"},
		"zone refused":                  {req("10.0.0.2:1", "fe80::1%eth0"), "10.0.0.2"},
		"no header":                     {req("10.0.0.2:1"), "10.0.0.2"},
		"chain too long":                {req("10.0.0.2:1", strings.Repeat("10.0.0.3,", 16)+"198.51.100.7"), "10.0.0.2"},
		"chain too large":               {req("10.0.0.2:1", strings.Repeat(" ", 1100)+"198.51.100.7"), "10.0.0.2"},
		"untrusted peer header ignored": {req("203.0.113.5:1", "10.0.0.9"), "203.0.113.5"},
		"ipv6 proxy and client":         {req("[fd00::2]:1", "2001:db8::77"), "2001:db8::77"},
		"mapped client unmapped":        {req("10.0.0.2:1", "::ffff:198.51.100.7"), "198.51.100.7"},
		"all hops trusted":              {req("10.0.0.2:1", "10.0.0.8, 10.0.0.9"), "10.0.0.8"},
	} {
		if got := clientAddress(c.r, proxies); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
	// Authorization sees which answers are only the nearest-proxy fallback.
	for name, c := range map[string]struct {
		r        *http.Request
		want     string
		resolved bool
	}{
		"public client":     {req("10.0.0.2:1", "1.1.1.1, 198.51.100.7"), "198.51.100.7", true},
		"all hops trusted":  {req("10.0.0.2:1", "10.0.0.8, 10.0.0.9"), "10.0.0.8", true},
		"untrusted peer":    {req("203.0.113.5:1", "10.0.0.9"), "203.0.113.5", true},
		"17 hops":           {req("10.0.0.2:1", strings.Repeat("10.0.0.2, ", 16)+"198.51.100.7"), "10.0.0.2", false},
		"too large":         {req("10.0.0.2:1", strings.Repeat(" ", 1100)+"198.51.100.7"), "10.0.0.2", false},
		"garbage mid-chain": {req("10.0.0.2:1", "198.51.100.7, bogus, 10.0.0.9"), "10.0.0.9", false},
		"zone":              {req("10.0.0.2:1", "fe80::1%eth0"), "10.0.0.2", false},
		"no header":         {req("10.0.0.2:1"), "10.0.0.2", false},
	} {
		got, resolved := resolvedClientAddress(c.r, proxies)
		if got.String() != c.want || resolved != c.resolved {
			t.Errorf("%s: got %v %v, want %s %v", name, got, resolved, c.want, c.resolved)
		}
	}
	if _, resolved := resolvedClientAddress(req("not-an-address"), proxies); resolved {
		t.Error("an unreadable peer resolved")
	}
	if got := limiterIdentity(req("[2001:db8::1]:1"), nil); got != "2001:db8::/64" {
		t.Fatalf("ipv6 identity %q", got)
	}
	if got := limiterIdentity(req("198.51.100.7:1"), nil); got != "198.51.100.7" {
		t.Fatalf("ipv4 identity %q", got)
	}
}

// F02: a client behind a trusted proxy cannot get a fresh sign-in allowance
// by forging X-Forwarded-For, by switching between Basic and browser
// sign-in, by moving within its IPv6 /64, or by guessing in parallel.
func TestSignInLimitHoldsAgainstForgedForwarding(t *testing.T) {
	const origin = "https://pabu.example"
	proxies, err := ParseTrustedProxies("10.0.0.0/8, fd00::/32")
	if err != nil {
		t.Fatal(err)
	}
	h, err := WithSettings(files, Overview{}, secret, origin, testHTTPState(t), InventoryOptions{TrustedProxies: proxies})
	if err != nil {
		t.Fatal(err)
	}
	guess := func(remote, forwarded string, basic bool, n int) int {
		var code int
		if basic {
			r := httptest.NewRequest(http.MethodGet, origin+"/api/v1/overview", nil)
			r.RemoteAddr = remote
			r.Header.Set("X-Forwarded-For", forwarded)
			r.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("operator:wrong-"+strconv.Itoa(n))))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			code = w.Code
		} else {
			c := sessionClient{t: t, h: h, origin: origin, remote: remote}
			code = c.login("wrong-"+strconv.Itoa(n), func(r *http.Request) {
				r.Header.Set("X-Forwarded-For", forwarded)
				r.Header.Set("X-Forwarded-Proto", "https")
				r.Header.Set("X-Forwarded-Host", "pabu.example")
			}).Code
		}
		return code
	}
	// The real client is 198.51.100.7; the proxy appends it after whatever
	// the client sent, and the client sends a new forged entry each time.
	limited := 0
	for n := range 20 {
		forged := "203.0.113." + strconv.Itoa(n) + ", 198.51.100.7"
		if code := guess("10.0.0.2:4000", forged, n%2 == 0, n); code == http.StatusTooManyRequests {
			limited++
		} else if code != http.StatusUnauthorized {
			t.Fatalf("guess %d answered %d", n, code)
		}
	}
	if limited < 9 {
		t.Fatalf("forged forwarding kept a fresh allowance: only %d of 20 guesses limited", limited)
	}
	// Another client behind the same proxy still has its own allowance.
	if code := guess("10.0.0.2:4000", "198.51.100.8", false, 0); code != http.StatusUnauthorized {
		t.Fatalf("an unrelated client was limited: %d", code)
	}
	// A direct client's own forwarding header is ignored.
	for n := range 12 {
		guess("203.0.113.50:4000", "198.51.100."+strconv.Itoa(100+n), true, n)
	}
	if code := guess("203.0.113.50:4000", "198.51.100.250", true, 99); code != http.StatusTooManyRequests {
		t.Fatalf("direct client escaped the limit with a forged header: %d", code)
	}
	// IPv6: moving within one /64 shares one allowance.
	limited = 0
	for n := range 14 {
		if guess("[fd00::2]:4000", "2001:db8:5::"+strconv.FormatInt(int64(n+1), 16), false, n) == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited < 3 {
		t.Fatalf("IPv6 addresses in one /64 each got their own allowance: %d limited", limited)
	}
	// Parallel guesses spend one allowance: at most the burst gets a 401.
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for n := range 50 {
		wg.Go(func() {
			if guess("10.0.0.3:4000", "198.51.100.77", n%2 == 0, n) == http.StatusUnauthorized {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if got := allowed.Load(); got > 10 {
		t.Fatalf("parallel guesses got %d attempts, the burst is 10", got)
	}
}

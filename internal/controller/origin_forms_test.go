package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// IPv6 origins: one address has many spellings (case, zero runs, IPv4-mapped
// dotted or hex). The controller writes every origin it compares in the one
// form a browser sends, so any spelling of the configured address works for
// sign-in, settings changes, notification setup and the host check, and any
// other address is still refused. CodeRabbit's fifth and sixth reviews of #65.

// Loopback spellings of http://[::1]:8088 and of the IPv4-mapped loopback.
var (
	loopbackV6Spellings = []string{
		"http://[::1]:8088",
		"http://[0:0:0:0:0:0:0:1]:8088",
		"http://[0000:0000:0000:0000:0000:0000:0000:0001]:8088",
		"http://[0::1]:8088",
	}
	mappedV6Spellings = []string{
		"http://[::ffff:7f00:1]:8088",
		"http://[::ffff:127.0.0.1]:8088",
		"http://[::FFFF:7F00:1]:8088",
		"http://[0:0:0:0:0:FFFF:7f00:0001]:8088",
	}
	publicV6Spellings = []string{
		"https://[2001:db8::1]:8443",
		"https://[2001:DB8::1]:8443",
		"https://[2001:Db8:0:0:0:0:0:1]:8443",
		"https://[2001:0DB8:0000:0000:0000:0000:0000:0001]:8443",
	}
)

func TestCanonicalOriginString(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		// Hostnames and IPv4: lowercase host, no default port.
		"https://pabu.example":           "https://pabu.example",
		"https://PABU.Example:443":       "https://pabu.example",
		"http://127.0.0.1:80":            "http://127.0.0.1",
		"http://localhost:8088":          "http://localhost:8088",
		"https://192.168.1.10:8443":      "https://192.168.1.10:8443",
		"  https://pabu.example:8443  ":  "https://pabu.example:8443",
		"https://pabu.example:8443/path": "https://pabu.example:8443",
		// IPv6: every spelling of one address comes out the same.
		"http://[::1]:8088":                                     "http://[::1]:8088",
		"http://[0:0:0:0:0:0:0:1]:8088":                         "http://[::1]:8088",
		"http://[0000:0000:0000:0000:0000:0000:0000:0001]:8088": "http://[::1]:8088",
		"http://[0:0:0:0:0:0:0:1]":                              "http://[::1]",
		"http://[::1]:80":                                       "http://[::1]",
		"https://[::1]:443":                                     "https://[::1]",
		"http://[::ffff:127.0.0.1]:8088":                        "http://[::ffff:7f00:1]:8088",
		"http://[::FFFF:7F00:1]":                                "http://[::ffff:7f00:1]",
		"https://[2001:DB8::1]":                                 "https://[2001:db8::1]",
		"https://[2001:Db8:0:0:0:0:0:1]:8443":                   "https://[2001:db8::1]:8443",
		"https://[2001:db8:0:0:1:0:0:1]":                        "https://[2001:db8::1:0:0:1]",
		"https://[FE80:0:0:0:0:0:0:1]:8443":                     "https://[fe80::1]:8443",
		"https://[2001:db8:0:1:1:1:1:1]":                        "https://[2001:db8:0:1:1:1:1:1]",
		// Not an http(s) origin.
		"ftp://pabu.example": "",
		"pabu.example":       "",
		"https://":           "",
		"":                   "",
	} {
		if got := canonicalOriginString(in); got != want {
			t.Errorf("canonicalOriginString(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWhatwgIPv6(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"::1":                  "::1",
		"0:0:0:0:0:0:0:0":      "::",
		"1:0:0:2:0:0:0:3":      "1:0:0:2::3",
		"1:0:0:2:0:0:3:4":      "1::2:0:0:3:4",
		"2001:db8:0:1:1:1:1:1": "2001:db8:0:1:1:1:1:1",
		"::ffff:127.0.0.1":     "::ffff:7f00:1",
		"fe80:0:0:0:0:0:0:1":   "fe80::1",
		"1:2:3:4:5:6:7:0":      "1:2:3:4:5:6:7:0",
		"1:2:3:4:5:6:0:0":      "1:2:3:4:5:6::",
		"2001:DB8::ABCD":       "2001:db8::abcd",
	} {
		if got := whatwgIPv6(netipMust(t, in)); got != want {
			t.Errorf("whatwgIPv6(%s) = %s, want %s", in, got, want)
		}
	}
}

// exactOrigin stays exact about everything but the spelling of an IPv6
// address (F05): scheme case, a path, a trailing slash or a default port is
// still refused.
func TestExactOriginIPv6Spellings(t *testing.T) {
	t.Parallel()
	for _, set := range [][]string{loopbackV6Spellings, mappedV6Spellings, publicV6Spellings} {
		want := canonicalOriginString(set[0])
		for _, header := range set {
			if got, ok := exactOrigin(header); !ok || got != want {
				t.Errorf("exactOrigin(%q) = %q, %v; want %q, true", header, got, ok, want)
			}
		}
	}
	for _, header := range []string{
		"HTTPS://[2001:db8::1]:8443",
		"https://[2001:DB8::1]:8443/",
		"https://[2001:db8::1]:8443/path",
		"https://[2001:db8::1]:443",
		"https://[2001:DB8::1]:443",
		"http://[::1]:80",
		"https://Pabu.Example",
		"https://pabu.example:443",
		"https://user@[2001:db8::1]",
		"https://[2001:db8::zz]",
		"https://[2001:db8::1",
		"null",
		"",
	} {
		if got, ok := exactOrigin(header); ok {
			t.Errorf("exactOrigin(%q) accepted as %q", header, got)
		}
	}
}

// A browser writes a port in plain decimal from 1 to 65535, so a configured
// port it can never send is refused at startup instead of leaving a sign-in
// that cannot match (CodeRabbit, seventh review of #65).
func TestOriginPortsMustBeBrowserForm(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{
		"https://pabu.example:1", "https://pabu.example:8443", "https://pabu.example:65535",
		"https://pabu.example:443", "http://127.0.0.1:80", "http://[::1]:8088", "https://[2001:DB8::1]:8443",
	} {
		if !ValidOrigin(origin) {
			t.Errorf("valid port refused: %s", origin)
		}
	}
	for _, origin := range []string{
		"https://pabu.example:0", "https://pabu.example:08443", "https://pabu.example:00443",
		"https://pabu.example:65536", "https://pabu.example:99999", "https://pabu.example:123456789012",
		"http://127.0.0.1:08088", "http://[::1]:0", "https://[2001:db8::1]:08443", "https://pabu.example:+443",
	} {
		if ValidOrigin(origin) {
			t.Errorf("port a browser never sends accepted: %s", origin)
		}
		if _, err := WithSettings(files, Overview{}, secret, origin, testHTTPState(t)); err == nil {
			t.Errorf("controller started with %s", origin)
		}
	}
}

// Every spelling of a configured IPv6 origin starts, reports the browser form
// as the address to open, and accepts every spelling of the same address on
// sign-in, settings changes and notification setup, whichever spelling the
// request address uses. Another address is refused on each.
func TestIPv6OriginSpellingsOnLoopback(t *testing.T) {
	for _, set := range [][]string{loopbackV6Spellings, mappedV6Spellings} {
		browser := set[0]
		wrong := strings.Replace(browser, "]:8088", "]:9099", 1)
		for _, configured := range set {
			if !ValidOrigin(configured) {
				t.Fatalf("%s should start", configured)
			}
			h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, configured, testHTTPState(t))
			if err != nil {
				t.Fatal(err)
			}
			for _, host := range set {
				for _, origin := range append(append([]string{}, set...), wrong) {
					want := http.StatusOK
					if origin == wrong {
						want = http.StatusForbidden
					}
					checkEveryOriginRoute(t, h, host, origin, "127.0.0.1:4000", nil, want,
						"configured "+configured+", host "+host+", Origin "+origin)
				}
			}
			c := sessionClient{t: t, h: h, origin: browser, remote: "127.0.0.1:4000"}
			w := c.login(secret, func(r *http.Request) { r.Header.Set("Origin", wrong) })
			var hint struct {
				ExpectedOrigin string `json:"expectedOrigin"`
			}
			if w.Code != http.StatusForbidden || json.Unmarshal(w.Body.Bytes(), &hint) != nil || hint.ExpectedOrigin != browser {
				t.Errorf("configured %s: wrong origin answered %d with hint %q, want %q", configured, w.Code, hint.ExpectedOrigin, browser)
			}
		}
	}
}

// With no origin configured, a loopback request is checked against its own
// address, also when that address and the Origin header spell it differently.
func TestIPv6SpellingsWithoutConfiguredOrigin(t *testing.T) {
	h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, "", testHTTPState(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range loopbackV6Spellings {
		for _, origin := range loopbackV6Spellings {
			checkEveryOriginRoute(t, h, host, origin, "127.0.0.1:4000", nil, http.StatusOK, "host "+host+", Origin "+origin)
		}
		checkEveryOriginRoute(t, h, host, "http://[::1]:9099", "127.0.0.1:4000", nil, http.StatusForbidden, "host "+host+", other port")
	}
}

// Behind a trusted proxy, a public IPv6 origin in any spelling passes the host
// check before sign-in, and the forwarded host and the Origin header may each
// use any spelling. Another address is refused by the host check.
func TestIPv6OriginSpellingsBehindTrustedProxy(t *testing.T) {
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	browser := publicV6Spellings[0]
	for _, configured := range publicV6Spellings {
		if !ValidOrigin(configured) {
			t.Fatalf("%s should start", configured)
		}
		h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, configured, testHTTPState(t), InventoryOptions{TrustedProxies: proxies})
		if err != nil {
			t.Fatal(err)
		}
		for _, forwarded := range publicV6Spellings {
			fhost := strings.TrimPrefix(forwarded, "https://")
			for _, origin := range publicV6Spellings {
				checkEveryOriginRoute(t, h, browser, origin, "10.0.0.2:4000", proxyHeaders(fhost), http.StatusOK,
					"configured "+configured+", forwarded "+fhost+", Origin "+origin)
			}
		}
		c := sessionClient{t: t, h: h, origin: browser, remote: "10.0.0.2:4000"}
		w := c.login(secret, proxyHeaders("[2001:db8::2]:8443"))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Request host does not match") || !strings.Contains(w.Body.String(), browser) {
			t.Errorf("configured %s: other forwarded host answered %d %s", configured, w.Code, w.Body)
		}
	}
}

// CodeRabbit, fifth review of #65: with a trusted proxy, the host check
// before sign-in compared the effective origin, which drops a default port,
// with the raw setting, so "https://pabu.example:443" refused its own browser.
func TestDefaultPortOriginBehindTrustedProxy(t *testing.T) {
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	h, err := WithSettings(files, Overview{}, secret, "https://pabu.example:443", testHTTPState(t), InventoryOptions{TrustedProxies: proxies})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		want int
	}{
		{"pabu.example", http.StatusOK},
		{"other.example", http.StatusForbidden},
	} {
		c := sessionClient{t: t, h: h, origin: "https://pabu.example", remote: "10.0.0.2:4000"}
		w := c.login(secret, proxyHeaders(tc.host))
		if w.Code != tc.want {
			t.Fatalf("forwarded host %s: sign-in %d, want %d: %s", tc.host, w.Code, tc.want, w.Body)
		}
	}
}

func proxyHeaders(host string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "192.168.1.50")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-Host", host)
	}
}

// checkEveryOriginRoute sends one request with the given address, Origin and
// client to each route that checks the origin: browser sign-in, a settings
// change (Basic auth) and the notification setup review (Basic auth).
func checkEveryOriginRoute(t *testing.T, h http.Handler, base, origin, remote string, change func(*http.Request), want int, label string) {
	t.Helper()
	c := sessionClient{t: t, h: h, origin: base, remote: remote}
	if w := c.login(secret, func(r *http.Request) {
		if change != nil {
			change(r)
		}
		r.Header.Set("Origin", origin)
	}); w.Code != want {
		t.Errorf("%s: sign-in %d, want %d: %s", label, w.Code, want, w.Body)
	}
	for _, route := range []struct{ method, path, body string }{
		{"PUT", "/api/v1/settings", `{"project":"pangolin","backupDirectory":"/data/backups","expected":{"project":"pangolin","backupDirectory":"/data/backups"}}`},
		{"POST", "/api/v1/notification-setup/review", `{"endpoint":"https://receiver.example/private-path","pinnedIP":"1.1.1.1","preset":"slack"}`},
	} {
		r := httptest.NewRequest(route.method, base+route.path, strings.NewReader(route.body))
		r.RemoteAddr = remote
		r.SetBasicAuth("operator", secret)
		r.Header.Set("Content-Type", "application/json")
		if change != nil {
			change(r)
		}
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s: %s %s %d, want %d: %s", label, route.method, route.path, w.Code, want, w.Body)
		}
	}
}

func netipMust(t *testing.T, s string) netip.Addr {
	t.Helper()
	addr, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatal(err)
	}
	return addr
}

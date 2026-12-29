package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// CodeRabbit, fifth review of #65: an IPv6 origin written in a form a
// browser never sends still starts, so sign-in must accept the browser's
// form of it, and scripts that send the configured spelling keep working.
func TestConfiguredIPv6OriginAcceptsBrowserForm(t *testing.T) {
	for _, tc := range []struct{ configured, browser string }{
		{"http://[0:0:0:0:0:0:0:1]:8088", "http://[::1]:8088"},
		{"http://[0:0:0:0:0:0:0:1]", "http://[::1]"},
		{"http://[::ffff:127.0.0.1]:8088", "http://[::ffff:7f00:1]:8088"},
		{"https://[2001:DB8::1]", "https://[2001:db8::1]"},
		{"https://[2001:db8:0:0:0:0:0:1]:8443", "https://[2001:db8::1]:8443"},
	} {
		if !ValidOrigin(tc.configured) {
			t.Fatalf("%s should still start", tc.configured)
		}
		if got := browserOriginString(tc.configured); got != tc.browser {
			t.Fatalf("browserOriginString(%q) = %q, want %q", tc.configured, got, tc.browser)
		}
		h, err := WithSettings(files, Overview{}, secret, tc.configured, testHTTPState(t))
		if err != nil {
			t.Fatal(err)
		}
		for _, sent := range []string{tc.browser, canonicalOriginString(tc.configured)} {
			c := sessionClient{t: t, h: h, origin: tc.browser, remote: "127.0.0.1:4000"}
			w := c.login(secret, func(r *http.Request) { r.Header.Set("Origin", sent) })
			if w.Code != http.StatusOK {
				t.Fatalf("configured %s, Origin %s: sign-in %d %s", tc.configured, sent, w.Code, w.Body)
			}
		}
		c := sessionClient{t: t, h: h, origin: tc.browser, remote: "127.0.0.1:4000"}
		w := c.login(secret, func(r *http.Request) { r.Header.Set("Origin", "http://[::2]:8088") })
		var hint struct {
			ExpectedOrigin string `json:"expectedOrigin"`
		}
		if w.Code != http.StatusForbidden || json.Unmarshal(w.Body.Bytes(), &hint) != nil || hint.ExpectedOrigin != tc.browser {
			t.Fatalf("configured %s: wrong origin answered %d with hint %q", tc.configured, w.Code, hint.ExpectedOrigin)
		}
	}
}

func TestWhatwgIPv6(t *testing.T) {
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
	} {
		if got := whatwgIPv6(netipMust(t, in)); got != want {
			t.Errorf("whatwgIPv6(%s) = %s, want %s", in, got, want)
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
		w := c.login(secret, func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "192.168.1.50")
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-Host", tc.host)
		})
		if w.Code != tc.want {
			t.Fatalf("forwarded host %s: sign-in %d, want %d: %s", tc.host, w.Code, tc.want, w.Body)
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

// CodeRabbit, sixth review of #65: an expanded IPv6 origin must work the same
// way for settings changes, notification setup and the host check behind a
// trusted proxy as it does for sign-in, in either spelling.
func TestExpandedIPv6OriginOnEveryCheck(t *testing.T) {
	const configured = "http://[0:0:0:0:0:0:0:1]:8088"
	spellings := []string{"http://[::1]:8088", configured}
	const wrong = "http://[::2]:8088"
	defaults := Overview{Project: "pangolin", BackupDirectory: "/data/backups"}
	const settingsBody = `{"project":"pabu-lab","backupDirectory":"/data/backups","expected":{"project":"pangolin","backupDirectory":"/data/backups"}}`
	const review = `{"endpoint":"https://receiver.example/private-path","pinnedIP":"1.1.1.1","preset":"slack"}`

	send := func(h http.Handler, method, url, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:4000"
		r.SetBasicAuth("operator", secret)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, host := range spellings {
		for _, origin := range append(append([]string{}, spellings...), wrong) {
			want := http.StatusOK
			if origin == wrong {
				want = http.StatusForbidden
			}
			h, err := WithSettings(files, defaults, secret, configured, testHTTPState(t))
			if err != nil {
				t.Fatal(err)
			}
			if w := send(h, "PUT", host+"/api/v1/settings", origin, settingsBody); w.Code != want {
				t.Errorf("settings change, host %s, Origin %s: %d, want %d: %s", host, origin, w.Code, want, w.Body)
			}
			if w := send(h, "POST", host+"/api/v1/notification-setup/review", origin, review); w.Code != want {
				t.Errorf("notification review, host %s, Origin %s: %d, want %d: %s", host, origin, w.Code, want, w.Body)
			}
		}
	}

	// The host check before sign-in runs only for a non-loopback host behind
	// a trusted proxy.
	proxies, err := ParseTrustedProxies("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	const public = "https://[2001:db8:0:0:0:0:0:1]:8443"
	h, err := WithSettings(files, Overview{}, secret, public, testHTTPState(t), InventoryOptions{TrustedProxies: proxies})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		forwarded string
		want      int
	}{
		{"[2001:db8::1]:8443", http.StatusOK},
		{"[2001:db8:0:0:0:0:0:1]:8443", http.StatusOK},
		{"[2001:db8::2]:8443", http.StatusForbidden},
	} {
		c := sessionClient{t: t, h: h, origin: "https://[2001:db8::1]:8443", remote: "10.0.0.2:4000"}
		w := c.login(secret, func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", "192.168.1.50")
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("X-Forwarded-Host", tc.forwarded)
		})
		if w.Code != tc.want {
			t.Errorf("forwarded host %s: sign-in %d, want %d: %s", tc.forwarded, w.Code, tc.want, w.Body)
		}
	}
}

package controller

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// F04: two controllers on one hostname and different ports keep separate
// sessions. The browser sends both cookies to both (cookies ignore ports);
// each controller reads only its own, so signing in or out of one leaves
// the other signed in.
func TestControllersOnOneHostKeepSeparateSessions(t *testing.T) {
	type controller struct {
		c    sessionClient
		name string
	}
	newController := func(origin, remote string) controller {
		h, err := WithSettings(files, Overview{}, secret, origin, testHTTPState(t))
		if err != nil {
			t.Fatal(err)
		}
		return controller{c: sessionClient{t: t, h: h, origin: origin, remote: remote}}
	}
	for name, pair := range map[string][2]string{
		"https default and 8443": {"https://pabu.example", "https://pabu.example:8443"},
		"https two ports":        {"https://pabu.example:9443", "https://pabu.example:8443"},
		"loopback two ports":     {"http://127.0.0.1:8080", "http://127.0.0.1:8081"},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := newController(pair[0], "198.51.100.8:4000"), newController(pair[1], "198.51.100.8:4000")
			var jar []*http.Cookie
			withJar := func(r *http.Request) {
				for _, c := range jar {
					r.AddCookie(c)
				}
			}
			for _, side := range []*controller{&a, &b} {
				w := side.c.login(secret, withJar)
				cookie := sessionCookie(t, w)
				side.name = cookie.Name
				jar = append(jar, cookie)
			}
			if a.name == b.name {
				t.Fatalf("both controllers use cookie %s", a.name)
			}
			if !strings.HasPrefix(a.name, "__Host-") && strings.HasPrefix(pair[0], "https://") {
				t.Fatalf("lost the __Host- prefix: %s", a.name)
			}
			for _, side := range []controller{a, b} {
				if w := side.c.do(http.MethodGet, "/api/v1/session", "", withJar); w.Code != http.StatusOK {
					t.Fatalf("%s signed out by the other controller's sign-in: %d", side.c.origin, w.Code)
				}
			}
			if w := b.c.do(http.MethodPost, "/api/v1/logout", "", func(r *http.Request) {
				withJar(r)
				r.Header.Set("Origin", b.c.origin)
			}); w.Code != http.StatusOK {
				t.Fatalf("logout %d", w.Code)
			}
			if w := a.c.do(http.MethodGet, "/api/v1/session", "", withJar); w.Code != http.StatusOK {
				t.Fatalf("signing out of %s signed out %s: %d", b.c.origin, a.c.origin, w.Code)
			}
			if w := b.c.do(http.MethodGet, "/api/v1/session", "", withJar); w.Code != http.StatusUnauthorized {
				t.Fatalf("%s kept its revoked session: %d", b.c.origin, w.Code)
			}
		})
	}
	// The standard deployment keeps its cookie name, so nobody signs in again.
	std := newController("https://pabu.example", "198.51.100.8:4000")
	if name := sessionCookie(t, std.c.login(secret, nil)).Name; name != sessionCookieSecure {
		t.Fatalf("default-port cookie renamed to %s", name)
	}
}

// F05: the Origin header must be exactly what a browser sends. Variants a
// normalizer would accept are refused for sign-in, for session changes and
// for Basic changes; foreign, missing, null and repeated origins stay refused.
func TestOriginContractIsExact(t *testing.T) {
	const origin = "https://pabu.example"
	h, err := WithSettings(files, Overview{}, secret, origin, testHTTPState(t))
	if err != nil {
		t.Fatal(err)
	}
	c := sessionClient{t: t, h: h, origin: origin, remote: "198.51.100.9:4000"}
	cookie := sessionCookie(t, c.login(secret, nil))
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("operator:"+secret))
	for _, bad := range []string{
		"HTTPS://pabu.example", "https://PABU.example", "https://pabu.example/", "https://pabu.example:443",
		"https://pabu.example.", "https://attacker.example", "null", "", " https://pabu.example",
	} {
		set := func(r *http.Request) { r.Header.Set("Origin", bad) }
		if w := c.login(secret, set); w.Code != http.StatusForbidden {
			t.Errorf("sign-in from %q answered %d", bad, w.Code)
		}
		if w := c.do(http.MethodPut, "/api/v1/settings", `{"project":"other"}`, func(r *http.Request) { withCookie(cookie)(r); set(r) }); w.Code != http.StatusForbidden {
			t.Errorf("session change from %q answered %d", bad, w.Code)
		}
		if w := c.do(http.MethodPost, "/api/v1/notification-test", "", func(r *http.Request) { r.Header.Set("Authorization", basic); set(r) }); w.Code != http.StatusForbidden {
			t.Errorf("Basic change from %q answered %d", bad, w.Code)
		}
	}
	if w := c.do(http.MethodPut, "/api/v1/settings", `{"project":"other"}`, func(r *http.Request) {
		withCookie(cookie)(r)
		r.Header.Add("Origin", origin)
		r.Header.Add("Origin", origin)
	}); w.Code != http.StatusForbidden {
		t.Errorf("repeated Origin answered %d", w.Code)
	}
	if got, ok := exactOrigin(origin); !ok || got != origin {
		t.Fatal("exact origin refused")
	}
}

// F06: a change made with a session cookie needs both the exact Origin and
// the dashboard's X-Requested-With header. A script uses HTTP Basic and
// must still send the controller's exact Origin with a change.
func TestSessionChangesNeedTheDashboardHeader(t *testing.T) {
	const origin = "https://pabu.example"
	h, err := WithSettings(files, Overview{}, secret, origin, testHTTPState(t))
	if err != nil {
		t.Fatal(err)
	}
	c := sessionClient{t: t, h: h, origin: origin, remote: "198.51.100.10:4000"}
	cookie := sessionCookie(t, c.login(secret, nil))
	put := func(change func(*http.Request)) int {
		r := httptest.NewRequest(http.MethodPut, origin+"/api/v1/settings", strings.NewReader(`{"project":"other"}`))
		r.RemoteAddr = c.remote
		r.Header.Set("Content-Type", "application/json")
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	session := func(r *http.Request) {
		r.AddCookie(cookie)
		r.Header.Set("Origin", origin)
	}
	if code := put(session); code != http.StatusForbidden {
		t.Fatalf("session change without the dashboard header answered %d", code)
	}
	if code := put(func(r *http.Request) { session(r); r.Header.Set(uiClientHeader, "XMLHttpRequest") }); code != http.StatusForbidden {
		t.Fatalf("session change with another header value answered %d", code)
	}
	if code := put(func(r *http.Request) {
		session(r)
		r.Header.Add(uiClientHeader, uiClientValue)
		r.Header.Add(uiClientHeader, uiClientValue)
	}); code != http.StatusForbidden {
		t.Fatalf("session change with a repeated header answered %d", code)
	}
	if code := put(func(r *http.Request) { session(r); r.Header.Set(uiClientHeader, uiClientValue) }); code == http.StatusForbidden {
		t.Fatalf("dashboard change refused: %d", code)
	}
	// Reading with a session needs neither.
	if w := c.do(http.MethodGet, "/api/v1/session", "", func(r *http.Request) { r.Header.Del(uiClientHeader); r.AddCookie(cookie) }); w.Code != http.StatusOK {
		t.Fatalf("session read %d", w.Code)
	}
	basic := func(r *http.Request) { r.SetBasicAuth("operator", secret) }
	if code := put(basic); code != http.StatusForbidden {
		t.Fatalf("Basic change without Origin answered %d", code)
	}
	if code := put(func(r *http.Request) { basic(r); r.Header.Set("Origin", origin) }); code == http.StatusForbidden {
		t.Fatalf("Basic change with the exact Origin refused: %d", code)
	}
}

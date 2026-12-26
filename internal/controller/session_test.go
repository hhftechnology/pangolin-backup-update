package controller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type sessionClient struct {
	t      *testing.T
	h      http.Handler
	origin string
	remote string
}

func (c sessionClient) do(method, path, body string, change func(*http.Request)) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, c.origin+path, strings.NewReader(body))
	r.RemoteAddr = c.remote
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set(uiClientHeader, uiClientValue)
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func (c sessionClient) login(password string, change func(*http.Request)) *httptest.ResponseRecorder {
	c.t.Helper()
	body, _ := json.Marshal(map[string]string{"password": password})
	return c.do(http.MethodPost, "/api/v1/login", string(body), func(r *http.Request) {
		r.Header.Set("Origin", c.origin)
		if change != nil {
			change(r)
		}
	})
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range w.Result().Cookies() {
		if strings.HasPrefix(cookie.Name, sessionCookieSecure) || strings.HasPrefix(cookie.Name, sessionCookiePlain) {
			return cookie
		}
	}
	t.Fatalf("no session cookie in %v", w.Header())
	return nil
}

func withCookie(cookie *http.Cookie) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value}) }
}

func TestBrowserSessionSignInUseAndSignOut(t *testing.T) {
	const origin = "https://pabu.example"
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	store, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, origin, store)
	if err != nil {
		t.Fatal(err)
	}
	c := sessionClient{t: t, h: h, origin: origin, remote: "198.51.100.7:4000"}

	// The sign-in page is public; private data is not.
	if w := c.do(http.MethodGet, "/", "", nil); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("sign-in page %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w := c.do(http.MethodGet, "/api/v1/overview", "", nil); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("dashboard request without a session: %d challenge=%q", w.Code, w.Header().Get("WWW-Authenticate"))
	}

	w := c.login(secret, nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("sign in %d %s", w.Code, w.Body)
	}
	cookie := sessionCookie(t, w)
	if cookie.Name != sessionCookieSecure || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode ||
		cookie.Path != "/" || cookie.Domain != "" || cookie.MaxAge != int(sessionAbsoluteLifetime/time.Second) {
		t.Fatalf("cookie attributes %+v", cookie)
	}
	w = c.do(http.MethodGet, "/api/v1/session", "", withCookie(cookie))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"method":"session"`) || !strings.Contains(w.Body.String(), `"expiresAt"`) {
		t.Fatalf("session %d %s", w.Code, w.Body)
	}
	if w := c.do(http.MethodGet, "/api/v1/overview", "", withCookie(cookie)); w.Code != http.StatusOK {
		t.Fatalf("overview with session %d", w.Code)
	}

	// CSRF: a change with the session cookie needs the controller's own Origin.
	put := `{"project":"pangolin-two","backupDirectory":"/data/backups","expected":{"project":"pangolin","backupDirectory":"/data/backups"}}`
	if w := c.do(http.MethodPut, "/api/v1/settings", put, withCookie(cookie)); w.Code != http.StatusForbidden {
		t.Fatalf("change without Origin %d", w.Code)
	}
	if w := c.do(http.MethodPut, "/api/v1/settings", put, func(r *http.Request) {
		withCookie(cookie)(r)
		r.Header.Set("Origin", "https://attacker.example")
	}); w.Code != http.StatusForbidden {
		t.Fatalf("change from another site %d", w.Code)
	}
	if w := c.do(http.MethodPut, "/api/v1/settings", put, func(r *http.Request) {
		withCookie(cookie)(r)
		r.Header.Set("Origin", origin)
	}); w.Code != http.StatusOK {
		t.Fatalf("change from the dashboard %d %s", w.Code, w.Body)
	}

	// The session survives a controller restart because only its hash is stored.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	h, err = WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, origin, store)
	if err != nil {
		t.Fatal(err)
	}
	c.h = h
	if w := c.do(http.MethodGet, "/api/v1/session", "", withCookie(cookie)); w.Code != http.StatusOK {
		t.Fatalf("session after restart %d", w.Code)
	}

	// Signing in again with an old cookie replaces it (no session fixation).
	w = c.login(secret, withCookie(cookie))
	fresh := sessionCookie(t, w)
	if fresh.Value == cookie.Value {
		t.Fatal("sign in reused the presented session id")
	}
	if w := c.do(http.MethodGet, "/api/v1/session", "", withCookie(cookie)); w.Code != http.StatusUnauthorized {
		t.Fatalf("pre-sign-in session still works: %d", w.Code)
	}

	// Sign out revokes the session on the server and expires the cookie.
	w = c.do(http.MethodPost, "/api/v1/logout", "", func(r *http.Request) {
		withCookie(fresh)(r)
		r.Header.Set("Origin", origin)
	})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"revoked":true`) || w.Header().Get("Clear-Site-Data") != `"cache"` {
		t.Fatalf("logout %d %s", w.Code, w.Body)
	}
	if expired := sessionCookie(t, w); expired.MaxAge >= 0 || expired.Value != "" {
		t.Fatalf("cookie not expired: %+v", expired)
	}
	if w := c.do(http.MethodGet, "/api/v1/activity", "", withCookie(fresh)); w.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie works after sign out: %d", w.Code)
	}
	// A plain HTTP cookie never stands in for the HTTPS one.
	if w := c.do(http.MethodGet, "/api/v1/session", "", withCookie(&http.Cookie{Name: sessionCookiePlain, Value: fresh.Value})); w.Code != http.StatusUnauthorized {
		t.Fatalf("plain cookie accepted over HTTPS: %d", w.Code)
	}
	// Sign out from another site is refused.
	if w := c.do(http.MethodPost, "/api/v1/logout", "", func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example") }); w.Code != http.StatusForbidden {
		t.Fatalf("cross-site logout %d", w.Code)
	}
}

func TestBrowserSignInRejectsBadRequestsAndSlowsGuesses(t *testing.T) {
	const origin = "https://pabu.example"
	h, err := WithSettings(files, Overview{}, secret, origin, testHTTPState(t))
	if err != nil {
		t.Fatal(err)
	}
	c := sessionClient{t: t, h: h, origin: origin, remote: "198.51.100.8:4000"}
	if w := c.login(secret, func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example") }); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), origin) {
		t.Fatalf("cross-site sign in %d %s", w.Code, w.Body)
	}
	if w := c.login(secret, func(r *http.Request) { r.Header.Del("Origin") }); w.Code != http.StatusForbidden {
		t.Fatalf("sign in without Origin %d", w.Code)
	}
	if w := c.login(secret, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form sign in %d", w.Code)
	}
	for _, body := range []string{`{"password":""}`, `{"password":"x","extra":1}`, `not json`, `{"password":"` + strings.Repeat("a", 2000) + `"}`} {
		if w := c.do(http.MethodPost, "/api/v1/login", body, func(r *http.Request) { r.Header.Set("Origin", origin) }); w.Code != http.StatusBadRequest {
			t.Fatalf("body %.20q answered %d", body, w.Code)
		}
	}
	w := c.login("wrong-password", nil)
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "" || len(w.Result().Cookies()) != 0 {
		t.Fatalf("wrong password %d %v", w.Code, w.Header())
	}
	limited := false
	for range 30 {
		if w := c.login("wrong-password", nil); w.Code == http.StatusTooManyRequests {
			limited = w.Header().Get("Retry-After") != ""
			break
		}
	}
	if !limited {
		t.Fatal("repeated wrong passwords were never slowed down")
	}
	// Even the right password waits once the address is limited.
	if w := c.login(secret, nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("limited address signed in: %d", w.Code)
	}
	// Another address is not affected.
	c.remote = "198.51.100.9:4000"
	if w := c.login(secret, nil); w.Code != http.StatusOK {
		t.Fatalf("other address %d", w.Code)
	}
}

func TestBasicAuthStillServesScriptsAndOnlyChallengesNonBrowsers(t *testing.T) {
	h, err := WithSettings(files, Overview{}, secret, "", testHTTPState(t))
	if err != nil {
		t.Fatal(err)
	}
	send := func(change func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/session", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		change(r)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send(func(r *http.Request) { r.SetBasicAuth("operator", secret) }); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"method":"basic"`) {
		t.Fatalf("script with Basic %d %s", w.Code, w.Body)
	}
	if w := send(func(*http.Request) {}); w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("command-line client got no challenge: %d %v", w.Code, w.Header())
	}
	if w := send(func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "cors") }); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("browser got a native sign-in box: %v", w.Header())
	}

	// Plain loopback HTTP uses a cookie without Secure, still HttpOnly and SameSite=Strict.
	c := sessionClient{t: t, h: h, origin: "http://127.0.0.1:8080", remote: "127.0.0.1:5000"}
	w := c.login(secret, nil)
	cookie := sessionCookie(t, w)
	if cookie.Name != sessionCookiePlain+"_8080" || cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("loopback cookie %+v", cookie)
	}
	// A wrong cached Basic password does not hide a valid session.
	if w := c.do(http.MethodGet, "/api/v1/session", "", func(r *http.Request) {
		withCookie(cookie)(r)
		r.SetBasicAuth("operator", "stale")
	}); w.Code != http.StatusOK {
		t.Fatalf("session with stale Basic %d", w.Code)
	}
	if w := c.do(http.MethodGet, "/api/v1/session", "", withCookie(&http.Cookie{Name: sessionCookiePlain + "_8080", Value: "short"})); w.Code != http.StatusUnauthorized {
		t.Fatalf("malformed cookie %d", w.Code)
	}
	if w := c.do(http.MethodGet, "/api/v1/session", "", withCookie(&http.Cookie{Name: sessionCookiePlain + "_8080", Value: strings.Repeat("!", 43)})); w.Code != http.StatusUnauthorized {
		t.Fatalf("undecodable cookie %d", w.Code)
	}
	// Signing out a Basic client says the password still works.
	w = c.do(http.MethodPost, "/api/v1/logout", "", func(r *http.Request) { r.SetBasicAuth("operator", secret) })
	if !strings.Contains(w.Body.String(), `"revoked":false`) || !strings.Contains(w.Body.String(), `"basic":true`) {
		t.Fatalf("Basic logout claimed revocation: %s", w.Body)
	}
}

func TestSessionExpiryAndRefresh(t *testing.T) {
	created := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if got := sessionExpiry(created, created); !got.Equal(created.Add(sessionIdleTimeout)) {
		t.Fatalf("first expiry %v", got)
	}
	if got := sessionExpiry(created, created.Add(23*time.Hour)); !got.Equal(created.Add(sessionAbsoluteLifetime)) {
		t.Fatalf("absolute limit not applied: %v", got)
	}

	sessions := newMemorySessions()
	a := &sessionAuth{settings: &settingsEndpoints{}, store: sessions, limiter: newAuthFailureLimiter(), now: func() time.Time { return created }}
	raw := strings.Repeat("A", 43)
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/session", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookiePlain, Value: raw})
	idHash := a.sessionHash(r)
	if idHash == "" {
		t.Fatal("valid cookie rejected")
	}
	if err := sessions.CreateOperatorSession(t.Context(), idHash, created, sessionExpiry(created, created)); err != nil {
		t.Fatal(err)
	}
	// Activity within the idle window moves the expiry forward.
	a.now = func() time.Time { return created.Add(3 * time.Hour) }
	auth, ok, _ := a.authenticate(r)
	if !ok || !auth.expiresAt.Equal(created.Add(7*time.Hour)) {
		t.Fatalf("refresh %+v %v", auth, ok)
	}
	// A request inside the touch interval keeps the stored expiry.
	a.now = func() time.Time { return created.Add(3*time.Hour + time.Second) }
	if auth, ok, _ := a.authenticate(r); !ok || !auth.expiresAt.Equal(created.Add(7*time.Hour)) {
		t.Fatalf("no-touch read %+v %v", auth, ok)
	}
	// Idle past the window ends it.
	a.now = func() time.Time { return created.Add(12 * time.Hour) }
	if _, ok, _ := a.authenticate(r); ok {
		t.Fatal("idle session still accepted")
	}
	if _, err := sessions.OperatorSession(t.Context(), idHash, created); !errors.Is(err, state.ErrNoOperatorSession) {
		t.Fatalf("expired session kept: %v", err)
	}
	if err := sessions.TouchOperatorSession(t.Context(), idHash, created, created.Add(time.Hour)); !errors.Is(err, state.ErrNoOperatorSession) {
		t.Fatalf("touched a missing session: %v", err)
	}
}

func TestMemorySessionsStayBounded(t *testing.T) {
	sessions := newMemorySessions()
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if err := sessions.CreateOperatorSession(t.Context(), "expired", now.Add(-2*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := range state.MaxOperatorSessions + 2 {
		at := now.Add(time.Duration(i) * time.Second)
		if err := sessions.CreateOperatorSession(t.Context(), string(rune('a'+i)), at, at.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if len(sessions.sessions) != state.MaxOperatorSessions {
		t.Fatalf("kept %d", len(sessions.sessions))
	}
	if _, ok := sessions.sessions["a"]; ok {
		t.Fatal("least recently used session kept")
	}
	if removed, _ := sessions.DeleteOperatorSession(t.Context(), "zz"); removed {
		t.Fatal("removed an unknown session")
	}
}

type failingSessions struct{}

func (failingSessions) OperatorSession(context.Context, string, time.Time) (state.OperatorSession, error) {
	return state.OperatorSession{}, errors.New("database locked")
}
func (failingSessions) CreateOperatorSession(context.Context, string, time.Time, time.Time) error {
	return errors.New("database locked")
}
func (failingSessions) TouchOperatorSession(context.Context, string, time.Time, time.Time) error {
	return errors.New("database locked")
}
func (failingSessions) DeleteOperatorSession(context.Context, string) (bool, error) {
	return false, errors.New("database locked")
}

func TestSessionStoreFailuresFailClosed(t *testing.T) {
	now := time.Now()
	settings := &settingsEndpoints{}
	a := &sessionAuth{settings: settings, store: failingSessions{}, limiter: newAuthFailureLimiter(), now: func() time.Time { return now }}
	base := newSessionAuth(settings, secret, a.limiter)
	a.expected, a.sessionKey = base.expected, base.sessionKey
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/session", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookiePlain, Value: strings.Repeat("B", 43)})
	if _, ok, _ := a.authenticate(r); ok {
		t.Fatal("unreadable session store let a request in")
	}
	login := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/login", strings.NewReader(`{"password":"`+secret+`"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Origin", "http://127.0.0.1")
	login.AddCookie(&http.Cookie{Name: sessionCookiePlain, Value: strings.Repeat("B", 43)})
	w := httptest.NewRecorder()
	a.login(w, login)
	if w.Code != http.StatusServiceUnavailable || len(w.Result().Cookies()) != 0 {
		t.Fatalf("sign in with a failing store %d %v", w.Code, w.Result().Cookies())
	}
	logout := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/logout", nil)
	logout.AddCookie(&http.Cookie{Name: sessionCookiePlain, Value: strings.Repeat("B", 43)})
	w = httptest.NewRecorder()
	a.logout(w, logout)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("logout with a failing store %d", w.Code)
	}
}

// deleteFails revokes nothing; everything else works.
type deleteFails struct{ *memorySessions }

func (deleteFails) DeleteOperatorSession(context.Context, string) (bool, error) {
	return false, errors.New("database locked")
}

func TestSignInKeepsNoOldSessionItCouldNotRevoke(t *testing.T) {
	settings := &settingsEndpoints{}
	a := newSessionAuth(settings, secret, newAuthFailureLimiter())
	store := deleteFails{newMemorySessions()}
	a.store = store
	raw := []byte(strings.Repeat("o", sessionIDBytes))
	now := time.Now()
	if err := store.CreateOperatorSession(t.Context(), a.idHash(raw), now, sessionExpiry(now, now)); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/login", strings.NewReader(`{"password":"`+secret+`"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Origin", "http://127.0.0.1")
	login.AddCookie(&http.Cookie{Name: sessionCookiePlain, Value: base64.RawURLEncoding.EncodeToString(raw)})
	w := httptest.NewRecorder()
	a.login(w, login)
	if w.Code != http.StatusServiceUnavailable || len(w.Result().Cookies()) != 0 {
		t.Fatalf("sign in that could not revoke the old session %d %v", w.Code, w.Result().Cookies())
	}
	if len(store.sessions) != 1 {
		t.Fatalf("a replacement session was saved: %d", len(store.sessions))
	}
}

func TestNewPasswordEndsBrowserSessions(t *testing.T) {
	const origin = "https://pabu.example"
	path := filepath.Join(t.TempDir(), "private", "controller.sqlite")
	store, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, origin, store)
	if err != nil {
		t.Fatal(err)
	}
	c := sessionClient{t: t, h: h, origin: origin, remote: "198.51.100.7:4000"}
	cookie := sessionCookie(t, c.login(secret, nil))
	// The same password after a restart keeps the session.
	if h, err = WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret, origin, store); err != nil {
		t.Fatal(err)
	}
	c.h = h
	if w := c.do(http.MethodGet, "/api/v1/overview", "", withCookie(cookie)); w.Code != http.StatusOK {
		t.Fatalf("same password after restart %d", w.Code)
	}
	// A new password ends it.
	if h, err = WithSettings(files, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, secret+"-rotated", origin, store); err != nil {
		t.Fatal(err)
	}
	c.h = h
	if w := c.do(http.MethodGet, "/api/v1/overview", "", withCookie(cookie)); w.Code != http.StatusUnauthorized {
		t.Fatalf("old session after a new password %d", w.Code)
	}
}

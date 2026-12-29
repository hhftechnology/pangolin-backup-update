package controller

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// Browser sign-in uses a random, revocable server session in a cookie. HTTP
// Basic keeps working for scripts and other API clients, as before.
const (
	sessionCookieSecure     = "__Host-pabu_session"
	sessionCookiePlain      = "pabu_session"
	sessionIdleTimeout      = 4 * time.Hour
	sessionAbsoluteLifetime = 24 * time.Hour
	sessionTouchInterval    = time.Minute
	sessionIDBytes          = 32
	uiClientHeader          = "X-Requested-With"
	uiClientValue           = "pabu-ui"
	operatorUser            = "operator"
)

type authMethod string

const (
	authBasic   authMethod = "basic"
	authSession authMethod = "session"
)

type operatorAuth struct {
	method    authMethod
	idHash    string
	expiresAt time.Time
}

type authContextKey struct{}

func authFrom(ctx context.Context) (operatorAuth, bool) {
	auth, ok := ctx.Value(authContextKey{}).(operatorAuth)
	return auth, ok
}

type operatorSessionStore interface {
	CreateOperatorSession(ctx context.Context, idHash string, now, expires time.Time) error
	OperatorSession(ctx context.Context, idHash string, now time.Time) (state.OperatorSession, error)
	TouchOperatorSession(ctx context.Context, idHash string, now, expires time.Time) error
	DeleteOperatorSession(ctx context.Context, idHash string) (bool, error)
}

// memorySessions serves stores that cannot persist sessions. Every session
// ends when the controller restarts.
type memorySessions struct {
	mu       sync.Mutex
	sessions map[string]state.OperatorSession
}

func newMemorySessions() *memorySessions {
	return &memorySessions{sessions: make(map[string]state.OperatorSession)}
}

func (m *memorySessions) CreateOperatorSession(_ context.Context, idHash string, now, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, s := range m.sessions {
		if !s.ExpiresAt.After(now) {
			delete(m.sessions, key)
		}
	}
	for len(m.sessions) >= state.MaxOperatorSessions {
		oldest := ""
		for key, s := range m.sessions {
			if oldest == "" || s.LastSeenAt.Before(m.sessions[oldest].LastSeenAt) {
				oldest = key
			}
		}
		delete(m.sessions, oldest)
	}
	m.sessions[idHash] = state.OperatorSession{CreatedAt: now, LastSeenAt: now, ExpiresAt: expires}
	return nil
}

func (m *memorySessions) OperatorSession(_ context.Context, idHash string, now time.Time) (state.OperatorSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[idHash]
	if !ok || !s.ExpiresAt.After(now) {
		delete(m.sessions, idHash)
		return state.OperatorSession{}, state.ErrNoOperatorSession
	}
	return s, nil
}

func (m *memorySessions) TouchOperatorSession(_ context.Context, idHash string, now, expires time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[idHash]
	if !ok || !s.ExpiresAt.After(now) {
		return state.ErrNoOperatorSession
	}
	s.LastSeenAt, s.ExpiresAt = now, expires
	m.sessions[idHash] = s
	return nil
}

func (m *memorySessions) DeleteOperatorSession(_ context.Context, idHash string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[idHash]
	delete(m.sessions, idHash)
	return ok, nil
}

type sessionAuth struct {
	settings *settingsEndpoints
	store    operatorSessionStore
	expected [sha256.Size]byte
	// sessionKey is derived from the operator password. Session ids are
	// stored as HMACs under it, so replacing the password and restarting
	// ends every browser session, and a copy of the database cannot be used
	// to test password guesses.
	sessionKey []byte
	limiter    *authFailureLimiter
	now        func() time.Time
}

func newSessionAuth(settings *settingsEndpoints, token string, limiter *authFailureLimiter) *sessionAuth {
	store, ok := settings.db.(operatorSessionStore)
	if !ok || store == nil {
		store = newMemorySessions()
	}
	return &sessionAuth{settings: settings, store: store, expected: sha256.Sum256([]byte(token)), sessionKey: sessionKeyFor(token), limiter: limiter, now: time.Now}
}

func sessionKeyFor(token string) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("pabu operator session v1"))
	return mac.Sum(nil)
}

// idHash is how a session id is stored: an HMAC under the password's key.
func (a *sessionAuth) idHash(raw []byte) string {
	mac := hmac.New(sha256.New, a.sessionKey)
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *sessionAuth) passwordMatches(password string) bool {
	received := sha256.Sum256([]byte(password))
	return subtle.ConstantTimeCompare(received[:], a.expected[:]) == 1
}

// secureRequest reports whether the browser reached the controller over HTTPS,
// directly, through a trusted proxy, or behind a configured HTTPS origin.
func (a *sessionAuth) secureRequest(r *http.Request) bool {
	if r.TLS != nil || strings.HasPrefix(a.settings.origin, "https://") {
		return true
	}
	return strings.HasPrefix(effectiveRequestOrigin(r, a.settings.trustedProxies), "https://")
}

// cookieName is the session cookie of this controller. Browsers do not
// scope cookies by port, so a controller on a non-default port adds its port
// to the name (F04): two controllers on one hostname keep separate sessions,
// and signing in or out of one leaves the other alone. On the default port
// the name is unchanged. The __Host- prefix and its rules are kept.
func (a *sessionAuth) cookieName(r *http.Request) string {
	name := sessionCookiePlain
	if a.secureRequest(r) {
		name = sessionCookieSecure
	}
	origin := a.settings.canonicalOrigin
	if origin == "" {
		origin = effectiveRequestOrigin(r, a.settings.trustedProxies)
	}
	if u, err := url.Parse(origin); err == nil && u.Port() != "" {
		name += "_" + u.Port()
	}
	return name
}

// sessionHash returns the stored hash of the session cookie on this request.
// Over HTTPS only the __Host- cookie counts, so a cookie set over plain HTTP
// can never stand in for it.
func (a *sessionAuth) sessionHash(r *http.Request) string {
	cookie, err := r.Cookie(a.cookieName(r))
	if err != nil || len(cookie.Value) != base64.RawURLEncoding.EncodedLen(sessionIDBytes) {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || len(raw) != sessionIDBytes {
		return ""
	}
	return a.idHash(raw)
}

// authenticate accepts valid HTTP Basic credentials or a live session cookie.
// basicTried reports a wrong Basic password, which counts toward the limit.
func (a *sessionAuth) authenticate(r *http.Request) (auth operatorAuth, ok bool, basicTried bool) {
	if user, password, has := r.BasicAuth(); has {
		if user == operatorUser && a.passwordMatches(password) {
			return operatorAuth{method: authBasic}, true, false
		}
		basicTried = true
	}
	idHash := a.sessionHash(r)
	if idHash == "" {
		return operatorAuth{}, false, basicTried
	}
	now := a.now()
	session, err := a.store.OperatorSession(r.Context(), idHash, now)
	if err != nil {
		if !errors.Is(err, state.ErrNoOperatorSession) {
			slog.Warn("operator session lookup failed", "error", err)
		}
		return operatorAuth{}, false, basicTried
	}
	expires := session.ExpiresAt
	if now.Sub(session.LastSeenAt) >= sessionTouchInterval {
		expires = sessionExpiry(session.CreatedAt, now)
		if err := a.store.TouchOperatorSession(r.Context(), idHash, now, expires); err != nil {
			if !errors.Is(err, state.ErrNoOperatorSession) {
				slog.Warn("operator session refresh failed", "error", err)
			}
			return operatorAuth{}, false, basicTried
		}
	}
	return operatorAuth{method: authSession, idHash: idHash, expiresAt: expires}, true, false
}

func sessionExpiry(created, now time.Time) time.Time {
	idle := now.Add(sessionIdleTimeout)
	absolute := created.Add(sessionAbsoluteLifetime)
	if idle.Before(absolute) {
		return idle
	}
	return absolute
}

// sameOrigin is the CSRF check for browser sign-in and for every change made
// with a session cookie: exactly one Origin header, written exactly as a
// browser serializes it, equal to the configured origin, or to the address
// the request was sent to when none is configured.
func (a *sessionAuth) sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return false
	}
	got, ok := exactOrigin(origins[0])
	if !ok {
		return false
	}
	if a.settings.canonicalOrigin != "" {
		return a.settings.originMatches(got)
	}
	return got == effectiveRequestOrigin(r, a.settings.trustedProxies)
}

// exactOrigin accepts an Origin header only in the exact form browsers send
// (RFC 6454): lowercase scheme and host, no default port, no path or
// trailing slash. The contract is exact, not normalizing (F05), so
// "HTTPS://Host" or "https://host/" is refused rather than rewritten. The one
// exception is the spelling of an IPv6 address, which names the same address
// in any case or length: [2001:DB8::1] and [2001:db8:0:0:0:0:0:1] are
// accepted as [2001:db8::1].
func exactOrigin(header string) (string, bool) {
	canonical := canonicalOriginString(header)
	return canonical, canonical != "" && canonical == withCanonicalIPv6(header)
}

// withCanonicalIPv6 rewrites only a bracketed IPv6 literal in an origin
// header to its canonical spelling and leaves every other byte as sent, so
// exactOrigin stays strict about everything else.
func withCanonicalIPv6(header string) string {
	open := strings.Index(header, "://[")
	if open < 0 {
		return header
	}
	start := open + len("://[")
	end := strings.IndexByte(header[start:], ']')
	if end < 0 {
		return header
	}
	addr, err := netip.ParseAddr(header[start : start+end])
	if err != nil || !addr.Is6() || addr.Zone() != "" {
		return header
	}
	return header[:start] + whatwgIPv6(addr) + header[start+end:]
}

// fromDashboard reports whether a request carries the header the dashboard
// sends on every call. Browsers never add it on a cross-site form or link,
// and a cross-site script cannot add it without a CORS preflight, which the
// controller does not answer.
func fromDashboard(r *http.Request) bool {
	values := r.Header.Values(uiClientHeader)
	return len(values) == 1 && values[0] == uiClientValue
}

// wantsChallenge decides whether a 401 carries a Basic challenge. The
// dashboard never gets one, so the browser's native sign-in box stays away;
// scripts and command-line clients still do.
func wantsChallenge(r *http.Request) bool {
	return r.Header.Get(uiClientHeader) != uiClientValue && r.Header.Get("Sec-Fetch-Mode") == ""
}

func (a *sessionAuth) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	secure := a.secureRequest(r)
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName(r),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func (a *sessionAuth) login(w http.ResponseWriter, r *http.Request) {
	address := limiterIdentity(r, a.settings.trustedProxies)
	now := a.now()
	if a.limiter.exhausted(address, now) {
		w.Header().Set("Retry-After", "3")
		problem(w, http.StatusTooManyRequests, "Too many sign-in attempts. Wait a few seconds and try again.")
		return
	}
	if !a.sameOrigin(r) {
		problemWithHint(w, http.StatusForbidden, "Sign in from the controller’s own address", a.settings.expectedOriginHint())
		return
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "Send the sign-in as JSON")
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.Password == "" {
		problem(w, http.StatusBadRequest, "Enter the operator password")
		return
	}
	if !a.passwordMatches(body.Password) {
		allowed, warn := a.limiter.allowAttempt(address, now)
		if warn {
			slog.Warn("operator sign-in failed", "remote", address)
		}
		if !allowed {
			w.Header().Set("Retry-After", "3")
			problem(w, http.StatusTooManyRequests, "Too many sign-in attempts. Wait a few seconds and try again.")
			return
		}
		problem(w, http.StatusUnauthorized, "That password is not correct.")
		return
	}
	// Never keep a session id that existed before sign-in (session fixation).
	// If the old one cannot be revoked, issue no new one either, so a copy of
	// the old cookie cannot outlive this sign-in.
	if old := a.sessionHash(r); old != "" {
		if _, err := a.store.DeleteOperatorSession(r.Context(), old); err != nil {
			slog.Error("could not revoke the previous operator session", "error", err)
			problem(w, http.StatusServiceUnavailable, "Could not start a session. Try again.")
			return
		}
	}
	raw := make([]byte, sessionIDBytes)
	if _, err := rand.Read(raw); err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not start a session. Try again.")
		return
	}
	expires := sessionExpiry(now, now)
	if err := a.store.CreateOperatorSession(r.Context(), a.idHash(raw), now, expires); err != nil {
		slog.Error("could not save operator session", "error", err)
		problem(w, http.StatusServiceUnavailable, "Could not start a session. Try again.")
		return
	}
	a.setCookie(w, r, base64.RawURLEncoding.EncodeToString(raw), int(sessionAbsoluteLifetime/time.Second))
	slog.Info("operator signed in", "remote", address)
	respondJSON(w, http.StatusOK, struct {
		Authenticated bool      `json:"authenticated"`
		ExpiresAt     time.Time `json:"expiresAt"`
	}{true, expires.UTC()})
}

// logout revokes the session on this request and expires its cookie. A Basic
// password cannot be revoked by the controller, and the answer says so.
func (a *sessionAuth) logout(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("Origin")) > 0 && !a.sameOrigin(r) {
		problemWithHint(w, http.StatusForbidden, "Request origin is not allowed", a.settings.expectedOriginHint())
		return
	}
	if idHash := a.sessionHash(r); idHash != "" {
		if _, err := a.store.DeleteOperatorSession(r.Context(), idHash); err != nil {
			slog.Error("could not revoke operator session", "error", err)
			problem(w, http.StatusServiceUnavailable, "Could not end the session on the controller. Try again.")
			return
		}
	}
	a.setCookie(w, r, "", -1)
	w.Header().Set("Clear-Site-Data", `"cache"`)
	// Revoked means no sign-in from this request still works. A Basic password
	// the browser remembers keeps working until the browser forgets it.
	_, _, basic := r.BasicAuth()
	respondJSON(w, http.StatusOK, struct {
		SignedOut bool `json:"signedOut"`
		Revoked   bool `json:"revoked"`
		Basic     bool `json:"basic,omitempty"`
	}{true, !basic, basic})
}

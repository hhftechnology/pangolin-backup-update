package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

type Overview struct {
	Version               string `json:"version"`
	Project               string `json:"project"`
	BackupDirectory       string `json:"backupDirectory"`
	ProjectLocked         bool   `json:"projectLocked"`
	BackupDirectoryLocked bool   `json:"backupDirectoryLocked"`
	VaultDirectory        string `json:"vaultDirectory,omitempty"`
	StageDirectory        string `json:"stageDirectory,omitempty"`
	SecondaryVault        string `json:"secondaryVaultDirectory,omitempty"`
	ReadOnly              bool   `json:"readOnly,omitempty"`
}

const themeInitJS = `(() => {
  try {
    const saved = localStorage.getItem('pabu.theme');
    if (saved === 'light' || saved === 'dark') {
      document.documentElement.dataset.theme = saved;
    }
  } catch {}
})();
`

type authFailureLimiter struct {
	mu      sync.Mutex
	buckets map[string]*authBucket
}

type authBucket struct {
	tokens   float64
	lastTick time.Time
	lastWarn time.Time
}

func newAuthFailureLimiter() *authFailureLimiter {
	return &authFailureLimiter{buckets: make(map[string]*authBucket)}
}

func (l *authFailureLimiter) allowAttempt(ip string, now time.Time) (allowed bool, warn bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 4096 {
		for k, b := range l.buckets {
			if now.Sub(b.lastTick) > 15*time.Minute {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[ip]
	if !ok {
		b = &authBucket{tokens: 10, lastTick: now}
		l.buckets[ip] = b
	} else {
		elapsed := now.Sub(b.lastTick).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed / 3.0 // Refill 1 failed attempt token every 3s up to burst 10.
			if b.tokens > 10 {
				b.tokens = 10
			}
			b.lastTick = now
		}
	}
	if b.tokens < 1 {
		if now.Sub(b.lastWarn) >= time.Minute {
			b.lastWarn = now
			return false, true
		}
		return false, false
	}
	b.tokens -= 1
	if now.Sub(b.lastWarn) >= time.Minute {
		b.lastWarn = now
		return true, true
	}
	return true, false
}

// exhausted reports, without spending a token, whether this address must wait.
func (l *authFailureLimiter) exhausted(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[ip]
	if !ok {
		return false
	}
	tokens := b.tokens + now.Sub(b.lastTick).Seconds()/3.0
	return tokens < 1
}

func remoteAddrIP(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}
	}
	return addr.Unmap()
}

func ipInPrefixes(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func effectiveRequestOrigin(r *http.Request, trustedProxies []netip.Prefix) string {
	host := r.Host
	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	remote := remoteAddrIP(r.RemoteAddr)
	if len(trustedProxies) > 0 && remote.IsValid() && ipInPrefixes(remote, trustedProxies) {
		if fh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fh != "" && !strings.ContainsAny(fh, ", /\r\n\x00") {
			host = fh
		}
		if fp := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); fp == "http" || fp == "https" {
			proto = fp
		}
	}
	if host == "" {
		return ""
	}
	return canonicalOriginString(proto + "://" + host)
}

// canonicalOriginString writes an origin in the form browsers send: lowercase
// scheme and host, no default port, and an IPv6 host as the URL Standard
// serializes it. It returns "" for anything that is not an http(s) origin.
func canonicalOriginString(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		// One spelling per IPv6 address: the one browsers send, so
		// [2001:DB8::1], [2001:db8:0:0:0:0:0:1] and [2001:db8::1] all
		// compare equal wherever an origin is checked.
		if addr, err := netip.ParseAddr(host); err == nil && addr.Is6() && addr.Zone() == "" {
			host = whatwgIPv6(addr)
		}
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

func handler(web fs.FS, token string, settings *settingsEndpoints) (http.Handler, error) {
	if len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, "\r\n\x00") {
		return nil, errors.New("operator credential must contain 32 to 256 bytes")
	}
	if len(distinctBytes(token)) < 8 {
		slog.Warn("operator credential has low character diversity; consider using at least 24 random bytes")
	}
	entry, err := fs.Stat(web, "index.html")
	if err != nil || !entry.Mode().IsRegular() {
		return nil, errors.New("UI build missing index.html")
	}
	limiter := newAuthFailureLimiter()
	auth := newSessionAuth(settings, token, limiter)
	mux := http.NewServeMux()
	// Public routes: the static sign-in page and its assets hold no controller
	// data, and sign in and sign out check their own origin.
	public := http.NewServeMux()
	public.HandleFunc("POST /api/v1/login", auth.login)
	public.HandleFunc("POST /api/v1/logout", auth.logout)
	if settings.managed != nil {
		mux.HandleFunc("GET /api/v1/managed", settings.managed.status)
		mux.HandleFunc("POST /api/v1/managed/{module}", settings.changeWorker)
	}
	mux.HandleFunc("GET /api/v1/session", func(w http.ResponseWriter, r *http.Request) {
		current, _ := authFrom(r.Context())
		respondJSON(w, http.StatusOK, struct {
			Authenticated bool       `json:"authenticated"`
			Method        authMethod `json:"method,omitempty"`
			ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
			ReadOnly      bool       `json:"readOnly,omitempty"`
			Origin        string     `json:"origin,omitempty"`
		}{Authenticated: true, Method: current.method, ExpiresAt: optionalTime(current.expiresAt), ReadOnly: settings.readOnly, Origin: settings.expectedOriginHint()})
	})
	mux.HandleFunc("GET /api/v1/overview", settings.overview)
	mux.HandleFunc("GET /api/v1/controller-release", settings.controllerRelease)
	mux.HandleFunc("GET /api/v1/health", settings.healthStatus)
	mux.HandleFunc("PUT /api/v1/settings", settings.put)
	mux.HandleFunc("GET /api/v1/activity", settings.activity)
	mux.HandleFunc("GET /api/v1/notification-status", func(w http.ResponseWriter, r *http.Request) {
		status := state.WebhookStatus{Outcome: "off"}
		if settings.notificationStatus != nil {
			var err error
			status, err = settings.notificationStatus(r.Context())
			if err != nil {
				problem(w, http.StatusServiceUnavailable, "Could not read notification delivery status")
				return
			}
		}
		var attempts []state.WebhookAttempt
		if settings.notificationHistory != nil {
			var err error
			attempts, err = settings.notificationHistory(r.Context())
			if err != nil {
				problem(w, http.StatusServiceUnavailable, "Could not read notification delivery history")
				return
			}
		}
		respondJSON(w, http.StatusOK, struct {
			state.WebhookStatus
			RecentAttempts []state.WebhookAttempt `json:"recentAttempts,omitempty"`
		}{status, attempts})
	})
	mux.HandleFunc("POST /api/v1/notification-test", settings.testNotification)
	mux.HandleFunc("GET /api/v1/notification-setup", settings.notificationSetup)
	mux.HandleFunc("POST /api/v1/notification-setup/review", settings.reviewNotificationSetup)
	mux.HandleFunc("PUT /api/v1/notification-setup/draft", settings.saveNotificationDraft)
	releaseChecker := newUpdateCheck(settings.acceptsMutation)
	if settings.automatic != nil {
		settings.automatic.shared = releaseChecker
	}
	mux.HandleFunc("POST /api/v1/pangolin-update-check", releaseChecker.serveHTTP)
	mux.HandleFunc("GET /api/v1/pangolin-update-status", settings.automatic.status)
	mux.HandleFunc("POST /api/v1/update-plan", settings.updatePreview)
	mux.HandleFunc("GET /api/v1/service-release-observations", func(w http.ResponseWriter, _ *http.Request) {
		status := "off"
		var snapshot upstream.Snapshot
		if settings.updateSnapshot != "" {
			snapshot, status = upstream.ReadSnapshot(settings.updateSnapshot, time.Now())
		}
		respondJSON(w, http.StatusOK, struct {
			State      string                     `json:"state"`
			ObservedAt time.Time                  `json:"observedAt,omitzero"`
			Services   []upstream.SnapshotService `json:"services,omitempty"`
		}{status, snapshot.ObservedAt, snapshot.Services})
	})
	if settings.inventory != nil {
		settings.inventory.routes(mux)
	}
	public.HandleFunc("GET /assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := "assets/" + r.PathValue("name")
		if !fs.ValidPath(name) {
			http.NotFound(w, r)
			return
		}
		f, err := fs.Stat(web, name)
		if err != nil || !f.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		// Vite emits content-hashed filenames under /assets/; allow private
		// caching for hashed chunks, keeping TestHandler's no-store default intact.
		if strings.Count(r.PathValue("name"), "-") >= 1 {
			w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, web, name)
	})
	public.HandleFunc("GET /theme-init.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(themeInitJS))
	})
	public.HandleFunc("GET /logo.svg", func(w http.ResponseWriter, r *http.Request) {
		const name = "logo.svg"
		f, err := fs.Stat(web, name)
		if err != nil || !f.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		http.ServeFileFS(w, r, web, name)
	})
	page := func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "index.html")
	}
	public.HandleFunc("GET /{$}", page)
	public.HandleFunc("GET /guide", page)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), interest-cohort=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.TLS != nil || strings.HasPrefix(settings.origin, "https://") {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		// Unauthenticated container/orchestrator liveness probe (C-17).
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
			if settings.isDraining() {
				respondJSON(w, http.StatusServiceUnavailable, struct {
					OK       bool `json:"ok"`
					Draining bool `json:"draining"`
				}{OK: false, Draining: true})
				return
			}
			respondJSON(w, http.StatusOK, struct {
				OK bool `json:"ok"`
			}{OK: true})
			return
		}
		// Enforce Host/Origin consistency on requests with an explicit configured origin (C-9).
		if settings.origin != "" && r.Host != "" && !loopbackHost(r.Host) && len(settings.trustedProxies) > 0 {
			reqOrigin := effectiveRequestOrigin(r, settings.trustedProxies)
			// Compare canonical forms: the effective origin drops a default
			// port and is written as the browser wrote the host, so a raw
			// "https://host:443" setting must not refuse its own browser.
			if reqOrigin != "" && !settings.originMatches(reqOrigin) && r.Header.Get("Origin") != "" {
				problemWithHint(w, http.StatusForbidden, "Request host does not match configured controller origin", settings.expectedOriginHint())
				return
			}
		}
		if _, pattern := public.Handler(r); pattern != "" {
			public.ServeHTTP(w, r) // ServeHTTP, not the returned handler, fills in path values.
			return
		}
		current, ok, basicTried := auth.authenticate(r)
		if !ok {
			if basicTried || r.Header.Get("Authorization") != "" {
				identity := limiterIdentity(r, settings.trustedProxies)
				allowed, warn := limiter.allowAttempt(identity, time.Now())
				if warn {
					slog.Warn("operator authentication failed", "remote", identity, "path", r.URL.Path)
				}
				if !allowed {
					w.Header().Set("Retry-After", "3")
					problem(w, http.StatusTooManyRequests, "Too many authentication attempts")
					return
				}
			}
			if wantsChallenge(r) {
				w.Header().Set("WWW-Authenticate", `Basic realm="Pangolin Backup", charset="UTF-8"`)
			}
			problem(w, http.StatusUnauthorized, "Operator sign-in required")
			return
		}
		// A change made with a browser session must come from the controller's
		// own page (CSRF): its exact Origin and the dashboard's own header (F06).
		if current.method == authSession && isMutationMethod(r.Method) && !auth.sameOrigin(r) {
			problemWithHint(w, http.StatusForbidden, "Request origin is not allowed", settings.expectedOriginHint())
			return
		}
		if current.method == authSession && isMutationMethod(r.Method) && !fromDashboard(r) {
			problem(w, http.StatusForbidden, "Make changes from the dashboard, or use HTTP Basic credentials in a script")
			return
		}
		// Reject mutations cleanly during graceful shutdown drain (M-3) or read-only mode (§7.2).
		if isMutationMethod(r.Method) {
			if settings.isDraining() {
				w.Header().Set("Retry-After", "5")
				problem(w, http.StatusServiceUnavailable, "Controller is shutting down; retry after restart")
				return
			}
			if settings.readOnly {
				problem(w, http.StatusForbidden, "Controller is running in read-only mode (PABU_READ_ONLY=1)")
				return
			}
		}
		r = r.WithContext(context.WithValue(r.Context(), authContextKey{}, current))
		mux.ServeHTTP(w, r)
	}), nil
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func isMutationMethod(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func distinctBytes(s string) map[byte]struct{} {
	seen := make(map[byte]struct{}, len(s))
	for i := range len(s) {
		seen[s[i]] = struct{}{}
	}
	return seen
}

func problemWithHint(w http.ResponseWriter, status int, message, expectedOrigin string) {
	if expectedOrigin == "" {
		problem(w, status, message)
		return
	}
	respondJSON(w, status, struct {
		Error          string `json:"error"`
		ExpectedOrigin string `json:"expectedOrigin"`
	}{Error: message, ExpectedOrigin: expectedOrigin})
}

// healthStatus reports operator recovery readiness for the Overview card (H-5).
func (e *settingsEndpoints) healthStatus(w http.ResponseWriter, r *http.Request) {
	type archiveSummary struct {
		ID         string     `json:"id"`
		FinishedAt *time.Time `json:"finishedAt,omitempty"`
		AgeHours   float64    `json:"ageHours,omitempty"`
		Protected  bool       `json:"protected,omitempty"`
	}
	type workerSummary struct {
		Enrolled  bool       `json:"enrolled"`
		Healthy   bool       `json:"healthy"`
		UpdatedAt *time.Time `json:"updatedAt,omitempty"`
		Profile   string     `json:"profile,omitempty"`
	}
	type response struct {
		OK               bool                `json:"ok"`
		ReadOnly         bool                `json:"readOnly,omitempty"`
		NewestSealed     *archiveSummary     `json:"newestSealed,omitempty"`
		NewestVerified   *archiveSummary     `json:"newestVerified,omitempty"`
		BackupStale      bool                `json:"backupStale,omitempty"`
		FreshnessHours   int                 `json:"freshnessHours,omitempty"`
		ScheduleEnabled  bool                `json:"scheduleEnabled"`
		SchedulePaused   bool                `json:"schedulePaused,omitempty"`
		ScheduleTimezone string              `json:"scheduleTimezone,omitempty"`
		NextScheduledUTC *time.Time          `json:"nextScheduledUtc,omitempty"`
		LastSkipReason   string              `json:"lastSkipReason,omitempty"`
		VaultConfigured  bool                `json:"vaultConfigured"`
		VaultReachable   bool                `json:"vaultReachable,omitempty"`
		RescueWorker     workerSummary       `json:"rescueWorker"`
		Notifications    state.WebhookStatus `json:"notifications"`
		Operations       *operationsSummary  `json:"operations,omitempty"`
		HostChecks       []hostCheckSummary  `json:"hostChecks,omitempty"`
	}
	res := response{
		OK:            true,
		ReadOnly:      e.readOnly,
		Notifications: state.WebhookStatus{Outcome: "off"},
	}
	if e.notificationStatus != nil {
		if st, err := e.notificationStatus(r.Context()); err == nil {
			res.Notifications = st
		}
	}
	now := time.Now().UTC()
	if e.inventory != nil && e.inventory.archive != nil {
		a := e.inventory.archive
		res.VaultConfigured = a.config.VaultDirectory != ""
		if _, ok := canonicalArchiveDirectory(a.config.VaultDirectory, true); res.VaultConfigured && ok {
			if vault, err := os.OpenRoot(a.config.VaultDirectory); err == nil {
				res.VaultReachable = true
				defer func() { _ = vault.Close() }()
				// These are ledger records whose current primary-vault files look
				// reachable. Readiness never hashes archives or attempts a write.
				present := func(id string) bool {
					if !state.ValidStageID(id) {
						return false
					}
					file, err := vault.Lstat(id + ".age")
					if err != nil || !file.Mode().IsRegular() || file.Mode().Perm()&0077 != 0 ||
						file.Size() <= 0 || file.Size() > a.maxCiphertextBytes() {
						return false
					}
					_, err = vault.Lstat(quarantineDir + "/" + id + ".age")
					return errors.Is(err, fs.ErrNotExist)
				}
				if a.db != nil {
					if history, err := a.db.StageArchiveHistory(r.Context()); err == nil {
						for _, entry := range history {
							if entry.Status == "sealed" && entry.Substatus != "retired" && entry.RetentionScope == a.scope &&
								entry.QuarantinedAt == nil && entry.FinishedAt != nil && present(entry.ID) {
								res.NewestSealed = &archiveSummary{
									ID: entry.ID, FinishedAt: entry.FinishedAt,
									AgeHours: max(now.Sub(*entry.FinishedAt).Hours(), 0), Protected: entry.Protected,
								}
								break
							}
						}
					}
				}
				if a.verifier != nil && a.scope != "" {
					id, receipt, err := a.verifier.db.LatestRecoveryReceipt(r.Context(), a.scope, a.verifier.fingerprint)
					if err == nil && present(id) {
						completed := time.Unix(receipt.CompletedAt, 0).UTC()
						res.NewestVerified = &archiveSummary{ID: id, FinishedAt: &completed, AgeHours: max(now.Sub(completed).Hours(), 0)}
					}
				}
			}
		}
		if a.config.RescueMailbox != "" {
			res.RescueWorker.Enrolled = true
			if hb, fresh, err := rescuestage.ReadHeartbeat(a.config.RescueMailbox, now, 2*time.Minute); err == nil && hb != nil {
				ts := hb.UpdatedAt.UTC()
				res.RescueWorker.UpdatedAt = &ts
				res.RescueWorker.Profile = hb.Profile
				res.RescueWorker.Healthy = fresh && hb.Profile == a.rescueWorkerProfile()
			}
		}
	}
	if e.inventory != nil && e.inventory.schedule != nil {
		s := e.inventory.schedule
		res.ScheduleEnabled = true
		res.FreshnessHours = s.freshnessHours
		res.LastSkipReason = s.lastSkipReason
		if eff, ctrl, err := s.effective(r.Context()); err == nil {
			res.SchedulePaused = ctrl.Paused
			res.ScheduleTimezone = eff.location.String()
			if !ctrl.Paused {
				res.NextScheduledUTC = eff.nextSlot(now)
			}
		}
		if latest, err := s.db.LatestScheduledArchive(r.Context()); err == nil {
			res.BackupStale = s.isBackupStale(latest, now)
		}
	}
	if e.inventory != nil {
		res.Operations = e.inventory.operations()
		res.HostChecks = e.inventory.hostCheckSummaries(r.Context())
	}
	respondJSON(w, http.StatusOK, res)
}

func respondJSON(w http.ResponseWriter, status int, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "Unable to prepare response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		return // A disconnected client cannot receive a second response.
	}
}

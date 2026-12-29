package controller

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

var projectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var controlPattern = regexp.MustCompile(`[[:cntrl:]]`)

func ValidProject(project string) bool { return projectPattern.MatchString(project) }

func ValidBackupDirectory(directory string) bool {
	return len(directory) <= 512 && filepath.IsAbs(directory) &&
		filepath.Clean(directory) == directory && directory != "/" &&
		!controlPattern.MatchString(directory)
}

type SettingsStore interface {
	Get(context.Context) (state.Settings, error)
	PutIfUnchanged(context.Context, state.Settings, state.Settings) (bool, error)
	History(context.Context, int) ([]state.Entry, error)
}

type activityPageStore interface {
	HistoryPage(context.Context, int64, string, int) ([]state.Entry, bool, error)
}

type settingsEndpoints struct {
	managed             *Managed
	defaults            Overview
	origin              string
	canonicalOrigin     string
	browserOrigin       string
	db                  SettingsStore
	inventory           *inventoryEndpoints
	automatic           *AutomaticUpdate
	updateSnapshot      string
	notificationStatus  func(context.Context) (state.WebhookStatus, error)
	notificationTest    func(context.Context) state.WebhookStatus
	notificationHistory func(context.Context) ([]state.WebhookAttempt, error)
	notificationEnv     bool
	notificationDrafts  *notices.NotificationDrafts
	readOnly            bool
	draining            *atomic.Bool
	trustedProxies      []netip.Prefix
	release             controllerReleaseCache
}

// DrainGate lets main.go switch the controller into 503-for-mutations and
// unhealthy /healthz mode cleanly while draining in-flight HTTP work (M-3).
func NewDrainGate() *atomic.Bool { return &atomic.Bool{} }

func WithSettings(web fs.FS, defaults Overview, token, origin string, db SettingsStore, options ...InventoryOptions) (http.Handler, error) {
	if db == nil {
		return nil, errors.New("settings store required")
	}
	if origin != "" && !ValidOrigin(origin) {
		return nil, errors.New(OriginRuleMessage)
	}
	settings := &settingsEndpoints{
		defaults:        defaults,
		origin:          origin,
		canonicalOrigin: canonicalOriginString(origin),
		browserOrigin:   browserOriginString(origin),
		db:              db,
	}
	if len(options) > 1 {
		return nil, errors.New("one inventory configuration is allowed")
	}
	if len(options) == 1 {
		opt := options[0]
		settings.managed = opt.managed
		settings.automatic = opt.AutomaticUpdate
		settings.notificationStatus = opt.NotificationStatus
		settings.notificationTest = opt.NotificationTest
		settings.notificationHistory = opt.NotificationHistory
		settings.notificationEnv = opt.NotificationEnv
		settings.notificationDrafts = opt.NotificationDrafts
		settings.updateSnapshot = opt.UpdateSnapshotPath
		settings.readOnly = opt.ReadOnly
		settings.draining = opt.Draining
		settings.trustedProxies = opt.TrustedProxies
		if !validTrustedProxies(settings.trustedProxies) {
			return nil, errors.New("PABU_TRUSTED_PROXIES must name bounded proxy ranges: no wider than /8 for IPv4 or /32 for IPv6, at most 16 entries")
		}
		settings.release.disabled = opt.DisableControllerReleaseCheck
		if settings.updateSnapshot != "" && !upstream.ValidSnapshotPath(settings.updateSnapshot) {
			return nil, errors.New("PABU_UPDATE_SNAPSHOT must be an absolute canonical observation file path")
		}
		inventory, ok := db.(inventoryStore)
		if !ok {
			return nil, errors.New("inventory store is required")
		}
		e, err := makeInventory(settings, inventory, opt)
		if err != nil {
			return nil, err
		}
		settings.inventory = e
	}
	return handler(web, token, settings)
}

func (e *settingsEndpoints) isDraining() bool {
	return e != nil && e.draining != nil && e.draining.Load()
}

func (e *settingsEndpoints) effective(saved state.Settings) Overview {
	result := e.defaults
	if !result.ProjectLocked && saved.Project != "" {
		result.Project = saved.Project
	}
	if !result.BackupDirectoryLocked && saved.BackupDirectory != "" {
		result.BackupDirectory = saved.BackupDirectory
	}
	if e.readOnly {
		result.ReadOnly = true
	}
	if e.inventory != nil {
		if e.inventory.archive != nil {
			if e.inventory.archive.config.VaultDirectory != "" {
				result.VaultDirectory = e.inventory.archive.config.VaultDirectory
			}
			if e.inventory.archive.config.StageDirectory != "" {
				result.StageDirectory = e.inventory.archive.config.StageDirectory
			}
		}
		if e.inventory.schedule != nil && e.inventory.schedule.replica != nil {
			result.SecondaryVault = e.inventory.schedule.replica.dir
		}
	}
	return result
}

func (e *settingsEndpoints) overview(w http.ResponseWriter, r *http.Request) {
	settings, err := e.db.Get(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not load saved settings")
		return
	}
	respondJSON(w, http.StatusOK, e.effective(settings))
}

func (e *settingsEndpoints) activity(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	beforeRaw := strings.TrimSpace(r.URL.Query().Get("before"))
	limitRaw := strings.TrimSpace(r.URL.Query().Get("limit"))
	limit := 100
	if limitRaw != "" {
		parsed, err := strconv.Atoi(limitRaw)
		if err != nil || parsed < 1 || parsed > 200 {
			problem(w, http.StatusBadRequest, "Activity limit must be between 1 and 200")
			return
		}
		limit = parsed
	}
	var beforeID int64
	if beforeRaw != "" {
		parsed, err := strconv.ParseInt(beforeRaw, 10, 64)
		if err != nil || parsed <= 0 {
			problem(w, http.StatusBadRequest, "Invalid activity cursor")
			return
		}
		beforeID = parsed
	}
	if action != "" || beforeID > 0 || limitRaw != "" {
		if pager, ok := e.db.(activityPageStore); ok {
			entries, hasMore, err := pager.HistoryPage(r.Context(), beforeID, action, limit)
			if err != nil {
				problem(w, http.StatusServiceUnavailable, "Could not load activity")
				return
			}
			if entries == nil {
				entries = []state.Entry{}
			}
			var nextBefore int64
			if hasMore && len(entries) > 0 {
				nextBefore = entries[len(entries)-1].ID
			}
			respondJSON(w, http.StatusOK, struct {
				Entries    []state.Entry `json:"entries"`
				NextBefore int64         `json:"nextBefore,omitzero"`
			}{Entries: entries, NextBefore: nextBefore})
			return
		}
	}
	entries, err := e.db.History(r.Context(), limit)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not load activity")
		return
	}
	if entries == nil {
		entries = []state.Entry{}
	}
	respondJSON(w, http.StatusOK, struct {
		Entries []state.Entry `json:"entries"`
	}{entries})
}

func (e *settingsEndpoints) acceptsMutation(r *http.Request) bool {
	origin := e.canonicalOrigin
	if origin == "" && e.origin != "" {
		origin = canonicalOriginString(e.origin)
	}
	if origin == "" && loopbackHost(r.Host) {
		scheme := "http://"
		if r.TLS != nil {
			scheme = "https://"
		}
		origin = canonicalOriginString(scheme + r.Host)
	}
	origins := r.Header.Values("Origin")
	if origin == "" || len(origins) != 1 {
		return false
	}
	got, exact := exactOrigin(origins[0])
	if !exact {
		return false
	}
	if e.canonicalOrigin != "" {
		return e.originMatches(got)
	}
	return got == origin
}

// originMatches reports whether an origin, already in canonical form, is the
// configured one. It accepts the configured spelling, for scripts that send
// it as written, and the form a browser sends for the same address: an IPv6
// host such as [0:0:0:0:0:0:0:1] or [::ffff:127.0.0.1] reaches the controller
// from a browser as [::1] or [::ffff:7f00:1].
func (e *settingsEndpoints) originMatches(got string) bool {
	return got != "" && (got == e.canonicalOrigin || got == e.browserOrigin)
}

// expectedOriginHint is the address to open, as a browser writes it, so the
// dashboard's own mismatch checks compare like with like.
func (e *settingsEndpoints) expectedOriginHint() string {
	if e.origin != "" {
		return e.browserOrigin
	}
	return ""
}

func (e *settingsEndpoints) testNotification(w http.ResponseWriter, r *http.Request) {
	if !e.acceptsMutation(r) {
		problemWithHint(w, http.StatusForbidden, "Test notifications from the configured controller origin", e.expectedOriginHint())
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	if e.notificationTest == nil {
		problem(w, http.StatusNotFound, "Webhook notifications are not configured")
		return
	}
	status := e.notificationTest(r.Context())
	respondJSON(w, http.StatusOK, status)
}

func (e *settingsEndpoints) put(w http.ResponseWriter, r *http.Request) {
	if !e.acceptsMutation(r) {
		problemWithHint(w, http.StatusForbidden, "Settings can only be changed from the configured controller origin", e.expectedOriginHint())
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "Expected application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	fields := struct {
		Project         string          `json:"project"`
		BackupDirectory string          `json:"backupDirectory"`
		Expected        *state.Settings `json:"expected"`
	}{}
	if err != nil || jsonv2.Unmarshal(body, &fields, jsonv2.RejectUnknownMembers(true)) != nil {
		problem(w, http.StatusBadRequest, "Invalid settings payload")
		return
	}
	if !ValidProject(fields.Project) || !ValidBackupDirectory(fields.BackupDirectory) {
		problem(w, http.StatusBadRequest, "Use a lowercase Compose project name and a normalized absolute backup directory")
		return
	}
	stored, err := e.db.Get(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not load saved settings")
		return
	}
	current := e.effective(stored)
	if fields.Expected == nil {
		problem(w, http.StatusPreconditionRequired, "Load the saved settings before editing them")
		return
	}
	if fields.Expected.Project != current.Project || fields.Expected.BackupDirectory != current.BackupDirectory {
		problem(w, http.StatusPreconditionFailed, "The saved settings changed. Reload them before reapplying your edits")
		return
	}
	if (current.ProjectLocked && fields.Project != current.Project) ||
		(current.BackupDirectoryLocked && fields.BackupDirectory != current.BackupDirectory) {
		problem(w, http.StatusConflict, "An environment-managed value cannot be changed")
		return
	}
	next := stored
	if !current.ProjectLocked && fields.Project != current.Project {
		next.Project = fields.Project
	}
	if !current.BackupDirectoryLocked && fields.BackupDirectory != current.BackupDirectory {
		next.BackupDirectory = fields.BackupDirectory
	}
	if _, err := e.db.PutIfUnchanged(r.Context(), stored, next); err != nil {
		if errors.Is(err, state.ErrSettingsChanged) {
			problem(w, http.StatusPreconditionFailed, "The saved settings changed. Reload them before reapplying your edits")
		} else {
			problem(w, http.StatusServiceUnavailable, "Could not save settings")
		}
		return
	}
	respondJSON(w, http.StatusOK, e.effective(next))
}

// OriginRuleMessage is the startup error for a PABU_PUBLIC_ORIGIN that
// ValidOrigin refuses. It says what is accepted and what to do instead,
// because the common case is plain HTTP on a LAN address (issue 61).
const OriginRuleMessage = "PABU_PUBLIC_ORIGIN must be the exact address you open the dashboard at: " +
	"an HTTPS address (any host, such as https://192.168.1.10:8443 behind a TLS proxy) or plain HTTP on a loopback address (such as http://127.0.0.1:8088). " +
	"Plain HTTP on a LAN or public IP is refused because the password would cross the network unencrypted; " +
	"use an SSH tunnel or put HTTPS in front (README: Open the dashboard from another computer)"

// browserOriginString is canonicalOriginString with an IPv6 host written as
// the URL Standard serializes it, which is what browsers put in Origin and
// Host: lowercase, the first longest run of zero groups compressed, and an
// IPv4-mapped address in hex. Any other origin comes back unchanged.
func browserOriginString(raw string) string {
	canonical := canonicalOriginString(raw)
	u, err := url.Parse(canonical)
	if err != nil {
		return canonical
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !addr.Is6() || addr.Zone() != "" {
		return canonical
	}
	host := "[" + whatwgIPv6(addr) + "]"
	if port := u.Port(); port != "" {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

// whatwgIPv6 writes an IPv6 address the way the URL Standard serializes it.
func whatwgIPv6(addr netip.Addr) string {
	b := addr.As16()
	var groups [8]uint16
	for i := range groups {
		groups[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	start, length := -1, 0
	for i := 0; i < 8; {
		if groups[i] != 0 {
			i++
			continue
		}
		j := i
		for j < 8 && groups[j] == 0 {
			j++
		}
		if j-i >= 2 && j-i > length {
			start, length = i, j-i
		}
		i = j
	}
	var out strings.Builder
	for i := 0; i < 8; i++ {
		if i == start {
			out.WriteString("::")
			i += length - 1
			continue
		}
		if i > 0 && i != start+length {
			out.WriteByte(':')
		}
		out.WriteString(strconv.FormatUint(uint64(groups[i]), 16))
	}
	return out.String()
}

func ValidOrigin(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" || value != u.Scheme+"://"+u.Host {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && loopbackHost(u.Host)
}

func loopbackHost(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	if name == "localhost" {
		return true
	}
	// A portless IPv6 host keeps its brackets, such as [::1] or the
	// IPv4-mapped [::ffff:7f00:1], so strip them before parsing.
	if len(name) > 2 && name[0] == '[' && name[len(name)-1] == ']' {
		name = name[1 : len(name)-1]
	}
	addr, err := netip.ParseAddr(name)
	return err == nil && addr.IsLoopback()
}

func problem(w http.ResponseWriter, status int, message string) {
	type problemPayload struct {
		Error string `json:"error"`
	}
	respondJSON(w, status, problemPayload{message})
}

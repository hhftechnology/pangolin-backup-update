package controller

import (
	"context"
	"encoding/json"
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

type settingsEndpoints struct {
	defaults           Overview
	origin             string
	db                 SettingsStore
	inventory          *inventoryEndpoints
	automatic          *AutomaticUpdate
	updateSnapshot     string
	notificationStatus func(context.Context) (state.WebhookStatus, error)
}

func WithSettings(web fs.FS, defaults Overview, token, origin string, db SettingsStore, options ...InventoryOptions) (http.Handler, error) {
	if db == nil {
		return nil, errors.New("settings store required")
	}
	if origin != "" && !ValidOrigin(origin) {
		return nil, errors.New("PABU_PUBLIC_ORIGIN must be a canonical HTTPS origin or a loopback HTTP origin")
	}
	settings := &settingsEndpoints{defaults: defaults, origin: origin, db: db}
	if len(options) > 1 {
		return nil, errors.New("one inventory configuration is allowed")
	}
	if len(options) == 1 {
		settings.automatic = options[0].AutomaticUpdate
		settings.notificationStatus = options[0].NotificationStatus
		settings.updateSnapshot = options[0].UpdateSnapshotPath
		if settings.updateSnapshot != "" && !upstream.ValidSnapshotPath(settings.updateSnapshot) {
			return nil, errors.New("PABU_UPDATE_SNAPSHOT must be an absolute canonical observation file path")
		}
		inventory, ok := db.(inventoryStore)
		if !ok {
			return nil, errors.New("inventory store is required")
		}
		e, err := makeInventory(settings, inventory, options[0])
		if err != nil {
			return nil, err
		}
		settings.inventory = e
	}
	return handler(web, token, settings)
}

func (e *settingsEndpoints) effective(saved state.Settings) Overview {
	result := e.defaults
	if !result.ProjectLocked && saved.Project != "" {
		result.Project = saved.Project
	}
	if !result.BackupDirectoryLocked && saved.BackupDirectory != "" {
		result.BackupDirectory = saved.BackupDirectory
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
	entries, err := e.db.History(r.Context(), 100)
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
	origin := e.origin
	if origin == "" && loopbackHost(r.Host) {
		origin = "http://" + r.Host
		if r.TLS != nil {
			origin = "https://" + r.Host
		}
	}
	origins := r.Header.Values("Origin")
	return origin != "" && len(origins) == 1 && origins[0] == origin
}

func (e *settingsEndpoints) put(w http.ResponseWriter, r *http.Request) {
	if !e.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Settings can only be changed from the configured controller origin")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "Expected application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	fields := struct {
		Project         string          `json:"project"`
		BackupDirectory string          `json:"backupDirectory"`
		Expected        *state.Settings `json:"expected"`
	}{}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil {
		problem(w, http.StatusBadRequest, "Invalid settings payload")
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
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
	if name == "[::1]" {
		name = "::1"
	}
	addr, err := netip.ParseAddr(name)
	return err == nil && addr.IsLoopback()
}

func problem(w http.ResponseWriter, status int, message string) {
	respondJSON(w, status, struct {
		Error string `json:"error"`
	}{message})
}

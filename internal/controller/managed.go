package controller

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// One controller owns the state volume. Never overlap a capture, upgrade
// or cutover with another operation on a managed VPS.
var hostOperation sync.Mutex

func beginHostOperation() (func(), bool) {
	if !hostOperation.TryLock() {
		return nil, false
	}
	return hostOperation.Unlock, true
}

type workerConfig struct {
	Backup  *remoteSource
	Version *string
}

type ManagedOptions struct {
	backupTransport    backupTransport
	LoopbackBridge     bool
	Inventory          InventoryOptions
	Schedule           BackupScheduleOptions
	Version, StatePath string
	Receiver           notices.Options
}

type runtimeSet struct {
	handler        http.Handler
	schedule       *BackupSchedule
	automatic      *AutomaticUpdate
	hook           *notices.Webhook
	activeRevision int64
	cancel         context.CancelFunc
	done           sync.WaitGroup
}

func (s *runtimeSet) start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	if s.schedule != nil {
		s.done.Go(func() { s.schedule.Run(ctx) })
	}
	if s.automatic != nil {
		s.done.Go(func() { s.automatic.Run(ctx) })
	}
	if s.hook != nil {
		s.done.Go(func() { s.hook.Run(ctx) })
	}
}
func (s *runtimeSet) stop() { s.cancel(); s.done.Wait() }

type Managed struct {
	jobs     *operationHistory
	mu       sync.RWMutex
	ctx      context.Context
	current  *runtimeSet
	db       *state.Store
	opts     ManagedOptions
	config   workerConfig
	revision uint64
	build    func(InventoryOptions) (http.Handler, error)
}

func newRevision() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return (binary.BigEndian.Uint64(b[:]) >> 12) + 1
}

func NewManaged(ctx context.Context, web fs.FS, defaults Overview, token, origin string, db *state.Store, opts ManagedOptions) (*Managed, error) {
	m := &Managed{ctx: ctx, db: db, opts: opts, revision: newRevision()}
	jobs, openErr := openHistory(opts.StatePath + ".operations")
	if openErr != nil {
		return nil, openErr
	}
	m.jobs = jobs
	m.build = func(o InventoryOptions) (http.Handler, error) {
		return WithSettings(web, defaults, token, origin, db, o)
	}
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var hook *notices.Webhook
	var revision int64
	var err error
	if d := opts.Inventory.NotificationDrafts; d != nil {
		raw, readErr := d.LoadWorkers()
		if readErr != nil {
			return nil, readErr
		}
		if raw != nil {
			defer clear(raw)
			if json.Unmarshal(raw, &m.config) != nil {
				return nil, errors.New("invalid saved worker settings")
			}
		}
		if m.config.Backup != nil {
			m.config.Backup.transport = opts.backupTransport
		}
		hook, revision, err = d.Restore(setup, db, opts.Receiver)
	} else {
		for _, suffix := range []string{".active", ".workers"} {
			if _, err := os.Lstat(opts.StatePath + ".notification-draft" + suffix); !os.IsNotExist(err) {
				return nil, errors.New("private worker settings unavailable")
			}
		}
		hook, err = notices.ConfigureWithOptions(setup, opts.Receiver, db)
	}
	if err != nil {
		return nil, err
	}
	m.current, err = m.prepare(m.config, hook, revision)
	if err != nil {
		return nil, err
	}
	if b := m.config.Backup; b != nil && b.ID != "" {
		_, _ = backup.SweepStageWorkspaces(m.paths("scratch"))
	}
	m.current.start(ctx)
	return m, nil
}
func (m *Managed) Close() { m.mu.Lock(); defer m.mu.Unlock(); m.current.stop() }
func (m *Managed) paths(name string) string {
	return filepath.Join(filepath.Dir(m.opts.StatePath), "managed-"+name)
}

func (m *Managed) prepare(c workerConfig, hook *notices.Webhook, revision int64) (*runtimeSet, error) {
	o := m.opts.Inventory
	o.managed = m
	schedule := m.opts.Schedule
	version := m.opts.Version
	if c.Version != nil {
		version = *c.Version
	}
	if b := c.Backup; b != nil {
		o.StageArchive = StageArchiveOptions{}
		schedule = BackupScheduleOptions{}
		if b.ID != "" {
			for _, dir := range []string{"scratch", "source", "vault"} {
				if err := os.Mkdir(m.paths(dir), 0700); err != nil && !os.IsExist(err) {
					return nil, err
				}
				if _, ok := canonicalArchiveDirectory(m.paths(dir), true); !ok {
					return nil, errors.New("managed archive directory is unavailable")
				}
			}
			o.StageArchive = StageArchiveOptions{ID: b.ID, StageDirectory: m.paths("scratch"), SQLiteSourceDirectory: m.paths("source"), VaultDirectory: m.paths("vault"), Recipient: b.Recipient, RetentionScopeID: b.scopeID(), AllowEncryptedExport: "1", remote: b}
			if b.Time != "" {
				schedule = BackupScheduleOptions{Time: b.Time, Timezone: "UTC", AllowPause: true, AllowEdit: true}
			}
		}
	}
	var err error
	o.BackupSchedule, err = NewBackupSchedule(schedule)
	if err != nil {
		return nil, err
	}
	o.AutomaticUpdate, err = NewAutomaticUpdate(version, m.db)
	if err != nil {
		return nil, err
	}
	o.NotificationEnv = hook != nil && o.NotificationDrafts == nil
	o.NotificationStatus = hook.Status
	o.NotificationHistory = hook.RecentAttempts
	o.NotificationTest = hook.SendTest
	h, err := m.build(o)
	if err != nil {
		return nil, err
	}
	return &runtimeSet{handler: h, schedule: o.BackupSchedule, automatic: o.AutomaticUpdate, hook: hook, activeRevision: revision}, nil
}

type exclusiveRequest struct{}

func (m *Managed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/managed/") {
		if !m.mu.TryLock() {
			problem(w, 409, "Controller is busy. Refresh and retry.")
			return
		}
		defer m.mu.Unlock()
		r = r.WithContext(context.WithValue(r.Context(), exclusiveRequest{}, m))
	} else {
		m.mu.RLock()
		defer m.mu.RUnlock()
	}
	m.current.handler.ServeHTTP(w, r)
}

func (m *Managed) status(w http.ResponseWriter, r *http.Request) {
	b := m.config.Backup
	info := map[string]any{"enabled": m.opts.Inventory.StageArchive.ID != "", "managed": b != nil}
	if b != nil {
		info["enabled"] = b.ID != ""
		info["hostId"] = b.Host.ID
		info["stageId"] = b.ID
		info["time"] = b.Time
		info["recipient"] = b.Recipient
	}
	version := ""
	if a := m.current.automatic; a != nil {
		version = a.installed
	}
	respondJSON(w, 200, map[string]any{"revision": m.revision, "backups": info, "updates": map[string]any{"enabled": version != "", "installed": version}, "notifications": map[string]any{"enabled": m.current.hook != nil, "activeRevision": m.current.activeRevision}})
}

type workerChange struct {
	Revision      uint64 `json:"revision"`
	Action        string `json:"action"`
	DraftRevision int64  `json:"draftRevision"`
	Version       string `json:"version"`
	HostID        int64  `json:"hostId"`
	HostRevision  int64  `json:"hostRevision"`
	PrivateKey    string `json:"privateKey"`
	Recipient     string `json:"recipient"`
	Time          string `json:"time"`
}

func (e *settingsEndpoints) changeWorker(w http.ResponseWriter, r *http.Request) {
	m := e.managed
	if r.Context().Value(exclusiveRequest{}) != m || !e.acceptsPrivateNotificationSetup(r) {
		problem(w, 403, "Use the private HTTPS controller origin or direct loopback.")
		return
	}
	d := m.opts.Inventory.NotificationDrafts
	if d == nil {
		problem(w, 503, "Private settings storage is unavailable.")
		return
	}
	var in workerChange
	if !decodeInventory(w, r, &in) {
		return
	}
	if in.Revision != m.revision {
		problem(w, 409, "Configuration changed. Refresh before applying changes.")
		return
	}
	module := r.PathValue("module")
	if module == "recovery-key" && in.Action == "generate" {
		key, err := age.GenerateHybridIdentity()
		if err != nil {
			problem(w, 500, "Could not create a recovery key.")
			return
		}
		respondJSON(w, 200, map[string]string{"identity": key.String(), "recipient": key.Recipient().String()})
		return
	}
	enable := in.Action == "activate"
	if !enable && in.Action != "disable" {
		problem(w, 400, "Select activate or disable.")
		return
	}
	release, ok := beginHostOperation()
	if !ok {
		problem(w, 409, "A host operation is in progress.")
		return
	}
	defer release()
	next := m.config
	hook, active := m.current.hook, m.current.activeRevision
	switch module {
	case "backups":
		next.Backup = &remoteSource{}
		if enable {
			b, err := m.checkSource(r.Context(), in)
			if err != nil {
				problem(w, 400, err.Error())
				return
			}
			next.Backup = b
		}
	case "updates":
		version := ""
		if enable {
			if in.Version == "" {
				problem(w, 400, "Enter an installed version.")
				return
			}
			version = in.Version
		}
		next.Version = &version
	case "notifications":
		if enable && in.DraftRevision <= 0 {
			problem(w, 400, "Save a receiver before activation.")
			return
		}
	default:
		problem(w, 404, "Unknown module.")
		return
	}
	candidate, err := m.prepare(next, hook, active)
	if err != nil {
		problem(w, 400, "Check the version, schedule, controller origin and private storage.")
		return
	}
	old := m.current
	if module == "notifications" {
		old.stop()
		if enable {
			hook, err = d.Activate(r.Context(), m.db, in.DraftRevision)
			active = in.DraftRevision
		} else {
			err = d.Disable(r.Context(), m.db)
			hook = nil
			active = 0
		}
		if err == nil {
			candidate, err = m.prepare(next, hook, active)
		}
		if err != nil {
			old.start(m.ctx)
			problem(w, 409, "Receiver change could not be confirmed. Reload the saved draft and delivery status.")
			return
		}
	} else {
		raw, err := json.Marshal(next)
		defer clear(raw)
		if err != nil || d.SaveWorkers(raw) != nil {
			problem(w, 500, "Could not save worker settings.")
			return
		}
		old.stop()
	}
	m.config, m.current, m.revision = next, candidate, newRevision()
	candidate.start(m.ctx)
	if err := m.db.RecordAudit(r.Context(), "settings_updated", module+" "+in.Action, time.Now()); err != nil {
		slog.Warn("could not record settings change")
	}
	m.status(w, r)
}

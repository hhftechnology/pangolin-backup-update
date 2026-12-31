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
	"sync/atomic"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// One controller owns the state volume. Never overlap a capture, upgrade
// or cutover with another operation on a managed VPS.
var (
	hostOperation       sync.Mutex
	hostOperationActive atomic.Bool
)

func beginHostOperation() (func(), bool) {
	if !hostOperation.TryLock() {
		return nil, false
	}
	hostOperationActive.Store(true)
	return func() {
		hostOperationActive.Store(false)
		hostOperation.Unlock()
	}, true
}

// HostOperationRunning reports whether a backup capture over SSH, a Pangolin
// upgrade or a VPS migration is in progress, so shutdown can warn about it.
func HostOperationRunning() bool { return hostOperationActive.Load() }

type workerConfig struct {
	Backup  *remoteSource
	Version *string
}

type ManagedOptions struct {
	backupTransport    backupTransport
	hostCheckEvery     time.Duration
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
	watch          func(context.Context)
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
	if s.watch != nil {
		s.done.Go(func() { s.watch(ctx) })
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
	// enrollments are the operator's SSH enrollments (PABU_SSH_ENROLLMENTS).
	enrollments map[string]enrollment
}

func newRevision() uint64 {
	var b [8]byte
	rand.Read(b[:])
	return (binary.BigEndian.Uint64(b[:]) >> 12) + 1
}

func NewManaged(ctx context.Context, web fs.FS, defaults Overview, token, origin string, db *state.Store, opts ManagedOptions) (*Managed, error) {
	m := &Managed{ctx: ctx, db: db, opts: opts, revision: newRevision()}
	enrollments, enrollErr := parseEnrollments(opts.Inventory.EnrollmentsJSON)
	if enrollErr != nil {
		return nil, enrollErr
	}
	m.enrollments = enrollments
	jobs, openErr := openHistory(opts.StatePath + ".operations")
	if openErr != nil {
		return nil, openErr
	}
	m.jobs = jobs
	for _, op := range jobs.interrupted {
		if op == "migration" {
			recordAudit(db, "migration_finished", "interrupted by a controller restart")
		} else {
			recordAudit(db, "pangolin_upgrade_finished", "unknown after a controller restart")
		}
	}
	m.build = func(o InventoryOptions) (http.Handler, error) {
		return WithSettings(web, defaults, token, origin, db, o)
	}
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var hook *notices.Webhook
	var revision int64
	d := opts.Inventory.NotificationDrafts
	config, err := loadWorkerConfig(d, opts.StatePath)
	if err != nil {
		return nil, err
	}
	m.config = config
	if m.config.Backup != nil {
		m.config.Backup.transport = opts.backupTransport
		m.config.Backup.enrollments = m.enrollments
	}
	if d != nil {
		hook, revision, err = d.Restore(setup, db, opts.Receiver)
	} else {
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

// loadWorkerConfig reads the worker settings saved in Settings. Without
// private storage it refuses when saved settings exist, so they are never
// quietly replaced by the environment.
func loadWorkerConfig(d *notices.NotificationDrafts, statePath string) (workerConfig, error) {
	var c workerConfig
	if d == nil {
		for _, suffix := range []string{".active", ".workers"} {
			if _, err := os.Lstat(statePath + ".notification-draft" + suffix); !os.IsNotExist(err) {
				return c, errors.New("private worker settings unavailable")
			}
		}
		return c, nil
	}
	raw, err := d.LoadWorkers()
	if err != nil || raw == nil {
		return c, err
	}
	defer clear(raw)
	if json.Unmarshal(raw, &c) != nil {
		return workerConfig{}, errors.New("invalid saved worker settings")
	}
	return c, nil
}

// effectiveWorkerOptions lays saved worker settings over the environment:
// a saved SSH source replaces the environment's staged archive and
// schedule, keeping its safety settings, and a saved version replaces the
// environment's. It writes nothing, so the config check shares it.
func effectiveWorkerOptions(opts ManagedOptions, c workerConfig, paths func(string) string) (InventoryOptions, BackupScheduleOptions, string) {
	o, schedule, version := opts.Inventory, opts.Schedule, opts.Version
	if c.Version != nil {
		version = *c.Version
	}
	if b := c.Backup; b != nil {
		env := o.StageArchive
		o.StageArchive = StageArchiveOptions{}
		schedule = BackupScheduleOptions{}
		if b.ID != "" {
			o.StageArchive = managedArchiveOptions(b, env, paths)
			if b.Time != "" {
				schedule = managedScheduleOptions(b, opts.Schedule)
			}
		}
	}
	return o, schedule, version
}

// makeManagedDirectories creates the private archive folders that a saved
// SSH source uses.
func makeManagedDirectories(c workerConfig, paths func(string) string) error {
	if c.Backup == nil || c.Backup.ID == "" {
		return nil
	}
	for _, dir := range []string{"scratch", "source", "vault"} {
		if err := os.Mkdir(paths(dir), 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if _, ok := canonicalArchiveDirectory(paths(dir), true); !ok {
			return errors.New("managed archive directory is unavailable")
		}
	}
	return nil
}

func (m *Managed) prepare(c workerConfig, hook *notices.Webhook, revision int64) (*runtimeSet, error) {
	if err := makeManagedDirectories(c, m.paths); err != nil {
		return nil, err
	}
	o, schedule, version := effectiveWorkerOptions(m.opts, c, m.paths)
	o.managed = m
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
	set := &runtimeSet{handler: h, schedule: o.BackupSchedule, automatic: o.AutomaticUpdate, hook: hook, activeRevision: revision}
	if b := c.Backup; b != nil && b.ID != "" {
		jobs, every := m.jobs, m.opts.hostCheckEvery
		if every <= 0 {
			every = backupHostInterval
		}
		db := m.db
		set.watch = func(ctx context.Context) { watchBackupHost(ctx, b, jobs, every, db) }
	}
	return set, nil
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
		info["timezone"] = b.zone()
		info["recipient"] = b.Recipient
		info["sudo"] = b.Sudo
	}
	env, archive := m.opts.Schedule, m.opts.Inventory.StageArchive
	freshness := env.FreshnessHours
	if freshness <= 0 && b != nil && b.Time != "" {
		freshness = defaultManagedFreshnessHours
	}
	timeout := archive.CaptureTimeout
	if timeout == "" && b != nil {
		timeout = remoteCaptureTimeout
	}
	info["safety"] = map[string]any{
		"freshnessHours": freshness, "maxRetries": env.MaxRetries, "catchUp": env.CatchUp,
		"keepRecent": archive.RetentionKeep, "maxArchiveMb": archive.MaxArchiveMB, "captureTimeout": timeout,
		"secondaryVault": env.ReplicaDirectory != "",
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
	Timezone      string `json:"timezone"`
	Identity      string `json:"identity"`
}

func (e *settingsEndpoints) changeWorker(w http.ResponseWriter, r *http.Request) {
	m := e.managed
	if r.Context().Value(exclusiveRequest{}) != m {
		problem(w, 403, "Use the private HTTPS controller origin or direct loopback.")
		return
	}
	if e.refusePrivate(w, r, "Use the private HTTPS controller origin or direct loopback") {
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
	if module == "recovery-key" && in.Action == "verify" {
		respondJSON(w, 200, map[string]bool{"matches": identityMatches(in.Identity, in.Recipient)})
		in.Identity = ""
		return
	}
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

// remoteCaptureTimeout leaves room for an SSH sign-in, the online SQLite
// snapshot and the transfer over a slow link.
const remoteCaptureTimeout = "5m"

// managedArchiveOptions keeps the operator's environment safety settings
// (size limit, retention, ledger export, capture timeout) for SSH backups.
// SSH backups hold the whole stack, so an enrolled recovery worker's
// verifier, profile and mailbox apply to them too.
func managedArchiveOptions(b *remoteSource, env StageArchiveOptions, paths func(string) string) StageArchiveOptions {
	timeout := env.CaptureTimeout
	if timeout == "" {
		timeout = remoteCaptureTimeout
	}
	return StageArchiveOptions{
		ID: b.ID, StageDirectory: paths("scratch"), SQLiteSourceDirectory: paths("source"), VaultDirectory: paths("vault"),
		Recipient: b.Recipient, RetentionScopeID: b.scopeID(), AllowEncryptedExport: "1", remote: b,
		RetentionKeep: env.RetentionKeep, MaxArchiveMB: env.MaxArchiveMB, CaptureTimeout: timeout,
		LedgerExport: env.LedgerExport, RecoveryVerifier: env.RecoveryVerifier, RecoveryProfile: env.RecoveryProfile,
		RescueMailbox: env.RescueMailbox,
	}
}

// defaultManagedFreshnessHours warns a little after one missed daily run.
const defaultManagedFreshnessHours = 26

// managedScheduleOptions keeps retries, catch-up, freshness alerts and the
// secondary vault from the environment. Automatic quarantine needs the
// recovery verifier, which SSH database backups do not have.
func managedScheduleOptions(b *remoteSource, env BackupScheduleOptions) BackupScheduleOptions {
	freshness := env.FreshnessHours
	if freshness <= 0 {
		freshness = defaultManagedFreshnessHours
	}
	return BackupScheduleOptions{
		Time: b.Time, Timezone: b.zone(), AllowPause: true, AllowEdit: true,
		MaxRetries: env.MaxRetries, CatchUp: env.CatchUp,
		FreshnessHours: freshness, ReplicaDirectory: env.ReplicaDirectory, ReplicaMarker: env.ReplicaMarker,
	}
}

// identityMatches reports whether a saved recovery key file holds the private
// identity for recipient. Nothing is stored or logged.
func identityMatches(identity, recipient string) bool {
	if len(identity) > 16<<10 || backup.ValidateRecipient(recipient) != nil {
		return false
	}
	ids, err := age.ParseIdentities(strings.NewReader(identity))
	if err != nil {
		return false
	}
	for _, id := range ids {
		if h, ok := id.(*age.HybridIdentity); ok && h.Recipient().String() == strings.TrimSpace(recipient) {
			return true
		}
	}
	return false
}

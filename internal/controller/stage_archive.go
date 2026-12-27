package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const (
	maxStagedArchiveBytes     = 64 << 20
	defaultCaptureTimeout     = 30 * time.Second
	maxConfigurableArchiveMB  = 2048
	defaultMaxStackStageAge   = 0
	warningThresholdNumerator = 3
)

type StageArchiveOptions struct {
	remote                                        *remoteSource
	ID, StageDirectory, VaultDirectory, Recipient string
	SQLiteSourceDirectory, StackStageDirectory    string
	RetentionScopeID, RetentionKeep               string
	RetiredRetentionScopes                        string
	RecoveryVerifier, RetentionQuarantine         string
	AllowEncryptedExport                          string
	AllowQuarantineDelete                         string
	RecoveryProfile                               string
	RescueMailbox                                 string
	MaxArchiveMB                                  string
	CaptureTimeout                                string
	StackStageMaxAge                              string
	LedgerExport                                  string
}

// fullStack reports whether each archive holds the whole stack (Compose and
// config files with the database), as a recovery worker needs: either from
// a prepared stack stage or from an SSH backup of a VPS.
func (o StageArchiveOptions) fullStack() bool {
	return o.StackStageDirectory != "" || o.remote != nil
}

type stageArchiveStore interface {
	StageArchive(context.Context, string) (*state.StageArchive, error)
	StageArchiveHistory(context.Context) ([]state.StageArchiveEntry, error)
	SetStageArchiveProtection(context.Context, string, string, bool) error
	ReserveStageArchive(context.Context, string, time.Time) error
	ReserveScopedStageArchive(context.Context, string, time.Time, string) error
	FinishStageArchive(context.Context, string, string, time.Time) error
}

// stageArchiveExtendedStore captures optional v17 Store methods so existing
// minimal test doubles continue to satisfy stageArchiveStore cleanly.
type stageArchiveExtendedStore interface {
	StageArchiveEntryByID(context.Context, string) (*state.StageArchiveEntry, error)
	FinishStageArchiveResult(context.Context, string, string, bool, string, time.Time) error
	ActiveManualStageID(context.Context, string) (string, error)
	AllocateManualStageID(context.Context, string, time.Time) (string, error)
	AcknowledgeStageArchive(context.Context, string, time.Time) error
	RetireMissingArchive(context.Context, string, string, string, time.Time) error
	SaveRescueJob(context.Context, state.RescueJobRecord, time.Time) error
	ReadRescueJob(context.Context, string, string) (*state.RescueJobRecord, error)
	DeleteRescueJob(context.Context, string, string, string) error
	RecordAudit(context.Context, string, string, time.Time) error
}

type stagedArchiveEndpoints struct {
	config         StageArchiveOptions
	settings       *settingsEndpoints
	db             stageArchiveStore
	slot           chan struct{}
	exportSlot     chan struct{}
	scope          string
	retiredScopes  []string
	keep           int
	maxBytes       int64
	captureTimeout time.Duration
	stackMaxAge    time.Duration
	verifier       *recoveryReceiptVerifier
}

type stageArchiveResponse struct {
	Enabled                      bool                  `json:"enabled"`
	StageID                      string                `json:"stageId,omitempty"`
	ActiveManualStageID          string                `json:"activeManualStageId,omitempty"`
	Source                       string                `json:"source,omitempty"`
	ArchiveName                  string                `json:"archiveName,omitempty"`
	Attempt                      *state.StageArchive   `json:"attempt"`
	History                      []archiveHistoryEntry `json:"history"`
	RetentionKeep                int                   `json:"retentionKeep,omitempty"`
	RetentionReviewAvailable     bool                  `json:"retentionReviewAvailable,omitempty"`
	RetentionQuarantineAvailable bool                  `json:"retentionQuarantineAvailable,omitempty"`
	QuarantineDeleteAvailable    bool                  `json:"quarantineDeleteAvailable,omitempty"`
	CanAllocateNext              bool                  `json:"canAllocateNext,omitempty"`
	MaxArchiveBytes              int64                 `json:"maxArchiveBytes,omitempty"`
}

func configureStageArchive(settings *settingsEndpoints, db inventoryStore, opts StageArchiveOptions) (*stagedArchiveEndpoints, error) {
	archiveDB, _ := db.(stageArchiveStore)
	e := &stagedArchiveEndpoints{
		settings:       settings,
		db:             archiveDB,
		slot:           make(chan struct{}, 1),
		exportSlot:     make(chan struct{}, 1),
		maxBytes:       maxStagedArchiveBytes,
		captureTimeout: defaultCaptureTimeout,
	}
	if opts == (StageArchiveOptions{}) {
		return e, nil
	}
	if !state.ValidStageID(opts.ID) || state.IsScheduledArchiveID(opts.ID) || !validArchiveDirectories(opts) ||
		backup.ValidateRecipient(opts.Recipient) != nil || (settings.origin == "" && opts.remote == nil) {
		return nil, errors.New("staged archive requires a stage ID, disjoint private stage and vault, a public hybrid age recipient, and the configured controller origin; SQLite capture also requires an independent, canonical Linux source directory; a prepared stack stage must be separate and requires SQLite capture")
	}
	if archiveDB == nil {
		return nil, errors.New("staged archive requires durable controller state")
	}
	maxBytes, err := parseArchiveMaxBytes(opts.MaxArchiveMB)
	if err != nil {
		return nil, err
	}
	captureTimeout, err := parseCaptureTimeout(opts.CaptureTimeout)
	if err != nil {
		return nil, err
	}
	stackMaxAge, err := parseStackStageMaxAge(opts.StackStageMaxAge)
	if err != nil {
		return nil, err
	}
	scope, keep, err := retentionScope(opts)
	if err != nil {
		return nil, err
	}
	retiredScopes, err := parseRetiredScopes(opts.RetiredRetentionScopes, scope)
	if err != nil {
		return nil, err
	}
	e.verifier, err = configureRecoveryReceiptVerifier(opts, db, scope)
	if err != nil {
		return nil, err
	}
	if opts.RetentionQuarantine != "" && (opts.RetentionQuarantine != "1" || runtime.GOOS != "linux" || e.verifier == nil) {
		return nil, errors.New("retention quarantine requires Linux and an enrolled recovery verifier")
	}
	if opts.AllowQuarantineDelete != "" && (opts.AllowQuarantineDelete != "1" || opts.RetentionQuarantine != "1" || runtime.GOOS != "linux" || e.verifier == nil) {
		return nil, errors.New("audited quarantine deletion requires PABU_RETENTION_QUARANTINE=1 on Linux with an enrolled recovery verifier")
	}
	if opts.AllowEncryptedExport != "" && (opts.AllowEncryptedExport != "1" || runtime.GOOS != "linux" || scope == "") {
		return nil, errors.New("encrypted export requires Linux and an explicit compatible source/vault enrollment")
	}
	if opts.RescueMailbox != "" && (runtime.GOOS != "linux" || !rescuestage.ValidMailbox(opts.RescueMailbox) || scope == "" || !opts.fullStack()) {
		return nil, errors.New("the rescue staging worker requires Linux, a private mailbox directory and a scoped recovery bundle")
	}
	e.config, e.scope, e.retiredScopes, e.keep = opts, scope, retiredScopes, keep
	e.maxBytes, e.captureTimeout, e.stackMaxAge = maxBytes, captureTimeout, stackMaxAge
	return e, nil
}

func parseArchiveMaxBytes(raw string) (int64, error) {
	if raw == "" {
		return maxStagedArchiveBytes, nil
	}
	mb, err := strconv.Atoi(raw)
	if err != nil || mb < 1 || mb > maxConfigurableArchiveMB || strconv.Itoa(mb) != raw {
		return 0, errors.New("PABU_MAX_ARCHIVE_MB must be a whole number from 1 to 2048")
	}
	return int64(mb) << 20, nil
}

func parseCaptureTimeout(raw string) (time.Duration, error) {
	if raw == "" {
		return defaultCaptureTimeout, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 5*time.Second || d > 15*time.Minute {
		return 0, errors.New("PABU_CAPTURE_TIMEOUT must be a valid duration from 5s to 15m")
	}
	return d, nil
}

func parseStackStageMaxAge(raw string) (time.Duration, error) {
	if raw == "" {
		return defaultMaxStackStageAge, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Minute || d > 365*24*time.Hour {
		return 0, errors.New("PABU_STACK_STAGE_MAX_AGE must be a valid duration from 1m to 8760h")
	}
	return d, nil
}

func (e *stagedArchiveEndpoints) maxArchiveBytes() int64 {
	if e != nil && e.maxBytes > 0 {
		return e.maxBytes
	}
	return maxStagedArchiveBytes
}

func (e *stagedArchiveEndpoints) maxCiphertextBytes() int64 {
	return e.maxArchiveBytes() + (8 << 20)
}

func (e *stagedArchiveEndpoints) effectiveCaptureTimeout() time.Duration {
	if e != nil && e.captureTimeout > 0 {
		return e.captureTimeout
	}
	return defaultCaptureTimeout
}

func (e *stagedArchiveEndpoints) extDB() stageArchiveExtendedStore {
	if e == nil || e.db == nil {
		return nil
	}
	ext, _ := e.db.(stageArchiveExtendedStore)
	return ext
}

func (e *stagedArchiveEndpoints) currentManualStageID(ctx context.Context) (string, error) {
	if e.config.ID == "" {
		return "", nil
	}
	if ext := e.extDB(); ext != nil {
		return ext.ActiveManualStageID(ctx, e.config.ID)
	}
	return e.config.ID, nil
}

func validArchiveDirectories(opts StageArchiveOptions) bool {
	source, stack := opts.SQLiteSourceDirectory, opts.StackStageDirectory
	if (source != "" && runtime.GOOS != "linux") || (stack != "" && source == "") {
		return false
	}
	type inputDirectory struct {
		path    string
		private bool
	}
	inputs := []inputDirectory{{opts.StageDirectory, true}, {opts.VaultDirectory, true}}
	if source != "" {
		inputs = append(inputs, inputDirectory{source, false})
	}
	if stack != "" {
		inputs = append(inputs, inputDirectory{stack, true})
	}
	seen := make([]os.FileInfo, 0, len(inputs))
	for _, input := range inputs {
		if !ValidBackupDirectory(input.path) {
			return false
		}
		info, ok := canonicalArchiveDirectory(input.path, input.private)
		if !ok {
			return false
		}
		for j, other := range seen {
			if os.SameFile(info, other) || !disjointDirs(input.path, inputs[j].path) {
				return false
			}
		}
		seen = append(seen, info)
	}
	return true
}

func disjointDirs(a, b string) bool {
	return a != b && !strings.HasPrefix(a, b+string(filepath.Separator)) &&
		!strings.HasPrefix(b, a+string(filepath.Separator))
}

func canonicalArchiveDirectory(path string, private bool) (os.FileInfo, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return nil, false
	}
	info, err := os.Lstat(path)
	return info, err == nil && info.IsDir() && (!private || info.Mode().Perm()&0077 == 0)
}

func (e *stagedArchiveEndpoints) status(w http.ResponseWriter, r *http.Request) {
	e.respond(w, r.Context())
}

func (e *stagedArchiveEndpoints) respond(w http.ResponseWriter, ctx context.Context) {
	status := stageArchiveResponse{
		History:                      []archiveHistoryEntry{},
		RetentionKeep:                e.keep,
		RetentionReviewAvailable:     e.verifier != nil && e.scope != "",
		RetentionQuarantineAvailable: e.config.RetentionQuarantine == "1",
		QuarantineDeleteAvailable:    e.config.RetentionQuarantine == "1" && e.config.AllowQuarantineDelete == "1",
		MaxArchiveBytes:              e.maxArchiveBytes(),
	}
	if e.db != nil {
		history, err := e.db.StageArchiveHistory(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read archive history")
			return
		}
		status.History = previewRetention(history, e.scope, e.keep, e.retiredScopes...)
		if err := e.loadRecoveryEvidence(ctx, status.History); err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not verify recorded recovery evidence")
			return
		}
		// Use best-effort quarantine inspection in status listings so one malformed
		// quarantine entry flags its row without blocking the entire page (B-12).
		if err := e.markQuarantinedBestEffort(status.History); err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not confirm archive locations")
			return
		}
		for i := range status.History {
			entry := &status.History[i]
			enrolled := e.enrolledSealedEntry(*entry)
			entry.EncryptedExportAvailable = e.exportableSealedEntry(*entry) && e.config.AllowEncryptedExport == "1"
			entry.OfflineRescueAvailable = enrolled && e.config.fullStack()
			entry.RescueStageAvailable = entry.OfflineRescueAvailable && e.config.RescueMailbox != ""
		}
	}
	if e.config.ID != "" {
		activeID, err := e.currentManualStageID(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read active manual backup stage")
			return
		}
		attempt, err := e.db.StageArchive(ctx, activeID)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read the archive attempt")
			return
		}
		status.Source = e.sourceKind()
		status.Enabled, status.StageID, status.ActiveManualStageID = true, activeID, activeID
		status.ArchiveName, status.Attempt = activeID+".age", attempt
		if e.extDB() != nil && attempt != nil &&
			(attempt.Status == "sealed" || (attempt.Status == "unconfirmed" && attempt.ReviewedAt != nil)) {
			status.CanAllocateNext = true
		}
	}
	respondJSON(w, http.StatusOK, status)
}

// allocateManualStage generates a fresh manual stage ID once the previous
// attempt is sealed or explicitly marked reviewed (H-4).
func (e *stagedArchiveEndpoints) allocateManualStage(w http.ResponseWriter, r *http.Request) {
	ext := e.extDB()
	if e.config.ID == "" || ext == nil {
		problem(w, http.StatusNotFound, "Staged archive allocation is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Prepare another manual backup from the configured controller origin")
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "Another archive operation is already running")
		return
	}
	if _, err := ext.AllocateManualStageID(r.Context(), e.config.ID, time.Now()); err != nil {
		problem(w, http.StatusConflict, err.Error())
		return
	}
	e.respond(w, r.Context())
}

// acknowledgeAttempt marks an unconfirmed or interrupted attempt as reviewed so
// operators can safely allocate a replacement manual stage ID (H-4).
func (e *stagedArchiveEndpoints) acknowledgeAttempt(w http.ResponseWriter, r *http.Request) {
	ext := e.extDB()
	if ext == nil || e.config.ID == "" {
		problem(w, http.StatusNotFound, "Staged archive review is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Mark the attempt reviewed from the configured controller origin")
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	id := r.PathValue("id")
	if err := ext.AcknowledgeStageArchive(r.Context(), id, time.Now()); err != nil {
		problem(w, http.StatusConflict, "Archive attempt cannot be marked reviewed")
		return
	}
	e.respond(w, r.Context())
}

func (e *stagedArchiveEndpoints) create(w http.ResponseWriter, r *http.Request) {
	if e.config.ID == "" {
		problem(w, http.StatusNotFound, "Staged archive is not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Create the archive from the configured controller origin")
		return
	}
	if !noRequestBody(w, r) {
		return
	}
	if !validArchiveDirectories(e.config) {
		problem(w, http.StatusServiceUnavailable, "The approved source, stage, or vault is no longer available")
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "Another archive is being captured")
		return
	}
	stageID, err := e.currentManualStageID(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not resolve the active manual backup stage")
		return
	}
	if err := e.db.ReserveScopedStageArchive(r.Context(), stageID, time.Now(), e.scope); err != nil {
		if errors.Is(err, state.ErrStageArchiveExists) {
			problem(w, http.StatusConflict, "This stage already has an attempt. Check its recorded result and the vault before trying another stage")
			return
		}
		problem(w, http.StatusServiceUnavailable, "Could not reserve the archive attempt")
		return
	}
	// The operation was accepted and recorded. A disconnected browser must
	// not cancel it or encourage a duplicate. A stopped process still leaves
	// the reservation unconfirmed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), e.effectiveCaptureTimeout())
	digest, substatus, err := e.publishDetailed(ctx, stageID)
	cancel()
	var failed captureFailure
	if err != nil {
		digest = ""
		failed = logCaptureFailure(stageID, err).withLimit(e.maxArchiveBytes())
	}
	// Preserve the result of an accepted attempt even if the browser closed.
	// A crash leaves reserved (unconfirmed); we never infer the file's state
	// or retry with the same ID after an interrupted publish.
	cleanup, done := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer done()
	if finishErr := e.finishStageArchive(cleanup, stageID, digest, substatus, failed.Reason, time.Now()); finishErr != nil {
		problem(w, http.StatusServiceUnavailable, "Archive completion could not be recorded. Check the vault before retrying")
		return
	}
	if digest != "" {
		e.exportLedgerSnapshot(context.WithoutCancel(r.Context()))
	}
	if failed.Reason != "" {
		// The attempt is recorded as unconfirmed with its reason. Say so with
		// a failure status, so neither the dashboard nor a script reads it as
		// a saved backup.
		problemWithReason(w, http.StatusBadGateway, failed.problem(), failed.Reason)
		return
	}
	e.respond(w, cleanup)
}

func (e *stagedArchiveEndpoints) finishStageArchive(ctx context.Context, id, digest, substatus, failure string, now time.Time) error {
	if ext := e.extDB(); ext != nil {
		return ext.FinishStageArchiveResult(ctx, id, digest, substatus == "cleanup_warning", failure, now)
	}
	return e.db.FinishStageArchive(ctx, id, digest, now)
}

// captureMaxEntries bounds the files and folders in a manual or scheduled
// backup. PABU_MAX_ARCHIVE_MB does not change it.
const captureMaxEntries = 1000

func (e *stagedArchiveEndpoints) publishDetailed(ctx context.Context, id string) (_ string, _ string, resultErr error) {
	limits := backup.Limits{MaxBytes: e.maxArchiveBytes(), MaxFiles: captureMaxEntries}
	stage := e.config.StageDirectory
	if e.config.SQLiteSourceDirectory != "" {
		workspace, err := os.MkdirTemp(stage, ".pabu-capture-")
		if err != nil {
			return "", "", err
		}
		defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(workspace)) }()
		if e.config.remote != nil {
			stage = filepath.Join(workspace, "snapshot")
			err = e.config.remote.capture(ctx, e.settings.inventory.db, e.settings.inventory.jobs, stage, limits.MaxBytes)
		} else if e.config.StackStageDirectory != "" {
			stage, err = backup.StagePangolinBundle(ctx, e.config.SQLiteSourceDirectory, e.config.StackStageDirectory, workspace, limits)
		} else {
			stage = filepath.Join(workspace, "snapshot")
			err = backup.StagePangolinSQLiteWithLimit(ctx, e.config.SQLiteSourceDirectory, stage, limits.MaxBytes)
		}
		if err != nil {
			return "", "", err
		}
	}
	res, err := backup.PublishEncryptedDetailed(ctx, stage, filepath.Join(e.config.VaultDirectory, id+".age"),
		limits, e.config.Recipient)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", errCaptureSeal, err)
	}
	substatus := ""
	if res.CleanupErr != nil {
		substatus = "cleanup_warning"
	}
	return res.Digest, substatus, nil
}

// exportLedgerSnapshot writes a best-effort encrypted ledger-latest.json.age
// snapshot in VaultDirectory alongside sealed archives when enabled (§7.6).
func (e *stagedArchiveEndpoints) exportLedgerSnapshot(ctx context.Context) {
	if e == nil || e.config.LedgerExport != "1" || e.db == nil || e.config.VaultDirectory == "" || e.config.Recipient == "" {
		return
	}
	snapCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	history, err := e.db.StageArchiveHistory(snapCtx)
	if err != nil {
		return
	}
	data, err := json.MarshalIndent(struct {
		ExportedAt string                    `json:"exportedAt"`
		Scope      string                    `json:"scope,omitempty"`
		Archives   []state.StageArchiveEntry `json:"archives"`
	}{
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Scope:      e.scope,
		Archives:   history,
	}, "", "  ")
	if err != nil {
		return
	}
	tmpDir, err := os.MkdirTemp(e.config.StageDirectory, ".pabu-ledger-")
	if err != nil {
		return
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	if err := os.WriteFile(filepath.Join(tmpDir, "ledger.json"), data, 0600); err != nil {
		return
	}
	target := filepath.Join(e.config.VaultDirectory, "ledger-latest.json.age")
	staged := filepath.Join(e.config.VaultDirectory, ".ledger-latest.json.age.tmp")
	_ = os.Remove(staged)
	limits := backup.Limits{MaxBytes: 8 << 20, MaxFiles: 10}
	if _, err := backup.PublishEncryptedWithDigest(snapCtx, tmpDir, staged, limits, e.config.Recipient); err != nil {
		_ = os.Remove(staged)
		return
	}
	if err := os.Rename(staged, target); err != nil {
		_ = os.Remove(staged)
	}
}

// The controller reaches optional store features through these interfaces.
// Assert at compile time that the real store has them, so a signature drift
// cannot silently switch a feature off in production.
var (
	_ stageArchiveExtendedStore     = (*state.Store)(nil)
	_ scheduledArchiveExtendedStore = (*state.Store)(nil)
	_ inventoryExtendedStore        = (*state.Store)(nil)
	_ recoveryReceiptExtendedStore  = (*state.Store)(nil)
	_ recoveryReceiptStore          = (*state.Store)(nil)
	_ rehearsalRecoveryStore        = (*state.Store)(nil)
	_ scheduledArchiveStore         = (*state.Store)(nil)
	_ scheduledReplicaStore         = (*state.Store)(nil)
	_ activityPageStore             = (*state.Store)(nil)
	_ stageArchiveStore             = (*state.Store)(nil)
	_ auditRecorder                 = (*state.Store)(nil)
)

package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescuestage"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const maxStagedArchiveBytes = 64 << 20

type StageArchiveOptions struct {
	ID, StageDirectory, VaultDirectory, Recipient string
	SQLiteSourceDirectory, StackStageDirectory    string
	RetentionScopeID, RetentionKeep               string
	RecoveryVerifier, RetentionQuarantine         string
	AllowEncryptedExport                          string
	RecoveryProfile                               string
	RescueMailbox                                 string
}

type stageArchiveStore interface {
	StageArchive(context.Context, string) (*state.StageArchive, error)
	StageArchiveHistory(context.Context) ([]state.StageArchiveEntry, error)
	SetStageArchiveProtection(context.Context, string, string, bool) error
	ReserveStageArchive(context.Context, string, time.Time) error
	ReserveScopedStageArchive(context.Context, string, time.Time, string) error
	FinishStageArchive(context.Context, string, string, time.Time) error
}

type stagedArchiveEndpoints struct {
	config   StageArchiveOptions
	settings *settingsEndpoints
	db       stageArchiveStore
	slot     chan struct{}
	scope    string
	keep     int
	verifier *recoveryReceiptVerifier
}

type stageArchiveResponse struct {
	Enabled                      bool                  `json:"enabled"`
	StageID                      string                `json:"stageId,omitempty"`
	Source                       string                `json:"source,omitempty"`
	ArchiveName                  string                `json:"archiveName,omitempty"`
	Attempt                      *state.StageArchive   `json:"attempt"`
	History                      []archiveHistoryEntry `json:"history"`
	RetentionKeep                int                   `json:"retentionKeep,omitempty"`
	RetentionReviewAvailable     bool                  `json:"retentionReviewAvailable,omitempty"`
	RetentionQuarantineAvailable bool                  `json:"retentionQuarantineAvailable,omitempty"`
}

func configureStageArchive(settings *settingsEndpoints, db inventoryStore, opts StageArchiveOptions) (*stagedArchiveEndpoints, error) {
	archiveDB, _ := db.(stageArchiveStore)
	e := &stagedArchiveEndpoints{settings: settings, db: archiveDB, slot: make(chan struct{}, 1)}
	if opts == (StageArchiveOptions{}) {
		return e, nil
	}
	if !state.ValidStageID(opts.ID) || state.IsScheduledArchiveID(opts.ID) || !validArchiveDirectories(opts) ||
		backup.ValidateRecipient(opts.Recipient) != nil || settings.origin == "" {
		return nil, errors.New("staged archive requires a stage ID, disjoint private stage and vault, a public hybrid age recipient, and the configured controller origin; SQLite capture also requires an independent, canonical Linux source directory; a prepared stack stage must be separate and requires SQLite capture")
	}
	if archiveDB == nil {
		return nil, errors.New("staged archive requires durable controller state")
	}
	scope, keep, err := retentionScope(opts)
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
	if opts.AllowEncryptedExport != "" && (opts.AllowEncryptedExport != "1" || runtime.GOOS != "linux" || scope == "") {
		return nil, errors.New("encrypted export requires Linux and an explicit compatible source/vault enrollment")
	}
	if opts.RescueMailbox != "" && (runtime.GOOS != "linux" || !rescuestage.ValidMailbox(opts.RescueMailbox) || scope == "" || opts.StackStageDirectory == "") {
		return nil, errors.New("the rescue staging worker requires Linux, a private mailbox directory and a scoped recovery bundle")
	}
	e.config, e.scope, e.keep = opts, scope, keep
	return e, nil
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
	status := stageArchiveResponse{History: []archiveHistoryEntry{}, RetentionKeep: e.keep, RetentionReviewAvailable: e.verifier != nil && e.scope != "", RetentionQuarantineAvailable: e.config.RetentionQuarantine == "1"}
	if e.db != nil {
		history, err := e.db.StageArchiveHistory(ctx)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read archive history")
			return
		}
		status.History = previewRetention(history, e.scope, e.keep)
		if err := e.loadRecoveryEvidence(ctx, status.History); err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not verify recorded recovery evidence")
			return
		}
		if err := e.markQuarantined(status.History); err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not confirm archive locations")
			return
		}
		for i := range status.History {
			entry := &status.History[i]
			enrolled := e.enrolledSealedEntry(*entry)
			entry.EncryptedExportAvailable = enrolled && e.config.AllowEncryptedExport == "1"
			entry.OfflineRescueAvailable = enrolled && e.config.StackStageDirectory != ""
			entry.RescueStageAvailable = entry.OfflineRescueAvailable && e.config.RescueMailbox != ""
		}
	}
	if e.config.ID != "" {
		attempt, err := e.db.StageArchive(ctx, e.config.ID)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read the archive attempt")
			return
		}
		status.Source = e.sourceKind()
		status.Enabled, status.StageID = true, e.config.ID
		status.ArchiveName, status.Attempt = e.config.ID+".age", attempt
	}
	respondJSON(w, http.StatusOK, status)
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
	if err := e.db.ReserveScopedStageArchive(r.Context(), e.config.ID, time.Now(), e.scope); err != nil {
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	digest, err := e.publish(ctx, e.config.ID)
	cancel()
	if err != nil {
		digest = ""
	}
	// Preserve the result of an accepted attempt even if the browser closed.
	// A crash leaves reserved (unconfirmed); we never infer the file's state
	// or retry with the same ID after an interrupted publish.
	cleanup, done := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer done()
	if finishErr := e.db.FinishStageArchive(cleanup, e.config.ID, digest, time.Now()); finishErr != nil {
		problem(w, http.StatusServiceUnavailable, "Archive completion could not be recorded. Check the vault before retrying")
		return
	}
	e.respond(w, cleanup)
}

func (e *stagedArchiveEndpoints) publish(ctx context.Context, id string) (_ string, resultErr error) {
	limits := backup.Limits{MaxBytes: maxStagedArchiveBytes, MaxFiles: 1000}
	stage := e.config.StageDirectory
	if e.config.SQLiteSourceDirectory != "" {
		workspace, err := os.MkdirTemp(stage, ".pabu-capture-")
		if err != nil {
			return "", err
		}
		defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(workspace)) }()
		if e.config.StackStageDirectory != "" {
			stage, err = backup.StagePangolinBundle(ctx, e.config.SQLiteSourceDirectory, e.config.StackStageDirectory, workspace, limits)
		} else {
			stage = filepath.Join(workspace, "snapshot")
			err = backup.StagePangolinSQLite(ctx, e.config.SQLiteSourceDirectory, stage)
		}
		if err != nil {
			return "", err
		}
	}
	return backup.PublishEncryptedWithDigest(ctx, stage, filepath.Join(e.config.VaultDirectory, id+".age"),
		limits, e.config.Recipient)
}

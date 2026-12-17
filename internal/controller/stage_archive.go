package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const maxStagedArchiveBytes = 64 << 20

type StageArchiveOptions struct {
	ID, StageDirectory, VaultDirectory, Recipient string
}

type stageArchiveStore interface {
	StageArchive(context.Context, string) (*state.StageArchive, error)
	ReserveStageArchive(context.Context, string, time.Time) error
	FinishStageArchive(context.Context, string, bool, time.Time) error
}

type stagedArchiveEndpoints struct {
	config   StageArchiveOptions
	settings *settingsEndpoints
	db       stageArchiveStore
}

type stageArchiveResponse struct {
	Enabled     bool                `json:"enabled"`
	StageID     string              `json:"stageId,omitempty"`
	ArchiveName string              `json:"archiveName,omitempty"`
	Attempt     *state.StageArchive `json:"attempt"`
}

func configureStageArchive(settings *settingsEndpoints, db inventoryStore, opts StageArchiveOptions) (*stagedArchiveEndpoints, error) {
	e := &stagedArchiveEndpoints{settings: settings}
	if opts == (StageArchiveOptions{}) {
		return e, nil
	}
	if !state.ValidStageID(opts.ID) || !privateIndependentDirectories(opts.StageDirectory, opts.VaultDirectory) ||
		backup.ValidateRecipient(opts.Recipient) != nil || settings.origin == "" {
		return nil, errors.New("staged archive requires a stage ID, disjoint private stage and vault, a public hybrid age recipient, and the configured controller origin")
	}
	archiveDB, ok := db.(stageArchiveStore)
	if !ok {
		return nil, errors.New("staged archive requires durable controller state")
	}
	e.db, e.config = archiveDB, opts
	return e, nil
}

func privateIndependentDirectories(stage, vault string) bool {
	if !ValidBackupDirectory(stage) || !ValidBackupDirectory(vault) {
		return false
	}
	stageInfo, stageOK := privateDirectory(stage)
	vaultInfo, vaultOK := privateDirectory(vault)
	if !stageOK || !vaultOK || os.SameFile(stageInfo, vaultInfo) {
		return false
	}
	// Both paths are already normalized, absolute and symlink-free.
	return stage != vault && !strings.HasPrefix(stage, vault+string(filepath.Separator)) &&
		!strings.HasPrefix(vault, stage+string(filepath.Separator))
}

func privateDirectory(path string) (os.FileInfo, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return nil, false
	}
	info, err := os.Lstat(path)
	return info, err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0
}

func (e *stagedArchiveEndpoints) status(w http.ResponseWriter, r *http.Request) {
	if e.db == nil {
		respondJSON(w, http.StatusOK, stageArchiveResponse{})
		return
	}
	e.respond(w, r.Context())
}

func (e *stagedArchiveEndpoints) respond(w http.ResponseWriter, ctx context.Context) {
	attempt, err := e.db.StageArchive(ctx, e.config.ID)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the archive attempt")
		return
	}
	respondJSON(w, http.StatusOK, stageArchiveResponse{
		Enabled: true, StageID: e.config.ID, ArchiveName: e.config.ID + ".age", Attempt: attempt,
	})
}

func (e *stagedArchiveEndpoints) create(w http.ResponseWriter, r *http.Request) {
	if e.db == nil {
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
	if !privateIndependentDirectories(e.config.StageDirectory, e.config.VaultDirectory) {
		problem(w, http.StatusServiceUnavailable, "The approved stage or vault is no longer available")
		return
	}
	if err := e.db.ReserveStageArchive(r.Context(), e.config.ID, time.Now()); err != nil {
		if errors.Is(err, state.ErrStageArchiveExists) {
			problem(w, http.StatusConflict, "This stage already has an attempt. Check its recorded result and the vault before trying another stage")
			return
		}
		problem(w, http.StatusServiceUnavailable, "Could not reserve the archive attempt")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	err := backup.PublishEncrypted(ctx, e.config.StageDirectory, filepath.Join(e.config.VaultDirectory, e.config.ID+".age"),
		backup.Limits{MaxBytes: maxStagedArchiveBytes, MaxFiles: 1000}, e.config.Recipient)
	cancel()
	// Preserve the result of an accepted attempt even if the browser closed.
	// A crash leaves reserved (unconfirmed); we never infer the file's state
	// or retry with the same ID after an interrupted publish.
	cleanup, done := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer done()
	if finishErr := e.db.FinishStageArchive(cleanup, e.config.ID, err == nil, time.Now()); finishErr != nil {
		problem(w, http.StatusServiceUnavailable, "Archive completion could not be recorded. Check the vault before retrying")
		return
	}
	e.respond(w, cleanup)
}

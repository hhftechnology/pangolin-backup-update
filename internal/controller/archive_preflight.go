package controller

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

type archivePreflight struct {
	State           string `json:"state"`
	StageID         string `json:"stageId,omitempty"`
	Source          string `json:"source,omitempty"`
	Reason          string `json:"reason,omitempty"`
	PreparedEntries int    `json:"preparedEntries,omitempty"`
	PreparedBytes   int64  `json:"preparedBytes"`
}

func (e *stagedArchiveEndpoints) sourceKind() string {
	if e.config.StackStageDirectory != "" {
		return "pangolin-bundle"
	}
	if e.config.SQLiteSourceDirectory != "" {
		return "pangolin-sqlite"
	}
	return "staged"
}

func (e *stagedArchiveEndpoints) reviewArchive(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	out := e.archivePreflight(ctx)
	respondJSON(w, http.StatusOK, out)
}

func (e *stagedArchiveEndpoints) archivePreflight(ctx context.Context) archivePreflight {
	if e.config.ID == "" {
		return archivePreflight{State: "off"}
	}
	out := archivePreflight{State: "blocked", StageID: e.config.ID, Source: e.sourceKind()}
	block := func(reason string) archivePreflight {
		out.Reason = reason
		return out
	}
	attempt, err := e.db.StageArchive(ctx, e.config.ID)
	if err != nil {
		return block("status-unavailable")
	}
	if attempt != nil {
		return block("attempt-exists")
	}
	if !validArchiveDirectories(e.config) {
		return block("directory-unavailable")
	}
	_, err = os.Lstat(filepath.Join(e.config.VaultDirectory, e.config.ID+".age"))
	if err == nil {
		return block("destination-exists")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return block("destination-unavailable")
	}
	if e.config.SQLiteSourceDirectory != "" && backup.ReviewPangolinSQLiteSource(e.config.SQLiteSourceDirectory) != nil {
		return block("sqlite-unavailable")
	}
	source := e.config.StageDirectory
	if out.Source == "pangolin-bundle" {
		source = e.config.StackStageDirectory
	}
	if out.Source != "pangolin-sqlite" {
		summary, err := backup.ReviewStagedSource(ctx, source,
			backup.Limits{MaxBytes: maxStagedArchiveBytes, MaxFiles: 1000}, out.Source == "pangolin-bundle")
		if err != nil {
			return block("stage-invalid")
		}
		out.PreparedEntries, out.PreparedBytes = summary.Entries, summary.Bytes
	}
	out.State = "reviewed"
	return out
}

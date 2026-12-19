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
	State           string     `json:"state"`
	StageID         string     `json:"stageId,omitempty"`
	Source          string     `json:"source,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	PreparedEntries int        `json:"preparedEntries,omitempty"`
	PreparedBytes   int64      `json:"preparedBytes"`
	MaxBytes        int64      `json:"maxBytes,omitempty"`
	WarningBytes    int64      `json:"warningBytes,omitempty"`
	SizeWarning     bool       `json:"sizeWarning,omitempty"`
	StackStageStale bool       `json:"stackStageStale,omitempty"`
	StackUpdatedAt  *time.Time `json:"stackUpdatedAt,omitempty"`
}

func (e *stagedArchiveEndpoints) sourceKind() string {
	if e.config.remote != nil {
		return "pangolin-vps"
	}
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
	maxBytes := e.maxArchiveBytes()
	warnBytes := (maxBytes * warningThresholdNumerator) / 4
	activeID, err := e.currentManualStageID(ctx)
	if err != nil {
		return archivePreflight{State: "blocked", StageID: e.config.ID, Source: e.sourceKind(), Reason: "status-unavailable", MaxBytes: maxBytes, WarningBytes: warnBytes}
	}
	out := archivePreflight{
		State:        "blocked",
		StageID:      activeID,
		Source:       e.sourceKind(),
		MaxBytes:     maxBytes,
		WarningBytes: warnBytes,
	}
	block := func(reason string) archivePreflight {
		out.Reason = reason
		return out
	}
	attempt, err := e.db.StageArchive(ctx, activeID)
	if err != nil {
		return block("status-unavailable")
	}
	if attempt != nil {
		return block("attempt-exists")
	}
	if !validArchiveDirectories(e.config) {
		return block("directory-unavailable")
	}
	_, err = os.Lstat(filepath.Join(e.config.VaultDirectory, activeID+".age"))
	if err == nil {
		return block("destination-exists")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return block("destination-unavailable")
	}
	if b := e.config.remote; b != nil {
		h, err := e.settings.inventory.db.Host(ctx, b.Host.ID)
		if err != nil || h != b.Host {
			return block("sqlite-unavailable")
		}
	} else if e.config.SQLiteSourceDirectory != "" {
		if err := backup.ReviewPangolinSQLiteSourceWithLimit(e.config.SQLiteSourceDirectory, maxBytes); err != nil {
			return block("sqlite-unavailable")
		}
	}
	source := e.config.StageDirectory
	if out.Source == "pangolin-bundle" {
		source = e.config.StackStageDirectory
	}
	if out.Source == "staged" || out.Source == "pangolin-bundle" {
		summary, err := backup.ReviewStagedSource(ctx, source,
			backup.Limits{MaxBytes: maxBytes, MaxFiles: 1000}, out.Source == "pangolin-bundle")
		if err != nil {
			return block("stage-invalid")
		}
		out.PreparedEntries, out.PreparedBytes = summary.Entries, summary.Bytes
		if !summary.NewestModAt.IsZero() {
			ts := summary.NewestModAt.UTC()
			out.StackUpdatedAt = &ts
			if e.stackMaxAge > 0 && time.Since(ts) > e.stackMaxAge {
				out.StackStageStale = true
			}
		}
	}
	if out.PreparedBytes >= warnBytes {
		out.SizeWarning = true
	}
	if out.PreparedBytes > maxBytes {
		return block("stage-invalid")
	}
	out.State = "reviewed"
	return out
}

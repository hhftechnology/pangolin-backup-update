package controller

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func (e *stagedArchiveEndpoints) enrolledSealedEntry(entry archiveHistoryEntry) bool {
	return e.scope != "" && entry.RetentionScope == e.scope && !entry.Quarantined && !entry.QuarantineFault &&
		entry.Status == "sealed" && entry.Substatus != "retired" &&
		isRetentionDigest(entry.CiphertextSHA256) && state.ValidStageID(entry.ID)
}

func (e *stagedArchiveEndpoints) exportableSealedEntry(entry archiveHistoryEntry) bool {
	if e.enrolledSealedEntry(entry) {
		return true
	}
	return len(e.retiredScopes) > 0 && slices.Contains(e.retiredScopes, entry.RetentionScope) &&
		!entry.Quarantined && !entry.QuarantineFault && entry.Status == "sealed" && entry.Substatus != "retired" &&
		isRetentionDigest(entry.CiphertextSHA256) && state.ValidStageID(entry.ID)
}

func exportWriteTimeout(size int64) time.Duration {
	// Support slow operator WAN links down to 128 KiB/s plus a 2-minute floor (H-2).
	const minBandwidth = 128 << 10
	scaled := time.Duration(size/minBandwidth+1) * time.Second
	if scaled < 2*time.Minute {
		return 2 * time.Minute
	}
	return scaled + 30*time.Second
}

func (e *stagedArchiveEndpoints) lookupArchiveEntry(ctx context.Context, id string) (*state.StageArchiveEntry, error) {
	if ext := e.extDB(); ext != nil {
		return ext.StageArchiveEntryByID(ctx, id)
	}
	history, err := e.db.StageArchiveHistory(ctx)
	if err != nil {
		return nil, err
	}
	for i := range history {
		if history[i].ID == id {
			item := history[i]
			return &item, nil
		}
	}
	return nil, nil
}

func (e *stagedArchiveEndpoints) exportEncrypted(w http.ResponseWriter, r *http.Request) {
	if e.config.AllowEncryptedExport != "1" || e.scope == "" {
		problem(w, http.StatusNotFound, "Encrypted backup downloads are not enabled")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Download the encrypted backup from the configured controller origin")
		return
	}
	var input struct {
		CiphertextSHA256 string `json:"ciphertextSHA256"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) || !isRetentionDigest(input.CiphertextSHA256) {
		problem(w, http.StatusBadRequest, "Choose an enrolled sealed backup and its recorded fingerprint")
		return
	}
	select {
	case e.exportSlot <- struct{}{}:
		defer func() { <-e.exportSlot }()
	default:
		problem(w, http.StatusConflict, "Another encrypted backup download is already running")
		return
	}

	select {
	case e.slot <- struct{}{}:
	default:
		problem(w, http.StatusConflict, "A backup or vault operation is already running")
		return
	}
	vaultLocked := true
	defer func() {
		if vaultLocked {
			<-e.slot
		}
	}()
	verifyTimeout := 12 * time.Second
	if extra := time.Duration(e.maxCiphertextBytes()/(32<<20)) * 4 * time.Second; extra > verifyTimeout {
		verifyTimeout = extra
	}
	// Extend the default server write deadline before touching the vault.
	// net/http cannot extend it once it has expired.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Now().Add(verifyTimeout + 5*time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		problem(w, http.StatusServiceUnavailable, "Could not set the encrypted backup verification deadline")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), verifyTimeout)
	defer cancel()
	found, err := e.lookupArchiveEntry(ctx, id)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not check the backup enrollment")
		return
	}
	if found == nil || found.CiphertextSHA256 != input.CiphertextSHA256 {
		problem(w, http.StatusConflict, "The selected sealed backup is not available in this enrollment")
		return
	}
	rows := []archiveHistoryEntry{{StageArchiveEntry: *found}}
	if !e.exportableSealedEntry(rows[0]) {
		problem(w, http.StatusConflict, "The selected sealed backup is not available in this enrollment")
		return
	}
	if _, ok := canonicalArchiveDirectory(e.config.VaultDirectory, true); !ok || e.markQuarantined(rows) != nil {
		problem(w, http.StatusServiceUnavailable, "Could not confirm the private vault location")
		return
	}
	if !e.exportableSealedEntry(rows[0]) {
		problem(w, http.StatusConflict, "The selected sealed backup is not available in this enrollment")
		return
	}
	name := id + ".age"
	stream, size, status, err := openVerifiedVaultStream(ctx, e.config.VaultDirectory, name, input.CiphertextSHA256, e.maxCiphertextBytes())
	if stream != nil {
		defer func() { _ = stream.Close() }()
	}
	if err != nil || ctx.Err() != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the encrypted file")
		return
	}
	if status != "matches" || stream == nil {
		problem(w, http.StatusConflict, "The encrypted file no longer matches its recorded fingerprint or is missing")
		return
	}
	cancel()
	// The open descriptor pins the verified copy. A slow client should
	// not prevent a scheduled backup or hold the vault slot while reading.
	<-e.slot
	vaultLocked = false

	if err := rc.SetWriteDeadline(time.Now().Add(exportWriteTimeout(size))); err != nil && !errors.Is(err, http.ErrNotSupported) {
		problem(w, http.StatusServiceUnavailable, "Could not extend download deadline")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	written, copyErr := io.CopyN(w, stream, size)
	if copyErr != nil || written != size {
		return // An incomplete download is reported by the client.
	}
	if ext := e.extDB(); ext != nil {
		auditCtx, done := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		_ = ext.RecordAudit(auditCtx, "backup_exported", "", time.Now())
		done()
	}
}

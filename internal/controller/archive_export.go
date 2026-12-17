package controller

import (
	"bytes"
	"context"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func (e *stagedArchiveEndpoints) enrolledSealedEntry(entry archiveHistoryEntry) bool {
	return e.scope != "" && entry.RetentionScope == e.scope && !entry.Quarantined &&
		entry.Status == "sealed" && isRetentionDigest(entry.CiphertextSHA256) && state.ValidStageID(entry.ID)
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
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault operation is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	history, err := e.db.StageArchiveHistory(ctx)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not check the backup enrollment")
		return
	}
	var rows []archiveHistoryEntry
	for _, item := range history {
		if item.ID == id && item.CiphertextSHA256 == input.CiphertextSHA256 {
			rows = append(rows, archiveHistoryEntry{StageArchiveEntry: item})
			break
		}
	}
	if len(rows) != 1 || !e.enrolledSealedEntry(rows[0]) {
		problem(w, http.StatusConflict, "The selected sealed backup is not available in this enrollment")
		return
	}
	if _, ok := canonicalArchiveDirectory(e.config.VaultDirectory, true); !ok || e.markQuarantined(rows) != nil {
		problem(w, http.StatusServiceUnavailable, "Could not confirm the private vault location")
		return
	}
	if !e.enrolledSealedEntry(rows[0]) {
		problem(w, http.StatusConflict, "The selected sealed backup is not available in this enrollment")
		return
	}
	var ciphertext bytes.Buffer
	name := id + ".age"
	status, err := readVaultCopy(ctx, e.config.VaultDirectory, name, input.CiphertextSHA256, &ciphertext)
	if err != nil || ctx.Err() != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the encrypted file")
		return
	}
	if status != "matches" {
		problem(w, http.StatusConflict, "The encrypted file no longer matches its recorded fingerprint or is missing")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.Itoa(ciphertext.Len()))
	w.WriteHeader(http.StatusOK)
	if _, err := ciphertext.WriteTo(w); err != nil {
		return // An incomplete download is reported by the client.
	}
}

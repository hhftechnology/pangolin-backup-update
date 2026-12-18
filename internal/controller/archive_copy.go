package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const maxVaultCiphertext = maxStagedArchiveBytes + (8 << 20)

func (e *stagedArchiveEndpoints) checkCopy(w http.ResponseWriter, r *http.Request) {
	if e.db == nil || e.config.VaultDirectory == "" {
		problem(w, http.StatusNotFound, "No archive vault is configured")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Check the stored copy from the configured controller origin")
		return
	}
	var input struct {
		CiphertextSHA256 string `json:"ciphertextSHA256"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) || len(input.CiphertextSHA256) != 64 {
		problem(w, http.StatusBadRequest, "Select a sealed archive with its recorded fingerprint")
		return
	}
	item, err := e.db.StageArchive(r.Context(), id)
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the archive identity")
		return
	}
	if item == nil || item.Status != "sealed" || item.CiphertextSHA256 != input.CiphertextSHA256 {
		problem(w, http.StatusConflict, "Archive identity changed. Refresh backup history before checking its file.")
		return
	}
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusConflict, "A backup or vault check is already running")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	status, err := checkVaultCopy(ctx, e.config.VaultDirectory, id+".age", item.CiphertextSHA256)
	if err != nil {
		status = "unavailable"
	}
	respondJSON(w, http.StatusOK, struct {
		Status    string    `json:"status"`
		CheckedAt time.Time `json:"checkedAt"`
	}{Status: status, CheckedAt: time.Now().UTC()})
}

func checkVaultCopy(ctx context.Context, vault, name, expected string) (string, error) {
	return readVaultCopy(ctx, vault, name, expected, nil)
}

// The optional buffer receives the same bytes as the verifier, never a
// reopened file. Do not use it until the returned state is "matches".
func readVaultCopy(ctx context.Context, vault, name, expected string, output io.Writer) (_ string, resultErr error) {
	if _, ok := canonicalArchiveDirectory(vault, true); !ok {
		return "", errors.New("archive vault is not a canonical private directory")
	}
	root, err := os.OpenRoot(vault)
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	entry, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	if !entry.Mode().IsRegular() {
		return "", errors.New("vault copy is not a regular file")
	}
	f, err := openVaultCopy(root, name)
	if err != nil {
		return "", err
	}
	defer func() { resultErr = errors.Join(resultErr, f.Close()) }()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || !os.SameFile(entry, before) || before.Size() <= 0 || before.Size() > maxVaultCiphertext {
		return "", errors.New("vault copy is not a bounded regular file")
	}
	sum := sha256.New()
	var writer io.Writer = sum
	limit := int64(maxVaultCiphertext + 1)
	if output != nil {
		if before.Mode().Perm()&0077 != 0 {
			return "", errors.New("vault copy is not private")
		}
		// The extra byte detects append races; one request at a time can
		// allocate this buffer. Never allow bytes beyond the product limit.
		limit = before.Size() + 1
		if buf, ok := output.(*bytes.Buffer); ok {
			buf.Grow(int(limit))
		}
		writer = io.MultiWriter(sum, output)
	}
	n, err := io.Copy(writer, io.LimitReader(vaultCheckReader{ctx, f}, limit))
	if err != nil || n != before.Size() {
		return "", errors.New("could not read a stable vault copy")
	}
	after, err := root.Lstat(name)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) || after.Size() != n ||
		!after.ModTime().Equal(before.ModTime()) || ctx.Err() != nil {
		return "", errors.New("vault copy changed during its check")
	}
	if hex.EncodeToString(sum.Sum(nil)) != expected {
		return "changed", nil
	}
	return "matches", nil
}

type vaultCheckReader struct {
	ctx  context.Context
	file *os.File
}

func (r vaultCheckReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

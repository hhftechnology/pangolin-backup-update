package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// PublishEncrypted seals a staged archive and publishes it without replacing an existing file.
// A late failure can leave a sealed file present; never assume an error means it is absent.
func PublishEncrypted(ctx context.Context, stage, output string, limits Limits, recipient string) error {
	_, err := PublishEncryptedWithDigest(ctx, stage, output, limits, recipient)
	return err
}

// PublishEncryptedWithDigest returns the SHA-256 of the exact encrypted bytes
// written to the vault. It is not evidence of a verified restore.
func PublishEncryptedWithDigest(ctx context.Context, stage, output string, limits Limits, recipient string) (digest string, resultErr error) {
	stage, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return "", errors.New("could not resolve staged directory")
	}
	stage, err = filepath.Abs(stage)
	if err != nil {
		return "", errors.New("could not resolve staged directory")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(output))
	if err != nil {
		return "", errors.New("encrypted archive parent must already exist")
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return "", errors.New("could not resolve encrypted archive parent")
	}
	rel, err := filepath.Rel(stage, parent)
	if err != nil {
		return "", errors.New("could not check encrypted archive location")
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("archive must be outside its own staging directory")
	}
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return "", errors.New("archive destination must be in a trusted non-group-writable directory")
	}
	tmp, err := os.CreateTemp(parent, ".pabu-archive-")
	if err != nil {
		return "", fmt.Errorf("create archive stage: %w", err)
	}
	defer func() {
		if err := os.Remove(tmp.Name()); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove archive stage: %w", err))
		}
	}()
	sum := sha256.New()
	_, writeErr := CreateEncrypted(cancelWriter{ctx, io.MultiWriter(tmp, sum)}, stage, limits, recipient)
	if writeErr != nil {
		return "", errors.Join(writeErr, tmp.Close())
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return "", fmt.Errorf("commit encrypted bytes: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	target := filepath.Join(parent, filepath.Base(output))
	if err := os.Link(tmp.Name(), target); err != nil {
		return "", fmt.Errorf("publish new encrypted file without overwriting: %w", err)
	}
	dir, err := os.Open(parent)
	if err != nil {
		return "", fmt.Errorf("archive exists but parent could not be opened for sync: %w", err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return "", fmt.Errorf("archive exists but parent sync failed: %w", err)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

type cancelWriter struct {
	ctx    context.Context
	writer io.Writer
}

func (w cancelWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.writer.Write(p)
}

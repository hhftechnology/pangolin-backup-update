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

// PublishResult separates the verified sealed archive digest from any
// non-fatal post-publication temporary file cleanup warning (B-7).
type PublishResult struct {
	Digest     string
	CleanupErr error
}

// PublishEncrypted seals a staged archive and publishes it without replacing an existing file.
// A late failure can leave a sealed file present; never assume an error means it is absent.
func PublishEncrypted(ctx context.Context, stage, output string, limits Limits, recipient string) error {
	_, err := PublishEncryptedWithDigest(ctx, stage, output, limits, recipient)
	return err
}

// PublishEncryptedWithDigest returns the SHA-256 of the exact encrypted bytes
// written to the vault. It is not evidence of a verified restore.
func PublishEncryptedWithDigest(ctx context.Context, stage, output string, limits Limits, recipient string) (string, error) {
	res, err := PublishEncryptedDetailed(ctx, stage, output, limits, recipient)
	if err != nil {
		return "", err
	}
	if res.CleanupErr != nil {
		return res.Digest, res.CleanupErr
	}
	return res.Digest, nil
}

// PublishEncryptedDetailed returns the sealed digest even if removing the
// temporary hard-link staging handle after parent sync returns an error (B-7).
func PublishEncryptedDetailed(ctx context.Context, stage, output string, limits Limits, recipient string) (res PublishResult, resultErr error) {
	stage, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return PublishResult{}, errors.New("could not resolve staged directory")
	}
	stage, err = filepath.Abs(stage)
	if err != nil {
		return PublishResult{}, errors.New("could not resolve staged directory")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(output))
	if err != nil {
		return PublishResult{}, errors.New("encrypted archive parent must already exist")
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return PublishResult{}, errors.New("could not resolve encrypted archive parent")
	}
	rel, err := filepath.Rel(stage, parent)
	if err != nil {
		return PublishResult{}, errors.New("could not check encrypted archive location")
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return PublishResult{}, errors.New("archive must be outside its own staging directory")
	}
	info, err := os.Stat(parent)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return PublishResult{}, errors.New("archive destination must be in a trusted non-group-writable directory")
	}
	tmp, err := os.CreateTemp(parent, ".pabu-archive-")
	if err != nil {
		return PublishResult{}, fmt.Errorf("create archive stage: %w", err)
	}
	published := false
	defer func() {
		if err := os.Remove(tmp.Name()); err != nil {
			wrap := fmt.Errorf("remove archive stage: %w", err)
			if published {
				res.CleanupErr = errors.Join(res.CleanupErr, wrap)
			} else {
				resultErr = errors.Join(resultErr, wrap)
			}
		}
	}()
	sum := sha256.New()
	_, writeErr := CreateEncrypted(cancelWriter{ctx, io.MultiWriter(tmp, sum)}, stage, limits, recipient)
	if writeErr != nil {
		return PublishResult{}, errors.Join(writeErr, tmp.Close())
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return PublishResult{}, fmt.Errorf("commit encrypted bytes: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return PublishResult{}, err
	}
	target := filepath.Join(parent, filepath.Base(output))
	if err := os.Link(tmp.Name(), target); err != nil {
		return PublishResult{}, fmt.Errorf("publish new encrypted file without overwriting: %w", err)
	}
	dir, err := os.Open(parent)
	if err != nil {
		return PublishResult{}, fmt.Errorf("archive exists but parent could not be opened for sync: %w", err)
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return PublishResult{}, fmt.Errorf("archive exists but parent sync failed: %w", err)
	}
	published = true
	return PublishResult{Digest: hex.EncodeToString(sum.Sum(nil))}, nil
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

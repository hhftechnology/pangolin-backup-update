package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const replicaMarker = ".pabu-replica-id"

type scheduledReplicaStore interface {
	RecordScheduledArchiveReplica(context.Context, string, string, string, string, bool, time.Time) error
	ScheduledArchiveReplica(context.Context, string, string, string) (state.ScheduledArchiveReplica, error)
}

type scheduledReplica struct {
	dir, marker, enrollment string
	db                      scheduledReplicaStore
	excludedDirs            []string
	archiveMaxBytes         int64
}

func (s *BackupSchedule) configureReplica() error {
	if s.replica == nil {
		return nil
	}
	e := s.archive
	r := s.replica
	r.archiveMaxBytes = e.maxCiphertextBytes()
	for _, dir := range []string{e.config.StageDirectory, e.config.StackStageDirectory, e.config.SQLiteSourceDirectory, e.config.VaultDirectory} {
		if dir == "" {
			continue
		}
		if !disjointDirs(dir, r.dir) {
			return errors.New("scheduled secondary vault must be separate from backup and source paths")
		}
		r.excludedDirs = append(r.excludedDirs, dir)
	}
	db, ok := s.db.(scheduledReplicaStore)
	if !ok || e.scope == "" {
		return errors.New("scheduled secondary vault requires scoped durable archive state")
	}
	r.db = db
	digest := sha256.Sum256([]byte("pabu:secondary-vault:v1\x00" + r.dir + "\x00" + r.marker))
	r.enrollment = hex.EncodeToString(digest[:])
	return nil
}

func (r *scheduledReplica) record(ctx context.Context, vault, scope, id, digest string) (bool, error) {
	copyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := r.copy(copyCtx, vault, id, digest)
	cancel()
	statusCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	recordErr := r.db.RecordScheduledArchiveReplica(statusCtx, id, scope, digest, r.enrollment, err == nil, time.Now())
	return err == nil && recordErr == nil, errors.Join(err, recordErr)
}

// copy publishes exact verified ciphertext to a pre-enrolled private mount.
// A trusted administrator prepares the mount and installs its marker before
// enrollment. Never create missing directories or write into a fallback mount.
func (r *scheduledReplica) copy(ctx context.Context, vault, id, digest string) (resultErr error) {
	if !state.IsScheduledArchiveID(id) || !isRetentionDigest(digest) || !disjointDirs(vault, r.dir) {
		return errors.New("invalid scheduled secondary vault copy request")
	}
	info, ok := canonicalArchiveDirectory(r.dir, true)
	source, sourceOK := canonicalArchiveDirectory(vault, true)
	if !ok || !sourceOK || os.SameFile(info, source) {
		return errors.New("scheduled secondary vault not available")
	}
	for _, input := range r.excludedDirs {
		if current, err := os.Stat(input); err != nil || os.SameFile(info, current) {
			return errors.New("scheduled secondary vault overlaps a configured input")
		}
	}
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	opened, err := dir.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("scheduled secondary vault changed on open")
	}
	if err := checkReplicaMarker(root, r.marker); err != nil {
		return err
	}

	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	tmp := ".pabu-copy-" + hex.EncodeToString(random[:])
	f, err := root.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Remove(tmp)) }()
	defer func() { resultErr = errors.Join(resultErr, f.Close()) }()
	name := id + ".age"
	maxBytes := int64(maxVaultCiphertext)
	if r.archiveMaxBytes > 0 {
		maxBytes = r.archiveMaxBytes
	}
	status, err := readVaultCopyWithLimit(ctx, vault, name, digest, maxBytes, f)
	if err != nil || status != "matches" {
		return errors.New("primary archive did not match the secondary copy request")
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(vaultCheckReader{ctx, f}, maxBytes+1))
	if err != nil || n <= 0 || n > maxBytes || hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("the temporary secondary copy did not verify")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkReplicaMarker(root, r.marker); err != nil {
		return err
	}
	verified, err := f.Stat()
	named, statErr := root.Lstat(tmp)
	if err != nil || statErr != nil || !os.SameFile(verified, named) || named.Size() != n ||
		!named.Mode().IsRegular() || named.Mode().Perm() != 0600 {
		return errors.New("secondary copy changed before publication")
	}
	if err := root.Link(tmp, name); err != nil {
		// Hard-link publication never replaces an occupied name.
		return err
	}
	published, err := root.Lstat(name)
	if err != nil || !os.SameFile(verified, published) || !published.ModTime().Equal(verified.ModTime()) {
		return errors.New("secondary copy changed during publication")
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	current, ok := canonicalArchiveDirectory(r.dir, true)
	if !ok || !os.SameFile(opened, current) {
		return errors.New("secondary vault mount changed before confirmation")
	}
	return nil
}

func checkReplicaMarker(root *os.Root, expected string) (resultErr error) {
	info, err := root.Lstat(replicaMarker)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 65 {
		return errors.New("secondary vault identity marker is missing or malformed")
	}
	f, err := openVaultCopy(root, replicaMarker)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, f.Close()) }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("secondary vault identity marker changed")
	}
	data, err := io.ReadAll(io.LimitReader(f, 66))
	if err != nil || string(data) != expected+"\n" {
		return errors.New("secondary vault identity marker does not match the enrollment")
	}
	return nil
}

func validReplicaDirectory(dir string) bool {
	return len(dir) > 0 && len(dir) <= 512 && filepath.IsAbs(dir) && filepath.Clean(dir) == dir &&
		filepath.Dir(dir) != dir && !controlPattern.MatchString(dir)
}

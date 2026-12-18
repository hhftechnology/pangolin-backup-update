//go:build linux

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func openPrivateVaultDir(parent int, path string) (*os.File, error) {
	fd, err := unix.Openat(parent, path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.Join(errors.New("vault directory must be private and not a symlink"), file.Close())
	}
	return file, nil
}

func moveVaultArchiveWithLimit(ctx context.Context, vault, base, digest string, restore bool, maxBytes int64) (resultErr error) {
	if maxBytes <= 0 {
		maxBytes = maxVaultCiphertext
	}
	if _, ok := canonicalArchiveDirectory(vault, true); !ok {
		return errors.New("archive vault is not a canonical private directory")
	}
	root, err := openPrivateVaultDir(unix.AT_FDCWD, vault)
	if err != nil {
		return fmt.Errorf("open private vault: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	// Only an explicit move may create the quarantine. A failed restore does
	// not change the vault tree.
	if !restore {
		if err := unix.Mkdirat(int(root.Fd()), quarantineDir, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return fmt.Errorf("prepare private quarantine: %w", err)
		}
	}
	hold, err := openPrivateVaultDir(int(root.Fd()), quarantineDir)
	if err != nil {
		return fmt.Errorf("open private quarantine: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, hold.Close()) }()
	source, dest := int(root.Fd()), int(hold.Fd())
	if restore {
		source, dest = dest, source
	}
	fd, err := unix.Openat(source, base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open recorded archive for its final check: %w", err)
	}
	file := os.NewFile(uintptr(fd), base)
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	var before unix.Stat_t
	if err := unix.Fstat(fd, &before); err != nil || before.Mode&unix.S_IFMT != unix.S_IFREG ||
		before.Mode&0077 != 0 || before.Nlink != 1 || before.Size <= 0 || before.Size > maxBytes {
		return errors.New("recorded archive is not a bounded private regular file")
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(vaultCheckReader{ctx, file}, maxBytes+1))
	if err != nil || n != before.Size || hex.EncodeToString(sum.Sum(nil)) != digest {
		return errors.New("recorded archive does not match its fingerprint")
	}
	match := func(dir int) bool {
		var now unix.Stat_t
		return unix.Fstatat(dir, base, &now, unix.AT_SYMLINK_NOFOLLOW) == nil &&
			now.Dev == before.Dev && now.Ino == before.Ino && now.Size == before.Size &&
			now.Nlink == 1 && now.Mode == before.Mode && now.Mtim == before.Mtim
	}
	if !match(source) || ctx.Err() != nil {
		return errors.New("recorded archive changed during verification")
	}
	if err := unix.Renameat2(source, base, dest, base, unix.RENAME_NOREPLACE); err != nil {
		return fmt.Errorf("could not move archive without overwriting: %w", err)
	}
	if !match(dest) {
		// Never replace a newly created source name during rollback.
		restoreErr := unix.Renameat2(dest, base, source, base, unix.RENAME_NOREPLACE)
		return errors.Join(errors.New("archive changed around rename; inspect both vault locations"), restoreErr, root.Sync(), hold.Sync())
	}
	return errors.Join(root.Sync(), hold.Sync())
}

func deleteQuarantinedVaultArchive(ctx context.Context, vault, base, digest string, maxBytes int64) (resultErr error) {
	if maxBytes <= 0 {
		maxBytes = maxVaultCiphertext
	}
	if _, ok := canonicalArchiveDirectory(vault, true); !ok {
		return errors.New("archive vault is not a canonical private directory")
	}
	root, err := openPrivateVaultDir(unix.AT_FDCWD, vault)
	if err != nil {
		return fmt.Errorf("open private vault: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	var rootStat unix.Stat_t
	if err := unix.Fstatat(int(root.Fd()), base, &rootStat, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(err, unix.ENOENT) {
		return errors.New("archive also exists outside quarantine")
	}
	hold, err := openPrivateVaultDir(int(root.Fd()), quarantineDir)
	if err != nil {
		return fmt.Errorf("open private quarantine: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, hold.Close()) }()
	fd, err := unix.Openat(int(hold.Fd()), base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open quarantined archive for final verification: %w", err)
	}
	file := os.NewFile(uintptr(fd), base)
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	var before unix.Stat_t
	if err := unix.Fstat(fd, &before); err != nil || before.Mode&unix.S_IFMT != unix.S_IFREG ||
		before.Mode&0077 != 0 || before.Nlink != 1 || before.Size <= 0 || before.Size > maxBytes {
		return errors.New("quarantined archive is not a bounded private regular file")
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(vaultCheckReader{ctx, file}, maxBytes+1))
	if err != nil || n != before.Size || hex.EncodeToString(sum.Sum(nil)) != digest {
		return errors.New("quarantined archive does not match its fingerprint")
	}
	var now unix.Stat_t
	if err := unix.Fstatat(int(hold.Fd()), base, &now, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		now.Dev != before.Dev || now.Ino != before.Ino || now.Size != before.Size ||
		now.Nlink != 1 || now.Mode != before.Mode || now.Mtim != before.Mtim || ctx.Err() != nil {
		return errors.New("quarantined archive changed during verification")
	}
	if err := unix.Unlinkat(int(hold.Fd()), base, 0); err != nil {
		return fmt.Errorf("unlink quarantined archive: %w", err)
	}
	return hold.Sync()
}

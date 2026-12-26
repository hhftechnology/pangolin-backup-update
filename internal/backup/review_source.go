package backup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
)

// ReviewPangolinSQLiteSource reads only the SQLite header and file metadata.
// It never opens a SQLite connection or creates a snapshot or sidecar.
func ReviewPangolinSQLiteSource(directory string) error {
	return validateSQLiteSource(filepath.Join(directory, filepath.FromSlash(pangolinSQLiteRelative)))
}

// ReviewPangolinSQLiteSourceWithLimit reads the SQLite header and enforces maxBytes (M-9).
func ReviewPangolinSQLiteSourceWithLimit(directory string, maxBytes int64) error {
	return validateSQLiteSourceWithLimit(filepath.Join(directory, filepath.FromSlash(pangolinSQLiteRelative)), maxBytes)
}

type StagedReview struct {
	Entries     int
	Bytes       int64
	NewestModAt time.Time
}

// ReviewStagedSource checks bounded directory metadata without reading the
// contents of recovery files. A successful review does not prove readability
// during capture, source consistency, archive size, or restorability.
func ReviewStagedSource(ctx context.Context, directory string, limits Limits, bundle bool) (_ StagedReview, resultErr error) {
	if bundle {
		limits.MaxFiles -= 2 // Reserve config/db and the online snapshot.
	}
	if err := limits.validate(); err != nil {
		return StagedReview{}, err
	}
	if _, err := canonicalDirectory(directory, true); err != nil {
		return StagedReview{}, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return StagedReview{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	dirs := []string{"."}
	manifest := newManifest()
	var total int64
	var newest time.Time
	for index := 0; index < len(dirs); index++ {
		if err := ctx.Err(); err != nil {
			return StagedReview{}, err
		}
		dir, err := root.Open(dirs[index])
		if err != nil {
			return StagedReview{}, err
		}
		children, readErr := dir.ReadDir(limits.MaxFiles - len(manifest.Entries) + 1)
		if errors.Is(readErr, io.EOF) {
			readErr = nil
		}
		if err := errors.Join(readErr, dir.Close()); err != nil {
			return StagedReview{}, err
		}
		if len(children) > limits.MaxFiles-len(manifest.Entries) {
			return StagedReview{}, errEntryLimit
		}
		for _, child := range children {
			name := path.Join(dirs[index], child.Name())
			if !safeName(name) {
				return StagedReview{}, errors.New("invalid staging path")
			}
			native, err := filepath.Localize(name)
			if err != nil {
				return StagedReview{}, err
			}
			info, err := root.Lstat(native)
			if err != nil {
				return StagedReview{}, err
			}
			if info.ModTime().After(newest) {
				newest = info.ModTime().UTC()
			}
			entry := Entry{Path: name, Directory: info.IsDir()}
			if info.Mode()&fs.ModeSymlink != 0 {
				// CrowdSec's stock links are checked with the whole tree.
				if entry.Link, err = root.Readlink(native); err != nil {
					return StagedReview{}, err
				}
			} else if entry.Directory {
				dirs = append(dirs, name)
			} else {
				if !info.Mode().IsRegular() || checkLinkCount(info) != nil ||
					info.Size() < 0 || info.Size() > limits.MaxBytes-total {
					return StagedReview{}, errors.New("staging contains a linked, special, or oversized file")
				}
				entry.Size = info.Size()
				total += entry.Size
			}
			manifest.Entries = append(manifest.Entries, entry)
		}
	}
	if len(manifest.Entries) == 0 {
		return StagedReview{}, errors.New("staging tree has no entries")
	}
	if err := checkStockLinks(manifest.Entries); err != nil {
		return StagedReview{}, err
	}
	if bundle {
		if err := checkPreparedManifest(manifest); err != nil {
			return StagedReview{}, err
		}
	}
	return StagedReview{Entries: len(manifest.Entries), Bytes: total, NewestModAt: newest}, nil
}

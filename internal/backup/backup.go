// Package backup serializes an already-consistent, private staging tree.
// It does not snapshot live databases or authenticate backup provenance.
package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	manifestPath = ".pabu-manifest-v1.json"
	maxManifest  = 4 << 20
	maxFiles     = 10000
	maxData      = 1 << 40
)

// Limits bounds cumulative file bytes and the number of files plus directories.
type Limits struct {
	MaxBytes int64
	MaxFiles int
}

// ErrSizeLimit marks every failure caused by a backup larger than its
// configured archive size or file limit, so the attempt is reported as
// size_limit with its remedy rather than as an unexplained failure.
var ErrSizeLimit = errors.New("backup exceeds the archive size limit")

// ErrEntryLimit is the size limit on the number of files and folders. It is
// kept apart from the byte limits because a larger PABU_MAX_ARCHIVE_MB does
// not lift it.
var ErrEntryLimit = fmt.Errorf("backup entry limit exceeded: %w", ErrSizeLimit)

var (
	errByteLimit     = fmt.Errorf("backup byte limit exceeded: %w", ErrSizeLimit)
	errManifestLimit = fmt.Errorf("backup manifest limit exceeded: %w", ErrSizeLimit)
)

func DefaultLimits() Limits {
	return Limits{MaxBytes: 20 << 30, MaxFiles: maxFiles}
}

func (l Limits) validate() error {
	if l.MaxBytes <= 0 || l.MaxBytes > maxData || l.MaxFiles <= 0 || l.MaxFiles > maxFiles {
		return errors.New("invalid backup limits")
	}
	return nil
}

type Entry struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Mode      uint32 `json:"mode"`
	Directory bool   `json:"directory,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	// Link is a symbolic link's target. Only CrowdSec's stock links are
	// kept (checkStockLinks), and only in a version 2 manifest.
	Link string `json:"link,omitempty"`
}

type Manifest struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

func newManifest() Manifest { return Manifest{Version: 1, Entries: []Entry{}} }

func safeName(name string) bool {
	if name == "." || name == manifestPath || len(name) > 254 || !fs.ValidPath(name) ||
		!utf8.ValidString(name) || strings.ContainsAny(name, "\\:") {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	_, err := filepath.Localize(name)
	return err == nil
}

// Create writes one gzip-compressed USTAR stream with a final checksum manifest.
// stagedDir must be populated with approved copies, without hard linked entries,
// in a private directory that no other process can modify while it is read.
// On Linux the link count is also verified before and after every file read.
// On error, the caller must discard any bytes already written to dst.
func Create(dst io.Writer, stagedDir string, limits Limits) (m Manifest, err error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	info, err := os.Lstat(stagedDir)
	if err != nil {
		return Manifest{}, fmt.Errorf("inspect staging tree: %w", err)
	}
	if !info.IsDir() {
		return Manifest{}, errors.New("staging tree must be a real directory")
	}
	root, err := os.OpenRoot(stagedDir)
	if err != nil {
		return Manifest{}, fmt.Errorf("open staging tree: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	gz := gzip.NewWriter(dst)
	gz.ModTime = time.Unix(0, 0).UTC()
	tw := tar.NewWriter(gz)
	defer func() { err = errors.Join(err, tw.Close(), gz.Close()) }()

	m = newManifest()
	var total int64
	err = fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("walk staging tree: %w", walkErr)
		}
		if name == "." {
			return nil
		}
		if !safeName(name) {
			return errors.New("invalid staging path")
		}
		if len(m.Entries) >= limits.MaxFiles {
			return ErrEntryLimit
		}
		native, err := filepath.Localize(name)
		if err != nil {
			return fmt.Errorf("resolve staging path: %w", err)
		}
		info, err := root.Lstat(native)
		if err != nil {
			return fmt.Errorf("inspect staged entry: %w", err)
		}
		entry := Entry{Path: name, Mode: uint32(info.Mode().Perm()), Directory: info.IsDir()}
		tarName := name
		if entry.Directory {
			tarName = name + "/"
		}
		header := tar.Header{
			Name:     tarName,
			Mode:     int64(entry.Mode),
			ModTime:  time.Unix(0, 0).UTC(),
			Typeflag: tar.TypeDir,
			Format:   tar.FormatUSTAR,
		}
		switch {
		case entry.Directory:
		case info.Mode()&fs.ModeSymlink != 0:
			if entry.Link, err = root.Readlink(native); err != nil {
				return fmt.Errorf("read staged link: %w", err)
			}
			if _, _, _, ok := stockLink(name, entry.Link); !ok {
				return fmt.Errorf("staging contains a link or special file: %w", ErrUnsupportedLink)
			}
			entry.Mode = stockLinkMode
			header.Typeflag, header.Linkname, header.Mode = tar.TypeSymlink, entry.Link, stockLinkMode
		case info.Mode().IsRegular():
			entry.Size = info.Size()
			if entry.Size < 0 || entry.Size > limits.MaxBytes-total {
				return errByteLimit
			}
			total += entry.Size
			header.Typeflag, header.Size = tar.TypeReg, entry.Size
		default:
			return errors.New("staging contains a link or special file")
		}
		if err := tw.WriteHeader(&header); err != nil {
			return fmt.Errorf("write entry header: %w", err)
		}
		if !entry.Directory && entry.Link == "" {
			entry.SHA256, err = copyStaged(tw, root, native, info)
			if err != nil {
				return err
			}
		}
		m.Entries = append(m.Entries, entry)
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	if len(m.Entries) == 0 {
		return Manifest{}, errors.New("staging tree has no entries")
	}
	if err := checkStockLinks(m.Entries); err != nil {
		return Manifest{}, err
	}
	m.Version = manifestVersion(m.Entries)
	payload, err := json.Marshal(m)
	if err != nil {
		return Manifest{}, fmt.Errorf("encode backup manifest: %w", err)
	}
	if len(payload) > maxManifest {
		return Manifest{}, errManifestLimit
	}
	if err := tw.WriteHeader(&tar.Header{Name: manifestPath, Typeflag: tar.TypeReg, Mode: 0600, ModTime: time.Unix(0, 0).UTC(), Size: int64(len(payload)), Format: tar.FormatUSTAR}); err != nil {
		return Manifest{}, fmt.Errorf("write manifest header: %w", err)
	}
	if _, err := tw.Write(payload); err != nil {
		return Manifest{}, fmt.Errorf("write backup manifest: %w", err)
	}
	return m, nil
}

func copyStaged(dst io.Writer, root *os.Root, name string, before fs.FileInfo) (_ string, err error) {
	f, err := root.Open(name)
	if err != nil {
		return "", fmt.Errorf("open staged file: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	after, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat opened staged file: %w", err)
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) || before.Size() != after.Size() ||
		!before.ModTime().Equal(after.ModTime()) {
		return "", errors.New("staged file changed before read")
	}
	if err := checkLinkCount(after); err != nil {
		return "", err
	}
	sum, err := checksumCopy(dst, f, before.Size())
	if err != nil {
		return "", err
	}
	end, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat copied staged file: %w", err)
	}
	if end.Size() != after.Size() || !end.ModTime().Equal(after.ModTime()) {
		return "", errors.New("staged file changed during read")
	}
	if err := checkLinkCount(end); err != nil {
		return "", err
	}
	return sum, nil
}

func checksumCopy(dst io.Writer, src io.Reader, size int64) (string, error) {
	hash := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(dst, hash), src, size); err != nil {
		return "", fmt.Errorf("copy backup file: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Verify checks the entry checksums, structure, bounds and full gzip trailer.
// Unkeyed checksums do not establish origin. Authenticate before relying on files.
func Verify(src io.Reader, limits Limits) (Manifest, error) {
	return read(src, limits, nil)
}

// Restore extracts and verifies a backup in a private sibling staging directory,
// then moves it to destination. The caller must own destination's parent and
// prevent other writers there during publication. A destination that already
// exists is not reused. Restored files are private (0600/0700) regardless of
// the recorded mode; a project-specific installer may apply approved modes.
func Restore(src io.Reader, destination string, limits Limits) (Manifest, error) {
	return restoreChecked(src, destination, limits, nil)
}

func restoreChecked(src io.Reader, destination string, limits Limits, inspect func(string, Manifest) error) (_ Manifest, err error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	if err := requireAbsent(destination); err != nil {
		return Manifest{}, err
	}
	parent := filepath.Dir(destination)
	stage, err := os.MkdirTemp(parent, ".pabu-restore-")
	if err != nil {
		return Manifest{}, fmt.Errorf("create private restore staging: %w", err)
	}
	published := false
	defer func() {
		if !published {
			err = errors.Join(err, os.RemoveAll(stage))
		}
	}()
	root, err := os.OpenRoot(stage)
	if err != nil {
		return Manifest{}, fmt.Errorf("open private restore staging: %w", err)
	}
	m, err := read(src, limits, root)
	if err = errors.Join(err, root.Close()); err != nil {
		return Manifest{}, err
	}
	if inspect != nil {
		if err := inspect(stage, m); err != nil {
			return Manifest{}, err
		}
	}
	// The archive requires parent directories before their children. Sync
	// the directory entries bottom-up after all nested files have been synced.
	for i := len(m.Entries) - 1; i >= 0; i-- {
		if entry := m.Entries[i]; entry.Directory {
			name, localErr := filepath.Localize(entry.Path)
			if localErr != nil {
				return Manifest{}, fmt.Errorf("resolve verified directory: %w", localErr)
			}
			if err := syncDirectory(filepath.Join(stage, name)); err != nil {
				return Manifest{}, fmt.Errorf("sync verified directory: %w", err)
			}
		}
	}
	published, err = publishSyncedTree(stage, destination)
	if err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func requireAbsent(name string) error {
	_, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		return errors.New("restore destination already exists")
	}
	return fmt.Errorf("inspect restore destination: %w", err)
}

func read(src io.Reader, limits Limits, root *os.Root) (_ Manifest, err error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	overhead := int64(limits.MaxFiles)*4096 + maxManifest + 4096
	budget := limits.MaxBytes + overhead
	compressed := &io.LimitedReader{R: src, N: budget + budget/16 + 1024}
	buffered := bufio.NewReader(compressed)
	gz, err := gzip.NewReader(buffered)
	if err != nil {
		return Manifest{}, fmt.Errorf("open gzip backup: %w", err)
	}
	defer func() { err = errors.Join(err, gz.Close()) }()
	gz.Multistream(false)
	inflated := &io.LimitedReader{R: gz, N: budget + 1}
	tr := tar.NewReader(inflated)

	m := newManifest()
	seen := make(map[string]bool)
	var total int64
	for {
		header, err := tr.Next()
		if err != nil {
			return Manifest{}, fmt.Errorf("read backup entry or final manifest: %w", err)
		}
		if header.Format != tar.FormatUSTAR || header.Size < 0 || header.Mode < 0 || header.Mode > 0777 {
			return Manifest{}, errors.New("unsupported backup header")
		}
		if header.Name == manifestPath {
			if header.Typeflag != tar.TypeReg || header.Size > maxManifest || len(m.Entries) == 0 {
				return Manifest{}, errors.New("invalid backup manifest header")
			}
			// A backup with links must say so in its manifest, and keep only
			// CrowdSec's stock links; one without links stays version 1.
			m.Version = manifestVersion(m.Entries)
			if err := checkStockLinks(m.Entries); err != nil {
				return Manifest{}, err
			}
			if err := verifyFinalManifest(m, tr, header.Size, inflated, buffered, compressed); err != nil {
				return Manifest{}, err
			}
			return m, nil
		}

		entryName := header.Name
		if header.Typeflag == tar.TypeDir {
			entryName = strings.TrimSuffix(entryName, "/")
		}
		if len(m.Entries) >= limits.MaxFiles || !safeName(entryName) {
			return Manifest{}, errors.New("invalid backup path or too many entries")
		}
		if _, ok := seen[entryName]; ok {
			return Manifest{}, errors.New("duplicate backup path")
		}
		if parent := path.Dir(entryName); parent != "." && !seen[parent] {
			return Manifest{}, errors.New("backup parent directory is missing")
		}
		entry := Entry{Path: entryName, Size: header.Size, Mode: uint32(header.Mode)}
		switch header.Typeflag {
		case tar.TypeDir:
			if entry.Size != 0 {
				return Manifest{}, errors.New("backup directory has file data")
			}
			entry.Directory = true
		case tar.TypeReg:
			if entry.Size > limits.MaxBytes-total {
				return Manifest{}, errByteLimit
			}
			total += entry.Size
		case tar.TypeSymlink:
			// Checked against the whole manifest at its end, since a hub
			// link may come before the file it points at.
			if _, _, _, ok := stockLink(entryName, header.Linkname); !ok {
				return Manifest{}, ErrUnsupportedLink
			}
			if entry.Size != 0 || entry.Mode != stockLinkMode {
				return Manifest{}, errors.New("unsupported backup link header")
			}
			entry.Link = header.Linkname
		default:
			return Manifest{}, errors.New("backup links and special files are not supported")
		}
		entry.SHA256, err = restoreEntry(root, tr, entry)
		if err != nil {
			return Manifest{}, err
		}
		m.Entries = append(m.Entries, entry)
		seen[entry.Path] = entry.Directory
	}
}

func restoreEntry(root *os.Root, tr *tar.Reader, entry Entry) (_ string, err error) {
	if root == nil {
		if entry.Directory || entry.Link != "" {
			return "", nil
		}
		return checksumCopy(io.Discard, tr, entry.Size)
	}
	native, err := filepath.Localize(entry.Path)
	if err != nil {
		return "", fmt.Errorf("resolve restore path: %w", err)
	}
	if entry.Directory {
		if err := root.Mkdir(native, 0700); err != nil {
			return "", fmt.Errorf("restore private directory: %w", err)
		}
		return "", nil
	}
	if entry.Link != "" {
		// The link is never followed here: nothing is written through it,
		// and no entry can sit below it.
		if err := root.Symlink(entry.Link, native); err != nil {
			return "", fmt.Errorf("restore CrowdSec link: %w", err)
		}
		return "", nil
	}
	f, err := root.OpenFile(native, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", fmt.Errorf("create private restored file: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	sum, err := checksumCopy(f, tr, entry.Size)
	if err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("sync restored file: %w", err)
	}
	return sum, nil
}

func verifyFinalManifest(m Manifest, tr *tar.Reader, size int64, inflated *io.LimitedReader, buffered *bufio.Reader, compressed *io.LimitedReader) error {
	actual := make([]byte, int(size))
	if _, err := io.ReadFull(tr, actual); err != nil {
		return fmt.Errorf("read backup manifest: %w", err)
	}
	expected, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode expected backup manifest: %w", err)
	}
	if !bytes.Equal(actual, expected) {
		return errors.New("backup manifest does not match archived files")
	}
	before := inflated.N
	if _, err := tr.Next(); !errors.Is(err, io.EOF) || before-inflated.N != (512-size%512)%512+1024 {
		return errors.New("invalid tar trailer or entries after final manifest")
	}
	var tail [1]byte
	if n, err := inflated.Read(tail[:]); n != 0 || !errors.Is(err, io.EOF) || inflated.N <= 0 {
		return errors.New("invalid gzip integrity, trailing data, or expanded size limit")
	}
	if _, err := buffered.ReadByte(); !errors.Is(err, io.EOF) || compressed.N <= 0 {
		return errors.New("gzip contains extra members, trailing data, or exceeds its size limit")
	}
	return nil
}

// scanTreeManifest computes the verified manifest of stagedDir directly without
// allocating a tar/gzip encoder pipeline (B-19).
func scanTreeManifest(ctx context.Context, stagedDir string, limits Limits) (m Manifest, err error) {
	if err := limits.validate(); err != nil {
		return Manifest{}, err
	}
	info, err := os.Lstat(stagedDir)
	if err != nil {
		return Manifest{}, fmt.Errorf("inspect staging tree: %w", err)
	}
	if !info.IsDir() {
		return Manifest{}, errors.New("staging tree must be a real directory")
	}
	root, err := os.OpenRoot(stagedDir)
	if err != nil {
		return Manifest{}, fmt.Errorf("open staging tree: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	m = newManifest()
	var total int64
	err = fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if !safeName(name) {
			return errors.New("invalid staging path")
		}
		if len(m.Entries) >= limits.MaxFiles {
			return ErrEntryLimit
		}
		native, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		info, err := root.Lstat(native)
		if err != nil {
			return err
		}
		entry := Entry{Path: name, Mode: uint32(info.Mode().Perm()), Directory: info.IsDir()}
		if info.Mode()&fs.ModeSymlink != 0 {
			if entry.Link, err = root.Readlink(native); err != nil {
				return err
			}
			entry.Mode = stockLinkMode
			m.Entries = append(m.Entries, entry)
			return nil
		}
		if !entry.Directory {
			if !info.Mode().IsRegular() {
				return errors.New("staging contains a link or special file")
			}
			entry.Size = info.Size()
			if entry.Size < 0 || entry.Size > limits.MaxBytes-total {
				return errByteLimit
			}
			total += entry.Size
			entry.SHA256, err = copyStaged(cancelWriter{ctx, io.Discard}, root, native, info)
			if err != nil {
				return err
			}
		}
		m.Entries = append(m.Entries, entry)
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	if len(m.Entries) == 0 {
		return Manifest{}, errors.New("staging tree has no entries")
	}
	if err := checkStockLinks(m.Entries); err != nil {
		return Manifest{}, err
	}
	m.Version = manifestVersion(m.Entries)
	return m, nil
}

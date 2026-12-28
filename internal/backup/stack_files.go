package backup

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrStackFiles reports a stack file stream that a recovery bundle cannot use.
var ErrStackFiles = errors.New("the Pangolin stack files could not be copied into the backup")

// ErrStackTooLarge reports stack files beyond the archive size or file limit.
// It is returned together with ErrStackFiles.
var ErrStackTooLarge = fmt.Errorf("the Pangolin stack files exceed the archive size limit: %w", ErrSizeLimit)

// stackFile reports whether a member of the remote stack stream belongs in a
// recovery bundle. Pangolin's live database is captured separately.
func stackFile(name string) bool {
	switch name {
	case "docker-compose.yml", "docker-compose.override.yml", ".env", "config":
		return true
	}
	return strings.HasPrefix(name, "config/") && name != "config/db" && !strings.HasPrefix(name, "config/db/")
}

// ExtractStackFiles writes the Compose file, optional override and .env, and
// the config folder (without its database) from a tar stream into stage. It
// accepts plain files and folders, and CrowdSec's stock links (checked against
// the whole tree before any is made), within maxBytes and maxFiles, so the
// result can join a database snapshot as a recovery bundle.
func ExtractStackFiles(ctx context.Context, r io.Reader, stage string, maxBytes int64, maxFiles int) (resultErr error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return fmt.Errorf("open backup stage: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	tail := &tailReader{r: r}
	tr := tar.NewReader(tail)
	var total int64
	files := 0
	seen := map[string]bool{}
	// entries records what arrived, so CrowdSec's stock links can be checked
	// against the whole tree and made only once every file is in place.
	var entries []Entry
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// A stream that stops at a file boundary also reads as io.EOF, so
			// require the two zero blocks that end every complete archive.
			if !tail.endMarker() {
				return fmt.Errorf("%w: the archive ended before its end marker", ErrStackFiles)
			}
			break
		}
		if err != nil {
			return ErrStackFiles
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || !stackFile(name) || seen[name] {
			return ErrStackFiles
		}
		seen[name] = true
		files++
		if files > maxFiles {
			return errors.Join(ErrStackFiles, ErrStackTooLarge)
		}
		local := filepath.FromSlash(name)
		switch hdr.Typeflag {
		case tar.TypeSymlink:
			if _, _, _, ok := stockLink(name, hdr.Linkname); !ok {
				return fmt.Errorf("%w: %w", ErrStackFiles, ErrUnsupportedLink)
			}
			entries = append(entries, Entry{Path: name, Link: hdr.Linkname, Mode: stockLinkMode})
			continue
		case tar.TypeDir:
			if err := root.Mkdir(local, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return ErrStackFiles
			}
			if info, err := root.Lstat(local); err != nil || !info.IsDir() {
				return ErrStackFiles
			}
		case tar.TypeReg:
			total += hdr.Size
			if hdr.Size < 0 {
				return ErrStackFiles
			}
			if total > maxBytes {
				return errors.Join(ErrStackFiles, ErrStackTooLarge)
			}
			f, err := root.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return ErrStackFiles
			}
			n, copyErr := io.Copy(f, io.LimitReader(tr, hdr.Size+1))
			if err := errors.Join(copyErr, f.Close()); err != nil || n != hdr.Size {
				return ErrStackFiles
			}
		default:
			return ErrStackFiles
		}
		entries = append(entries, Entry{Path: name, Directory: hdr.Typeflag == tar.TypeDir})
	}
	// GNU tar pads its output to a whole record after the end marker (10 KiB
	// by default). Read that padding to the end of the stream, so the sender
	// finishes cleanly and any error it reports late still counts.
	if err := drainTarPadding(ctx, r); err != nil {
		return err
	}
	if err := checkStockLinks(entries); err != nil {
		return fmt.Errorf("%w: %w", ErrStackFiles, err)
	}
	for _, e := range entries {
		if e.Link == "" {
			continue
		}
		if err := root.Symlink(e.Link, filepath.FromSlash(e.Path)); err != nil {
			return ErrStackFiles
		}
	}
	for _, required := range []string{"docker-compose.yml", "config/config.yml"} {
		info, err := root.Lstat(filepath.FromSlash(required))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%w: %s is missing", ErrStackFiles, required)
		}
	}
	return nil
}

// maxTarPadding bounds the zero padding accepted after a tar end marker. GNU
// tar writes up to one record less 1 KiB (9 KiB at its default blocking factor
// of 20); 1 MiB allows any record size in practical use and stays bounded.
const maxTarPadding = 1 << 20

// drainTarPadding reads r to its end and accepts only zero bytes, at most
// maxTarPadding of them. An error from the sender, reported when it closes
// the stream, is returned with ErrStackFiles.
func drainTarPadding(ctx context.Context, r io.Reader) error {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(buf)
		total += int64(n)
		if total > maxTarPadding {
			return fmt.Errorf("%w: too much data after the end of the archive", ErrStackFiles)
		}
		for _, c := range buf[:n] {
			if c != 0 {
				return fmt.Errorf("%w: unexpected data after the end of the archive", ErrStackFiles)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return errors.Join(ErrStackFiles, err)
		}
	}
}

// tailReader remembers the last two tar blocks it passed on, so the caller
// can tell a real end marker from a stream that simply stopped.
type tailReader struct {
	r    io.Reader
	last [2 * 512]byte
	seen int
}

func (t *tailReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n >= len(t.last) {
		copy(t.last[:], p[n-len(t.last):n])
	} else if n > 0 {
		copy(t.last[:], t.last[n:])
		copy(t.last[len(t.last)-n:], p[:n])
	}
	t.seen += n
	return n, err
}

func (t *tailReader) endMarker() bool {
	if t.seen < len(t.last) {
		return false
	}
	for _, c := range t.last {
		if c != 0 {
			return false
		}
	}
	return true
}

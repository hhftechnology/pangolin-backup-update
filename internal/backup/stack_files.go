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
// accepts only plain files and folders, within maxBytes and maxFiles, so the
// result can join a database snapshot as a recovery bundle.
func ExtractStackFiles(ctx context.Context, r io.Reader, stage string, maxBytes int64, maxFiles int) (resultErr error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return fmt.Errorf("open backup stage: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	tr := tar.NewReader(r)
	var total int64
	files := 0
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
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
			return ErrStackFiles
		}
		local := filepath.FromSlash(name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.Mkdir(local, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return ErrStackFiles
			}
			if info, err := root.Lstat(local); err != nil || !info.IsDir() {
				return ErrStackFiles
			}
		case tar.TypeReg:
			total += hdr.Size
			if hdr.Size < 0 || total > maxBytes {
				return ErrStackFiles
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
	}
	for _, required := range []string{"docker-compose.yml", "config/config.yml"} {
		info, err := root.Lstat(filepath.FromSlash(required))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("%w: %s is missing", ErrStackFiles, required)
		}
	}
	return nil
}

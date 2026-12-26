package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// StackOwnerReport says whether a restored Pangolin folder can be started as
// a stack. Pangolin's containers run as root, and Gerbil drops every
// capability except NET_ADMIN, so it can read its private key only when root
// owns it. A restore run as another user leaves files that user owns (0600),
// and Gerbil keeps restarting with "permission denied" while Compose still
// reports the other services healthy.
type StackOwnerReport struct {
	Ready bool `json:"ready"`
	// WrongOwner lists paths (relative, slash-separated) not owned by the
	// expected user, Writable those group or others can write, and Unsafe
	// links and special files. Each list holds at most maxReportPaths.
	WrongOwner []string `json:"wrongOwner,omitempty"`
	Writable   []string `json:"writable,omitempty"`
	Unsafe     []string `json:"unsafe,omitempty"`
	// More counts problems left out of the lists.
	More int `json:"more,omitempty"`
}

const maxReportPaths = 20

// CheckStackOwner walks a restored Pangolin folder without following links.
// It changes nothing; the fix stays with the operator, as one narrow chown.
func CheckStackOwner(root string, uid uint32) (StackOwnerReport, error) {
	// Clean drops a trailing slash or "/.", which would make Lstat and
	// WalkDir follow a link given as the folder.
	root = filepath.Clean(root)
	info, err := os.Lstat(root)
	if err != nil {
		return StackOwnerReport{}, fmt.Errorf("open restored folder: %w", err)
	}
	if !info.IsDir() {
		return StackOwnerReport{}, errors.New("the restored folder is not a directory")
	}
	if compose, err := os.Lstat(filepath.Join(root, "docker-compose.yml")); err != nil || !compose.Mode().IsRegular() {
		return StackOwnerReport{}, errors.New("the restored folder has no docker-compose.yml, so it is not a full-stack backup")
	}
	var r StackOwnerReport
	add := func(list *[]string, name string) {
		if len(*list) < maxReportPaths {
			*list = append(*list, name)
		} else {
			r.More++
		}
	}
	// CrowdSec's stock links are part of a restored stack. They are checked
	// with the whole tree once the walk ends; every other link is unsafe.
	var entries []Entry
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		if mode&fs.ModeSymlink != 0 && name != "." {
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			entries = append(entries, Entry{Path: name, Link: target})
			return nil
		}
		if !mode.IsRegular() && !mode.IsDir() {
			add(&r.Unsafe, name)
			return nil
		}
		if name != "." {
			entries = append(entries, Entry{Path: name, Directory: mode.IsDir()})
		}
		if owner, ok := fileOwner(info); !ok || owner != uid {
			add(&r.WrongOwner, name)
		}
		if mode.Perm()&0o022 != 0 {
			add(&r.Writable, name)
		}
		return nil
	})
	if err != nil {
		return StackOwnerReport{}, fmt.Errorf("read restored folder: %w", err)
	}
	plain := make(map[string]bool, len(entries))
	for _, e := range entries {
		plain[e.Path] = e.Link == ""
	}
	for _, e := range entries {
		if e.Link == "" {
			continue
		}
		if resolved, data, ok := stockLink(e.Path, e.Link); !ok || (!data && !plain[resolved]) {
			add(&r.Unsafe, e.Path)
		}
	}
	for _, list := range [][]string{r.WrongOwner, r.Writable, r.Unsafe} {
		slices.Sort(list)
	}
	r.Ready = len(r.WrongOwner) == 0 && len(r.Writable) == 0 && len(r.Unsafe) == 0 && r.More == 0
	return r, nil
}

package upstream

import (
	"crypto/rand"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const snapshotMax = 8192
const snapshotLifetime = 2 * time.Hour

var snapshotDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var snapshotName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,126}$`)
var errInvalidSnapshot = errors.New("service release snapshot is invalid or unavailable")

// Snapshot contains display-safe advisories only. Container and image IDs,
// repository paths, daemon details and URLs are not published to the controller.
type Snapshot struct {
	Schema     int               `json:"schema"`
	ObservedAt time.Time         `json:"observedAt"`
	Services   []SnapshotService `json:"services"`
}

type SnapshotService struct {
	Name           string `json:"name"`
	Component      string `json:"component,omitempty"`
	ConfiguredTag  string `json:"configuredTag,omitempty"`
	StableTag      string `json:"stableTag,omitempty"`
	Status         string `json:"status"`
	LocalPinState  string `json:"localPinState,omitempty"`
	LocalPinDigest string `json:"localPinDigest,omitempty"`
}

func ValidSnapshotPath(path string) bool {
	return len(path) <= 512 && filepath.IsAbs(path) && filepath.Clean(path) == path &&
		snapshotName.MatchString(filepath.Base(path))
}

func makeSnapshot(report ServiceReport) Snapshot {
	out := Snapshot{Schema: 1, ObservedAt: report.ObservedAt.UTC(), Services: make([]SnapshotService, 0, len(report.Services))}
	for _, service := range report.Services {
		row := SnapshotService{Name: service.Container, Component: service.Component, ConfiguredTag: service.VersionTag, Status: service.Status,
			LocalPinState: service.LocalPinState, LocalPinDigest: service.LocalPinDigest}
		if service.State == "unavailable" {
			row.Status = "observation_unavailable"
		}
		if service.Release != nil {
			row.StableTag = service.Release.Tag
		}
		out.Services = append(out.Services, row)
	}
	return out
}

func (s Snapshot) valid() bool {
	if s.Schema != 1 || s.ObservedAt.IsZero() || len(s.Services) < 1 || len(s.Services) > 12 {
		return false
	}
	names := map[string]bool{}
	for _, item := range s.Services {
		if !snapshotName.MatchString(item.Name) || names[item.Name] {
			return false
		}
		names[item.Name] = true
		switch item.Component {
		case "", "Pangolin", "Gerbil", "Newt", "Traefik", "CrowdSec":
		default:
			return false
		}
		switch item.LocalPinState {
		case "matched":
			if !strings.HasPrefix(item.LocalPinDigest, "sha256:") ||
				!snapshotDigest.MatchString(strings.TrimPrefix(item.LocalPinDigest, "sha256:")) || item.Component == "" || item.ConfiguredTag == "" {
				return false
			}
		case "", "not_pinned", "not_confirmed", "unavailable", "observation_changed":
			if item.LocalPinDigest != "" {
				return false
			}
		default:
			return false
		}
		switch item.Status {
		case string(Current), string(UpdateAvailable), string(InstalledAhead):
			if item.Component == "" || !ValidInstalled(item.ConfiguredTag) || !ValidInstalled(item.StableTag) ||
				item.Status != string(compare(item.ConfiguredTag, item.StableTag, "").Status) {
				return false
			}
		case "rate_limited", "release_unavailable":
			if item.Component == "" || !ValidInstalled(item.ConfiguredTag) || item.StableTag != "" {
				return false
			}
		case "unknown_version_tag", "unsupported_image", "not_running", "observation_unavailable":
			if item.ConfiguredTag != "" || item.StableTag != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func snapshotRoot(path string) (*os.Root, error) {
	if !ValidSnapshotPath(path) {
		return nil, errInvalidSnapshot
	}
	dir := filepath.Dir(path)
	original, err := os.Lstat(dir)
	if err != nil || !original.IsDir() || original.Mode().Perm() != 0700 {
		return nil, errInvalidSnapshot
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errInvalidSnapshot
	}
	opened, err := root.Stat(".")
	if err != nil || opened.Mode().Perm() != 0700 || !os.SameFile(original, opened) {
		return nil, errors.Join(errInvalidSnapshot, root.Close())
	}
	return root, nil
}

// PublishSnapshot replaces only a private observation file using a sibling
// temporary file. The directory is dedicated to and controlled by the operator.
func PublishSnapshot(path string, report ServiceReport) (resultErr error) {
	data := makeSnapshot(report)
	if !data.valid() {
		return errInvalidSnapshot
	}
	body, err := jsonv2.Marshal(data)
	if err != nil || len(body) > snapshotMax {
		return errInvalidSnapshot
	}
	root, err := snapshotRoot(path)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	target := filepath.Base(path)
	info, err := root.Lstat(target)
	if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm() != 0600) || err != nil && !errors.Is(err, os.ErrNotExist) {
		return errInvalidSnapshot
	}
	name := "pending-" + rand.Text()
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errInvalidSnapshot
	}
	defer func() {
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			resultErr = errors.Join(resultErr, errInvalidSnapshot)
		}
	}()
	_, writeErr := file.Write(body)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return errInvalidSnapshot
	}
	if err := root.Rename(name, target); err != nil {
		return errInvalidSnapshot
	}
	dir, err := root.Open(".")
	if err != nil {
		return errInvalidSnapshot
	}
	if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
		return errInvalidSnapshot
	}
	return nil
}

func ReadSnapshot(path string, now time.Time) (result Snapshot, state string) {
	root, err := snapshotRoot(path)
	if err != nil {
		return Snapshot{}, "unavailable"
	}
	defer func() {
		if err := root.Close(); err != nil {
			result, state = Snapshot{}, "unavailable"
		}
	}()
	target := filepath.Base(path)
	info, err := root.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return Snapshot{}, "waiting"
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > snapshotMax {
		return Snapshot{}, "unavailable"
	}
	file, err := root.Open(target)
	if err != nil {
		return Snapshot{}, "unavailable"
	}
	opened, err := file.Stat()
	var body []byte
	readErr := errInvalidSnapshot
	if err == nil && opened.Mode().Perm() == 0600 && os.SameFile(info, opened) {
		body, readErr = io.ReadAll(io.LimitReader(file, snapshotMax+1))
	}
	var data Snapshot
	if err := errors.Join(readErr, file.Close()); err != nil || len(body) > snapshotMax ||
		jsonv2.Unmarshal(body, &data, jsonv2.RejectUnknownMembers(true)) != nil || !data.valid() ||
		data.ObservedAt.After(now.Add(time.Minute)) {
		return Snapshot{}, "unavailable"
	}
	if now.Sub(data.ObservedAt) >= snapshotLifetime {
		return Snapshot{ObservedAt: data.ObservedAt}, "stale"
	}
	return data, "fresh"
}

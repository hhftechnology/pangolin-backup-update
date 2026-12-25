package controller

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// Only results are recoverable. A restart must never replay a remote write.
type operationHistory struct {
	sync.Mutex
	path    string
	review  moveReview
	Move    moveStatus
	Upgrade upgradeStatus
	Checks  map[int64]hostCheckRecord `json:"checks,omitempty"`
	// interrupted names operations a controller restart cut short.
	interrupted []string
	// stopWaiting ends a running assisted move's wait for DNS.
	stopWaiting func()
}

func openHistory(path string) (*operationHistory, error) {
	h := &operationHistory{path: path, Upgrade: upgradeStatus{State: "idle"}}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return h, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 2<<20 {
		return nil, errors.New("invalid operation history")
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, h) != nil {
		return nil, errors.New("could not read operation history")
	}
	if h.Move.Running {
		// No worker resumes after a restart, so a DNS wait has ended too.
		h.Move.Running, h.Move.Waiting = false, false
		h.Move.Outcome = "interrupted"
		h.interrupted = append(h.interrupted, "migration")
	}
	if h.Upgrade.State == "running" {
		h.Upgrade.State = "unknown"
		h.interrupted = append(h.interrupted, "upgrade")
	}
	return h, nil
}

// Caller holds the mutex. Rename only a complete, synced record.
func (h *operationHistory) persist() error {
	if h.path == "" {
		return nil
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	dir := filepath.Dir(h.path)
	f, err := os.CreateTemp(dir, ".operation-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), h.path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func (h *operationHistory) reportMove(s moveStatus) {
	h.Lock()
	defer h.Unlock()
	h.Move = s
	if h.persist() != nil {
		slog.Error("Could not persist migration status")
	}
}
func (h *operationHistory) reportUpgrade(s upgradeStatus) error {
	h.Lock()
	defer h.Unlock()
	old := h.Upgrade
	h.Upgrade = s
	if err := h.persist(); err != nil {
		if s.State == "running" {
			h.Upgrade = old
		}
		slog.Error("Could not persist upgrade status")
		return err
	}
	return nil
}

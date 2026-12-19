package controller

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

const (
	controllerReleaseFresh  = 6 * time.Hour
	controllerReleaseRetry  = 30 * time.Minute
	controllerReleaseWindow = 10 * time.Second
)

// checkControllerRelease is replaced in tests so they never reach GitHub.
var checkControllerRelease = upstream.CheckController

// controllerReleaseCache keeps the last GitHub answer so open dashboards can
// ask often without each visit reaching GitHub.
type controllerReleaseCache struct {
	mu        sync.Mutex
	disabled  bool
	result    upstream.ControllerRelease
	checkedAt time.Time
}

type controllerReleaseReply struct {
	upstream.ControllerRelease
	CheckedAt string `json:"checkedAt,omitempty"`
}

func (c *controllerReleaseCache) read(ctx context.Context, installed string, now time.Time) controllerReleaseReply {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.disabled {
		return controllerReleaseReply{ControllerRelease: upstream.ControllerRelease{Installed: installed, Status: "off"}}
	}
	ttl := controllerReleaseFresh
	if c.result.Status == upstream.Unavailable {
		ttl = controllerReleaseRetry
	}
	if c.checkedAt.IsZero() || now.Sub(c.checkedAt) >= ttl {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), controllerReleaseWindow)
		c.result = checkControllerRelease(ctx, installed)
		cancel()
		c.checkedAt = now
	}
	return controllerReleaseReply{ControllerRelease: c.result, CheckedAt: c.checkedAt.UTC().Format(time.RFC3339)}
}

func (e *settingsEndpoints) controllerRelease(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, e.release.read(r.Context(), e.defaults.Version, time.Now()))
}

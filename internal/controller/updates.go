package controller

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

const releaseCheckCooldown = 15 * time.Second

type updateResult struct {
	State     string           `json:"state"`
	Report    *upstream.Report `json:"report,omitempty"`
	CheckedAt *time.Time       `json:"checkedAt,omitempty"`
}

type updateCheck struct {
	acceptsOrigin func(*http.Request) bool
	check         func(context.Context, string) (upstream.Report, error)
	now           func() time.Time
	slot          chan struct{}
	// The slot guards all cache fields. Keep at most one successful observation
	// and one recent response; the operator controls the input.
	last         updateResult
	lastResponse updateResult
	attempt      time.Time
	version      string
}

func newUpdateCheck(origin func(*http.Request) bool) *updateCheck {
	return &updateCheck{acceptsOrigin: origin, check: upstream.Check, now: time.Now, slot: make(chan struct{}, 1)}
}

func (e *updateCheck) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !e.acceptsOrigin(r) {
		problem(w, http.StatusForbidden, "Run this check from the configured controller origin")
		return
	}
	var input struct {
		Installed string `json:"installed"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	installed := strings.TrimSpace(input.Installed)
	if !upstream.ValidInstalled(installed) {
		respondJSON(w, http.StatusOK, updateResult{State: "unknown"})
		return
	}
	version := strings.TrimPrefix(installed, "v")
	select {
	case e.slot <- struct{}{}:
		defer func() { <-e.slot }()
	default:
		problem(w, http.StatusTooManyRequests, "Another release check is running")
		return
	}
	start := e.now()
	if start.Sub(e.attempt) < releaseCheckCooldown {
		if e.version == version {
			respondJSON(w, http.StatusOK, e.lastResponse)
		} else {
			problem(w, http.StatusTooManyRequests, "Wait 15 seconds before checking another version")
		}
		return
	}
	report, err := e.check(r.Context(), version)
	at := e.now().UTC()
	result := updateResult{State: "error"}
	if err == nil {
		result = updateResult{State: "fresh", Report: &report, CheckedAt: &at}
		e.last = result
	} else if e.last.Report != nil && e.last.Report.Installed == version &&
		at.Sub(*e.last.CheckedAt) <= 24*time.Hour {
		result = e.last
		result.State = "stale"
	}
	e.attempt, e.version, e.lastResponse = at, version, result
	respondJSON(w, http.StatusOK, result)
}

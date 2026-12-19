package controller

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

type AutomaticUpdateStore interface {
	AutomaticUpdate(context.Context) (*state.AutomaticUpdate, error)
	ReserveAutomaticUpdate(context.Context, string, time.Time) (bool, error)
	FinishAutomaticUpdate(context.Context, string, time.Time, string, *state.AutomaticUpdateSuccess) error
}

type AutomaticUpdate struct {
	installed string
	db        AutomaticUpdateStore
	shared    *updateCheck
}

func NewAutomaticUpdate(installed string, db AutomaticUpdateStore) (*AutomaticUpdate, error) {
	if installed == "" {
		return nil, nil
	}
	if db == nil || !upstream.ValidInstalled(installed) {
		return nil, errors.New("PABU_AUTO_UPDATE_INSTALLED_VERSION requires an exact stable Pangolin version and durable controller state")
	}
	return &AutomaticUpdate{installed: strings.TrimPrefix(installed, "v"), db: db}, nil
}

// Run waits briefly after startup so a release lookup cannot delay the listener.
func (a *AutomaticUpdate) Run(ctx context.Context) {
	if a == nil {
		return
	}
	delay := time.NewTimer(5 * time.Second)
	defer delay.Stop()
	select {
	case <-ctx.Done():
		return
	case <-delay.C:
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := a.runAttempt(ctx, time.Now()); err != nil {
			slog.Warn("automatic Pangolin release check state could not be recorded")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *AutomaticUpdate) runAttempt(ctx context.Context, now time.Time) error {
	if a.shared == nil {
		return errors.New("automatic update checker is not attached to the controller")
	}
	select {
	case a.shared.slot <- struct{}{}:
		defer func() { <-a.shared.slot }()
	default:
		return nil
	}
	if a.shared.hasAttempt && now.Sub(a.shared.attemptMono) < releaseCheckCooldown {
		return nil
	}
	reservation, cancel := context.WithTimeout(ctx, 2*time.Second)
	reserved, err := a.db.ReserveAutomaticUpdate(reservation, a.installed, now)
	cancel()
	if err != nil || !reserved {
		return err
	}

	check, stop := context.WithTimeout(ctx, 6*time.Second)
	report, err := a.shared.check(check, a.installed)
	stop()
	finished := a.shared.now()
	at := finished.UTC()
	a.shared.attemptMono, a.shared.hasAttempt, a.shared.version = finished, true, ""
	outcome := state.UpdateUnavailable
	var success *state.AutomaticUpdateSuccess
	if errors.Is(err, upstream.ErrRateLimited) {
		outcome = state.UpdateRateLimited
	} else if err == nil && report.Installed == a.installed && report.Latest == strings.TrimPrefix(report.Tag, "v") &&
		validReleaseComparison(report.Tag, string(report.Status)) {
		outcome = state.UpdateSucceeded
		success = &state.AutomaticUpdateSuccess{Verified: at, Tag: report.Tag, Comparison: string(report.Status)}
	}

	cleanup, finish := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer finish()
	return a.db.FinishAutomaticUpdate(cleanup, a.installed, now, outcome, success)
}

func validReleaseComparison(tag, comparison string) bool {
	if !upstream.ValidInstalled(tag) {
		return false
	}
	switch upstream.Status(comparison) {
	case upstream.Current, upstream.UpdateAvailable, upstream.InstalledAhead:
		return true
	default:
		return false
	}
}

type automaticUpdateStatus struct {
	Enabled     bool                       `json:"enabled"`
	Installed   string                     `json:"installed,omitempty"`
	Outcome     string                     `json:"outcome,omitempty"`
	LastAttempt *time.Time                 `json:"lastAttempt,omitempty"`
	EligibleAt  *time.Time                 `json:"eligibleAt,omitempty"`
	Comparison  *automaticUpdateComparison `json:"comparison,omitempty"`
}

type automaticUpdateComparison struct {
	state.AutomaticUpdateSuccess
	Stale bool `json:"stale"`
}

func (a *AutomaticUpdate) status(w http.ResponseWriter, r *http.Request) {
	if a == nil {
		respondJSON(w, http.StatusOK, automaticUpdateStatus{})
		return
	}
	saved, err := a.db.AutomaticUpdate(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read automatic release check status")
		return
	}
	result := automaticUpdateStatus{Enabled: true, Installed: a.installed, Outcome: "waiting"}
	if saved != nil {
		next := saved.Attempted.Add(state.AutomaticUpdateCadence)
		result.EligibleAt = &next
		if saved.Installed == a.installed {
			result.Outcome, result.LastAttempt = saved.Outcome, &saved.Attempted
			if prior := saved.Success; prior != nil && validReleaseComparison(prior.Tag, prior.Comparison) {
				result.Comparison = &automaticUpdateComparison{AutomaticUpdateSuccess: *prior,
					Stale: saved.Outcome != state.UpdateSucceeded || time.Since(prior.Verified) > state.AutomaticUpdateCadence+time.Minute}
			}
		}
	}
	respondJSON(w, http.StatusOK, result)
}

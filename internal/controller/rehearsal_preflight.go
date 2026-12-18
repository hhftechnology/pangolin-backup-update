package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type rehearsalPreflight struct {
	Revision    int64           `json:"revision"`
	Source      hostObservation `json:"source"`
	Destination hostObservation `json:"destination"`
}

func (e *inventoryEndpoints) currentRehearsal(w http.ResponseWriter, r *http.Request, revision int64) *state.RehearsalDraft {
	draft, err := e.db.Rehearsal(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the rehearsal draft")
		return nil
	}
	if draft == nil || draft.Stale || draft.Revision != revision {
		problem(w, http.StatusConflict, "The saved rehearsal draft changed; reload or save it before checking the hosts")
		return nil
	}
	return draft
}

// Results are observations, not authority to start services or move traffic.
func (e *inventoryEndpoints) checkRehearsalHosts(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) {
		return
	}
	var body struct {
		Revision int64 `json:"revision"`
	}
	if !decodeInventory(w, r, &body) {
		return
	}
	if !validID(body.Revision) {
		problem(w, http.StatusBadRequest, "Select the current rehearsal revision")
		return
	}
	// Keep both probes and the final revision check inside the HTTP write timeout.
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	draft := e.currentRehearsal(w, r, body.Revision)
	if draft == nil {
		return
	}
	select {
	case e.sshSlot <- struct{}{}:
		defer func() { <-e.sshSlot }()
	default:
		problem(w, http.StatusTooManyRequests, "An SSH preflight is already running")
		return
	}
	settings, err := e.settings.db.Get(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not load the configured Compose project")
		return
	}
	project := e.settings.effective(settings).Project
	var hosts [2]state.Host
	for i, id := range [2]int64{draft.Source.ID, draft.Destination.ID} {
		hosts[i], err = e.db.Host(r.Context(), id)
		if err != nil {
			inventoryProblem(w, err)
			return
		}
	}
	if e.currentRehearsal(w, r, body.Revision) == nil {
		return
	}
	source, ok := e.probeEnrolledHost(w, r, hosts[0], project)
	if !ok || e.currentRehearsal(w, r, body.Revision) == nil {
		return
	}
	destination, ok := e.probeEnrolledHost(w, r, hosts[1], project)
	if !ok {
		return
	}
	for _, before := range hosts {
		after, err := e.db.Host(r.Context(), before.ID)
		if err != nil {
			inventoryProblem(w, err)
			return
		}
		if before != after {
			problem(w, http.StatusConflict, "A checked host changed; reload the draft and run preflight again")
			return
		}
	}
	current, err := e.settings.db.Get(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not verify the configured Compose project")
		return
	}
	if e.settings.effective(current).Project != project {
		problem(w, http.StatusConflict, "The configured Compose project changed during preflight")
		return
	}
	if e.currentRehearsal(w, r, body.Revision) == nil {
		return
	}
	respondJSON(w, http.StatusOK, rehearsalPreflight{Revision: body.Revision, Source: source, Destination: destination})
}

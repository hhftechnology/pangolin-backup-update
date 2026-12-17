package controller

import (
	"errors"
	"net/http"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func (e *inventoryEndpoints) setSchedulePause(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) {
		return
	}
	if e.schedule == nil || !e.schedule.allowPause {
		problem(w, http.StatusConflict, "Backup scheduling is not enrolled for operator pause control")
		return
	}
	var payload struct {
		Revision *int64 `json:"revision"`
		Paused   *bool  `json:"paused"`
	}
	if !decodeInventory(w, r, &payload) {
		return
	}
	if payload.Revision == nil || *payload.Revision < 0 || payload.Paused == nil {
		problem(w, http.StatusBadRequest, "Schedule control needs the current revision and an explicit paused value")
		return
	}
	value, err := e.schedule.db.SetSchedulePause(r.Context(), *payload.Revision, *payload.Paused, time.Now())
	if errors.Is(err, state.ErrSchedulePauseChanged) {
		problem(w, http.StatusPreconditionFailed, "Schedule control changed. Refresh it before trying again")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not save backup schedule control")
		return
	}
	respondJSON(w, http.StatusOK, value)
}

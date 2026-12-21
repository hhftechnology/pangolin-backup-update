package controller

import (
	"errors"
	"net/http"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func (e *stagedArchiveEndpoints) protect(w http.ResponseWriter, r *http.Request) {
	if e.db == nil {
		problem(w, http.StatusNotFound, "Archive protection requires durable controller state")
		return
	}
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Change backup protection from the configured controller origin")
		return
	}
	var input struct {
		CiphertextSHA256 string `json:"ciphertextSHA256"`
		Protect          *bool  `json:"protect"`
	}
	if !decodeInventory(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if !state.ValidStageID(id) || len(input.CiphertextSHA256) != 64 || input.Protect == nil {
		problem(w, http.StatusBadRequest, "Select a sealed archive with its recorded fingerprint and protection state")
		return
	}
	err := e.db.SetStageArchiveProtection(r.Context(), id, input.CiphertextSHA256, *input.Protect)
	if errors.Is(err, state.ErrArchiveProtectionConflict) {
		problem(w, http.StatusConflict, "Archive identity or protection changed. Refresh backup history before trying again.")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not record archive protection")
		return
	}
	e.respond(w, r.Context())
}

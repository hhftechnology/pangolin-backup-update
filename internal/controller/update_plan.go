package controller

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/hhftechnology/pangolin-backup-update/internal/updateplan"
)

const maxUpdatePlanRequest = 32 << 10

// updatePreview accepts two small explicit JSON selections in memory. It
// never opens Docker, fetches a registry, starts a job or persists input.
func (e *settingsEndpoints) updatePreview(w http.ResponseWriter, r *http.Request) {
	if !e.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Preview updates from the configured controller origin")
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		problem(w, http.StatusUnsupportedMediaType, "Send an application/json update preview request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUpdatePlanRequest)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			problem(w, http.StatusRequestEntityTooLarge, "Update preview exceeds its request size limit")
		} else {
			problem(w, http.StatusBadRequest, "Could not read the update preview request")
		}
		return
	}
	var input struct {
		Inventory jsontext.Value `json:"inventory"`
		Targets   jsontext.Value `json:"targets"`
	}
	if jsonv2.Unmarshal(data, &input, jsonv2.RejectUnknownMembers(true)) != nil {
		problem(w, http.StatusBadRequest, "Select the inventory report and explicit update targets")
		return
	}
	preview, err := updateplan.Build(input.Inventory, input.Targets)
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, preview)
}

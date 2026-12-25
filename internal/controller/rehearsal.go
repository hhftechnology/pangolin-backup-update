package controller

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type rehearsalPayload struct {
	ExpectedRevision *int64  `json:"expectedRevision"`
	SourceID         int64   `json:"sourceId"`
	DestinationID    int64   `json:"destinationId"`
	DomainIDs        []int64 `json:"domainIds"`
	DestinationIPv4  string  `json:"destinationIpv4"`
	// MoveMode is automatic (the default), or manual.
	MoveMode string `json:"moveMode,omitempty"`
}

type rehearsalResponse struct {
	Draft *state.RehearsalDraft `json:"draft"`
	// MoveModes lists the move modes this controller offers.
	MoveModes []string `json:"moveModes"`
}

func (e *inventoryEndpoints) readRehearsal(w http.ResponseWriter, r *http.Request) {
	draft, err := e.db.Rehearsal(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the rehearsal draft")
		return
	}
	respondJSON(w, http.StatusOK, rehearsalResponse{Draft: draft, MoveModes: e.offeredMoveModes()})
}

func (e *inventoryEndpoints) saveRehearsal(w http.ResponseWriter, r *http.Request) {
	if !e.settings.acceptsMutation(r) {
		problem(w, http.StatusForbidden, "Save the draft from the configured controller origin")
		return
	}
	var body rehearsalPayload
	if !decodeInventory(w, r, &body) {
		return
	}
	if body.ExpectedRevision == nil || (*body.ExpectedRevision != 0 && !validID(*body.ExpectedRevision)) ||
		!validID(body.SourceID) || !validID(body.DestinationID) || len(body.DomainIDs) == 0 || len(body.DomainIDs) > 256 {
		problem(w, http.StatusBadRequest, "Select a source, destination, and 1 to 256 domain records; include the current draft revision")
		return
	}
	for _, id := range body.DomainIDs {
		if !validID(id) {
			problem(w, http.StatusBadRequest, "Select valid domain record IDs")
			return
		}
	}
	ip, err := netip.ParseAddr(body.DestinationIPv4)
	if err != nil || !ip.Is4() || !publicAddress(ip) {
		problem(w, http.StatusBadRequest, "Enter the destination’s public IPv4 address separately from its SSH address")
		return
	}
	mode, known := savedMoveMode(body.MoveMode)
	if !known || !e.offersMoveMode(mode) {
		problem(w, http.StatusUnprocessableEntity, "This controller doesn't offer that move mode. Choose one of: "+strings.Join(e.offeredMoveModes(), ", "))
		return
	}
	draft, err := e.db.SaveRehearsal(r.Context(), *body.ExpectedRevision, state.RehearsalSelection{
		SourceID: body.SourceID, DestinationID: body.DestinationID, DomainIDs: body.DomainIDs, DestinationIPv4: ip.String(), MoveMode: mode,
	})
	switch {
	case err == nil:
		respondJSON(w, http.StatusOK, rehearsalResponse{Draft: &draft, MoveModes: e.offeredMoveModes()})
	case errors.Is(err, state.ErrRehearsalRevision):
		problem(w, http.StatusConflict, "Another tab changed the draft. Reload before saving again")
	case errors.Is(err, state.ErrRehearsalRecordType):
		problem(w, http.StatusUnprocessableEntity, "This release changes only the IPv4 target of existing A records; Pangolin URLs and AAAA records stay unchanged")
	case errors.Is(err, state.ErrRehearsalSelection):
		problem(w, http.StatusUnprocessableEntity, "Choose different source and destination machines and only records assigned to the source")
	case errors.Is(err, state.ErrInventoryMissing):
		problem(w, http.StatusConflict, "A selected host or domain no longer exists. Reload the inventory")
	default:
		problem(w, http.StatusServiceUnavailable, "Could not save the rehearsal draft")
	}
}

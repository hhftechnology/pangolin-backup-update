package controller

import (
	"errors"
	"slices"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// Move modes by their API and PABU_MOVE_MODES names, in display order.
const (
	modeAutomatic = "automatic"
	modeAssisted  = "assisted"
	modeManual    = "manual"
)

var knownMoveModes = []string{modeAutomatic, modeAssisted, modeManual}

// parseMoveModes reads PABU_MOVE_MODES. Empty offers every mode. The owner of
// the controller can narrow it, for example to "manual" to keep native moves
// off entirely.
func parseMoveModes(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return slices.Clone(knownMoveModes), nil
	}
	offered := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		mode := strings.ToLower(strings.TrimSpace(part))
		if !slices.Contains(knownMoveModes, mode) || offered[mode] {
			return nil, errors.New("PABU_MOVE_MODES must list one or more of " + strings.Join(knownMoveModes, ", ") + ", each once")
		}
		offered[mode] = true
	}
	var modes []string
	for _, mode := range knownMoveModes {
		if offered[mode] {
			modes = append(modes, mode)
		}
	}
	return modes, nil
}

// apiMoveMode names a saved draft's mode for the API.
func apiMoveMode(saved string) string {
	if saved == "" {
		return modeAutomatic
	}
	return saved
}

// savedMoveMode is the draft value for an API mode name. An empty name is
// automatic, so older dashboards keep saving automatic moves.
func savedMoveMode(name string) (string, bool) {
	switch name {
	case "", modeAutomatic:
		return "", true
	case modeAssisted:
		return state.MoveAssisted, true
	case modeManual:
		return state.MoveManual, true
	}
	return "", false
}

// offersMoveMode reports whether this controller offers a saved mode.
func (e *inventoryEndpoints) offersMoveMode(saved string) bool {
	modes := e.moveModes
	if modes == nil {
		modes = knownMoveModes
	}
	return slices.Contains(modes, apiMoveMode(saved))
}

// offeredMoveModes lists the modes for the dashboard.
func (e *inventoryEndpoints) offeredMoveModes() []string {
	if e.moveModes == nil {
		return slices.Clone(knownMoveModes)
	}
	return slices.Clone(e.moveModes)
}

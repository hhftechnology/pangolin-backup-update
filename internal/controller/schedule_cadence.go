package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func (s *BackupSchedule) effective(ctx context.Context) (BackupSchedule, state.ScheduleControl, error) {
	effective := *s
	control, err := s.db.ScheduleControl(ctx)
	if err != nil {
		return effective, control, err
	}
	if control.Cadence != nil {
		parsed, err := NewBackupSchedule(BackupScheduleOptions{
			Time: control.Cadence.Time, Timezone: control.Cadence.Timezone, Weekdays: control.Cadence.Weekdays,
		})
		if err != nil {
			return effective, control, fmt.Errorf("read saved backup cadence: %w", err)
		}
		effective.at, effective.location, effective.days = parsed.at, parsed.location, parsed.days
	}
	return effective, control, nil
}

func (e *inventoryEndpoints) setScheduleCadence(w http.ResponseWriter, r *http.Request) {
	if !e.requireOrigin(w, r) {
		return
	}
	if e.schedule == nil || !e.schedule.allowEdit {
		problem(w, http.StatusConflict, "Backup cadence is not enrolled for operator editing")
		return
	}
	var payload struct {
		Revision *int64   `json:"revision"`
		AtLocal  string   `json:"atLocal"`
		Timezone string   `json:"timezone"`
		Weekdays []string `json:"weekdays"`
	}
	if !decodeInventory(w, r, &payload) {
		return
	}
	if payload.Revision == nil || *payload.Revision < 0 || len(payload.Weekdays) > 7 {
		problem(w, http.StatusBadRequest, "Choose a time, a time zone and up to seven weekdays")
		return
	}
	for _, day := range payload.Weekdays {
		if len(day) < 6 || len(day) > 9 || strings.Contains(day, ",") || day != strings.TrimSpace(day) {
			problem(w, http.StatusBadRequest, "Choose distinct English weekdays")
			return
		}
	}
	parsed, err := NewBackupSchedule(BackupScheduleOptions{
		Time: payload.AtLocal, Timezone: payload.Timezone, Weekdays: strings.Join(payload.Weekdays, ","),
		// An empty payload cannot disable an enrolled schedule.
		AllowEdit: true,
	})
	if err != nil {
		problem(w, http.StatusBadRequest, "Choose an exact 24-hour time, an IANA time zone and distinct weekdays")
		return
	}
	value := state.ScheduleCadence{Time: parsed.at.Format("15:04"), Timezone: parsed.location.String(),
		Weekdays: strings.Join(parsed.selectedDays(), ",")}
	_, err = e.schedule.db.SetScheduleCadence(r.Context(), *payload.Revision, value, time.Now())
	if errors.Is(err, state.ErrSchedulePauseChanged) {
		problem(w, http.StatusPreconditionFailed, "The schedule changed. Refresh before trying again")
		return
	}
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not save backup cadence")
		return
	}
	e.schedule.status(w, r)
}

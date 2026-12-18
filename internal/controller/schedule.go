package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const scheduleGrace = 10 * time.Minute

type scheduledArchiveStore interface {
	stageArchiveStore
	ScheduleControl(context.Context) (state.ScheduleControl, error)
	SetScheduleCadence(context.Context, int64, state.ScheduleCadence, time.Time) (state.SchedulePause, error)
	SetSchedulePause(context.Context, int64, bool, time.Time) (state.SchedulePause, error)
	ReserveScheduledAtRevision(context.Context, string, time.Time, time.Time, string, int64) (bool, error)
	LatestScheduledArchive(context.Context) (*state.StageArchiveEntry, error)
}

type BackupSchedule struct {
	at             time.Time
	location       *time.Location
	days           uint8
	allowPause     bool
	allowEdit      bool
	autoQuarantine bool
	replica        *scheduledReplica
	archive        *stagedArchiveEndpoints
	db             scheduledArchiveStore
}

type BackupScheduleOptions struct {
	AllowPause       bool
	AllowEdit        bool
	AutoQuarantine   bool
	ReplicaDirectory string
	ReplicaMarker    string
	LegacyDailyUTC   string
	Time             string
	Timezone         string
	Weekday          string // Legacy single English weekday name.
	Weekdays         string // Comma-separated distinct English weekday names.
}

func NewBackupSchedule(options BackupScheduleOptions) (*BackupSchedule, error) {
	if options == (BackupScheduleOptions{}) {
		return nil, nil
	}
	if options.LegacyDailyUTC != "" {
		if options.Time != "" || options.Timezone != "" || options.Weekday != "" || options.Weekdays != "" {
			return nil, errors.New("do not combine PABU_BACKUP_DAILY_UTC with the timezone-aware schedule settings")
		}
		options.Time, options.Timezone = options.LegacyDailyUTC, "UTC"
	}
	at, err := time.Parse("15:04", options.Time)
	if err != nil || at.Format("15:04") != options.Time {
		return nil, errors.New("backup schedule requires a 24-hour time (HH:MM)")
	}
	if options.Timezone == "" || options.Timezone == "Local" || len(options.Timezone) > 64 {
		return nil, errors.New("PABU_BACKUP_TIMEZONE must name an explicit IANA time zone, such as UTC or Asia/Kolkata")
	}
	location, err := time.LoadLocation(options.Timezone)
	if err != nil {
		return nil, errors.New("PABU_BACKUP_TIMEZONE is not a recognized IANA time zone")
	}
	if options.Weekday != "" && options.Weekdays != "" {
		return nil, errors.New("set only one of PABU_BACKUP_WEEKDAY and PABU_BACKUP_WEEKDAYS")
	}
	days := options.Weekdays
	if options.Weekday != "" {
		if strings.Contains(options.Weekday, ",") || options.Weekday != strings.TrimSpace(options.Weekday) {
			return nil, errors.New("PABU_BACKUP_WEEKDAY requires one English weekday name")
		}
		days = options.Weekday
	}
	selected, err := scheduleDays(days)
	if err != nil {
		return nil, err
	}
	result := &BackupSchedule{at: at, location: location, days: selected, allowPause: options.AllowPause, allowEdit: options.AllowEdit, autoQuarantine: options.AutoQuarantine}
	if options.ReplicaDirectory != "" || options.ReplicaMarker != "" {
		if !validReplicaDirectory(options.ReplicaDirectory) || !isRetentionDigest(options.ReplicaMarker) {
			return nil, errors.New("scheduled secondary vault requires a normalized absolute directory and its lowercase hexadecimal enrollment marker")
		}
		result.replica = &scheduledReplica{dir: options.ReplicaDirectory, marker: options.ReplicaMarker}
	}
	return result, nil
}

func scheduleDays(input string) (uint8, error) {
	if input == "" {
		return 0, nil
	}
	invalid := errors.New("PABU_BACKUP_WEEKDAYS requires distinct English weekday names separated by commas")
	if len(input) > 80 {
		return 0, invalid
	}
	var selected uint8
	for _, item := range strings.Split(input, ",") {
		var flag uint8
		for day := time.Sunday; day <= time.Saturday; day++ {
			if day.String() == strings.TrimSpace(item) {
				flag = 1 << day
				break
			}
		}
		if flag == 0 || selected&flag != 0 {
			return 0, invalid
		}
		selected |= flag
	}
	return selected, nil
}

func (s *BackupSchedule) selectedDays() []string {
	var result []string
	for day := time.Sunday; day <= time.Saturday; day++ {
		if s.days&(1<<day) != 0 {
			result = append(result, day.String())
		}
	}
	return result
}

func (s *BackupSchedule) configure(archive *stagedArchiveEndpoints) error {
	if s == nil {
		return nil
	}
	db, ok := archive.db.(scheduledArchiveStore)
	if !ok || archive.config.SQLiteSourceDirectory == "" {
		return errors.New("backup schedule requires enrolled Pangolin SQLite or recovery bundle capture and durable archive state")
	}
	if s.autoQuarantine && (archive.config.RetentionQuarantine != "1" || archive.verifier == nil) {
		return errors.New("scheduled auto-quarantine requires reversible retention quarantine and an enrolled recovery verifier")
	}
	s.archive, s.db = archive, db
	return s.configureReplica()
}

func (s *BackupSchedule) calendarDay(now time.Time) time.Time {
	y, m, d := now.In(s.location).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// slotOn returns the first physical occurrence of the selected local minute.
// During a spring-forward gap there is no occurrence. Enumerating the zone
// periods avoids time.Date's implementation-defined choice at DST boundaries.
func (s *BackupSchedule) slotOn(day time.Time) time.Time {
	if s.days != 0 && s.days&(1<<day.Weekday()) == 0 {
		return time.Time{}
	}
	wall := day.Add(time.Duration(s.at.Hour())*time.Hour + time.Duration(s.at.Minute())*time.Minute)
	limit := wall.Add(36 * time.Hour)
	var first time.Time
	for sample := wall.Add(-36 * time.Hour); sample.Before(limit); {
		local := sample.In(s.location)
		_, offset := local.Zone()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if candidate.In(s.location).Format("2006-01-02 15:04:05") == wall.Format("2006-01-02 15:04:05") &&
			(first.IsZero() || candidate.Before(first)) {
			first = candidate
		}
		_, end := local.ZoneBounds()
		if end.IsZero() || !end.After(sample) {
			break
		}
		sample = end
	}
	return first
}

func (s *BackupSchedule) dueID(now time.Time) string {
	day := s.calendarDay(now)
	for _, candidate := range []time.Time{day, day.AddDate(0, 0, -1)} {
		slot := s.slotOn(candidate)
		if elapsed := now.Sub(slot); !slot.IsZero() && elapsed >= 0 && elapsed < scheduleGrace {
			return "scheduled-pangolin-" + candidate.Format("20060102")
		}
	}
	return ""
}

func (s *BackupSchedule) nextSlot(now time.Time) *time.Time {
	day := s.calendarDay(now)
	for i := 0; i <= 14; i++ {
		if next := s.slotOn(day.AddDate(0, 0, i)); next.After(now) {
			return &next
		}
	}
	return nil
}

// unrecordedSlot inspects only the latest closed slot under a cadence with
// a durable start boundary. Environment-only cadence has no known start.
func (s *BackupSchedule) unrecordedSlot(ctx context.Context, now time.Time, control state.ScheduleControl) (*time.Time, error) {
	if control.Paused || control.Cadence == nil || control.ChangedAtMS <= 0 {
		return nil, nil
	}
	day := s.calendarDay(now)
	for i := 0; i <= 14; i++ {
		candidate := day.AddDate(0, 0, -i)
		slot := s.slotOn(candidate)
		if slot.IsZero() || now.Before(slot.Add(scheduleGrace)) {
			continue
		}
		if slot.UnixMilli() <= control.ChangedAtMS {
			return nil, nil
		}
		attempt, err := s.db.StageArchive(ctx, "scheduled-pangolin-"+candidate.Format("20060102"))
		if err != nil || attempt != nil {
			return nil, err
		}
		latest, err := s.db.ScheduleControl(ctx)
		if err != nil || latest.Revision != control.Revision {
			return nil, err
		}
		return &slot, nil
	}
	return nil, nil
}

func (s *BackupSchedule) status(w http.ResponseWriter, r *http.Request) {
	type response struct {
		Enabled        bool                           `json:"enabled"`
		Pause          *state.SchedulePause           `json:"pause,omitempty"`
		CanPause       bool                           `json:"canPause,omitempty"`
		CanEdit        bool                           `json:"canEdit,omitempty"`
		AutoQuarantine bool                           `json:"autoQuarantine,omitempty"`
		SecondaryVault bool                           `json:"secondaryVault,omitempty"`
		LatestReplica  *state.ScheduledArchiveReplica `json:"latestReplica,omitempty"`
		AtLocal        string                         `json:"atLocal,omitempty"`
		AtUTC          string                         `json:"atUtc,omitempty"`
		Zone           string                         `json:"timezone,omitempty"`
		Weekday        string                         `json:"weekday,omitempty"`
		Days           []string                       `json:"weekdays,omitempty"`
		NextUTC        *time.Time                     `json:"nextUtc,omitempty"`
		Latest         *state.StageArchiveEntry       `json:"latest,omitempty"`
		UnrecordedUTC  *time.Time                     `json:"unrecordedSlotUtc,omitempty"`
	}
	if s == nil {
		respondJSON(w, http.StatusOK, response{})
		return
	}
	latest, err := s.db.LatestScheduledArchive(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read the latest scheduled archive")
		return
	}
	effective, control, err := s.effective(r.Context())
	if err != nil {
		problem(w, http.StatusServiceUnavailable, "Could not read backup schedule control")
		return
	}
	result := response{Enabled: true, AtLocal: effective.at.Format("15:04"), Zone: effective.location.String(),
		Latest: latest, Pause: &control.SchedulePause, CanPause: s.allowPause, CanEdit: s.allowEdit, AutoQuarantine: s.autoQuarantine, SecondaryVault: s.replica != nil}
	if s.replica != nil && latest != nil && latest.Status == "sealed" {
		replica, replicaErr := s.replica.db.ScheduledArchiveReplica(r.Context(), latest.ID, s.archive.scope, s.replica.enrollment)
		if replicaErr != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read the scheduled secondary vault result")
			return
		}
		result.LatestReplica = &replica
	}
	now := time.Now()
	if !control.Paused {
		result.NextUTC = effective.nextSlot(now)
		result.UnrecordedUTC, err = effective.unrecordedSlot(r.Context(), now, control)
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "Could not read the last closed backup slot")
			return
		}
	}
	if effective.location == time.UTC {
		result.AtUTC = result.AtLocal // Retain the legacy UTC field.
	}
	switch days := effective.selectedDays(); len(days) {
	case 0:
	case 1:
		result.Weekday = days[0]
	default:
		result.Days = days
	}
	respondJSON(w, http.StatusOK, result)
}

// Run checks only the current grace window; earlier slots are not replayed.
// The reservation must be written before capture and is never replayed.
func (s *BackupSchedule) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var tried string
	var triedRevision int64
	for ctx.Err() == nil {
		now := time.Now()
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		effective, control, err := s.effective(read)
		cancel()
		if err != nil {
			slog.Warn("backup schedule could not be read")
		}
		var id string
		if err == nil && !control.Paused {
			id = effective.dueID(now)
		}
		if id != "" && (id != tried || triedRevision != control.Revision) {
			done, err := effective.captureAt(ctx, id, now, control.Revision)
			if err != nil {
				slog.Warn("scheduled backup could not be confirmed", "id", id)
			}
			if done {
				tried, triedRevision = id, control.Revision
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *BackupSchedule) capture(ctx context.Context, id string, now time.Time) (bool, error) {
	effective, control, err := s.effective(ctx)
	if err != nil {
		return false, err
	}
	return effective.captureAt(ctx, id, now, control.Revision)
}

func (s *BackupSchedule) captureAt(ctx context.Context, id string, now time.Time, revision int64) (bool, error) {
	select {
	case s.archive.slot <- struct{}{}:
		defer func() { <-s.archive.slot }()
	default:
		return false, nil // manual capture is active; retry within the grace window
	}
	const prefix = "scheduled-pangolin-"
	day, err := time.Parse("20060102", strings.TrimPrefix(id, prefix))
	if err != nil || !state.IsScheduledArchiveID(id) {
		return false, errors.New("invalid scheduled archive day")
	}
	slot := s.slotOn(day)
	reserved, err := s.db.ReserveScheduledAtRevision(ctx, id, now, slot, s.archive.scope, revision)
	if err != nil {
		return false, fmt.Errorf("reserve scheduled archive: %w", err)
	}
	if !reserved {
		return true, nil // Already reserved, paused, or deliberately skipped after resume.
	}
	capture, cancel := context.WithTimeout(ctx, 10*time.Second)
	digest, err := s.captureArchive(capture, id)
	cancel()
	if err != nil {
		digest = ""
	}
	cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	finishErr := s.db.FinishStageArchive(cleanup, id, digest, time.Now())
	sealed := err == nil && finishErr == nil && digest != ""
	replicaOK := s.replica == nil
	if sealed && s.replica != nil && ctx.Err() == nil {
		var replicaErr error
		replicaOK, replicaErr = s.replica.record(ctx, s.archive.config.VaultDirectory, s.archive.scope, id, digest)
		if replicaErr != nil {
			slog.Warn("scheduled secondary vault copy could not be confirmed")
		}
	}
	if sealed && replicaOK && s.autoQuarantine && ctx.Err() == nil {
		// The new backup has already been durably sealed. A retention failure
		// does not downgrade it or make this schedule slot eligible again.
		if moveErr := s.archive.afterScheduledArchive(ctx, id, digest); moveErr != nil {
			slog.Warn("scheduled retention quarantine could not be confirmed")
		}
	}
	return true, errors.Join(err, finishErr)
}

func (s *BackupSchedule) captureArchive(ctx context.Context, id string) (string, error) {
	if !validArchiveDirectories(s.archive.config) {
		return "", errors.New("scheduled capture paths no longer available")
	}
	return s.archive.publish(ctx, id)
}

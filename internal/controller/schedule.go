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

type scheduledArchiveExtendedStore interface {
	EnsureScheduleBootCutoff(context.Context, time.Time) error
	ClampScheduleCutoff(context.Context, time.Time, time.Duration) (bool, error)
	ReserveScheduledDetailed(context.Context, string, time.Time, time.Time, string, int64) (bool, state.ScheduleSkipReason, error)
	ScheduledSlotAttempts(context.Context, string) ([]state.StageArchiveEntry, error)
	RecordAudit(context.Context, string, string, time.Time) error
}

type BackupSchedule struct {
	at             time.Time
	location       *time.Location
	days           uint8
	allowPause     bool
	allowEdit      bool
	autoQuarantine bool
	maxRetries     int
	catchUp        bool
	freshnessHours int
	replica        *scheduledReplica
	archive        *stagedArchiveEndpoints
	db             scheduledArchiveStore
	lastSkipReason string
}

type BackupScheduleOptions struct {
	AllowPause       bool
	AllowEdit        bool
	AutoQuarantine   bool
	MaxRetries       int
	CatchUp          bool
	FreshnessHours   int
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
	if options.MaxRetries < 0 || options.MaxRetries > 9 {
		return nil, errors.New("PABU_BACKUP_MAX_RETRIES must be between 0 and 9")
	}
	if options.FreshnessHours < 0 || options.FreshnessHours > 8760 {
		return nil, errors.New("PABU_BACKUP_FRESHNESS_HOURS must be between 0 and 8760")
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
	result := &BackupSchedule{
		at:             at,
		location:       location,
		days:           selected,
		allowPause:     options.AllowPause,
		allowEdit:      options.AllowEdit,
		autoQuarantine: options.AutoQuarantine,
		maxRetries:     options.MaxRetries,
		catchUp:        options.CatchUp,
		freshnessHours: options.FreshnessHours,
	}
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
	if ext, ok := db.(scheduledArchiveExtendedStore); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := ext.EnsureScheduleBootCutoff(ctx, time.Now()); err != nil {
			slog.Warn("could not record the schedule boot cutoff")
		}
		cancel()
	}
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

// unrecordedSlot inspects the latest closed slot after either an explicit cadence
// boundary or the persisted boot_at_ms floor (M-8).
func (s *BackupSchedule) unrecordedSlot(ctx context.Context, now time.Time, control state.ScheduleControl) (*time.Time, error) {
	if control.Paused {
		return nil, nil
	}
	cutoffMS := control.ChangedAtMS
	if control.Cadence == nil || cutoffMS <= 0 {
		if control.BootAtMS > 0 {
			cutoffMS = control.BootAtMS
		} else {
			return nil, nil
		}
	}
	day := s.calendarDay(now)
	for i := 0; i <= 14; i++ {
		candidate := day.AddDate(0, 0, -i)
		slot := s.slotOn(candidate)
		if slot.IsZero() || now.Before(slot.Add(scheduleGrace)) {
			continue
		}
		if slot.UnixMilli() <= cutoffMS {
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
		LastSkipReason string                         `json:"lastSkipReason,omitempty"`
		FreshnessHours int                            `json:"freshnessHours,omitempty"`
		Stale          bool                           `json:"stale,omitempty"`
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
	result := response{
		Enabled:        true,
		AtLocal:        effective.at.Format("15:04"),
		Zone:           effective.location.String(),
		Latest:         latest,
		Pause:          &control.SchedulePause,
		CanPause:       s.allowPause,
		CanEdit:        s.allowEdit,
		AutoQuarantine: s.autoQuarantine,
		SecondaryVault: s.replica != nil,
		LastSkipReason: s.lastSkipReason,
		FreshnessHours: s.freshnessHours,
		Stale:          s.isBackupStale(latest, time.Now()),
	}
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

func (s *BackupSchedule) isBackupStale(latest *state.StageArchiveEntry, now time.Time) bool {
	if s == nil || s.freshnessHours <= 0 {
		return false
	}
	if latest == nil || latest.Status != "sealed" || latest.FinishedAt == nil {
		return true
	}
	return now.Sub(*latest.FinishedAt) > time.Duration(s.freshnessHours)*time.Hour
}

// Run checks the current grace window, optionally catches up one missed slot
// when PABU_BACKUP_CATCHUP=1, clamps future clock skew on persisted cutoffs,
// and performs bounded retries (-r2..rN) inside the grace window on failure (M-1, M-8).
func (s *BackupSchedule) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	var tried string
	var triedRevision int64
	var staleAlertDay string
	for ctx.Err() == nil {
		now := time.Now()
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		if ext, ok := s.db.(scheduledArchiveExtendedStore); ok {
			if clamped, err := ext.ClampScheduleCutoff(read, now, 5*time.Minute); err == nil && clamped {
				slog.Warn("clamped future schedule cutoff after system clock correction")
			}
		}
		effective, control, err := s.effective(read)
		cancel()
		if err != nil {
			slog.Warn("backup schedule could not be read")
		}
		if err == nil && !control.Paused {
			id := effective.nextAttemptID(ctx, now, control)
			if id != "" && (id != tried || triedRevision != control.Revision) {
				done, err := effective.captureAt(ctx, id, now, control.Revision)
				if err != nil {
					slog.Warn("scheduled backup could not be confirmed", "id", id)
				}
				if done {
					tried, triedRevision = id, control.Revision
				}
			}
		}
		if s.freshnessHours > 0 {
			dayKey := now.UTC().Format("2006-01-02")
			if dayKey != staleAlertDay {
				checkCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				latest, latestErr := s.db.LatestScheduledArchive(checkCtx)
				if latestErr == nil && s.isBackupStale(latest, now) {
					if ext, ok := s.db.(scheduledArchiveExtendedStore); ok {
						_ = ext.RecordAudit(checkCtx, "backup_stale", "", now)
					}
					staleAlertDay = dayKey
				}
				stop()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *BackupSchedule) nextAttemptID(ctx context.Context, now time.Time, control state.ScheduleControl) string {
	baseID := s.dueID(now)
	if baseID == "" && s.catchUp {
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		missed, err := s.unrecordedSlot(read, now, control)
		cancel()
		if err == nil && missed != nil {
			baseID = "scheduled-pangolin-" + s.calendarDay(*missed).Format("20060102")
		}
	}
	if baseID == "" {
		return ""
	}
	ext, ok := s.db.(scheduledArchiveExtendedStore)
	if !ok || s.maxRetries == 0 {
		return baseID
	}
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	attempts, err := ext.ScheduledSlotAttempts(read, baseID)
	cancel()
	if err != nil || len(attempts) == 0 {
		return baseID
	}
	for _, attempt := range attempts {
		if attempt.Status == "sealed" || attempt.Status == "reserved" {
			return ""
		}
	}
	nextAttempt := len(attempts) + 1
	if nextAttempt > s.maxRetries+1 {
		return ""
	}
	return fmt.Sprintf("%s-r%d", baseID, nextAttempt)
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
	baseDay := strings.TrimPrefix(id, prefix)
	if idx := strings.Index(baseDay, "-r"); idx > 0 {
		baseDay = baseDay[:idx]
	}
	day, err := time.Parse("20060102", baseDay)
	if err != nil || !state.IsScheduledArchiveID(id) {
		return false, errors.New("invalid scheduled archive day")
	}
	slot := s.slotOn(day)
	var reserved bool
	var skipReason state.ScheduleSkipReason
	if ext, ok := s.db.(scheduledArchiveExtendedStore); ok {
		reserved, skipReason, err = ext.ReserveScheduledDetailed(ctx, id, now, slot, s.archive.scope, revision)
	} else {
		reserved, err = s.db.ReserveScheduledAtRevision(ctx, id, now, slot, s.archive.scope, revision)
	}
	if err != nil {
		return false, fmt.Errorf("reserve scheduled archive: %w", err)
	}
	if !reserved {
		s.recordScheduleSkip(ctx, id, skipReason, now)
		return true, nil // Already reserved, paused, or deliberately skipped after resume.
	}
	s.lastSkipReason = ""
	capture, cancel := context.WithTimeout(ctx, s.archive.effectiveCaptureTimeout())
	digest, substatus, err := s.captureArchiveDetailed(capture, id)
	cancel()
	var failed captureFailure
	if err != nil {
		digest = ""
		failed = logCaptureFailure(id, err)
	}
	cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	finishErr := s.archive.finishStageArchive(cleanup, id, digest, substatus, failed.Reason, time.Now())
	sealed := err == nil && finishErr == nil && digest != ""
	if sealed {
		s.archive.exportLedgerSnapshot(context.WithoutCancel(ctx))
	}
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

func (s *BackupSchedule) recordScheduleSkip(ctx context.Context, id string, reason state.ScheduleSkipReason, now time.Time) {
	if reason == "" {
		return
	}
	s.lastSkipReason = string(reason)
	slog.Info("scheduled backup skipped", "id", id, "reason", reason)
	if reason == state.ScheduleSkipAlreadyUsed {
		return
	}
	if ext, ok := s.db.(scheduledArchiveExtendedStore); ok {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_ = ext.RecordAudit(auditCtx, "scheduled_backup_skipped", string(reason), now)
		cancel()
	}
}

func (s *BackupSchedule) captureArchiveDetailed(ctx context.Context, id string) (string, string, error) {
	if !validArchiveDirectories(s.archive.config) {
		return "", "", errors.New("scheduled capture paths no longer available")
	}
	return s.archive.publishDetailed(ctx, id)
}

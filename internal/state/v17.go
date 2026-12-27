package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const stateV17Schema = `
 ALTER TABLE hosts ADD COLUMN revision INTEGER NOT NULL DEFAULT 1 CHECK(revision >= 1);
 ALTER TABLE domains ADD COLUMN revision INTEGER NOT NULL DEFAULT 1 CHECK(revision >= 1);

 ALTER TABLE stage_archive ADD COLUMN seq INTEGER;
 UPDATE stage_archive SET seq = rowid WHERE seq IS NULL;
 ALTER TABLE stage_archive ADD COLUMN substatus TEXT NOT NULL DEFAULT '' CHECK(substatus IN ('', 'interrupted', 'retired', 'cleanup_warning'));
 ALTER TABLE stage_archive ADD COLUMN reviewed_at TEXT;

 CREATE TABLE manual_stage_control (
  singleton INTEGER PRIMARY KEY CHECK(singleton = 1),
  active_stage_id TEXT NOT NULL CHECK(length(active_stage_id) BETWEEN 1 AND 63),
  updated_at TEXT NOT NULL
 ) STRICT;

 CREATE TABLE rescue_jobs (
  backup_id TEXT NOT NULL CHECK(length(backup_id) BETWEEN 1 AND 63),
  digest TEXT NOT NULL CHECK(length(digest) = 64),
  job_id TEXT NOT NULL CHECK(length(job_id) BETWEEN 1 AND 63),
  destination_id TEXT NOT NULL CHECK(length(destination_id) BETWEEN 1 AND 63),
  profile TEXT NOT NULL CHECK(profile IN ('with-crowdsec', 'without-crowdsec')),
  review_sha256 TEXT NOT NULL CHECK(length(review_sha256) = 64),
  submitted INTEGER NOT NULL CHECK(submitted IN (0, 1)),
  state TEXT NOT NULL DEFAULT '' CHECK(state IN ('', 'prepared', 'failed', 'unconfirmed')),
  reason TEXT NOT NULL DEFAULT '' CHECK(length(reason) <= 64),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (backup_id, digest)
 ) STRICT;

 CREATE TABLE observations (
  kind TEXT NOT NULL CHECK(kind IN ('dns', 'provider', 'preflight')),
  target_id INTEGER NOT NULL CHECK(target_id > 0),
  observed_at TEXT NOT NULL,
  fingerprint TEXT NOT NULL CHECK(length(fingerprint) = 64),
  status TEXT NOT NULL CHECK(length(status) BETWEEN 1 AND 32),
  summary TEXT NOT NULL DEFAULT '' CHECK(length(summary) <= 4096),
  PRIMARY KEY (kind, target_id)
 ) STRICT;

 CREATE TABLE cutover_approvals (
  approval_id TEXT PRIMARY KEY CHECK(length(approval_id) BETWEEN 16 AND 64),
  draft_revision INTEGER NOT NULL CHECK(draft_revision >= 1),
  plan_sha256 TEXT NOT NULL CHECK(length(plan_sha256) = 64),
  archive_sha256 TEXT NOT NULL CHECK(length(archive_sha256) = 64),
  approved_at INTEGER NOT NULL CHECK(approved_at > 0),
  expires_at INTEGER NOT NULL CHECK(expires_at > approved_at AND expires_at - approved_at <= 1800),
  consumed_at INTEGER
 ) STRICT;

 CREATE TABLE webhook_outbox (
  audit_id INTEGER PRIMARY KEY CHECK(audit_id > 0),
  receiver TEXT NOT NULL,
  occurred_at TEXT NOT NULL,
  action TEXT NOT NULL,
  subject TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts >= 0),
  next_attempt_at INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'inflight', 'delivered', 'failed'))
 ) STRICT;

 ALTER TABLE schedule_pause ADD COLUMN boot_at_ms INTEGER NOT NULL DEFAULT 0 CHECK(boot_at_ms >= 0);

 ALTER TABLE audit_history RENAME TO audit_history_v16;
 CREATE TABLE audit_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  occurred_at TEXT NOT NULL,
  action TEXT NOT NULL CHECK(action IN (
   'settings_updated','host_added','host_updated','host_deleted','domain_added','domain_updated','domain_deleted',
   'rehearsal_saved','backup_sealed','backup_unconfirmed','backup_interrupted',
   'scheduled_backup_sealed','scheduled_backup_unconfirmed','scheduled_backup_skipped','backup_stale',
   'backup_exported','archive_protection_changed','archive_quarantined','archive_returned','quarantine_deleted',
   'archive_retired','recovery_receipt_recorded','rescue_stage_approved',
   'schedule_paused','schedule_resumed','schedule_cadence_changed',
   'release_update_available','release_check_unavailable','cutover_approved'
  )),
  subject TEXT NOT NULL DEFAULT '' CHECK(length(subject) <= 128)
 ) STRICT;
 INSERT INTO audit_history (id, occurred_at, action, subject)
  SELECT id, occurred_at, action, '' FROM audit_history_v16 ORDER BY id;
 DROP TABLE audit_history_v16;
 PRAGMA user_version = 17;
`

var allowedAuditActions = map[string]bool{
	"settings_updated":             true,
	"host_added":                   true,
	"host_updated":                 true,
	"host_deleted":                 true,
	"domain_added":                 true,
	"domain_updated":               true,
	"domain_deleted":               true,
	"rehearsal_saved":              true,
	"backup_sealed":                true,
	"backup_unconfirmed":           true,
	"backup_interrupted":           true,
	"scheduled_backup_sealed":      true,
	"scheduled_backup_unconfirmed": true,
	"scheduled_backup_skipped":     true,
	"backup_stale":                 true,
	"backup_exported":              true,
	"archive_protection_changed":   true,
	"archive_quarantined":          true,
	"archive_returned":             true,
	"quarantine_deleted":           true,
	"archive_retired":              true,
	"recovery_receipt_recorded":    true,
	"rescue_stage_approved":        true,
	"schedule_paused":              true,
	"schedule_resumed":             true,
	"schedule_cadence_changed":     true,
	"release_update_available":     true,
	"release_check_unavailable":    true,
	"cutover_approved":             true,
	"pangolin_upgrade_started":     true,
	"pangolin_upgrade_finished":    true,
	"migration_started":            true,
	"migration_finished":           true,
	"host_prerequisites_missing":   true,
}

var webhookNotifyActions = map[string]bool{
	"backup_sealed":                true,
	"backup_unconfirmed":           true,
	"backup_interrupted":           true,
	"scheduled_backup_sealed":      true,
	"scheduled_backup_unconfirmed": true,
	"scheduled_backup_skipped":     true,
	"backup_stale":                 true,
	"archive_quarantined":          true,
	"quarantine_deleted":           true,
	"recovery_receipt_recorded":    true,
	"rescue_stage_approved":        true,
	"schedule_paused":              true,
	"schedule_resumed":             true,
	"release_update_available":     true,
	"release_check_unavailable":    true,
	"pangolin_upgrade_finished":    true,
	"migration_started":            true,
	"migration_finished":           true,
	"host_prerequisites_missing":   true,
}

// NotifyActions lists, in a stable order, the audit events the notification
// worker sends. webhookNotifyActions is the one registry: the outbox, the
// catch-up after a missing queue and the delivery status all read it.
func NotifyActions() []string {
	actions := make([]string, 0, len(webhookNotifyActions))
	for action := range webhookNotifyActions {
		actions = append(actions, action)
	}
	slices.Sort(actions)
	return actions
}

// notifyActionSQL is NotifyActions as a SQL list of literals. Every action
// is a fixed lowercase identifier, checked below, so it cannot carry quotes.
var notifyActionSQL = func() string {
	quoted := make([]string, 0, len(webhookNotifyActions))
	for _, action := range NotifyActions() {
		for _, r := range action {
			if (r < 'a' || r > 'z') && r != '_' {
				panic("notification action is not a plain identifier: " + action)
			}
		}
		quoted = append(quoted, "'"+action+"'")
	}
	return strings.Join(quoted, ",")
}()

func ValidAuditAction(action string) bool { return allowedAuditActions[action] }

// RecordAudit writes one redacted lifecycle event outside an existing domain transaction.
func (s *Store) RecordAudit(ctx context.Context, action, subject string, at time.Time) (resultErr error) {
	if !allowedAuditActions[action] || !validAuditSubject(subject) {
		return errors.New("invalid audit event")
	}
	if at.IsZero() {
		at = time.Now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin audit event: %w", err)
	}
	defer finishTx(tx, &resultErr)
	if err := s.writeAuditSubjectAt(ctx, tx, action, subject, at); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit audit event: %w", err)
	}
	return nil
}

func validAuditSubject(subject string) bool {
	if len(subject) > 128 {
		return false
	}
	return validPreference(subject, 128)
}

func (s *Store) auditLimit() int {
	if s != nil && s.historyLimit > 0 {
		return s.historyLimit
	}
	return maxHistory
}

// CheckAuditRetention reports whether limit is an allowed audit row cap
// (between 100 and 10000), so check-config refuses what startup refuses.
func CheckAuditRetention(limit int) error {
	if limit < 100 || limit > 10000 {
		return errors.New("audit retention must be between 100 and 10000 events")
	}
	return nil
}

// SetAuditRetention configures the persistent audit row cap (between 100 and 10000).
func (s *Store) SetAuditRetention(limit int) error {
	if err := CheckAuditRetention(limit); err != nil {
		return err
	}
	s.historyLimit = limit
	return nil
}

// HistoryPage returns newest entries first with optional cursor pagination and action filter.
func (s *Store) HistoryPage(ctx context.Context, beforeID int64, action string, limit int) (entries []Entry, hasMore bool, resultErr error) {
	if limit <= 0 {
		return nil, false, ErrInvalidLimit
	}
	if action != "" && !allowedAuditActions[action] {
		return []Entry{}, false, nil
	}
	capLimit := min(limit, s.auditLimit())
	query := "SELECT id, occurred_at, action, subject FROM audit_history WHERE (? <= 0 OR id < ?) AND (? = '' OR action = ?) ORDER BY id DESC LIMIT ?"
	rows, err := s.db.QueryContext(ctx, query, beforeID, beforeID, action, action, capLimit+1)
	if err != nil {
		return nil, false, fmt.Errorf("list paged audit history: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			entries = nil
			resultErr = errors.Join(resultErr, fmt.Errorf("close paged audit history: %w", err))
		}
	}()
	entries = make([]Entry, 0)
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(&entry.ID, &entry.At, &entry.Action, &entry.Subject); err != nil {
			return nil, false, fmt.Errorf("read paged audit event: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("read paged audit history: %w", err)
	}
	if len(entries) > capLimit {
		hasMore = true
		entries = entries[:capLimit]
	}
	return entries, hasMore, nil
}

// SweepInterruptedArchives marks leftover 'reserved' attempts from a previous
// controller process as interrupted so operators can inspect and move on (B-8).
func (s *Store) SweepInterruptedArchives(ctx context.Context, now time.Time) (int, error) {
	if now.IsZero() {
		now = time.Now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin interrupted archive sweep: %w", err)
	}
	var resultErr error
	defer finishTx(tx, &resultErr)

	rows, err := tx.QueryContext(ctx, "SELECT stage_id FROM stage_archive WHERE status = 'reserved' ORDER BY rowid")
	if err != nil {
		return 0, fmt.Errorf("query interrupted archives: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `
		 UPDATE stage_archive SET status = 'unconfirmed', substatus = 'interrupted', finished_at = ?
		 WHERE stage_id = ? AND status = 'reserved'
		`, stamp, id); err != nil {
			return 0, fmt.Errorf("mark interrupted archive %s: %w", id, err)
		}
		if err := s.writeAuditSubjectAt(ctx, tx, "backup_interrupted", "", now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit interrupted archive sweep: %w", err)
	}
	return len(ids), nil
}

// ActiveManualStageID returns the current allocated manual stage ID or the configured base ID.
func (s *Store) ActiveManualStageID(ctx context.Context, baseID string) (string, error) {
	if baseID == "" {
		return "", nil
	}
	var active string
	err := s.db.QueryRowContext(ctx, "SELECT active_stage_id FROM manual_stage_control WHERE singleton = 1").Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return baseID, nil
	}
	if err != nil {
		return "", fmt.Errorf("read active manual stage ID: %w", err)
	}
	if !ValidStageID(active) || IsScheduledArchiveID(active) {
		return baseID, nil
	}
	return active, nil
}

// AllocateManualStageID issues a fresh per-attempt manual stage ID once the
// current stage ID has finished (sealed) or been explicitly reviewed (H-4).
func (s *Store) AllocateManualStageID(ctx context.Context, baseID string, now time.Time) (_ string, resultErr error) {
	if !ValidStageID(baseID) || IsScheduledArchiveID(baseID) {
		return "", errors.New("invalid manual stage enrollment")
	}
	if now.IsZero() {
		now = time.Now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin manual stage allocation: %w", err)
	}
	defer finishTx(tx, &resultErr)

	current := baseID
	err = tx.QueryRowContext(ctx, "SELECT active_stage_id FROM manual_stage_control WHERE singleton = 1").Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read current manual stage ID: %w", err)
	}
	var status string
	var reviewed sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT status, reviewed_at FROM stage_archive WHERE stage_id = ?", current).Scan(&status, &reviewed)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Current ID has not been used yet; return it directly without wasting an ID.
		return current, nil
	case err != nil:
		return "", fmt.Errorf("check current manual stage status: %w", err)
	case status == "reserved":
		return "", errors.New("current manual backup is still running")
	case status == "unconfirmed" && !reviewed.Valid:
		return "", errors.New("mark the unconfirmed attempt reviewed before allocating a new manual stage")
	}

	prefix := baseID
	if len(prefix) > 38 {
		prefix = prefix[:38]
	}
	stamp := now.UTC().Format("20060102-150405")
	nextID := fmt.Sprintf("manual-%s-%s", prefix, stamp)
	for suffix := 2; suffix <= 99; suffix++ {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM stage_archive WHERE stage_id = ?)", nextID).Scan(&exists); err != nil {
			return "", err
		}
		if !exists && nextID != current {
			break
		}
		nextID = fmt.Sprintf("manual-%s-%s-%d", prefix, stamp, suffix)
	}
	if !ValidStageID(nextID) || IsScheduledArchiveID(nextID) {
		return "", errors.New("could not construct valid manual stage ID")
	}
	if _, err := tx.ExecContext(ctx, `
	 INSERT INTO manual_stage_control (singleton, active_stage_id, updated_at) VALUES (1, ?, ?)
	 ON CONFLICT(singleton) DO UPDATE SET active_stage_id = excluded.active_stage_id, updated_at = excluded.updated_at
	`, nextID, now.UTC().Format(time.RFC3339Nano)); err != nil {
		return "", fmt.Errorf("save manual stage ID: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit manual stage allocation: %w", err)
	}
	return nextID, nil
}

// AcknowledgeStageArchive marks an unconfirmed or interrupted attempt as reviewed by the operator (H-4).
func (s *Store) AcknowledgeStageArchive(ctx context.Context, id string, now time.Time) error {
	if !ValidStageID(id) {
		return errors.New("invalid stage ID")
	}
	if now.IsZero() {
		now = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `
	 UPDATE stage_archive SET reviewed_at = coalesce(reviewed_at, ?)
	 WHERE stage_id = ? AND status = 'unconfirmed'
	`, now.UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return fmt.Errorf("acknowledge archive attempt: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("archive attempt cannot be marked reviewed")
	}
	return nil
}

// RetireMissingArchive marks a sealed ledger row whose vault & quarantine files
// are confirmed absent as retired so retention can proceed cleanly (M-7).
func (s *Store) RetireMissingArchive(ctx context.Context, id, scope, digest string, now time.Time) (resultErr error) {
	if !ValidStageID(id) || !archiveDigestPattern.MatchString(scope) || !archiveDigestPattern.MatchString(digest) {
		return errors.New("invalid archive identity")
	}
	if now.IsZero() {
		now = time.Now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin retire missing archive: %w", err)
	}
	defer finishTx(tx, &resultErr)
	res, err := tx.ExecContext(ctx, `
	 UPDATE stage_archive SET substatus = 'retired', reviewed_at = ?
	 WHERE stage_id = ? AND retention_scope = ? AND ciphertext_sha256 = ? AND status = 'sealed' AND substatus != 'retired'
	   AND NOT EXISTS (SELECT 1 FROM stage_archive_protection p WHERE p.stage_id = stage_archive.stage_id)
	`, now.UTC().Format(time.RFC3339Nano), id, scope, digest)
	if err != nil {
		return fmt.Errorf("retire missing archive: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("archive cannot be retired or is protected")
	}
	if err := s.writeAuditSubjectAt(ctx, tx, "archive_retired", "", now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit retired archive: %w", err)
	}
	return nil
}

type RescueJobRecord struct {
	BackupID         string `json:"backupId"`
	CiphertextSHA256 string `json:"ciphertextSHA256"`
	JobID            string `json:"jobId"`
	DestinationID    string `json:"destinationId"`
	Profile          string `json:"profile"`
	ReviewSHA256     string `json:"reviewSha256"`
	Submitted        bool   `json:"submitted"`
	State            string `json:"state,omitempty"`
	Reason           string `json:"reason,omitempty"`
	UpdatedAt        string `json:"updatedAt"`
}

func (s *Store) SaveRescueJob(ctx context.Context, job RescueJobRecord, now time.Time) error {
	if !ValidStageID(job.BackupID) || !archiveDigestPattern.MatchString(job.CiphertextSHA256) ||
		!ValidStageID(job.JobID) || !ValidStageID(job.DestinationID) || !archiveDigestPattern.MatchString(job.ReviewSHA256) ||
		(job.Profile != "with-crowdsec" && job.Profile != "without-crowdsec") {
		return errors.New("invalid rescue job record")
	}
	if now.IsZero() {
		now = time.Now()
	}
	submitted := 0
	if job.Submitted {
		submitted = 1
	}
	_, err := s.db.ExecContext(ctx, `
	 INSERT INTO rescue_jobs (backup_id, digest, job_id, destination_id, profile, review_sha256, submitted, state, reason, updated_at)
	 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	 ON CONFLICT(backup_id, digest) DO UPDATE SET
	  job_id = excluded.job_id, destination_id = excluded.destination_id, profile = excluded.profile,
	  review_sha256 = excluded.review_sha256, submitted = excluded.submitted, state = excluded.state,
	  reason = excluded.reason, updated_at = excluded.updated_at
	`, job.BackupID, job.CiphertextSHA256, job.JobID, job.DestinationID, job.Profile, job.ReviewSHA256,
		submitted, job.State, job.Reason, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("save rescue job: %w", err)
	}
	return nil
}

func (s *Store) ReadRescueJob(ctx context.Context, backupID, digest string) (*RescueJobRecord, error) {
	if !ValidStageID(backupID) || !archiveDigestPattern.MatchString(digest) {
		return nil, nil
	}
	var job RescueJobRecord
	var submitted int
	err := s.db.QueryRowContext(ctx, `
	 SELECT backup_id, digest, job_id, destination_id, profile, review_sha256, submitted, state, reason, updated_at
	 FROM rescue_jobs WHERE backup_id = ? AND digest = ?
	`, backupID, digest).Scan(&job.BackupID, &job.CiphertextSHA256, &job.JobID, &job.DestinationID,
		&job.Profile, &job.ReviewSHA256, &submitted, &job.State, &job.Reason, &job.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read rescue job: %w", err)
	}
	job.Submitted = submitted == 1
	return &job, nil
}

func (s *Store) DeleteRescueJob(ctx context.Context, backupID, digest, jobID string) error {
	if !ValidStageID(backupID) || !archiveDigestPattern.MatchString(digest) {
		return errors.New("invalid rescue job target")
	}
	_, err := s.db.ExecContext(ctx, `
	 DELETE FROM rescue_jobs WHERE backup_id = ? AND digest = ? AND (? = '' OR job_id = ?)
	`, backupID, digest, jobID, jobID)
	if err != nil {
		return fmt.Errorf("delete rescue job: %w", err)
	}
	return nil
}

package state

// stateV18Schema widens the audit action list so managed upgrades,
// migrations and missing host prerequisites reach Activity and webhooks.
const stateV18Schema = `
 ALTER TABLE audit_history RENAME TO audit_history_v17;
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
   'release_update_available','release_check_unavailable','cutover_approved',
   'pangolin_upgrade_started','pangolin_upgrade_finished','migration_started','migration_finished',
   'host_prerequisites_missing'
  )),
  subject TEXT NOT NULL DEFAULT '' CHECK(length(subject) <= 128)
 ) STRICT;
 INSERT INTO audit_history (id, occurred_at, action, subject)
  SELECT id, occurred_at, action, subject FROM audit_history_v17 ORDER BY id;
 DROP TABLE audit_history_v17;
 PRAGMA user_version = 18;
`

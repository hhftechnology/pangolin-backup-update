package state

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// CaptureFailures are the reasons a backup attempt can record when it ends
// unconfirmed. Each is a fixed category with no detail from the VPS, so it is
// safe to show in the dashboard and send in a notification.
var CaptureFailures = []string{
	"busy", "enrollment_changed", "host_key", "connection", "prerequisites",
	"database", "stack_files", "size_limit", "timeout", "seal", "unknown",
}

// ValidCaptureFailure reports whether reason is one of CaptureFailures.
func ValidCaptureFailure(reason string) bool { return slices.Contains(CaptureFailures, reason) }

// stateV21Schema records why an attempt ended unconfirmed. An empty value
// means it sealed, is still running, was interrupted, or predates v21.
const stateV21Schema = `
 ALTER TABLE stage_archive ADD COLUMN failure TEXT NOT NULL DEFAULT '' CHECK(failure IN (
  '', 'busy', 'enrollment_changed', 'host_key', 'connection', 'prerequisites',
  'database', 'stack_files', 'size_limit', 'timeout', 'seal', 'unknown'
 ));
`

func upgradeToV21(ctx context.Context, tx *sql.Tx) error {
	var present int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('stage_archive') WHERE name = 'failure'").Scan(&present); err != nil {
		return fmt.Errorf("check stage archive failure column: %w", err)
	}
	if present == 0 {
		if _, err := tx.ExecContext(ctx, stateV21Schema); err != nil {
			return fmt.Errorf("upgrade state schema to v21: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 21"); err != nil {
		return fmt.Errorf("mark state schema v21: %w", err)
	}
	return nil
}

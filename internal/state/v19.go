package state

import (
	"context"
	"database/sql"
	"fmt"
)

// stateV19Schema stores where each VPS keeps its Pangolin Compose project.
// An empty path means the standard /opt/pangolin.
const stateV19Schema = `
 ALTER TABLE hosts ADD COLUMN stack_path TEXT NOT NULL DEFAULT '' CHECK(
  stack_path = '' OR (length(stack_path) BETWEEN 3 AND 200 AND substr(stack_path, 1, 1) = '/')
 );
`

func upgradeToV19(ctx context.Context, tx *sql.Tx) error {
	var present int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('hosts') WHERE name = 'stack_path'").Scan(&present); err != nil {
		return fmt.Errorf("check host stack path column: %w", err)
	}
	if present == 0 {
		if _, err := tx.ExecContext(ctx, stateV19Schema); err != nil {
			return fmt.Errorf("upgrade state schema to v19: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 19"); err != nil {
		return fmt.Errorf("mark state schema v19: %w", err)
	}
	return nil
}

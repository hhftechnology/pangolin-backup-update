package controller

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/hhftechnology/pangolin-backup-update/internal/migration"
	"github.com/hhftechnology/pangolin-backup-update/internal/notices"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// ValidateManagedOptions runs the same checks that NewManaged makes on the
// controller environment, against a throwaway state store, and starts no
// worker. The controller calls it before it opens its state, and
// check-config calls it too, so the two can never disagree.
func ValidateManagedOptions(web fs.FS, defaults Overview, token, origin string, opts ManagedOptions) (result error) {
	if _, err := parseEnrollments(opts.Inventory.EnrollmentsJSON); err != nil {
		return err
	}
	if err := notices.ValidateOptions(opts.Receiver); err != nil {
		return err
	}
	if opts.Inventory.MoveChecksJSON != "" && !validMoveChecksShape(opts.Inventory.MoveChecksJSON) {
		return errors.New("PABU_MOVE_CHECKS must be the JSON route roster with a dashboard and 1 to 8 routes")
	}
	// Next to the real state: the controller image has a read-only root
	// and no writable /tmp, but its state folder is writable.
	parent := ""
	if opts.StatePath != "" {
		parent = filepath.Dir(opts.StatePath)
	}
	dir, err := os.MkdirTemp(parent, ".pabu-config-check-")
	if err != nil && parent != "" {
		dir, err = os.MkdirTemp("", ".pabu-config-check-")
	}
	if err != nil {
		return errors.New("could not create a temporary directory to check the configuration")
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			result = errors.Join(result, errors.New("could not remove the temporary configuration check"))
		}
	}()
	db, err := state.Open(filepath.Join(dir, "check.sqlite"))
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	o := opts.Inventory
	if o.BackupSchedule, err = NewBackupSchedule(opts.Schedule); err != nil {
		return err
	}
	if o.AutomaticUpdate, err = NewAutomaticUpdate(opts.Version, db); err != nil {
		return err
	}
	o.NotificationDrafts = nil
	_, err = WithSettings(web, defaults, token, origin, db, o)
	return err
}

// validMoveChecksShape checks the route roster's form. Its fit with a saved
// rehearsal draft is checked when a move is planned.
func validMoveChecksShape(raw string) bool {
	var checks moveChecks
	return len(raw) <= migration.MaxRouteRosterBytes &&
		jsonv2.Unmarshal([]byte(raw), &checks, jsonv2.RejectUnknownMembers(true)) == nil &&
		checks.Dashboard != "" && len(checks.Routes) > 0 && len(checks.Routes) <= 8
}

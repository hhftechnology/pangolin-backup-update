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
// controller environment and the worker settings saved in Settings, against
// a throwaway state store, and starts no worker. The controller calls it
// before it opens its state, and check-config calls it too, so the two can
// never disagree.
func ValidateManagedOptions(web fs.FS, defaults Overview, token, origin string, opts ManagedOptions) (result error) {
	if _, err := parseEnrollments(opts.Inventory.EnrollmentsJSON); err != nil {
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
	// The managed archive folders must be canonical, so resolve a system
	// temporary directory that sits behind a link.
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	config, receiver, err := savedWorkerConfig(opts)
	if err != nil {
		return err
	}
	// Check the receiver startup will enroll: a saved selection replaces
	// the environment's, so a stale environment file there is unused.
	if err := notices.ValidateOptions(receiver); err != nil {
		return err
	}
	// A saved SSH source gets its managed archive folders inside the
	// throwaway directory, never beside the live state.
	paths := func(name string) string { return filepath.Join(dir, "managed-"+name) }
	if err := makeManagedDirectories(config, paths); err != nil {
		return err
	}
	db, err := state.Open(filepath.Join(dir, "check.sqlite"))
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, db.Close()) }()
	o, schedule, version := effectiveWorkerOptions(opts, config, paths)
	if o.BackupSchedule, err = NewBackupSchedule(schedule); err != nil {
		return err
	}
	if o.AutomaticUpdate, err = NewAutomaticUpdate(version, db); err != nil {
		return err
	}
	o.NotificationDrafts = nil
	_, err = WithSettings(web, defaults, token, origin, db, o)
	return err
}

// savedWorkerConfig reads the saved worker settings and the effective
// notification receiver as startup does. The controller opens its private
// storage only after this check, so open it here read-only; when it cannot
// be opened, startup goes on without it, and loadWorkerConfig refuses if a
// saved selection exists, so the environment receiver is then the one used.
func savedWorkerConfig(opts ManagedOptions) (_ workerConfig, _ notices.Options, result error) {
	d := opts.Inventory.NotificationDrafts
	if d == nil && opts.StatePath != "" {
		if opened, err := notices.OpenNotificationDrafts(opts.StatePath); err == nil {
			d = opened
			defer func() { result = errors.Join(result, opened.Close()) }()
		}
	}
	config, err := loadWorkerConfig(d, opts.StatePath)
	if err != nil {
		return workerConfig{}, notices.Options{}, err
	}
	receiver := opts.Receiver
	if d != nil {
		if receiver, _, err = d.EffectiveReceiver(opts.Receiver); err != nil {
			return workerConfig{}, notices.Options{}, err
		}
	}
	return config, receiver, nil
}

// validMoveChecksShape checks the route roster's form. Its fit with a saved
// rehearsal draft is checked when a move is planned.
func validMoveChecksShape(raw string) bool {
	var checks moveChecks
	return len(raw) <= migration.MaxRouteRosterBytes &&
		jsonv2.Unmarshal([]byte(raw), &checks, jsonv2.RejectUnknownMembers(true)) == nil &&
		checks.Dashboard != "" && len(checks.Routes) > 0 && len(checks.Routes) <= 8
}

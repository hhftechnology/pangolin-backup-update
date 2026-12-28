package notices

import (
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// notice is what an alert says about one event. Every field comes from
// these fixed tables, never from an audit subject, so nothing from a VPS,
// a path or a hostname reaches the receiver. The only subject values used
// are allowlisted codes: a failed backup's reason, an upgrade's final state
// and a move's outcome.
type notice struct {
	Title   string
	Result  string // succeeded, failed, rolled_back or unknown; completion events only
	Outcome string // the allowlisted outcome code, when there is one
	Detail  string
	Next    string
}

const nothingToDo = "Nothing to do."

var noticeCatalog = map[string]notice{
	"backup_sealed":                {Title: "Backup sealed", Next: nothingToDo},
	"backup_unconfirmed":           {Title: "Backup not confirmed", Next: "Open Backups to see what happened, then back up again."},
	"backup_interrupted":           {Title: "Backup interrupted", Next: "Open Backups, acknowledge the interrupted attempt, then back up again."},
	"scheduled_backup_sealed":      {Title: "Scheduled backup sealed", Next: nothingToDo},
	"scheduled_backup_unconfirmed": {Title: "Scheduled backup not confirmed", Next: "Open Backups to see what happened. The next scheduled backup runs as planned."},
	"scheduled_backup_skipped":     {Title: "Scheduled backup skipped", Next: "Open Backups to see why the slot was skipped. The next slot runs as planned."},
	"backup_stale":                 {Title: "No recent backup", Next: "Open Backups and run a backup, then check the schedule and the backup VPS."},
	"archive_quarantined":          {Title: "Backup moved to quarantine", Next: "Review the quarantined backup in Backups."},
	"quarantine_deleted":           {Title: "Quarantined backup deleted", Next: "If you did not delete it, check Activity on the controller."},
	"recovery_receipt_recorded":    {Title: "Recovery rehearsal receipt recorded", Next: nothingToDo},
	"rescue_stage_approved":        {Title: "Rescue staging approved", Next: "Follow the staging job in Backups."},
	"schedule_paused":              {Title: "Backup schedule paused", Next: "Resume the schedule in Backups when you are ready."},
	"schedule_resumed":             {Title: "Backup schedule resumed", Next: nothingToDo},
	"release_update_available":     {Title: "Pangolin update available", Next: "Review the update on the Updates page."},
	"release_check_unavailable":    {Title: "Pangolin release check unavailable", Next: "Check the controller's internet access. It checks again on its own."},
	"pangolin_upgrade_finished":    {Title: "Pangolin update finished", Result: "unknown", Detail: "The result is not known.", Next: "Check Pangolin on the VPS and the Updates page."},
	"migration_started":            {Title: "VPS move started", Next: "Leave both VPSs and DNS alone until the move finishes."},
	"migration_finished":           {Title: "VPS move finished", Result: "unknown", Detail: "The result is not known.", Next: "Check both VPSs and DNS before doing anything else."},
	"host_prerequisites_missing":   {Title: "VPS prerequisites missing", Next: "Run Check prerequisites in Hosts & DNS and install what it lists."},
}

// The reason codes a failed backup records, with what to do next. The
// stored size_limit does not say which limit failed (archive bytes, 1000
// files and folders, or 64 MiB of database over SSH), so its text names each
// and asserts none, as the dashboard does.
var backupReasonNext = map[string]string{
	"busy":               "Wait for the update or move to finish, then back up again.",
	"enrollment_changed": "Review the VPS in Hosts & DNS, then turn backups on again in Settings.",
	"host_key":           "Check the host fingerprint on the VPS console. If the server was not rebuilt, stop and find out why.",
	"connection":         "Check that the VPS is reachable, then run Check prerequisites in Hosts & DNS.",
	"prerequisites":      "Run Check prerequisites in Hosts & DNS, install what it lists, then back up again.",
	"database":           "Run Check prerequisites and check that Pangolin's database is readable by the backup user or helper.",
	"stack_files":        "Check that docker-compose.yml and config/config.yml exist in the Pangolin folder, then back up again.",
	"size_limit":         "The backup is over one of its size limits. If it is over the archive size limit, raise PABU_MAX_ARCHIVE_MB (up to 2048) or remove large files from the Pangolin config folder. A backup also holds at most 1000 files and folders, and a backup over SSH carries at most 64 MiB of database, which PABU_MAX_ARCHIVE_MB does not change: for those, remove files that are not needed or make the database smaller, for example by pruning old logs in Pangolin.",
	"timeout":            "Check the VPS's connection and load, then back up again.",
	"seal":               "Check free space and permissions of the vault folder, then back up again.",
	"unknown":            "Check Activity and the controller logs, then back up again.",
}

var upgradeOutcomes = map[string]notice{
	"updated":               {Result: "succeeded", Detail: "Pangolin was updated.", Next: nothingToDo},
	"rolled_back":           {Result: "rolled_back", Detail: "The update failed, and Pangolin was rolled back to the version it ran before.", Next: "Check the failed step on the Updates page before trying again."},
	"rollback_failed":       {Result: "failed", Detail: "The update failed, and so did the rollback.", Next: "Open the Updates page now and follow the recovery steps. Pangolin may be down."},
	"recovery_required":     {Result: "failed", Detail: "The update stopped in a state that needs recovery.", Next: "Open the Updates page now and follow the recovery steps. Pangolin may be down."},
	"connection_failed":     {Result: "failed", Detail: "The controller could not reach the VPS. Nothing was changed.", Next: "Check the VPS's SSH access, then try again."},
	"prerequisites_missing": {Result: "failed", Detail: "The VPS is missing something updates need. Nothing was changed.", Next: "Run Check prerequisites in Hosts & DNS, then try again."},
	"preflight_failed":      {Result: "failed", Detail: "The pre-update checks failed. Nothing was changed.", Next: "Check the failed step on the Updates page, then try again."},
	"backup_failed":         {Result: "failed", Detail: "The pre-update backup failed. Nothing was changed.", Next: "Check free space on the VPS, then try again."},
	"release_rejected":      {Result: "failed", Detail: "The release did not pass its checks. Nothing was changed.", Next: "Check the Updates page before trying again."},
	"unknown":               {Result: "unknown", Detail: "The result is not known.", Next: "Check Pangolin on the VPS and the Updates page."},
}

// A move records check-destination before it starts the destination, so a
// failed start or a lost reply also ends there: startup is unconfirmed.
var moveOutcomes = map[string]notice{
	"complete":          {Result: "succeeded", Detail: "The destination serves Pangolin and the source is stopped.", Next: "Check routes, Newt connections and protection, then update the inventory and backup target."},
	"restored":          {Result: "rolled_back", Detail: "The move did not finish, and the source is running again. DNS was not changed.", Next: "Check the move's report before trying again."},
	"unchanged":         {Result: "failed", Detail: "The checks before the move failed. Nothing was changed.", Next: "Check the reported requirement, then review the move again."},
	"check-source":      {Result: "failed", Detail: "The move stopped with the source down. DNS was not changed.", Next: "Check the source now. Restart it only after confirming the destination is offline."},
	"check-destination": {Result: "failed", Detail: "The move stopped after destination startup was attempted; whether the destination started is unconfirmed. DNS was not changed.", Next: "Keep the source stopped, check the destination, and stop it before restarting the source."},
	"check-writers":     {Result: "failed", Detail: "The controller could not confirm that the source stopped.", Next: "Stop writes on both VPSs now, then check data and every DNS record before serving from one VPS."},
	"check-dns":         {Result: "failed", Detail: "The destination is running, but DNS does not point to it everywhere.", Next: "Keep the source stopped and check each DNS record."},
	"interrupted":       {Result: "unknown", Detail: "A controller restart interrupted the move.", Next: "Check both VPSs and DNS before doing anything else."},
}

// describe builds the alert text for an audit entry.
func describe(entry state.Entry) notice {
	n, ok := noticeCatalog[entry.Action]
	if !ok {
		return notice{Title: "Pangolin Backup event", Next: "Check Activity on the controller."}
	}
	code, _, _ := strings.Cut(entry.Subject, " ")
	switch entry.Action {
	case "backup_unconfirmed", "scheduled_backup_unconfirmed":
		if state.ValidCaptureFailure(entry.Subject) {
			n.Outcome, n.Next = entry.Subject, backupReasonNext[entry.Subject]
		}
	case "pangolin_upgrade_finished":
		if o, ok := upgradeOutcomes[code]; ok {
			n.Result, n.Outcome, n.Detail, n.Next = o.Result, code, o.Detail, o.Next
		}
	case "migration_finished":
		if o, ok := moveOutcomes[code]; ok {
			n.Result, n.Outcome, n.Detail, n.Next = o.Result, code, o.Detail, o.Next
		}
	}
	return n
}

// text is the one-line message chat presets show.
func (n notice) text(action, at string) string {
	parts := []string{"Pangolin Backup: " + n.Title + " (" + action + ")."}
	if n.Detail != "" {
		parts = append(parts, n.Detail)
	}
	if n.Next != "" && n.Next != nothingToDo {
		parts = append(parts, "Next: "+n.Next)
	}
	return strings.Join(parts, " ") + " (" + at + ")"
}

package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostssh"
)

// Steps of a managed capture. Each wraps the step's own error, so the
// recorded reason names the step without copying text from the VPS.
var (
	errCaptureBusy       = errors.New("host operation busy")
	errCaptureEnrollment = errors.New("VPS enrollment changed")
	errCaptureProbe      = errors.New("backup prerequisite check did not finish")
	errCapturePrereq     = errors.New("backup prerequisites missing")
	errCaptureDatabase   = errors.New("database snapshot failed")
	errCaptureSize       = errors.New("backup exceeds the archive size limit")
	// errCaptureRemoteSize is the VPS's own 64 MiB snapshot limit.
	errCaptureRemoteSize = fmt.Errorf("the VPS database is larger than the 64 MiB a backup over SSH carries: %w", errCaptureSize)
	errCaptureSeal       = errors.New("encrypted archive could not be written")
)

// captureFailure is what the dashboard and notifications say about a failed
// attempt: a fixed reason code, what happened, and what to do next.
type captureFailure struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
	Next    string `json:"nextStep"`
}

var captureFailures = map[string]captureFailure{
	"busy":               {Message: "Another VPS operation was running, so the backup did not start.", Next: "Wait for the update or move to finish, then back up again."},
	"enrollment_changed": {Message: "The VPS profile or its SSH enrollment changed after backups were turned on.", Next: "Review the VPS in Hosts & DNS, then turn backups on again in Settings."},
	"host_key":           {Message: "The VPS showed a host key that does not match its saved fingerprint.", Next: "Check the fingerprint on the VPS console. If the server was not rebuilt, stop and find out why."},
	"connection":         {Message: "The controller could not sign in to the VPS or finish its prerequisite check.", Next: "Check that the VPS is reachable, then run Check prerequisites in Hosts & DNS."},
	"prerequisites":      {Message: "The VPS is missing something backups need.", Next: "Run Check prerequisites in Hosts & DNS, install what it lists, then back up again."},
	"database":           {Message: "The Pangolin database snapshot could not be read or failed its integrity check.", Next: "Run Check prerequisites, and check that Pangolin's SQLite database is readable by the backup user or helper."},
	"stack_files":        {Message: "The Pangolin folder files (Compose file, .env and config) could not be copied.", Next: "Check that docker-compose.yml and config/config.yml exist in the saved Pangolin folder, then back up again."},
	"size_limit":         {Message: "The backup is larger than the archive size limit.", Next: "Raise PABU_MAX_ARCHIVE_MB (up to 2048), or remove large files from the Pangolin config folder. A backup over SSH also carries at most 64 MiB of database."},
	"timeout":            {Message: "The backup took longer than the capture time limit.", Next: "Check the VPS's connection and load, then back up again."},
	"seal":               {Message: "The encrypted archive could not be written to the vault.", Next: "Check free space and permissions of the vault folder, then back up again."},
	"unknown":            {Message: "The backup did not finish.", Next: "Check Activity and the controller logs, then back up again."},
}

// classifyCapture names why an attempt failed. Order matters: a timeout or
// host key mismatch can surface inside any step.
func classifyCapture(err error) captureFailure {
	reason := "unknown"
	switch {
	case err == nil:
		return captureFailure{}
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, hostssh.ErrHostKey):
		reason = "host_key"
	case errors.Is(err, errCaptureBusy):
		reason = "busy"
	case errors.Is(err, errCaptureEnrollment):
		reason = "enrollment_changed"
	case errors.Is(err, errCaptureSize), errors.Is(err, backup.ErrSizeLimit):
		reason = "size_limit"
	case errors.Is(err, errCapturePrereq):
		reason = "prerequisites"
	case errors.Is(err, errCaptureProbe):
		reason = "connection"
	case errors.Is(err, backup.ErrStackFiles):
		reason = "stack_files"
	case errors.Is(err, errCaptureDatabase):
		reason = "database"
	case errors.Is(err, errCaptureSeal):
		reason = "seal"
	}
	f := captureFailures[reason]
	f.Reason = reason
	if errors.Is(err, backup.ErrUnsupportedLink) {
		f.Message = "The Pangolin config folder holds a link, device, pipe or socket that a backup can't keep."
		f.Next = "Backups keep only the links CrowdSec's stock image makes in config/crowdsec. List the others with: sudo find config ! -type d ! -type f (run in the Pangolin folder), replace each with the real file or folder, then back up again."
	}
	if f.Reason == "size_limit" && errors.Is(err, backup.ErrEntryLimit) {
		// Raising the archive size limit would not help here.
		f.Message = fmt.Sprintf("The backup holds more than the %d files and folders an archive can carry.", captureMaxEntries)
		f.Next = "Remove files that are not needed from the backed-up folder, for example old logs in the Pangolin config folder, then back up again. PABU_MAX_ARCHIVE_MB does not change this limit."
	}
	if errors.Is(err, errCaptureRemoteSize) {
		f.Message = "The Pangolin database on the VPS is larger than the 64 MiB a backup over SSH can carry."
		f.Next = "Make the database smaller, for example by pruning old logs in Pangolin, then back up again."
	}
	return f
}

// withLimit names the configured archive size limit in a size_limit
// failure, so the dashboard and alerts say which limit was reached. At the
// highest value PABU_MAX_ARCHIVE_MB accepts, raising it is not offered,
// because every larger value fails configuration checks.
func (f captureFailure) withLimit(maxBytes int64) captureFailure {
	if f.Reason == "size_limit" && f.Message == captureFailures["size_limit"].Message && maxBytes > 0 {
		mib := maxBytes >> 20
		f.Message = fmt.Sprintf("The backup is larger than the %d MiB archive size limit.", mib)
		f.Next = fmt.Sprintf("Raise PABU_MAX_ARCHIVE_MB above %d (up to %d), or remove large files from the Pangolin config folder, then back up again.", mib, maxConfigurableArchiveMB)
		if mib >= maxConfigurableArchiveMB {
			f.Next = fmt.Sprintf("Remove large files from the Pangolin config folder, then back up again. %d MiB is the largest archive size limit PABU_MAX_ARCHIVE_MB allows.", maxConfigurableArchiveMB)
		}
	}
	return f
}

// logCaptureFailure leaves the category in the controller log. The wrapped
// error is not logged, because it can hold text from the VPS.
func logCaptureFailure(id string, err error) captureFailure {
	f := classifyCapture(err)
	if f.Reason != "" {
		slog.Warn("backup not confirmed", "id", id, "reason", f.Reason)
	}
	return f
}

func (f captureFailure) problem() string {
	return fmt.Sprintf("The backup did not finish, so it is not confirmed. %s %s", f.Message, f.Next)
}

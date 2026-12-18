package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type archiveHistoryEntry struct {
	state.StageArchiveEntry
	Retention                   string     `json:"retention,omitempty"`
	RecoveryVerifiedAt          *time.Time `json:"recoveryVerifiedAt,omitempty"`
	RecoveryVerifiedStageJob    string     `json:"recoveryVerifiedStageJob,omitempty"`
	RecoveryVerifiedStageReview string     `json:"recoveryVerifiedStageReview,omitempty"`
	RecoveryEvidenceAvailable   bool       `json:"recoveryEvidenceAvailable,omitempty"`
	RecoveryProfile             string     `json:"recoveryProfile,omitempty"`
	Quarantined                 bool       `json:"quarantined,omitempty"`
	OfflineRescueAvailable      bool       `json:"offlineRescueAvailable,omitempty"`
	RescueStageAvailable        bool       `json:"rescueStageAvailable,omitempty"`
	EncryptedExportAvailable    bool       `json:"encryptedExportAvailable,omitempty"`
}

// retentionScope never discloses the source or vault paths to the browser.
// An administrator must enroll a new ID when the deployment is replaced,
// even if it reuses the same paths.
func retentionScope(opts StageArchiveOptions) (string, int, error) {
	if opts.RecoveryProfile != "" && (opts.RecoveryProfile != rescueproof.ProfileWithoutCrowdSec || opts.RecoveryVerifier == "" || opts.RetentionScopeID == "") {
		return "", 0, errors.New("the recovery profile must be the explicit no-CrowdSec profile with a scoped verifier, or left unset")
	}
	if opts.RetentionScopeID == "" && opts.RetentionKeep == "" {
		return "", 0, nil
	}
	if !state.ValidStageID(opts.RetentionScopeID) || opts.SQLiteSourceDirectory == "" {
		return "", 0, errors.New("retention preview requires an explicit source/vault enrollment ID and Pangolin SQLite capture")
	}
	keep := 7
	if opts.RetentionKeep != "" {
		n, err := strconv.Atoi(opts.RetentionKeep)
		if err != nil || n < 1 || n > state.StageArchiveHistoryLimit || strconv.Itoa(n) != opts.RetentionKeep {
			return "", 0, errors.New("PABU_ARCHIVE_KEEP_RECENT must be a whole number from 1 to 30")
		}
		keep = n
	}
	fields := []string{"pabu-retention-v1", opts.RetentionScopeID, opts.SQLiteSourceDirectory, opts.StackStageDirectory,
		opts.VaultDirectory, strings.TrimSpace(opts.Recipient)}
	if opts.RecoveryProfile != "" {
		fields[0] = "pabu-retention-profile-v1"
		fields = append(fields, opts.RecoveryProfile)
	}
	scope := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(scope[:]), keep, nil
}

// previewRetention is intentionally a hold-only policy. A sealed archive or
// verified ciphertext is not authenticated evidence of complete recovery.
func previewRetention(history []state.StageArchiveEntry, scope string, keep int) []archiveHistoryEntry {
	entries := make([]archiveHistoryEntry, 0, len(history))
	recent := 0
	for _, in := range history {
		entry := archiveHistoryEntry{StageArchiveEntry: in}
		if scope != "" {
			current := in.RetentionScope == scope && in.Status == "sealed" && in.CiphertextSHA256 != ""
			if current {
				recent++
			}
			switch {
			case in.Protected:
				entry.Retention = "protected"
			case in.Status != "sealed" || in.CiphertextSHA256 == "":
				entry.Retention = "unconfirmed"
			case !current:
				entry.Retention = "unscoped"
			case recent <= keep:
				entry.Retention = "recent"
			default:
				entry.Retention = "needs-recovery-proof"
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

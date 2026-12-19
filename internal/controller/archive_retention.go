package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const maxRetentionKeepRecent = 90

type archiveHistoryEntry struct {
	state.StageArchiveEntry
	Retention                   string     `json:"retention,omitempty"`
	RecoveryVerifiedAt          *time.Time `json:"recoveryVerifiedAt,omitempty"`
	RecoveryVerifiedStageJob    string     `json:"recoveryVerifiedStageJob,omitempty"`
	RecoveryVerifiedStageReview string     `json:"recoveryVerifiedStageReview,omitempty"`
	RecoveryEvidenceAvailable   bool       `json:"recoveryEvidenceAvailable,omitempty"`
	RecoveryProfile             string     `json:"recoveryProfile,omitempty"`
	Quarantined                 bool       `json:"quarantined,omitempty"`
	QuarantineFault             bool       `json:"quarantineFault,omitempty"`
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
		if err != nil || n < 1 || n > maxRetentionKeepRecent || strconv.Itoa(n) != opts.RetentionKeep {
			return "", 0, errors.New("PABU_ARCHIVE_KEEP_RECENT must be a whole number from 1 to 90")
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

func parseRetiredScopes(raw, activeScope string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 16 {
		return nil, errors.New("PABU_ARCHIVE_RETIRED_SCOPES accepts at most 16 lowercase hexadecimal scope digests")
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		item := strings.TrimSpace(p)
		if !isRetentionDigest(item) || item == activeScope || slices.Contains(out, item) {
			return nil, errors.New("PABU_ARCHIVE_RETIRED_SCOPES requires distinct 64-character lowercase hexadecimal digests different from the active scope")
		}
		out = append(out, item)
	}
	return out, nil
}

// previewRetention is intentionally a hold-only policy. A sealed archive or
// verified ciphertext is not authenticated evidence of complete recovery.
func previewRetention(history []state.StageArchiveEntry, scope string, keep int, retiredScopes ...string) []archiveHistoryEntry {
	entries := make([]archiveHistoryEntry, 0, len(history))
	recent := 0
	for _, in := range history {
		entry := archiveHistoryEntry{StageArchiveEntry: in}
		if scope != "" {
			retiredRow := in.Substatus == "retired"
			current := !retiredRow && in.RetentionScope == scope && in.Status == "sealed" && in.CiphertextSHA256 != ""
			if current {
				recent++
			}
			switch {
			case retiredRow:
				entry.Retention = "retired"
			case in.Protected:
				entry.Retention = "protected"
			case in.Status != "sealed" || in.CiphertextSHA256 == "":
				entry.Retention = "unconfirmed"
			case !current && slices.Contains(retiredScopes, in.RetentionScope):
				entry.Retention = "retired-scope"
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

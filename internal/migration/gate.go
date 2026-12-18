// Package migration defines the checks that separate a rehearsal from cutover.
package migration

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Check string

const (
	CheckBackupRestore Check = "backup_restore"
	CheckPortOwnership Check = "port_ownership"
	CheckDashboardTLS  Check = "dashboard_tls"
	CheckRoutes        Check = "representative_routes"
	CheckNewt          Check = "newt_reconnect"
	CheckCrowdSec      Check = "crowdsec_enforcement"
	CheckDNS           Check = "dns_plan"
)

var requiredChecks = [...]Check{
	CheckBackupRestore, CheckPortOwnership, CheckDashboardTLS,
	CheckRoutes, CheckNewt, CheckCrowdSec, CheckDNS,
}

type Result struct {
	Check  Check
	Passed bool
}

// Rehearsal evidence and approval must come from server-controlled job state.
// Their digests are of the exact verified inputs, not user-provided labels.
type Evidence struct {
	PlanDigest    string
	ArchiveDigest string
	Completed     time.Time
	Results       []Result
}

type Approval struct {
	PlanDigest    string
	ArchiveDigest string
	Granted       time.Time
	Expires       time.Time
}

func validateDigest(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == 32 && value == strings.ToLower(value)
}

// AuthorizeCutover accepts only a current, unambiguous rehearsal and approval.
// The caller must still re-check live DNS and source state before mutating either.
func AuthorizeCutover(now time.Time, proof Evidence, approval Approval) error {
	if !validateDigest(proof.PlanDigest) || !validateDigest(proof.ArchiveDigest) {
		return errors.New("rehearsal evidence does not identify a valid plan and archive")
	}
	if proof.PlanDigest != approval.PlanDigest || proof.ArchiveDigest != approval.ArchiveDigest {
		return errors.New("approved plan or archive changed; run a new rehearsal")
	}
	if now.IsZero() || proof.Completed.IsZero() || approval.Granted.IsZero() ||
		approval.Granted.Before(proof.Completed) || now.Before(approval.Granted) ||
		!approval.Expires.After(now) || approval.Expires.Sub(approval.Granted) > 30*time.Minute ||
		now.Sub(proof.Completed) > 2*time.Hour {
		return errors.New("rehearsal or approval is stale or not yet valid")
	}

	results := make(map[Check]bool, len(requiredChecks))
	if len(proof.Results) != len(requiredChecks) {
		return errors.New("cutover checks are incomplete or ambiguous")
	}
	for _, r := range proof.Results {
		if _, duplicate := results[r.Check]; duplicate {
			return errors.New("cutover check was recorded more than once")
		}
		results[r.Check] = r.Passed
	}
	for _, check := range requiredChecks {
		if !results[check] {
			return fmt.Errorf("required cutover check did not pass: %s", check)
		}
	}
	return nil
}

// CutoverApprovalStore validates and atomically consumes a single-use approval
// persisted in SQLite so process restarts cannot replay an expired token (R-17).
type CutoverApprovalStore interface {
	ConsumeCutoverApproval(approvalID string, draftRevision int64, planSHA256, archiveSHA256 string) error
}

// AuthorizeCutoverWithStore enforces all rehearsal checks AND consumes a persisted
// single-use SQLite approval row atomically (R-17).
func AuthorizeCutoverWithStore(now time.Time, proof Evidence, approval Approval, approvalID string, draftRevision int64, store CutoverApprovalStore) error {
	if err := AuthorizeCutover(now, proof, approval); err != nil {
		return err
	}
	if store == nil || approvalID == "" || draftRevision <= 0 {
		return errors.New("single-use approval store and draft revision are required")
	}
	return store.ConsumeCutoverApproval(approvalID, draftRevision, proof.PlanDigest, proof.ArchiveDigest)
}

type RecoveryAction string

const (
	RecoverSource RecoveryAction = "recover_source"
	ReconcileData RecoveryAction = "reconcile_data_before_switching"
)

// Destination data may already be newer even when a DNS cutover only partly
// completed. Unknown write state must be treated as possibly accepting writes.
func RecoveryAfterFailure(destinationReadOnlyProven bool) RecoveryAction {
	if destinationReadOnlyProven {
		return RecoverSource
	}
	return ReconcileData
}

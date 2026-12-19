// Package rescuestage defines the restricted local staging-worker protocol.
package rescuestage

import (
	"encoding/hex"
	"errors"
	"regexp"
	"time"
)

const (
	Preview    = "preview"
	Approve    = "approve"
	Status     = "status"
	MaxMessage = 4096

	ReasonExpiredTicket       = "expired_ticket"
	ReasonClockSkew           = "clock_skew"
	ReasonTimedOut            = "timed_out"
	ReasonProfileMismatch     = "profile_mismatch"
	ReasonJobOccupied         = "job_occupied"
	ReasonReviewMismatch      = "review_mismatch"
	ReasonOutcomeMissing      = "outcome_missing"
	ReasonCiphertextMismatch  = "ciphertext_mismatch"
	ReasonIdentityUnavailable = "identity_unavailable"
	ReasonExecutionFailed     = "execution_failed"
	ReasonMalformedOutput     = "malformed_output"
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

type Request struct {
	Action           string `json:"action"`
	Profile          string `json:"profile"`
	JobID            string `json:"jobId"`
	BackupID         string `json:"backupId"`
	CiphertextSHA256 string `json:"ciphertextSHA256"`
	ReviewSHA256     string `json:"reviewSha256,omitempty"`
}
type Review struct {
	JobID            string `json:"jobId"`
	BackupID         string `json:"backupId"`
	CiphertextSHA256 string `json:"ciphertextSHA256"`
	DestinationID    string `json:"destinationId"`
	Profile          string `json:"profile"`
	ReviewSHA256     string `json:"reviewSha256"`
}
type Outcome struct {
	Review Review    `json:"review"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

type Heartbeat struct {
	UpdatedAt time.Time `json:"updatedAt"`
	Profile   string    `json:"profile,omitempty"`
}

func ValidProfile(s string) bool { return s == "with-crowdsec" || s == "without-crowdsec" }

func ValidID(s string) bool { return idPattern.MatchString(s) }

func ValidDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}
func (r Request) Valid() bool {
	if !ValidProfile(r.Profile) || !ValidID(r.JobID) || !ValidID(r.BackupID) || !ValidDigest(r.CiphertextSHA256) {
		return false
	}
	switch r.Action {
	case Preview:
		return r.ReviewSHA256 == ""
	case Approve, Status:
		return ValidDigest(r.ReviewSHA256)
	}
	return false
}
func (v Review) Matches(r Request) bool {
	return r.JobID == v.JobID && r.BackupID == v.BackupID && r.CiphertextSHA256 == v.CiphertextSHA256 &&
		ValidID(v.DestinationID) && v.Profile == r.Profile &&
		ValidDigest(v.ReviewSHA256) && (r.ReviewSHA256 == "" || v.ReviewSHA256 == r.ReviewSHA256)
}

var ErrHeld = errors.New("worker held staging request")
var ErrUnavailable = errors.New("staging worker unavailable")

// HeldError carries an operator-safe typed reason code while matching errors.Is(err, ErrHeld) (M-10).
type HeldError struct {
	Reason string
}

func (e HeldError) Error() string {
	if e.Reason == "" {
		return ErrHeld.Error()
	}
	return ErrHeld.Error() + ": " + e.Reason
}

func (e HeldError) Unwrap() error { return ErrHeld }

func HoldReasonFromError(err error) string {
	var held HeldError
	if errors.As(err, &held) {
		return held.Reason
	}
	return ""
}

var validReasonPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

func ValidReason(s string) bool { return s == "" || validReasonPattern.MatchString(s) }

type Reply struct {
	Review  *Review
	Outcome *Outcome
}

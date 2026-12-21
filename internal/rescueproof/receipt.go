// Package rescueproof defines the signed, expiring evidence from a successful
// isolated Quick Rescue. A receipt does not authorize cutover or deletion.
package rescueproof

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

const Profile = "pabu-isolated-https-gerbil-newt-crowdsec-v1"
const ProfileWithoutCrowdSec = "pabu-isolated-https-gerbil-newt-no-crowdsec-v1"

type Challenge struct {
	Nonce             string `json:"nonce"`
	Scope             string `json:"scope"`
	ArchiveSHA256     string `json:"archiveSha256"`
	IssuedAt          int64  `json:"issuedAt"`
	ExpiresAt         int64  `json:"expiresAt"`
	Profile           string `json:"profile,omitempty"`
	StageJobID        string `json:"stageJobId,omitempty"`
	StageReviewSHA256 string `json:"stageReviewSha256,omitempty"`
}

type Receipt struct {
	Challenge   Challenge `json:"challenge"`
	Profile     string    `json:"profile"`
	CompletedAt int64     `json:"completedAt"`
	Signature   string    `json:"signature"`
}

func (c Challenge) RequiredProfile() string {
	if c.Profile == "" {
		return Profile
	}
	return c.Profile
}

var stageJobPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// StageBound distinguishes the deliberately job-scoped receipt from legacy
// archive-only evidence. A partial binding is invalid, not a legacy token.
func (c Challenge) StageBound() bool {
	return c.StageJobID != "" || c.StageReviewSHA256 != ""
}

func (c Challenge) ValidAt(now time.Time) bool {
	t := now.Unix()
	return (!c.StageBound() || (stageJobPattern.MatchString(c.StageJobID) && isHex(c.StageReviewSHA256, 32))) &&
		(c.Profile == "" || c.Profile == ProfileWithoutCrowdSec) && isHex(c.Nonce, 32) && isHex(c.Scope, 32) && isHex(c.ArchiveSHA256, 32) &&
		c.IssuedAt > 0 && c.IssuedAt <= t && t < c.ExpiresAt && c.ExpiresAt-c.IssuedAt <= 20*60
}

func Sign(c Challenge, key ed25519.PrivateKey, completedAt time.Time) (Receipt, error) {
	if !c.ValidAt(completedAt) || len(key) != ed25519.PrivateKeySize {
		return Receipt{}, errors.New("invalid recovery challenge or signing key")
	}
	r := Receipt{Challenge: c, Profile: c.RequiredProfile(), CompletedAt: completedAt.Unix()}
	data, err := r.message()
	if err != nil {
		return Receipt{}, err
	}
	r.Signature = hex.EncodeToString(ed25519.Sign(key, data))
	return r, nil
}

// Verify checks an independently issued exact challenge and a provisioned
// trusted verifier. The caller must also consume the nonce transactionally.
func Verify(r Receipt, want Challenge, key ed25519.PublicKey, now time.Time) bool {
	if !want.ValidAt(now) || r.Challenge != want || r.Profile != want.RequiredProfile() ||
		r.CompletedAt < want.IssuedAt || r.CompletedAt > now.Unix() ||
		len(key) != ed25519.PublicKeySize || !isHex(r.Signature, ed25519.SignatureSize) {
		return false
	}
	signature, err := hex.DecodeString(r.Signature)
	if err != nil {
		return false
	}
	data, err := r.message()
	return err == nil && ed25519.Verify(key, data, signature)
}

func (r Receipt) message() ([]byte, error) {
	r.Signature = ""
	data, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	domain := "pabu:isolated-rescue-receipt:v1\x00"
	if r.Challenge.StageBound() {
		domain = "pabu:isolated-rescue-stage-receipt:v2\x00"
	}
	return append([]byte(domain), data...), nil
}

func isHex(s string, size int) bool {
	if len(s) != size*2 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type Observation struct {
	Kind        string    `json:"kind"`
	TargetID    int64     `json:"targetId"`
	ObservedAt  time.Time `json:"observedAt"`
	Fingerprint string    `json:"fingerprint"`
	Status      string    `json:"status"`
	Summary     string    `json:"summary,omitempty"`
	Fresh       bool      `json:"fresh"`
}

func HostObservationFingerprint(h Host, project string) string {
	payload, _ := json.Marshal(struct {
		Version int
		Project string
		IP      string
		Port    uint16
		User    string
		Key     string
		Ref     string
	}{1, project, h.IP, h.SSHPort, h.SSHUser, h.HostKeyFingerprint, h.CredentialRef})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func DomainObservationFingerprint(d Domain) string {
	payload, _ := json.Marshal(struct {
		Version    int
		Name       string
		Provider   string
		ZoneID     string
		RecordType string
		ExpectedIP string
	}{1, d.Name, d.Provider, d.ZoneID, d.RecordType, d.ExpectedIP})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func (s *Store) SaveObservation(ctx context.Context, kind string, targetID int64, fingerprint, status, summary string, at time.Time) error {
	if (kind != "dns" && kind != "provider" && kind != "preflight") || targetID <= 0 ||
		!archiveDigestPattern.MatchString(fingerprint) || status == "" || len(status) > 32 || len(summary) > 4096 {
		return errors.New("invalid observation record")
	}
	if at.IsZero() {
		at = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `
	 INSERT INTO observations (kind, target_id, observed_at, fingerprint, status, summary)
	 VALUES (?, ?, ?, ?, ?, ?)
	 ON CONFLICT(kind, target_id) DO UPDATE SET
	  observed_at = excluded.observed_at, fingerprint = excluded.fingerprint,
	  status = excluded.status, summary = excluded.summary
	`, kind, targetID, at.UTC().Format(time.RFC3339Nano), fingerprint, status, summary)
	if err != nil {
		return fmt.Errorf("save observation: %w", err)
	}
	return nil
}

func (s *Store) ReadObservation(ctx context.Context, kind string, targetID int64, expectedFingerprint string, now time.Time, ttl time.Duration) (*Observation, error) {
	var rawAt, fp, status, summary string
	err := s.db.QueryRowContext(ctx, `
	 SELECT observed_at, fingerprint, status, summary FROM observations WHERE kind = ? AND target_id = ?
	`, kind, targetID).Scan(&rawAt, &fp, &status, &summary)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read observation: %w", err)
	}
	if expectedFingerprint != "" && fp != expectedFingerprint {
		return nil, nil
	}
	stamp, err := time.Parse(time.RFC3339Nano, rawAt)
	if err != nil {
		return nil, fmt.Errorf("parse observation timestamp: %w", err)
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	age := now.Sub(stamp)
	return &Observation{
		Kind:        kind,
		TargetID:    targetID,
		ObservedAt:  stamp,
		Fingerprint: fp,
		Status:      status,
		Summary:     summary,
		Fresh:       age >= -time.Minute && age <= ttl,
	}, nil
}

func (s *Store) AllObservations(ctx context.Context, now time.Time, ttl time.Duration) (result []Observation, resultErr error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, target_id, observed_at, fingerprint, status, summary FROM observations ORDER BY kind, target_id LIMIT 1024`)
	if err != nil {
		return nil, fmt.Errorf("list observations: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	result = make([]Observation, 0)
	for rows.Next() {
		var item Observation
		var rawAt string
		if err := rows.Scan(&item.Kind, &item.TargetID, &rawAt, &item.Fingerprint, &item.Status, &item.Summary); err != nil {
			return nil, fmt.Errorf("scan observation: %w", err)
		}
		stamp, err := time.Parse(time.RFC3339Nano, rawAt)
		if err != nil {
			return nil, fmt.Errorf("parse observation time: %w", err)
		}
		item.ObservedAt = stamp
		age := now.Sub(stamp)
		item.Fresh = age >= -time.Minute && age <= ttl
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate observations: %w", err)
	}
	return result, nil
}

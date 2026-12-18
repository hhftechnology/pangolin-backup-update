package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"
)

const rehearsalSchema = `
 CREATE TABLE rehearsal_draft (
  id INTEGER PRIMARY KEY CHECK(id = 1),
  revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 9007199254740991),
  snapshot BLOB NOT NULL CHECK(length(snapshot) BETWEEN 1 AND 131072),
  identity BLOB NOT NULL CHECK(length(identity) = 32),
  saved_at TEXT NOT NULL
 ) STRICT;
`

var (
	ErrRehearsalSelection  = errors.New("select distinct source and destination hosts and their domain records")
	ErrRehearsalRecordType = errors.New("only existing A records can be selected for rehearsal")
	ErrRehearsalRevision   = errors.New("the rehearsal draft changed; reload it before saving")
)

type RehearsalSelection struct {
	SourceID        int64   `json:"sourceId"`
	DestinationID   int64   `json:"destinationId"`
	DomainIDs       []int64 `json:"domainIds"`
	DestinationIPv4 string  `json:"destinationIpv4,omitempty"`
}

type RehearsalPeer struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	IP   string `json:"ip"`
}

type RehearsalRecord struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	RecordType    string `json:"recordType"`
	Provider      string `json:"provider"`
	SourceIP      string `json:"sourceIp"`
	DestinationIP string `json:"destinationIp,omitempty"`
}

type RehearsalSnapshot struct {
	Selection         RehearsalSelection          `json:"selection"`
	Source            RehearsalPeer               `json:"source"`
	Destination       RehearsalPeer               `json:"destination"`
	Records           []RehearsalRecord           `json:"records"`
	Blockers          []string                    `json:"blockers"`
	RecoveryReference *RehearsalRecoveryReference `json:"recoveryReference,omitempty"`
}

type RehearsalDraft struct {
	RehearsalSnapshot
	Revision int64  `json:"revision"`
	SavedAt  string `json:"savedAt"`
	Stale    bool   `json:"stale"`
}

func rehearsalSnapshot(ctx context.Context, tx *sql.Tx, selection RehearsalSelection) (RehearsalSnapshot, [32]byte, error) {
	var empty [32]byte
	if selection.SourceID <= 0 || selection.DestinationID <= 0 || selection.SourceID == selection.DestinationID ||
		len(selection.DomainIDs) == 0 || len(selection.DomainIDs) > maxDomains {
		return RehearsalSnapshot{}, empty, ErrRehearsalSelection
	}
	selected := make(map[int64]bool, len(selection.DomainIDs))
	for _, id := range selection.DomainIDs {
		if id <= 0 || selected[id] {
			return RehearsalSnapshot{}, empty, ErrRehearsalSelection
		}
		selected[id] = true
	}
	src, err := host(ctx, tx, selection.SourceID)
	if err != nil {
		return RehearsalSnapshot{}, empty, err
	}
	dst, err := host(ctx, tx, selection.DestinationID)
	if err != nil {
		return RehearsalSnapshot{}, empty, err
	}
	if src.Role == "destination" || dst.Role == "source" || src.IP == dst.IP ||
		src.HostKeyFingerprint == dst.HostKeyFingerprint {
		return RehearsalSnapshot{}, empty, ErrRehearsalSelection
	}
	domains, err := listInventory(ctx, tx, "SELECT "+domainFields+" FROM domains ORDER BY name, record_type, id LIMIT ?", scanDomain, maxDomains)
	if err != nil {
		return RehearsalSnapshot{}, empty, err
	}
	destIP, err := netip.ParseAddr(selection.DestinationIPv4)
	if err != nil || !destIP.Is4() || !destIP.IsGlobalUnicast() || destIP.IsPrivate() {
		return RehearsalSnapshot{}, empty, ErrRehearsalSelection
	}
	selection.DomainIDs = slices.Clone(selection.DomainIDs)
	slices.Sort(selection.DomainIDs)
	view := RehearsalSnapshot{
		Selection: selection, Source: RehearsalPeer{src.ID, src.Name, src.IP},
		Destination: RehearsalPeer{dst.ID, dst.Name, dst.IP},
		Blockers:    []string{"source_and_destination_preflight_required", "authoritative_dns_required", "verified_restore_required", "cutover_not_available"},
	}
	names := make(map[string]bool, len(selected))
	sameAddress, manualProvider := false, false
	for _, d := range domains {
		if !selected[d.ID] {
			continue
		}
		if d.HostID != src.ID {
			return RehearsalSnapshot{}, empty, ErrRehearsalSelection
		}
		if d.RecordType != "A" {
			return RehearsalSnapshot{}, empty, ErrRehearsalRecordType
		}
		names[d.Name] = true
		item := RehearsalRecord{ID: d.ID, Name: d.Name, RecordType: d.RecordType, Provider: d.Provider, SourceIP: d.ExpectedIP}
		if d.ExpectedIP == destIP.String() {
			sameAddress = true
		} else {
			item.DestinationIP = destIP.String()
		}
		manualProvider = manualProvider || d.Provider != "cloudflare"
		view.Records = append(view.Records, item)
	}
	if len(view.Records) != len(selected) {
		return RehearsalSnapshot{}, empty, ErrInventoryMissing
	}
	if sameAddress {
		view.Blockers = append(view.Blockers, "record_already_points_to_candidate")
	}
	if manualProvider {
		view.Blockers = append(view.Blockers, "manual_dns_record")
	}
	// Bind the review to full host identities and every record at a selected
	// owner, including unselected sibling A/AAAA records. Never return the
	// private credential references or fingerprints as part of the draft.
	relevant := make([]Domain, 0, len(view.Records))
	omitted := false
	for _, d := range domains {
		if names[d.Name] {
			relevant = append(relevant, d)
			omitted = omitted || !selected[d.ID]
		}
	}
	if omitted {
		view.Blockers = append(view.Blockers, "sibling_address_record_not_selected")
	}
	encoded, err := json.Marshal(struct {
		Hosts     [2]Host
		Records   []Domain
		Selection RehearsalSelection
	}{[2]Host{src, dst}, relevant, selection})
	if err != nil {
		return RehearsalSnapshot{}, empty, fmt.Errorf("encode inventory identity: %w", err)
	}
	return view, sha256.Sum256(encoded), nil
}

func (s *Store) SaveRehearsal(ctx context.Context, expected int64, selection RehearsalSelection) (result RehearsalDraft, resultErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, fmt.Errorf("begin rehearsal draft save: %w", err)
	}
	defer finishTx(tx, &resultErr)
	var previous int64
	err = tx.QueryRowContext(ctx, "SELECT revision FROM rehearsal_draft WHERE id = 1").Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, fmt.Errorf("read rehearsal revision: %w", err)
	}
	if expected != previous || previous >= 1<<53-1 {
		return result, ErrRehearsalRevision
	}
	snapshot, identity, err := rehearsalSnapshot(ctx, tx, selection)
	if err != nil {
		return result, err
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return result, fmt.Errorf("encode rehearsal draft: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
	 INSERT INTO rehearsal_draft (id, revision, snapshot, identity, saved_at) VALUES (1, ?, ?, ?, ?)
	 ON CONFLICT(id) DO UPDATE SET revision = excluded.revision, snapshot = excluded.snapshot,
	  identity = excluded.identity, saved_at = excluded.saved_at
	`, previous+1, payload, identity[:], now); err != nil {
		return result, fmt.Errorf("save rehearsal draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return result, fmt.Errorf("commit rehearsal draft: %w", err)
	}
	return RehearsalDraft{RehearsalSnapshot: snapshot, Revision: previous + 1, SavedAt: now}, nil
}

func (s *Store) Rehearsal(ctx context.Context) (result *RehearsalDraft, resultErr error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin rehearsal draft read: %w", err)
	}
	defer finishTx(tx, &resultErr)
	return readRehearsal(ctx, tx)
}

func readRehearsal(ctx context.Context, tx *sql.Tx) (*RehearsalDraft, error) {
	var draft RehearsalDraft
	var inventoryIdentity, payload []byte
	err := tx.QueryRowContext(ctx, "SELECT revision, snapshot, identity, saved_at FROM rehearsal_draft WHERE id = 1").
		Scan(&draft.Revision, &payload, &inventoryIdentity, &draft.SavedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read rehearsal draft: %w", err)
	}
	if err := json.Unmarshal(payload, &draft.RehearsalSnapshot); err != nil {
		return nil, fmt.Errorf("decode rehearsal draft: %w", err)
	}
	_, current, err := rehearsalSnapshot(ctx, tx, draft.Selection)
	switch {
	case err == nil:
		draft.Stale = !slices.Equal(inventoryIdentity, current[:])
	case errors.Is(err, ErrInventoryMissing), errors.Is(err, ErrRehearsalSelection), errors.Is(err, ErrRehearsalRecordType):
		draft.Stale = true
	default:
		return nil, err
	}
	return &draft, nil
}

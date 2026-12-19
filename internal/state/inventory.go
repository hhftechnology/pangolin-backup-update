package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	sqlite "modernc.org/sqlite"
)

const maxHosts = 64
const maxDomains = 256

var (
	ErrInventoryMissing  = errors.New("inventory record not found")
	ErrInventoryConflict = errors.New("inventory name or address is already in use")
	ErrInventoryInUse    = errors.New("host is still assigned to a domain")
	ErrInventoryLimit    = errors.New("inventory limit reached")
	ErrInventoryHost     = errors.New("assigned host does not exist")
	ErrInventoryRevision = errors.New("inventory record changed; reload before saving")
	ErrInventoryInvalid  = errors.New("inventory record failed validation constraints")
)

type Host struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Role               string `json:"role"`
	IP                 string `json:"ip"`
	SSHPort            uint16 `json:"sshPort"`
	SSHUser            string `json:"sshUser"`
	HostKeyFingerprint string `json:"hostKeyFingerprint"`
	CredentialRef      string `json:"credentialRef"`
	// StackPath is the folder of the Pangolin Compose project on this VPS.
	// Empty means the standard /opt/pangolin.
	StackPath string `json:"stackPath"`
	Revision  int64  `json:"revision"`
}

type Domain struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Provider   string `json:"provider"`
	ZoneID     string `json:"zoneId"`
	HostID     int64  `json:"hostId"`
	RecordType string `json:"recordType"`
	ExpectedIP string `json:"expectedIp"`
	Revision   int64  `json:"revision"`
}

const inventorySchema = `
 CREATE TABLE hosts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL COLLATE NOCASE UNIQUE CHECK(length(name) BETWEEN 1 AND 64),
  role TEXT NOT NULL CHECK(role IN ('source', 'destination', 'either')),
  ip TEXT NOT NULL CHECK(length(ip) BETWEEN 2 AND 45),
  ssh_port INTEGER NOT NULL CHECK(ssh_port BETWEEN 1 AND 65535),
  ssh_user TEXT NOT NULL CHECK(length(ssh_user) BETWEEN 1 AND 32 AND ssh_user != 'root'),
  fingerprint TEXT NOT NULL CHECK(length(fingerprint) = 50),
  credential_ref TEXT NOT NULL CHECK(length(credential_ref) <= 64),
  UNIQUE(ip, ssh_port)
 ) STRICT;
 CREATE TABLE domains (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 253),
  provider TEXT NOT NULL CHECK(provider IN ('cloudflare', 'porkbun', 'manual')),
  zone_id TEXT NOT NULL,
  host_id INTEGER NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
  record_type TEXT NOT NULL CHECK(record_type IN ('A','AAAA')),
  expected_ip TEXT NOT NULL CHECK(length(expected_ip) BETWEEN 2 AND 45),
  UNIQUE(name, record_type),
  CHECK((provider = 'cloudflare' AND length(zone_id) = 32) OR (provider != 'cloudflare' AND zone_id = ''))
 ) STRICT;
 CREATE INDEX domains_by_host ON domains(host_id);
 ALTER TABLE audit_history RENAME TO audit_history_v1;
 CREATE TABLE audit_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  occurred_at TEXT NOT NULL,
  action TEXT NOT NULL CHECK(action IN ('settings_updated','host_added','host_updated','host_deleted','domain_added','domain_updated','domain_deleted'))
 ) STRICT;
 INSERT INTO audit_history (id, occurred_at, action) SELECT id, occurred_at, action FROM audit_history_v1 ORDER BY id;
 DROP TABLE audit_history_v1;
`

type scanner interface{ Scan(...any) error }

const hostFields = "id, name, role, ip, ssh_port, ssh_user, fingerprint, credential_ref, stack_path, revision"
const domainFields = "id, name, provider, zone_id, host_id, record_type, expected_ip, revision"

func scanHost(row scanner) (Host, error) {
	var h Host
	err := row.Scan(&h.ID, &h.Name, &h.Role, &h.IP, &h.SSHPort, &h.SSHUser, &h.HostKeyFingerprint, &h.CredentialRef, &h.StackPath, &h.Revision)
	return h, err
}
func scanDomain(row scanner) (Domain, error) {
	var d Domain
	err := row.Scan(&d.ID, &d.Name, &d.Provider, &d.ZoneID, &d.HostID, &d.RecordType, &d.ExpectedIP, &d.Revision)
	return d, err
}

type inventoryQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func listInventory[T any](ctx context.Context, db inventoryQuerier, query string, scan func(scanner) (T, error), limit int) (result []T, resultErr error) {
	rows, err := db.QueryContext(ctx, query, limit+1)
	if err != nil {
		return nil, fmt.Errorf("load inventory: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			result = nil
			resultErr = errors.Join(resultErr, fmt.Errorf("close inventory rows: %w", err))
		}
	}()
	result = make([]T, 0)
	for rows.Next() {
		record, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("read inventory: %w", err)
		}
		result = append(result, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read inventory: %w", err)
	}
	if len(result) > limit {
		return nil, ErrIntegrity
	}
	return result, nil
}

func (s *Store) Hosts(ctx context.Context) ([]Host, error) {
	return listInventory(ctx, s.db, "SELECT "+hostFields+" FROM hosts ORDER BY name COLLATE NOCASE, id LIMIT ?", scanHost, maxHosts)
}

func (s *Store) Domains(ctx context.Context) ([]Domain, error) {
	return listInventory(ctx, s.db, "SELECT "+domainFields+" FROM domains ORDER BY name, id LIMIT ?", scanDomain, maxDomains)
}

func host(ctx context.Context, q rowQuerier, id int64) (Host, error) {
	h, err := scanHost(q.QueryRowContext(ctx, "SELECT "+hostFields+" FROM hosts WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Host{}, ErrInventoryMissing
	}
	if err != nil {
		return Host{}, fmt.Errorf("read host: %w", err)
	}
	return h, nil
}

func (s *Store) Host(ctx context.Context, id int64) (Host, error) { return host(ctx, s.db, id) }

func domain(ctx context.Context, q rowQuerier, id int64) (Domain, error) {
	d, err := scanDomain(q.QueryRowContext(ctx, "SELECT "+domainFields+" FROM domains WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Domain{}, ErrInventoryMissing
	}
	if err != nil {
		return Domain{}, fmt.Errorf("read domain: %w", err)
	}
	return d, nil
}

func (s *Store) Domain(ctx context.Context, id int64) (Domain, error) { return domain(ctx, s.db, id) }

func (s *Store) inventoryChange(ctx context.Context, action string, change func(*sql.Tx) (string, bool, error)) (resultErr error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin inventory update: %w", err)
	}
	defer finishTx(tx, &resultErr)
	subject, modified, err := change(tx)
	if err != nil {
		return mapInventoryConstraint(err)
	}
	if modified {
		if err := s.writeAuditSubjectAt(ctx, tx, action, subject, time.Now()); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit inventory update: %w", err)
	}
	return nil
}

func mapInventoryConstraint(err error) error {
	var sqErr *sqlite.Error
	if errors.As(err, &sqErr) && sqErr.Code()&0xff == 19 { // SQLITE_CONSTRAINT
		return ErrInventoryInvalid
	}
	return err
}

func (s *Store) writeAudit(ctx context.Context, tx *sql.Tx, action string) error {
	return s.writeAuditSubjectAt(ctx, tx, action, "", time.Now())
}

func (s *Store) writeAuditSubjectAt(ctx context.Context, tx *sql.Tx, action, subject string, at time.Time) error {
	stamp := at.UTC().Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx, "INSERT INTO audit_history (occurred_at, action, subject) VALUES (?, ?, ?)", stamp, action, subject)
	if err != nil {
		return fmt.Errorf("write audit event: %w", err)
	}
	if webhookNotifyActions[action] {
		auditID, idErr := res.LastInsertId()
		if idErr == nil && auditID > 0 {
			if _, err := tx.ExecContext(ctx, `
			 INSERT INTO webhook_outbox (audit_id, receiver, occurred_at, action, subject, attempts, next_attempt_at, status)
			 SELECT ?, receiver, ?, ?, ?, 0, 0, 'pending'
			 FROM webhook_cursor WHERE id = 1 AND receiver != ''
			`, auditID, stamp, action, subject); err != nil {
				return fmt.Errorf("enqueue webhook outbox event: %w", err)
			}
			_, _ = tx.ExecContext(ctx, `
			 DELETE FROM webhook_outbox WHERE audit_id <= (
			  SELECT audit_id FROM webhook_outbox ORDER BY audit_id DESC LIMIT 1 OFFSET 500
			 )
			`)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM audit_history WHERE id <= (SELECT id FROM audit_history ORDER BY id DESC LIMIT 1 OFFSET ?)", s.auditLimit()); err != nil {
		return fmt.Errorf("prune audit history: %w", err)
	}
	return nil
}

func inventoryCapacity(ctx context.Context, tx *sql.Tx, query string, limit int) error {
	var count int
	if err := tx.QueryRowContext(ctx, query, limit).Scan(&count); err != nil {
		return fmt.Errorf("check inventory capacity: %w", err)
	}
	if count >= limit {
		return ErrInventoryLimit
	}
	return nil
}

func requireRow(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, mapInventoryConstraint(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check inventory update: %w", err)
	}
	if n != 1 {
		return false, ErrInventoryConflict
	}
	return true, nil
}

func (s *Store) PutHost(ctx context.Context, h Host) (Host, error) {
	action := "host_updated"
	if h.ID == 0 {
		action = "host_added"
	}
	err := s.inventoryChange(ctx, action, func(tx *sql.Tx) (string, bool, error) {
		args := []any{h.Name, h.Role, h.IP, h.SSHPort, h.SSHUser, h.HostKeyFingerprint, h.CredentialRef, h.StackPath}
		if h.ID == 0 {
			if err := inventoryCapacity(ctx, tx, "SELECT count(*) FROM (SELECT id FROM hosts LIMIT ?)", maxHosts); err != nil {
				return "", false, err
			}
			result, err := tx.ExecContext(ctx, "INSERT INTO hosts (name,role,ip,ssh_port,ssh_user,fingerprint,credential_ref,stack_path,revision) VALUES (?,?,?,?,?,?,?,?,1) ON CONFLICT DO NOTHING", args...)
			if _, err := requireRow(result, err); err != nil {
				return "", false, err
			}
			h.ID, err = result.LastInsertId()
			if err != nil {
				return "", false, fmt.Errorf("read new host ID: %w", err)
			}
			h.Revision = 1
			return fmt.Sprintf("host:%d", h.ID), true, nil
		}
		previous, err := host(ctx, tx, h.ID)
		if err != nil {
			return "", false, err
		}
		if h.Revision < 0 || (h.Revision > 0 && h.Revision != previous.Revision) {
			return "", false, ErrInventoryRevision
		}
		compare := h
		compare.Revision = previous.Revision
		if previous == compare {
			h.Revision = previous.Revision
			return "", false, nil
		}
		nextRevision := previous.Revision + 1
		args = append(args, nextRevision, h.ID, previous.Revision, h.ID, h.Name, h.IP, h.SSHPort)
		// The transaction serializes comparison and mutation. Unique constraints
		// additionally protect against invalid writes from another connection.
		changed, err := requireRow(tx.ExecContext(ctx, `UPDATE hosts SET name=?,role=?,ip=?,ssh_port=?,ssh_user=?,fingerprint=?,credential_ref=?,stack_path=?,revision=?
   WHERE id=? AND revision=? AND NOT EXISTS (SELECT 1 FROM hosts peer WHERE peer.id<>? AND (peer.name=? OR (peer.ip=? AND peer.ssh_port=?)))`, args...))
		if err != nil {
			return "", false, err
		}
		h.Revision = nextRevision
		return fmt.Sprintf("host:%d", h.ID), changed, nil
	})
	if err != nil {
		return Host{}, err
	}
	return h, nil
}

func (s *Store) PutDomain(ctx context.Context, d Domain) (Domain, error) {
	action := "domain_updated"
	if d.ID == 0 {
		action = "domain_added"
	}
	err := s.inventoryChange(ctx, action, func(tx *sql.Tx) (string, bool, error) {
		var targetExists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hosts WHERE id=?)", d.HostID).Scan(&targetExists); err != nil {
			return "", false, fmt.Errorf("read assigned host: %w", err)
		}
		if !targetExists {
			return "", false, ErrInventoryHost
		}
		args := []any{d.Name, d.Provider, d.ZoneID, d.HostID, d.RecordType, d.ExpectedIP}
		if d.ID == 0 {
			if err := inventoryCapacity(ctx, tx, "SELECT count(*) FROM (SELECT id FROM domains LIMIT ?)", maxDomains); err != nil {
				return "", false, err
			}
			result, err := tx.ExecContext(ctx, "INSERT INTO domains (name,provider,zone_id,host_id,record_type,expected_ip,revision) VALUES (?,?,?,?,?,?,1) ON CONFLICT DO NOTHING", args...)
			if _, err := requireRow(result, err); err != nil {
				return "", false, err
			}
			d.ID, err = result.LastInsertId()
			if err != nil {
				return "", false, fmt.Errorf("read new domain ID: %w", err)
			}
			d.Revision = 1
			return fmt.Sprintf("domain:%d", d.ID), true, nil
		}
		previous, err := domain(ctx, tx, d.ID)
		if err != nil {
			return "", false, err
		}
		if d.Revision < 0 || (d.Revision > 0 && d.Revision != previous.Revision) {
			return "", false, ErrInventoryRevision
		}
		compare := d
		compare.Revision = previous.Revision
		if previous == compare {
			d.Revision = previous.Revision
			return "", false, nil
		}
		nextRevision := previous.Revision + 1
		args = append(args, nextRevision, d.ID, previous.Revision, d.ID, d.Name, d.RecordType)
		changed, err := requireRow(tx.ExecContext(ctx, `UPDATE domains SET name=?,provider=?,zone_id=?,host_id=?,record_type=?,expected_ip=?,revision=?
   WHERE id=? AND revision=? AND NOT EXISTS (SELECT 1 FROM domains peer WHERE peer.id<>? AND peer.name=? AND peer.record_type=?)`, args...))
		if err != nil {
			return "", false, err
		}
		d.Revision = nextRevision
		return fmt.Sprintf("domain:%d", d.ID), changed, nil
	})
	if err != nil {
		return Domain{}, err
	}
	return d, nil
}

func (s *Store) DeleteHost(ctx context.Context, id int64) error {
	return s.DeleteHostAtRevision(ctx, id, 0)
}

func (s *Store) DeleteHostAtRevision(ctx context.Context, id, expectedRevision int64) error {
	if expectedRevision < 0 {
		return ErrInventoryRevision
	}
	return s.inventoryChange(ctx, "host_deleted", func(tx *sql.Tx) (string, bool, error) {
		current, err := host(ctx, tx, id)
		if err != nil {
			return "", false, err
		}
		if expectedRevision > 0 && current.Revision != expectedRevision {
			return "", false, ErrInventoryRevision
		}
		var assigned bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM domains WHERE host_id=?)", id).Scan(&assigned); err != nil {
			return "", false, fmt.Errorf("check host assignments: %w", err)
		}
		if assigned {
			return "", false, ErrInventoryInUse
		}
		_, _ = tx.ExecContext(ctx, "DELETE FROM observations WHERE kind IN ('preflight') AND target_id=?", id)
		changed, err := requireRow(tx.ExecContext(ctx, "DELETE FROM hosts WHERE id=?", id))
		return "host:" + strconv.FormatInt(id, 10), changed, err
	})
}

func (s *Store) DeleteDomain(ctx context.Context, id int64) error {
	return s.DeleteDomainAtRevision(ctx, id, 0)
}

func (s *Store) DeleteDomainAtRevision(ctx context.Context, id, expectedRevision int64) error {
	if expectedRevision < 0 {
		return ErrInventoryRevision
	}
	return s.inventoryChange(ctx, "domain_deleted", func(tx *sql.Tx) (string, bool, error) {
		current, err := domain(ctx, tx, id)
		if err != nil {
			return "", false, err
		}
		if expectedRevision > 0 && current.Revision != expectedRevision {
			return "", false, ErrInventoryRevision
		}
		_, _ = tx.ExecContext(ctx, "DELETE FROM observations WHERE kind IN ('dns', 'provider') AND target_id=?", id)
		changed, err := requireRow(tx.ExecContext(ctx, "DELETE FROM domains WHERE id=?", id))
		return "domain:" + strconv.FormatInt(id, 10), changed, err
	})
}

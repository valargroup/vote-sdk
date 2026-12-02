package admin

import (
	"database/sql"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store is a SQLite-backed store for pending validator registrations and
// pending delegate registrations.
type Store struct {
	db *sql.DB
	mu sync.Mutex
}

// NewStore opens (or creates) a SQLite database and runs migrations.
func NewStore(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("set WAL mode: %w", err)
	}

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migration: %w", err)
	}

	return &Store{db: db}, nil
}

func migrate(db *sql.DB) error {
	legacy, err := pendingRegistrationsNeedsRecreate(db)
	if err != nil {
		return err
	}
	if legacy {
		if _, err := db.Exec(`DROP TABLE pending_registrations`); err != nil {
			return err
		}
	}

	_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS pending_registrations (
				operator_address TEXT PRIMARY KEY,
				url              TEXT NOT NULL,
				moniker          TEXT NOT NULL,
				requested_at     INTEGER NOT NULL,
				expires_at       INTEGER NOT NULL
			);

			CREATE INDEX IF NOT EXISTS idx_pending_expires ON pending_registrations (expires_at);

			CREATE TABLE IF NOT EXISTS pending_delegates (
				address      TEXT PRIMARY KEY,
				handle       TEXT NOT NULL,
				proof_url    TEXT NOT NULL,
				proof_id     TEXT NOT NULL,
				requested_at INTEGER NOT NULL,
				expires_at   INTEGER NOT NULL
			);

			CREATE INDEX IF NOT EXISTS idx_pending_delegates_expires ON pending_delegates (expires_at);
	`)
	return err
}

func pendingRegistrationsNeedsRecreate(db *sql.DB) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(pending_registrations)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var defaultValue interface{}
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(cols) == 0 {
		return false, nil
	}

	required := []string{"operator_address", "url", "moniker", "requested_at", "expires_at"}
	for _, name := range required {
		if !cols[name] {
			return true, nil
		}
	}

	legacy := []string{"timestamp", "signature", "pub_key", "first_seen_at", "last_seen_at"}
	for _, name := range legacy {
		if cols[name] {
			return true, nil
		}
	}
	return false, nil
}

// Close closes the underlying database.
func (s *Store) Close() error {
	return s.db.Close()
}

// ListPendingRegistrations returns non-expired pending registrations.
func (s *Store) ListPendingRegistrations() ([]PendingRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Unix()
	rows, err := s.db.Query(
		`SELECT operator_address, url, moniker, requested_at, expires_at
		 FROM pending_registrations WHERE expires_at > ? ORDER BY requested_at`,
		now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var regs []PendingRegistration
	for rows.Next() {
		var r PendingRegistration
		if err := rows.Scan(
			&r.OperatorAddress, &r.URL, &r.Moniker, &r.RequestedAt, &r.ExpiresAt,
		); err != nil {
			return nil, err
		}
		regs = append(regs, r)
	}
	return regs, rows.Err()
}

// UpsertPendingRegistration inserts or updates a pending registration.
// requested_at is preserved on conflict.
func (s *Store) UpsertPendingRegistration(r PendingRegistration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(`
		INSERT INTO pending_registrations (
			operator_address, url, moniker, requested_at, expires_at
		) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(operator_address) DO UPDATE SET
			url = excluded.url,
			moniker = excluded.moniker,
			expires_at = excluded.expires_at,
			requested_at = pending_registrations.requested_at`,
		r.OperatorAddress, r.URL, r.Moniker, r.RequestedAt, r.ExpiresAt,
	)
	return err
}

// RemovePendingRegistration deletes a pending row by operator address.
// Returns true if a row was deleted.
func (s *Store) RemovePendingRegistration(operatorAddress string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec("DELETE FROM pending_registrations WHERE operator_address = ?", operatorAddress)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// EvictExpiredPending deletes pending validator and delegate rows whose
// expires_at is in the past, and returns how many it deleted.
func (s *Store) EvictExpiredPending() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Unix()
	var total int64
	for _, table := range []string{"pending_registrations", "pending_delegates"} {
		res, err := s.db.Exec("DELETE FROM "+table+" WHERE expires_at <= ?", now)
		if err != nil {
			return total, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// ListPendingDelegates returns non-expired pending delegate requests, oldest
// first.
func (s *Store) ListPendingDelegates() ([]PendingDelegate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(
		`SELECT address, handle, proof_url, proof_id, requested_at, expires_at
		 FROM pending_delegates WHERE expires_at > ? ORDER BY requested_at`,
		time.Now().Unix(),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingDelegate
	for rows.Next() {
		var d PendingDelegate
		if err := rows.Scan(&d.Address, &d.Handle, &d.ProofURL, &d.ProofID, &d.RequestedAt, &d.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpsertPendingDelegate writes d as its address's only pending request,
// replacing any earlier one in full.
func (s *Store) UpsertPendingDelegate(d PendingDelegate) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO pending_delegates (address, handle, proof_url, proof_id, requested_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		d.Address, d.Handle, d.ProofURL, d.ProofID, d.RequestedAt, d.ExpiresAt,
	)
	return err
}

// RemovePendingDelegate deletes the pending request of address, if any.
func (s *Store) RemovePendingDelegate(address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, err := s.db.Exec("DELETE FROM pending_delegates WHERE address = ?", address)
	return err
}

package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ManagedUserRepo tracks which Samba usernames have a Unix backing
// account Sambly itself created, as opposed to an existing Unix account.
// This is the sole source of truth for whether Sambly is ever allowed to
// remove the Unix account behind a Samba user -- see
// docs/SECURITY.md: "Samba user lifecycle."
type ManagedUserRepo struct {
	db *sql.DB
}

func NewManagedUserRepo(db *sql.DB) *ManagedUserRepo {
	return &ManagedUserRepo{db: db}
}

func (r *ManagedUserRepo) Mark(ctx context.Context, username string) error {
	_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO samba_managed_users (username, created_at) VALUES (?, ?)`,
		username, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("store: marking %q as Sambly-managed: %w", username, err)
	}
	return nil
}

func (r *ManagedUserRepo) IsManaged(ctx context.Context, username string) (bool, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM samba_managed_users WHERE username = ?`, username).Scan(&n); err != nil {
		return false, fmt.Errorf("store: checking managed status for %q: %w", username, err)
	}
	return n > 0, nil
}

// AllManaged returns every tracked username as a set, for annotating a
// user listing without one query per row.
func (r *ManagedUserRepo) AllManaged(ctx context.Context) (map[string]bool, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT username FROM samba_managed_users`)
	if err != nil {
		return nil, fmt.Errorf("store: listing managed users: %w", err)
	}
	defer rows.Close()

	out := map[string]bool{}
	for rows.Next() {
		var username string
		if err := rows.Scan(&username); err != nil {
			return nil, fmt.Errorf("store: scanning managed user: %w", err)
		}
		out[username] = true
	}
	return out, rows.Err()
}

// Unmark removes the tracking row. Call this once the Unix account
// itself has actually been deleted (or if account creation failed
// partway and is being rolled back) -- not when only the Samba passdb
// entry is removed, since the Unix account may still exist.
func (r *ManagedUserRepo) Unmark(ctx context.Context, username string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM samba_managed_users WHERE username = ?`, username)
	if err != nil {
		return fmt.Errorf("store: unmarking %q: %w", username, err)
	}
	return nil
}

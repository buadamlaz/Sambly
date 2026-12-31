package store

import (
	"context"
	"database/sql"
	"fmt"
)

// SettingsRepo is a generic key/value store for application-wide
// defaults (docs/DATABASE.md: "settings") -- distinct from both Samba
// configuration (lives in smb.conf) and a per-browser preference
// (kept in its cookies, see frontend/src/prefs.js). A value
// stored here is only ever a *default*: a client applies it exactly
// once, the first time it has no preference of its own already saved
// locally, and never overwrites a preference someone already made.
type SettingsRepo struct {
	db *sql.DB
}

func NewSettingsRepo(db *sql.DB) *SettingsRepo {
	return &SettingsRepo{db: db}
}

// All returns every stored key/value pair. A key with no row simply
// isn't present in the map -- callers apply their own hardcoded
// fallback for anything not yet set, e.g. right after a fresh install.
func (r *SettingsRepo) All(ctx context.Context) (map[string]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, fmt.Errorf("store: listing settings: %w", err)
	}
	defer rows.Close()

	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("store: scanning setting: %w", err)
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (r *SettingsRepo) Set(ctx context.Context, key, value string) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("store: setting %q: %w", key, err)
	}
	return nil
}

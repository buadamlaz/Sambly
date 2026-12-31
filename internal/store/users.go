// Package store holds database-backed repositories shared by the HTTP
// handlers. It never contains HTTP or Samba-specific logic.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrNotFound = errors.New("store: not found")
var ErrAlreadyExists = errors.New("store: already exists")

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string
	Locale       string
	Enabled      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type UserRepo struct {
	db *sql.DB
}

func NewUserRepo(db *sql.DB) *UserRepo {
	return &UserRepo{db: db}
}

// Count returns the number of application users. Used to gate the
// first-run setup flow: it must refuse to run once any user exists.
func (r *UserRepo) Count(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: counting users: %w", err)
	}
	return n, nil
}

// Names returns every application user's name, oldest first.
func (r *UserRepo) Names(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT username FROM users ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: listing users: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("store: listing users: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (r *UserRepo) GetByUsername(ctx context.Context, username string) (*User, error) {
	u := &User{}
	var enabled int
	var createdAt, updatedAt string
	err := r.db.QueryRowContext(ctx, `SELECT id, username, password_hash, role, locale, enabled, created_at, updated_at
		FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Locale, &enabled, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: loading user %q: %w", username, err)
	}
	u.Enabled = enabled == 1
	u.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	u.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return u, nil
}

// CreateFirst stores the administrator of first-run setup: it only succeeds
// while there is no user at all. passwordHash must already be an Argon2id
// hash; this layer never sees plaintext. Check and insert are one statement, so of several setup
// requests racing each other exactly one wins; the rest get
// ErrAlreadyExists.
func (r *UserRepo) CreateFirst(ctx context.Context, username, passwordHash, role, locale string) (*User, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := r.db.ExecContext(ctx, `INSERT INTO users (username, password_hash, role, locale, enabled, created_at, updated_at)
		SELECT ?, ?, ?, ?, 1, ?, ? WHERE NOT EXISTS (SELECT 1 FROM users)`, username, passwordHash, role, locale, now, now)
	if err != nil {
		return nil, fmt.Errorf("store: creating first user %q: %w", username, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, fmt.Errorf("store: creating first user %q: %w", username, err)
	} else if n == 0 {
		return nil, ErrAlreadyExists
	}
	return r.GetByUsername(ctx, username)
}

// UpdatePassword replaces a user's own stored password hash -- used by the
// Profile screen's self-service password change. passwordHash must already
// be an Argon2id hash; this layer never sees plaintext.
func (r *UserRepo) UpdatePassword(ctx context.Context, id int64, passwordHash string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := r.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash, now, id)
	if err != nil {
		return fmt.Errorf("store: updating password for user %d: %w", id, err)
	}
	return nil
}

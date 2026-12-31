// Package ratelimit throttles authentication attempts per account and per
// source address, using recorded attempts rather than in-memory counters
// so the limit survives a restart and works correctly with a single
// SQLite-backed process.
package ratelimit

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type LoginLimiter struct {
	db          *sql.DB
	mu          sync.Mutex // makes Begin's check-then-insert one step
	maxAttempts atomic.Int64
	window      atomic.Int64 // nanoseconds -- see SetLimits
}

func NewLoginLimiter(db *sql.DB, maxAttempts int, window time.Duration) *LoginLimiter {
	l := &LoginLimiter{db: db}
	l.SetLimits(maxAttempts, window)
	return l
}

// SetLimits changes the lockout threshold live -- Settings > Security's
// "Failed login lockout" applies it immediately, with no restart
// required. atomic rather than mutex-guarded since Locked reads it
// on every login attempt.
func (l *LoginLimiter) SetLimits(maxAttempts int, window time.Duration) {
	l.maxAttempts.Store(int64(maxAttempts))
	l.window.Store(int64(window))
}

// ParseLockoutValue parses the Settings "login_lockout" value, a closed
// set of "<attempts>:<window minutes>" strings (e.g. "5:15") -- shared by
// the settings HTTP handler and this app's own startup wiring so the
// encoding lives in exactly one place.
func ParseLockoutValue(s string) (maxAttempts int, window time.Duration, ok bool) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	attempts, err := strconv.Atoi(parts[0])
	if err != nil || attempts <= 0 {
		return 0, 0, false
	}
	minutes, err := strconv.Atoi(parts[1])
	if err != nil || minutes <= 0 {
		return 0, 0, false
	}
	return attempts, time.Duration(minutes) * time.Minute, true
}

// Begin decides whether an attempt may go ahead and, if so, counts it as
// failed before the password is even looked at. Requests arriving at the
// same moment therefore can't all pass the check together. Call Succeeded
// with the returned id once the password turned out right.
func (l *LoginLimiter) Begin(ctx context.Context, username, ip string) (id int64, locked bool, retryAfter time.Duration, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	locked, retryAfter, err = l.Locked(ctx, username, ip)
	if err != nil || locked {
		return 0, locked, retryAfter, err
	}
	now := time.Now().UTC()
	// Nothing older than the window matters any more; a day's slack covers
	// a window that is made longer in Settings.
	cutoff := now.Add(-time.Duration(l.window.Load()) - 24*time.Hour)
	if _, err := l.db.ExecContext(ctx, `DELETE FROM login_attempts WHERE created_at < ? AND (success = 0 OR created_at < ?)`,
		cutoff.Format(time.RFC3339Nano), now.Add(-knownAddressFor).Format(time.RFC3339Nano)); err != nil {
		return 0, false, 0, fmt.Errorf("ratelimit: pruning attempts: %w", err)
	}
	res, err := l.db.ExecContext(ctx, `INSERT INTO login_attempts (username, ip, success, created_at) VALUES (?, ?, 0, ?)`,
		username, ip, now.Format(time.RFC3339Nano))
	if err != nil {
		return 0, false, 0, fmt.Errorf("ratelimit: recording attempt: %w", err)
	}
	id, err = res.LastInsertId()
	return id, false, 0, err
}

// Succeeded turns the attempt Begin counted into a successful one.
func (l *LoginLimiter) Succeeded(ctx context.Context, id int64) error {
	if _, err := l.db.ExecContext(ctx, `UPDATE login_attempts SET success = 1 WHERE id = ?`, id); err != nil {
		return fmt.Errorf("ratelimit: recording success: %w", err)
	}
	return nil
}

// Forget drops every recorded attempt, and with it every lock.
func (l *LoginLimiter) Forget(ctx context.Context) error {
	_, err := l.db.ExecContext(ctx, `DELETE FROM login_attempts`)
	return err
}

// Locked reports whether further attempts for username or from ip should
// currently be refused, and for how much longer. Either scope tripping the
// threshold locks the pair, which bounds both credential stuffing (many
// usernames from one address) and distributed brute force (one username
// from many addresses) without a single global lock that could be used to
// deny service to every user at once.
func (l *LoginLimiter) Locked(ctx context.Context, username, ip string) (locked bool, retryAfter time.Duration, err error) {
	since := time.Now().UTC().Add(-time.Duration(l.window.Load()))

	usernameLocked, usernameRetry, err := l.checkScope(ctx, `username = ?`, username, since)
	if err != nil {
		return false, 0, err
	}
	if usernameLocked {
		// Otherwise anyone who can reach the login page could keep the
		// administrator out with a few wrong guesses every few minutes. The
		// address itself still has to stay within its own limit.
		known, err := l.knownAddress(ctx, username, ip)
		if err != nil {
			return false, 0, err
		}
		if known {
			usernameLocked, usernameRetry = false, 0
		}
	}
	ipLocked, ipRetry, err := l.checkScope(ctx, `ip = ?`, ip, since)
	if err != nil {
		return false, 0, err
	}

	if !usernameLocked && !ipLocked {
		return false, 0, nil
	}
	retryAfter = usernameRetry
	if ipRetry > retryAfter {
		retryAfter = ipRetry
	}
	return true, retryAfter, nil
}

// knownAddressFor is how long an address counts as the user's own after a
// successful login from it.
const knownAddressFor = 30 * 24 * time.Hour

// Known reports whether username has signed in from ip before. Unsure is no.
func (l *LoginLimiter) Known(ctx context.Context, username, ip string) bool {
	known, err := l.knownAddress(ctx, username, ip)
	return err == nil && known
}

func (l *LoginLimiter) knownAddress(ctx context.Context, username, ip string) (bool, error) {
	var n int
	err := l.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM login_attempts WHERE username = ? AND ip = ? AND success = 1 AND created_at > ?`,
		username, ip, time.Now().UTC().Add(-knownAddressFor).Format(time.RFC3339Nano)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("ratelimit: querying known address: %w", err)
	}
	return n > 0, nil
}

func (l *LoginLimiter) checkScope(ctx context.Context, whereCol string, value string, since time.Time) (bool, time.Duration, error) {
	var count int
	var oldest sql.NullString
	query := fmt.Sprintf(`SELECT COUNT(1), MIN(created_at) FROM login_attempts
		WHERE %s AND success = 0 AND created_at > ? AND created_at < ?`, whereCol)
	soon := time.Now().UTC().Add(time.Duration(l.window.Load())).Format(time.RFC3339Nano)
	if err := l.db.QueryRowContext(ctx, query, value, since.Format(time.RFC3339Nano), soon).Scan(&count, &oldest); err != nil {
		return false, 0, fmt.Errorf("ratelimit: querying attempts: %w", err)
	}
	if count < int(l.maxAttempts.Load()) || !oldest.Valid {
		return false, 0, nil
	}
	oldestTime, err := time.Parse(time.RFC3339Nano, oldest.String)
	if err != nil {
		return false, 0, fmt.Errorf("ratelimit: parsing attempt time: %w", err)
	}
	// Attempts from the future: the clock was wrong when they were made.
	remaining := min(time.Duration(l.window.Load())-time.Since(oldestTime), time.Duration(l.window.Load()))
	if remaining < 0 {
		remaining = 0
	}
	return true, remaining, nil
}

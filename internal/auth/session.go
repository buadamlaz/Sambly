package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	SessionCookieName = "sambly_session"
	CSRFHeaderName    = "X-CSRF-Token"
)

var (
	ErrInvalidSession = errors.New("auth: invalid session")
	ErrSessionExpired = errors.New("auth: session expired")
)

// Session is an authenticated request's identity, resolved from the
// session cookie against the database.
type Session struct {
	ID        string
	UserID    int64
	Username  string
	Role      string
	Locale    string
	CSRFToken string
	ExpiresAt time.Time
}

// Manager issues and validates server-side sessions. Sessions are opaque
// split tokens: a public id used for the database lookup, and a secret
// whose hash is compared to the stored value, so the database never holds
// a value usable to forge a session.
type Manager struct {
	db              *sql.DB
	idleTimeout     atomic.Int64 // nanoseconds -- see SetIdleTimeout
	absoluteTimeout time.Duration
}

func NewManager(db *sql.DB, idleTimeout, absoluteTimeout time.Duration) *Manager {
	m := &Manager{
		db:              db,
		absoluteTimeout: absoluteTimeout,
	}
	m.idleTimeout.Store(int64(idleTimeout))
	return m
}

// SetIdleTimeout changes the idle timeout live -- Settings > Security's
// "Session timeout" applies it to every request from this moment on,
// including sessions that already exist, with no restart required.
// atomic rather than mutex-guarded since Validate reads it on every
// authenticated request.
func (m *Manager) SetIdleTimeout(d time.Duration) {
	m.idleTimeout.Store(int64(d))
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Create starts a new session for userID and returns the cookie value to
// hand back to the client. The caller is responsible for setting the
// cookie on the response.
func (m *Manager) Create(ctx context.Context, userID int64, ip, userAgent string) (cookieValue string, session *Session, err error) {
	id, err := randomToken(18)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generating session id: %w", err)
	}
	secret, err := randomToken(32)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generating session secret: %w", err)
	}
	csrfToken, err := randomToken(32)
	if err != nil {
		return "", nil, fmt.Errorf("auth: generating csrf token: %w", err)
	}

	hash := sha256.Sum256([]byte(secret))
	now := time.Now().UTC()
	expiresAt := now.Add(m.absoluteTimeout)

	_, err = m.db.ExecContext(ctx, `INSERT INTO sessions
		(id, user_id, token_hash, csrf_token, created_at, last_seen_at, expires_at, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, userID, hash[:], csrfToken,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), expiresAt.Format(time.RFC3339Nano),
		ip, userAgent)
	if err != nil {
		return "", nil, fmt.Errorf("auth: storing session: %w", err)
	}

	var username, role, locale string
	if err := m.db.QueryRowContext(ctx, `SELECT username, role, locale FROM users WHERE id = ?`, userID).
		Scan(&username, &role, &locale); err != nil {
		return "", nil, fmt.Errorf("auth: loading user for session: %w", err)
	}

	return id + "." + secret, &Session{
		ID: id, UserID: userID, Username: username, Role: role, Locale: locale,
		CSRFToken: csrfToken, ExpiresAt: expiresAt,
	}, nil
}

// Validate resolves cookieValue to a live session, enforcing both the
// absolute lifetime and the idle timeout, and refreshes last_seen_at.
func (m *Manager) Validate(ctx context.Context, cookieValue string) (*Session, error) {
	id, secret, ok := strings.Cut(cookieValue, ".")
	if !ok || id == "" || secret == "" {
		return nil, ErrInvalidSession
	}

	var (
		userID                            int64
		storedHash                        []byte
		csrfToken, username, role, locale string
		lastSeenAt, expiresAt             string
	)
	err := m.db.QueryRowContext(ctx, `SELECT s.user_id, s.token_hash, s.csrf_token, s.last_seen_at, s.expires_at,
			u.username, u.role, u.locale
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = ? AND u.enabled = 1`, id).
		Scan(&userID, &storedHash, &csrfToken, &lastSeenAt, &expiresAt, &username, &role, &locale)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidSession
	}
	if err != nil {
		return nil, fmt.Errorf("auth: loading session: %w", err)
	}

	gotHash := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(gotHash[:], storedHash) != 1 {
		return nil, ErrInvalidSession
	}

	now := time.Now().UTC()
	expiry, err := time.Parse(time.RFC3339Nano, expiresAt)
	if err != nil {
		return nil, fmt.Errorf("auth: parsing session expiry: %w", err)
	}
	lastSeen, err := time.Parse(time.RFC3339Nano, lastSeenAt)
	if err != nil {
		return nil, fmt.Errorf("auth: parsing session last-seen: %w", err)
	}
	if now.After(expiry) {
		_ = m.Destroy(ctx, id)
		return nil, ErrSessionExpired
	}
	if now.Sub(lastSeen) > time.Duration(m.idleTimeout.Load()) {
		_ = m.Destroy(ctx, id)
		return nil, ErrSessionExpired
	}

	// Best effort: a disk that is full must not throw out the admin who has
	// come to free some space.
	if _, err := m.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`,
		now.Format(time.RFC3339Nano), id); err != nil {
		slog.WarnContext(ctx, "refreshing session", "error", err)
	}

	return &Session{
		ID: id, UserID: userID, Username: username, Role: role, Locale: locale,
		CSRFToken: csrfToken, ExpiresAt: expiry,
	}, nil
}

// DeleteExpired removes sessions that are over but whose cookie never came
// back.
func (m *Manager) DeleteExpired(ctx context.Context) error {
	now := time.Now().UTC()
	_, err := m.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ? OR last_seen_at < ?`,
		now.Format(time.RFC3339Nano), now.Add(-m.IdleTimeout()).Format(time.RFC3339Nano))
	return err
}

// Destroy invalidates a session server-side (logout, or an expired/invalid
// session encountered during validation).
func (m *Manager) Destroy(ctx context.Context, sessionID string) error {
	_, err := m.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
	return err
}

// DestroyOthers ends every other session belonging to userID, keeping only
// keepSessionID alive -- used when the account's own password changes, so
// a credential someone else obtained can no longer keep using an
// already-open console session.
func (m *Manager) DestroyOthers(ctx context.Context, keepSessionID string, userID int64) error {
	_, err := m.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, keepSessionID)
	return err
}

// SessionInfo describes one open session without anything that could be used
// to take it over.
type SessionInfo struct {
	ID, IP, UserAgent   string
	CreatedAt, LastSeen time.Time
}

// List returns userID's sessions that are still valid, latest activity first.
func (m *Manager) List(ctx context.Context, userID int64) ([]SessionInfo, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id, COALESCE(ip, ''), COALESCE(user_agent, ''), created_at, last_seen_at, expires_at
		FROM sessions WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("auth: listing sessions: %w", err)
	}
	defer rows.Close()
	now, out := time.Now(), []SessionInfo{}
	for rows.Next() {
		var s SessionInfo
		var created, seen, expires string
		if err := rows.Scan(&s.ID, &s.IP, &s.UserAgent, &created, &seen, &expires); err != nil {
			return nil, fmt.Errorf("auth: listing sessions: %w", err)
		}
		s.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		s.LastSeen, _ = time.Parse(time.RFC3339Nano, seen)
		expiry, _ := time.Parse(time.RFC3339Nano, expires)
		if now.After(expiry) || now.Sub(s.LastSeen) > m.IdleTimeout() {
			continue
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b SessionInfo) int { return b.LastSeen.Compare(a.LastSeen) })
	return out, rows.Err()
}

// IdleTimeout returns the currently configured idle timeout -- read by the
// Profile screen to show an approximate "session expires in" countdown.
func (m *Manager) IdleTimeout() time.Duration {
	return time.Duration(m.idleTimeout.Load())
}

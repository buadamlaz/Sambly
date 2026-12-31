// Package audit records security-sensitive actions to an append-only log.
// Entries are written server-side only; no client input can forge one.
package audit

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

type Result string

const (
	ResultOK     Result = "ok"
	ResultDenied Result = "denied"
	ResultError  Result = "error"
)

type Entry struct {
	Actor     string
	Action    string
	Target    string
	Result    Result
	IP        string
	RequestID string
	Detail    string
}

type Logger struct {
	reader  *sql.DB // see ReadFrom
	db      *sql.DB
	enabled atomic.Bool
}

// ReadFrom makes the long searches use a connection of their own (db.OpenReader),
// so that a large log doesn't hold up everything else.
func (l *Logger) ReadFrom(reader *sql.DB) { l.reader = reader }

func (l *Logger) read() *sql.DB {
	if l.reader != nil {
		return l.reader
	}
	return l.db
}

func New(db *sql.DB) *Logger {
	l := &Logger{db: db}
	l.enabled.Store(true)
	return l
}

// SetEnabled toggles whether Log actually writes anything -- Settings >
// Security's "Audit every administrative action" toggle, applied
// immediately with no restart required. Disabling this is a deliberate
// admin choice to stop recording, not a failure mode, so it's a plain
// no-op in Log rather than an error anywhere.
func (l *Logger) SetEnabled(v bool) {
	l.enabled.Store(v)
}

// Log writes an audit entry, unless logging has been turned off via
// SetEnabled. A failure to write is logged to the structured application
// log but does not abort the caller's request — audit logging must never
// become an availability risk for the operation it is describing.
//
// It writes even if ctx is cancelled: otherwise a client that hangs up right
// after its request would leave no trace of what it did.
func (l *Logger) Log(ctx context.Context, e Entry) {
	if !l.enabled.Load() {
		return
	}
	e.Target, e.Detail = shorten(e.Target), shorten(e.Detail)
	ctx = context.WithoutCancel(ctx)
	_, err := l.db.ExecContext(ctx, `INSERT INTO audit_log (ts, actor, action, target, result, ip, request_id, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		time.Now().UTC().Format(time.RFC3339Nano), e.Actor, e.Action, e.Target, string(e.Result), e.IP, e.RequestID, e.Detail)
	if err != nil {
		slog.ErrorContext(ctx, "audit: failed to write entry", "action", e.Action, "error", err)
	}
}

// shorten keeps a refused request from storing megabytes. No real path is
// longer.
func shorten(s string) string {
	const limit = 4096
	s = strings.ToValidUTF8(s, "\uFFFD") // old file names; an export must stay readable
	if len(s) <= limit {
		return s
	}
	return shortenTo(s, limit) + "..."
}

func shortenTo(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "")
}

// Record is an audit entry read back from the log, with its timestamp
// parsed and its database id included for stable ordering.
type Record struct {
	ID        int64
	Timestamp time.Time
	Entry
}

// categoryClauses mirrors the Audit screen's own categoryOf() split
// exactly (frontend/src/views/AuditView.vue) so the server-side filter
// and the counts it returns never drift from what a category tab
// actually means: a non-"ok" result is always "denied" first,
// regardless of what the action itself looks like.
//
// "files" is defined as whatever neither other group claims, built from
// the same two constants so the lists can't drift apart. A new action
// prefix that isn't file-related must be added to one of them:
// conf.applied, global_config.updated and account.password_changed were
// all silently listed under "files" because nobody had.
const (
	securityActions = "(action LIKE 'auth%' OR action LIKE 'guest%' OR action LIKE 'user%' OR action LIKE 'group%' " +
		"OR action LIKE 'account%' OR action LIKE 'setup%' OR action LIKE 'session%' OR action LIKE 'csrf%' " +
		"OR action LIKE 'audit%' OR action LIKE 'logs%')"
	// 'conf%' covers both conf.* (smb.conf writes) and config.* (backups).
	configActions = "(action LIKE 'conf%' OR action LIKE 'global_config%' OR action LIKE 'service%' " +
		"OR action LIKE 'share%' OR action LIKE 'settings%' OR action LIKE 'update%')"
)

var categoryClauses = map[string]string{
	"all":      "1=1",
	"denied":   "result != 'ok'",
	"security": "result = 'ok' AND " + securityActions,
	"config":   "result = 'ok' AND " + configActions,
	"files":    "result = 'ok' AND NOT " + securityActions + " AND NOT " + configActions,
}

// Filter narrows a Paginated query. Category must be one of
// categoryClauses' keys -- the HTTP handler validates this before it
// ever reaches here, so an unrecognized value falling back to "all" is
// just a defensive default, not something a caller should rely on.
type Filter struct {
	Category string
	Query    string // free-text, matched against actor/action/target/detail
}

func (f Filter) whereSQL() (string, []any) {
	clause, ok := categoryClauses[f.Category]
	if !ok {
		clause = categoryClauses["all"]
	}
	where := clause
	var args []any
	if q := shortenTo(strings.TrimSpace(f.Query), 200); q != "" {
		where += " AND (actor LIKE ? ESCAPE '\\' OR action LIKE ? ESCAPE '\\' OR target LIKE ? ESCAPE '\\' OR detail LIKE ? ESCAPE '\\')"
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
		args = append(args, like, like, like, like)
	}
	return where, args
}

// Paginated returns up to limit entries starting at offset, newest-first,
// matching f. Offset-based rather than keyset: the Audit screen's own
// pager lets an admin jump straight to an arbitrary page number, which a
// keyset cursor can't do without walking every page in between. A row
// could in principle shift by one page if new entries are inserted
// between two page loads -- an acceptable, standard tradeoff for a
// numbered pager over a historical log, not a live feed.
func (l *Logger) Paginated(ctx context.Context, f Filter, offset, limit int) ([]Record, error) {
	where, args := f.whereSQL()
	query := `SELECT id, ts, actor, action, target, result, ip, request_id, detail FROM audit_log WHERE ` + where +
		` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := l.read().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("audit: querying paginated entries: %w", err)
	}
	defer rows.Close()

	var out []Record
	for rows.Next() {
		var r Record
		var ts string
		var result string
		var target, ip, requestID, detail sql.NullString
		if err := rows.Scan(&r.ID, &ts, &r.Actor, &r.Action, &target, &result, &ip, &requestID, &detail); err != nil {
			return nil, fmt.Errorf("audit: scanning entry: %w", err)
		}
		r.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		r.Result = Result(result)
		r.Target = target.String
		r.IP = ip.String
		r.RequestID = requestID.String
		r.Detail = detail.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// Count returns how many entries match f (category and search text
// together) -- the pager's "of {total}" and page-count math, distinct
// from CategoryCounts' whole-table, search-independent tab badges.
func (l *Logger) Count(ctx context.Context, f Filter) (int, error) {
	where, args := f.whereSQL()
	var n int
	if err := l.read().QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_log WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("audit: counting matches: %w", err)
	}
	return n, nil
}

// CategoryCounts returns how many entries currently fall into each
// category, across the whole retained table -- deliberately independent
// of any search text, matching the Audit screen's own filter-tab badges
// (which have never reflected the search box, only the category split).
func (l *Logger) CategoryCounts(ctx context.Context) (map[string]int, error) {
	cats := slices.Sorted(maps.Keys(categoryClauses))
	sums, dest, n := make([]string, len(cats)), make([]any, len(cats)), make([]int, len(cats))
	for i, cat := range cats {
		sums[i], dest[i] = "COUNT(CASE WHEN "+categoryClauses[cat]+" THEN 1 END)", &n[i]
	}
	if err := l.read().QueryRowContext(ctx, `SELECT `+strings.Join(sums, ", ")+` FROM audit_log`).Scan(dest...); err != nil {
		return nil, fmt.Errorf("audit: counting categories: %w", err)
	}
	counts := make(map[string]int, len(cats))
	for i, cat := range cats {
		counts[cat] = n[i]
	}
	return counts, nil
}

// PruneOlderThan deletes every entry older than days and returns how many
// rows were removed. Called on a timer (see cmd/sambly/main.go) and once
// immediately whenever an admin changes the retention setting, so a
// shorter retention takes effect promptly rather than waiting for the
// next tick.
func (l *Logger) PruneOlderThan(ctx context.Context, days int) (int64, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339Nano)
	// If even the newest entry is that old, either nothing has happened since
	// or the clock is wrong. Nothing is lost by keeping them.
	var recent int
	if err := l.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE ts >= ?)`, cutoff).Scan(&recent); err != nil || recent == 0 {
		return 0, err
	}
	res, err := l.db.ExecContext(ctx, `DELETE FROM audit_log WHERE ts < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("audit: pruning entries older than %d days: %w", days, err)
	}
	return res.RowsAffected()
}

// LastForActions returns the most recent successful entry whose Action is
// one of actions, or ok=false if none exists -- used to label "modified
// by" on a resource with no audit trail of its own, such as smb.conf,
// which is edited through several different actions (share.created,
// conf.applied, ...) rather than one.
func (l *Logger) LastForActions(ctx context.Context, actions []string) (Record, bool, error) {
	if len(actions) == 0 {
		return Record{}, false, nil
	}
	placeholders := make([]string, len(actions))
	args := make([]any, len(actions))
	for i, a := range actions {
		placeholders[i] = "?"
		args[i] = a
	}
	query := `SELECT id, ts, actor, action, target, result, ip, request_id, detail
		FROM audit_log WHERE action IN (` + strings.Join(placeholders, ",") + `) AND result = 'ok'
		ORDER BY id DESC LIMIT 1`

	var r Record
	var ts, result string
	var target, ip, requestID, detail sql.NullString
	err := l.db.QueryRowContext(ctx, query, args...).Scan(&r.ID, &ts, &r.Actor, &r.Action, &target, &result, &ip, &requestID, &detail)
	if err == sql.ErrNoRows {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("audit: querying last action: %w", err)
	}
	r.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
	r.Result = Result(result)
	r.Target = target.String
	r.IP = ip.String
	r.RequestID = requestID.String
	r.Detail = detail.String
	return r, true, nil
}

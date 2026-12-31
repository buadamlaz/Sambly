package audit

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/buadamlaz/sambly/internal/db"
)

func newTestLogger(t *testing.T) *Logger {
	t.Helper()
	dir := t.TempDir()
	sqlDB, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("opening test db: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	return New(sqlDB)
}

// seed inserts n entries with distinct, strictly increasing timestamps
// (newest last), each `daysOld` days before now, cycling through a fixed
// action/result pattern that exercises every category.
func seed(t *testing.T, l *Logger, n, daysOld int) {
	t.Helper()
	base := time.Now().UTC().AddDate(0, 0, -daysOld)
	pattern := []struct {
		action string
		result Result
	}{
		{"auth.login.success", ResultOK}, // security
		{"share.created", ResultOK},      // config
		{"file.uploaded", ResultOK},      // files
		{"file.deleted", ResultDenied},   // denied (result overrides category)
	}
	for i := 0; i < n; i++ {
		p := pattern[i%len(pattern)]
		ts := base.Add(time.Duration(i) * time.Second)
		if _, err := l.db.ExecContext(context.Background(),
			`INSERT INTO audit_log (ts, actor, action, target, result, ip, request_id, detail)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			ts.Format(time.RFC3339Nano), "tester", p.action, "target", string(p.result), "127.0.0.1", "", "",
		); err != nil {
			t.Fatalf("seeding entry %d: %v", i, err)
		}
	}
}

func TestPaginatedOffset(t *testing.T) {
	l := newTestLogger(t)
	seed(t, l, 120, 0)

	page1, err := l.Paginated(context.Background(), Filter{Category: "all"}, 0, 50)
	if err != nil {
		t.Fatalf("page1: %v", err)
	}
	if len(page1) != 50 {
		t.Fatalf("page1: got %d entries, want 50", len(page1))
	}
	if page1[0].Target != "target" {
		t.Fatalf("sanity check on page1[0] failed: %+v", page1[0])
	}

	page2, err := l.Paginated(context.Background(), Filter{Category: "all"}, 50, 50)
	if err != nil {
		t.Fatalf("page2: %v", err)
	}
	if len(page2) != 50 {
		t.Fatalf("page2: got %d entries, want 50", len(page2))
	}
	// Newest-first, no overlap and no gap between consecutive offset pages.
	if page2[0].ID != page1[len(page1)-1].ID-1 {
		t.Fatalf("page2's first id (%d) should be exactly one less than page1's last id (%d)", page2[0].ID, page1[len(page1)-1].ID)
	}

	page3, err := l.Paginated(context.Background(), Filter{Category: "all"}, 100, 50)
	if err != nil {
		t.Fatalf("page3: %v", err)
	}
	if len(page3) != 20 {
		t.Fatalf("page3: got %d entries, want the remaining 20", len(page3))
	}

	// Jumping straight to an arbitrary page (not just sequential "next")
	// is the whole point of offset pagination over a keyset cursor here.
	jump, err := l.Paginated(context.Background(), Filter{Category: "all"}, 100, 50)
	if err != nil {
		t.Fatalf("jump: %v", err)
	}
	if len(jump) != len(page3) || jump[0].ID != page3[0].ID {
		t.Fatalf("jumping directly to offset 100 did not match sequentially reaching it")
	}
}

func TestCount(t *testing.T) {
	l := newTestLogger(t)
	seed(t, l, 40, 0) // 10 of each: security, config, files, denied

	n, err := l.Count(context.Background(), Filter{Category: "all"})
	if err != nil {
		t.Fatalf("count all: %v", err)
	}
	if n != 40 {
		t.Fatalf("count all = %d, want 40", n)
	}

	n, err = l.Count(context.Background(), Filter{Category: "security"})
	if err != nil {
		t.Fatalf("count security: %v", err)
	}
	if n != 10 {
		t.Fatalf("count security = %d, want 10", n)
	}

	n, err = l.Count(context.Background(), Filter{Category: "all", Query: "share.created"})
	if err != nil {
		t.Fatalf("count with query: %v", err)
	}
	if n != 10 {
		t.Fatalf("count with query 'share.created' = %d, want 10", n)
	}
}

func TestPaginatedCategoryAndSearch(t *testing.T) {
	l := newTestLogger(t)
	seed(t, l, 40, 0) // 10 of each: security, config, files, denied

	sec, err := l.Paginated(context.Background(), Filter{Category: "security"}, 0, 100)
	if err != nil {
		t.Fatalf("security: %v", err)
	}
	if len(sec) != 10 {
		t.Fatalf("security: got %d, want 10", len(sec))
	}
	for _, r := range sec {
		if r.Action != "auth.login.success" || r.Result != ResultOK {
			t.Fatalf("security filter leaked a non-security row: %+v", r)
		}
	}

	denied, err := l.Paginated(context.Background(), Filter{Category: "denied"}, 0, 100)
	if err != nil {
		t.Fatalf("denied: %v", err)
	}
	if len(denied) != 10 {
		t.Fatalf("denied: got %d, want 10", len(denied))
	}
	for _, r := range denied {
		if r.Result == ResultOK {
			t.Fatalf("denied filter leaked an ok-result row: %+v", r)
		}
	}

	bySearch, err := l.Paginated(context.Background(), Filter{Category: "all", Query: "share.created"}, 0, 100)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(bySearch) != 10 {
		t.Fatalf("search 'share.created': got %d, want 10", len(bySearch))
	}
}

func TestCategoryCountsIgnoresQuery(t *testing.T) {
	l := newTestLogger(t)
	seed(t, l, 40, 0)

	counts, err := l.CategoryCounts(context.Background())
	if err != nil {
		t.Fatalf("counts: %v", err)
	}
	want := map[string]int{"all": 40, "security": 10, "config": 10, "files": 10, "denied": 10}
	for cat, n := range want {
		if counts[cat] != n {
			t.Errorf("counts[%q] = %d, want %d", cat, counts[cat], n)
		}
	}
}

// TestSettingsActionsAreConfigCategory guards against a real bug found by
// a live security/activity pass: settings.updated (Settings screen saves)
// didn't match any of the "config" category's prefixes (config/service/
// share), so every Settings change silently fell into the "files"
// catch-all -- an admin filtering the Audit screen by "Configuration"
// never saw a session-timeout, lockout-policy, or audit-toggle change.
func TestSettingsActionsAreConfigCategory(t *testing.T) {
	l := newTestLogger(t)
	l.Log(context.Background(), Entry{
		Actor: "tester", Action: "settings.updated", Target: "date_format",
		Result: ResultOK, IP: "127.0.0.1",
	})

	config, err := l.Paginated(context.Background(), Filter{Category: "config"}, 0, 10)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if len(config) != 1 || config[0].Action != "settings.updated" {
		t.Fatalf("expected settings.updated under category=config, got %+v", config)
	}

	files, err := l.Paginated(context.Background(), Filter{Category: "files"}, 0, 10)
	if err != nil {
		t.Fatalf("files: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("settings.updated leaked into category=files: %+v", files)
	}
}

// TestEveryActionHasTheRightCategory covers every action name the HTTP
// handlers log. conf.applied (every smb.conf editor save) was found in use
// under "files", since only "config%" was matched.
func TestEveryActionHasTheRightCategory(t *testing.T) {
	want := map[string][]string{
		"security": {
			"account.password_changed", "audit.exported", "auth.login.failed", "auth.login.success",
			"auth.logout", "auth.session_closed", "group.created", "group.deleted", "logs.downloaded", "session.disconnected",
			"setup.completed", "user.created", "user.deleted", "user.disabled", "user.enabled",
			"user.password_changed", "user.unix_account_removed",
		},
		"config": {
			"conf.applied", "conf.restored", "config.backup.created", "config.backup.downloaded",
			"global_config.updated", "service.disabled", "service.enabled", "service.reloaded",
			"service.restarted", "service.started", "service.stopped", "settings.updated",
			"share.created", "share.deleted", "share.disabled", "share.enabled", "share.updated",
			"update.failed", "update.installed", "update.rolled_back", "update.started",
		},
		"files": {
			"file.compressed", "file.copied", "file.created", "file.deleted", "file.downloaded",
			"file.edited", "file.extracted", "file.handle_closed", "file.mkdir", "file.moved",
			"file.permissions_changed", "file.renamed", "file.uploaded",
		},
	}
	l := newTestLogger(t)
	for _, actions := range want {
		for _, a := range actions {
			l.Log(context.Background(), Entry{Actor: "tester", Action: a, Result: ResultOK, IP: "127.0.0.1"})
		}
	}
	for category, actions := range want {
		got, err := l.Paginated(context.Background(), Filter{Category: category}, 0, 100)
		if err != nil {
			t.Fatalf("%s: %v", category, err)
		}
		seen := map[string]bool{}
		for _, r := range got {
			seen[r.Action] = true
		}
		for _, a := range actions {
			if !seen[a] {
				t.Errorf("%s is missing from category %q", a, category)
			}
		}
		if len(got) != len(actions) {
			t.Errorf("category %q has %d entries, want %d", category, len(got), len(actions))
		}
	}
}

func TestPruneOlderThan(t *testing.T) {
	l := newTestLogger(t)
	seed(t, l, 5, 100) // 5 entries, 100 days old
	seed(t, l, 5, 1)   // 5 entries, 1 day old

	n, err := l.PruneOlderThan(context.Background(), 30)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n != 5 {
		t.Fatalf("pruned %d rows, want 5 (only the 100-day-old batch)", n)
	}

	remaining, err := l.Paginated(context.Background(), Filter{Category: "all"}, 0, 100)
	if err != nil {
		t.Fatalf("listing remaining: %v", err)
	}
	if len(remaining) != 5 {
		t.Fatalf("remaining entries = %d, want 5", len(remaining))
	}

	// Pruning again with nothing left to remove must be a clean no-op,
	// not an error.
	n2, err := l.PruneOlderThan(context.Background(), 30)
	if err != nil {
		t.Fatalf("second prune: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("second prune removed %d rows, want 0", n2)
	}
}

func TestLogWritesAfterTheClientHungUp(t *testing.T) {
	l := newTestLogger(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.Log(ctx, Entry{Actor: "a", Action: "file.deleted", Result: ResultOK})
	if n, err := l.Count(context.Background(), Filter{Category: "all"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

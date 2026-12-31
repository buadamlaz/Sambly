package audit

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/buadamlaz/sambly/internal/db"
)

func TestWrongClockDoesNotEmptyTheLog(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l, ctx := New(d), context.Background()
	add := func(ts string) {
		if _, err := d.Exec(`INSERT INTO audit_log (ts, actor, action, target, result) VALUES (?, 'a', 'share.created', 't', 'ok')`, ts); err != nil {
			t.Fatal(err)
		}
	}
	add("2001-01-01T00:00:00Z")
	if n, err := l.PruneOlderThan(ctx, 30); n != 0 || err != nil {
		t.Errorf("everything is old, so the clock may be wrong: %d %v", n, err)
	}
	l.Log(ctx, Entry{Actor: "a", Action: "auth.login.success", Target: "caf\xe9", Result: ResultOK})
	if n, err := l.PruneOlderThan(ctx, 30); n != 1 || err != nil {
		t.Errorf("%d %v", n, err)
	}
	counts, err := l.CategoryCounts(ctx)
	if err != nil || counts["all"] != 1 || counts["security"] != 1 || counts["config"] != 0 {
		t.Errorf("%v %v", counts, err)
	}
}

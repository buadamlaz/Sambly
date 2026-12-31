package ratelimit

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/buadamlaz/sambly/internal/db"
	"github.com/buadamlaz/sambly/internal/store"
)

func TestParallelAttemptsCannotOutrunTheLimit(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	l := NewLoginLimiter(sqlDB, 5, 15*time.Minute)
	ctx := context.Background()
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if _, locked, _, err := l.Begin(ctx, "admin", "1.2.3.4"); err == nil && !locked {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 5 {
		t.Errorf("%d attempts went through, want 5", allowed.Load())
	}
	// A right password gives its attempt back.
	id, _, _, _ := l.Begin(ctx, "b", "5.6.7.8")
	l.Succeeded(ctx, id)
	var failed int
	sqlDB.QueryRow(`SELECT COUNT(*) FROM login_attempts WHERE username = 'b' AND success = 0`).Scan(&failed)
	if failed != 0 {
		t.Error("success still counted as a failure")
	}
	// Old rows go away.
	sqlDB.Exec(`UPDATE login_attempts SET created_at = '2020-01-01T00:00:00Z'`)
	l.Begin(ctx, "c", "9.9.9.9")
	var n int
	sqlDB.QueryRow(`SELECT COUNT(*) FROM login_attempts`).Scan(&n)
	if n != 1 {
		t.Errorf("%d rows left after pruning", n)
	}
}

func TestOnlyOneFirstAdmin(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	users := store.NewUserRepo(sqlDB)
	var created atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if _, err := users.CreateFirst(context.Background(), "admin"+string(rune('a'+i)), "h", "admin", "en"); err == nil {
				created.Add(1)
			} else if err != store.ErrAlreadyExists {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Errorf("%d admins created", created.Load())
	}
}

func TestStrangersCannotLockTheAdminOut(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	l, ctx := NewLoginLimiter(sqlDB, 5, 15*time.Minute), context.Background()
	id, _, _, _ := l.Begin(ctx, "admin", "10.0.0.1")
	l.Succeeded(ctx, id)
	for _, ip := range []string{"6.6.6.1", "6.6.6.2", "6.6.6.3", "6.6.6.4", "6.6.6.5"} {
		l.Begin(ctx, "admin", ip)
	}
	if _, locked, _, _ := l.Begin(ctx, "admin", "6.6.6.6"); !locked {
		t.Error("a sixth stranger may still guess")
	}
	for i := range 5 {
		if _, locked, _, _ := l.Begin(ctx, "admin", "10.0.0.1"); locked {
			t.Fatalf("the admin's own address was locked at attempt %d", i+1)
		}
	}
	if _, locked, _, _ := l.Begin(ctx, "admin", "10.0.0.1"); !locked {
		t.Error("the admin's own address has no limit of its own")
	}
}

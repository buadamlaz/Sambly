package ratelimit

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/buadamlaz/sambly/internal/db"
)

func TestAttemptsFromTheFutureDoNotLockForLong(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := NewLoginLimiter(d, 3, 15*time.Minute)
	for range 5 {
		if _, err := d.Exec(`INSERT INTO login_attempts (username, ip, success, created_at) VALUES ('u', '10.0.0.1', 0, ?)`,
			time.Now().UTC().AddDate(1, 0, 0).Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	if locked, retry, err := l.Locked(context.Background(), "u", "10.0.0.1"); err != nil || (locked && retry > 15*time.Minute) {
		t.Errorf("%v %v %v", locked, retry, err)
	}
}

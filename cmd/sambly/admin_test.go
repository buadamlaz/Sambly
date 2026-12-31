package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/db"
	"github.com/buadamlaz/sambly/internal/httpserver"
	"github.com/buadamlaz/sambly/internal/store"
)

func TestAdminCommand(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "c.yaml")
	os.WriteFile(conf, []byte("database: {path: '"+filepath.Join(dir, "s.db")+"'}\n"), 0o600)
	run := func(in string, args ...string) (int, string) {
		var out, errOut bytes.Buffer
		return adminCommand(conf, args, strings.NewReader(in), &out, &errOut), strings.TrimSpace(out.String())
	}
	works := func(name, password string) bool {
		d, err := db.Open(filepath.Join(dir, "s.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		u, err := store.NewUserRepo(d).GetByUsername(context.Background(), name)
		if err != nil {
			return false
		}
		ok, _ := auth.VerifyPassword(u.PasswordHash, password)
		return ok
	}

	for _, c := range []struct {
		in   string
		args []string
		code int
	}{
		{"", []string{"admin"}, exitUsage}, {"", []string{"admin", "set"}, exitUsage}, {"", []string{"x", "set", "ali"}, exitUsage},
		{"Abc!1234", []string{"admin", "set", "a b"}, exitBadName}, {"kisa\n", []string{"admin", "set", "ali"}, exitWeak},
	} {
		if code, _ := run(c.in, c.args...); code != c.code {
			t.Errorf("%v: %d", c.args, code)
		}
	}
	if code, out := run("Abc! 1234\r\nrest\n", "admin", "set", "ali"); code != 0 || out != "" || !works("ali", "Abc! 1234") {
		t.Fatal(code, out)
	}
	if code, out := run("", "admin", "list"); code != 0 || out != "ali" {
		t.Error(code, out)
	}
	if code, _ := run("", "admin", "set", "veli"); code != exitNotAdmin {
		t.Error("second administrator", code)
	}

	d, _ := db.Open(filepath.Join(dir, "s.db"))
	m := auth.NewManager(d, time.Hour, time.Hour)
	cookie, _, err := m.Create(context.Background(), 1, "ip", "ua")
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	code, password := run("\n", "admin", "set", "ali")
	if code != 0 || len(password) != 10 || !works("ali", password) || works("ali", "Abc! 1234") {
		t.Error(code, len(password))
	}
	d, _ = db.Open(filepath.Join(dir, "s.db"))
	defer d.Close()
	if _, err := auth.NewManager(d, time.Hour, time.Hour).Validate(context.Background(), cookie); err == nil {
		t.Error("old session still open")
	}
	if code := adminCommand(filepath.Join(dir, "none"), []string{"admin", "list"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); code != exitFailed {
		t.Error("missing configuration", code)
	}
}

func TestRandomPassword(t *testing.T) {
	shape := regexp.MustCompile(`^[A-Za-z2-9][A-Za-z2-9._#!-]{8}[A-Za-z2-9]$`)
	seen := map[string]bool{}
	for range 5000 {
		p := randomPassword()
		if !shape.MatchString(p) || !httpserver.ValidAdminPassword(p) || seen[p] ||
			!strings.ContainsAny(p, "23456789") || !strings.ContainsAny(p, "-_.#!") {
			t.Fatalf("bad password %q", p)
		}
		seen[p] = true
	}
}

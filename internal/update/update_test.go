package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// release is a fake release server; its "programs" are shell scripts.
type release struct {
	priv  ed25519.PrivateKey
	files map[string][]byte
}

func (r *release) publish(m Manifest, program string) {
	raw, _ := json.Marshal(m)
	r.files["/latest/download/"+ManifestName] = raw
	r.files["/latest/download/"+SignatureName] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(r.priv, raw)))
	r.files["/download/v"+m.Version+"/sambly"] = []byte(program)
}

func manifestFor(version, program string) Manifest {
	sum := sha256.Sum256([]byte(program))
	return Manifest{Version: version, Files: map[string]File{Platform(): {Name: "sambly", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(program))}}}
}

func script(version, onCheck string) string {
	return "#!/bin/sh\ncase \"$1\" in --version) echo sambly " + version + ";; *) " + onCheck + ";; esac\n"
}

func setup(t *testing.T) (*Updater, *release, chan struct{}, string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	r := &release{priv: priv, files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if data, ok := r.files[q.URL.Path]; ok {
			w.Write(data)
			return
		}
		http.NotFound(w, q)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	program := filepath.Join(dir, "sambly")
	os.WriteFile(program, []byte("old"), 0o755)
	os.WriteFile(filepath.Join(dir, "s.db"), []byte("data"), 0o600)
	restarted := make(chan struct{}, 1)
	u := New(Options{Version: "1.2.3", Source: srv.URL, Program: program, Database: filepath.Join(dir, "s.db"), ConfigPath: "c",
		Backup:  func(_ context.Context, to string) error { return os.WriteFile(to, []byte("data"), 0o600) },
		Restart: func() { restarted <- struct{}{} }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	u.key = pub
	return u, r, restarted, dir
}

func wait(t *testing.T, u *Updater, restarted chan struct{}) error {
	t.Helper()
	for range 500 {
		select {
		case <-restarted:
			return nil
		default:
		}
		if s := u.Status(); s.Installing == "" {
			return s.InstallErr
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("still installing")
	return nil
}

func TestInstall(t *testing.T) {
	u, r, restarted, dir := setup(t)
	p := script("1.2.10", "exit 0")
	r.publish(manifestFor("1.2.10", p), p)
	if err := u.Install("1.2.10", "a", "ip"); err != ErrNoUpdate {
		t.Error("installed without a check", err)
	}
	if err := u.Check(context.Background()); err != nil || !u.Status().Available {
		t.Fatal(err)
	}
	if err := u.Install("1.2.11", "a", "ip"); err != ErrNoUpdate {
		t.Error("installed another version", err)
	}
	if err := u.Install("1.2.10", "a", "ip"); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, u, restarted); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "s.db")
	read := func(n string) string { b, _ := os.ReadFile(filepath.Join(dir, n)); return string(b) }
	if read("sambly") != p || read("sambly.old") != "old" {
		t.Fatal("program not replaced")
	}

	// Two starts that get nowhere; on the third the old one comes back.
	for range maxStarts {
		if trial, back, err := Begin("1.2.10", u.opt.Program, db); trial == nil || back || err != nil {
			t.Fatal(trial, back, err)
		}
	}
	os.WriteFile(db, []byte("migrated"), 0o600)
	if _, back, err := Begin("1.2.10", u.opt.Program, db); !back || err != nil {
		t.Fatal(back, err)
	}
	if read("sambly") != "old" || read("s.db") != "data" || readResult(dir).OK {
		t.Error("not rolled back")
	}
	if trial, back, err := Begin("1.2.3", u.opt.Program, db); trial != nil || back || err != nil {
		t.Error(trial, back, err)
	}
	n := 0
	for range 2 {
		LogOnce(db, u.opt.Logger, func(res Result) { n++ })
	}
	if n != 1 {
		t.Error("logged", n)
	}
	for _, e := range []string{"sambly.new", trialName, pendingName} {
		if _, err := os.Stat(filepath.Join(dir, e)); err == nil {
			t.Error("left behind", e)
		}
	}
}

func TestConfirmedUpdateStays(t *testing.T) {
	u, r, restarted, _ := setup(t)
	p := script("2.0.0", "exit 0")
	r.publish(manifestFor("2.0.0", p), p)
	u.Check(context.Background())
	u.Install("2.0.0", "a", "ip")
	if err := wait(t, u, restarted); err != nil {
		t.Fatal(err)
	}
	trial, _, err := Begin("2.0.0", u.opt.Program, u.opt.Database)
	if err != nil || trial.Confirm() != nil {
		t.Fatal(err)
	}
	for range 5 {
		if trial, back, err := Begin("2.0.0", u.opt.Program, u.opt.Database); trial != nil || back || err != nil {
			t.Fatal(trial, back, err)
		}
	}
}

func TestBadReleasesChangeNothing(t *testing.T) {
	good := script("2.0.0", "exit 0")
	for name, c := range map[string]struct {
		change func(u *Updater, r *release)
		check  error
		inst   error
	}{
		"other key": {func(u *Updater, r *release) {
			_, r.priv, _ = ed25519.GenerateKey(nil)
			r.publish(manifestFor("2.0.0", good), good)
		}, ErrSignature, nil},
		"changed manifest": {func(u *Updater, r *release) {
			raw, _ := json.Marshal(manifestFor("9.0.0", good))
			r.files["/latest/download/"+ManifestName] = raw
		}, ErrSignature, nil},
		"no signature": {func(u *Updater, r *release) { delete(r.files, "/latest/download/"+SignatureName) }, ErrUnreachable, nil},
		"no key":       {func(u *Updater, r *release) { u.key = nil }, ErrUnsupported, nil},
		"path as name": {func(u *Updater, r *release) {
			m := manifestFor("2.0.0", good)
			f := m.Files[Platform()]
			f.Name = "../../x"
			m.Files[Platform()] = f
			r.publish(m, good)
		}, ErrManifest, nil},
		"odd version":    {func(u *Updater, r *release) { r.publish(manifestFor("2.0.0/../x", good), good) }, ErrManifest, nil},
		"other platform": {func(u *Updater, r *release) { r.publish(Manifest{Version: "2.0.0"}, good) }, ErrPlatform, nil},
		"older":          {func(u *Updater, r *release) { r.publish(manifestFor("1.2.2", good), good) }, nil, ErrNoUpdate},
		"same":           {func(u *Updater, r *release) { r.publish(manifestFor("1.2.3", good), good) }, nil, ErrNoUpdate},
		"changed file":   {func(u *Updater, r *release) { r.files["/download/v2.0.0/sambly"] = []byte(good + "#") }, nil, ErrChecksum},
		"cut file":       {func(u *Updater, r *release) { r.files["/download/v2.0.0/sambly"] = []byte(good[:9]) }, nil, ErrChecksum},
		"lies about its version": {func(u *Updater, r *release) {
			p := script("1.0.0", "exit 0")
			r.publish(manifestFor("2.0.0", p), p)
		}, nil, ErrTrial},
		"fails the check": {func(u *Updater, r *release) {
			p := script("2.0.0", "exit 1")
			r.publish(manifestFor("2.0.0", p), p)
		}, nil, ErrTrial},
		"not a program": {func(u *Updater, r *release) { r.publish(manifestFor("2.0.0", "x"), "x") }, nil, ErrTrial},
	} {
		t.Run(name, func(t *testing.T) {
			u, r, restarted, dir := setup(t)
			r.publish(manifestFor("2.0.0", good), good)
			c.change(u, r)
			if err := u.Check(context.Background()); !errors.Is(err, c.check) {
				t.Fatal("check", err)
			}
			version := "2.0.0"
			if s := u.Status(); c.inst == ErrNoUpdate {
				version = s.Latest
			}
			err := u.Install(version, "a", "ip")
			if err == nil {
				err = wait(t, u, restarted)
			}
			if c.check == nil && !errors.Is(err, c.inst) || err == nil {
				t.Error("install", err)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "sambly")); string(b) != "old" {
				t.Error("program changed")
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(left) != 0 {
				t.Error(left)
			}
			if _, err := os.Stat(filepath.Join(dir, pendingName)); err == nil {
				t.Error("pending")
			}
		})
	}
}

func TestNewer(t *testing.T) {
	for _, c := range [][2]string{{"1.0.1", "1.0.0"}, {"1.10.0", "1.9.9"}, {"2.0.0", "1.99.99"}} {
		if !Newer(c[0], c[1]) || Newer(c[1], c[0]) || Newer(c[0], c[0]) {
			t.Error(c)
		}
	}
	for _, v := range []string{"dev", "1.0", "v1.0.0", "1.0.0-beta.1", "01.0.0", "1.0.0\n", ""} {
		if ValidVersion(v) {
			t.Errorf("%q", v)
		}
	}
}

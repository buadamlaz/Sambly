package update

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

// Next to the database.
const (
	pendingName = "update-pending.json"
	resultName  = "update-result.json"
	backupName  = "sambly-before-update.db"
	trialName   = "update-trial.db"
)

// maxStarts is how often a new version may start without ever getting as far
// as Confirm before the old one is put back.
const maxStarts = 2

// pending exists from the moment the new program is in place until it has
// shown that it works.
type pending struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Actor  string `json:"actor"`
	IP     string `json:"ip"`
	Starts int    `json:"starts"`
}

// Result is the outcome of the last installation.
type Result struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Actor  string `json:"actor"`
	IP     string `json:"ip"`
	OK     bool   `json:"ok"`
	Logged bool   `json:"logged"` // is in the audit log
}

// Trial is a new version's probation after an update.
type Trial struct {
	program, database string
	p                 pending
}

// Begin must run before anything that can fail. It returns nil unless this is
// the first run after an update, and rolledBack if the old program is in
// place again and has to be started instead of this one.
func Begin(version, program, database string) (t *Trial, rolledBack bool, err error) {
	path := filepath.Join(filepath.Dir(database), pendingName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	t = &Trial{program: program, database: database}
	if json.Unmarshal(data, &t.p) != nil || t.p.To != version {
		// Interrupted before the new program was in place, or replaced by
		// hand since.
		return nil, false, os.Remove(path)
	}
	t.p.Starts++
	if t.p.Starts > maxStarts {
		return nil, true, t.Rollback()
	}
	return t, false, writeJSON(path, t.p)
}

// Confirm ends the probation: the new version works.
func (t *Trial) Confirm() error { return t.finish(true) }

// Rollback puts the old program and the database it knew back. The database
// must be closed.
func (t *Trial) Rollback() error {
	dir := filepath.Dir(t.database)
	if _, err := os.Stat(t.program + ".old"); err != nil {
		return err
	}
	restored := t.database + ".restored"
	if err := copyFile(filepath.Join(dir, backupName), restored, 0o600); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(t.database + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Rename(restored, t.database); err != nil {
		return err
	}
	if err := os.Rename(t.program+".old", t.program); err != nil {
		return err
	}
	return t.finish(false)
}

func (t *Trial) finish(ok bool) error {
	dir := filepath.Dir(t.database)
	if err := writeJSON(filepath.Join(dir, resultName), Result{From: t.p.From, To: t.p.To, Actor: t.p.Actor, IP: t.p.IP, OK: ok}); err != nil {
		return err
	}
	return os.Remove(filepath.Join(dir, pendingName))
}

func readResult(dir string) *Result {
	data, err := os.ReadFile(filepath.Join(dir, resultName))
	r := &Result{}
	if err != nil || json.Unmarshal(data, r) != nil {
		return nil
	}
	return r
}

// LogOnce hands the last result to log unless that has happened before.
func LogOnce(database string, logger *slog.Logger, log func(Result)) {
	dir := filepath.Dir(database)
	r := readResult(dir)
	if r == nil || r.Logged {
		return
	}
	log(*r)
	r.Logged = true
	if err := writeJSON(filepath.Join(dir, resultName), *r); err != nil {
		logger.Warn("recording the update's result", "error", err)
	}
}

// writeJSON replaces path in one step and survives a power cut.
func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(path))
}

// copyFile writes a complete copy or nothing.
func copyFile(from, to string, perm os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".tmp"
	os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(perm)
	}
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, to)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

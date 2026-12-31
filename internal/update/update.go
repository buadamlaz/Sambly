package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// DefaultSource is where releases are published.
const DefaultSource = "https://github.com/buadamlaz/Sambly/releases"

var (
	ErrUnsupported = errors.New("update: this copy can't update itself")
	ErrNoUpdate    = errors.New("update: that version is not on offer")
	ErrBusy        = errors.New("update: an update is already running")
	ErrPlatform    = errors.New("update: the release has no file for this machine")
	ErrChecksum    = errors.New("update: the download is not the released file")
	ErrTrial       = errors.New("update: the new version does not run here")
	ErrUnreachable = errors.New("update: the release server can't be reached")
)

// Options describe the running program.
type Options struct {
	Version    string
	Source     string // DefaultSource, or a mirror
	Program    string // the running program's own file
	ConfigPath string
	Database   string
	CustomWeb  bool                                       // --web: the interface isn't the program's own
	Backup     func(ctx context.Context, to string) error // copies the database
	Failed     func(version, actor, ip string, err error) // nothing was changed; may be nil
	Restart    func()                                     // ends this process and starts Program in its place
	Logger     *slog.Logger
}

type Updater struct {
	opt    Options
	key    ed25519.PublicKey
	client *http.Client

	mu         sync.Mutex
	latest     *Manifest
	checkedAt  time.Time // the last check that worked
	checkErr   error
	installing string
	installErr error
}

// New returns an Updater. Nothing is contacted before Check.
func New(opt Options) *Updater {
	if opt.Source == "" {
		opt.Source = DefaultSource
	}
	opt.Source = strings.TrimRight(opt.Source, "/")
	key, _ := ParseKey(releaseKey)
	return &Updater{opt: opt, key: key, client: &http.Client{Timeout: 10 * time.Minute}}
}

// Unsupported says why this copy can't update itself, "" if it can.
func (u *Updater) Unsupported() string {
	switch {
	case !ValidVersion(u.opt.Version):
		return "dev" // built from source; the next build is the update
	case len(u.key) != ed25519.PublicKeySize:
		return "no_key"
	case u.opt.CustomWeb:
		return "custom_web"
	}
	return ""
}

// Status is what the interface shows.
type Status struct {
	Unsupported string
	Latest      string // "" while unknown
	Available   bool
	NotesURL    string
	CheckedAt   time.Time
	CheckErr    error
	Installing  string // the version being installed
	InstallErr  error
	Last        *Result // the last installation, once the program has restarted
}

func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := Status{Unsupported: u.Unsupported(), CheckedAt: u.checkedAt, CheckErr: u.checkErr, Installing: u.installing,
		InstallErr: u.installErr, Last: readResult(u.stateDir())}
	if u.latest != nil {
		s.Latest = u.latest.Version
		s.Available = s.Unsupported == "" && Newer(s.Latest, u.opt.Version)
		s.NotesURL = u.opt.Source + "/tag/v" + s.Latest
	}
	return s
}

func (u *Updater) stateDir() string { return filepath.Dir(u.opt.Database) }

// Check asks which release is the latest.
func (u *Updater) Check(ctx context.Context) error {
	if u.Unsupported() != "" {
		return ErrUnsupported
	}
	m, err := u.fetchManifest(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checkErr = err
	if err == nil {
		u.checkedAt = time.Now()
		u.latest = &m
	}
	return err
}

func (u *Updater) fetchManifest(ctx context.Context) (Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, err := u.fetch(ctx, "/latest/download/"+ManifestName)
	if err != nil {
		return Manifest{}, err
	}
	sig, err := u.fetch(ctx, "/latest/download/"+SignatureName)
	if err != nil {
		return Manifest{}, err
	}
	m, err := readManifest(u.key, data, sig)
	if err != nil {
		return m, err
	}
	if _, ok := m.Files[Platform()]; !ok {
		return m, ErrPlatform
	}
	return m, nil
}

func (u *Updater) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.opt.Source+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Sambly")
	res, err := u.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%w: %s", ErrUnreachable, res.Status)
	}
	return res, nil
}

func (u *Updater) fetch(ctx context.Context, path string) ([]byte, error) {
	res, err := u.get(ctx, path)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxManifest+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if len(data) > maxManifest {
		return nil, ErrManifest
	}
	return data, nil
}

// Install starts installing version, which must be the one last found by
// Check, and returns at once. The program restarts when it is done; actor
// and ip end up in the audit log.
func (u *Updater) Install(version, actor, ip string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case u.Unsupported() != "":
		return ErrUnsupported
	case u.installing != "":
		return ErrBusy
	case u.latest == nil || u.latest.Version != version || !Newer(version, u.opt.Version):
		return ErrNoUpdate
	}
	file := u.latest.Files[Platform()]
	u.installing, u.installErr = version, nil
	go func() {
		err := u.install(context.Background(), file, pending{From: u.opt.Version, To: version, Actor: actor, IP: ip})
		if err == nil {
			u.opt.Restart()
			return // "installing" until the process ends
		}
		u.opt.Logger.Error("installing an update", "version", version, "error", err)
		if u.opt.Failed != nil {
			u.opt.Failed(version, actor, ip, err)
		}
		u.mu.Lock()
		u.installing, u.installErr = "", err
		u.mu.Unlock()
	}()
	return nil
}

func (u *Updater) install(ctx context.Context, file File, p pending) error {
	next := u.opt.Program + ".new"
	os.Remove(next)
	defer os.Remove(next) // gone already if all went well
	if err := u.download(ctx, "/download/v"+p.To+"/"+file.Name, next, file); err != nil {
		return err
	}

	// The copy is what a failed update goes back to, and what the new
	// version is tried on first.
	backup := filepath.Join(u.stateDir(), backupName)
	os.Remove(backup)
	if err := u.opt.Backup(ctx, backup); err != nil {
		return err
	}
	if err := os.Chmod(backup, 0o600); err != nil {
		return err
	}
	if err := u.try(ctx, next, p.To, backup); err != nil {
		return err
	}

	old := u.opt.Program + ".old"
	if err := copyFile(u.opt.Program, old, 0o755); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(u.stateDir(), pendingName), p); err != nil {
		return err
	}
	if err := u.guard(ctx); err != nil {
		u.opt.Logger.Warn("nobody will put the old version back if the new one hangs at start", "error", err)
	}
	if err := os.Rename(next, u.opt.Program); err != nil {
		os.Remove(filepath.Join(u.stateDir(), pendingName))
		return err
	}
	return syncDir(filepath.Dir(u.opt.Program))
}

func (u *Updater) download(ctx context.Context, path, to string, file File) error {
	res, err := u.get(ctx, path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(res.Body, file.Size+1))
	if errors.Is(err, syscall.ENOSPC) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if n != file.Size || hex.EncodeToString(sum.Sum(nil)) != file.SHA256 {
		return ErrChecksum
	}
	// Only now may it be run.
	if err := out.Chmod(0o755); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}

// try runs the new program without letting it serve anything: does it start,
// is it the promised version, and does it get along with this machine's
// configuration and (a copy of) its database?
func (u *Updater) try(ctx context.Context, program, version, backup string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, program, "--version").Output()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTrial, err)
	}
	if strings.TrimSpace(string(out)) != "sambly "+version {
		return fmt.Errorf("%w: it says it is %.80q", ErrTrial, out)
	}
	trial := filepath.Join(u.stateDir(), trialName)
	defer func() {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			os.Remove(trial + suffix)
		}
	}()
	if err := copyFile(backup, trial, 0o600); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, program, "--config", u.opt.ConfigPath, "--check", trial).CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %v: %.500s", ErrTrial, err, strings.TrimSpace(string(out)))
	}
	return nil
}

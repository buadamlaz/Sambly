// Command sambly runs the Sambly backend: HTTP API, static frontend, and
// the Samba integration layer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/buadamlaz/sambly"
	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/config"
	"github.com/buadamlaz/sambly/internal/db"
	"github.com/buadamlaz/sambly/internal/hostmetrics"
	"github.com/buadamlaz/sambly/internal/httpserver"
	"github.com/buadamlaz/sambly/internal/i18n"
	"github.com/buadamlaz/sambly/internal/ratelimit"
	"github.com/buadamlaz/sambly/internal/samba"
	"github.com/buadamlaz/sambly/internal/store"
	"github.com/buadamlaz/sambly/internal/update"
	"github.com/buadamlaz/sambly/locales"
)

// version is set when a release is built: -ldflags "-X main.version=1.0.0".
var version = "dev"

func main() {
	configPath := flag.String("config", "configs/sambly.yaml", "path to the Sambly configuration file")
	webDir := flag.String("web", "", "serve the web interface from this directory instead of the built-in one")
	checkDB := flag.String("check", "", "only check that this version can run with --config and a copy of the database at this path")
	showVersion := flag.Bool("version", false, "print the version and exit")
	showLicenses := flag.Bool("licenses", false, "print the license and those of the projects built in, and exit")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), "usage: sambly [options]\n       sambly [options] admin list | set <name>\n       sambly samba\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("sambly", version)
		return
	}
	if *showLicenses {
		fmt.Println(sambly.License + "\n" + sambly.ThirdPartyNotices)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if flag.NArg() == 1 && flag.Arg(0) == "samba" {
		showSamba(os.Stdout)
		return
	}
	if flag.NArg() == 2 && flag.Arg(0) == "recover" {
		if err := recoverUpdate(*configPath, flag.Arg(1)); err != nil {
			logger.Error("putting the old version back", "error", err)
			os.Exit(1)
		}
		return
	}
	if flag.NArg() > 0 {
		os.Exit(adminCommand(*configPath, flag.Args(), os.Stdin, os.Stdout, os.Stderr))
	}
	if *checkDB != "" {
		if err := check(*configPath, *webDir, *checkDB); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	// Read now: once an update has replaced the file it has another name.
	program, err := os.Executable()
	if err == nil {
		err = run(program, *configPath, *webDir, logger)
	}
	if errors.Is(err, errRestart) {
		// Same process, same arguments, other program: systemd doesn't
		// notice. It returns only if it failed.
		err = syscall.Exec(program, os.Args, os.Environ())
	}
	if err != nil {
		logger.Error("sambly exited with error", "error", err)
		os.Exit(1)
	}
}

// errRestart asks main to start the program file again, which an update or a
// rollback has just replaced.
var errRestart = errors.New("restart")

func openWeb(dir string) (fs.FS, error) {
	webFS, err := fs.Sub(sambly.Web, "web")
	if dir != "" {
		webFS = os.DirFS(dir)
	}
	if err == nil {
		_, err = fs.Stat(webFS, "index.html")
	}
	if err != nil {
		return nil, fmt.Errorf("no web interface (--web %q): %w", dir, err)
	}
	return webFS, nil
}

// check does what run does first, without serving anything. An update runs
// it with the new version before replacing the old one.
func check(configPath, webDir, databaseCopy string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if _, err := i18n.Load(locales.FS, cfg.I18n.DefaultLocale); err != nil {
		return err
	}
	if _, err := openWeb(webDir); err != nil {
		return err
	}
	sqlDB, err := db.Open(databaseCopy)
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	_, err = store.NewUserRepo(sqlDB).Count(context.Background())
	return err
}

// recoverUpdate runs in the old program some minutes after an update, started
// by systemd (update.guard). A new version that never got as far as working
// is replaced here even if it hangs or ended without an error.
func recoverUpdate(configPath, unit string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	return update.Recover(strings.TrimSuffix(program, ".old"), cfg.Database.Path, unit)
}

// showSamba tells the installer what is on this machine already.
func showSamba(out io.Writer) {
	e := samba.LookAround(context.Background(), "")
	fmt.Fprintf(out, "conf=%s\nexists=%t\nshares=%d\nruns=%t\ndc=%t\n", e.Conf.Path, e.Exists, e.Shares, e.Runs, e.DC)
	for _, line := range e.Errors {
		fmt.Fprintf(out, "error=%s\n", line)
	}
}

func run(program, configPath, webDir string, logger *slog.Logger) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	trial, rolledBack, err := update.Begin(version, program, cfg.Database.Path)
	switch {
	case rolledBack && err == nil:
		logger.Error("the new version did not get as far as working; going back to the old one", "version", version)
		return errRestart
	case err != nil:
		logger.Error("reading the state of an update", "error", err)
	}

	samba.UseConfigPath(cfg.Samba.ConfigPath)
	if c := samba.FindConf(context.Background(), cfg.Samba.ConfigPath); c.Other != "" {
		logger.Warn("samba.config_path is not the file smbd uses", "config_path", c.Path, "smbd", c.Other)
	}

	samba.RemoveTempConfs(samba.FindConf(context.Background(), cfg.Samba.ConfigPath).Path)

	if cfg.Filesystem.WholeDisk() {
		logger.Warn("filesystem.allowed_dirs contains \"/\": whoever signs in reaches every file on this machine as root; never make this port reachable from the internet")
	}

	sqlDB, err := db.Open(cfg.Database.Path)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	bundle, err := i18n.Load(locales.FS, cfg.I18n.DefaultLocale)
	if err != nil {
		return err
	}

	webFS, err := openWeb(webDir)
	if err != nil {
		return err
	}

	sessions := auth.NewManager(sqlDB, cfg.Security.SessionIdleTimeout, cfg.Security.SessionAbsoluteTimeout)
	users := store.NewUserRepo(sqlDB)
	managedUsers := store.NewManagedUserRepo(sqlDB)
	settingsRepo := store.NewSettingsRepo(sqlDB)
	auditLogger := audit.New(sqlDB)
	reader, err := db.OpenReader(cfg.Database.Path)
	if err != nil {
		return err
	}
	defer reader.Close()
	auditLogger.ReadFrom(reader)
	limiter := ratelimit.NewLoginLimiter(sqlDB, cfg.Security.LoginMaxAttempts, cfg.Security.LoginLockoutWindow)

	applyStoredSettings(context.Background(), settingsRepo, sessions, limiter, auditLogger, logger)

	traffic := samba.NewTrafficSampler(logger, 2*time.Second, time.Hour)
	smart := samba.NewSMARTSampler(logger, 30*time.Minute)
	hostMetrics := hostmetrics.NewSampler(logger, 2*time.Second, time.Hour)
	// The Temperature card's "main disk" reading is the real temperature
	// of whatever disk backs "/", sourced from SMART (SATA/NVMe
	// temperature isn't reliably exposed via hwmon without the right
	// kernel module loaded, whereas smartctl already reads it directly) --
	// this closure is the only place internal/hostmetrics touches SMART
	// data, since the two packages otherwise don't depend on each other.
	hostMetrics.SetMainDiskTempReader(func() *float64 {
		rootDevice := hostmetrics.RootDiskDevice()
		if rootDevice == "" {
			return nil
		}
		devices, _, _, _ := smart.Snapshot()
		for _, d := range devices {
			if d.Device == rootDevice && d.Temperature != nil {
				v := float64(*d.Temperature)
				return &v
			}
		}
		return nil
	})

	srv := httpserver.New(cfg, sessions, users, managedUsers, settingsRepo, auditLogger, limiter, bundle, webFS, logger, traffic, smart, hostMetrics)
	srv.Version = version

	restart := make(chan bool, 1) // true: put the old version back first
	// A version still on trial counts its starts: no restart by hand then.
	var settled atomic.Bool
	settled.Store(trial == nil)
	srv.ConfigPath = configPath
	srv.Restart = func() bool {
		if !settled.Load() {
			return false
		}
		// After the answer to the request that asks for it.
		time.AfterFunc(200*time.Millisecond, func() {
			select {
			case restart <- false:
			default:
			}
		})
		return true
	}
	if trial == nil {
		update.Clean(program, cfg.Database.Path)
	}
	srv.Updates = update.New(update.Options{
		Version: version, Source: cfg.Update.Source, Program: program, ConfigPath: configPath, Database: cfg.Database.Path,
		CustomWeb: webDir != "", Logger: logger,
		Backup: func(ctx context.Context, to string) error { return db.Backup(ctx, sqlDB, to) },
		Restart: func() {
			select {
			case restart <- false:
			default:
			}
		},
		Failed: func(v, actor, ip string, err error) {
			auditLogger.Log(context.Background(), audit.Entry{Actor: actor, Action: "update.failed", Target: "v" + v,
				Result: audit.ResultError, IP: ip, Detail: err.Error()})
		},
	})
	logUpdate := func() {
		update.LogOnce(cfg.Database.Path, logger, func(r update.Result) {
			e := audit.Entry{Actor: r.Actor, Action: "update.installed", Target: "v" + r.To, Result: audit.ResultOK, IP: r.IP, Detail: "from v" + r.From}
			if !r.OK {
				e.Action, e.Result, e.Detail = "update.rolled_back", audit.ResultError, "v"+r.To+" did not work; v"+r.From+" is back"
			}
			auditLogger.Log(context.Background(), e)
		})
	}

	httpSrv := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Whoever reaches an unclaimed panel over the network needs this code;
	// see httpserver: setupCodeNeeded.
	if n, err := users.Count(context.Background()); err == nil && n == 0 {
		logger.Info("first start: open the web page to create the administrator; from another computer it asks for this code", "setup_code", srv.SetupCode())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go traffic.Run(ctx)
	go smart.Run(ctx)
	go hostMetrics.Run(ctx)
	go runHousekeeping(ctx, settingsRepo, auditLogger, sessions, logger)
	go runUpdateChecks(ctx, srv.Updates, settingsRepo, logger)

	serveErr := make(chan error, 1)
	go func() {
		logger.Info("sambly listening", "addr", cfg.Server.Listen, "version", version)
		serveErr <- httpSrv.ListenAndServe()
	}()

	if trial == nil {
		logUpdate()
	} else {
		go func() {
			if !answers(ctx, cfg.Server.Listen) {
				if ctx.Err() == nil {
					restart <- true
				}
				return
			}
			if err := trial.Confirm(); err != nil {
				logger.Error("finishing the update", "error", err)
			}
			settled.Store(true)
			logUpdate()
		}()
	}

	select {
	case back := <-restart:
		logger.Info("restarting", "going_back", back)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			httpSrv.Close()
		}
		stop()
		reader.Close()
		if err := sqlDB.Close(); err != nil {
			logger.Error("closing the database", "error", err)
		}
		if back {
			if err := trial.Rollback(); err != nil {
				return fmt.Errorf("going back to the old version: %w", err)
			}
		}
		return errRestart
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return err
		}
	}
	return nil
}

// answers reports whether the server at listen answers three times in a row
// within a minute.
func answers(ctx context.Context, listen string) bool {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}} // no proxy
	for good := 0; good < 3; {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/api/v1/setup/status", nil)
		if err != nil {
			return false
		}
		good++
		if res, err := client.Do(req); err != nil {
			good = 0
		} else {
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				good = 0
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
	return true
}

// runUpdateChecks looks for a new release once a day unless that is switched
// off in Settings. It never installs one.
func runUpdateChecks(ctx context.Context, updates *update.Updater, settingsRepo *store.SettingsRepo, logger *slog.Logger) {
	if updates.Unsupported() != "" {
		return
	}
	for wait := time.Minute; ; wait = 24 * time.Hour {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if stored, err := settingsRepo.All(ctx); err != nil || stored["update_check"] == "false" {
			continue
		}
		if err := updates.Check(ctx); err != nil {
			logger.Warn("checking for an update", "error", err)
		}
	}
}

// runHousekeeping drops expired sessions and prunes audit_log entries older than the currently
// configured audit_retention_days on a fixed hourly tick (an hour's
// slack against a "days" granularity setting is immaterial, and pruning
// is a cheap indexed DELETE). Re-reads the setting from settingsRepo
// every tick rather than caching it, so an admin's change takes effect
// on the very next tick with no extra plumbing -- the settings-save
// path also prunes immediately (internal/httpserver: applyLiveSetting)
// so a shorter retention doesn't have to wait up to an hour either.
func runHousekeeping(ctx context.Context, settingsRepo *store.SettingsRepo, auditLogger *audit.Logger, sessions *auth.Manager, logger *slog.Logger) {
	const defaultRetentionDays = 30
	prune := func() {
		if err := sessions.DeleteExpired(ctx); err != nil {
			logger.Error("dropping expired sessions", "error", err)
		}
		days := defaultRetentionDays
		if stored, err := settingsRepo.All(ctx); err == nil {
			if v, ok := httpserver.ValidSettings(stored)["audit_retention_days"]; ok {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					days = n
				}
			}
		}
		n, err := auditLogger.PruneOlderThan(ctx, days)
		if err != nil {
			logger.Error("audit retention: pruning", "error", err)
		} else if n > 0 {
			logger.Info("audit retention: pruned old entries", "deleted", n, "retention_days", days)
		}
	}

	prune()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			prune()
		}
	}
}

// applyStoredSettings overrides the config.yaml-derived defaults
// baked into sessions/limiter/auditLogger above with whatever an admin
// has since chosen in Settings (plus the smb.conf backup count) -- a
// fresh install with no stored row yet just keeps running on the config.yaml value, same as
// every other setting's own fallback contract. Best-effort: a settings
// table read failure here leaves the config.yaml defaults in place
// rather than blocking startup.
func applyStoredSettings(ctx context.Context, settingsRepo *store.SettingsRepo, sessions *auth.Manager, limiter *ratelimit.LoginLimiter, auditLogger *audit.Logger, logger *slog.Logger) {
	stored, err := settingsRepo.All(ctx)
	if err != nil {
		logger.Warn("loading stored settings at startup; keeping config.yaml security defaults", "error", err)
		return
	}
	stored = httpserver.ValidSettings(stored)
	if v, ok := stored["session_timeout_minutes"]; ok {
		if minutes, err := strconv.Atoi(v); err == nil && minutes > 0 {
			sessions.SetIdleTimeout(time.Duration(minutes) * time.Minute)
		}
	}
	if v, ok := stored["login_lockout"]; ok {
		if attempts, window, ok := ratelimit.ParseLockoutValue(v); ok {
			limiter.SetLimits(attempts, window)
		}
	}
	if v, ok := stored["audit_enabled"]; ok {
		auditLogger.SetEnabled(v != "false") // anything unreadable must not silence it
	}
	if n, err := strconv.Atoi(stored["conf_backup_keep"]); err == nil {
		samba.SetConfBackupKeep(n)
	}
}

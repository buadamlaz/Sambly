package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// The new version watches itself (Begin, Confirm). That is no help if it hangs
// before it gets that far, or ends as if all were well. So systemd starts the
// old program once more after guardAfter, to look at what has become of it.

const (
	guardUnit  = "sambly-update-guard"
	guardAfter = 3 * time.Minute
)

// guard asks systemd for that. Without systemd there is no guard.
func (u *Updater) guard(ctx context.Context) error {
	unit := ownUnit()
	if unit == "" {
		return nil
	}
	config, err := filepath.Abs(u.opt.ConfigPath)
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// One of an earlier update may still be waiting.
	_ = exec.CommandContext(ctx, "systemctl", "stop", guardUnit+".timer").Run()
	out, err := exec.CommandContext(ctx, "systemd-run", "--quiet", "--collect", "--unit="+guardUnit,
		"--on-active="+fmt.Sprint(int(guardAfter.Seconds())), "--timer-property=AccuracySec=1s", "--working-directory="+cwd,
		u.opt.Program+".old", "--config", config, "recover", unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemd-run: %w: %.300s", err, out)
	}
	return nil
}

// ownUnit is the systemd service this process belongs to, or "".
func ownUnit() string {
	if os.Getenv("INVOCATION_ID") == "" {
		return ""
	}
	data, _ := os.ReadFile("/proc/self/cgroup")
	for _, line := range strings.Split(string(data), "\n") {
		if name := path.Base(line); strings.HasSuffix(name, ".service") {
			return name
		}
	}
	return ""
}

// Recover puts the old version back if the last update is still on
// probation. program is the program's usual path.
func Recover(program, database, unit string) error {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(database), pendingName))
	if errors.Is(err, os.ErrNotExist) {
		return nil // it works, or has gone back by itself
	}
	if err != nil {
		return err
	}
	t := &Trial{program: program, database: database}
	if err := json.Unmarshal(data, &t.p); err != nil {
		return err
	}
	if !strings.HasSuffix(unit, ".service") || strings.HasPrefix(unit, "-") {
		return fmt.Errorf("update: not a service: %q", unit)
	}
	systemctl := func(args ...string) error {
		out, err := exec.Command("systemctl", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl %s: %w: %.300s", args[0], err, out)
		}
		return nil
	}
	if err := systemctl("stop", unit); err != nil {
		return err
	}
	rollbackErr := t.Rollback()
	_ = systemctl("reset-failed", unit)
	return errors.Join(rollbackErr, systemctl("start", unit))
}

// Clean removes what an update that was cut off has left behind.
func Clean(program, database string) {
	os.Remove(program + ".new")
	for _, name := range []string{trialName, trialName + "-wal", trialName + "-shm"} {
		os.Remove(filepath.Join(filepath.Dir(database), name))
	}
}

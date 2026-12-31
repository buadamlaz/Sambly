package samba

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
)

// ServiceName is a closed set -- never accept an arbitrary systemd unit
// name from a request.
type ServiceName string

const (
	Smbd    ServiceName = "smbd"
	Nmbd    ServiceName = "nmbd"
	Winbind ServiceName = "winbind"
)

func (s ServiceName) Valid() bool {
	switch s {
	case Smbd, Nmbd, Winbind:
		return true
	}
	return false
}

// ServiceAction is likewise a closed set.
type ServiceAction string

const (
	Start   ServiceAction = "start"
	Stop    ServiceAction = "stop"
	Restart ServiceAction = "restart"
	Reload  ServiceAction = "reload"
	Enable  ServiceAction = "enable"  // start on boot (systemctl enable)
	Disable ServiceAction = "disable" // don't start on boot (systemctl disable)
)

func (a ServiceAction) Valid() bool {
	switch a {
	case Start, Stop, Restart, Reload, Enable, Disable:
		return true
	}
	return false
}

// State is Sambly's own vocabulary, independent of systemd's, so the
// frontend never has to understand systemctl's exit codes or output.
type State string

const (
	StateRunning      State = "running"
	StateStopped      State = "stopped"
	StateError        State = "error"
	StateNotInstalled State = "not_installed"
)

// Status reports name's current state via `systemctl is-active`.
// systemctl exits non-zero for every state except "active", so the exit
// code alone doesn't distinguish "stopped" from "unit doesn't exist" --
// the stdout text does.
func Status(ctx context.Context, name ServiceName) (State, error) {
	if !name.Valid() {
		return StateError, fmt.Errorf("samba: invalid service name %q", name)
	}
	out, _, err := run(ctx, defaultTimeout, "systemctl", "is-active", string(name))
	if err == ErrNotInstalled {
		return StateNotInstalled, nil
	}
	if err != nil {
		return StateError, err
	}
	switch strings.TrimSpace(out) {
	case "active":
		return StateRunning, nil
	case "inactive", "failed":
		if name == Smbd && findSmbd("/proc") > 0 {
			return StateRunning, nil // started without systemd
		}
		if strings.TrimSpace(out) == "failed" {
			return StateError, nil
		}
		return StateStopped, nil
	default:
		// "unknown", "activating", "deactivating", or an unrecognized
		// unit -- systemctl prints "inactive" for a genuinely unknown
		// unit too, so this branch is rare in practice.
		return StateError, nil
	}
}

// IsEnabled reports whether name is set to start on boot, via
// `systemctl is-enabled`. Like Status, the exit code alone doesn't
// distinguish every case (a masked or static unit still exits non-zero),
// so this reads stdout instead of the exit code.
func IsEnabled(ctx context.Context, name ServiceName) (bool, error) {
	if !name.Valid() {
		return false, fmt.Errorf("samba: invalid service name %q", name)
	}
	out, _, err := run(ctx, defaultTimeout, "systemctl", "is-enabled", string(name))
	if err == ErrNotInstalled {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "enabled", nil
}

func unitActive(ctx context.Context, name ServiceName) bool {
	out, _, err := run(ctx, defaultTimeout, "systemctl", "is-active", string(name))
	return err != nil || strings.TrimSpace(out) != "inactive" && strings.TrimSpace(out) != "failed"
}

// ErrByHand: an smbd that systemd doesn't know can't be restarted by it, and
// starting a second one would end both.
var ErrByHand = errors.New("samba: smbd was started without systemd; stop it first, then start it here")

func controlByHand(pid int, action ServiceAction) error {
	switch action {
	case Start:
		return nil // it runs
	case Reload:
		return syscall.Kill(pid, syscall.SIGHUP)
	case Stop:
		return syscall.Kill(pid, syscall.SIGTERM)
	}
	return ErrByHand
}

// Control runs `systemctl <action> <name>`. The caller is responsible
// for authorization and audit logging -- this function only validates
// and executes.
func Control(ctx context.Context, name ServiceName, action ServiceAction) error {
	if !name.Valid() {
		return fmt.Errorf("samba: invalid service name %q", name)
	}
	if !action.Valid() {
		return fmt.Errorf("samba: invalid service action %q", action)
	}
	if name == Smbd && action != Enable && action != Disable {
		if pid := findSmbd("/proc"); pid > 0 && !unitActive(ctx, name) {
			return controlByHand(pid, action)
		}
	}
	args := []string{string(action), string(name)}
	switch action {
	case Start, Restart:
		// systemd refuses a sixth start within ten seconds, and then the
		// service stays down. Someone pressing the button means it.
		_, _, _ = run(ctx, defaultTimeout, "systemctl", "reset-failed", string(name))
	case Reload:
		if !unitActive(ctx, name) { // --no-block doesn't tell
			return fmt.Errorf("samba: %s is not running", name)
		}
		// Don't wait for it: while Sambly itself is being stopped, systemd
		// would wait for Sambly first.
		args = append([]string{"--no-block"}, args...)
	}
	out, code, err := run(ctx, defaultTimeout, "systemctl", args...)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: systemctl %s %s exited %d: %s", action, name, code, strings.TrimSpace(out))
	}
	return nil
}

var (
	ErrDidNotStay = errors.New("samba: the service stopped again right after starting")
	ErrNetBIOSOff = errors.New("samba: nmbd has nothing to do while smb.conf says \"disable netbios = yes\"")
)

// NetBIOSOn reports whether nmbd has anything to do.
func NetBIOSOn(content string) bool {
	return !DirectiveBool(GlobalDirectives(content)["disable netbios"], false)
}

// CheckStarted reports a daemon that ended right after systemd started it:
// nmbd exits without an error when NetBIOS is off, which looks like success.
func CheckStarted(ctx context.Context, name ServiceName, configPath string) error {
	time.Sleep(500 * time.Millisecond)
	state, err := Status(ctx, name)
	if err != nil || state == StateRunning {
		return err
	}
	if name == Nmbd {
		if content, err := ReadShareConfig(configPath); err == nil && !NetBIOSOn(content) {
			return ErrNetBIOSOff
		}
	}
	return ErrDidNotStay
}

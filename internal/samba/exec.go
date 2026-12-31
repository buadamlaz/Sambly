// Package samba wraps Samba/system commands behind narrow, validated
// functions. Every exec.Command call in this package uses a fixed
// executable resolved via exec.LookPath and an argument array built from
// a closed set of allowed values -- never from raw, unvalidated request
// input. See docs/SECURITY.md.
package samba

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const (
	defaultTimeout = 10 * time.Second
	// Thousands of users or connections fit; more than this is an error, never
	// silently a part of the answer.
	maxOutputBytes = 32 << 20
)

var ErrNotInstalled = errors.New("samba: executable not found on PATH")

var errTooMuchOutput = errors.New("samba: a command printed more than Sambly reads")

// run resolves name via PATH and executes it with args, bounding both the
// time it may run and the output it may produce. It never involves a
// shell, so no argument is ever subject to shell interpretation.
func run(ctx context.Context, timeout time.Duration, name string, args ...string) (stdout string, exitCode int, err error) {
	return runCmd(ctx, timeout, nil, nil, name, args...)
}

// runSplit is run with stderr kept apart from stdout.
func runSplit(ctx context.Context, timeout time.Duration, name string, args ...string) (stdout, stderr string, exitCode int, err error) {
	var errOut bytes.Buffer
	stdout, exitCode, err = runCmd(ctx, timeout, nil, &limitedWriter{w: &errOut, remaining: maxOutputBytes}, name, args...)
	return stdout, errOut.String(), exitCode, err
}

// runStdin is run, but feeding stdin to the process -- used for
// smbpasswd's "-s" (script) mode, so a bootstrap password never appears
// as a command-line argument (visible in `ps`) or a shell history entry.
func runStdin(ctx context.Context, timeout time.Duration, stdin string, name string, args ...string) (stdout string, exitCode int, err error) {
	return runCmd(ctx, timeout, strings.NewReader(stdin), nil, name, args...)
}

func runCmd(ctx context.Context, timeout time.Duration, stdin io.Reader, stderr io.Writer, name string, args ...string) (stdout string, exitCode int, err error) {
	path, lookErr := exec.LookPath(name)
	if lookErr != nil {
		return "", -1, ErrNotInstalled
	}
	args = withConf(ctx, name, args)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	// A process of its own group, so that a timeout also ends what the command
	// has started; and no endless wait for one that keeps the output open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	limited := &limitedWriter{w: &out, remaining: maxOutputBytes}
	cmd.Stdout = limited
	cmd.Stderr = cmd.Stdout // interleave; most callers only need combined diagnostic text
	if stderr != nil {
		cmd.Stderr = stderr
	}

	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), -1, fmt.Errorf("samba: %s timed out after %s", name, timeout)
	}
	if limited.full {
		return "", -1, fmt.Errorf("%w: %s", errTooMuchOutput, name)
	}
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil // it ended well, something it left behind held the output
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return out.String(), exitErr.ExitCode(), nil
		}
		return out.String(), -1, fmt.Errorf("samba: running %s: %w", name, runErr)
	}
	return out.String(), 0, nil
}

type limitedWriter struct {
	w         io.Writer
	remaining int
	full      bool // something was dropped
}

// Write always reports the full input length written (when it doesn't
// error), even though bytes past the cap are silently dropped rather
// than stored -- returning a short count with a nil error would violate
// io.Writer's contract and make exec's internal io.Copy fail the whole
// command with io.ErrShortWrite.
func (l *limitedWriter) Write(p []byte) (int, error) {
	full := len(p)
	if l.remaining <= 0 {
		l.full = l.full || full > 0
		return full, nil
	}
	toWrite := p
	if len(toWrite) > l.remaining {
		l.full = true
		toWrite = toWrite[:l.remaining]
	}
	n, err := l.w.Write(toWrite)
	l.remaining -= n
	if err != nil {
		return n, err
	}
	return full, nil
}

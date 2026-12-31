package samba

import (
	"context"
	"strings"
)

type TestparmResult struct {
	OK       bool
	Output   string
	Warnings []string
	Errors   []string
	// ReloadError is set by WriteShareConfig when the new file is in place
	// but smbd could not be told to read it (typically: it isn't running).
	ReloadError string
}

// Testparm runs `testparm -s <configPath>` (silent mode: no "press enter"
// prompt) and classifies its output. It never writes anything -- this is
// validation, never application: an invalid configuration is never
// applied by itself.
//
// The exit code alone decides whether the file is valid. Only stderr is
// searched for messages: stdout is the configuration itself, where a word
// like "error" may be a comment or a share's name.
func Testparm(ctx context.Context, configPath string) (*TestparmResult, error) {
	stdout, stderr, code, err := runSplit(ctx, defaultTimeout, "testparm", "-s", configPath)
	if err != nil {
		return nil, err
	}
	result := classifyTestparm(stderr, code)
	result.Output = stderr + stdout
	return result, nil
}

func classifyTestparm(stderr string, code int) *TestparmResult {
	result := &TestparmResult{OK: code == 0}
	var other []string
	for _, line := range strings.Split(stderr, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		switch {
		case trimmed == "", strings.HasPrefix(trimmed, "Load smb config files from"),
			strings.HasPrefix(trimmed, "Loaded services file"), strings.HasPrefix(trimmed, "Server role:"),
			strings.HasPrefix(trimmed, "Weak crypto is"),
			// testparm says it twice; "Ignoring ..." is the clearer one
			strings.HasPrefix(lower, "unknown parameter encountered"):
		case strings.HasPrefix(lower, "error"):
			if result.OK {
				result.Warnings = append(result.Warnings, trimmed)
			} else {
				result.Errors = append(result.Errors, trimmed)
			}
		case strings.Contains(lower, "warning"), strings.HasPrefix(lower, "ignoring"):
			result.Warnings = append(result.Warnings, trimmed)
		default:
			other = append(other, trimmed)
		}
	}
	if !result.OK {
		// The reason is usually in a line with no marker at all, before the
		// final "Error loading services."
		result.Errors = append(other, result.Errors...)
		if len(result.Errors) == 0 {
			result.Errors = []string{"testparm failed without a message"}
		}
	}
	return result
}

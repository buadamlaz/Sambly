// Package sysinfo collects a handful of read-only host facts for the
// dashboard's "Server" card. Everything here reads from the filesystem
// (no exec, no privilege needed) and degrades to an empty value rather
// than erroring -- these are informational, not load-bearing.
package sysinfo

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"time"
)

type Facts struct {
	Hostname string
	OS       string // e.g. "Debian GNU/Linux 12 (bookworm)"
	Kernel   string // e.g. "6.1.0-13-amd64"
	Uptime   time.Duration
}

func Collect() Facts {
	hostname, _ := os.Hostname()
	return Facts{
		Hostname: hostname,
		OS:       readOSPrettyName(),
		Kernel:   readKernelRelease(),
		Uptime:   readUptime(),
	}
}

func readOSPrettyName() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if name, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(name, `"`)
		}
	}
	return ""
}

func readKernelRelease() string {
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func readUptime() time.Duration {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

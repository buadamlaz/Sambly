package samba

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// restartKeys are the [global] settings a daemon reads only when it starts.
// Everything else Sambly writes takes effect on reload.
var restartKeys = map[ServiceName][]string{
	Smbd: {"interfaces", "bind interfaces only", "smb ports", "disable netbios"},
	Nmbd: {"netbios name", "netbios aliases", "workgroup", "interfaces", "bind interfaces only"},
}

// StartupSettings returns the values in content that name reads only when it
// starts.
func StartupSettings(name ServiceName, content string) map[string]string {
	d := GlobalDirectives(content)
	out := map[string]string{}
	for _, k := range restartKeys[name] {
		if v := strings.Join(strings.Fields(d[k]), " "); v != "" {
			out[k] = v
		}
	}
	return out
}

// StartedAt returns when a running daemon was started, from its pid file.
func StartedAt(name ServiceName) (time.Time, bool) {
	raw, err := os.ReadFile("/run/samba/" + string(name) + ".pid")
	if err != nil {
		return time.Time{}, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return time.Time{}, false
	}
	// The process's own directory in /proc appears with it.
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return time.Time{}, false
	}
	uptime, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return time.Time{}, false
	}
	return startTime(string(stat), string(uptime), time.Now())
}

// startTime works from /proc/<pid>/stat's 22nd field, the start in clock
// ticks (100 a second on every Linux Sambly runs on) since boot. The command
// name before it may contain spaces, so count from its closing bracket.
func startTime(stat, uptime string, now time.Time) (time.Time, bool) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return time.Time{}, false
	}
	f, u := strings.Fields(stat[i+1:]), strings.Fields(uptime)
	if len(f) < 20 || len(u) == 0 {
		return time.Time{}, false
	}
	ticks, err1 := strconv.ParseInt(f[19], 10, 64)
	up, err2 := strconv.ParseFloat(u[0], 64)
	if err1 != nil || err2 != nil {
		return time.Time{}, false
	}
	age := time.Duration(up*float64(time.Second)) - time.Duration(ticks)*10*time.Millisecond
	return now.Add(-age), true
}

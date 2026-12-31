package samba

import (
	"context"
	"regexp"
)

// defaultConfigPath is where Samba usually has its configuration. In
// Sambly's own configuration it means "not set": the file smbd uses applies.
const defaultConfigPath = "/etc/samba/smb.conf"

type Info struct {
	Installed  bool
	Version    string // e.g. "4.19.5-Debian"; empty if undetected
	ConfigPath string // see FindConf
}

var versionRe = regexp.MustCompile(`Version\s+(\S+)`)
var configFileRe = regexp.MustCompile(`(?m)^\s*CONFIGFILE:\s*(\S+)\s*$`)

// Detect probes the host for a Samba installation. It never modifies
// anything. configuredPath is samba.config_path (see FindConf).
func Detect(ctx context.Context, configuredPath string) *Info {
	info := &Info{ConfigPath: FindConf(ctx, configuredPath).Path}
	out, code, err := run(ctx, defaultTimeout, "smbd", "--version")
	if err != nil || code != 0 {
		return info
	}
	info.Installed = true
	if m := versionRe.FindStringSubmatch(out); m != nil {
		info.Version = m[1]
	}
	return info
}

package samba

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfArg(t *testing.T) {
	for args, want := range map[string]string{
		"/usr/sbin/smbd --foreground --no-process-group":        "",
		"smbd --foreground -s /srv/a.conf":                      "/srv/a.conf",
		"smbd -s/srv/a.conf -D":                                 "/srv/a.conf",
		"smbd -Ds /srv/a.conf":                                  "/srv/a.conf",
		"smbd -FSs/srv/a.conf":                                  "/srv/a.conf",
		"smbd -s=/srv/a.conf":                                   "/srv/a.conf",
		"smbd --configfile=/srv/a.conf":                         "/srv/a.conf",
		"smbd --configfile /srv/a.conf -d 3":                    "/srv/a.conf",
		"smbd -d 3 -l /var/log/samba -p 445 -s /srv/a.conf":     "/srv/a.conf",
		"smbd -l /srv/logs":                                     "",
		"smbd -d3 -l/srv/s":                                     "",
		"smbd -s a.conf":                                        "a.conf",
		"smbd -s":                                               "",
		"smbd -s /srv/a.conf --configfile=/srv/x/../b.conf":     "/srv/x/../b.conf",
		"smbd --option=log\\ file=/x --log-basename=/srv/a.log": "",
	} {
		if got := confArg(strings.Fields(args)); got != want {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
}

func TestUnitConf(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, "samba")
	os.WriteFile(filepath.Join(dir, "rel.conf"), nil, 0644)
	os.WriteFile(env, []byte(`# comment
SMBDOPTIONS="-s '/srv/my conf/smb.conf'"
ESCAPED="-s \"/srv/a b/smb.conf\""
SLASH=-s /srv/c\ d/smb.conf
`), 0644)
	unit := "# /usr/lib/systemd/system/smbd.service\n[Service]\nEnvironmentFile=-" + env +
		"\nEnvironmentFile=-/no/such/file\nEnvironment=CONF=/srv/c.conf \"OTHER=a b\"\nExecStart=/usr/sbin/smbd --foreground\n\n# drop-in\n[Service]\nExecStart=\n"
	for tail, want := range map[string]string{
		"ExecStart=/usr/sbin/smbd --foreground $SMBDOPTIONS":                     "/srv/my conf/smb.conf",
		"ExecStart=/usr/sbin/smbd --foreground $ESCAPED":                         "/srv/a b/smb.conf",
		"ExecStart=/usr/sbin/smbd --foreground $SLASH":                           "/srv/c d/smb.conf",
		"ExecStart=/usr/sbin/smbd --foreground ${UNKNOWN}":                       "",
		"ExecStart=/usr/sbin/smbd --foreground --configfile=${CONF}":             "/srv/c.conf",
		"ExecStart=/usr/sbin/smbd \\\n  -s \"/srv/pa b/smb.conf\"":               "/srv/pa b/smb.conf",
		"Environment=SMBDOPTIONS=-s/x\nExecStart=/usr/sbin/smbd $SMBDOPTIONS":    "/srv/my conf/smb.conf",
		"Environment=SMB_CONF_PATH=/srv/e.conf\nExecStart=/usr/sbin/smbd":        "/srv/e.conf",
		"WorkingDirectory=" + dir + "\nExecStart=/usr/sbin/smbd -s rel.conf":     filepath.Join(dir, "rel.conf"),
		"WorkingDirectory=" + dir + "\nExecStart=/usr/sbin/smbd -s missing.conf": "",
	} {
		if got := unitConf(unit + tail); got != want {
			t.Errorf("%s: %q, want %q", tail, got, want)
		}
	}
}

func TestFollowConfigFile(t *testing.T) {
	dir := t.TempDir()
	file := func(name, content string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0644)
		return p
	}
	b := file("b.conf", "[global]\n")
	a := file("a.conf", "[global]\n  config file = "+b+"\n")
	gone := file("gone.conf", "[global]\n  config file = "+dir+"/none.conf\n")
	perUser := file("var.conf", "[global]\n  config file = "+dir+"/%U.conf\n")
	loop := file("loop.conf", "[global]\n  config file = "+dir+"/loop2.conf\n")
	file("loop2.conf", "[global]\n  config file = "+loop+"\n")
	spelled := file("spelled.conf", "[global]\n  ConfigFile = \""+b+"\"\n")
	inc := file("inc.conf", "config file = "+b+"\n")
	through := file("through.conf", "[global]\n  include = "+inc+"\n[x]\n  path = /x\n")
	for in, want := range map[string]string{spelled: b, through: b, a: b, b: b, gone: gone, perUser: perUser, loop: filepath.Join(dir, "loop2.conf")} {
		if got := followConfigFile(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestNamesOtherSources(t *testing.T) {
	for content, want := range map[string]bool{
		"[global]\n": false,
		"[global]\n;include = /x\n# include = /x\n": false,
		"[global]\n include = /x.conf\n":            true,
		"[global]\n Config  Backend = registry\n":   true,
		"[a]\n path = /include = x\n":               false,
	} {
		if got := namesOtherSources(content); got != want {
			t.Errorf("%q: %v", content, got)
		}
	}
}

func TestMissingConfReadsAsEmpty(t *testing.T) {
	dir := t.TempDir()
	if c, err := ReadShareConfig(filepath.Join(dir, "smb.conf")); c != "" || err != nil {
		t.Errorf("%q, %v", c, err)
	}
	if _, err := ReadShareConfig(filepath.Join(dir, "no", "smb.conf")); err == nil {
		t.Error("a missing directory is not an empty file")
	}
}

func TestRunHelpers(t *testing.T) {
	dir := t.TempDir()
	script := func(name, body string) {
		os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0755)
	}
	script("hangs", "sleep 60\n")
	script("leaves", "sleep 60 &\necho ok\n")
	script("floods", "head -c 40000000 /dev/zero\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	start := time.Now()
	if _, _, err := run(context.Background(), 300*time.Millisecond, "hangs"); err == nil {
		t.Error("no timeout")
	}
	if out, code, err := run(context.Background(), 20*time.Second, "leaves"); err != nil || code != 0 || out != "ok\n" {
		t.Errorf("%q %d %v", out, code, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("waited for what the command left behind")
	}
	if _, _, err := run(context.Background(), 20*time.Second, "floods"); !errors.Is(err, errTooMuchOutput) {
		t.Error(err)
	}
}

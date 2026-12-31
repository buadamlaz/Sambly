package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func load(t *testing.T, yaml string) (*Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestDefaultsStayOnLocalhost(t *testing.T) {
	for _, path := range []string{"/nonexistent", ""} {
		cfg, err := Load(path)
		if err != nil || !strings.HasPrefix(cfg.Server.Listen, "127.0.0.1:") {
			t.Errorf("%q: %v %v", path, cfg, err)
		}
	}
	if _, err := load(t, "# only a comment\n"); err != nil {
		t.Errorf("empty file: %v", err)
	}
}

func TestBadValuesAreRefused(t *testing.T) {
	for yaml, want := range map[string]string{
		"security: {cookie_secue: true}":           "cookie_secue",
		"security: {login_lockout_window: 0s}":     "login_lockout_window",
		"security: {session_idle_timeout: -5m}":    "session_idle_timeout",
		"security: {session_absolute_timeout: 1s}": "session_absolute_timeout",
		"security: {login_max_attempts: 0}":        "login_max_attempts",
		"filesystem: {allowed_dirs: ['*']}":        "allowed_dirs",
		"filesystem: {allowed_dirs: [srv]}":        "allowed_dirs",
		"filesystem: {allowed_dirs: []}":           "allowed_dirs",
		"filesystem: {max_upload_mb: 0}":           "max_upload_mb",
		"server: {trusted_proxies: [10.0.0.0/40]}": "trusted_proxies",
		"server: {trusted_proxies: [proxy.lan]}":   "trusted_proxies",
		"update: {source: ftp://x/y}":              "update.source",
		"i18n: {default_locale: ''}":               "default_locale",
	} {
		if _, err := load(t, yaml); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", yaml, err)
		}
	}
	if _, err := load(t, "server: {trusted_proxies: [10.0.0.1, 172.16.0.0/12, '::1']}"); err != nil {
		t.Error(err)
	}
}

func TestWholeDisk(t *testing.T) {
	for yaml, want := range map[string]bool{"[/]": true, "[/home, //]": true, "[/home]": false} {
		cfg, err := load(t, "filesystem: {allowed_dirs: "+yaml+"}")
		if err != nil || cfg.Filesystem.WholeDisk() != want {
			t.Errorf("%s: %v", yaml, err)
		}
	}
}

func TestShippedExamplesLoad(t *testing.T) {
	files, _ := filepath.Glob("../../configs/*.yaml")
	if len(files) == 0 {
		t.Fatal("no example")
	}
	for _, f := range files {
		if _, err := Load(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

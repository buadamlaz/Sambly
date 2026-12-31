// Package config loads and validates Sambly's configuration file.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

type ServerConfig struct {
	Listen         string   `yaml:"listen"`
	TrustedProxies []string `yaml:"trusted_proxies"`
}

type DatabaseConfig struct {
	Path string `yaml:"path"`
}

type SambaConfig struct {
	ConfigPath string `yaml:"config_path"`
}

type FilesystemConfig struct {
	AllowedDirs []string `yaml:"allowed_dirs"`
	MaxUploadMB int      `yaml:"max_upload_mb"`
}

type SecurityConfig struct {
	SessionIdleTimeout     time.Duration `yaml:"session_idle_timeout"`
	SessionAbsoluteTimeout time.Duration `yaml:"session_absolute_timeout"`
	LoginMaxAttempts       int           `yaml:"login_max_attempts"`
	LoginLockoutWindow     time.Duration `yaml:"login_lockout_window"`
	CookieSecure           bool          `yaml:"cookie_secure"`
}

type UpdateConfig struct {
	// Source is where releases are fetched from; empty means GitHub. A
	// mirror needs no trust: releases are signed (internal/update).
	Source string `yaml:"source"`
}

type I18nConfig struct {
	DefaultLocale string `yaml:"default_locale"`
	// No longer used (every language is offered); older files still have it.
	SupportedLocales []string `yaml:"supported_locales"`
}

type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Database   DatabaseConfig   `yaml:"database"`
	Samba      SambaConfig      `yaml:"samba"`
	Filesystem FilesystemConfig `yaml:"filesystem"`
	Security   SecurityConfig   `yaml:"security"`
	I18n       I18nConfig       `yaml:"i18n"`
	Update     UpdateConfig     `yaml:"update"`
}

func defaults() Config {
	return Config{
		Server: ServerConfig{
			Listen:         "127.0.0.1:7262",
			TrustedProxies: []string{},
		},
		Database: DatabaseConfig{
			Path: "./data/sambly.db",
		},
		Samba: SambaConfig{
			ConfigPath: "/etc/samba/smb.conf",
		},
		Filesystem: FilesystemConfig{
			AllowedDirs: []string{"/home", "/mnt"},
			MaxUploadMB: 2048,
		},
		Security: SecurityConfig{
			SessionIdleTimeout:     30 * time.Minute,
			SessionAbsoluteTimeout: 12 * time.Hour,
			LoginMaxAttempts:       5,
			LoginLockoutWindow:     15 * time.Minute,
			CookieSecure:           false,
		},
		I18n: I18nConfig{
			DefaultLocale: "en",
		},
	}
}

// Load reads the YAML configuration at path, applying defaults for any
// field the file does not set. A missing file is not an error: Sambly
// starts from defaults so a fresh checkout can run without configuration.
func Load(path string) (*Config, error) {
	cfg := defaults()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			if verr := cfg.validate(); verr != nil {
				return nil, verr
			}
			return &cfg, nil
		}
		return nil, fmt.Errorf("config: reading %s: %w", path, err)
	}

	// A misspelt key would silently leave its setting at the default --
	// "cookie_secue: true" must not start as if all were well.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: parsing %s: %w", path, err)
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) validate() error {
	if c.Server.Listen == "" {
		return fmt.Errorf("config: server.listen must not be empty")
	}
	if c.Database.Path == "" {
		return fmt.Errorf("config: database.path must not be empty")
	}
	if len(c.Filesystem.AllowedDirs) == 0 {
		return fmt.Errorf("config: filesystem.allowed_dirs must list at least one directory")
	}
	if c.Filesystem.MaxUploadMB <= 0 {
		return fmt.Errorf("config: filesystem.max_upload_mb must be positive")
	}
	if c.I18n.DefaultLocale == "" {
		return fmt.Errorf("config: i18n.default_locale must not be empty")
	}
	if c.Security.LoginMaxAttempts <= 0 {
		return fmt.Errorf("config: security.login_max_attempts must be positive")
	}
	for name, d := range map[string]time.Duration{
		"session_idle_timeout": c.Security.SessionIdleTimeout, "session_absolute_timeout": c.Security.SessionAbsoluteTimeout,
		"login_lockout_window": c.Security.LoginLockoutWindow,
	} {
		if d < time.Minute {
			return fmt.Errorf("config: security.%s must be at least 1m", name)
		}
	}
	for _, dir := range c.Filesystem.AllowedDirs {
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("config: filesystem.allowed_dirs: %q must be an absolute path (\"/\" opens the whole disk)", dir)
		}
	}
	if u, err := url.Parse(c.Update.Source); err != nil || (c.Update.Source != "" && (u.Host == "" || (u.Scheme != "https" && u.Scheme != "http"))) {
		return fmt.Errorf("config: update.source: %q is not a web address", c.Update.Source)
	}
	for _, p := range c.Server.TrustedProxies {
		if _, err := ParseProxy(p); err != nil {
			return fmt.Errorf("config: server.trusted_proxies: %q is neither an address nor a network", p)
		}
	}
	return nil
}

// WholeDisk reports whether allowed_dirs contains "/": the file browser and
// new shares then reach everything, the system's own files included.
func (f FilesystemConfig) WholeDisk() bool {
	for _, dir := range f.AllowedDirs {
		if filepath.Clean(dir) == "/" {
			return true
		}
	}
	return false
}

// ParseProxy reads one trusted_proxies entry: an address or a CIDR network.
func ParseProxy(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
	}
	return netip.ParsePrefix(s)
}

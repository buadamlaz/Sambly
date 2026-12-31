# Sambly — Configuration

Sambly reads a YAML file at the path given by `--config` (default
`configs/sambly.yaml`). A missing file is not an error: Sambly starts from
built-in defaults (`internal/config/config.go: defaults()`), which are
safe for local, single-machine use. Copy `configs/sambly.example.yaml` to
get a starting point with every field commented.

There are no secrets in Sambly's configuration today. Sessions are opaque
server-side tokens with no signing key to manage (see
`docs/SECURITY.md`); if a later phase introduces a secret, it must come
from an environment variable or a protected secret file — never a
committed YAML value.

## Fields

```yaml
server:
  listen: "127.0.0.1:7262"      # bind address; keep localhost-only unless
                                  # you intend LAN/Tailscale/tunnel exposure
  trusted_proxies: []            # IPs or CIDR ranges allowed to set X-Forwarded-For;
                                  # empty = never trust forwarded headers

database:
  path: "./data/sambly.db"

samba:
  config_path: "/etc/samba/smb.conf" # default: the file smbd uses, see below

filesystem:
  allowed_dirs: ["/home", "/mnt"]      # absolute paths; "/" = the whole disk, see below
  max_upload_mb: 2048                  # per uploaded file

security:
  session_idle_timeout: "30m"
  session_absolute_timeout: "12h"
  login_max_attempts: 5
  login_lockout_window: "15m"
  cookie_secure: false            # set true once served over HTTPS

i18n:
  default_locale: "en"

update:
  source: ""                      # empty = GitHub; see docs/RELEASE.md
```

## Validation

`config.Load` rejects a config that:

- has a key it does not know (a typo would otherwise be ignored silently);
- leaves `server.listen`, `database.path` or `i18n.default_locale` empty;
- lists no `filesystem.allowed_dirs`, or one that is not an absolute path
  (`*` is not a path; the whole disk is `/`);
- has a `trusted_proxies` entry that is neither an IP address nor a range;
- sets a session timeout or lockout window under one minute, or
  `login_max_attempts` under one;

Sambly does not start on an invalid configuration.

## Which smb.conf

Leave `samba.config_path` out: Sambly then edits the file smbd uses, also when
that is not `/etc/samba/smb.conf`, and follows when it moves. Another value
pins one file; if smbd uses a different one, the smb.conf page says so.

The session timeout, lockout, language and a few more values can also be
changed in the UI (Settings). Those are stored in the database and win over
this file; stored values that are no longer valid are ignored.

## Opening the whole disk

```yaml
filesystem:
  allowed_dirs: ["/"]
```

The file browser then starts at the real `/` and every operation works on
every file, system files included. Sambly runs as root, so nothing else
holds it back: whoever signs in owns the machine. This is the operator's own
decision and risk. Never make the port reachable from the internet in this
mode; use localhost, the LAN or a VPN.

Sambly blocks nothing here, but a few things stay as they are:

- `/` itself can't be deleted, renamed, moved, copied, packed or given new
  permissions (that would be recursive).
- Files in `/proc` and `/sys` can be read but not copied or packed; the
  kernel makes them up while they are read.
- Sharing a system folder (`/etc`, `/home`, `/var/lib/...`) works, but its
  owner and mode are left alone. For any other folder a new share sets both.
- The systemd unit still makes `/proc/sys`, `/sys` and the control groups
  read-only.

A warning is written to the log at every start. A change needs a restart:
`systemctl restart sambly`.

## CLI flags

| Flag | Default | Purpose |
|---|---|---|
| `--config` | `configs/sambly.yaml` | Path to the YAML configuration file |
| `--web` | | Serve the interface from this directory instead of the built-in one (development; switches off updating from the interface) |
| `--check <db copy>` | | Only check that this version can run with `--config` and a copy of the database; used by an update |
| `--version` | | Print the version and exit |
| `--licenses` | | Print the license and those of the projects built in, and exit |

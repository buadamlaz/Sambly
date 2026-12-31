# Settings file

Most settings are in the web page under Settings and take effect at once. This
file holds what has to be known before the page exists, or what must not be
changed from it: the port, the folders Sambly may open, the proxy in front.

## Where it is and how to change it

| Installed with | File |
|---|---|
| `install.sh` | `/opt/sambly/configs/sambly.yaml` |
| from source | `configs/sambly.yaml`, copied from `configs/sambly.example.yaml` |

```sh
sudo nano /opt/sambly/configs/sambly.yaml
sudo systemctl restart sambly
```

Sambly reads the file once, when it starts, so **every change needs that
restart**. The dashboard notices a changed file and offers it too; if there is
a mistake in the file, it says which and doesn't. It takes a few seconds. Samba goes on, its clients stay connected
and you stay signed in; only an upload or copy that is running in Sambly breaks
off.

It is YAML: indent with spaces, never tabs, and keep a space after the colon.
What you leave out has its default. Updating never touches the file.

## All settings

| Setting | Default | What it does |
|---|---|---|
| **`server`** | | |
| `listen` | `"127.0.0.1:7262"` | Address and port of the page. `0.0.0.0` is every network (what `install.sh` sets), `127.0.0.1` only this machine, or one address of the server |
| `trusted_proxies` | `[]` | Addresses or networks of your reverse proxy. Only from there is `X-Forwarded-For` believed |
| **`filesystem`** | | |
| `allowed_dirs` | `["/home", "/mnt"]` | The only folders the file browser and new shares can reach. Full paths; [`"/"` is the whole disk](#opening-the-whole-disk). `install.sh` asks for them |
| `max_upload_mb` | `2048` | Largest file that can be uploaded, in megabytes |
| **`security`** | | |
| `session_idle_timeout` | `"30m"` | Signed out after this long without doing anything. * |
| `session_absolute_timeout` | `"12h"` | Signed out after this long in any case |
| `login_max_attempts` | `5` | Wrong passwords before an address is locked out. * |
| `login_lockout_window` | `"15m"` | How long it stays locked out. * |
| `cookie_secure` | `false` | `true` once the page is reached over HTTPS only. Signing in over plain HTTP stops working then |
| **`i18n`** | | |
| `default_locale` | `"en"` | Language for browsers that haven't chosen one: `en` `tr` `de` `es` `fr` `it` `nl` `pl` `pt-BR` `cs` `uk` `ru` `zh-CN` `ja` `ko` `hi` `id`. * |
| **`database`** | | |
| `path` | `"./data/sambly.db"` | Sambly's own database. `install.sh` sets `/opt/sambly/data/sambly.db` |
| **`samba`** | | |
| `config_path` | the file smbd uses | Leave it out: Sambly finds the `smb.conf` that smbd uses and follows when it moves. A path here pins one file |
| **`update`** | | |
| `source` | GitHub | Web address of a mirror to fetch new versions from, see [Releases](RELEASE.md) |

\* Also in the web page. Once it is changed there, the page wins and the value
in this file is ignored.

Times are written as `"90s"`, `"15m"`, `"12h"` or `"1h30m"`, and are at least
one minute.

## Examples

**Add a disk**

```yaml
filesystem:
  allowed_dirs:
    - "/home"
    - "/srv/samba"
    - "/mnt/disk2"
```

**Another port**

```yaml
server:
  listen: "0.0.0.0:8080"
```

The page is then at `http://your-server:8080`.

**Only from the server itself**, for example through an SSH tunnel

```yaml
server:
  listen: "127.0.0.1:7262"
```

**Behind a reverse proxy with HTTPS** (nginx, Caddy, Nginx Proxy Manager)

```yaml
server:
  listen: "127.0.0.1:7262"
  trusted_proxies: ["127.0.0.1"]

security:
  cookie_secure: true
```

If the proxy runs in Docker or on another machine it can't reach `127.0.0.1`.
Then listen on an address it can reach and name the address or network it comes
from, such as `["172.16.0.0/12"]` for Docker. The proxy itself:
[Deployment](DEPLOYMENT.md).

**Larger uploads** (10 GB)

```yaml
filesystem:
  max_upload_mb: 10240
```

A reverse proxy in front usually has a limit of its own.

## If Sambly doesn't start

It refuses a file with a mistake rather than starting with something you didn't
mean. The reason is in the log:

```sh
sudo journalctl -u sambly -n 20 --no-pager
```

| Message contains | Cause |
|---|---|
| `field ... not found` | A setting is misspelt or stands under the wrong heading |
| `found character that cannot start any token` | A tab instead of spaces |
| `must be an absolute path` | A folder in `allowed_dirs` doesn't begin with `/` |
| `must be at least 1m` | A time is under one minute |
| `address already in use` | Another program has that port |

A file that is missing altogether is not a mistake: Sambly then starts with the
defaults, on `127.0.0.1` only.

## Opening the whole disk

```yaml
filesystem:
  allowed_dirs: ["/"]
```

The file browser then starts at the real `/` and every operation works on
every file, system files included. Sambly runs as root, so nothing else
holds it back: whoever signs in owns the machine. This is your own decision
and risk. Never make the port reachable from the internet in this mode; use
localhost, the LAN or a VPN.

A few things stay as they are:

- `/` itself can't be deleted, renamed, moved, copied, packed or given new
  permissions (that would be recursive).
- Files in `/proc` and `/sys` can be read but not copied or packed; the
  kernel makes them up while they are read.
- Sharing a system folder (`/etc`, `/home`, `/var/lib/...`) works, but its
  owner and mode are left alone. For any other folder a new share sets both.
- The systemd unit still makes `/proc/sys`, `/sys` and the control groups
  read-only.

A warning is written to the log at every start.

## Command line

| Option | Default | |
|---|---|---|
| `--config <file>` | `configs/sambly.yaml` | the settings file |
| `--web <folder>` | | serve the interface from this folder instead of the built-in one (development; switches off updating from the page) |
| `--check <db copy>` | | only check that this version can run with `--config` and a copy of the database; used by an update |
| `--version` | | print the version |
| `--licenses` | | print the license and those of the projects built in |

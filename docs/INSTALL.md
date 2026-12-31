# Installing Sambly

Debian 12, Ubuntu 22.04 or newer, on amd64 or arm64, with systemd.

```sh
u=https://github.com/buadamlaz/Sambly/releases/latest/download/install.sh; (curl -fsSL $u || wget -qO- $u) | sudo bash
```

It downloads with `curl`, or with `wget` where there is no `curl`. Neither of
them: `sudo apt install curl` first. No `sudo`: sign in as root (`su -`) and
leave the word out. Everything else that is missing the installer adds itself.

A first installation opens with the logo; any key skips it. Then it asks for
the language, English by default: English,
Turkish, German, Spanish, French, Italian, Dutch, Polish, Portuguese (Brazil),
Russian, Chinese (simplified), Japanese. `--lang CODE` skips the question. The
web interface starts in the same language, and later runs of the script (update,
password, uninstall) speak it without asking again. All questions come first, then
it works on its own:

1. **the port** of the web page (Enter: 7262, SAMB on a phone keypad);
2. **the folders** Sambly may open:
   - *Default* (Enter): `/home`, `/mnt`, `/srv/samba`. Under WSL without
     `/mnt`, which is the whole Windows disk there;
   - *Custom*: folders separated by commas; `/srv/samba` is added;
   - *All*: `/`, full access to the whole system, after a warning and y/n;
3. **the administrator's** username and password. Enter alone makes a random
   password of 10 characters, shown once.

Sambly then runs as a service and answers on all networks. **Never open its
port to the internet**; use Tailscale or another VPN. Samba's configuration,
shares and network settings are not touched.

It stops with a message if it isn't run as root, if systemd isn't running, or
if the processor isn't supported. What is missing of `samba`, `iproute2`,
`curl`, `openssl` and `smartmontools` it installs with apt; where there is no
apt it names them. An SSH server is not needed and not installed.

## With Samba already there

Nothing of it is changed by installing, and smbd is not restarted.

- **Your `smb.conf` is found where smbd uses it**: from the running smbd, else
  from its systemd unit and `/etc/default/samba` (`-s /other/smb.conf`), else
  the usual place. If you move the file later, Sambly follows.
- The installer shows the file and how many shares it found, or says that the
  file is missing or that Samba doesn't accept it.
- If Samba is off because someone disabled it, it stays off. If it is only
  stopped, or was just installed, it is started.
- The first change made in Sambly keeps the original as
  `smb.conf.before-sambly`, next to it. It is never replaced or deleted.
- Shares from an `include` file or the registry are listed by name but can't be
  edited in Sambly.

Sambly is not installed on an Active Directory domain controller, or next to
another Samba (in a container, or built by hand).

## Afterwards

Later, the same command shows a menu: update, new password, remove. To do one
of them directly, fetch the file once (`curl -fsSLO https://github.com/buadamlaz/Sambly/releases/latest/download/install.sh`):

| | |
|---|---|
| `sudo bash install.sh` | shows the installed and the newest version, and a menu with the following |
| `sudo bash install.sh update` | newest release (also possible in Settings > General), then the newer Samba of your system, if there is one |
| `sudo bash install.sh password` | new administrator password; ends all sessions and login locks |
| `sudo bash install.sh uninstall` | removes Sambly, asks about its data and whether Samba goes too. With Samba, the shares and Samba users are deleted; the files in the folders and the Linux accounts stay, and a copy of `smb.conf` is kept in `/var/backups/sambly`. With `--yes` Samba stays |

An installation that was cut off is simply started again.

**Samba itself** comes from your system's packages, never from Sambly. If it is
missing, the newest package is installed. If it is there and your system has a
newer one, the script names both versions after installing or updating Sambly
and asks: smbd restarts for it, which cuts off connected users for a moment.
`smb.conf` stays as it is. With `--yes` it is only mentioned.

`--yes` asks nothing: default answers and a random password; on an installed
copy it updates if there is a newer version. `--file DIR`
takes the release from a directory instead of GitHub.

| Path | |
|---|---|
| `/opt/sambly/bin/sambly` | the program, web interface included |
| `/opt/sambly/configs/sambly.yaml` | settings, see `CONFIGURATION.md`; then `systemctl restart sambly` |
| `/opt/sambly/data/` | database: administrator, settings, audit log |
| `/etc/systemd/system/sambly.service` | the service |

## Backing up Sambly's own data

Settings, administrator and audit log are in `/opt/sambly/data/`. Copy them
while Sambly is stopped, or `sambly.db` alone may miss the latest changes,
which are still in `sambly.db-wal`:

```sh
sudo systemctl stop sambly
sudo cp -a /opt/sambly/data /opt/sambly/configs /somewhere/safe/
sudo systemctl start sambly
```

Shares and Samba users are not in there: they are Samba's (`smb.conf`,
`/var/lib/samba`). If the database is ever lost, Sambly starts with the first-run
page again, and anyone who is signed in to the server itself can then create the
administrator; run `sudo bash install.sh password` at once instead.

## What it checks

The release must be signed with Sambly's key (`RELEASE.md`) and match its
checksum, otherwise nothing is installed. The administrator exists before the
page can be reached, so nobody else can claim it. An update first tries the
new version on a copy of the database, and goes back to the old one, data
included, if the new one doesn't answer. A Sambly service that runs from
another directory is not replaced.

## Adding a language

All texts are at the end of `scripts/install.sh`, one `text_CODE()` block per
language with the same keys in the same order as `text_en()`. Add the block,
the code to `CODES`, the name to `LANGUAGES`, and the code to `usage`. `yes=`
and `no=` hold the letters that answer a question besides `y` and `n`. Keep
every `%s`, and their order. Right-to-left and Indic scripts were left out on
purpose: most terminals don't display them properly.

## Trying it from a local build

```sh
bash scripts/release.sh v0.9.0          # makes dist/, needs the signing key
sudo bash scripts/install.sh --file dist
```

`scripts/install-wsl.sh` stays for development: it builds from source.

<p align="center">
  <img src="docs/images/hero.webp" alt="Sambly, a web interface (GUI) for managing a Samba server: dashboard in light and dark theme" width="100%">
</p>

<h1 align="center">Sambly: a web GUI for your Samba server</h1>

<p align="center">
  Manage SMB shares, users, permissions, files and <code>smb.conf</code> on Linux from your browser.<br>
  Self-hosted, one binary, light and dark theme, 17 languages.
</p>

<p align="center">
  <a href="https://github.com/buadamlaz/Sambly/releases"><img src="https://img.shields.io/github/v/release/buadamlaz/Sambly?label=release&color=00BBAB" alt="Latest release"></a>
  <img src="https://img.shields.io/badge/Debian_12+-Ubuntu_22.04+-001A39" alt="Debian 12 and Ubuntu 22.04 or newer">
  <img src="https://img.shields.io/badge/amd64-arm64-001A39" alt="amd64 and arm64">
  <img src="https://img.shields.io/badge/languages-17-00BBAB" alt="17 languages">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-PolyForm_Shield-001A39" alt="License: PolyForm Shield 1.0.0"></a>
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#features">Features</a> ·
  <a href="#languages">Languages</a> ·
  <a href="#security">Security</a> ·
  <a href="#faq">FAQ</a> ·
  <a href="#documentation">Docs</a> ·
  <a href="#license">License</a>
</p>

---

**Sambly is a self-hosted web interface for Samba**, the software that lets a
Linux machine share folders with Windows, macOS, Linux and phones over
SMB/CIFS. It turns a Debian or Ubuntu server, a home server, a NAS you built
yourself or a small office file server into something you can run without
memorising `smb.conf`, `smbpasswd`, `pdbedit` and `smbstatus`.

Create a share in a short wizard. See who is connected and which files are
open. Browse, upload and edit files. Keep an eye on the disks. And when
you do want to edit `smb.conf` by hand, there is an editor that checks the file
with `testparm` and keeps a backup every time.

```sh
u=https://github.com/buadamlaz/Sambly/releases/latest/download/install.sh; (curl -fsSL $u || wget -qO- $u) | sudo bash
```

> [!IMPORTANT]
> Sambly runs as root on the machine that runs Samba, and answers on your
> network over plain HTTP. Keep it off the internet: use a VPN such as
> Tailscale, or a reverse proxy with HTTPS. More under [Security](#security).

## Screenshots

<table>
  <tr>
    <td width="50%"><img src="docs/images/dashboard.webp" alt="Samba dashboard: shares, sessions, open files, network throughput and service health"></td>
    <td width="50%"><img src="docs/images/file-browser.webp" alt="Web file browser for Samba shares, dark theme"></td>
  </tr>
  <tr>
    <td align="center"><b>Dashboard</b><br>Shares, sessions, traffic and services at a glance</td>
    <td align="center"><b>File browser</b><br>Upload, edit, zip, move, set permissions</td>
  </tr>
  <tr>
    <td><img src="docs/images/shares.webp" alt="Managing Samba shares: access, read-only, guest, hidden, disk usage"></td>
    <td><img src="docs/images/monitoring.webp" alt="Server monitoring: CPU, memory, disk I/O, network, temperature and S.M.A.R.T. disk health"></td>
  </tr>
  <tr>
    <td align="center"><b>Shares</b><br>Who may read or write, on and off with a switch</td>
    <td align="center"><b>Monitoring</b><br>Live charts and S.M.A.R.T. disk health</td>
  </tr>
  <tr>
    <td><img src="docs/images/users.webp" alt="Samba users and groups: passwords and group membership"></td>
    <td><img src="docs/images/smb-conf.webp" alt="smb.conf editor with testparm validation and backups, dark theme"></td>
  </tr>
  <tr>
    <td align="center"><b>Users and groups</b><br>Accounts, passwords, membership</td>
    <td align="center"><b>smb.conf editor</b><br>Checked with testparm, backed up, reversible</td>
  </tr>
</table>

<sub>The screenshots show sample data.</sub>

## Features

### Samba shares without the manual
- Create and edit shares in a guided wizard: path, access, permissions, review.
- Read or read-and-write access per user or group, guest shares, hidden and read-only shares.
- Recycle bin, file operation auditing and blocking of `.DS_Store` and `Thumbs.db` per share.
- Warnings before a risky choice, such as a share every guest can write to.
- Turn a share off and on again without losing its settings.

### Users, groups and passwords
- Add Samba users and set their passwords; each gets a restricted account with no shell and no SSH.
- Give a whole team access with groups.
- Disable an account without deleting it.

### Files in the browser
- Browse, upload files and whole folders, download, rename, copy, move, delete.
- Pack and unpack `.zip` archives, edit text files, change owner and mode.
- List and grid view, keyboard shortcuts, drag and drop.
- Reaches only the folders you allow and never follows a symbolic link out of them.

### See what is going on
- Live sessions: who, from where, on which share, with which SMB protocol. Disconnect one client or all.
- Open files and locks, with a way to clear a stale one.
- CPU, memory, disk I/O, network and temperature charts, and S.M.A.R.T. disk health.
- `smbd` and `nmbd` logs, file operations, and an audit log of everything done in Sambly.

### `smb.conf`, safely
- Edit it directly, jump between sections, download or restore a backup.
- Nothing is written until `testparm` accepts it; every change makes a timestamped backup first.
- `smbd` is reloaded, so connected users stay connected.
- Settings for SMB protocol version, encryption, signing, network interfaces and allowed addresses.

### Light and dark
Light, dark, or following the system, with five accent colours. The
administrator picks what everybody sees first; each browser can choose its own.

### Easy to live with
- One program file and an SQLite database. No Docker, PHP, Node.js or database server.
- Installs, updates and uninstalls with one script; also updates from the web page.
- Updates are signed, tried on a copy of the database first, and undone by themselves if the new version doesn't start.
- Works on a phone.

## Languages

<p align="center">
  <img src="docs/images/languages.webp" alt="Sambly's Samba web interface in English, Turkish, German, French, Japanese, Chinese, Russian and Hindi" width="100%">
</p>

**The whole interface speaks 17 languages:** English, Türkçe, Deutsch, Español,
Français, Italiano, Nederlands, Polski, Português (Brasil), Čeština,
Українська, Русский, 简体中文, 日本語, 한국어, हिन्दी and Bahasa Indonesia.
Arabic is planned.

Pick one in the top bar, or set the default for everybody in the settings. Most
translations have not been read by a native speaker yet. If something sounds
wrong in yours, a correction is very welcome: every text is in
[`locales/`](locales), see [`docs/I18N.md`](docs/I18N.md).

## Install

**You need** Debian 12, Ubuntu 22.04 or newer, on amd64 or arm64, with systemd.
64-bit Raspberry Pi OS and Linux Mint are built on these and should work too;
other distributions are untested. Reports are welcome.

```sh
u=https://github.com/buadamlaz/Sambly/releases/latest/download/install.sh; (curl -fsSL $u || wget -qO- $u) | sudo bash
```

It downloads with `curl`, or with `wget` where there is no `curl`. Neither of
them: `sudo apt install curl` first. No `sudo`: sign in as root (`su -`) and
leave the word out. Everything else that is missing the installer adds itself.

<p align="center">
  <img src="docs/images/install.gif" alt="Installing the Sambly Samba GUI in a Linux terminal" width="760">
</p>

The installer asks for a language and three things: the port, the folders
Sambly may open, and the administrator's username and password. It installs Samba
if it is missing, checks the signature of the download and starts the service.
Then open `http://your-server:7262`.

Later, the same command shows a menu: update, new password, remove. To do one
of them directly, fetch the file once (`curl -fsSLO https://github.com/buadamlaz/Sambly/releases/latest/download/install.sh`):

| Command | |
|---|---|
| `sudo bash install.sh` | installed and newest version, and a menu |
| `sudo bash install.sh update` | update Sambly, and Samba if you say yes; Sambly also under Settings > General |
| `sudo bash install.sh password` | new administrator password |
| `sudo bash install.sh uninstall` | remove Sambly; asks whether Samba goes too, your files always stay |

Your existing `smb.conf` and shares are not changed by installing. Everything
else, unattended installs included: [`docs/INSTALL.md`](docs/INSTALL.md).

## Security

An administration panel for a file server has a lot of power, so read this first.

- **It runs as root** on the machine that runs Samba. It has to: it edits
  `smb.conf`, creates accounts and sets folder ownership. Whoever signs in as
  its administrator can do all of that.
- **It speaks plain HTTP** on your whole network after installation. Put a
  reverse proxy with HTTPS in front, or reach it over a VPN. Never open its
  port to the internet.
- **It is young software.** Changes to `smb.conf` are checked and backed up,
  but keep your own backups too.

What it does for its part: passwords are stored as Argon2id hashes, repeated
failed logins lock the address, sessions expire and can be closed from the
profile page, every change needs a CSRF token, file access is confined to the
folders you allowed, and every administrative action lands in the audit log.
The reasoning is in [`docs/SECURITY.md`](docs/SECURITY.md); to report a
problem, see [`SECURITY.md`](SECURITY.md).

## FAQ

<details>
<summary><b>Is there a GUI for Samba on Linux?</b></summary>

Samba itself comes without one: it is configured in `/etc/samba/smb.conf` and
with command line tools. Its old web tool, SWAT, was removed in Samba 4.1.
Sambly is a web GUI for exactly this: it runs on the server and you use it from
any browser on your network.
</details>

<details>
<summary><b>Can I use it with my existing Samba configuration?</b></summary>

Yes. It finds the `smb.conf` your Samba uses, wherever it is, shows the shares
that are in it and changes only what you change. The original is kept as
`smb.conf.before-sambly`, and a backup is written before every save.
</details>

<details>
<summary><b>Does it replace Samba?</b></summary>

No. Samba serves the files, Sambly manages it. If you stop or remove Sambly,
your shares go on working, unless you tell the uninstaller to remove Samba too.
</details>

<details>
<summary><b>Does it work as a NAS interface?</b></summary>

For the file sharing part, yes: shares, users, files, sessions, disk health. It
doesn't create RAID arrays, format disks or install apps.
</details>

<details>
<summary><b>Is there a Docker image?</b></summary>

No. Sambly manages the Samba service and the user accounts of the machine it
runs on, which a container is meant to be kept away from.
</details>

<details>
<summary><b>Can Samba users sign in to change their own password?</b></summary>

No. There is one administrator account, separate from the Samba users.
</details>

<details>
<summary><b>Does it work as an Active Directory domain controller?</b></summary>

No, it is made for a standalone Samba file server.
</details>

<details>
<summary><b>Is it free? Can I use it at work?</b></summary>

Yes and yes. Use it at home, in your company or at your school, free of charge.
What you may not do is sell it or turn it into a product of your own; see
[License](#license).
</details>

## Build from source

Needs [Go 1.27 or newer](https://go.dev/dl/), Samba and `iproute2`;
`smartmontools` for disk health is optional.

```sh
git clone https://github.com/buadamlaz/Sambly.git
cd Sambly
go build -o bin/sambly ./cmd/sambly
cp configs/sambly.example.yaml configs/sambly.yaml   # edit allowed_dirs
sudo ./bin/sambly
```

Then open `http://localhost:7262` on the server and create the administrator.
From another machine the page also asks for the one-time code in Sambly's log.
Built this way it listens on `127.0.0.1` only and doesn't update itself; to run
it as a service, see [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md).

`filesystem.allowed_dirs` is the only part of the disk the file browser and new
shares can touch, so set it before the first start.

**Working on the interface:** it is Vue 3 and Vite in `frontend/`, built into
`web/`, which is committed and compiled into the program. Node.js is needed
only for this.

```sh
cd frontend
npm install
npm run dev      # hot reload, passes /api on to 127.0.0.1:7262
npm run build    # writes ../web; commit it with your change
```

## Documentation

| | |
|---|---|
| [Installing](docs/INSTALL.md) | the installer, updating, removing, unattended use |
| [Configuration](docs/CONFIGURATION.md) | every field of the settings file |
| [Deployment](docs/DEPLOYMENT.md) | running it yourself, reverse proxy, VPN |
| [Security](docs/SECURITY.md) | how sign-in, sessions, files and `smb.conf` are protected |
| [Languages](docs/I18N.md) | translating, adding a language |
| [HTTP API](docs/API.md) | every endpoint |
| [Architecture](docs/ARCHITECTURE.md) | how the pieces fit together |
| [Database](docs/DATABASE.md) | schema and migrations |
| [Releases](docs/RELEASE.md) | signing and publishing |

## Contributing

Bug reports, translations, ideas and pull requests are welcome:
[issues](https://github.com/buadamlaz/Sambly/issues),
[how to contribute](CONTRIBUTING.md).

## License

Sambly is made by [@buadamlaz](https://github.com/buadamlaz). Its source is
open for everyone to read, use and improve, under the
[PolyForm Shield License 1.0.0](LICENSE). **Sambly is not for sale, and nobody
may sell it.**

| | |
|---|---|
| ✅ | Use it, at home and in a company, free of charge |
| ✅ | Read the source, change it for yourself, send improvements |
| ✅ | Pass it on for free, with its license |
| ❌ | Sell it, or offer it or a changed version as your own product or service, paid or free |

This is a summary; the text in [`LICENSE`](LICENSE) is what counts. For
anything it doesn't allow, ask [@buadamlaz](https://github.com/buadamlaz)
first.

---

<sub>Sambly is an independent project, not affiliated with or endorsed by the
Samba Team. Samba is a registered trademark of Software Freedom Conservancy;
Windows, macOS and other names belong to their owners. Third-party components:
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).</sub>

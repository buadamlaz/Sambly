# Sambly — Deployment

For a normal installation see `docs/INSTALL.md`. This page is for building it
yourself and running it your own way.

Sambly runs **as root** on the machine that runs Samba. It has to: it edits
smb.conf, creates Unix groups and Samba accounts, and sets folder ownership.
Treat its administrator account like root.

## What it needs

- **Samba**: `smbd`, `smbpasswd`, `pdbedit`, `testparm`, `smbcontrol`, `smbstatus`.
- **`ss`** (package `iproute2`) for the network throughput card. Samba has no
  byte counters, so `internal/samba/nettraffic.go` reads the kernel's TCP
  accounting for smbd's ports. Without `ss` the card stays at zero.
- **`smartctl`** (package `smartmontools`, optional) for disk health. Without
  it the card says so and everything else works.

## Building

```sh
go build -o bin/sambly ./cmd/sambly
```

One static program: the SQLite driver is pure Go, and the web interface is
compiled in. `web/` holds the built interface and is committed, so Node.js is
not needed for this. Only a change to the interface needs it:

```sh
cd frontend
npm install
npm run build       # writes into ../web; commit it with your change
```

With hot reload against a running backend:

```sh
./bin/sambly --web web &
cd frontend && npm run dev         # passes /api on to :7262
```

`scripts/install-wsl.sh` builds from source and installs the result as a
service in a local WSL2 distribution, for development; its messages are in
Turkish.

## Running

```sh
sudo ./bin/sambly --config configs/sambly.local.yaml
```

- Without a configuration file Sambly runs on built-in defaults
  (`docs/CONFIGURATION.md`).
- `--web <directory>` serves another copy of the interface during development.
- The database's directory is created if it is missing.
- `SIGINT` and `SIGTERM` stop it cleanly, waiting up to 10 seconds for requests
  in progress.

Until an administrator exists, the page asks for the one-time code that Sambly
prints to its log (`setup_code`; with systemd: `journalctl -u sambly | grep
setup_code`). It is not needed when you open `http://localhost:<port>` on the
server itself.

## Who can reach it

Built this way it listens on `127.0.0.1:7262`, **this machine only**. Change
`server.listen` when you want to reach it from your network, over a VPN such as
Tailscale, or through a tunnel or reverse proxy. Never open its port to the
internet directly.

Sambly has no TLS of its own. Behind a reverse proxy that does HTTPS, set
`server.trusted_proxies` to the proxy's address and `security.cookie_secure:
true` (`docs/SECURITY.md`).

## systemd unit

```ini
[Unit]
Description=Sambly
After=network-online.target smbd.service
Wants=network-online.target

[Service]
WorkingDirectory=/opt/sambly
ExecStart=/opt/sambly/bin/sambly --config /opt/sambly/configs/sambly.local.yaml
Restart=on-failure
UMask=0022
NoNewPrivileges=yes
ProtectClock=yes
ProtectHostname=yes
ProtectKernelLogs=yes
ProtectKernelModules=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK

[Install]
WantedBy=multi-user.target
```

Do not add `ProtectSystem=strict`, `ProtectHome`, `PrivateDevices` or
`PrivateNetwork`: they break share folders, S.M.A.R.T. and the network
card.

## The top of smb.conf

Every smb.conf Sambly writes starts with the same banner
(`internal/samba/conf_header.txt`) and a `Global Settings` line; a `Shares` line
separates `[global]` from what follows. It is put back on every write.
Comments above the first section are replaced; a real `key = value` up there is
kept, and everything from the first section on stays as it is. The previous
file is in the backup taken by the same write. A file Sambly only reads is
never changed.

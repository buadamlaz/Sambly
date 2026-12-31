# Releases and updates

Sambly looks at its GitHub releases once a day, shows a new one in Settings
> General > About, and installs it when the administrator presses the button.
It never installs anything by itself: it runs
as root, and a bad release must not lock people out overnight.

The first public version is **v0.9.0**; **v1.0.0** follows after real use with
Windows, macOS and phones and after the update button has worked once for
real. Then: a fix raises the last number, a new feature the middle one.
Versions are always `vMAJOR.MINOR.PATCH`. There are no beta versions; tick
"Set as a pre-release" on GitHub and nobody is offered it.

## Making a release

Once, make the signing key (Windows PowerShell, WSL as root):

```sh
wsl -u root bash /mnt/c/.../Sambly/scripts/release.sh keygen
```

It writes the private key to `~/.config/sambly/release.key` in WSL and the
public one to `internal/update/release.pub`, which has to be committed. Back
the private key up (KeePass). Without it no installed copy accepts another
update; whoever else has it can run code as root on every installation. It
belongs neither in the repository nor in GitHub's secrets.

Then, for each release, with everything committed:

```sh
wsl -u root bash /mnt/c/.../Sambly/scripts/release.sh v0.9.0
```

This runs the tests, builds for amd64 and arm64 and signs. Then push the tag,
create the release on GitHub and attach **all** files from `dist/`:

| File | |
|---|---|
| `sambly-linux-amd64`, `sambly-linux-arm64` | the program, web interface included |
| `release.json` | version, and size and SHA-256 of each program |
| `release.json.sig` | Ed25519 signature of `release.json` |
| `SHA256SUMS` | for people who download by hand |
| `install.sh` | the installer (`docs/INSTALL.md`) |
| `LICENSE`, `THIRD_PARTY_NOTICES.md` | the terms, which have to accompany the program |

## What an update does (`internal/update`)

1. Fetches `releases/latest/download/release.json` and its signature. Without
   a valid signature nothing in it is looked at. Older or equal versions are
   not offered.
2. Downloads the program next to the running one and compares size and
   SHA-256.
3. Copies the database (`sambly-before-update.db`), then runs the new program
   with `--version` and with `--check` against this machine's configuration
   and a copy of the database. Up to here nothing has changed.
4. Keeps the old program as `sambly.old`, renames the new one into place and
   starts it in the same process, so systemd notices nothing. Samba isn't
   touched; sessions stay signed in.
5. The new version has to answer within a minute. If it hangs, or fails to
   start twice, the old program and the database copy come back. Should it get
   stuck before it can watch itself, systemd starts the old program after three
   minutes (`sambly-update-guard`), which then puts itself back.

Each step ends up in the audit log: `update.started`, `update.installed`,
`update.failed`, `update.rolled_back`.

Not available for a copy built from source (version `dev`), one without
`release.pub`, or one started with `--web` (its interface wouldn't change
along with it).

`update.source` in the configuration names another place with the same
layout (`/latest/download/...`, `/download/vX.Y.Z/...`), such as a mirror. It
needs no trust, because of the signature.

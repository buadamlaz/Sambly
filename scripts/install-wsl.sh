#!/usr/bin/env bash
# Installs Sambly inside a local WSL2 Debian/Ubuntu distro as a systemd
# service on port 7262. Development/test deployment; for a
# normal installation see install.sh.
#
# Run from Windows PowerShell:
#   wsl -u root bash /mnt/c/path/to/Sambly/scripts/install-wsl.sh
#
# Another port: add it at the end, e.g. "... install-wsl.sh 7263".
#
# Safe to run again: updates the code, keeps the database and config.
set -Eeuo pipefail

GO_VERSION=1.27.5
APP=/opt/sambly
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CONF="$APP/configs/sambly.local.yaml"
GO_DIR="/usr/local/go-$GO_VERSION"
# Port: argument, else the already installed one, else 7262.
PORT="${1:-}"
[ -n "$PORT" ] || PORT="$(sed -nE 's/^ *listen: ".*:([0-9]+)".*/\1/p' "$CONF" 2>/dev/null || true)"
PORT="${PORT:-7262}"
case "$PORT" in *[!0-9]*) echo "HATA: gecersiz port: $PORT"; exit 1 ;; esac
[ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || { echo "HATA: gecersiz port: $PORT"; exit 1; }

mkdir -p "$SRC/data"
LOG="$SRC/data/wsl-install.log"       # data/ is git-ignored
exec 3>&1 4>&2 > >(tee "$LOG") 2>&1
TEE_PID=$!
# Wait for tee: WSL ends the session at exit and would cut the last lines.
trap 'rc=$?; trap - ERR; exec 1>&3 2>&4 3>&- 4>&-; wait "$TEE_PID" 2>/dev/null || true; exit $rc' EXIT
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nHATA: %s\n' "$*"; exit 1; }
trap 'printf "\nHATA: satir %s basarisiz oldu. Kayit: %s\n" "$LINENO" "$LOG"' ERR

[ "$(id -u)" = 0 ] || die "root gerekli: komutu 'wsl -u root bash ...' ile calistir."
command -v apt-get >/dev/null || die "Debian/Ubuntu gerekli (apt-get yok). 'wsl -l -v' ile dagitimlari listele."
. /etc/os-release; echo "Sistem: $PRETTY_NAME / $(uname -r)"

# The installed copy has no source to update from, and updating replaces it.
[ "$SRC" != "$(readlink -m "$APP")" ] || die "Betigi $APP icinden degil, projenin kendi klasorunden calistir."

step "systemd"
if [ ! -d /run/systemd/system ]; then
  if grep -Eqs '^[[:space:]]*systemd[[:space:]]*=' /etc/wsl.conf; then
    die "/etc/wsl.conf icinde systemd ayari var ama systemd calismiyor. systemd=true yap, sonra 'wsl --shutdown'."
  fi
  if grep -qs '^\[boot\]' /etc/wsl.conf; then
    sed -i '/^\[boot\]/a systemd=true' /etc/wsl.conf
  else
    printf '\n[boot]\nsystemd=true\n' >> /etc/wsl.conf
  fi
  echo "systemd acildi. PowerShell'de 'wsl --shutdown' calistir, sonra bu komutu tekrar calistir."
  exit 3
fi
echo "calisiyor"

step "Paketler"
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
apt-get install -y -q samba smbclient iproute2 smartmontools curl ca-certificates tar

step "Go $GO_VERSION"
if [ ! -x "$GO_DIR/bin/go" ]; then
  case "$(uname -m)" in
    x86_64)  ARCH=amd64; SUM=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 ;;
    *) die "Desteklenmeyen mimari: $(uname -m)" ;;
  esac
  T="$(mktemp -d)"
  curl -fSL --retry 3 -sS -o "$T/go.tgz" "https://go.dev/dl/go$GO_VERSION.linux-$ARCH.tar.gz"
  echo "$SUM  $T/go.tgz" | sha256sum -c -
  tar xzf "$T/go.tgz" -C "$T"
  mv "$T/go" "$GO_DIR"
  rm -rf "$T"
fi
"$GO_DIR/bin/go" version

step "Derleme"
# Built next to the running version, which is stopped only once this worked.
NEW="$APP.new"
rm -rf "$NEW"; mkdir -p "$NEW" "$APP"
tar cf - -C "$SRC" cmd configs/sambly.example.yaml docs internal locales web \
  go.mod go.sum web.go LICENSE THIRD_PARTY_NOTICES.md README.md \
  | tar xf - -C "$NEW" --no-same-owner --no-same-permissions
( cd "$NEW" && HOME=/root GOTOOLCHAIN=local "$GO_DIR/bin/go" build -buildvcs=false -o bin/sambly ./cmd/sambly )
ls -la "$NEW/bin/sambly"

step "Port $PORT"
systemctl stop sambly 2>/dev/null || true
if command -v ss >/dev/null && [ -n "$(ss -Hltn "sport = :$PORT")" ]; then
  ss -Hltnp "sport = :$PORT"
  if command -v docker >/dev/null; then
    echo "Bu portu kullanan Docker konteyneri:"
    docker ps --filter "publish=$PORT" --format '  {{.Names}}  ({{.Image}})  {{.Status}}' || true
  fi
  systemctl start sambly 2>/dev/null || true  # as it was before
  die "$PORT portu dolu. Baska port icin komutun sonuna ekle: install-wsl.sh 7263"
fi
echo "bos"

step "Dosyalar -> $APP"
# Replace code only; never touch data/ or the local configuration.
rm -rf "$APP"/{cmd,internal,locales,web,docs,frontend,bin}
cp -a "$NEW"/. "$APP"/
rm -rf "$NEW"
mkdir -p "$APP/data" /srv/samba
chmod 700 "$APP/data"

if [ ! -f "$CONF" ]; then
  # Localhost only: Windows still reaches it via http://localhost:7262.
  # /mnt is left out on purpose: in WSL it is the whole Windows disk.
  sed -e "s|listen: .*|listen: \"127.0.0.1:$PORT\"|" \
      -e "s|path: \"./data/sambly.db\"|path: \"$APP/data/sambly.db\"|" \
      -e 's|- "/mnt"|- "/srv/samba"|' "$APP/configs/sambly.example.yaml" > "$CONF"
fi
sed -i -E "s/^( *listen: \".*:)[0-9]+\"/\1$PORT\"/" "$CONF"
chmod 600 "$CONF"; grep -Ev '^ *(#|$)' "$CONF"

step "Servisler"
cat > /etc/systemd/system/sambly.service <<UNIT
[Unit]
Description=Sambly - Samba management
After=network.target smbd.service

[Service]
WorkingDirectory=$APP
ExecStart=$APP/bin/sambly --config $CONF
Restart=on-failure
RestartSec=3
# Sambly has to be root (accounts, smb.conf, shares anywhere on disk); this
# takes away what it never needs.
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
UNIT
systemctl daemon-reload
systemctl enable --now smbd nmbd || echo "UYARI: smbd/nmbd baslatilamadi: systemctl status smbd"
systemctl enable sambly
systemctl restart sambly

step "Kontrol"
OK=
for _ in $(seq 20); do
  if curl -fsS "http://127.0.0.1:$PORT/api/v1/setup/status" 2>/dev/null; then OK=1; echo; break; fi
  sleep 1
done
for s in smbd nmbd sambly; do echo "$s: $(systemctl is-active $s || true)"; done
[ -n "$OK" ] || { journalctl -u sambly -n 40 --no-pager || true; die "Sambly $PORT portunda yanit vermedi."; }
printf '\nTAMAM: http://localhost:%s\n' "$PORT"

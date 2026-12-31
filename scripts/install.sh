#!/usr/bin/env bash
# Sambly installer for Debian and Ubuntu (docs/INSTALL.md).
#
#   sudo bash install.sh               install, or a menu if it is installed
#   sudo bash install.sh update        newest release
#   sudo bash install.sh password      new administrator password
#   sudo bash install.sh uninstall
#
#   --file DIR    take the release from this directory instead of GitHub
#   --yes         no questions: default answers, random password
#   --lang CODE   en tr de es fr it nl pl pt-BR ru zh-CN ja (otherwise it asks)
#
# Samba's own configuration and shares are never changed.
#
# Copyright 2026 buadamlaz (https://github.com/buadamlaz), PolyForm Shield 1.0.0:
# https://github.com/buadamlaz/Sambly/blob/main/LICENSE
set -Eeuo pipefail
umask 022
# After a plain "su" the directories of smbd and useradd are missing.
PATH="$PATH:/usr/local/sbin:/usr/sbin:/sbin"

SOURCE="${SAMBLY_SOURCE:-https://github.com/buadamlaz/Sambly/releases}"
# The public half of the key releases are signed with (internal/update/release.pub).
PUBLIC_KEY='O2oECVtZ3v0bhXTbhqU6M7QrW9xviE+ql2fSvX77bJQ='

APP=/opt/sambly
BIN="$APP/bin/sambly"
CONF="$APP/configs/sambly.yaml"
DB="$APP/data/sambly.db"
UNIT=/etc/systemd/system/sambly.service
SHARES=/srv/samba

DEADLINE='' ACTION='' FROM='' YES='' TMP='' CODE=en HAD_SAMBA='' SMB_CONF='' SMB_RUNS='' STOPPED='' SPOKEN=''
# The order of the menu. The texts are at the end of this file.
CODES=(en tr de es fr it nl pl pt-BR ru zh-CN ja)
LANGUAGES=(English Türkçe Deutsch Español Français Italiano Nederlands Polski 'Português (Brasil)' Русский 简体中文 日本語)

# ---------- talking ----------
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  B=$'\e[1m' G=$'\e[32m' Y=$'\e[33m' R=$'\e[31m' T=$'\e[38;5;37m' N=$'\e[0m'
else
  B='' G='' Y='' R='' T='' N=''
fi
# The Linux console's font has no check mark.
if [ "${TERM:-}" = linux ]; then SPIN='| / - |' OK='*'; else SPIN='⠋ ⠙ ⠹ ⠸ ⠼ ⠴ ⠦ ⠧ ⠇ ⠏' OK='✓'; fi
WORKER='' OTHER_SCREEN=''
declare -A EN=() M=()
# t KEY [ARGUMENTS]: the text in the chosen language, English if it is missing.
# shellcheck disable=SC2059
t()    { local k="$1"; shift; printf -- "${M[$k]:-${EN[$k]:-$k}}" "$@"; }
say()  { printf '%s\n' "$(t "$@")"; }
step() { printf '\n%s==> %s%s\n' "$B" "$(t "$@")" "$N"; }
warn() { calm; printf '%s%s%s\n' "$Y" "$(t "$@")" "$N"; }
die()  { calm; printf '\n%s%s%s\n' "$R" "$(t "$@")" "$N" >&2; exit 1; }

# busy KEY [ARGUMENTS]: a turning sign with this text until tick, warn or die.
busy() {
  calm
  [ -n "$N" ] || return 0
  local text; text="$(t "$@")"
  printf '\e[?25l'
  # shellcheck disable=SC2086
  (
    exec 2>/dev/null
    while kill -0 $$; do
      for c in $SPIN; do printf '\r  %s%s%s %s\e[K' "$T" "$c" "$N" "$text"; sleep .08; done
    done
  ) &
  WORKER=$!
}
tick() { calm; printf '  %s%s%s %s\n' "$G" "$OK" "$N" "$(t "$@")"; }
# The terminal back in order: no turning sign, the cursor, the normal screen.
calm() {
  if [ -n "$WORKER" ]; then
    # A TERM right after the start can get lost, and wait would never end.
    kill -KILL "$WORKER" 2>/dev/null || true
    wait "$WORKER" 2>/dev/null || true
    WORKER=''
    printf '\r\e[K\e[?25h'
  fi
  if [ -n "$OTHER_SCREEN" ]; then OTHER_SCREEN=''; printf '\e[?1049l\e[?25h'; fi
}

set_language() { # set_language CODE
  local k v
  CODE="$1" M=() SPOKEN=1
  while IFS='=' read -r k v; do M[$k]="$v"; done < <("text_${CODE//-/_}")
}
known_language() { local c; for c in "${CODES[@]}"; do [ "$c" != "$1" ] || return 0; done; return 1; }

ask_language() {
  local i c=''
  [ -z "$YES" ] || return 0
  [ -z "$OTHER_SCREEN" ] || printf '\n  %sSambly%s\n' "$B$T" "$N" >&3
  printf '\n' >&3
  for i in "${!CODES[@]}"; do
    printf '  %2d) %s\n' "$((i + 1))" "${LANGUAGES[$i]}" >&3
  done
  while :; do
    ask c "Language [1]:" 1
    if [[ "$c" =~ ^[1-9][0-9]?$ ]] && [ "$c" -le ${#CODES[@]} ]; then set_language "${CODES[$((c - 1))]}"; return 0; fi
    if known_language "$c"; then set_language "$c"; return 0; fi
  done
}

# An installed copy is spoken to in the language it was installed in.
installed_language() {
  local c
  [ -f "$CONF" ] && [ ! -f "$HALF" ] && { [ -e "$BIN" ] || [ -e "$UNIT" ]; } || return 1
  c="$(sed -nE 's/^ *default_locale: *"?([A-Za-z-]+)"?.*$/\1/p' "$CONF" | head -1)"
  known_language "$c" || return 1
  set_language "$c"
}

# Answers come from the terminal even when the script itself comes through a
# pipe (curl ... | sudo bash).
ask() { # ask VARIABLE "Question" [default]
  local _a=''
  if [ -n "$YES" ]; then printf -v "$1" '%s' "${3:-}"; return 0; fi
  printf '%s%s%s ' "$B" "$2" "$N" >&3
  IFS= read -r _a <&3 || { printf '\n' >&3; die cancelled; }
  # Spaces around an answer are never meant.
  _a="${_a#"${_a%%[![:space:]]*}"}"; _a="${_a%"${_a##*[![:space:]]}"}"
  printf -v "$1" '%s' "${_a:-${3:-}}"
}
ask_secret() { # ask_secret VARIABLE "Question"
  local _a=''
  printf '%s%s%s ' "$B" "$2" "$N" >&3
  IFS= read -rs _a <&3 || { printf '\n' >&3; die cancelled; }
  printf '\n' >&3
  printf -v "$1" '%s' "$_a"
}
confirm() { # confirm KEY; there is no default, so Enter alone decides nothing
  local c=''
  while :; do
    ask c "$(t "$1") $(t yn)"
    [ -n "$c" ] || continue
    # y and n work in every language.
    case "$c" in [yY]) return 0 ;; [nN]) return 1 ;; esac
    if [[ "${M[yes]:-}" == *"$c"* ]]; then return 0; fi
    if [[ "${M[no]:-}" == *"$c"* ]]; then return 1; fi
  done
}

usage() {
  cat <<'EOT'
sudo bash install.sh [install | update | password | uninstall]
  --file DIR    take the release from this directory instead of GitHub
  --yes         no questions: default answers, random password
  --lang CODE   en tr de es fr it nl pl pt-BR ru zh-CN ja
EOT
}
cleanup() {
  calm
  # Cut off while updating: whichever version is in place goes on.
  if [ -n "$STOPPED" ]; then
    rm -f -- "$BIN.new"
    systemctl start sambly 2>/dev/null || true
  fi
  [ -z "$TMP" ] || rm -rf -- "$TMP"
  { stty echo <&3; } 2>/dev/null || true
}

is_wsl() { grep -qi microsoft /proc/version 2>/dev/null; }
# HALF is there while an installation runs: one that was cut off is not an
# installed copy, and is simply done again.
HALF="$APP/data/.installing"
installed() { [ -x "$BIN" ] && [ -f "$CONF" ] && [ -f "$UNIT" ] && [ ! -f "$HALF" ]; }
# Copies from before the first release can't tell their version.
version() { local v; v="$("$BIN" --version 2>/dev/null)" || v='sambly ?'; printf '%s\n' "${v#sambly }"; }
# A service of the same name that belongs to another copy must not be lost.
other_copy() { [ -f "$UNIT" ] && ! grep -q "^ExecStart=$BIN " "$UNIT"; }

# ---------- the release ----------
packages() {
  busy packages
  local missing=()
  HAD_SAMBA=''
  if command -v smbd >/dev/null; then HAD_SAMBA=1; else missing+=(samba); fi
  command -v ss >/dev/null || missing+=(iproute2)
  command -v curl >/dev/null || missing+=(curl ca-certificates)
  command -v openssl >/dev/null || missing+=(openssl)
  command -v smartctl >/dev/null || missing+=(smartmontools)   # disk health; the rest works without it
  if [ ${#missing[@]} -eq 0 ]; then tick packages_ok; return 0; fi
  command -v apt-get >/dev/null || die install_first "${missing[*]}"
  busy installing_pkgs "${missing[*]}"
  export DEBIAN_FRONTEND=noninteractive
  { apt-get update -q && apt-get install -y -q "${missing[@]}"; } >"$TMP/apt.log" 2>&1 </dev/null || {
    calm
    tail -15 "$TMP/apt.log" >&2
    die pkgs_failed
  }
  command -v smbd >/dev/null || die pkgs_failed
  tick packages_ok
}

# What was here before is only looked at, never changed. Leaves the path of
# smb.conf in SMB_CONF.
look_at_samba() {
  local k v exists='' shares=0 dc='' problem='' info
  info="$("$TMP/sambly" samba)" || return 0
  while IFS='=' read -r k v; do
    case "$k" in
      conf) SMB_CONF="$v" ;; exists) exists="$v" ;; shares) shares="$v" ;; runs) SMB_RUNS="$v" ;; dc) dc="$v" ;;
      error) problem="${problem:-$v}" ;;
    esac
  done <<<"$info"
  [ "$dc" != true ] || die is_dc
  # Another program's SMB, say a container's: starting ours would split the
  # clients between the two.
  if [ -n "$HAD_SAMBA" ] && [ "$SMB_RUNS" != true ]; then port_free 445 || die smb_taken; fi
  if [ "$exists" != true ]; then
    warn conf_absent "$SMB_CONF"
  elif [ -n "$problem" ]; then
    warn conf_errors "$SMB_CONF" "$problem"
  elif [ -n "$HAD_SAMBA" ]; then
    tick samba_kept "$SMB_CONF" "$shares"
  fi
}

# Sambly manages Samba, so Samba has to run, also after a restart. One that
# its owner has switched off stays off: starting it would open its shares.
samba_on() {
  # Also one started by hand: starting the service would end both.
  if [ "$SMB_RUNS" = true ] || systemctl is-active --quiet smbd; then return 0; fi
  if [ -n "$HAD_SAMBA" ] && ! systemctl is-enabled --quiet smbd 2>/dev/null; then
    warn samba_left
    return 0
  fi
  busy samba_starting
  if systemctl enable --now smbd >/dev/null 2>&1 && systemctl is-active --quiet smbd; then
    tick samba_ok
  else
    warn smbd_off
  fi
}

get() { # get PATH FILE
  if [ -n "$FROM" ]; then
    [ -r "$FROM/${1##*/}" ] || die file_missing "${1##*/}" "$FROM"
    cp -- "$FROM/${1##*/}" "$2" || die wrong # cp says why: a full disk
  else
    local -a limit=(--retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60)
    if [ -n "$DEADLINE" ]; then
      [ "$SECONDS" -lt "$DEADLINE" ] || die download_failed "$SOURCE$1"
      limit=(--max-time $((DEADLINE - SECONDS)))
    fi
    curl -fsL "${limit[@]}" -o "$2" "$SOURCE$1" ||
      die download_failed "$SOURCE$1"
  fi
}

cpu() {
  case "$(uname -m)" in
    x86_64) ARCH=linux-amd64 ;;
    aarch64) ARCH=linux-arm64 ;;
    *) die no_cpu "$(uname -m)" ;;
  esac
}

# The description of the newest release, its signature checked; the version is
# left in VERSION.
fetch_manifest() {
  get /latest/download/release.json "$TMP/release.json"
  get /latest/download/release.json.sig "$TMP/release.sig"

  # An Ed25519 public key in the form OpenSSL reads.
  { printf '\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00'; printf '%s' "$PUBLIC_KEY" | base64 -d; } >"$TMP/key.der"
  base64 -d <"$TMP/release.sig" >"$TMP/release.sig.bin" 2>/dev/null || true
  [[ "$(openssl pkeyutl -help 2>&1)" == *rawin* ]] ||
    die old_openssl
  openssl pkeyutl -verify -pubin -keyform DER -inkey "$TMP/key.der" -rawin -in "$TMP/release.json" -sigfile "$TMP/release.sig.bin" >/dev/null 2>&1 ||
    die bad_signature

  # Only signed text gets this far.
  VERSION="$(sed -nE 's/^  "version": "([0-9]+\.[0-9]+\.[0-9]+)",?$/\1/p' "$TMP/release.json")"
  [ -n "$VERSION" ] || die bad_manifest
}

# Leaves the verified program in $TMP/sambly.
fetch_release() {
  busy downloading
  local sum size name
  fetch_manifest
  local part; part="$(sed -n "/^    \"$ARCH\": {/,/^    }/p" "$TMP/release.json")"
  name="$(sed -nE 's/^ *"name": "([a-z0-9][a-z0-9.-]*)",?$/\1/p' <<<"$part")"
  sum="$(sed -nE 's/^ *"sha256": "([0-9a-f]{64})",?$/\1/p' <<<"$part")"
  size="$(sed -nE 's/^ *"size": ([0-9]+),?$/\1/p' <<<"$part")"
  [ -n "$name" ] && [ -n "$sum" ] && [ -n "$size" ] ||
    die bad_manifest
  get "/download/v$VERSION/$name" "$TMP/sambly"
  if [ "$(stat -c %s "$TMP/sambly")" != "$size" ] || ! printf '%s  %s\n' "$sum" "$TMP/sambly" | sha256sum -c --status; then
    die damaged
  fi
  chmod 755 "$TMP/sambly"
  [ "$("$TMP/sambly" --version)" = "sambly $VERSION" ] || die wont_run
  tick verified "$VERSION"
}

# Prints the newest version, or fails; at most 5 seconds. Runs in a subshell,
# where die only ends the check.
newest_version() {
  WORKER=''
  DEADLINE=$((SECONDS + 5))
  fetch_manifest >/dev/null 2>&1
  printf '%s' "$VERSION"
}
# newer A B: is B newer than A? A copy without a version is older than any.
newer() {
  [ "$1" != "$2" ] || return 1
  [[ "$1" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || return 0
  [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$2" ]
}
label() { if [ "$1" = '?' ]; then t old_copy; else printf 'v%s' "$1"; fi; }

# ---------- the service ----------
write_unit() {
  cat >"$UNIT" <<EOF
[Unit]
Description=Sambly - Samba management
After=network.target smbd.service

[Service]
WorkingDirectory=$APP
ExecStart=$BIN --config $CONF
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
EOF
  systemctl daemon-reload
}

conf_port() { sed -nE 's/^ *listen: *"?[^"]*:([0-9]+)"?.*$/\1/p' "$CONF" | head -1; }

answers() { # does Sambly answer within 30 seconds?
  local _
  for _ in $(seq 30); do
    curl -fsS --noproxy '*' --max-time 3 -o /dev/null "http://127.0.0.1:$1/api/v1/setup/status" 2>/dev/null && return 0
    sleep 1
  done
  return 1
}

show_log() { calm; journalctl -u sambly -n 15 --no-pager 2>/dev/null >&2 || true; }

line() { # line LABEL VALUE; the values below each other in every script
  if [ -n "$N" ]; then printf '  %s\e[19G%s\n' "${1:+$1:}" "$2"; else printf '  %s %s\n' "${1:+$1:}" "$2"; fi
}
addresses() {
  local ip port="$1" shown=''
  if is_wsl; then line "$(t l_address)" "http://localhost:$port"; return 0; fi
  for ip in $(hostname -I 2>/dev/null); do
    case "$ip" in *:*|172.1[7-9].*|172.2[0-9].*|172.3[01].*) continue ;; esac   # IPv6 and Docker's networks
    line "$([ -n "$shown" ] || t l_address)" "http://$ip:$port"; shown=1
  done
  [ -n "$shown" ] || line "$(t l_address)" "http://localhost:$port"
}

# ---------- questions ----------
# Asked before the packages are there, so without ss: state 0A is listening.
port_free() {
  local hex; printf -v hex '%04X' "$1"
  # shellcheck disable=SC2143
  [ -z "$(cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | grep -E "^ *[0-9]+: [0-9A-F]+:$hex [0-9A-F:]+ 0A ")" ]
}

# question KEY: the heading of the next question, with its number.
question() {
  ASKED=$((ASKED + 1))
  [ -n "$YES" ] || printf '\n%s%s/%s  %s%s\n' "$B$T" "$ASKED" "$QUESTIONS" "$(t "$1")" "$N"
}

ask_port() {
  local def=7262
  while ! port_free "$def"; do def=$((def + 1)); done
  while :; do
    ask PORT "$(t port "$def")" "$def"
    if ! [[ "$PORT" =~ ^[1-9][0-9]{0,4}$ ]] || [ "$PORT" -gt 65535 ]; then
      warn port_range
    elif ! port_free "$PORT"; then
      warn port_used "$PORT"
    else
      return 0
    fi
  done
}

# Fills DIRS.
ask_dirs() {
  local choice='' text='' d ok
  local -a def=(/home /mnt "$SHARES")
  # Under WSL /mnt is the whole Windows disk.
  if is_wsl; then def=(/home "$SHARES"); fi
  if [ -n "$YES" ]; then DIRS=("${def[@]}"); return 0; fi
  say dirs_note
  while :; do
    printf '\n  1) %s  (%s)\n  2) %s  (%s)\n  3) %s  (/, %s)\n' "$(t opt_default)" "${def[*]}" \
      "$(t opt_custom)" "$(t custom_note)" "$(t opt_all)" "$(t all_note)"
    ask choice "$(t choice 1)" 1
    case "$choice" in
      1) DIRS=("${def[@]}"); return 0 ;;
      2)
        ask text "$(t dirs_ask)"
        DIRS=() ok=1
        local -a parts=()
        IFS=, read -ra parts <<<"$text"
        for d in "${parts[@]}"; do
          d="${d#"${d%%[![:space:]]*}"}"; d="${d%"${d##*[![:space:]]}"}"
          [ -n "$d" ] || continue
          case "$d" in
            /*) ;;
            *) warn dir_abs "$d"; ok=''; break ;;
          esac
          case "$d" in *[\"\\]*|*[[:cntrl:]]*) warn dir_name "$d"; ok=''; break ;; esac
          d="$(realpath -ms -- "$d")"
          if [ "$d" = / ]; then
            if confirm_all; then DIRS=(/); return 0; fi
            ok=''; break
          fi
          [ -d "$d" ] || [ "$d" = "$SHARES" ] || { warn dir_none "$d"; ok=''; break; }
          in_dirs "$d" || DIRS+=("$d")
        done
        [ -n "$ok" ] || continue
        [ ${#DIRS[@]} -gt 0 ] || continue
        in_dirs "$SHARES" || DIRS+=("$SHARES")
        return 0 ;;
      3) if confirm_all; then DIRS=(/); return 0; fi ;;
    esac
  done
}
in_dirs() { local x; for x in ${DIRS[@]+"${DIRS[@]}"}; do [ "$x" != "$1" ] || return 0; done; return 1; }

confirm_all() {
  printf '\n'
  warn all_warn
  confirm continue
}

# Fills PASSWORD; empty means a random one.
ask_password() {
  local again=''
  PASSWORD=''
  [ -z "$YES" ] || return 0
  while :; do
    ask_secret PASSWORD "$(t pw)"
    [ -n "$PASSWORD" ] || return 0
    # The program decides in the end; this saves asking again later.
    if ! strong "$PASSWORD"; then warn pw_weak; continue; fi
    ask_secret again "$(t pw_again)"
    [ "$PASSWORD" != "$again" ] || return 0
    warn pw_differ
  done
}
strong() {
  local LC_ALL=C
  case "$1" in *[!\ -~]*) return 0 ;; esac   # letters outside a-z: up to the program
  [ ${#1} -ge 8 ] && [[ "$1" == *[A-Z]* && "$1" == *[a-z]* && "$1" == *[!A-Za-z0-9]* ]]
}

# Creates the administrator $1, or gives them a new password: PASSWORD.
set_admin() {
  local rc
  while :; do
    rc=0
    SHOWN="$(printf '%s\n' "$PASSWORD" | "$BIN" --config "$CONF" admin set "$1" 2>"$TMP/admin.err")" || rc=$?
    case "$rc" in
      0) return 0 ;;
      4) warn pw_weak; ask_password ;;
      *) calm; cat "$TMP/admin.err" >&2; die admin_failed ;;
    esac
  done
}

ask_admin_name() {
  local LC_ALL=C   # or a-z would include the letters of some languages
  while :; do
    ask ADMIN "$(t name admin)" admin
    if [[ "$ADMIN" =~ ^[A-Za-z0-9._-]{3,64}$ ]]; then return 0; fi
    warn name_rule
  done
}

show_password() {
  [ -n "$SHOWN" ] || return 0
  line "$(t l_password)" "$B$SHOWN$N"
  warn write_down
}

# ---------- actions ----------
do_install() {
  local d fresh=''
  cpu
  # A Samba in a container or one built by hand: a second one would collide.
  if ! command -v smbd >/dev/null; then
    ! grep -qiE '^[[:space:]]*server[[:space:]]*role[[:space:]]*=[[:space:]]*(active|dc|domain controller)' /etc/samba/smb.conf 2>/dev/null || die is_dc
    { port_free 445 && [ ! -x /usr/local/samba/sbin/smbd ]; } || die smb_taken
  fi
  # All questions first, then all the work.
  local again=''
  if [ -f "$HALF" ]; then
    again=1
    systemctl stop sambly 2>/dev/null || true
  fi
  ADMIN='' PASSWORD='' SHOWN='' ASKED=0 QUESTIONS=0
  if [ ! -f "$CONF" ]; then fresh=1 QUESTIONS=2; fi
  if [ ! -f "$DB" ] || [ -n "$again" ]; then QUESTIONS=$((QUESTIONS + 1)); fi
  if [ -z "$YES" ]; then
    printf '\n%s%s%s\n' "$B" "$(t hello)" "$N"
    [ -z "$fresh" ] || say hello_note
  fi
  if [ -f "$DB" ] && [ -z "$again" ]; then warn old_data "$APP/data"; fi
  if [ -n "$fresh" ]; then
    question web
    ask_port
    question dirs
    ask_dirs
  else
    PORT="$(conf_port)"
    say kept "$CONF ($PORT)"
    port_free "$PORT" || die port_used "$PORT"
  fi
  if [ ! -f "$DB" ] || [ -n "$again" ]; then
    question admin
    [ -n "$YES" ] || say admin_note
    # The name may be set already by the attempt that was cut off.
    [ -f "$DB" ] || ask_admin_name
    ask_password
  fi

  if [ -n "$YES" ] || [ "$ASKED" = 0 ]; then printf '\n'; else printf '\n%s%s%s\n\n' "$B" "$(t sit_back)" "$N"; fi
  packages
  fetch_release
  look_at_samba
  samba_on

  busy installing
  install -d -m 755 "$APP" "$APP/bin" "$APP/configs"
  [ -d "$SHARES" ] || install -d -m 755 "$SHARES"
  install -d -m 700 "$APP/data"
  : >"$HALF"
  install -m 755 "$TMP/sambly" "$BIN.new"
  mv -f "$BIN.new" "$BIN"
  if [ -n "$fresh" ]; then
    {
      printf '# Sambly. Every setting: https://github.com/buadamlaz/Sambly/blob/main/docs/CONFIGURATION.md\n'
      printf '# After a change: systemctl restart sambly\n\n'
      printf 'server:\n  # All networks. Never open this port to the internet.\n  listen: "0.0.0.0:%s"\n\n' "$PORT"
      printf 'database:\n  path: "%s"\n\n' "$DB"
      printf 'filesystem:\n  # The only folders the file browser and new shares can reach.\n  allowed_dirs:\n'
      for d in "${DIRS[@]}"; do printf '    - "%s"\n' "$d"; done
      printf '\ni18n:\n  default_locale: "%s"\n' "$CODE"
    } >"$TMP/conf"
    install -m 600 "$TMP/conf" "$CONF"
  elif [ -n "$SPOKEN" ]; then
    # Kept from an earlier installation, perhaps one in another language.
    sed -i -E "s/^( *default_locale:).*/\\1 \"$CODE\"/" "$CONF"
  fi
  # Refuses a configuration it can't use before the service exists.
  "$BIN" --config "$CONF" --check "$TMP/trial.db" || die conf_refused "$CONF"

  # Before the page can be reached, so that nobody else can claim it.
  local known; known="$("$BIN" --config "$CONF" admin list | head -1)"
  if [ -n "$known" ]; then
    ADMIN="$known"
    # The password of the attempt that was cut off may never have been shown.
    [ -z "$again" ] || set_admin "$ADMIN"
  else
    if [ -z "$ADMIN" ]; then calm; step admin; ask_admin_name; [ -n "$PASSWORD" ] || ask_password; fi
    set_admin "$ADMIN"
  fi
  tick installed_ok

  busy starting
  write_unit
  systemctl enable sambly >/dev/null 2>&1
  systemctl restart sambly
  answers "$PORT" || { show_log; die no_answer "$PORT"; }
  rm -f -- "$HALF"
  tick started

  printf '\n%s%s%s\n\n' "$G$B" "$(t ready)" "$N"
  addresses "$PORT"
  line "$(t admin)" "$ADMIN"
  show_password
  printf '\n'
  warn no_internet "$PORT"
  if command -v ufw >/dev/null && [[ "$(ufw status 2>/dev/null)" == *"Status: active"* ]]; then
    say firewall "ufw allow from 192.168.0.0/16 to any port $PORT proto tcp"
  fi
  [ -z "$HAD_SAMBA" ] || update_samba
}

do_update() {
  installed || die not_installed
  local old port
  cpu
  printf '\n'
  packages
  fetch_release
  old="$(version)"
  port="$(conf_port)"
  # One that doesn't answer is put in place again.
  if [ "$old" = "$VERSION" ] && systemctl is-active --quiet sambly && answers "$port"; then
    tick same_version "$VERSION"
    update_samba
    return 0
  fi
  [ "$old" = "$VERSION" ] || newer "$old" "$VERSION" || die newer_here "$old" "$VERSION"

  busy updating "$(label "$old")" "$(label "$VERSION")"
  local keep="$APP/data/before-install" f need
  # Two programs and two copies of the database, before anything is stopped.
  need=$(($(stat -c %s "$TMP/sambly") * 2 + $({ cat "$DB" "$DB-wal" 2>/dev/null || true; } | wc -c) * 2 + 20000000))
  [ "$(df --output=avail -B1 "$APP/data" | tail -1)" -gt "$need" ] || die no_space "$APP"
  STOPPED=1
  systemctl stop sambly 2>/dev/null || true
  # The database consists of up to three files; stopped, they belong together.
  rm -rf -- "$keep"
  install -d -m 700 "$keep"
  for f in "$DB" "$DB-wal" "$DB-shm"; do [ ! -f "$f" ] || cp -p -- "$f" "$keep/"; done
  cp -p -- "$BIN" "$keep/sambly"
  cp -p -- "$UNIT" "$keep/sambly.service" 2>/dev/null || true
  cp -R -- "$keep" "$TMP/trial"
  if ! timeout 60 "$TMP/sambly" --config "$CONF" --check "$TMP/trial/sambly.db"; then
    STOPPED=''
    systemctl start sambly || true
    die trial_failed
  fi
  install -m 755 "$TMP/sambly" "$BIN.new"
  mv -f "$BIN.new" "$BIN"
  write_unit
  systemctl enable sambly >/dev/null 2>&1 || true
  systemctl restart sambly || true
  STOPPED=''
  if answers "$port"; then
    tick running "$VERSION"
    update_samba
    return 0
  fi
  show_log
  warn going_back "$(label "$old")"
  systemctl stop sambly 2>/dev/null || true
  rm -f -- "$DB-wal" "$DB-shm"
  for f in "$keep"/sambly.db*; do [ ! -f "$f" ] || cp -p -- "$f" "$APP/data/"; done
  cp -p -- "$keep/sambly" "$BIN.new"
  mv -f "$BIN.new" "$BIN"
  [ ! -f "$keep/sambly.service" ] || cp -p -- "$keep/sambly.service" "$UNIT"
  systemctl daemon-reload
  systemctl restart sambly || true
  answers "$port" || die both_fail "$keep"
  die update_failed "$(label "$old")"
}

# Offers the newer Samba of this system's own packages, if there is one. It is
# asked for because smbd restarts, and with --yes only mentioned.
update_samba() {
  local list old new ran=''
  command -v apt-get >/dev/null || return 0
  [ "$(dpkg-query -W -f '${db:Status-Status}' samba 2>/dev/null)" = installed ] || return 0
  printf '\n'
  busy samba_looking
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  apt-get update -q >"$TMP/apt.log" 2>&1 </dev/null || { warn samba_not_looked; return 0; }
  list="$(LC_ALL=C apt-get -s install --only-upgrade samba 2>/dev/null)" || list=''
  old="$(dpkg-query -W -f '${Version}' samba)" old="${old#*:}"
  new="$(sed -nE 's/^Inst samba \[[^]]*\] \(([^ ]+) .*/\1/p' <<<"$list" | head -1)" new="${new#*:}"
  if [ -z "$new" ]; then tick samba_newest "$old"; return 0; fi
  # Not if something else would have to go for it.
  if grep -q '^Remv ' <<<"$list"; then warn samba_there "$old" "$new"; return 0; fi
  warn samba_there "$old" "$new"
  [ -z "$YES" ] || return 0
  confirm samba_update_ask || return 0
  ! systemctl is-active --quiet smbd || ran=1
  busy samba_updating
  # A changed smb.conf stays as it is.
  if ! apt-get install --only-upgrade -y -q -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold samba >"$TMP/apt.log" 2>&1 </dev/null; then
    calm
    tail -15 "$TMP/apt.log" >&2
    warn samba_not_updated
  fi
  if [ -n "$ran" ] && ! systemctl is-active --quiet smbd; then systemctl start smbd 2>/dev/null || warn smbd_off; fi
  new="$(dpkg-query -W -f '${Version}' samba)" new="${new#*:}"
  [ "$new" = "$old" ] || tick samba_updated "$new"
}

do_samba() { update_samba; }

do_password() {
  installed || die not_installed
  local name
  name="$("$BIN" --config "$CONF" admin list | head -1)"
  [ -n "$name" ] || { ask_admin_name; name="$ADMIN"; }
  step new_pw "$name"
  ask_password
  set_admin "$name"
  printf '\n%s%s%s\n' "$G$B" "$(t pw_set)" "$N"
  show_password
}

# Can the samba package go too? Leaves smb.conf in SMB_CONF and what still needs
# Samba in NEEDED. One that didn't come as a package is never offered.
samba_removable() {
  local k v dc='' list
  NEEDED=''
  [ "$(dpkg-query -W -f '${db:Status-Status}' samba 2>/dev/null)" = installed ] || return 1
  while IFS='=' read -r k v; do
    case "$k" in conf) SMB_CONF="$v" ;; dc) dc="$v" ;; esac
  done < <("$BIN" samba 2>/dev/null || true)
  [ -n "$SMB_CONF" ] || return 1
  # Logging in to this server may depend on these.
  if [ "$dc" = true ]; then NEEDED='Active Directory'; return 1; fi
  if systemctl is-active --quiet winbind; then NEEDED=winbind; return 1; fi
  list="$(LC_ALL=C apt-get -s remove samba 2>/dev/null)" || return 1
  NEEDED="$(sed -nE 's/^Remv ([^ ]+).*/\1/p' <<<"$list" | grep -v '^samba' | paste -sd' ' || true)"
  [ -z "$NEEDED" ]
}

# Not "purge": that deletes all of /var/lib/samba and /etc/samba, including
# folders somebody keeps there.
remove_samba() {
  local users run pid f old=/var/backups/sambly
  users="$(testparm -s --parameter-name='private dir' "$SMB_CONF" 2>/dev/null || true)"
  run="$(testparm -s --parameter-name='pid directory' "$SMB_CONF" 2>/dev/null || true)"
  busy samba_removing
  DEBIAN_FRONTEND=noninteractive apt-get remove -y -q samba >"$TMP/apt.log" 2>&1 </dev/null || {
    calm
    tail -15 "$TMP/apt.log" >&2
    warn samba_failed
    return 0
  }
  # The package doesn't always stop them, and never those started by hand.
  for f in smbd nmbd; do
    systemctl stop "$f" 2>/dev/null || true
    pid="$(tr -dc 0-9 2>/dev/null <"${run:-/run/samba}/$f.pid" || true)"
    if [ -n "$pid" ] && [ "$(cat "/proc/$pid/comm" 2>/dev/null)" = "$f" ]; then kill "$pid" || true; fi
  done
  install -d -m 700 "$old"
  for f in "$SMB_CONF" "$SMB_CONF.before-sambly"; do
    [ -f "$f" ] || continue
    cp --backup=numbered -- "$f" "$old/" && rm -f -- "$f"
  done
  [ -z "$users" ] || rm -f -- "$users/passdb.tdb"
  # The package that owns this file may stay for smbclient; it expects one.
  if [ "$SMB_CONF" = /etc/samba/smb.conf ] && [ -f /usr/share/samba/smb.conf ]; then
    install -m 644 /usr/share/samba/smb.conf "$SMB_CONF"
  fi
  tick samba_gone
  say kept "$old/${SMB_CONF##*/}"
}

do_uninstall() {
  [ -e "$UNIT" ] || [ -e "$BIN" ] || die not_installed
  local wipe='' samba='' NEEDED=''
  step removing
  if [ -z "$YES" ]; then
    confirm remove_ask || die unchanged
    if [ -d "$APP/data" ] && confirm wipe_ask; then wipe=1; fi
    if samba_removable; then
      if confirm samba_ask; then samba=1; fi
    elif [ -n "$NEEDED" ]; then
      say samba_needed "$NEEDED"
    fi
  fi
  printf '\n'
  systemctl disable --now sambly >/dev/null 2>&1 || true
  if [ -n "$samba" ]; then remove_samba; else say stays; fi
  rm -f -- "$UNIT"
  systemctl daemon-reload
  if [ -n "$wipe" ]; then
    rm -rf -- "${APP:?}"
  else
    rm -rf -- "${APP:?}/bin"
    say kept "$APP/data, $CONF"
  fi
  printf '\n%s%s%s\n' "$G$B" "$(t removed)" "$N"
}

# What to do with an installed copy; sets ACTION.
menu() {
  local old new='' state=unknown def i c
  local -a actions=(password uninstall '') texts=(m_password m_uninstall m_nothing)
  old="$(version)"
  printf '\n'
  busy checking
  if new="$(newest_version)"; then
    if newer "$old" "$new"; then state=newer; else state=current; fi
  fi
  calm
  if [ "$state" != current ]; then actions=(update "${actions[@]}"); else actions=(samba "${actions[@]}"); fi
  def=${#actions[@]}
  printf '%s' "$(t installed "$B$(label "$old")$N")"
  case "$state" in
    current)
      printf '  %s%s %s%s\n\n' "$G" "$OK" "$(t up_to_date)" "$N"
      printf '  1) %s\n' "$(t m_samba)" ;;
    newer)
      printf '\n%s\n\n' "$(t new_there "$G${B}v$new$N")"
      printf '  1) %s  (%s → v%s)\n' "$(t m_update)" "$(label "$old")" "$new"
      def=1 ;;
    unknown)
      printf '\n'
      warn not_checked
      printf '\n  1) %s\n' "$(t try_update)" ;;
  esac
  local first=$((${#actions[@]} - ${#texts[@]} + 1))
  for i in "${!texts[@]}"; do printf '  %s) %s\n' "$((first + i))" "$(t "${texts[$i]}")"; done
  while :; do
    ask c "$(t choice "$def")" "$def"
    [[ "$c" =~ ^[1-9]$ ]] && [ "$c" -le ${#actions[@]} ] || continue
    ACTION="${actions[$((c - 1))]}"
    [ -n "$ACTION" ] || exit 0
    return 0
  done
}

# The logo from the top of smb.conf (internal/samba/conf_header.txt), with the
# slogan where the real logo has it: against the tail of the y.
banner() {
  local cols; cols="$(tput cols 2>/dev/null || echo 80)"
  printf '\n'
  if [ "$cols" -ge 68 ]; then
    { cat <<'LOGO'
    █████████                            █████     ████
   ███░░░░░███                          ░░███     ░░███
  ░███    ░░░   ██████   █████████████   ░███████  ░███  █████ ████
  ░░█████████  ░░░░░███ ░░███░░███░░███  ░███░░███ ░███ ░░███ ░███
   ░░░░░░░░███  ███████  ░███ ░███ ░███  ░███ ░███ ░███  ░███ ░███
   ███    ░███ ███░░███  ░███ ░███ ░███  ░███ ░███ ░███  ░███ ░███
  ░░█████████ ░░████████ █████░███ █████ ████████  █████ ░░███████
   ░░░░░░░░░   ░░░░░░░░ ░░░░░ ░░░ ░░░░░ ░░░░░░░░  ░░░░░   ░░░░░███
                                                          ███ ░███
                                    Samba, made simple   ░░██████
                   https://github.com/buadamlaz/Sambly    ░░░░░░
LOGO
    } | if [ -n "$N" ]; then
      # The shading darker than the letters, the text in the terminal's own
      # colour.
      LC_ALL=C sed -e 's/\(░\)\{1,\}/\x1b[2m&\x1b[22m/g' -e 's/^/\x1b[38;5;37m/' -e 's/$/\x1b[0m/' \
        -e 's/Samba, made simple/\x1b[39;1m&\x1b[22;38;5;37m/' -e 's#https:[^ ]*#\x1b[39m&\x1b[38;5;37m#'
    else cat; fi
  else
    printf '  %sSambly%s\n  Samba, made simple\n  https://github.com/buadamlaz/Sambly\n' "$B" "$N"
  fi
}

# ---------- the show ----------
# Only for a first installation on a terminal that can show it. Any key skips
# it. It runs on the terminal's other screen, so nothing the user had there
# is lost.
can_show() {
  [ -z "$YES" ] && [ -n "$N" ] && [ -t 1 ] && [ -t 3 ] && [ "${TERM:-dumb}" != dumb ] || return 1
  if [ -n "$ACTION" ] && [ "$ACTION" != install ]; then return 1; fi
  ! installed && ! other_copy || return 1
  [ "$(tput cols 2>/dev/null || echo 0)" -ge 72 ] && [ "$(tput lines 2>/dev/null || echo 0)" -ge 18 ]
}

SKIP=''
nap() { # nap SECONDS, or until a key
  [ -z "$SKIP" ] || return 0
  if IFS= read -rsn1 -t "$1" <&3; then
    SKIP=1
    while IFS= read -rsn1 -t .01 <&3; do :; done   # the rest of an arrow key
  fi
  return 0
}

show() {
  local -a rows
  local i c top text='Samba, made simple'
  mapfile -t rows < <(banner | sed 1d)
  top=$((($(tput lines) - ${#rows[@]}) / 2))
  OTHER_SCREEN=1
  printf '\e[?1049h\e[?25l\e[2J'
  nap .3
  # The logo from left to right. A row is written whole and cut at the edge,
  # which needs no counting of characters.
  for ((c = 5; c <= 70; c += 2)); do
    [ -z "$SKIP" ] || break
    printf '\e[?2026h'
    for i in "${!rows[@]}"; do
      # The last two rows hold the slogan and the address, left of the y's tail.
      if [ "$i" -ge 9 ] && [ "$c" -le 56 ]; then continue; fi
      printf '\e[%d;1H%s\e[%dG\e[K' $((top + i)) "${rows[$i]}" "$c"
      [ "$i" -lt 9 ] || printf '\e[%d;1H\e[56X' $((top + i))
    done
    printf '\e[?2026l'
    nap .02
  done
  for ((i = 1; i <= ${#text}; i++)); do
    [ -z "$SKIP" ] || break
    printf '\e[%d;37H%s%s%s' $((top + 9)) "$B" "${text:0:i}" "$N"
    nap .035
  done
  nap .2
  [ -n "$SKIP" ] || printf '\e[%d;20Hhttps://github.com/buadamlaz/Sambly' $((top + 10))
  nap 1.3
  for ((c = 2; c <= 70; c += 4)); do
    [ -z "$SKIP" ] || break
    for i in "${!rows[@]}"; do printf '\e[%d;1H\e[%dX' $((top + i)) "$c"; done
    nap .012
  done
  printf '\e[2J\e[H\e[?25h'
}

# The normal screen again, empty; what was on it can still be scrolled to.
fresh_screen() {
  calm
  local i; for ((i = $(tput lines); i > 0; i--)); do printf '\n'; done
  printf '\e[H'
}

# ---------- texts ----------
# KEY=text; %s is filled in, \n starts a new line. Every language has the same
# keys in the same order.
text_en() { cat <<'EOT'
wrong=Something went wrong.
cancelled=Cancelled.
yn=[y/n]
yes=
no=
need_dir=--file needs a directory.
need_lang=--lang needs one of: %s
bad_option=Unknown option: %s
not_root=Run it as root: sudo bash install.sh
no_tty=There is no terminal to ask questions on. Use --yes for the default answers.
no_systemd=Sambly needs systemd, and it isn't running here.
other_service=There is already a Sambly service that runs from another place (%s). Remove or move that one first.
hello=Welcome!
hello_note=Three short questions, then sit back. Sambly does the rest.
sit_back=That's all. Sit back.
packages=Required packages
packages_ok=Required packages are there
install_first=Please install these first: %s
installing_pkgs=Installing: %s
pkgs_failed=The packages could not be installed.
samba_starting=Starting Samba
samba_ok=Samba is running
smbd_off=Samba (smbd) does not start. Sambly works, shares do not yet. See: systemctl status smbd
samba_kept=Existing Samba kept as it is: %s, shares: %s
samba_left=Samba is installed but switched off, and stays off.
conf_absent=%s, the file Samba reads, does not exist. Sambly creates it with your first change.
conf_errors=Samba does not accept %s, so shares may not work: %s\nNothing in it was changed.
is_dc=This server is an Active Directory domain controller. Sambly is for standalone file servers. Nothing was installed.
smb_taken=Another Samba is already here, for example in a Docker container or built by hand.\nSambly manages only the Samba that comes with the system. Nothing was installed.
no_space=There is not enough free space on the disk of %s. Nothing was changed.
file_missing=%s is missing in %s.
download_failed=Could not download %s
downloading=Downloading Sambly
no_cpu=There is no release for this processor (%s).
old_openssl=OpenSSL 3 is needed to check the signature (Debian 12, Ubuntu 22.04 or newer).
bad_signature=The release is not signed with Sambly's key. Nothing was installed.
bad_manifest=The release description can't be read.
damaged=The download is damaged. Nothing was installed.
wont_run=The program doesn't run here.
verified=Sambly v%s, signature checked.
web=Web page
port=Port [%s]:
port_range=A port is a number from 1 to 65535.
port_used=Port %s is in use by another program.
dirs=Which folders may Sambly open?
dirs_note=The file browser and new shares reach only these.
opt_default=Default
opt_all=All
opt_custom=Custom
all_note=the whole disk, full access
custom_note=you name the folders
choice=Choice [%s]:
dirs_ask=Folders, separated by commas:
dir_abs=%s: write the full path, starting with /.
dir_name=%s: such a name can't be used here.
dir_none=%s: there is no such folder.
all_warn=Sambly runs as root. With this choice every system file can be read, changed\nand deleted from the web page. Whoever gets in owns this server.\nNever open this port to the internet. The risk is yours.
continue=Continue?
pw=Password (Enter = make a random one):
pw_again=Password again:
pw_differ=The two passwords differ.
pw_weak=At least 8 characters, with an upper case letter, a lower case letter and a special character.
admin_failed=The administrator could not be saved.
name=Username [%s]:
name_rule=A username without spaces: 3 to 64 letters (a-z), digits, dots, hyphens or underscores.
l_password=Password
write_down=Write it down now, it is not shown again.
old_data=Data from an earlier installation is in %s and will be used again.
kept=Kept: %s
installing=Installing
installed_ok=Installed
conf_refused=Sambly does not accept its settings (%s).
admin=Administrator
admin_note=You sign in to the web page with this account. It is not a Samba account.
starting=Starting
started=Running
ready=Sambly is ready.
no_answer=Sambly doesn't answer on port %s.
running=Sambly v%s is running.
l_address=Address
no_internet=Don't open port %s to the internet. For access from outside use Tailscale or another VPN.
firewall=The firewall (ufw) is on. To allow your network: %s
not_installed=Sambly is not installed.
same_version=v%s is already installed.
newer_here=v%s is installed, which is newer than v%s.
updating=Updating: %s -> %s
trial_failed=The new version does not run on this server. Nothing was changed.
going_back=The new version doesn't answer; going back to %s.
both_fail=The old version doesn't answer either. Its data is safe in %s.
update_failed=The update failed; %s is running again.
new_pw=New password for %s
pw_set=The password is set. All open sessions were ended.
removing=Removing Sambly
stays=Samba, your shares, their files, smb.conf and the Samba users stay as they are.
remove_ask=Remove Sambly?
unchanged=Nothing was changed.
wipe_ask=Delete its data too (administrator, settings, audit log)? This can't be undone.
samba_ask=Remove Samba too? Your shares and the Samba users are deleted with it; the files in the folders stay.
samba_needed=Samba stays, because this needs it: %s
samba_removing=Removing Samba
samba_gone=Samba, the shares and the Samba users have been removed
samba_failed=Samba could not be removed; it stays as it is.
samba_looking=Looking for a newer Samba
samba_not_looked=Could not look for a newer Samba; the package sources don't answer.
samba_newest=Samba is up to date: %s
samba_there=There is a newer Samba: %s → %s
samba_update_ask=Install it now? smbd restarts, and connected users are cut off for a moment.
samba_updating=Updating Samba
samba_not_updated=Samba could not be updated.
samba_updated=Samba updated: %s
m_samba=Update Samba
removed=Sambly has been removed.
installed=Sambly is installed: %s
checking=Checking for a new version
up_to_date=up to date
new_there=New version: %s
not_checked=Could not check for a new version.
try_update=Try to update anyway
old_copy=old version
m_update=Update
m_password=New administrator password
m_uninstall=Uninstall
m_nothing=Nothing
already=Sambly is already installed. To update it: install.sh update
EOT
}
text_tr() { cat <<'EOT'
wrong=Bir şeyler ters gitti.
cancelled=İptal edildi.
yn=[e/h]
yes=eE
no=hH
need_dir=--file bir klasör ister.
need_lang=--lang şunlardan birini ister: %s
bad_option=Bilinmeyen seçenek: %s
not_root=root olarak çalıştır: sudo bash install.sh
no_tty=Soru soracak bir terminal yok. Varsayılan cevaplar için --yes kullan.
no_systemd=Sambly için systemd gerekli, burada çalışmıyor.
other_service=Başka yerden çalışan bir Sambly servisi zaten var (%s). Önce onu kaldır veya taşı.
hello=Hoş geldin!
hello_note=Üç kısa soru, sonra arkana yaslan. Gerisini Sambly halleder.
sit_back=Bu kadar. Arkana yaslan.
packages=Gerekli paketler
packages_ok=Gerekli paketler hazır
install_first=Önce şunları kur: %s
installing_pkgs=Kuruluyor: %s
pkgs_failed=Paketler kurulamadı.
samba_starting=Samba başlatılıyor
samba_ok=Samba çalışıyor
smbd_off=Samba (smbd) başlamıyor. Sambly çalışır ama paylaşımlar henüz açılmaz. Bak: systemctl status smbd
samba_kept=Mevcut Samba olduğu gibi korundu: %s, paylaşım sayısı: %s
samba_left=Samba kurulu ama kapalı, kapalı kalıyor.
conf_absent=Samba'nın okuduğu dosya yok: %s. Sambly ilk değişikliğinde oluşturur.
conf_errors=Samba %s dosyasını kabul etmiyor, paylaşımlar çalışmayabilir: %s\nDosyada hiçbir şey değiştirilmedi.
is_dc=Bu sunucu bir Active Directory etki alanı denetleyicisi. Sambly tek başına çalışan dosya sunucuları içindir. Hiçbir şey kurulmadı.
smb_taken=Burada zaten başka bir Samba var, örneğin bir Docker konteynerinde ya da elle derlenmiş.\nSambly yalnızca sistemin kendi Samba'sını yönetir. Hiçbir şey kurulmadı.
no_space=%s diskinde yeterli boş yer yok. Hiçbir şey değiştirilmedi.
file_missing=%s bulunamadı: %s
download_failed=İndirilemedi: %s
downloading=Sambly indiriliyor
no_cpu=Bu işlemci için sürüm yok (%s).
old_openssl=İmzayı doğrulamak için OpenSSL 3 gerekli (Debian 12, Ubuntu 22.04 veya yenisi).
bad_signature=Sürüm, Sambly anahtarıyla imzalanmamış. Hiçbir şey kurulmadı.
bad_manifest=Sürüm bilgisi okunamadı.
damaged=İndirilen dosya bozuk. Hiçbir şey kurulmadı.
wont_run=Program burada çalışmıyor.
verified=Sambly v%s, imzası doğrulandı.
web=Web sayfası
port=Port [%s]:
port_range=Port 1 ile 65535 arasında bir sayıdır.
port_used=%s portunu başka bir program kullanıyor.
dirs=Sambly hangi klasörleri açabilsin?
dirs_note=Dosya tarayıcısı ve yeni paylaşımlar yalnızca bunlara erişir.
opt_default=Varsayılan
opt_all=Tümü
opt_custom=Özel
all_note=bütün disk, tam erişim
custom_note=klasörleri sen yazarsın
choice=Seçim [%s]:
dirs_ask=Klasörler, virgülle ayır:
dir_abs=%s: / ile başlayan tam yolu yaz.
dir_name=%s: böyle bir ad burada kullanılamaz.
dir_none=%s: böyle bir klasör yok.
all_warn=Sambly root olarak çalışır. Bu seçimle bütün sistem dosyaları web sayfasından\nokunabilir, değiştirilebilir ve silinebilir. Sayfaya giren, sunucunun sahibi olur.\nBu portu asla internete açma. Risk sana aittir.
continue=Devam etmek istiyor musun?
pw=Parola (boş Enter = rastgele oluştur):
pw_again=Parola (tekrar):
pw_differ=İki parola aynı değil.
pw_weak=En az 8 karakter olmalı; büyük harf, küçük harf ve özel karakter içermeli.
admin_failed=Yönetici kaydedilemedi.
name=Kullanıcı adı [%s]:
name_rule=Kullanıcı adı boşluksuz olmalı: 3-64 karakter, yalnızca harf (a-z), rakam, nokta, tire veya alt çizgi.
l_password=Parola
write_down=Şimdi bir yere yaz, bir daha gösterilmez.
old_data=%s içinde önceki kurulumdan veri var, yeniden kullanılacak.
kept=Korundu: %s
installing=Kuruluyor
installed_ok=Kuruldu
conf_refused=Sambly ayarlarını kabul etmiyor (%s).
admin=Yönetici
admin_note=Web sayfasına bu hesapla girersin. Samba hesabı değildir.
starting=Başlatılıyor
started=Çalışıyor
ready=Sambly hazır.
no_answer=Sambly %s portunda yanıt vermiyor.
running=Sambly v%s çalışıyor.
l_address=Adres
no_internet=%s portunu internete açma. Dışarıdan erişim için Tailscale veya başka bir VPN kullan.
firewall=Güvenlik duvarı (ufw) açık. Ağına izin vermek için: %s
not_installed=Sambly kurulu değil.
same_version=v%s zaten kurulu.
newer_here=Kurulu olan v%s, v%s sürümünden daha yeni.
updating=Güncelleniyor: %s -> %s
trial_failed=Yeni sürüm bu sunucuda çalışmıyor. Hiçbir şey değişmedi.
going_back=Yeni sürüm yanıt vermiyor, geri dönülüyor: %s
both_fail=Eski sürüm de yanıt vermiyor. Verileri %s içinde güvende.
update_failed=Güncelleme başarısız oldu, %s yeniden çalışıyor.
new_pw=%s için yeni parola
pw_set=Parola değişti. Açık oturumların hepsi kapatıldı.
removing=Sambly kaldırılıyor
stays=Samba, paylaşımların, içindeki dosyalar, smb.conf ve Samba kullanıcıları olduğu gibi kalır.
remove_ask=Sambly kaldırılsın mı?
unchanged=Hiçbir şey değişmedi.
wipe_ask=Verileri de silinsin mi (yönetici, ayarlar, denetim günlüğü)? Geri alınamaz.
samba_ask=Samba da kaldırılsın mı? Paylaşımların ve Samba kullanıcıları da silinir, klasörlerdeki dosyalar kalır.
samba_needed=Samba kalıyor, çünkü buna gerekli: %s
samba_removing=Samba kaldırılıyor
samba_gone=Samba, paylaşımlar ve Samba kullanıcıları kaldırıldı
samba_failed=Samba kaldırılamadı, olduğu gibi kalıyor.
samba_looking=Samba güncellemesi aranıyor
samba_not_looked=Samba güncellemesi aranamadı, paket kaynakları yanıt vermiyor.
samba_newest=Samba güncel: %s
samba_there=Samba için güncelleme var: %s → %s
samba_update_ask=Şimdi kurulsun mu? smbd yeniden başlar, bağlı kullanıcıların bağlantısı kısa süre kopar.
samba_updating=Samba güncelleniyor
samba_not_updated=Samba güncellenemedi.
samba_updated=Samba güncellendi: %s
m_samba=Samba'yı güncelle
removed=Sambly kaldırıldı.
installed=Sambly kurulu: %s
checking=Yeni sürüm denetleniyor
up_to_date=güncel
new_there=Yeni sürüm var: %s
not_checked=Yeni sürüm denetlenemedi.
try_update=Güncellemeyi yine de dene
old_copy=eski sürüm
m_update=Güncelle
m_password=Yönetici parolasını değiştir
m_uninstall=Kaldır
m_nothing=Vazgeç
already=Sambly zaten kurulu. Güncellemek için: install.sh update
EOT
}
text_de() { cat <<'EOT'
wrong=Etwas ist schiefgegangen.
cancelled=Abgebrochen.
yn=[j/n]
yes=jJ
no=
need_dir=--file braucht ein Verzeichnis.
need_lang=--lang braucht einen dieser Werte: %s
bad_option=Unbekannte Option: %s
not_root=Als root ausführen: sudo bash install.sh
no_tty=Es gibt kein Terminal für Fragen. Mit --yes gelten die Standardantworten.
no_systemd=Sambly benötigt systemd, das hier nicht läuft.
other_service=Es gibt bereits einen Sambly-Dienst an einem anderen Ort (%s). Bitte zuerst entfernen oder verschieben.
hello=Willkommen!
hello_note=Drei kurze Fragen, dann zurücklehnen. Den Rest erledigt Sambly.
sit_back=Das war alles. Jetzt zurücklehnen.
packages=Benötigte Pakete
packages_ok=Benötigte Pakete sind da
install_first=Bitte zuerst installieren: %s
installing_pkgs=Wird installiert: %s
pkgs_failed=Die Pakete konnten nicht installiert werden.
samba_starting=Samba wird gestartet
samba_ok=Samba läuft
smbd_off=Samba (smbd) startet nicht. Sambly funktioniert, Freigaben noch nicht. Siehe: systemctl status smbd
samba_kept=Vorhandenes Samba bleibt, wie es ist: %s, Freigaben: %s
samba_left=Samba ist installiert, aber abgeschaltet, und bleibt aus.
conf_absent=%s, die Datei, die Samba liest, gibt es nicht. Sambly legt sie bei deiner ersten Änderung an.
conf_errors=Samba akzeptiert %s nicht, Freigaben funktionieren vielleicht nicht: %s\nDarin wurde nichts geändert.
is_dc=Dieser Server ist ein Active-Directory-Domänencontroller. Sambly ist für eigenständige Dateiserver. Es wurde nichts installiert.
smb_taken=Hier gibt es schon ein anderes Samba, zum Beispiel in einem Docker-Container oder selbst kompiliert.\nSambly verwaltet nur das Samba des Systems. Es wurde nichts installiert.
no_space=Auf dem Datenträger von %s ist nicht genug Platz. Es wurde nichts geändert.
file_missing=%s fehlt in %s.
download_failed=Download fehlgeschlagen: %s
downloading=Sambly wird heruntergeladen
no_cpu=Für diesen Prozessor gibt es keine Version (%s).
old_openssl=Zum Prüfen der Signatur wird OpenSSL 3 benötigt (Debian 12, Ubuntu 22.04 oder neuer).
bad_signature=Die Version ist nicht mit dem Schlüssel von Sambly signiert. Es wurde nichts installiert.
bad_manifest=Die Versionsangaben sind nicht lesbar.
damaged=Der Download ist beschädigt. Es wurde nichts installiert.
wont_run=Das Programm läuft hier nicht.
verified=Sambly v%s, Signatur geprüft.
web=Weboberfläche
port=Port [%s]:
port_range=Ein Port ist eine Zahl von 1 bis 65535.
port_used=Port %s wird von einem anderen Programm benutzt.
dirs=Welche Ordner darf Sambly öffnen?
dirs_note=Dateibrowser und neue Freigaben erreichen nur diese.
opt_default=Standard
opt_all=Alles
opt_custom=Eigene
all_note=die ganze Festplatte, voller Zugriff
custom_note=Ordner selbst angeben
choice=Auswahl [%s]:
dirs_ask=Ordner, durch Kommas getrennt:
dir_abs=%s: bitte den vollständigen Pfad angeben, beginnend mit /.
dir_name=%s: dieser Name kann hier nicht verwendet werden.
dir_none=%s: diesen Ordner gibt es nicht.
all_warn=Sambly läuft als root. Mit dieser Auswahl kann jede Systemdatei über die\nWeboberfläche gelesen, geändert und gelöscht werden. Wer hineinkommt, beherrscht\ndiesen Server. Diesen Port niemals zum Internet öffnen. Das Risiko liegt bei dir.
continue=Fortfahren?
pw=Passwort (Enter = zufälliges erzeugen):
pw_again=Passwort wiederholen:
pw_differ=Die beiden Passwörter sind verschieden.
pw_weak=Mindestens 8 Zeichen, mit Großbuchstabe, Kleinbuchstabe und Sonderzeichen.
admin_failed=Der Administrator konnte nicht gespeichert werden.
name=Benutzername [%s]:
name_rule=Ein Benutzername ohne Leerzeichen: 3 bis 64 Buchstaben (a-z), Ziffern, Punkte, Binde- oder Unterstriche.
l_password=Passwort
write_down=Jetzt notieren, es wird nicht noch einmal angezeigt.
old_data=In %s liegen Daten einer früheren Installation; sie werden weiterverwendet.
kept=Beibehalten: %s
installing=Installation
installed_ok=Installiert
conf_refused=Sambly akzeptiert seine Einstellungen nicht (%s).
admin=Administrator
admin_note=Mit diesem Konto meldest du dich an der Weboberfläche an. Es ist kein Samba-Konto.
starting=Start
started=Läuft
ready=Sambly ist bereit.
no_answer=Sambly antwortet nicht auf Port %s.
running=Sambly v%s läuft.
l_address=Adresse
no_internet=Port %s nicht zum Internet öffnen. Für Zugriff von außen Tailscale oder ein anderes VPN verwenden.
firewall=Die Firewall (ufw) ist aktiv. So erlaubst du dein Netzwerk: %s
not_installed=Sambly ist nicht installiert.
same_version=v%s ist bereits installiert.
newer_here=Installiert ist v%s, das ist neuer als v%s.
updating=Aktualisierung: %s -> %s
trial_failed=Die neue Version läuft auf diesem Server nicht. Es wurde nichts geändert.
going_back=Die neue Version antwortet nicht; zurück zu %s.
both_fail=Auch die alte Version antwortet nicht. Ihre Daten liegen sicher in %s.
update_failed=Die Aktualisierung ist fehlgeschlagen; %s läuft wieder.
new_pw=Neues Passwort für %s
pw_set=Das Passwort ist gesetzt. Alle offenen Sitzungen wurden beendet.
removing=Sambly wird entfernt
stays=Samba, deine Freigaben, deren Dateien, smb.conf und die Samba-Benutzer bleiben unverändert.
remove_ask=Sambly entfernen?
unchanged=Es wurde nichts geändert.
wipe_ask=Auch die Daten löschen (Administrator, Einstellungen, Audit-Protokoll)? Das lässt sich nicht rückgängig machen.
samba_ask=Auch Samba entfernen? Deine Freigaben und die Samba-Benutzer werden mitgelöscht, die Dateien in den Ordnern bleiben.
samba_needed=Samba bleibt, weil es hierfür gebraucht wird: %s
samba_removing=Samba wird entfernt
samba_gone=Samba, die Freigaben und die Samba-Benutzer wurden entfernt
samba_failed=Samba konnte nicht entfernt werden und bleibt, wie es ist.
samba_looking=Suche nach einem neueren Samba
samba_not_looked=Nach einem neueren Samba konnte nicht gesucht werden; die Paketquellen antworten nicht.
samba_newest=Samba ist aktuell: %s
samba_there=Es gibt ein neueres Samba: %s → %s
samba_update_ask=Jetzt installieren? smbd startet neu, verbundene Benutzer werden kurz getrennt.
samba_updating=Samba wird aktualisiert
samba_not_updated=Samba konnte nicht aktualisiert werden.
samba_updated=Samba aktualisiert: %s
m_samba=Samba aktualisieren
removed=Sambly wurde entfernt.
installed=Sambly ist installiert: %s
checking=Suche nach einer neuen Version
up_to_date=aktuell
new_there=Neue Version: %s
not_checked=Die Suche nach einer neuen Version ist fehlgeschlagen.
try_update=Trotzdem aktualisieren
old_copy=alte Version
m_update=Aktualisieren
m_password=Neues Administrator-Passwort
m_uninstall=Entfernen
m_nothing=Nichts tun
already=Sambly ist bereits installiert. Zum Aktualisieren: install.sh update
EOT
}
text_es() { cat <<'EOT'
wrong=Algo ha salido mal.
cancelled=Cancelado.
yn=[s/n]
yes=sS
no=
need_dir=--file necesita una carpeta.
need_lang=--lang necesita uno de estos valores: %s
bad_option=Opción desconocida: %s
not_root=Ejecútalo como root: sudo bash install.sh
no_tty=No hay terminal para hacer preguntas. Usa --yes para las respuestas predeterminadas.
no_systemd=Sambly necesita systemd, que no está en marcha aquí.
other_service=Ya hay un servicio Sambly que se ejecuta desde otro lugar (%s). Elimínalo o muévelo primero.
hello=¡Te damos la bienvenida!
hello_note=Tres preguntas cortas y luego relájate. Sambly hace el resto.
sit_back=Eso es todo. Relájate.
packages=Paquetes necesarios
packages_ok=Los paquetes necesarios están listos
install_first=Instala primero: %s
installing_pkgs=Instalando: %s
pkgs_failed=No se pudieron instalar los paquetes.
samba_starting=Iniciando Samba
samba_ok=Samba está en marcha
smbd_off=Samba (smbd) no arranca. Sambly funciona, los recursos compartidos todavía no. Consulta: systemctl status smbd
samba_kept=El Samba existente se queda como está: %s, recursos compartidos: %s
samba_left=Samba está instalado pero desactivado, y sigue así.
conf_absent=No existe %s, el archivo que lee Samba. Sambly lo crea con tu primer cambio.
conf_errors=Samba no acepta %s, puede que los recursos compartidos no funcionen: %s\nNo se cambió nada en él.
is_dc=Este servidor es un controlador de dominio de Active Directory. Sambly es para servidores de archivos independientes. No se instaló nada.
smb_taken=Aquí ya hay otro Samba, por ejemplo en un contenedor de Docker o compilado a mano.\nSambly solo administra el Samba del sistema. No se instaló nada.
no_space=No hay suficiente espacio libre en el disco de %s. No se cambió nada.
file_missing=Falta %s en %s.
download_failed=No se pudo descargar %s
downloading=Descargando Sambly
no_cpu=No hay versión para este procesador (%s).
old_openssl=Se necesita OpenSSL 3 para comprobar la firma (Debian 12, Ubuntu 22.04 o posterior).
bad_signature=La versión no está firmada con la clave de Sambly. No se ha instalado nada.
bad_manifest=No se puede leer la descripción de la versión.
damaged=La descarga está dañada. No se ha instalado nada.
wont_run=El programa no funciona aquí.
verified=Sambly v%s, firma comprobada.
web=Página web
port=Puerto [%s]:
port_range=Un puerto es un número de 1 a 65535.
port_used=Otro programa está usando el puerto %s.
dirs=¿Qué carpetas puede abrir Sambly?
dirs_note=El explorador de archivos y los recursos compartidos nuevos solo llegan a estas.
opt_default=Predeterminado
opt_all=Todo
opt_custom=Personalizado
all_note=todo el disco, acceso total
custom_note=tú indicas las carpetas
choice=Opción [%s]:
dirs_ask=Carpetas, separadas por comas:
dir_abs=%s: escribe la ruta completa, empezando por /.
dir_name=%s: ese nombre no se puede usar aquí.
dir_none=%s: esa carpeta no existe.
all_warn=Sambly se ejecuta como root. Con esta opción, todos los archivos del sistema se\npueden leer, modificar y borrar desde la página web. Quien entre controla este\nservidor. No abras nunca este puerto a Internet. El riesgo es tuyo.
continue=¿Continuar?
pw=Contraseña (Intro = crear una al azar):
pw_again=Repite la contraseña:
pw_differ=Las dos contraseñas son distintas.
pw_weak=Al menos 8 caracteres, con una mayúscula, una minúscula y un carácter especial.
admin_failed=No se pudo guardar el administrador.
name=Nombre de usuario [%s]:
name_rule=Un nombre de usuario sin espacios: de 3 a 64 letras (a-z), cifras, puntos, guiones o guiones bajos.
l_password=Contraseña
write_down=Anótala ahora, no se volverá a mostrar.
old_data=En %s hay datos de una instalación anterior y se volverán a usar.
kept=Se conserva: %s
installing=Instalando
installed_ok=Instalado
conf_refused=Sambly no acepta sus ajustes (%s).
admin=Administrador
admin_note=Con esta cuenta entras en la página web. No es una cuenta de Samba.
starting=Iniciando
started=En marcha
ready=Sambly está listo.
no_answer=Sambly no responde en el puerto %s.
running=Sambly v%s está en marcha.
l_address=Dirección
no_internet=No abras el puerto %s a Internet. Para acceder desde fuera usa Tailscale u otra VPN.
firewall=El cortafuegos (ufw) está activo. Para permitir tu red: %s
not_installed=Sambly no está instalado.
same_version=La v%s ya está instalada.
newer_here=La v%s instalada es más reciente que la v%s.
updating=Actualizando: %s -> %s
trial_failed=La versión nueva no funciona en este servidor. No se ha cambiado nada.
going_back=La versión nueva no responde; volviendo a %s.
both_fail=La versión anterior tampoco responde. Sus datos están a salvo en %s.
update_failed=La actualización ha fallado; %s vuelve a estar en marcha.
new_pw=Nueva contraseña para %s
pw_set=Contraseña guardada. Se han cerrado todas las sesiones abiertas.
removing=Eliminando Sambly
stays=Samba, tus recursos compartidos, sus archivos, smb.conf y los usuarios de Samba se quedan como están.
remove_ask=¿Eliminar Sambly?
unchanged=No se ha cambiado nada.
wipe_ask=¿Borrar también sus datos (administrador, ajustes, registro de auditoría)? No se puede deshacer.
samba_ask=¿Eliminar también Samba? Se borran tus recursos compartidos y los usuarios de Samba; los archivos de las carpetas se quedan.
samba_needed=Samba se queda, porque lo necesita: %s
samba_removing=Eliminando Samba
samba_gone=Se han eliminado Samba, los recursos compartidos y los usuarios de Samba
samba_failed=No se pudo eliminar Samba; se queda como está.
samba_looking=Buscando un Samba más reciente
samba_not_looked=No se pudo buscar un Samba más reciente; los repositorios no responden.
samba_newest=Samba está actualizado: %s
samba_there=Hay un Samba más reciente: %s → %s
samba_update_ask=¿Instalarlo ahora? smbd se reinicia y los usuarios conectados se desconectan un momento.
samba_updating=Actualizando Samba
samba_not_updated=No se pudo actualizar Samba.
samba_updated=Samba actualizado: %s
m_samba=Actualizar Samba
removed=Sambly se ha eliminado.
installed=Sambly está instalado: %s
checking=Buscando una versión nueva
up_to_date=actualizado
new_there=Versión nueva: %s
not_checked=No se pudo comprobar si hay una versión nueva.
try_update=Intentar actualizar de todos modos
old_copy=versión antigua
m_update=Actualizar
m_password=Nueva contraseña de administrador
m_uninstall=Eliminar
m_nothing=Nada
already=Sambly ya está instalado. Para actualizarlo: install.sh update
EOT
}
text_fr() { cat <<'EOT'
wrong=Une erreur s'est produite.
cancelled=Annulé.
yn=[o/n]
yes=oO
no=
need_dir=--file attend un dossier.
need_lang=--lang attend l'une de ces valeurs : %s
bad_option=Option inconnue : %s
not_root=À lancer en root : sudo bash install.sh
no_tty=Aucun terminal pour poser les questions. Utilisez --yes pour les réponses par défaut.
no_systemd=Sambly a besoin de systemd, qui ne fonctionne pas ici.
other_service=Un service Sambly existe déjà à un autre emplacement (%s). Supprimez-le ou déplacez-le d'abord.
hello=Bienvenue !
hello_note=Trois petites questions, puis détendez-vous. Sambly fait le reste.
sit_back=C'est tout. Détendez-vous.
packages=Paquets nécessaires
packages_ok=Les paquets nécessaires sont là
install_first=Installez d'abord : %s
installing_pkgs=Installation : %s
pkgs_failed=Les paquets n'ont pas pu être installés.
samba_starting=Démarrage de Samba
samba_ok=Samba fonctionne
smbd_off=Samba (smbd) ne démarre pas. Sambly fonctionne, pas encore les partages. Voir : systemctl status smbd
samba_kept=Le Samba existant reste tel quel : %s, partages : %s
samba_left=Samba est installé mais désactivé, et le reste.
conf_absent=%s, le fichier que lit Samba, n'existe pas. Sambly le crée à votre première modification.
conf_errors=Samba n'accepte pas %s, les partages peuvent ne pas fonctionner : %s\nRien n'y a été modifié.
is_dc=Ce serveur est un contrôleur de domaine Active Directory. Sambly est destiné aux serveurs de fichiers autonomes. Rien n'a été installé.
smb_taken=Un autre Samba est déjà présent, par exemple dans un conteneur Docker ou compilé à la main.\nSambly ne gère que le Samba du système. Rien n'a été installé.
no_space=Il n'y a pas assez d'espace libre sur le disque de %s. Rien n'a été modifié.
file_missing=%s est absent de %s.
download_failed=Téléchargement impossible : %s
downloading=Téléchargement de Sambly
no_cpu=Aucune version pour ce processeur (%s).
old_openssl=OpenSSL 3 est nécessaire pour vérifier la signature (Debian 12, Ubuntu 22.04 ou plus récent).
bad_signature=La version n'est pas signée avec la clé de Sambly. Rien n'a été installé.
bad_manifest=La description de la version est illisible.
damaged=Le fichier téléchargé est endommagé. Rien n'a été installé.
wont_run=Le programme ne fonctionne pas ici.
verified=Sambly v%s, signature vérifiée.
web=Page web
port=Port [%s] :
port_range=Un port est un nombre de 1 à 65535.
port_used=Le port %s est utilisé par un autre programme.
dirs=Quels dossiers Sambly peut-il ouvrir ?
dirs_note=L'explorateur de fichiers et les nouveaux partages n'accèdent qu'à ceux-ci.
opt_default=Par défaut
opt_all=Tout
opt_custom=Personnalisé
all_note=tout le disque, accès complet
custom_note=vous indiquez les dossiers
choice=Choix [%s] :
dirs_ask=Dossiers, séparés par des virgules :
dir_abs=%s : indiquez le chemin complet, commençant par /.
dir_name=%s : ce nom ne peut pas être utilisé ici.
dir_none=%s : ce dossier n'existe pas.
all_warn=Sambly s'exécute en root. Avec ce choix, tous les fichiers du système peuvent être\nlus, modifiés et supprimés depuis la page web. Qui y entre contrôle ce serveur.\nN'ouvrez jamais ce port à Internet. Le risque est le vôtre.
continue=Continuer ?
pw=Mot de passe (Entrée = en créer un au hasard) :
pw_again=Mot de passe, encore une fois :
pw_differ=Les deux mots de passe sont différents.
pw_weak=Au moins 8 caractères, avec une majuscule, une minuscule et un caractère spécial.
admin_failed=L'administrateur n'a pas pu être enregistré.
name=Nom d'utilisateur [%s] :
name_rule=Un nom d'utilisateur sans espaces : 3 à 64 lettres (a-z), chiffres, points, tirets ou tirets bas.
l_password=Mot de passe
write_down=Notez-le maintenant, il ne sera plus affiché.
old_data=Des données d'une installation précédente se trouvent dans %s et seront réutilisées.
kept=Conservé : %s
installing=Installation
installed_ok=Installé
conf_refused=Sambly refuse ses réglages (%s).
admin=Administrateur
admin_note=Ce compte sert à se connecter à la page web. Ce n'est pas un compte Samba.
starting=Démarrage
started=En marche
ready=Sambly est prêt.
no_answer=Sambly ne répond pas sur le port %s.
running=Sambly v%s fonctionne.
l_address=Adresse
no_internet=N'ouvrez pas le port %s à Internet. Pour un accès extérieur, utilisez Tailscale ou un autre VPN.
firewall=Le pare-feu (ufw) est actif. Pour autoriser votre réseau : %s
not_installed=Sambly n'est pas installé.
same_version=La v%s est déjà installée.
newer_here=La v%s installée est plus récente que la v%s.
updating=Mise à jour : %s -> %s
trial_failed=La nouvelle version ne fonctionne pas sur ce serveur. Rien n'a été modifié.
going_back=La nouvelle version ne répond pas ; retour à %s.
both_fail=L'ancienne version ne répond pas non plus. Ses données sont en sécurité dans %s.
update_failed=La mise à jour a échoué ; %s fonctionne de nouveau.
new_pw=Nouveau mot de passe pour %s
pw_set=Le mot de passe est enregistré. Toutes les sessions ouvertes ont été fermées.
removing=Suppression de Sambly
stays=Samba, vos partages, leurs fichiers, smb.conf et les utilisateurs Samba restent tels quels.
remove_ask=Supprimer Sambly ?
unchanged=Rien n'a été modifié.
wipe_ask=Supprimer aussi ses données (administrateur, réglages, journal d'audit) ? C'est irréversible.
samba_ask=Supprimer aussi Samba ? Vos partages et les utilisateurs Samba sont supprimés avec lui ; les fichiers des dossiers restent.
samba_needed=Samba reste en place, car ceci en a besoin : %s
samba_removing=Suppression de Samba
samba_gone=Samba, les partages et les utilisateurs Samba ont été supprimés
samba_failed=Samba n'a pas pu être supprimé ; il reste tel quel.
samba_looking=Recherche d'un Samba plus récent
samba_not_looked=Impossible de chercher un Samba plus récent ; les dépôts ne répondent pas.
samba_newest=Samba est à jour : %s
samba_there=Un Samba plus récent existe : %s → %s
samba_update_ask=L'installer maintenant ? smbd redémarre et les utilisateurs connectés sont coupés un instant.
samba_updating=Mise à jour de Samba
samba_not_updated=Samba n'a pas pu être mis à jour.
samba_updated=Samba mis à jour : %s
m_samba=Mettre à jour Samba
removed=Sambly a été supprimé.
installed=Sambly est installé : %s
checking=Recherche d'une nouvelle version
up_to_date=à jour
new_there=Nouvelle version : %s
not_checked=Impossible de rechercher une nouvelle version.
try_update=Essayer quand même de mettre à jour
old_copy=ancienne version
m_update=Mettre à jour
m_password=Nouveau mot de passe administrateur
m_uninstall=Supprimer
m_nothing=Ne rien faire
already=Sambly est déjà installé. Pour le mettre à jour : install.sh update
EOT
}
text_it() { cat <<'EOT'
wrong=Qualcosa è andato storto.
cancelled=Annullato.
yn=[s/n]
yes=sS
no=
need_dir=--file richiede una cartella.
need_lang=--lang richiede uno di questi valori: %s
bad_option=Opzione sconosciuta: %s
not_root=Eseguilo come root: sudo bash install.sh
no_tty=Non c'è un terminale per fare domande. Usa --yes per le risposte predefinite.
no_systemd=Sambly richiede systemd, che qui non è in esecuzione.
other_service=Esiste già un servizio Sambly avviato da un'altra posizione (%s). Prima rimuovilo o spostalo.
hello=Ti diamo il benvenuto!
hello_note=Tre brevi domande, poi rilassati. Al resto pensa Sambly.
sit_back=È tutto. Rilassati.
packages=Pacchetti necessari
packages_ok=I pacchetti necessari ci sono
install_first=Installa prima: %s
installing_pkgs=Installazione: %s
pkgs_failed=Impossibile installare i pacchetti.
samba_starting=Avvio di Samba
samba_ok=Samba è in esecuzione
smbd_off=Samba (smbd) non si avvia. Sambly funziona, le condivisioni non ancora. Vedi: systemctl status smbd
samba_kept=Il Samba esistente resta com'è: %s, condivisioni: %s
samba_left=Samba è installato ma disattivato, e resta così.
conf_absent=%s, il file che Samba legge, non esiste. Sambly lo crea con la tua prima modifica.
conf_errors=Samba non accetta %s, le condivisioni potrebbero non funzionare: %s\nNon è stato modificato nulla.
is_dc=Questo server è un controller di dominio Active Directory. Sambly è per file server autonomi. Non è stato installato nulla.
smb_taken=Qui c'è già un altro Samba, per esempio in un container Docker o compilato a mano.\nSambly gestisce solo il Samba del sistema. Non è stato installato nulla.
no_space=Non c'è abbastanza spazio libero sul disco di %s. Non è stato modificato nulla.
file_missing=%s non è presente in %s.
download_failed=Impossibile scaricare %s
downloading=Download di Sambly
no_cpu=Non c'è una versione per questo processore (%s).
old_openssl=Per verificare la firma serve OpenSSL 3 (Debian 12, Ubuntu 22.04 o successivi).
bad_signature=La versione non è firmata con la chiave di Sambly. Non è stato installato nulla.
bad_manifest=La descrizione della versione non è leggibile.
damaged=Il file scaricato è danneggiato. Non è stato installato nulla.
wont_run=Il programma non funziona qui.
verified=Sambly v%s, firma verificata.
web=Pagina web
port=Porta [%s]:
port_range=Una porta è un numero da 1 a 65535.
port_used=La porta %s è usata da un altro programma.
dirs=Quali cartelle può aprire Sambly?
dirs_note=Il browser dei file e le nuove condivisioni raggiungono solo queste.
opt_default=Predefinito
opt_all=Tutto
opt_custom=Personalizzato
all_note=l'intero disco, accesso completo
custom_note=indichi tu le cartelle
choice=Scelta [%s]:
dirs_ask=Cartelle, separate da virgole:
dir_abs=%s: scrivi il percorso completo, che inizia con /.
dir_name=%s: questo nome non può essere usato qui.
dir_none=%s: questa cartella non esiste.
all_warn=Sambly viene eseguito come root. Con questa scelta tutti i file di sistema possono\nessere letti, modificati ed eliminati dalla pagina web. Chi entra controlla questo\nserver. Non aprire mai questa porta a Internet. Il rischio è tuo.
continue=Continuare?
pw=Password (Invio = creane una casuale):
pw_again=Ripeti la password:
pw_differ=Le due password sono diverse.
pw_weak=Almeno 8 caratteri, con una maiuscola, una minuscola e un carattere speciale.
admin_failed=Impossibile salvare l'amministratore.
name=Nome utente [%s]:
name_rule=Un nome utente senza spazi: da 3 a 64 lettere (a-z), cifre, punti, trattini o trattini bassi.
l_password=Password
write_down=Annotala ora, non verrà più mostrata.
old_data=In %s ci sono dati di un'installazione precedente e verranno riutilizzati.
kept=Mantenuto: %s
installing=Installazione
installed_ok=Installato
conf_refused=Sambly non accetta le sue impostazioni (%s).
admin=Amministratore
admin_note=Con questo account accedi alla pagina web. Non è un account Samba.
starting=Avvio
started=In esecuzione
ready=Sambly è pronto.
no_answer=Sambly non risponde sulla porta %s.
running=Sambly v%s è in esecuzione.
l_address=Indirizzo
no_internet=Non aprire la porta %s a Internet. Per l'accesso dall'esterno usa Tailscale o un'altra VPN.
firewall=Il firewall (ufw) è attivo. Per consentire la tua rete: %s
not_installed=Sambly non è installato.
same_version=La v%s è già installata.
newer_here=La v%s installata è più recente della v%s.
updating=Aggiornamento: %s -> %s
trial_failed=La nuova versione non funziona su questo server. Non è stato modificato nulla.
going_back=La nuova versione non risponde; ritorno a %s.
both_fail=Neanche la vecchia versione risponde. I suoi dati sono al sicuro in %s.
update_failed=Aggiornamento non riuscito; %s è di nuovo in esecuzione.
new_pw=Nuova password per %s
pw_set=Password impostata. Tutte le sessioni aperte sono state chiuse.
removing=Rimozione di Sambly
stays=Samba, le tue condivisioni, i loro file, smb.conf e gli utenti Samba restano come sono.
remove_ask=Rimuovere Sambly?
unchanged=Non è stato modificato nulla.
wipe_ask=Eliminare anche i dati (amministratore, impostazioni, registro di controllo)? Non si può annullare.
samba_ask=Rimuovere anche Samba? Vengono eliminati anche le condivisioni e gli utenti Samba; i file nelle cartelle restano.
samba_needed=Samba resta, perché serve a: %s
samba_removing=Rimozione di Samba
samba_gone=Samba, le condivisioni e gli utenti Samba sono stati rimossi
samba_failed=Impossibile rimuovere Samba; resta com'è.
samba_looking=Ricerca di un Samba più recente
samba_not_looked=Impossibile cercare un Samba più recente; i repository non rispondono.
samba_newest=Samba è aggiornato: %s
samba_there=C'è un Samba più recente: %s → %s
samba_update_ask=Installarlo ora? smbd si riavvia e gli utenti collegati vengono disconnessi per un momento.
samba_updating=Aggiornamento di Samba
samba_not_updated=Impossibile aggiornare Samba.
samba_updated=Samba aggiornato: %s
m_samba=Aggiorna Samba
removed=Sambly è stato rimosso.
installed=Sambly è installato: %s
checking=Ricerca di una nuova versione
up_to_date=aggiornato
new_there=Nuova versione: %s
not_checked=Impossibile verificare se esiste una nuova versione.
try_update=Prova comunque ad aggiornare
old_copy=vecchia versione
m_update=Aggiorna
m_password=Nuova password dell'amministratore
m_uninstall=Rimuovi
m_nothing=Niente
already=Sambly è già installato. Per aggiornarlo: install.sh update
EOT
}
text_nl() { cat <<'EOT'
wrong=Er is iets misgegaan.
cancelled=Geannuleerd.
yn=[j/n]
yes=jJ
no=
need_dir=--file heeft een map nodig.
need_lang=--lang heeft een van deze waarden nodig: %s
bad_option=Onbekende optie: %s
not_root=Voer het uit als root: sudo bash install.sh
no_tty=Er is geen terminal om vragen te stellen. Gebruik --yes voor de standaardantwoorden.
no_systemd=Sambly heeft systemd nodig en dat draait hier niet.
other_service=Er is al een Sambly-dienst die vanaf een andere plek draait (%s). Verwijder of verplaats die eerst.
hello=Welkom!
hello_note=Drie korte vragen, daarna kun je achteroverleunen. Sambly doet de rest.
sit_back=Dat was alles. Leun achterover.
packages=Benodigde pakketten
packages_ok=Benodigde pakketten zijn aanwezig
install_first=Installeer eerst: %s
installing_pkgs=Bezig met installeren: %s
pkgs_failed=De pakketten konden niet worden geïnstalleerd.
samba_starting=Samba starten
samba_ok=Samba draait
smbd_off=Samba (smbd) start niet. Sambly werkt, shares nog niet. Zie: systemctl status smbd
samba_kept=Bestaande Samba blijft zoals die is: %s, shares: %s
samba_left=Samba is geïnstalleerd maar uitgeschakeld, en blijft uit.
conf_absent=%s, het bestand dat Samba leest, bestaat niet. Sambly maakt het bij je eerste wijziging.
conf_errors=Samba accepteert %s niet, shares werken mogelijk niet: %s\nEr is niets in gewijzigd.
is_dc=Deze server is een Active Directory-domeincontroller. Sambly is voor zelfstandige bestandsservers. Er is niets geïnstalleerd.
smb_taken=Er is hier al een andere Samba, bijvoorbeeld in een Docker-container of zelf gecompileerd.\nSambly beheert alleen de Samba van het systeem. Er is niets geïnstalleerd.
no_space=Er is niet genoeg vrije ruimte op de schijf van %s. Er is niets gewijzigd.
file_missing=%s ontbreekt in %s.
download_failed=Kon %s niet downloaden
downloading=Sambly downloaden
no_cpu=Er is geen versie voor deze processor (%s).
old_openssl=Voor het controleren van de handtekening is OpenSSL 3 nodig (Debian 12, Ubuntu 22.04 of nieuwer).
bad_signature=De versie is niet ondertekend met de sleutel van Sambly. Er is niets geïnstalleerd.
bad_manifest=De versiegegevens zijn onleesbaar.
damaged=De download is beschadigd. Er is niets geïnstalleerd.
wont_run=Het programma werkt hier niet.
verified=Sambly v%s, handtekening gecontroleerd.
web=Webpagina
port=Poort [%s]:
port_range=Een poort is een getal van 1 tot 65535.
port_used=Poort %s wordt door een ander programma gebruikt.
dirs=Welke mappen mag Sambly openen?
dirs_note=De bestandsbrowser en nieuwe shares komen alleen hierbij.
opt_default=Standaard
opt_all=Alles
opt_custom=Aangepast
all_note=de hele schijf, volledige toegang
custom_note=je geeft zelf de mappen op
choice=Keuze [%s]:
dirs_ask=Mappen, gescheiden door komma's:
dir_abs=%s: geef het volledige pad op, beginnend met /.
dir_name=%s: zo'n naam kan hier niet worden gebruikt.
dir_none=%s: die map bestaat niet.
all_warn=Sambly draait als root. Met deze keuze kan elk systeembestand via de webpagina\nworden gelezen, gewijzigd en verwijderd. Wie binnenkomt, beheerst deze server.\nZet deze poort nooit open naar internet. Het risico is voor jou.
continue=Doorgaan?
pw=Wachtwoord (Enter = willekeurig maken):
pw_again=Wachtwoord nogmaals:
pw_differ=De twee wachtwoorden zijn verschillend.
pw_weak=Minstens 8 tekens, met een hoofdletter, een kleine letter en een speciaal teken.
admin_failed=De beheerder kon niet worden opgeslagen.
name=Gebruikersnaam [%s]:
name_rule=Een gebruikersnaam zonder spaties: 3 tot 64 letters (a-z), cijfers, punten, koppeltekens of onderstrepingstekens.
l_password=Wachtwoord
write_down=Noteer het nu, het wordt niet nog eens getoond.
old_data=In %s staan gegevens van een eerdere installatie; die worden opnieuw gebruikt.
kept=Behouden: %s
installing=Installeren
installed_ok=Geïnstalleerd
conf_refused=Sambly accepteert zijn instellingen niet (%s).
admin=Beheerder
admin_note=Met dit account meld je je aan op de webpagina. Het is geen Samba-account.
starting=Starten
started=Actief
ready=Sambly is klaar.
no_answer=Sambly antwoordt niet op poort %s.
running=Sambly v%s draait.
l_address=Adres
no_internet=Zet poort %s niet open naar internet. Gebruik voor toegang van buitenaf Tailscale of een andere VPN.
firewall=De firewall (ufw) staat aan. Zo sta je je netwerk toe: %s
not_installed=Sambly is niet geïnstalleerd.
same_version=v%s is al geïnstalleerd.
newer_here=De geïnstalleerde v%s is nieuwer dan v%s.
updating=Bijwerken: %s -> %s
trial_failed=De nieuwe versie werkt niet op deze server. Er is niets gewijzigd.
going_back=De nieuwe versie antwoordt niet; terug naar %s.
both_fail=De oude versie antwoordt ook niet. De gegevens staan veilig in %s.
update_failed=Het bijwerken is mislukt; %s draait weer.
new_pw=Nieuw wachtwoord voor %s
pw_set=Het wachtwoord is ingesteld. Alle open sessies zijn beëindigd.
removing=Sambly verwijderen
stays=Samba, je shares, de bestanden daarin, smb.conf en de Samba-gebruikers blijven zoals ze zijn.
remove_ask=Sambly verwijderen?
unchanged=Er is niets gewijzigd.
wipe_ask=Ook de gegevens wissen (beheerder, instellingen, auditlog)? Dit kan niet ongedaan worden gemaakt.
samba_ask=Ook Samba verwijderen? Je shares en de Samba-gebruikers worden dan ook verwijderd; de bestanden in de mappen blijven.
samba_needed=Samba blijft, want dit heeft het nodig: %s
samba_removing=Samba wordt verwijderd
samba_gone=Samba, de shares en de Samba-gebruikers zijn verwijderd
samba_failed=Samba kon niet worden verwijderd en blijft zoals het is.
samba_looking=Zoeken naar een nieuwere Samba
samba_not_looked=Kon niet naar een nieuwere Samba zoeken; de pakketbronnen antwoorden niet.
samba_newest=Samba is up-to-date: %s
samba_there=Er is een nieuwere Samba: %s → %s
samba_update_ask=Nu installeren? smbd start opnieuw en verbonden gebruikers worden even losgekoppeld.
samba_updating=Samba wordt bijgewerkt
samba_not_updated=Samba kon niet worden bijgewerkt.
samba_updated=Samba bijgewerkt: %s
m_samba=Samba bijwerken
removed=Sambly is verwijderd.
installed=Sambly is geïnstalleerd: %s
checking=Zoeken naar een nieuwe versie
up_to_date=bijgewerkt
new_there=Nieuwe versie: %s
not_checked=Kon niet controleren of er een nieuwe versie is.
try_update=Toch proberen bij te werken
old_copy=oude versie
m_update=Bijwerken
m_password=Nieuw beheerderswachtwoord
m_uninstall=Verwijderen
m_nothing=Niets
already=Sambly is al geïnstalleerd. Bijwerken: install.sh update
EOT
}
text_pl() { cat <<'EOT'
wrong=Coś poszło nie tak.
cancelled=Anulowano.
yn=[t/n]
yes=tT
no=
need_dir=--file wymaga katalogu.
need_lang=--lang wymaga jednej z wartości: %s
bad_option=Nieznana opcja: %s
not_root=Uruchom jako root: sudo bash install.sh
no_tty=Brak terminala do zadawania pytań. Użyj --yes, aby przyjąć domyślne odpowiedzi.
no_systemd=Sambly wymaga systemd, a tutaj nie jest uruchomiony.
other_service=Istnieje już usługa Sambly uruchamiana z innego miejsca (%s). Najpierw ją usuń lub przenieś.
hello=Witamy!
hello_note=Trzy krótkie pytania, a potem można się odprężyć. Resztą zajmie się Sambly.
sit_back=To wszystko. Resztą zajmie się Sambly.
packages=Wymagane pakiety
packages_ok=Wymagane pakiety są gotowe
install_first=Najpierw zainstaluj: %s
installing_pkgs=Instalowanie: %s
pkgs_failed=Nie udało się zainstalować pakietów.
samba_starting=Uruchamianie Samby
samba_ok=Samba działa
smbd_off=Samba (smbd) nie uruchamia się. Sambly działa, udziały jeszcze nie. Zobacz: systemctl status smbd
samba_kept=Istniejąca Samba pozostaje bez zmian: %s, udziały: %s
samba_left=Samba jest zainstalowana, ale wyłączona, i taka pozostaje.
conf_absent=Plik czytany przez Sambę nie istnieje: %s. Sambly utworzy go przy pierwszej zmianie.
conf_errors=Samba nie akceptuje pliku %s, udziały mogą nie działać: %s\nNic w nim nie zmieniono.
is_dc=Ten serwer jest kontrolerem domeny Active Directory. Sambly jest dla samodzielnych serwerów plików. Niczego nie zainstalowano.
smb_taken=Jest tu już inna Samba, na przykład w kontenerze Dockera albo skompilowana ręcznie.\nSambly zarządza tylko Sambą z systemu. Niczego nie zainstalowano.
no_space=Na dysku z %s brakuje wolnego miejsca. Niczego nie zmieniono.
file_missing=Brak pliku %s w %s.
download_failed=Nie udało się pobrać %s
downloading=Pobieranie Sambly
no_cpu=Nie ma wydania dla tego procesora (%s).
old_openssl=Do sprawdzenia podpisu potrzebny jest OpenSSL 3 (Debian 12, Ubuntu 22.04 lub nowszy).
bad_signature=Wydanie nie jest podpisane kluczem Sambly. Nic nie zainstalowano.
bad_manifest=Nie można odczytać opisu wydania.
damaged=Pobrany plik jest uszkodzony. Nic nie zainstalowano.
wont_run=Program tutaj nie działa.
verified=Sambly v%s, podpis sprawdzony.
web=Strona WWW
port=Port [%s]:
port_range=Port to liczba od 1 do 65535.
port_used=Port %s jest używany przez inny program.
dirs=Które katalogi może otwierać Sambly?
dirs_note=Przeglądarka plików i nowe udziały mają dostęp tylko do nich.
opt_default=Domyślne
opt_all=Wszystko
opt_custom=Własne
all_note=cały dysk, pełny dostęp
custom_note=podajesz katalogi samodzielnie
choice=Wybór [%s]:
dirs_ask=Katalogi, oddzielone przecinkami:
dir_abs=%s: podaj pełną ścieżkę zaczynającą się od /.
dir_name=%s: takiej nazwy nie można tu użyć.
dir_none=%s: nie ma takiego katalogu.
all_warn=Sambly działa jako root. Przy tym wyborze każdy plik systemowy można odczytać,\nzmienić i usunąć ze strony WWW. Kto się tam dostanie, przejmuje ten serwer.\nNigdy nie otwieraj tego portu na internet. Ryzyko ponosisz sam.
continue=Kontynuować?
pw=Hasło (Enter = utwórz losowe):
pw_again=Powtórz hasło:
pw_differ=Hasła są różne.
pw_weak=Co najmniej 8 znaków, w tym wielka litera, mała litera i znak specjalny.
admin_failed=Nie udało się zapisać administratora.
name=Nazwa użytkownika [%s]:
name_rule=Nazwa użytkownika bez spacji: od 3 do 64 liter (a-z), cyfr, kropek, myślników lub podkreśleń.
l_password=Hasło
write_down=Zapisz je teraz, nie zostanie pokazane ponownie.
old_data=W %s są dane z wcześniejszej instalacji i zostaną użyte ponownie.
kept=Zachowano: %s
installing=Instalowanie
installed_ok=Zainstalowano
conf_refused=Sambly nie przyjmuje swoich ustawień (%s).
admin=Administrator
admin_note=Tym kontem logujesz się na stronie WWW. To nie jest konto Samby.
starting=Uruchamianie
started=Działa
ready=Sambly jest gotowe.
no_answer=Sambly nie odpowiada na porcie %s.
running=Sambly v%s działa.
l_address=Adres
no_internet=Nie otwieraj portu %s na internet. Do dostępu z zewnątrz użyj Tailscale lub innego VPN.
firewall=Zapora (ufw) jest włączona. Aby dopuścić swoją sieć: %s
not_installed=Sambly nie jest zainstalowany.
same_version=v%s jest już zainstalowana.
newer_here=Zainstalowana v%s jest nowsza niż v%s.
updating=Aktualizacja: %s -> %s
trial_failed=Nowa wersja nie działa na tym serwerze. Nic nie zmieniono.
going_back=Nowa wersja nie odpowiada; powrót do %s.
both_fail=Stara wersja też nie odpowiada. Jej dane są bezpieczne w %s.
update_failed=Aktualizacja nie powiodła się; znów działa %s.
new_pw=Nowe hasło dla %s
pw_set=Hasło zostało ustawione. Wszystkie otwarte sesje zakończono.
removing=Usuwanie Sambly
stays=Samba, udziały, ich pliki, smb.conf i użytkownicy Samby pozostają bez zmian.
remove_ask=Usunąć Sambly?
unchanged=Nic nie zmieniono.
wipe_ask=Usunąć także dane (administrator, ustawienia, dziennik audytu)? Tego nie można cofnąć.
samba_ask=Usunąć także Sambę? Razem z nią znikną udziały i użytkownicy Samby; pliki w folderach pozostaną.
samba_needed=Samba zostaje, bo wymaga jej: %s
samba_removing=Usuwanie Samby
samba_gone=Usunięto Sambę, udziały i użytkowników Samby
samba_failed=Nie udało się usunąć Samby; pozostaje bez zmian.
samba_looking=Szukanie nowszej Samby
samba_not_looked=Nie udało się sprawdzić, czy jest nowsza Samba; repozytoria nie odpowiadają.
samba_newest=Samba jest aktualna: %s
samba_there=Jest nowsza Samba: %s → %s
samba_update_ask=Zainstalować teraz? smbd uruchomi się ponownie, a połączeni użytkownicy zostaną na chwilę rozłączeni.
samba_updating=Aktualizowanie Samby
samba_not_updated=Nie udało się zaktualizować Samby.
samba_updated=Samba zaktualizowana: %s
m_samba=Zaktualizuj Sambę
removed=Sambly został usunięty.
installed=Sambly jest zainstalowane: %s
checking=Sprawdzanie nowej wersji
up_to_date=aktualna wersja
new_there=Nowa wersja: %s
not_checked=Nie udało się sprawdzić, czy jest nowa wersja.
try_update=Mimo to spróbuj zaktualizować
old_copy=stara wersja
m_update=Aktualizuj
m_password=Nowe hasło administratora
m_uninstall=Usuń
m_nothing=Nic
already=Sambly jest już zainstalowany. Aby zaktualizować: install.sh update
EOT
}
text_pt_BR() { cat <<'EOT'
wrong=Algo deu errado.
cancelled=Cancelado.
yn=[s/n]
yes=sS
no=
need_dir=--file precisa de uma pasta.
need_lang=--lang precisa de um destes valores: %s
bad_option=Opção desconhecida: %s
not_root=Execute como root: sudo bash install.sh
no_tty=Não há terminal para fazer perguntas. Use --yes para as respostas padrão.
no_systemd=O Sambly precisa do systemd, que não está em execução aqui.
other_service=Já existe um serviço Sambly executado de outro lugar (%s). Remova-o ou mova-o primeiro.
hello=Boas-vindas!
hello_note=Três perguntas rápidas e depois é só relaxar. O Sambly cuida do resto.
sit_back=É só isso. Agora relaxe.
packages=Pacotes necessários
packages_ok=Os pacotes necessários estão prontos
install_first=Instale primeiro: %s
installing_pkgs=Instalando: %s
pkgs_failed=Não foi possível instalar os pacotes.
samba_starting=Iniciando o Samba
samba_ok=O Samba está em execução
smbd_off=O Samba (smbd) não inicia. O Sambly funciona, os compartilhamentos ainda não. Veja: systemctl status smbd
samba_kept=O Samba existente continua como está: %s, compartilhamentos: %s
samba_left=O Samba está instalado, mas desativado, e continua assim.
conf_absent=%s, o arquivo que o Samba lê, não existe. O Sambly o cria na sua primeira alteração.
conf_errors=O Samba não aceita %s, os compartilhamentos podem não funcionar: %s\nNada nele foi alterado.
is_dc=Este servidor é um controlador de domínio Active Directory. O Sambly é para servidores de arquivos independentes. Nada foi instalado.
smb_taken=Já existe outro Samba aqui, por exemplo em um contêiner Docker ou compilado à mão.\nO Sambly gerencia só o Samba do sistema. Nada foi instalado.
no_space=Não há espaço livre suficiente no disco de %s. Nada foi alterado.
file_missing=%s não está em %s.
download_failed=Não foi possível baixar %s
downloading=Baixando o Sambly
no_cpu=Não há versão para este processador (%s).
old_openssl=É preciso o OpenSSL 3 para verificar a assinatura (Debian 12, Ubuntu 22.04 ou mais recente).
bad_signature=A versão não está assinada com a chave do Sambly. Nada foi instalado.
bad_manifest=Não foi possível ler a descrição da versão.
damaged=O arquivo baixado está danificado. Nada foi instalado.
wont_run=O programa não funciona aqui.
verified=Sambly v%s, assinatura verificada.
web=Página web
port=Porta [%s]:
port_range=Uma porta é um número de 1 a 65535.
port_used=A porta %s está em uso por outro programa.
dirs=Quais pastas o Sambly pode abrir?
dirs_note=O navegador de arquivos e os novos compartilhamentos só alcançam estas.
opt_default=Padrão
opt_all=Tudo
opt_custom=Personalizado
all_note=o disco inteiro, acesso total
custom_note=você informa as pastas
choice=Opção [%s]:
dirs_ask=Pastas, separadas por vírgulas:
dir_abs=%s: escreva o caminho completo, começando com /.
dir_name=%s: esse nome não pode ser usado aqui.
dir_none=%s: essa pasta não existe.
all_warn=O Sambly é executado como root. Com esta opção, todos os arquivos do sistema podem\nser lidos, alterados e apagados pela página web. Quem entrar controla este servidor.\nNunca abra esta porta para a internet. O risco é seu.
continue=Continuar?
pw=Senha (Enter = criar uma aleatória):
pw_again=Repita a senha:
pw_differ=As duas senhas são diferentes.
pw_weak=Pelo menos 8 caracteres, com uma maiúscula, uma minúscula e um caractere especial.
admin_failed=Não foi possível salvar o administrador.
name=Nome de usuário [%s]:
name_rule=Um nome de usuário sem espaços: de 3 a 64 letras (a-z), números, pontos, hifens ou sublinhados.
l_password=Senha
write_down=Anote agora, ela não será mostrada de novo.
old_data=Há dados de uma instalação anterior em %s, que serão usados novamente.
kept=Mantido: %s
installing=Instalando
installed_ok=Instalado
conf_refused=O Sambly não aceita suas configurações (%s).
admin=Administrador
admin_note=Você entra na página web com esta conta. Não é uma conta do Samba.
starting=Iniciando
started=Em execução
ready=O Sambly está pronto.
no_answer=O Sambly não responde na porta %s.
running=O Sambly v%s está em execução.
l_address=Endereço
no_internet=Não abra a porta %s para a internet. Para acesso externo, use o Tailscale ou outra VPN.
firewall=O firewall (ufw) está ativo. Para liberar sua rede: %s
not_installed=O Sambly não está instalado.
same_version=A v%s já está instalada.
newer_here=A v%s instalada é mais recente que a v%s.
updating=Atualizando: %s -> %s
trial_failed=A nova versão não funciona neste servidor. Nada foi alterado.
going_back=A nova versão não responde; voltando para %s.
both_fail=A versão antiga também não responde. Os dados estão seguros em %s.
update_failed=A atualização falhou; %s está em execução novamente.
new_pw=Nova senha para %s
pw_set=Senha definida. Todas as sessões abertas foram encerradas.
removing=Removendo o Sambly
stays=O Samba, seus compartilhamentos, os arquivos deles, o smb.conf e os usuários do Samba continuam como estão.
remove_ask=Remover o Sambly?
unchanged=Nada foi alterado.
wipe_ask=Apagar também os dados (administrador, configurações, registro de auditoria)? Não dá para desfazer.
samba_ask=Remover também o Samba? Seus compartilhamentos e os usuários do Samba são apagados junto; os arquivos das pastas ficam.
samba_needed=O Samba fica, porque isto precisa dele: %s
samba_removing=Removendo o Samba
samba_gone=O Samba, os compartilhamentos e os usuários do Samba foram removidos
samba_failed=Não foi possível remover o Samba; ele fica como está.
samba_looking=Procurando um Samba mais novo
samba_not_looked=Não foi possível procurar um Samba mais novo; os repositórios não respondem.
samba_newest=O Samba está atualizado: %s
samba_there=Há um Samba mais novo: %s → %s
samba_update_ask=Instalar agora? O smbd reinicia e os usuários conectados caem por um momento.
samba_updating=Atualizando o Samba
samba_not_updated=Não foi possível atualizar o Samba.
samba_updated=Samba atualizado: %s
m_samba=Atualizar o Samba
removed=O Sambly foi removido.
installed=O Sambly está instalado: %s
checking=Procurando uma nova versão
up_to_date=atualizado
new_there=Nova versão: %s
not_checked=Não foi possível verificar se há uma nova versão.
try_update=Tentar atualizar mesmo assim
old_copy=versão antiga
m_update=Atualizar
m_password=Nova senha do administrador
m_uninstall=Remover
m_nothing=Nada
already=O Sambly já está instalado. Para atualizar: install.sh update
EOT
}
text_ru() { cat <<'EOT'
wrong=Что-то пошло не так.
cancelled=Отменено.
yn=[д/н]
yes=дД
no=нН
need_dir=Для --file нужна папка.
need_lang=Для --lang нужно одно из значений: %s
bad_option=Неизвестный параметр: %s
not_root=Запустите от имени root: sudo bash install.sh
no_tty=Нет терминала, чтобы задавать вопросы. Для ответов по умолчанию используйте --yes.
no_systemd=Для Sambly нужен systemd, а здесь он не запущен.
other_service=Уже есть служба Sambly, запускаемая из другого места (%s). Сначала удалите или перенесите её.
hello=Добро пожаловать!
hello_note=Три коротких вопроса, а дальше можно отдыхать. Остальное сделает Sambly.
sit_back=Это всё. Можно отдыхать.
packages=Необходимые пакеты
packages_ok=Необходимые пакеты на месте
install_first=Сначала установите: %s
installing_pkgs=Устанавливаются: %s
pkgs_failed=Не удалось установить пакеты.
samba_starting=Запуск Samba
samba_ok=Samba работает
smbd_off=Samba (smbd) не запускается. Sambly работает, общие папки пока нет. Смотрите: systemctl status smbd
samba_kept=Существующая Samba остаётся как есть: %s, общих папок: %s
samba_left=Samba установлена, но выключена, и остаётся выключенной.
conf_absent=Файла, который читает Samba, нет: %s. Sambly создаст его при первом изменении.
conf_errors=Samba не принимает %s, общие папки могут не работать: %s\nВ файле ничего не изменено.
is_dc=Этот сервер — контроллер домена Active Directory. Sambly предназначен для отдельных файловых серверов. Ничего не установлено.
smb_taken=Здесь уже есть другая Samba, например в контейнере Docker или собранная вручную.\nSambly управляет только системной Samba. Ничего не установлено.
no_space=На диске с %s недостаточно места. Ничего не изменено.
file_missing=Файла %s нет в %s.
download_failed=Не удалось скачать %s
downloading=Загрузка Sambly
no_cpu=Для этого процессора нет версии (%s).
old_openssl=Для проверки подписи нужен OpenSSL 3 (Debian 12, Ubuntu 22.04 или новее).
bad_signature=Версия не подписана ключом Sambly. Ничего не установлено.
bad_manifest=Не удалось прочитать описание версии.
damaged=Загруженный файл повреждён. Ничего не установлено.
wont_run=Программа здесь не работает.
verified=Sambly v%s, подпись проверена.
web=Веб-страница
port=Порт [%s]:
port_range=Порт — это число от 1 до 65535.
port_used=Порт %s занят другой программой.
dirs=Какие папки может открывать Sambly?
dirs_note=Файловый браузер и новые общие папки имеют доступ только к ним.
opt_default=По умолчанию
opt_all=Всё
opt_custom=Свои
all_note=весь диск, полный доступ
custom_note=вы сами указываете папки
choice=Выбор [%s]:
dirs_ask=Папки через запятую:
dir_abs=%s: укажите полный путь, начиная с /.
dir_name=%s: такое имя здесь использовать нельзя.
dir_none=%s: такой папки нет.
all_warn=Sambly работает от имени root. При этом выборе любой системный файл можно прочитать,\nизменить и удалить через веб-страницу. Кто войдёт туда, тот владеет сервером.\nНикогда не открывайте этот порт в интернет. Риск лежит на вас.
continue=Продолжить?
pw=Пароль (Enter = создать случайный):
pw_again=Пароль ещё раз:
pw_differ=Пароли не совпадают.
pw_weak=Не менее 8 символов: заглавная буква, строчная буква и специальный символ.
admin_failed=Не удалось сохранить администратора.
name=Имя пользователя [%s]:
name_rule=Имя пользователя без пробелов, от 3 до 64 символов: буквы (a-z), цифры, точки, дефисы или подчёркивания.
l_password=Пароль
write_down=Запишите его сейчас, больше он не будет показан.
old_data=В %s есть данные прежней установки, они будут использованы снова.
kept=Сохранено: %s
installing=Установка
installed_ok=Установлено
conf_refused=Sambly не принимает свои настройки (%s).
admin=Администратор
admin_note=С этой учётной записью вы входите на веб-страницу. Это не учётная запись Samba.
starting=Запуск
started=Работает
ready=Sambly готов к работе.
no_answer=Sambly не отвечает на порту %s.
running=Sambly v%s работает.
l_address=Адрес
no_internet=Не открывайте порт %s в интернет. Для доступа извне используйте Tailscale или другой VPN.
firewall=Брандмауэр (ufw) включён. Чтобы разрешить свою сеть: %s
not_installed=Sambly не установлен.
same_version=v%s уже установлена.
newer_here=Установленная v%s новее, чем v%s.
updating=Обновление: %s -> %s
trial_failed=Новая версия не работает на этом сервере. Ничего не изменено.
going_back=Новая версия не отвечает, возврат к %s.
both_fail=Старая версия тоже не отвечает. Её данные в сохранности: %s
update_failed=Обновление не удалось, снова работает %s.
new_pw=Новый пароль для %s
pw_set=Пароль задан. Все открытые сеансы завершены.
removing=Удаление Sambly
stays=Samba, ваши общие папки, их файлы, smb.conf и пользователи Samba остаются без изменений.
remove_ask=Удалить Sambly?
unchanged=Ничего не изменено.
wipe_ask=Удалить и данные (администратор, настройки, журнал аудита)? Это нельзя отменить.
samba_ask=Удалить и Samba? Вместе с ней удалятся настройки общего доступа и пользователи Samba, файлы в папках останутся.
samba_needed=Samba остаётся, она нужна для: %s
samba_removing=Удаляется Samba
samba_gone=Samba, настройки общего доступа и пользователи Samba удалены
samba_failed=Не удалось удалить Samba; она остаётся без изменений.
samba_looking=Поиск более новой Samba
samba_not_looked=Не удалось проверить, есть ли более новая Samba: репозитории не отвечают.
samba_newest=Samba актуальна: %s
samba_there=Есть более новая Samba: %s → %s
samba_update_ask=Установить сейчас? smbd перезапустится, подключённые пользователи ненадолго отключатся.
samba_updating=Samba обновляется
samba_not_updated=Не удалось обновить Samba.
samba_updated=Samba обновлена: %s
m_samba=Обновить Samba
removed=Sambly удалён.
installed=Sambly установлен: %s
checking=Проверка новой версии
up_to_date=последняя версия
new_there=Новая версия: %s
not_checked=Не удалось проверить наличие новой версии.
try_update=Всё равно попробовать обновить
old_copy=старая версия
m_update=Обновить
m_password=Новый пароль администратора
m_uninstall=Удалить
m_nothing=Ничего
already=Sambly уже установлен. Чтобы обновить: install.sh update
EOT
}
text_zh_CN() { cat <<'EOT'
wrong=出错了。
cancelled=已取消。
yn=[y/n]
yes=
no=
need_dir=--file 需要一个目录。
need_lang=--lang 需要以下值之一:%s
bad_option=未知选项:%s
not_root=请以 root 身份运行:sudo bash install.sh
no_tty=没有可用于提问的终端。使用 --yes 采用默认回答。
no_systemd=Sambly 需要 systemd,但此处未运行。
other_service=已有一个从其他位置运行的 Sambly 服务(%s)。请先将其删除或移走。
hello=欢迎!
hello_note=只需回答三个简短的问题,其余交给 Sambly。
sit_back=好了,剩下的交给 Sambly。
packages=所需软件包
packages_ok=所需软件包已就绪
install_first=请先安装:%s
installing_pkgs=正在安装:%s
pkgs_failed=无法安装软件包。
samba_starting=正在启动 Samba
samba_ok=Samba 正在运行
smbd_off=Samba (smbd) 无法启动。Sambly 可以使用,但共享暂不可用。请查看: systemctl status smbd
samba_kept=现有的 Samba 保持不变: %s,共享数: %s
samba_left=Samba 已安装但处于关闭状态,将继续保持关闭。
conf_absent=Samba 读取的文件不存在: %s。您第一次更改时 Sambly 会创建它。
conf_errors=Samba 不接受 %s,共享可能无法使用: %s\n文件未作任何更改。
is_dc=此服务器是 Active Directory 域控制器。Sambly 适用于独立的文件服务器。未安装任何内容。
smb_taken=这里已有另一个 Samba,例如在 Docker 容器中或手动编译的。\nSambly 只管理系统自带的 Samba。未安装任何内容。
no_space=%s 所在磁盘的可用空间不足。未作任何更改。
file_missing=找不到 %s,位置:%s
download_failed=无法下载 %s
downloading=正在下载 Sambly
no_cpu=没有适用于此处理器的版本(%s)。
old_openssl=验证签名需要 OpenSSL 3(Debian 12、Ubuntu 22.04 或更高版本)。
bad_signature=该版本未使用 Sambly 的密钥签名。未安装任何内容。
bad_manifest=无法读取版本信息。
damaged=下载的文件已损坏。未安装任何内容。
wont_run=该程序无法在此运行。
verified=Sambly v%s,签名已验证。
web=网页
port=端口 [%s]:
port_range=端口是 1 到 65535 之间的数字。
port_used=端口 %s 已被其他程序占用。
dirs=Sambly 可以打开哪些文件夹?
dirs_note=文件浏览器和新共享只能访问这些文件夹。
opt_default=默认
opt_all=全部
opt_custom=自定义
all_note=整个磁盘,完全访问
custom_note=自行指定文件夹
choice=选择 [%s]:
dirs_ask=文件夹,用逗号分隔:
dir_abs=%s:请输入以 / 开头的完整路径。
dir_name=%s:此处不能使用这样的名称。
dir_none=%s:没有这个文件夹。
all_warn=Sambly 以 root 身份运行。选择此项后,可以通过网页读取、修改和删除\n所有系统文件。任何登录的人都能控制这台服务器。\n切勿将此端口开放到互联网。风险由您自行承担。
continue=是否继续?
pw=密码(按回车键生成随机密码):
pw_again=再次输入密码:
pw_differ=两次输入的密码不一致。
pw_weak=至少 8 个字符,包含大写字母、小写字母和特殊字符。
admin_failed=无法保存管理员。
name=用户名 [%s]:
name_rule=用户名不能有空格:3 到 64 个字母(a-z)、数字、点、连字符或下划线。
l_password=密码
write_down=请立即记下,之后不会再次显示。
old_data=%s 中有以前安装的数据,将继续使用。
kept=已保留:%s
installing=正在安装
installed_ok=已安装
conf_refused=Sambly 不接受其设置(%s)。
admin=管理员
admin_note=您使用此账户登录网页。它不是 Samba 账户。
starting=正在启动
started=正在运行
ready=Sambly 已就绪。
no_answer=Sambly 在端口 %s 上没有响应。
running=Sambly v%s 正在运行。
l_address=地址
no_internet=请勿将端口 %s 开放到互联网。如需从外部访问,请使用 Tailscale 或其他 VPN。
firewall=防火墙(ufw)已启用。要允许您的网络:%s
not_installed=未安装 Sambly。
same_version=v%s 已安装。
newer_here=已安装的 v%s 比 v%s 更新。
updating=正在更新:%s -> %s
trial_failed=新版本无法在此服务器上运行。未作任何更改。
going_back=新版本没有响应,正在恢复到 %s。
both_fail=旧版本也没有响应。其数据安全保存在 %s。
update_failed=更新失败,%s 已重新运行。
new_pw=%s 的新密码
pw_set=密码已设置。所有打开的会话均已结束。
removing=正在卸载 Sambly
stays=Samba、您的共享及其文件、smb.conf 和 Samba 用户均保持不变。
remove_ask=要卸载 Sambly 吗?
unchanged=未作任何更改。
wipe_ask=是否同时删除其数据(管理员、设置、审计日志)?此操作无法撤销。
samba_ask=是否同时卸载 Samba?共享和 Samba 用户会一并删除,文件夹中的文件会保留。
samba_needed=Samba 将保留,因为以下项目需要它:%s
samba_removing=正在卸载 Samba
samba_gone=Samba、共享和 Samba 用户已删除
samba_failed=无法卸载 Samba,它将保持不变。
samba_looking=正在查找更新的 Samba
samba_not_looked=无法查找更新的 Samba,软件源没有响应。
samba_newest=Samba 已是最新:%s
samba_there=Samba 有新版本:%s → %s
samba_update_ask=现在安装吗?smbd 会重启,已连接的用户会短暂断开。
samba_updating=正在更新 Samba
samba_not_updated=无法更新 Samba。
samba_updated=Samba 已更新:%s
m_samba=更新 Samba
removed=Sambly 已卸载。
installed=Sambly 已安装: %s
checking=正在检查新版本
up_to_date=已是最新
new_there=新版本: %s
not_checked=无法检查新版本。
try_update=仍然尝试更新
old_copy=旧版本
m_update=更新
m_password=设置新的管理员密码
m_uninstall=卸载
m_nothing=不执行任何操作
already=Sambly 已安装。如需更新:install.sh update
EOT
}
text_ja() { cat <<'EOT'
wrong=問題が発生しました。
cancelled=キャンセルしました。
yn=[y/n]
yes=
no=
need_dir=--file にはディレクトリが必要です。
need_lang=--lang には次のいずれかが必要です: %s
bad_option=不明なオプション: %s
not_root=root で実行してください: sudo bash install.sh
no_tty=質問を表示する端末がありません。既定の回答を使うには --yes を指定してください。
no_systemd=Sambly には systemd が必要ですが、ここでは動作していません。
other_service=別の場所から動作する Sambly サービスがすでにあります (%s)。先に削除または移動してください。
hello=ようこそ!
hello_note=簡単な質問が 3 つあります。あとは Sambly にお任せください。
sit_back=以上です。あとは Sambly にお任せください。
packages=必要なパッケージ
packages_ok=必要なパッケージは揃っています
install_first=先に次をインストールしてください: %s
installing_pkgs=インストール中: %s
pkgs_failed=パッケージをインストールできませんでした。
samba_starting=Samba を起動しています
samba_ok=Samba が動作しています
smbd_off=Samba (smbd) が起動しません。Sambly は使えますが、共有はまだ使えません。確認: systemctl status smbd
samba_kept=既存の Samba はそのままです: %s、共有数: %s
samba_left=Samba はインストール済みですが停止されており、そのままにします。
conf_absent=Samba が読み込むファイルがありません: %s。最初の変更時に Sambly が作成します。
conf_errors=Samba が %s を受け付けないため、共有が使えない可能性があります: %s\nファイルは変更していません。
is_dc=このサーバーは Active Directory ドメインコントローラーです。Sambly は単独のファイルサーバー用です。何もインストールしていません。
smb_taken=ここにはすでに別の Samba があります(Docker コンテナー内や手動でビルドしたものなど)。\nSambly が管理するのはシステム標準の Samba だけです。何もインストールしていません。
no_space=%s のディスクに十分な空き容量がありません。何も変更していません。
file_missing=%s が %s にありません。
download_failed=ダウンロードできませんでした: %s
downloading=Sambly をダウンロードしています
no_cpu=このプロセッサ用のリリースはありません (%s)。
old_openssl=署名の確認には OpenSSL 3 が必要です (Debian 12、Ubuntu 22.04 以降)。
bad_signature=このリリースは Sambly の鍵で署名されていません。何もインストールしていません。
bad_manifest=リリース情報を読み取れません。
damaged=ダウンロードしたファイルが壊れています。何もインストールしていません。
wont_run=このプログラムはここでは動作しません。
verified=Sambly v%s、署名を確認しました。
web=Web ページ
port=ポート [%s]:
port_range=ポートは 1 から 65535 までの数字です。
port_used=ポート %s は別のプログラムが使用中です。
dirs=Sambly が開けるフォルダーは?
dirs_note=ファイルブラウザーと新しい共有は、これらにのみアクセスできます。
opt_default=既定
opt_all=すべて
opt_custom=指定
all_note=ディスク全体、フルアクセス
custom_note=フォルダーを自分で指定
choice=選択 [%s]:
dirs_ask=フォルダー (カンマ区切り):
dir_abs=%s: / で始まる完全なパスを入力してください。
dir_name=%s: この名前はここでは使えません。
dir_none=%s: そのフォルダーはありません。
all_warn=Sambly は root で動作します。これを選ぶと、すべてのシステムファイルを Web ページから\n読み取り、変更、削除できます。侵入した人はこのサーバーを支配できます。\nこのポートをインターネットに公開しないでください。リスクは自己責任です。
continue=続けますか?
pw=パスワード (Enter = ランダムに生成):
pw_again=パスワード (もう一度):
pw_differ=2 つのパスワードが一致しません。
pw_weak=8 文字以上で、大文字、小文字、記号を含めてください。
admin_failed=管理者を保存できませんでした。
name=ユーザー名 [%s]:
name_rule=ユーザー名に空白は使えません。3 から 64 文字の英字 (a-z)、数字、ピリオド、ハイフン、アンダースコア。
l_password=パスワード
write_down=今すぐ控えてください。再表示されません。
old_data=%s に以前のインストールのデータがあり、再利用します。
kept=保持: %s
installing=インストールしています
installed_ok=インストールしました
conf_refused=Sambly が設定を受け付けません (%s)。
admin=管理者
admin_note=このアカウントで Web ページにサインインします。Samba のアカウントではありません。
starting=起動しています
started=動作しています
ready=Sambly の準備ができました。
no_answer=Sambly がポート %s で応答しません。
running=Sambly v%s が動作しています。
l_address=アドレス
no_internet=ポート %s をインターネットに公開しないでください。外部からは Tailscale などの VPN を使ってください。
firewall=ファイアウォール (ufw) が有効です。ネットワークを許可するには: %s
not_installed=Sambly はインストールされていません。
same_version=v%s はすでにインストールされています。
newer_here=インストール済みの v%s は v%s より新しいバージョンです。
updating=更新中: %s -> %s
trial_failed=新しいバージョンはこのサーバーで動作しません。何も変更していません。
going_back=新しいバージョンが応答しないため、%s に戻します。
both_fail=以前のバージョンも応答しません。データは %s に安全に残っています。
update_failed=更新に失敗しました。%s が再び動作しています。
new_pw=%s の新しいパスワード
pw_set=パスワードを設定しました。開いていたセッションはすべて終了しました。
removing=Sambly を削除しています
stays=Samba、共有とそのファイル、smb.conf、Samba ユーザーはそのまま残ります。
remove_ask=Sambly を削除しますか?
unchanged=何も変更していません。
wipe_ask=データ (管理者、設定、監査ログ) も削除しますか? 元に戻せません。
samba_ask=Samba も削除しますか? 共有と Samba ユーザーも削除されます。フォルダー内のファイルは残ります。
samba_needed=次のものが必要とするため、Samba は残ります: %s
samba_removing=Samba を削除しています
samba_gone=Samba、共有、Samba ユーザーを削除しました
samba_failed=Samba を削除できませんでした。そのまま残ります。
samba_looking=新しい Samba を確認しています
samba_not_looked=新しい Samba を確認できませんでした。パッケージの配布元が応答しません。
samba_newest=Samba は最新です: %s
samba_there=新しい Samba があります: %s → %s
samba_update_ask=今すぐインストールしますか? smbd が再起動し、接続中のユーザーは一時的に切断されます。
samba_updating=Samba を更新しています
samba_not_updated=Samba を更新できませんでした。
samba_updated=Samba を更新しました: %s
m_samba=Samba を更新
removed=Sambly を削除しました。
installed=Sambly はインストール済みです: %s
checking=新しいバージョンを確認しています
up_to_date=最新です
new_there=新しいバージョン: %s
not_checked=新しいバージョンを確認できませんでした。
try_update=それでも更新を試す
old_copy=古いバージョン
m_update=更新
m_password=管理者の新しいパスワード
m_uninstall=削除
m_nothing=何もしない
already=Sambly はすでにインストールされています。更新するには: install.sh update
EOT
}

main() {
  local c
  # English until another language is chosen.
  while IFS='=' read -r c REPLY; do EN[$c]="$REPLY"; done < <(text_en)

  local chosen=''
  while [ $# -gt 0 ]; do
    case "$1" in
      install|update|password|uninstall) ACTION="$1" ;;
      --file) [ $# -ge 2 ] || die need_dir; FROM="$2"; shift ;;
      --yes|-y) YES=1 ;;
      --lang) { [ $# -ge 2 ] && known_language "$2"; } || die need_lang "${CODES[*]}"; set_language "$2"; chosen=1; shift ;;
      -h|--help) usage; exit 0 ;;
      *) die bad_option "$1" ;;
    esac
    shift
  done

  trap cleanup EXIT
  trap 'exit 130' INT TERM
  trap 'calm; printf "\n%s%s (install.sh:%s)%s\n" "$R" "$(t wrong)" "$LINENO" "$N" >&2' ERR

  [ "$(id -u)" = 0 ] || die not_root
  if ! { exec 3<>/dev/tty; } 2>/dev/null; then
    exec 3</dev/null
    [ -n "$YES" ] || die no_tty
  fi
  [ -d /run/systemd/system ] || die no_systemd

  if [ -z "$chosen" ] && installed_language; then chosen=1; fi

  if can_show; then
    show
    [ -n "$chosen" ] || ask_language
    fresh_screen
    banner
  else
    banner
    [ -n "$chosen" ] || ask_language
  fi
  ! other_copy || die other_service "$(sed -n 's/^ExecStart=//p' "$UNIT" | head -1)"
  # The program is tried out in there, which a hardened /tmp doesn't allow.
  for TMP in "${TMPDIR:-/tmp}" /var/tmp /root; do
    TMP="$(mktemp -d "$TMP/sambly.XXXXXXXX" 2>/dev/null)" || { TMP=''; continue; }
    printf '#!/bin/sh\n' >"$TMP/try"; chmod 700 "$TMP/try"
    if "$TMP/try" 2>/dev/null; then break; fi
    rm -rf -- "$TMP"; TMP=''
  done
  [ -n "$TMP" ] || die wont_run
  if [ -z "$ACTION" ]; then
    if installed; then
      menu
    else
      ACTION=install
    fi
  elif [ "$ACTION" = install ] && installed; then
    die already
  fi
  "do_$ACTION"
}

# Nothing runs before this last line: a download that broke off halfway does
# nothing.
main "$@"

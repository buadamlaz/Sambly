#!/usr/bin/env bash
# Makes a signed release in dist/ (docs/RELEASE.md). Under WSL, from
# PowerShell:
#   wsl -u root bash /mnt/c/path/to/Sambly/scripts/release.sh v0.9.0
#
# The first time, make the signing key:
#   wsl -u root bash /mnt/c/path/to/Sambly/scripts/release.sh keygen
set -Eeuo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
export HOME="${HOME:-/root}"
KEY="${SAMBLY_RELEASE_KEY:-$HOME/.config/sambly/release.key}"   # outside the repository
for d in /usr/local/go-*/bin /usr/local/go/bin; do [ -x "$d/go" ] && PATH="$d:$PATH"; done
die() { printf 'HATA: %s\n' "$*" >&2; exit 1; }
command -v go >/dev/null || die "Go bulunamadi. Once install-wsl.sh calistir."
g() { git -c safe.directory='*' -c core.fileMode=false -c core.autocrlf=input "$@"; }

if [ "${1:-}" = keygen ]; then
  go run ./cmd/sambly-release keygen "$KEY"
  chmod 600 "$KEY"
  cat <<TXT

Imza anahtari hazir: $KEY
  - Bu dosyayi KeePass gibi guvenli bir yere yedekle. Kaybolursa kurulu
    kopyalar bir daha kendini guncelleyemez.
  - Kimseyle paylasma, GitHub'a koyma.
Acik anahtar internal/update/release.pub dosyasina yazildi; onu commit et.
TXT
  exit 0
fi

V="${1:-}"
[[ "$V" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "Surum ver: release.sh v0.9.0"
[ -f "$KEY" ] || die "Imza anahtari yok: $KEY. Once: release.sh keygen"
[ -z "$(g status --porcelain --untracked-files=no)" ] || die "Kaydedilmemis degisiklik var; once commit et."
[ -z "$(g status --porcelain -- web locales)" ] || die "web/ ya da locales/ icinde git'e eklenmemis dosya var; programa girerdi."
g rev-parse -q --verify "refs/tags/$V" >/dev/null && die "$V etiketi zaten var."

go vet ./...
go test ./...
go run ./cmd/sambly-release build "$V" "$KEY"
ls -l dist
cat <<TXT

$V hazir: dist/ klasoru.
1. git tag $V  ve  git push origin main $V
2. GitHub > Releases > Draft a new release > etiket $V
3. dist/ icindeki dosyalarin HEPSINI ekle, neler degistigini yaz, yayinla.
Kurulu kopyalar en gec bir gun icinde yeni surumu gosterir.
TXT

#!/usr/bin/env bash
# Build the VPN service that the Windows app contains and installs on request:
# the service, the unmodified signed Wintun library, and their licenses.
# Usage, from the repository root: windows-payload.sh amd64|arm64
set -Eeuo pipefail
arch=${1:?usage: windows-payload.sh amd64|arm64}
# The digests are also checked by the service (internal/vpn/windows/component.go).
case "$arch" in
  amd64) dll_sha=e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce ;;
  arm64) dll_sha=f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80 ;;
  *) echo "Unsupported Windows architecture" >&2; exit 64 ;;
esac
out=$PWD/internal/vpn/windows/payload.zip
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sha() {
  if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi
}
check_sha() {
  local actual
  actual=$(sha "$1")
  [[ ${actual%% *} == "$2" ]] || { echo "Rejected unexpected checksum: $1" >&2; exit 1; }
}
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  --tlsv1.2 --retry 3 --max-time 60 -o "$tmp/wintun.zip" 'https://www.wintun.net/builds/wintun-0.14.1.zip'
check_sha "$tmp/wintun.zip" 07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
mkdir "$tmp/payload"
unzip -p "$tmp/wintun.zip" "wintun/bin/$arch/wintun.dll" > "$tmp/payload/wintun.dll"
check_sha "$tmp/payload/wintun.dll" "$dll_sha"

CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags '-s -w -H=windowsgui' \
  -o "$tmp/payload/tunvi-windows-service.exe" ./cmd/tunvi-windows-service

GOOS=windows GOARCH=$arch CGO_ENABLED=0 bash scripts/vpn-notices.sh "$tmp/licenses" ./cmd/tunvi-app ./cmd/tunvi-windows-service
{
  cat "$tmp/licenses/SOURCES.txt"
  printf '\n===== Wintun 0.14.1, https://www.wintun.net =====\n\n'
  unzip -p "$tmp/wintun.zip" wintun/LICENSE.txt
  find "$tmp/licenses" -type f ! -name SOURCES.txt | LC_ALL=C sort | while read -r file; do
    printf '\n===== %s =====\n\n' "${file#"$tmp/licenses/"}"
    cat "$file"
  done
} > "$tmp/payload/LICENSES.txt"
rm -f "$out"
(cd "$tmp/payload" && zip -q -9 "$out" ./*)

#!/usr/bin/env bash
# Package a Windows preview UI built with gogio -tags tunvi_windows_preview.
# Optional signer: TUNVI_WINDOWS_SIGN is a trusted executable invoked with one
# staged .exe or .ps1 path at a time. Unsigned packages cannot be installed.
set -Eeuo pipefail
cd "$(dirname "$0")/.."
arch=${1:?usage: windows-package.sh amd64|arm64 preview-app.exe output-dir}
app=${2:?preview application path required}
out=${3:?output directory required}
case "$arch" in
  amd64) dll_sha=e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce ;;
  arm64) dll_sha=f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80 ;;
  *) echo "Unsupported Windows preview architecture" >&2; exit 64 ;;
esac
[[ -f "$app" ]]
mkdir -p "$out"
out=$(cd "$out" && pwd -P)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
name="Tunvi-windows-$arch-preview"
stage="$tmp/$name"
mkdir -p "$stage/sources"
sha() {
  if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi
}
check_sha() {
  local actual
  actual=$(sha "$1")
  [[ ${actual%% *} == "$2" ]] || { echo "Rejected unexpected checksum: $1" >&2; exit 1; }
}
curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  --tlsv1.2 --max-time 60 -o "$tmp/wintun.zip" 'https://www.wintun.net/builds/wintun-0.14.1.zip'
check_sha "$tmp/wintun.zip" 07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
unzip -p "$tmp/wintun.zip" "wintun/bin/$arch/wintun.dll" > "$stage/wintun.dll"
check_sha "$stage/wintun.dll" "$dll_sha"
unzip -p "$tmp/wintun.zip" wintun/LICENSE.txt > "$stage/Wintun-LICENSE.txt"

cp "$app" "$stage/Tunvi.exe"
CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags '-s -w' \
  -o "$stage/tunvi-windows-service.exe" ./cmd/tunvi-windows-service
cp windows/Manage-TunviPreview.ps1 "$stage/"
cp windows/Open-Invites.md "$stage/"
cp internal/vpn/windows/README.md "$stage/README.md"
GOOS=windows GOARCH=$arch CGO_ENABLED=0 GOFLAGS="${GOFLAGS:+$GOFLAGS }-tags=tunvi_windows_preview" \
  bash scripts/vpn-notices.sh "$stage/licenses" ./cmd/tunvi-app ./cmd/tunvi-windows-service
xray=$(go list -m -f '{{.Dir}}' github.com/xtls/xray-core)
[[ -d "$xray" ]]
tar -czf "$stage/sources/Xray-core.tar.gz" -C "$xray" .

if [[ -n ${TUNVI_WINDOWS_SIGN:-} ]]; then
  for path in "$stage/Tunvi.exe" "$stage/tunvi-windows-service.exe" "$stage/Manage-TunviPreview.ps1"; do
    "$TUNVI_WINDOWS_SIGN" "$path"
  done
else
  echo "Windows preview is unsigned and is not installable without trusted Authenticode signing." >&2
fi
# Build a new archive, never update an existing archive in place.
(cd "$tmp" && zip -q -r "$name.zip" "$name")
mv -f "$tmp/$name.zip" "$out/$name.zip"

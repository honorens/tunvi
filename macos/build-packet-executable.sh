#!/usr/bin/env bash
# Build the universal Mach-O only. Distribution requires build-packet.sh.
set -Eeuo pipefail
[[ $# == 1 ]] || { echo "Usage: $0 OUTPUT_EXECUTABLE" >&2; exit 64; }
here=$(cd "$(dirname "$0")" && pwd)
repo=$(dirname "$here")
minos=$(plutil -extract LSMinimumSystemVersion raw -o - "$here/PacketTunnel-Info.plist")
sdk=$(xcrun --sdk macosx --show-sdk-path)
clang=$(xcrun --sdk macosx --find clang)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
unset SDKROOT
export MACOSX_DEPLOYMENT_TARGET="$minos"

for goarch in arm64 amd64; do
    arch=$goarch
    [[ $goarch != amd64 ]] || arch=x86_64
    flags="-isysroot \"$sdk\" -arch $arch -mmacosx-version-min=$minos"
    archive="$tmp/libtunvi-packet-$arch.a"
    CC="$clang" GOOS=darwin GOARCH="$goarch" CGO_ENABLED=1 \
        CGO_CFLAGS="$flags" CGO_LDFLAGS="$flags" \
        go build -C "$repo" -trimpath -ldflags="-s -w" -tags=tunvi_packet \
            -buildmode=c-archive -o "$archive" ./cmd/tunvi-packet
    "$clang" -isysroot "$sdk" -arch "$arch" "-mmacosx-version-min=$minos" \
        -Werror=unguarded-availability-new -fobjc-arc -fmodules -I "$repo/apple" \
        "$here/PacketTunnelMain.m" "$repo/apple/PacketTunnelProvider.m" \
        "$repo/cmd/tunvi-app/vpn_credential_darwin.m" "$repo/cmd/tunvi-app/vpn_credential_ipc_darwin.m" "$archive" \
        -framework Foundation -framework NetworkExtension -framework Network \
        -framework Security -framework CoreFoundation -lresolv \
        -o "$tmp/$arch"
done

xcrun lipo -create "$tmp/arm64" "$tmp/x86_64" -output "$tmp/universal"
xcrun lipo "$tmp/universal" -verify_arch arm64 x86_64
mv "$tmp/universal" "$1"

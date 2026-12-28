#!/bin/sh
# Xcode build phase: compiles the Go app or packet engine into a static library.
set -eu
case "${1:-app}" in
    app) target=./cmd/tunvi-app; library=libtunvi; set -- ;;
    packet) target=./cmd/tunvi-packet; library=libtunvi-packet; set -- -tags=tunvi_packet ;;
    *) exit 64 ;;
esac
PATH="$PATH:/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin"
FLAGS="-isysroot $SDKROOT -arch arm64 -fobjc-arc -miphoneos-version-min=$IPHONEOS_DEPLOYMENT_TARGET"
CC=$(xcrun --sdk iphoneos --find clang)
export CC
export GOOS=ios GOARCH=arm64 CGO_ENABLED=1
export CGO_CFLAGS="$FLAGS" CGO_LDFLAGS="$FLAGS"
unset SDKROOT # the Go toolchain itself is built for macOS
mkdir -p "$DERIVED_FILE_DIR"
go build -C .. "$@" -trimpath -ldflags="-s -w" -buildmode=c-archive -o "$DERIVED_FILE_DIR/$library.a" "$target"

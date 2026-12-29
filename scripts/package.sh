#!/usr/bin/env bash
# Builds release files into dist/:  scripts/package.sh cli|npm|macos|windows|linux|android
#
# Environment: MACOS_IDENTITY=<codesign identity, default ad-hoc>
#              MACOS_APP_PROFILE + MACOS_EXTENSION_PROFILE: enable the signed VPN build
#              MACOS_NOTARY_PROFILE: notarytool keychain profile for that build
#              ANDROID_KEYSTORE=<file> and GOGIO_SIGNPASS=<password> (required on tags)
#              TUNVI_VPN_PREVIEW=1: package desktop owners or isolated Android debug host
set -Eeuo pipefail
cd "$(dirname "$0")/.."
VERSION=$(<VERSION)
APP_ID=io.github.honorens.tunvi
LDFLAGS='-s -w'
# Android and Windows need a number that grows with every release: 1.2.3 -> 10203.
IFS=. read -r MAJOR MINOR PATCH <<<"$VERSION"
FULL_VERSION="$VERSION.$((MAJOR * 10000 + MINOR * 100 + PATCH))"
mkdir -p dist
TMP=$(mktemp -d); trap 'rm -rf "$TMP" cmd/tunvi-app/*.syso dist/*.idsig' EXIT
gogio() { go tool gogio -appid "$APP_ID" -version "$FULL_VERSION" -name Tunvi -ldflags "$LDFLAGS" "$@" ./cmd/tunvi-app; }

case "${1:-}" in
  cli)
    for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
      os=${target%/*} arch=${target#*/} exe=''
      [[ $os != windows ]] || exe=.exe
      CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" \
        -o "dist/tunvi-cli-${os/darwin/macos}-$arch$exe" ./cmd/tunvi
    done
    go run ./cmd/tunvi bundle dist/tunvi-server.tar.gz
    cp install.sh dist/install.sh
    ;;
  npm) # after "cli": wraps those programs into one package
    package="$TMP/npm"
    cp -R npm "$package"
    cp dist/tunvi-cli-* "$package/bin/"
    chmod 755 "$package"/bin/*
    cp LICENSE "$package/"
    (cd "$package" && npm pkg set version="$VERSION")
    npm pack --silent --pack-destination dist "$package"
    ;;
  macos)
    gogio -target macos -arch arm64,amd64 -schemes tunvi -o "$TMP/Tunvi.app"
    app="$TMP/universal/Tunvi.app"
    mkdir -p "$TMP/universal"
    cp -R "$TMP/Tunvi.app/Tunvi_arm64.app" "$app"
    exe="$app/Contents/MacOS/$(ls "$app/Contents/MacOS")"
    lipo -create -output "$exe" "$TMP"/Tunvi.app/*/Contents/MacOS/*
    if [[ -n ${MACOS_APP_PROFILE:-} || -n ${MACOS_EXTENSION_PROFILE:-} || -n ${MACOS_NOTARY_PROFILE:-} ]]; then
      bash macos/package.sh "$app" "$VERSION" "${FULL_VERSION##*.}"
    else
      bash scripts/vpn-notices.sh "$app/Contents/Resources/Licenses/App" ./cmd/tunvi-app
      # shellcheck source=macos/signing.sh
      source macos/signing.sh
      plutil -replace CFBundlePackageType -string APPL "$app/Contents/Info.plist"
      set_usage_descriptions "$app/Contents/Info.plist"
      codesign --force --options runtime --entitlements macos/Portable.entitlements --sign "${MACOS_IDENTITY:--}" "$app"
      codesign --verify --strict "$app"
    fi
    ditto -c -k --norsrc --noextattr --keepParent "$app" dist/Tunvi-macos.zip
    ;;
  windows)
    for arch in amd64 arm64; do
      if [[ ${TUNVI_VPN_PREVIEW:-0} == 1 ]]; then
        gogio -target windows -arch "$arch" -minsdk 10 -tags tunvi_windows_preview -o "$TMP/Tunvi.exe"
        bash scripts/windows-package.sh "$arch" "$TMP/Tunvi.exe" dist
      else
        gogio -target windows -arch "$arch" -minsdk 10 -o "dist/Tunvi-windows-$arch.exe"
      fi
    done
    ;;
  linux)
    arch=$(go env GOARCH) name="Tunvi-linux-$(go env GOARCH)"
    if [[ ${TUNVI_VPN_PREVIEW:-0} == 1 ]]; then name+=-preview; fi
    mkdir -p "$TMP/$name"
    go build -trimpath -ldflags "$LDFLAGS" -o "$TMP/$name/tunvi-app" ./cmd/tunvi-app
    cp cmd/tunvi-app/appicon.png "$TMP/$name/tunvi.png"
    cp internal/desktop/app.tunvi.desktop linux/Desktop.md "$TMP/$name/"
    targets=(./cmd/tunvi-app)
    if [[ ${TUNVI_VPN_PREVIEW:-0} == 1 ]]; then
      go build -trimpath -ldflags "$LDFLAGS" -o "$TMP/$name/tunvi-linux-helper" ./cmd/tunvi-linux-helper
      targets+=(./cmd/tunvi-linux-helper)
      cp -R linux "$TMP/$name/"
      cp scripts/linux-install-preview.sh internal/vpn/linux/README.md "$TMP/$name/"
    fi
    bash scripts/vpn-notices.sh "$TMP/$name/licenses" "${targets[@]}"
    cp LICENSE "$TMP/$name/"
    tar -czf "dist/$name.tar.gz" -C "$TMP" "$name"
    ;;
  android)
    gogio -target android -buildmode archive -arch arm64,arm,amd64 -minsdk 24 -targetsdk 36 \
      -o "$TMP/tunvi.aar"
    bash scripts/android-package.sh "$TMP" "$VERSION" "${FULL_VERSION##*.}"
    ;;
  *) sed -n '2,5p' "$0"; exit 1 ;;
esac

#!/usr/bin/env bash
# Finish packaging the universal VPN app before the caller creates its ZIP.
set -Eeuo pipefail
[[ $# == 3 ]] || { echo "Usage: $0 APP SHORT_VERSION BUILD_VERSION" >&2; exit 64; }
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=macos/signing.sh
source "$here/signing.sh"
[[ $(uname -s) == Darwin ]] || fail 'macOS and the macOS SDK are required.'
[[ -n ${MACOS_APP_PROFILE:-} && -n ${MACOS_EXTENSION_PROFILE:-} ]] ||
    fail 'Set MACOS_APP_PROFILE and MACOS_EXTENSION_PROFILE to separate Developer ID provisioning profiles.'
check_versions "$2" "$3"
app=$(cd "$1" && pwd -P)
info="$app/Contents/Info.plist"
host_id=io.github.honorens.tunvi
provider_id=$host_id.packet
provider="$app/Contents/Library/SystemExtensions/$provider_id.systemextension"
[[ $(plutil -extract CFBundleIdentifier raw -o - "$info") == "$host_id" ]] || fail 'Unexpected host bundle ID.'
exe=$(plutil -extract CFBundleExecutable raw -o - "$info")
[[ -n $exe && $exe != */* ]] || fail 'Invalid host bundle executable.'
xcrun lipo -verify_arch arm64 x86_64 "$app/Contents/MacOS/$exe" || fail 'Expected a universal Gio app.'

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
load_profile "$MACOS_APP_PROFILE" "$host_id" "$tmp"
group="$team.$host_id"
[[ $(profile_get Entitlements:com.apple.developer.system-extension.install) == true ]] ||
    fail 'The host provisioning profile does not authorize System Extension installation.'
minos=$(plutil -extract LSMinimumSystemVersion raw -o - "$here/PacketTunnel-Info.plist")
plutil -replace CFBundlePackageType -string APPL "$info"
plutil -replace CFBundleShortVersionString -string "$2" "$info"
plutil -replace CFBundleVersion -string "$3" "$info"
plutil -replace LSMinimumSystemVersion -string "$minos" "$info"
plutil -replace LSMultipleInstancesProhibited -bool YES "$info"
plutil -replace TunviPacketProviderIdentifier -string "$provider_id" "$info"
plutil -replace TunviPacketServiceGroup -string "$group" "$info"
set_usage_descriptions "$info"
cp "$MACOS_APP_PROFILE" "$app/Contents/embedded.provisionprofile"

bash "$here/build-packet.sh" "$app" "$MACOS_EXTENSION_PROFILE" "$2" "$3"
(
    cd "$(dirname "$here")"
    GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 bash scripts/vpn-notices.sh \
        "$app/Contents/Resources/Licenses/App" ./cmd/tunvi-app
    GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 bash scripts/vpn-notices.sh \
        "$app/Contents/Resources/Licenses/PacketTunnel" -tags=tunvi_packet ./cmd/tunvi-packet
)

entitlements="$tmp/App.entitlements"
cp "$here/App.entitlements" "$entitlements"
/usr/libexec/PlistBuddy \
    -c "Set :com.apple.application-identifier $app_identifier" \
    -c "Set :com.apple.developer.team-identifier $team" \
    -c "Set :com.apple.security.application-groups:0 $group" \
    "$entitlements" >/dev/null
sign_bundle "$app" "$entitlements" "$host_id"
codesign --verify --deep --strict "$app" # Verification only: both bundles were signed inside out.
[[ -d $provider ]] || fail 'The signed packet provider is missing from the app.'

if [[ -n ${MACOS_NOTARY_PROFILE:-} ]]; then
    ditto -c -k --keepParent "$app" "$tmp/Tunvi.zip"
    xcrun notarytool submit "$tmp/Tunvi.zip" --keychain-profile "$MACOS_NOTARY_PROFILE" \
        --output-format plist --wait --timeout 10m > "$tmp/notary.plist"
    [[ $(plutil -extract status raw -o - "$tmp/notary.plist") == Accepted ]] ||
        fail 'Notarization was not accepted.'
    xcrun stapler staple "$app"
    xcrun stapler validate "$app"
    spctl --assess --type execute "$app"
else
    printf 'Signed VPN preview only. Set MACOS_NOTARY_PROFILE to notarize and assess before distribution.\n' >&2
fi

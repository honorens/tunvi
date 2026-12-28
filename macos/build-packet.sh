#!/usr/bin/env bash
# Embed a Developer ID signed .systemextension before the outer app is signed.
set -Eeuo pipefail
[[ $# == 4 ]] || { echo "Usage: $0 APP EXTENSION_PROFILE SHORT_VERSION BUILD_VERSION" >&2; exit 64; }
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=macos/signing.sh
source "$here/signing.sh"
[[ $(uname -s) == Darwin ]] || fail 'macOS and the macOS SDK are required.'
host_info="$1/Contents/Info.plist"
destination="$1/Contents/Library/SystemExtensions"
profile=$2
[[ -f $host_info && -f $profile ]] || fail 'Missing host Info.plist or extension provisioning profile.'
check_versions "$3" "$4"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
info_template="$here/PacketTunnel-Info.plist"
bundle_id=$(plutil -extract CFBundleIdentifier raw -o - "$info_template")
executable=$(plutil -extract CFBundleExecutable raw -o - "$info_template")
name="$bundle_id.systemextension"
[[ ! -e $destination/$name && ! -L $destination/$name ]] ||
    fail "Remove the previously embedded $name before rebuilding."

load_profile "$profile" "$bundle_id" "$tmp"
group="$team.io.github.honorens.tunvi"
[[ $(plutil -extract TunviPacketProviderIdentifier raw -o - "$host_info") == "$bundle_id" &&
   $(plutil -extract TunviPacketServiceGroup raw -o - "$host_info") == "$group" ]] ||
    fail 'The host provider ID or IPC group does not match the extension profile.'

bundle="$tmp/$name"
mkdir -p "$bundle/Contents/MacOS"
cp "$profile" "$bundle/Contents/embedded.provisionprofile"
info="$bundle/Contents/Info.plist"
cp "$info_template" "$info"
plutil -replace CFBundleShortVersionString -string "$3" "$info"
plutil -replace CFBundleVersion -string "$4" "$info"
plutil -replace NetworkExtension.NEMachServiceName -string "$group.packet" "$info"

entitlements="$tmp/PacketTunnel.entitlements"
cp "$here/PacketTunnel.entitlements" "$entitlements"
# PlistBuddy keeps literal periods in entitlement keys.
/usr/libexec/PlistBuddy \
    -c "Set :com.apple.application-identifier $app_identifier" \
    -c "Set :com.apple.developer.team-identifier $team" \
    -c "Set :com.apple.security.application-groups:0 $group" \
    "$entitlements" >/dev/null

bash "$here/build-packet-executable.sh" "$bundle/Contents/MacOS/$executable"
sign_bundle "$bundle" "$entitlements" "$bundle_id"
mkdir -p "$destination"
mv "$bundle" "$destination/"

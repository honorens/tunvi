#!/usr/bin/env bash
# Shared macOS packaging helpers. Developer ID callers create and clean $tmp.

fail() { printf 'Tunvi macOS package: %s\n' "$*" >&2; exit 1; }

check_versions() {
    [[ $1 =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && $2 =~ ^[0-9]+(\.[0-9]+){0,2}$ ]] ||
        fail 'Expected a three-component short version and a one- to three-component build version.'
}

set_usage_descriptions() {
    plutil -replace NSCameraUsageDescription -string \
        'Scan a Tunvi server QR code with the camera. Tunvi does not save camera images.' "$1"
    plutil -replace NSMicrophoneUsageDescription -string \
        'Listen for a Tunvi invite. Tunvi does not save microphone recordings.' "$1"
    plutil -replace NSLocalNetworkUsageDescription -string \
        'Find the device that shares a Tunvi connection with you, or a server in your own network.' "$1"
}

profile_get() { /usr/libexec/PlistBuddy -c "Print :$1" "$decoded_profile" 2>/dev/null; }

profile_allows() {
    local i=0 entry
    while entry=$(profile_get "Entitlements:$1:$i"); do
        [[ $entry != "$2" ]] || return 0
        i=$((i + 1))
    done
    return 1
}

load_profile() {
    local profile=$1 bundle_id=$2 work=$3 identity=${MACOS_IDENTITY:-}
    local prefix expires identities identity_line identity_sha line sha cert_name authorized i cert hash
    [[ -f $profile ]] || fail "Missing Developer ID provisioning profile for $bundle_id."
    [[ -n $identity && $identity != - ]] || fail 'Set MACOS_IDENTITY to a Developer ID Application identity.'
    decoded_profile="$work/$bundle_id.profile.plist"
    security cms -D -i "$profile" -o "$decoded_profile" ||
        fail "Cannot decode the provisioning profile for $bundle_id."
    expires=$(plutil -extract ExpirationDate raw -expect date -o - "$decoded_profile") ||
        fail "Missing expiration date in the provisioning profile for $bundle_id."
    [[ $expires > $(date -u '+%Y-%m-%dT%H:%M:%SZ') ]] || fail "The provisioning profile for $bundle_id has expired."
    [[ $(profile_get ProvisionsAllDevices) == true ]] ||
        fail "The provisioning profile for $bundle_id is not a Developer ID distribution profile."
    prefix=$(profile_get ApplicationIdentifierPrefix:0) || fail "Missing App Identifier Prefix for $bundle_id."
    team=$(profile_get TeamIdentifier:0) || fail "Missing Team Identifier for $bundle_id."
    [[ $team =~ ^[A-Z0-9]{10}$ && $prefix =~ ^[A-Z0-9]{10}$ ]] ||
        fail 'Invalid team or application identifier prefix.'
    app_identifier="$prefix.$bundle_id"
    [[ $(profile_get Entitlements:com.apple.application-identifier) == "$app_identifier" &&
       $(profile_get Entitlements:com.apple.developer.team-identifier) == "$team" ]] ||
        fail "The provisioning profile does not match the App ID and team for $bundle_id."
    profile_allows com.apple.developer.networking.networkextension packet-tunnel-provider-systemextension ||
        fail "The provisioning profile for $bundle_id does not authorize a Developer ID packet tunnel provider."

    identities=$(security find-identity -v -p codesigning)
    identity_line='^[[:blank:]]*[0-9]+\)[[:blank:]]+([0-9A-Fa-f]{40})[[:blank:]]+"(Developer ID Application: .+)"$'
    identity_sha=$(printf '%s' "$identity" | tr '[:lower:]' '[:upper:]')
    fingerprint=
    while IFS= read -r line; do
        line=${line%$'\r'}
        if [[ $line =~ $identity_line ]]; then
            sha=${BASH_REMATCH[1]}
            cert_name=${BASH_REMATCH[2]}
            if [[ $cert_name == *" ($team)" && ( $identity == "$cert_name" || $identity_sha == "$sha" ) ]]; then
                [[ -z $fingerprint ]] || fail 'Developer ID identity is ambiguous; use its SHA-1 selector.'
                fingerprint=$sha
            fi
        fi
    done <<< "$identities"
    [[ -n $fingerprint ]] || fail 'No valid matching Developer ID Application identity in the Keychain.'

    authorized=false
    i=0
    while cert=$(plutil -extract "DeveloperCertificates.$i" raw -expect data -o - "$decoded_profile" 2>/dev/null); do
        hash=$(printf '%s' "$cert" | base64 -D | shasum -a 1 | cut -d ' ' -f 1 | tr '[:lower:]' '[:upper:]')
        if [[ $hash == "$fingerprint" ]]; then
            authorized=true
            break
        fi
        i=$((i + 1))
    done
    [[ $authorized == true ]] || fail "The selected certificate is not authorized for $bundle_id."
}

sign_bundle() {
    local bundle=$1 entitlements=$2 identifier=$3
    codesign --force --options runtime --timestamp --entitlements "$entitlements" --sign "$fingerprint" "$bundle"
    codesign --verify --strict --test-requirement \
        "=anchor apple generic and identifier \"$identifier\" and certificate 1[field.1.2.840.113635.100.6.2.6] exists and certificate leaf[field.1.2.840.113635.100.6.1.13] exists and certificate leaf[subject.OU] = \"$team\"" \
        "$bundle"
}

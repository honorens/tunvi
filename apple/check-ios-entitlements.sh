#!/bin/sh
# Verify the effective entitlements of a signed iOS build without displaying
# any identities, provisioning details, or credentials. This cannot establish
# that the VPN works on a device.
set -eu
if [ "$#" -ne 1 ]; then
    echo "Usage: sh apple/check-ios-entitlements.sh path/to/Tunvi.app" >&2
    exit 64
fi

app=$1
extension=$app/PlugIns/TunviPacketTunnel.appex
work=$(mktemp -d "${TMPDIR:-/tmp}/tunvi-entitlements.XXXXXX")
trap 'rm -rf "$work"' EXIT

inspect() {
    label=$1
    bundle=$2
    if ! codesign --verify --strict "$bundle" >/dev/null 2>&1 ||
       ! codesign --display --xml --entitlements - "$bundle" > "$work/$label.entitlements" 2>/dev/null ||
       ! security cms -D -i "$bundle/embedded.mobileprovision" > "$work/$label.profile" 2>/dev/null; then
        echo "$label is missing a valid signature or embedded provisioning profile." >&2
        exit 1
    fi
}

inspect app "$app"
inspect extension "$extension"
python3 - "$work" "$app" "$extension" <<'PY'
import plistlib
import re
import sys
from datetime import datetime, timezone
from pathlib import Path

def load(path):
    with path.open("rb") as source:
        return plistlib.load(source)

def require(condition, message):
    if not condition:
        raise ValueError(message)

def permits(entitlements, value):
    return any(value == item or (item.endswith("*") and value.startswith(item[:-1]))
               for item in entitlements.get("keychain-access-groups", []))

work = Path(sys.argv[1])
group = None
profile_group = None
try:
    for label, bundle in zip(("app", "extension"), sys.argv[2:]):
        signed = load(work / (label + ".entitlements"))
        profile = load(work / (label + ".profile"))
        provisioned = profile["Entitlements"]
        info = load(Path(bundle) / "Info.plist")
        identifier = "io.github.honorens.tunvi" + (".packet" if label == "extension" else "")
        require(info["CFBundleIdentifier"] == identifier, f"Unexpected {label} bundle identifier.")
        expires = profile["ExpirationDate"].replace(tzinfo=timezone.utc)
        require(expires > datetime.now(timezone.utc), f"The {label} provisioning profile has expired.")
        for entitlements in (signed, provisioned):
            require("packet-tunnel-provider" in entitlements.get(
                "com.apple.developer.networking.networkextension", []
            ), f"{label} does not have both signed and provisioned Packet Tunnel capability.")
        value = info.get("TunviKeychainAccessGroup", "")
        require(re.fullmatch(r"[A-Z0-9]{10}\.io\.github\.honorens\.tunvi\.vpn", value),
                f"{label} has no expanded shared Keychain access group.")
        app_id = value.split(".", 1)[0] + "." + identifier
        require(all(e.get("application-identifier") == app_id for e in (signed, provisioned)),
                f"The {label} signature and provisioning profile must use its explicit App ID.")
        require(value in signed.get("keychain-access-groups", []),
                f"{label} Info.plist does not match its signed Keychain access group.")
        require(permits(provisioned, value),
                f"{label} provisioning does not permit the shared Keychain access group.")
        require(group is None or group == value, "The two Keychain access groups differ.")
        group = value
        if label == "app":
            require(info.get("TunviPacketProviderIdentifier") == identifier + ".packet",
                    "The app does not reference the signed Packet Tunnel.")
            profile_group = info.get("TunviProfileAccessGroup", "")
            require(profile_group == value.removesuffix(".vpn") + ".profiles",
                    "The app has no expanded private profile access group.")
            require(profile_group in signed.get("keychain-access-groups", []) and
                    permits(provisioned, profile_group),
                    "The app does not have signed and provisioned access to the profile vault.")
        else:
            require(not permits(signed, profile_group), "The extension must not have access to the profile vault.")
except ValueError as error:
    sys.exit(str(error))
except (OSError, TypeError, KeyError, AttributeError):
    sys.exit("Could not read the signed entitlement, provisioning, or Info.plist data.")

print("The iOS app and Packet Tunnel have matching, provisioned capabilities and Keychain access.")
PY

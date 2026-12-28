# Apple Packet Tunnel

The iOS XcodeGen project embeds `TunviPacketTunnel.appex` without changing the
Gio host. `TunviVPN.h` is the app-side bridge to the Go VPN driver.
`TunviPacket.h` is the extension-side bridge to the in-process Go packet
engine archive (`cmd/tunvi-packet`). Both use `internal/vpn` for state and
diagnostic codes. This is a strict tunnel only: Apple platform exceptions
still apply, and the current IPv4-only engine blocks, rather than bypasses,
IPv6 traffic.

Before installing tunnel DNS, the provider resolves only the server's
hostname through Apple's DNS service scoped to the selected physical
interface. It does not substitute a public bootstrap resolver, or fall
back to an unscoped request. The resulting IPv4 address is pinned until
disconnect: a network handover rebinds the transport and re-verifies the
packet path without another physical DNS request. If the pinned endpoint
is no longer usable, a fresh connect is needed.

The manager recognizes exactly one profile by its provider bundle ID and
Tunvi owner marker. Preferences and start options contain a random attempt
ID and a startup deadline, never the profile link. The link is a
device-only, non-synchronizing item in the shared Keychain group. The
provider consumes it after startup verification, or either process revokes
it during rollback. It stays in provider memory only as long as required to
re-establish the engine on a new network. A tunnel cannot be started from
Settings alone without a new handoff from Tunvi.

Before installing on a device, verify that the signed app and nested
extension each have `packet-tunnel-provider` and an identical expanded
`keychain-access-groups` entry, and that both expanded Info.plist values
match that signed group. Run
`sh apple/check-ios-entitlements.sh path/to/Tunvi.app` to check this without
displaying signing identities. The original app-only provisioning profile is
not sufficient. On an authorized device, check grant/denial, cancellation
during approval, an independently verified connection, disconnect and
credential removal, switching uplinks, and reopening the app while the
VPN is still up. Use a test profile and keep it out of build and device logs.

The profile vault (`TunviProfile.h`) stores one explicitly remembered
profile in a separate app-only, when-unlocked, device-only Keychain group.
The packet extension cannot read it. Files and camera imports scan in
memory with Vision and return a candidate to Go for full validation.
Camera import uses a photo the user confirms, not continuous scanning.
Neither import saves an image or remembers the profile automatically.

The Objective-C provider is shared-ready, but the existing macOS packaging
does not install it. A Developer ID channel requires a separately signed
`.systemextension` under `Contents/Library/SystemExtensions`, the
`packet-tunnel-provider-systemextension` entitlement and provisioning for
that channel, a system-extension entry point calling
`startSystemExtensionMode`, and host activation/approval through
`OSSystemExtensionRequest` before VPN setup (TN3134). An iOS `.appex` is
not a substitute for that channel.

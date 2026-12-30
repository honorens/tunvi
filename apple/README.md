# Apple Packet Tunnel

The full iOS project (`make ios`) embeds `TunviPacketTunnel.appex` without
changing the Gio host. Use this build to connect directly from Tunvi. The
Server-only project (`make ios-server`) does not embed the extension and cannot
start a VPN connection.

`cmd/tunvi-app/TunviVPN.h` is the app-side bridge to the Go VPN driver.
The Apple app-side Objective-C sources live with that command so Go's cgo
build cache sees native source changes on macOS. iOS links those sources
through Xcode.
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
Tunvi owner marker. The preferences and start options identify the attempt;
the start options also carry a monotonic startup deadline, never the profile
link. On iOS the link is a device-only, non-synchronizing item in the shared Keychain group. The
provider consumes it after startup verification, or either process revokes
it during rollback. It stays in provider memory only as long as required to
re-establish the engine on a new network. A tunnel cannot be started from
Settings alone without a new handoff from Tunvi, except with *Connect when the device starts* on iOS:
the provider then leaves the item in the Keychain, and the app turns on Connect On Demand after the
first verified connection. A disconnect in Tunvi first turns it off, then deletes the item.

With the kill switch the provider answers a failed engine or probe by starting the engine again
instead of ending the tunnel. `includeAllNetworks` keeps traffic off the physical network meanwhile.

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

The server vault (`TunviProfile.h`) stores the server list in a separate
app-only, when-unlocked, device-only Keychain group.
The packet extension cannot read it. The iOS file picker scans saved
images in memory with Vision and sends a candidate to Go for validation.
On iOS and macOS, the QR button pulls live grayscale frames from
AVFoundation into the app's viewfinder. The app asks for camera access
only when requested and stops capture when the viewfinder closes or the
app leaves the foreground. Camera frames stay in memory; neither import
saves images or starts the VPN.

The macOS Developer ID channel uses the same Objective-C packet provider
but a different bundle, entitlement, activation flow and credential handoff.
See [the macOS packaging and verification instructions](../macos/README.md).

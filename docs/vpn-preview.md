# Embedded VPN development preview

The Android package includes a preview of the built-in client. The
[Windows](../internal/vpn/windows/README.md) app contains one as well, and installs its
service after a question for an administrator. On macOS and Linux the portable app can import
QR images, set up servers and export profiles without administrative privileges; a real system
tunnel needs a separately installed owner. See [macOS](../macos/README.md) and
[Linux](../internal/vpn/linux/README.md) for requirements and limitations.
The [architecture decision](adr/0001-embedded-vpn.md) lists the privilege
boundaries and per-platform acceptance gates.

## Android

On a development machine with Android SDK 36, a recent NDK and Java 17 or
newer, run `make package-android` for the release host or
`TUNVI_VPN_PREVIEW=1 make package-android` to build
`dist/Tunvi-android-preview.apk`. The existing packaging script builds a Gio
AAR, the Gradle host, and its unit tests. This debug APK uses the separate
`io.github.honorens.tunvi.preview` identifier; it does not upgrade an installed
stable Tunvi. It includes the packet engine without requiring another VPN
app. Use test profiles and a controlled endpoint only.

## iOS / iPadOS

`make ios` generates the Full project (`ios/Tunvi.xcodeproj`). The app and
embedded Network Extension must both be signed by an eligible Apple development
team with the Packet Tunnel capability and shared VPN Keychain access group.
Personal Teams cannot provision Packet Tunnel. An unsigned iPhoneOS build checks
compilation only. See the [Apple build notes](../apple/README.md) for signed
entitlement verification. Complete Apple's VPN review and encryption
export-compliance requirements before distributing a signed Full build.

For server setup and profile management without a built-in VPN, use
`make ios-server` and open `ios/TunviServer.xcodeproj`. This flavor has no
embedded extension and can use ordinary Personal Team automatic signing where
available. Both flavors use scheme `Tunvi`, the same bundle ID, and the same
profile Keychain group, so they replace rather than coexist with each other on
the device. To preserve access to saved profiles, use the original signing team
and app identifier prefix. See [development setup](development.md#ios--ipados-builds).

## Connecting

On the completed setup screen, the power icon uses the link just issued by
the installer. For a server set up elsewhere, press the plus, scan a code or
paste the link, then press power. Importing does not run SSH or start a VPN.
Treat the source link and QR as credentials.

Only strict routing is available in the preview. TCP, UDP and DNS are intended
to use the VPN, with IPv6 captured and dropped. The native owner uses the
underlying network to resolve the VPS and bind the engine's endpoint socket.
Android uses Cloudflare IPv4 DNS through the tunnel, and sends a DNS query for
the reserved `invalid.` name to verify the path in both directions. The
server's `BLOCK_RU` policy still applies; the preview does not bypass blocked
sites. Vision's upstream UDP/443 rejection is retained. No telemetry is sent.

These are intended safeguards, not a documented always-on kill switch.
After disconnect or terminal failure the OS routes normally again. No
platform should be treated as release-ready without the signed package,
permission flow, separate-app traffic, both IP families, recovery, and
profile retention checks described in the ADR.

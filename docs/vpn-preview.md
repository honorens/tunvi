# Embedded VPN development preview

The Android package includes a preview of the built-in client. On desktop the
portable app can import QR images, set up servers and export profiles without
administrative privileges. A real system tunnel needs a separately installed
owner. See [macOS](../macos/README.md), [Linux](../internal/vpn/linux/README.md)
and [Windows](../internal/vpn/windows/README.md) for requirements and limitations.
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

The app and the embedded Network Extension must both be signed by an eligible
Apple development team with the Packet Tunnel capability and shared Keychain
access group. Personal Teams cannot provision these entitlements. An unsigned
iPhoneOS build checks compilation only. See [Apple build notes](../apple/README.md).
Complete Apple's VPN review and encryption export-compliance requirements
before distributing a signed build.

## Connecting

On the completed setup screen, the power icon uses the link just issued by
the installer. For a server set up elsewhere, press the QR symbol, scan a code or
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

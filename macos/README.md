# Tunvi on macOS

The VPN host supports macOS 13 and later on arm64 and x86_64. It activates
the embedded Network Extension system extension with `OSSystemExtensionRequest`
before creating VPN preferences. Install the app in `/Applications`.
Approve Tunvi's system extension in System Settings when macOS asks, then
approve the VPN configuration. If activation requires a reboot, Tunvi does
not attempt to start the tunnel; reboot and try again. Canceling during
system extension approval withdraws the VPN attempt, not the operating
system's independent installation request.

The app verifies its Developer ID signature, required signed entitlements,
and embedded provider before exposing the VPN. The ordinary ad-hoc build
does not offer native VPN, but both packaged builds can scan QR codes with
a camera. They include the camera usage description and camera entitlement.
A bare `make app` executable has no bundled usage description; use
`make package-macos` for camera access or choose a saved QR photo instead.
Even an enabled extension is not a connected VPN: Tunvi checks the on-path
probe via the live provider session.

## Credential handoff

System extensions run in a global context ([TN3134]). A user's
Data Protection Keychain is scoped to the login context ([TN3137]), so it
is not shared with the extension. The host separately keeps its server list, encrypted with a
key in the user's Keychain. To start a tunnel it hands the selected profile
to the activated provider through the documented
[`NEMachServiceName`][FilteringNetworkTraffic] Mach service. The group uses
Apple's macOS Team ID form: `<TEAM>.io.github.honorens.tunvi`, with `.packet`
appended for the service. Tunvi uses the group for IPC, not shared files.

The named connection exchanges no credentials. The app requires the exact
Developer ID team and provider signing identifier on the reply that supplies
a process-bound, anonymous XPC endpoint. The provider requires the exact
matching host identity on both listeners. The anonymous connection accepts
one bounded stage or revoke request. Profiles age out of memory within 50
seconds if not claimed. A claim is single-use, tied to an attempt UUID,
and must still be unrevoked when the provider verifies the packet path.
Preferences and start options contain only routing settings, an ownership
marker, the UUID and a monotonic deadline, never the share link. A VPN
cannot start from System Settings without a new handoff.

## Package and verify

After building and combining the two Gio app slices, and before creating
the ZIP, run:

```sh
MACOS_IDENTITY='Developer ID Application: … (TEAMID)' \
MACOS_APP_PROFILE=/path/to/host.provisionprofile \
MACOS_EXTENSION_PROFILE=/path/to/provider.provisionprofile \
MACOS_NOTARY_PROFILE=tunvi-notary \
  bash macos/package.sh "$app" "$short_version" "$build_version"
```

Use the exact certificate name or its SHA-1 selector. Use two distinct
Developer ID profiles and an increasing, one- to three-component numeric
build version. The builder checks provisioning and certificate selection,
embeds the signed universal `io.github.honorens.tunvi.packet.systemextension`,
adds dependency notices, then signs and verifies the outer app. With a
`notarytool` Keychain profile it notarizes, staples and assesses the app.
Without `MACOS_NOTARY_PROFILE` the result is for local signed preview only.
Archive with `ditto -c -k --keepParent`, preserving the bundle.

`bash macos/build-packet-executable.sh OUTPUT` only links the two packet
engine slices. It does not sign, package or activate them. Focused credential
state tests can run on a Mac without signing credentials:

```sh
xcrun clang -fobjc-arc -fmodules -framework Foundation -framework Security \
  macos/CredentialIPCTests.m -o /path/to/test-output
/path/to/test-output
```

Before distribution, exercise the signed, notarized app installed in
`/Applications`: first approval and denial, cancel during approval and startup,
verified connect and disconnect, network handover, active-session resume
after reopening the host, and an update with increasing bundle versions.
Verify IPv4 TCP/UDP/DNS egress, IPv6 blocking, and DNS/route cleanup on real
hardware. Neither the signing wrapper nor the focused tests verifies these.

[TN3134]: https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment
[TN3137]: https://developer.apple.com/documentation/technotes/tn3137-on-mac-keychains
[FilteringNetworkTraffic]: https://developer.apple.com/documentation/networkextension/filtering-network-traffic

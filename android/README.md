# Android host

This Gradle application embeds the unmodified `gogio -target android -buildmode archive`
output. Use `android/gradlew -p android -PgioAar=/absolute/path/tunvi.aar assembleRelease`
for the unsigned APK under `android/build/outputs/apk/release/`, or `assembleDebug`
for a debug-signed APK. `-PversionName` and `-PversionCode` set release version
metadata. The default compile SDK is 36; `-PcompileSdk=37.2` selects a locally
installed newer SDK without changing the target. Package identity remains
`io.github.honorens.tunvi`.

`org.gioui.TunviActivity` hosts `GioView` and forwards Android lifecycle and
activity results. The static JNI-facing methods in `app.tunvi.AndroidHost` use
the registered Activity for user-triggered VPN consent and the document picker.
Saved profiles use AndroidKeyStore; they are not loaded by the service and never
cause automatic connection. The picker accepts bounded UTF-8 text and QR images.
Camera import delegates a photo to the system camera using a temporary private
file and decodes it with ZXing; the app does not hold camera permission. The UI
polls `takeImportedProfile()` for one result: `null` means no result, an empty
string means cancellation, `"!"` means import failure, and all links still need
Go profile validation. Non-strict routing is not implemented.

`app.tunvi.TunviVpnService` owns the tunnel in `:vpn`. Its private provider
coordinates consent, handoff, cancellation and status independently of the UI
process without persisting credentials. The native library is loaded without
starting Gio's Go main function. Always-on and service auto-restart are disabled.

The service installs unexcluded IPv4 and IPv6 default routes before the native
engine runs. IPv6 packets are discarded by native code. DNS bootstrap uses only
the selected non-VPN Android `Network`; all engine transport sockets are
protected from the TUN and bound to that same network. The readiness/health
probe uses `bindProbeSocket` instead, binding to the current VPN with both
Tunvi TUN addresses, routes, and DNS present. The native probe must correlate
its DNS traffic with the tunnel FD, not merely receive a reply. The service
keeps its strict TUN while recovering; terminal failure or an explicit stop
removes the TUN. This is not an Android lockdown or always-on kill switch.

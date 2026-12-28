# Android host

`make package-android` embeds the unmodified `gogio -target android -buildmode archive`
output in `dist/Tunvi-android.apk`. Both variants launch `org.gioui.TunviActivity`.
The release retains package ID `io.github.honorens.tunvi` and the previous signing certificate when
`ANDROID_KEYSTORE` and `GOGIO_SIGNPASS` are supplied. Local non-tag builds
without those variables use the SDK debug certificate on the non-debuggable
release variant. Tag packaging requires a keystore. Use `TUNVI_VPN_PREVIEW=1`
for the separate, debug-signed `dist/Tunvi-android-preview.apk` with app ID
`io.github.honorens.tunvi.preview` and its existing launcher. Never install an
APK signed with a different key over the stable app.

Both APKs include pinned Go and Android dependency notices in `assets/licenses/`.
Use JDK 21, SDK platform 36, build-tools 36.0.0, and an Android NDK. For
development against an existing AAR, run `android/gradlew -p android
-PgioAar=/absolute/path/tunvi.aar assembleDebug`; add `-PvpnPreview=true` to
select the preview identity. `assembleRelease` alone produces an unsigned APK
unless `-PandroidDebugSigning=true` is supplied. `-PversionName` and
`-PversionCode` set metadata. `-PcompileSdk=37.2` selects a locally installed
newer SDK without changing the target.

`org.gioui.TunviActivity` hosts `GioView` and forwards Android lifecycle and
activity results. The static JNI-facing methods in `app.tunvi.AndroidHost` use
the registered Activity for user-triggered VPN consent and the document picker.
Saved profiles use AndroidKeyStore; they are not loaded by the service and never
cause automatic connection. The system file picker accepts bounded UTF-8 text
and QR images, including photos.
Camera import delegates a photo to the system camera using a temporary private
file and decodes it with ZXing; the app does not hold camera permission. The UI
polls `takeImportedProfile(request)` for that import's UTF-8 result. Cancellation
or timeout invalidates the request, revokes any camera URI grants, and discards
the temporary capture. An imported link still needs Go profile validation;
scanning does not save a profile or start the VPN. Non-strict routing is not
implemented.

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

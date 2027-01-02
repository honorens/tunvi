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

`org.gioui.TunviActivity` hosts `GioView` and forwards Android lifecycle,
activity results, and permission results. Cold and warm `tunvi://open/#…`
activations pass the original URI over JNI for Go validation and never start
the VPN. The static JNI-facing methods in `app.tunvi.AndroidHost` use the
registered Activity for user-triggered VPN consent and document pickers.
The server list is encrypted with an AndroidKeyStore key. The service reads it only to start the
selected server without the app: for the always-on VPN of Android, after a restart of the device if
`VpnProtection` has enabled `BootReceiver`, and after Android has killed its process. The system file picker accepts bounded UTF-8 text,
PNG/JPEG/WebP QR images, and WAV audio. Android samples images before decoding
their QR codes; Go validates the resulting link or WAV data. The live
viewfinder uses Camera2 after checking `CAMERA` permission;
only an explicit permission request can show the Android prompt. It prefers a
rear camera, passes upright grayscale frames to Gio at about 10 fps, and decodes
QR codes in Go. Frames stay in memory; no external camera UI or photo file is
used. Capture releases the camera on pause or cancellation and resumes on the
same Activity only while the scan is still active. An imported or scanned link
still needs Go profile validation; scanning does not start the VPN. Non-strict routing is not implemented.

Audio listening uses a bounded stream of 48 kHz mono signed 16-bit
little-endian PCM after runtime `RECORD_AUDIO` approval. Pausing the
Activity or canceling the import releases the recorder. Android plays WAV
invites from memory using `MediaPlayer`; audio playback stops on pause or
focus loss. The system create-document picker saves WAV invites only where
the user chooses. Invite audio and links contain the connection credentials.

`app.tunvi.TunviVpnService` owns the tunnel in `:vpn`. Its private provider
coordinates consent, handoff, cancellation and status independently of the UI
process without persisting credentials. The native library is loaded without
starting Gio's Go main function.

The service installs unexcluded IPv4 and IPv6 default routes before the native
engine runs. IPv6 packets are discarded by native code. DNS bootstrap uses only
the selected non-VPN Android `Network`; all engine transport sockets are
protected from the TUN and bound to that same network. A network without IPv4 is
usable as well if Android translates it (NAT64, known from Android 11 on). The readiness/health
probe uses `bindProbeSocket` instead, binding to the current VPN with both
Tunvi TUN addresses, routes, and DNS present. The native probe must correlate
its DNS traffic with the tunnel FD, not merely receive a reply. The service
keeps its strict TUN while recovering. With the kill switch it does so until an explicit stop,
once the tunnel has been verified, and from the beginning for a start without the app; retries
slow down to one in 30 seconds, and another network starts one at once. Without the kill switch a
failure removes the TUN after 32 seconds. If the process dies, the TUN is gone until the next one
establishes it; only the lockdown mode of Android closes this gap. MIUI and similar systems reject
service restarts and boot broadcasts without their *Autostart* permission, so the control provider
also resumes a wanted tunnel when the app asks for its status.

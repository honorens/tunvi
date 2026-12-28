# Real preview VPN consent smoke test

Run only in a coordinated device window on a real Android device. The test
refuses to target anything except `io.github.honorens.tunvi.preview`. Confirm
that the device has no active or always-on VPN before using an allow mode; the
test refuses any other VPN visible to its UID, but other users' networks may
not be visible to Android's app APIs. Do not uninstall apps, reset app data, or
change device settings to run this test.

Install the preview and its instrumentation APK, with `AAR` pointing to a
current gogio archive containing the Android VPN JNI runtime:

```sh
export ANDROID_SERIAL="$(device id Android)"
android/gradlew -p android -PvpnPreview=true -PgioAar="$AAR" installDebug installDebugAndroidTest
```

Use a synthetic link produced by `setup.sh` and retain it in an already-private
file on the host. The file must contain one UTF-8 link terminated by `LF`. For a
full probe the fixture DNS name must resolve to the LAN server's IPv4 address
from the phone's existing underlying network, its VLESS transport must be
reachable, and the server must be able to forward the tunneled UDP DNS probe.

Choose a nonsecret nonce with `openssl rand -hex 16` and use the same value
for `NONCE` in both terminals. Both terminals use the same `ANDROID_SERIAL`.
Start this in the first terminal:

```sh
PKG=io.github.honorens.tunvi.preview
# vpnMode=deny checks denial only; start/allow first check denial, then approve.
adb shell am instrument -w \
  -e class app.tunvi.VpnConsentSmokeTest \
  -e vpnMode deny -e vpnFifoId "$NONCE" \
  "$PKG.test/androidx.test.runner.AndroidJUnitRunner"
```

Within 60 seconds, stream the fixture from the second terminal. The test runner
creates and opens the `0600` FIFO in the preview's private cache. Non-PTY stdin
avoids shell echo; only the nonsecret FIFO name is in the command line.

```sh
PKG=io.github.honorens.tunvi.preview
case "$NONCE" in ''|*[!a-f0-9]*) exit 2 ;; esac
[ "${#NONCE}" -eq 32 ] || exit 2
adb shell -T "run-as $PKG sh -c 'f=cache/vpn-smoke-$NONCE.fifo; i=0;
  while [ ! -p \"\$f\" ]; do
    i=\$((i+1)); [ \"\$i\" -lt 45 ] || exit 2; sleep 1;
  done;
  exec cat > \"\$f\"'" < "$LINK_FILE"
```

There is no credential in instrumentation arguments, shell arguments, test
assertions, screenshots, or on-device regular files. The link is kept in test
memory and submitted via `AndroidHost`; this is not a test of the Gio text
editor, Android's file picker, or profile persistence. The test launches the
real Gio Activity, clicks the real Android VPN dialog by the system resource
ID, and verifies authoritative preview status as the same app UID. An OEM
dialog without standard IDs fails rather than clicking guessed coordinates. If
the device blocks `run-as` or access to the private FIFO, the smoke test cannot
run on that device with this transport.

Modes:

- `deny`: system Cancel must report permission denied with no VPN network.
- `start`: after denial, approve and observe the actual preview IPv4/IPv6
  default routes. This is intentionally **not** a readiness test.
- `allow`: after denial, approve and require both those routes and the
  runtime's verified Connected state. Failure reports only the packed status.

Allow modes stop the owned preview connection and verify that its TUN is gone,
including cleanup after assertion failures. Approval can leave the preview app
authorized in Android after stop. The harness does not revoke authorization or
reset device/app data; repeat dialog testing requires a device where the
preview is not already authorized. Prefer running `allow` last.

#!/usr/bin/env bash
# Package an Android Gio archive in the stable or preview VPN host.
# Run from the repository root. Arguments: absolute work directory (with
# tunvi.aar), version name and numeric version code.
set -Eeuo pipefail
work=${1:?absolute work directory required}
version=${2:?version name required}
code=${3:?version code required}
sdk=${ANDROID_HOME:?ANDROID_HOME must point to the Android SDK}
tools="$sdk/build-tools/36.0.0"
for tool in aapt2 apksigner zipalign; do
  [[ -x "$tools/$tool" ]] || { echo "Install Android SDK build-tools;36.0.0" >&2; exit 1; }
done
[[ -f "$work/tunvi.aar" ]] || { echo "Missing Gio AAR: $work/tunvi.aar" >&2; exit 1; }

id=io.github.honorens.tunvi
variant=release
output=dist/Tunvi-android.apk
sign_key=
args=()
tasks=(assembleRelease)
if [[ ${TUNVI_VPN_PREVIEW:-0} == 1 ]]; then
  id=$id.preview
  variant=debug
  output=dist/Tunvi-android-preview.apk
  tasks=(assembleDebug assembleDebugAndroidTest testDebugUnitTest)
  args+=(-PvpnPreview=true)
elif [[ -n ${ANDROID_KEYSTORE:-} ]]; then
  sign_key=$ANDROID_KEYSTORE
  [[ -f "$sign_key" ]] || { echo "Android release keystore not found" >&2; exit 1; }
  : "${GOGIO_SIGNPASS:?set GOGIO_SIGNPASS to the Android release keystore password}"
  export GOGIO_SIGNPASS
elif [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
  echo "Tagged Android releases must use the existing ANDROID_KEYSTORE" >&2
  exit 1
else
  # Keep the local debug certificate, but package a non-debuggable stable host.
  args+=(-PandroidDebugSigning=true)
fi

notices="$work/assets/licenses"
mkdir -p "$notices" dist
for arch in arm64 arm amd64; do
  target="$work/notices-$arch"
  GOOS=android GOARCH=$arch CGO_ENABLED=1 bash scripts/vpn-notices.sh "$target" ./cmd/tunvi-app
  # Go modules in the module cache are read-only. Later ABIs can share
  # license paths, so allow replacement in this private staging tree.
  cp -Rf "$target/." "$notices/"
done
awk '!seen[$0]++' "$work"/notices-{arm64,arm,amd64}/SOURCES.txt > "$notices/SOURCES.txt"

android/gradlew -p android "${args[@]+"${args[@]}"}" "-PgioAar=$work/tunvi.aar" \
  "-PvpnNotices=$work/assets" "-PversionName=$version" "-PversionCode=$code" "${tasks[@]}"

apk="android/build/outputs/apk/$variant/Tunvi-$variant.apk"
staged="$work/verified.apk"
if [[ -n "$sign_key" ]]; then
  # apksigner selects the sole signing key as gogio did. Pass the password
  # by environment variable so neither it nor the key contents enter logs.
  "$tools/apksigner" sign --ks "$sign_key" --ks-pass env:GOGIO_SIGNPASS \
    --v4-signing-enabled false --out "$staged" "${apk%.apk}-unsigned.apk"
else
  cp "$apk" "$staged"
fi

"$tools/apksigner" verify "$staged"
"$tools/zipalign" -c -P 16 4 "$staged"
badging=$("$tools/aapt2" dump badging "$staged")
expected="package: name='$id' versionCode='$code' versionName='$version' "
[[ "$badging" == "$expected"* ]] || { echo "Unexpected Android identity or version" >&2; exit 1; }
if [[ $variant == release && $badging == *application-debuggable* ]]; then
  echo "Stable Android APK must not be debuggable" >&2
  exit 1
fi
launcher=org.gioui.TunviActivity
[[ $variant != release ]] || launcher=org.gioui.GioActivity
grep -Fq "launchable-activity: name='$launcher'" <<< "$badging" \
  || { echo "Unexpected Android launcher activity" >&2; exit 1; }
contents=$(unzip -Z1 "$staged")
for entry in lib/{arm64-v8a,armeabi-v7a,x86_64}/libgio.so \
    assets/licenses/{Tunvi-LICENSE,SOURCES.txt,android/Apache-2.0.txt,android/SOURCES.txt,android/ZXing-NOTICE.txt}; do
  grep -Fxq "$entry" <<< "$contents" || { echo "Missing from Android APK: $entry" >&2; exit 1; }
done
mv -f "$staged" "$output"

# Development

```text
 install.sh ─ setup.sh ─ compose.yaml ─ caddy/ ─ guard/     runs on the server
      ▲
      │ embedded by embed.go
 internal/deploy     SSH, host keys, DNS check, progress    shared engine
      ▲        ▲
 cmd/tunvi   internal/gui ◀── cmd/tunvi-app ◀── ios/
 command     native window, drawn with Gio      Xcode host
 line
```

The GUI is plain Go drawn on the GPU by [Gio](https://gioui.org): no web view, no Electron.

| Command | What it does |
|---|---|
| `make lint` | gofmt, go vet, staticcheck, shellcheck, actionlint |
| `make test` | Go race tests, every screen rendered, and Python 3.9+ site ownership and rollback tests |
| `make e2e` | Docker tests: all server modes, standalone and shared installations over SSH |
| `make app` | run the graphical app |
| `make assets` | rebuild the bundled fonts, flags and icons after changing `internal/gui/locales`, the list of countries or `docs/images/icon.svg` |
| `make screenshots` | render the images in `docs/images/screens` |
| `make package-<target>` | release files in `dist/`: `cli`, `npm` (after `cli`), `macos`, `windows`, `linux`, `android` |
| `make ios` | generate `ios/Tunvi.xcodeproj` with the embedded Packet Tunnel |
| `make ios-server` | generate `ios/TunviServer.xcodeproj` without the Packet Tunnel |

Linux needs the packages in `.github/linux-packages.txt`, plus `zenity` at runtime for the
file picker. Live scanning uses V4L2 and the signed-in user's video-device permissions.
Windows uses Media Foundation and respects the desktop camera privacy setting.
On macOS use the packaged app for camera and microphone access; `make app` has no
privacy usage descriptions.
Android uses Camera2; both Apple hosts use AVFoundation. Hosts supply upright grayscale frames
to `internal/camera`, which decodes the viewfinder crop in memory. The preview, file picker
and clipboard all share the same profile validator. Live captures are not stored or uploaded.

`internal/invite` decodes connection files and a shared PCM WAV format. Native hosts
record at 48 kHz mono; the app does not need the microphone for file import. The sound
format is described in `modem.go`; its tests simulate speakers, clocks, noise, and echoes. `digits.go`
packs a profile into decimal digits with a check in every step.
`internal/nearby` hands a profile over in the local network: the sender listens on one TCP port,
the receiver tries the addresses of its own network, and both prove the six digits with CPace, so a
code cannot be guessed offline. The sender replaces a code after five wrong ones. Windows only receives,
because listening would open a firewall question. The
invitation landing page in `site/open` is served by `pages.yml`; the access link is
in the URL fragment, not sent in the HTTP request. The browser opens the native
`tunvi://` handler only after a tap. `tunnel.js` draws the tunnel of the app in a WebGL shader, and
`strings.js` holds the translations. To test the page: `node --test site/open/open.test.cjs`.

The tunnel is baked into images once per window size (`internal/gui/tunnel_bake.go`), and a frame
mostly copies rectangles from them. Keep it that way: in Gio every path, scaled image or stroke in a
frame needs its own stencil pass, which costs milliseconds on a budget phone. Check changes with
`go test ./internal/gui -run xxx -bench Frame`; the test binary also runs from `adb shell`.

A translation is one JSON file in `internal/gui/locales`, keyed by the English string. Tests check
that every language has the same strings and that the bundled fonts contain their characters.
`internal/country` recognizes a country in the name of a server. Its translated names come from the Unicode
CLDR. The flags are SVG upstream; `make assets` turns them into images, because Gio draws no SVG and
a path costs more per frame than a texture.

Android needs `ANDROID_HOME` with an NDK, platform 36 and build-tools 36.0.0, and Java 17+.
`TUNVI_VPN_PREVIEW=1 make package-android` builds the isolated Android host for device tests.
Use that same variable with `make package-linux` for the native VPN bundle, an
administrator-managed preview. See the [platform notes](vpn-preview.md) before installing.
`make package-windows` embeds the [VPN service](../internal/vpn/windows/README.md) in the app. On macOS the portable app is
the default; the [VPN build](../macos/README.md) needs separate provisioning profiles.

## iOS / iPadOS builds

Install XcodeGen (`brew install xcodegen`), then choose one project:

| Flavor | Generate and open | Signing and features |
|---|---|---|
| Full | `make ios && open ios/Tunvi.xcodeproj` | Requires a team that can provision Packet Tunnel for the app and extension. Includes server setup, profile import/export and the built-in VPN. |
| Server-only | `make ios-server && open ios/TunviServer.xcodeproj` | No Packet Tunnel provisioning; uses automatic signing with a Personal Team where available. Includes server setup, QR and invite import/export, microphone features and saved profiles, but cannot start a VPN tunnel. |

Use scheme `Tunvi` and select a connected iPhone or iPad. Set the team in
Xcode's Signing & Capabilities or pass `DEVELOPMENT_TEAM=<team-id>` to the
chosen `make` command. Both projects use `ios/project-common.yml`, provide the
same on-device UI test target, and generate separate Info.plists.

Both build `Tunvi.app` with bundle ID `io.github.honorens.tunvi` and use the
same `.profiles` Keychain access group. The projects can coexist in a
checkout; the apps cannot coexist on a device. To update an installed copy
in place and keep its saved profiles, sign with the same team and app
identifier prefix and make sure the profile allows that Keychain group.
See [VPN preview signing notes](vpn-preview.md#ios--ipados) for the Full build.

## Tests without a VPS

- `test/e2e.sh [tls|reality|proxy]` starts the generated configuration with an internal CA and an Xray
  client built from the link. It checks the tunnel, the 404 decoy, blocked destinations and the guard.
  `RUN_EMBEDDED=1` also tests the embedded packet engine against the same server and a private UDP
  responder. The test CA is only added by the Go test binary; certificate verification remains enabled.
- `test/install.sh` turns a systemd container into a "server" and drives the CLI against it: Docker
  installation, update, rotation, sudo, removal and the one-line command. Then it exercises a
  pre-existing Caddy, conflicts, site ownership and shared updates without restarting Caddy.
- `test/npm.sh` installs the packed npm package globally and with `npx`.

## Release

1. Set the version in `VERSION` and commit it to `main`.
2. `git tag v$(cat VERSION) && git push origin main v$(cat VERSION)`

- `apps.yml` tests and builds every app, on `main` and in pull requests.
- `release.yml` does the same for a tag, then publishes the GitHub release and the npm package. npm
  accepts it as a [trusted publisher](https://docs.npmjs.com/trusted-publishers): package settings →
  *Trusted publisher* → GitHub Actions, `honorens` / `tunvi` / `release.yml`. No token is stored.
- `image.yml` uses the Xray release pinned in `Dockerfile`, runs the end-to-end test and pushes both images on
  `main`, on `v*` tags and weekly. Tags: `latest`, `xray-<version>`, `<semver>`, `sha-<commit>`.
- `blocklist.yml` refreshes `guard/scanners.txt` daily through a pull request.
- Dependabot keeps actions, Go modules and base images current.

Android updates install over the old version only if every release is signed with the same key. Store it
in the repository secrets `ANDROID_KEYSTORE_BASE64` and `ANDROID_KEYSTORE_PASSWORD`; without them the
APK is signed with a temporary key. Keep a copy of the key: a new one forces every user to reinstall.

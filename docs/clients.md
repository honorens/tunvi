# Connect your devices

## Open an invitation

Tap the invitation in your chat, then press the big round button. If Tunvi doesn't open,
the page offers to download it or to save the invitation as a file for the folder button
described below. If your chat's built-in browser won't open the app, use its **Open in
browser** menu and try again. On an iPhone the page offers Happ and a link to paste there.

For other ways to import, tap the large plus in Tunvi. If you already have
a server, open the server stack at the top left and tap the plus there. Tunvi asks
for the camera and then for the microphone, and uses both at once:

- **QR code:** Point the camera at the code.
- **File:** Tap the folder at the bottom left. Choose a saved QR image (PNG, JPEG or
  WebP), a Tunvi recording (WAV), or a text file containing a single invitation or
  raw server link. No camera or microphone is needed to open a file.
- **Sound from a nearby device:** Ask the sender to play the sound in Tunvi. There is
  nothing to tap on this side; without a camera Tunvi only listens. The sound lasts about
  five seconds. Keep their speaker near your microphone until it ends. If it doesn't arrive,
  turn up the speaker a little and play it again. Both devices need the same version of Tunvi.
- **Digits:** Tap the dots at the bottom, or in the middle on a computer without a camera
  and microphone. Type the digits that the other device shows:
  - *Six digits* work while both devices are in the same Wi-Fi or wired network, or one uses
    the hotspot of the other. They don't need the internet. Turn off the VPN on both devices first.
  - *Longer digits* work without any network. They come in short steps, and Tunvi checks each
    step before the next one. This takes a few minutes.
- **Copied link:** Tap the paste button at the bottom right (Ctrl+V or ⌘V on desktop).

To close the scanner and stop the camera or microphone, use the close button or
tap an empty area outside the dial and the other controls.

Review the server name in the server list, then press the power symbol to connect.
Importing does **not** connect automatically. Approve the device's VPN prompt if asked.
A green lock indicates a verified connection. Press power again to disconnect.

## Share a connection

Open the server stack, select the server, then tap the icon with two devices. Choose a way
below; the other device has the same symbols:

- **QR code** for a camera.
- **Digits** for a keyboard. Keep the six digits on the screen until the other device has the
  connection; they stop working when you leave. If they don't work, or if this device runs
  Windows, use the longer digits: tap **Another way** and then the arrow after each step.
- **Sound** for a microphone nearby.
- **File** to copy an invitation for a private chat, or to save it as a picture, a sound or a
  text file, for example on a USB stick. Send the sound as a **file**, not as a voice message:
  a messenger may change the sound when it compresses a voice message. Delete the files afterwards.

Swipe right for servers or left for settings on touch devices. On desktop, use the
top-left stack and top-right gear. In the server list, select a server to use it. While
connected, choosing another one moves the connection there. The selected server has two
devices to share it and a bin to remove it; tap the check mark that replaces the bin to
confirm. The list is saved, encrypted with a key from the credential store of the device.
Settings control [protection](#protection), theme, motion and language. Hold the mouse over an icon to see its name.

On a computer, closing the window keeps Tunvi in the menu bar (macOS) or the notification
area (Windows, Linux). Its menu connects, disconnects and switches servers; **Quit Tunvi**
ends the app. On Linux desktops without a tray, such as GNOME without the *AppIndicator*
extension, closing the window quits.

### Names and countries

The name of a server is the text after `#` in its link. Tunvi shows the flag and the translated
name of a country if the name is a country with an optional number:

| Name | In the list |
|---|---|
| `#NL`, `#Netherlands` | Netherlands |
| `#NL-2`, `#Netherlands%202` | Netherlands 2 |
| `#Home` | Home, without a flag |

A country is a two-letter ISO 3166 code or a name in any language of the app. Several servers of
one country share a card, sorted by number. New servers get their country automatically; to choose
the name yourself, use `tunvi install -name NL-2 <server>`. Opening the link of a known server
again only renames it.

## Protection

The built-in VPN always carries all traffic: every app, UDP and DNS. Websites that ask the browser
for its addresses with WebRTC therefore see the address of the server. IPv6 is blocked, because the server
has none. The settings add:

| Setting | What it does |
|---|---|
| **Kill switch** (on) | If the server or the network fails, nothing leaves the device until the VPN is back or you press the button to disconnect. Tunvi keeps trying to connect. Turn off the VPN to change it. |
| **Connect when the app opens** | Uses the selected server. |
| **Connect when the device starts** | On Android and iOS without opening the app; on a computer after you sign in, with Tunvi in the tray. |
| **Always-on VPN in the system settings** (Android) | Android itself can start Tunvi and, since version 8, block connections without a VPN: tap the gear next to Tunvi. This also covers the moments before the VPN starts and after a crash, so it is the strongest protection. |

Disconnecting yourself, or moving to another server, ends the protection of the old connection.
A kill switch cannot help if someone else controls the device.

> [!NOTE]
> Xiaomi, Huawei, OPPO, vivo and others stop apps in the background and ignore their request to
> start with the device. Allow **Autostart** for Tunvi in the system settings, and turn off battery
> saving for it. Otherwise the VPN returns only when you open the app.

## Windows: the first connection

Press the power button. Windows asks once whether Tunvi may change this computer; choose **Yes**.
This installs the small service that runs the VPN. While connected, all traffic uses the VPN, so
printers and other devices in your home network are out of reach until you disconnect. To remove
the service, open **Settings → Apps** and uninstall **Tunvi VPN**.

## If the power button has an external arrow

This build has no active system tunnel component. Copy the link to a compatible client below.
The [native client notes](vpn-preview.md) explain the differences between packages.

| Device | App | Import |
|---|---|---|
| **Android** | [v2rayNG](https://github.com/2dust/v2rayNG/releases/latest) (file ending in `universal.apk`) or [Happ](https://github.com/Happ-proxy/happ-android/releases/latest/download/Happ.apk) | **+** → *Scan QR code* or *Import from clipboard* |
| **iPhone, iPad** | [Happ](https://apps.apple.com/app/happ-proxy-utility/id6504287215) | *Scan QR code* or paste the link |
| **macOS, Linux** | [v2rayN](https://github.com/2dust/v2rayN/releases/latest) | *Servers → Import Share Links from clipboard* |

<img src="images/npx.svg" alt="Run npx tunvi, enter your server and password, wait, scan the code with the VPN app, connect" width="100%">

```text
  Tunvi                        VPN app on your phone
 ┌─────────────┐              ┌─────────────┐
 │  ▄▄▄ ▄ ▄▄▄  │   scan  ───▶ │  + import   │ ──▶  Connect ──▶  ifconfig.me shows
 │  █▄█ ▀ █▄█  │              │             │                   the address of your server
 └─────────────┘              └─────────────┘
```

> [!IMPORTANT]
> The invitation, QR code, sound, files, and longer digits all contain the server key. They do
> not expire and anyone who receives a copy can use the server. Share only with someone you trust.
> Lost a phone? Create a new link (**Replace the existing setup** in the app, or `-new-link`); every
> device then needs the new one.

**Need the link again?** Set the same server up once more, or run `tunvi link root@<server>`.

## Which apps work

The server uses XHTTP with Vision and **VLESS Encryption**, so the app must embed
**Xray-core 25.9 or newer**. Apps based on sing-box (Hiddify, sing-box, Karing, NekoBox in
sing-box mode) and Shadowrocket cannot connect. Reality mode additionally needs Reality support,
which every Xray-based app has.

## Android: v2rayNG

1. Install v2rayNG from [GitHub releases](https://github.com/2dust/v2rayNG/releases/latest)
   (it is not on Google Play; take the file ending in `universal.apk`).
2. Copy the link, then **+ → Import config from clipboard** (or **Scan QR code**).
3. Tap the profile, then the connect button; allow the VPN permission.

## Windows, macOS, Linux: v2rayN

1. Download v2rayN from [GitHub releases](https://github.com/2dust/v2rayN/releases)
   (`windows-64`, `macos-arm64`, `linux-64` and others; it bundles Xray-core).
2. Copy the link, then **Servers → Import Share Links from clipboard** (Ctrl+V in the server list).
3. Select the server, then set **System proxy → Set system proxy**, or enable **TUN** mode to
   route every application.

## iOS and iPadOS

iOS apps are closed source, so check the app's release notes for "VLESS Encryption" or an
Xray-core version of 25.9 or newer. Xray-based apps such as Happ, Streisand, v2RayTun and V2Box
import `vless://` links from the clipboard or a QR code. If an app imports the link but cannot
connect, it most likely lacks VLESS Encryption; try another app.

## Command line: Xray with client.json

The server keeps a ready configuration in `/opt/tunvi/client/client.json`.

1. Get `xray` 25.9.10 or newer from [Xray-core releases](https://github.com/XTLS/Xray-core/releases)
   (the zip includes `geoip.dat`, which `client.json` uses) or `brew install xray`.
2. Run `xray run -c client.json`.
3. Point applications at SOCKS5 `127.0.0.1:10808` or HTTP `127.0.0.1:10809`, for example
   `curl --socks5-hostname 127.0.0.1:10808 https://ifconfig.me`.

## Routing: Russian sites go direct

With `BLOCK_RU=1` (the default) the server refuses Russian destinations, so they must bypass
the tunnel on the client. `client.json` already does this. In apps, add a **direct** routing rule:

- domains: `domain:ru`, `domain:su`, `domain:xn--p1ai`
- IPs: `geoip:ru`, `geoip:private`

In v2rayNG: **Settings → Routing settings**; in v2rayN: **Settings → Routing setting**
(add the rule to the active rule set). Without it, Russian sites simply do not open through
the tunnel.

## Checking the connection

Open <https://ifconfig.me> with the tunnel on: it should show the server's IPv4 address.

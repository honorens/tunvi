<p align="center"><img src="docs/images/hero.svg" alt="tunvi: your own VPN server in a few minutes" width="100%"></p>

<p align="center">
  <a href="https://github.com/honorens/tunvi/releases/latest"><b>Download</b></a> ·
  <a href="docs/install.md">Install guide</a> ·
  <a href="docs/clients.md">Connect your devices</a> ·
  <a href="docs/troubleshooting.md">Something is wrong</a> ·
  <a href="docs/advanced.md">For experts</a>
</p>

## How it works

**Someone sent you an invitation?** Open the link in your chat and choose **Open in Tunvi**.
For a QR code, a file, or sound from another device, start from the large QR symbol in Tunvi.
Importing does not connect you. Press the power symbol to connect and approve the VPN prompt.
On portable builds, [use a compatible VPN app](docs/clients.md).

**Setting up your own server?** Open the server stack at the top left, then choose the
cloud upload icon.

<img src="docs/images/steps.svg" alt="1. Enter your server. 2. Wait a few minutes. 3. Scan the code." width="100%">

## What you need

| | |
|---|---|
| 🖥️ **A server** | A small **Ubuntu** or **Debian** VPS, either standalone or [behind your existing reverse proxy](docs/advanced.md#behind-an-existing-web-server). |
| 🌐 **A domain** | Optional. Without one you get a free name automatically. |

## Install

| 🖱️ [App](#with-the-app) | ⌨️ [`npx tunvi`](#with-npx) | 🖥️ [On the server](#on-the-server-itself) |
|:---:|:---:|:---:|
| buttons, no typing of commands | one line in your terminal | one line on the server |

### With the app

| Your device | Download |
|---|---|
| **Windows** 10, 11 | [Tunvi-windows-amd64.exe](https://github.com/honorens/tunvi/releases/latest/download/Tunvi-windows-amd64.exe) |
| **macOS** | [Tunvi-macos.zip](https://github.com/honorens/tunvi/releases/latest/download/Tunvi-macos.zip) |
| **Linux** | [Tunvi-linux-amd64.tar.gz](https://github.com/honorens/tunvi/releases/latest/download/Tunvi-linux-amd64.tar.gz) |
| **Android** 7 or newer | [Tunvi-android.apk](https://github.com/honorens/tunvi/releases/latest/download/Tunvi-android.apk) |
| **iPhone, iPad** | [build it with Xcode](docs/install.md#iphone-and-ipad) (not in the App Store) |

The computer may warn about an unknown developer: [what to press](docs/install.md#first-start).

### With npx

Have [Node.js](https://nodejs.org)? One line on your computer is enough:

```sh
npx tunvi
```

Already use `ssh my-vps`? Enter `my-vps` in the wizard, or preview and install non-interactively:

```sh
npx tunvi check -domain vpn.example.com my-vps
npx tunvi install -domain vpn.example.com my-vps
```

On a shared host, [opt in once](docs/advanced.md#managed-docker-caddy) to let tunvi add one
dedicated site to Docker Caddy. Otherwise occupied ports stop setup; tunvi never takes them over.

<img src="docs/images/npx.svg" alt="Run npx tunvi, enter your server and password, wait, scan the code with the VPN app, connect" width="100%">

To keep it: `npm install -g tunvi`. No Node.js? Download the same
[command line app](docs/install.md#command-line-app) as a single file.

### On the server itself

```sh
curl -fsSL https://github.com/honorens/tunvi/releases/latest/download/install.sh | sudo bash
```

## Then connect

| Your device | VPN app | |
|---|---|---|
| **Android** | v2rayNG | [Download](https://github.com/2dust/v2rayNG/releases/latest) (the file ending in `universal.apk`) |
| | or Happ | [Download](https://github.com/Happ-proxy/happ-android/releases/latest/download/Happ.apk) |
| **iPhone, iPad** | Happ | [App Store](https://apps.apple.com/app/happ-proxy-utility/id6504287215) |
| **Windows** | Tunvi itself | Press the power button and choose **Yes** once |
| **macOS** (M1 and newer) | v2rayN | [Download](https://github.com/2dust/v2rayN/releases/latest/download/v2rayN-macos-arm64.dmg) |
| **Linux** | v2rayN | [Download](https://github.com/2dust/v2rayN/releases/latest/download/v2rayN-linux-64.deb) |

Open an invitation or import the QR code, then press connect. Step by step: [docs/clients.md](docs/clients.md).

> [!IMPORTANT]
> The link is the key to your server. Share it only privately.

## What it does for you

<img src="docs/images/flow.svg" alt="Your devices reach the internet through an encrypted tunnel to your server. Scanners see only a 404 page." width="100%">

- **Looks like an ordinary website.** Real certificate, port 443, and a plain 404 page for everyone without the key.
- **Yours alone.** The app talks only to your server; there is no account, panel or tracking.
- **Leak protection.** All traffic, DNS and WebRTC go through the tunnel, and a [kill switch](docs/clients.md#protection) blocks the rest.
- **Small.** About 20 MB of memory for the VPN itself. Just one unprivileged container behind an existing Caddy.
- **Safe to repeat.** Run the setup again to update; your link stays the same.

Built on [Xray](https://github.com/XTLS/Xray-core) (VLESS + XHTTP + Vision with VLESS Encryption) and
[Caddy](https://caddyserver.com). Modes, options and internals: [docs/advanced.md](docs/advanced.md).
Working on the code: [docs/development.md](docs/development.md).

## License

MIT, see [LICENSE](LICENSE). The app includes the [Overpass](https://github.com/RedHatOfficial/Overpass)
and [Noto](https://notofonts.github.io) fonts under the
[SIL Open Font License](internal/gui/fonts/OFL.txt), and flags from
[circle-flags](https://github.com/HatScripts/circle-flags) ([MIT](internal/country/flags/LICENSE.md)).
Country names come from the [Unicode CLDR](https://cldr.unicode.org) ([license](internal/country/names/LICENSE)).

<p align="center"><img src="https://raw.githubusercontent.com/honorens/tunvi/main/docs/images/hero.svg" alt="tunvi: your own VPN server in a few minutes" width="100%"></p>

```sh
npx tunvi
```

Answer a few questions, wait a few minutes, scan the QR code. You need a server (VPS) with Ubuntu or
Debian; its address and password come from your hosting provider. A domain is optional.

<img src="https://raw.githubusercontent.com/honorens/tunvi/main/docs/images/npx.svg" alt="Run npx tunvi, enter your server and password, wait, scan the code with the VPN app, connect" width="100%">

VPN apps for the code: [v2rayNG](https://github.com/2dust/v2rayNG/releases/latest) (Android),
[Happ](https://apps.apple.com/app/happ-proxy-utility/id6504287215) (iPhone),
[v2rayN](https://github.com/2dust/v2rayN/releases/latest) (Windows, macOS, Linux).

To keep it installed: `npm install -g tunvi`

| Command | What it does |
|---|---|
| `tunvi` | asks everything it needs |
| `tunvi check -domain vpn.example.com my-vps` | checks the server and prints a plan, not a key |
| `tunvi install -domain vpn.example.com my-vps` | installs through an existing `ssh my-vps` alias |
| `tunvi install root@203.0.113.7` | sets up or updates the server |
| `tunvi link root@203.0.113.7` | shows the link and QR code again |
| `tunvi uninstall root@203.0.113.7` | removes everything except Docker |

Works on Windows, macOS and Linux (x64 and ARM64) with Node.js 18 or newer. The package contains the
native programs: nothing else is downloaded to your computer and no install scripts run.

Single-label aliases use OpenSSH, a verified host key and your existing SSH config/agent.
On an occupied server, [prepare Docker Caddy once](https://github.com/honorens/tunvi/blob/main/docs/advanced.md#managed-docker-caddy).
The automatic installer then adds only a dedicated site and one container, without taking over ports.

There is also an app with windows and buttons for computers and phones:
[github.com/honorens/tunvi](https://github.com/honorens/tunvi)

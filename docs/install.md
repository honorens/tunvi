# Install

```text
            Which way is for me?

  I have a computer or a phone  ───▶  The app
  I have Node.js                ───▶  npx tunvi
  I like the terminal           ───▶  Command line app
  I am already on the server    ───▶  One command
```

All of them use the same installer. It reuses Docker or installs it on a new server, creates keys,
starts the tunnel, checks HTTPS and shows you the link. Already serving websites?
[Prepare a shared proxy](advanced.md#behind-an-existing-web-server) first.

## The app

If you already have a code or link, [import it](clients.md) instead of filling in this form.
To create a server, select **New VPN**. Import is also available here. A QR code is a
connection profile, **not** an administrator password: importing one skips setup entirely.

| 1. Fill in | 2. Confirm | 3. Wait | 4. Scan |
|:---:|:---:|:---:|:---:|
| <img src="images/screens/form-phone.png" alt="Form" width="200"> | <img src="images/screens/confirm-phone.png" alt="Is this your server?" width="200"> | <img src="images/screens/work-phone.png" alt="Progress" width="200"> | <img src="images/screens/done-phone.png" alt="QR code" width="200"> |

| Field | What to enter |
|---|---|
| Server address | The IP address from your hosting provider, such as `203.0.113.7` |
| Password | The password of the server. On a computer, leave it empty if you use an SSH key |
| Domain | Your own name, such as `vpn.example.com`, or nothing |

**Is this your server?** appears once for every new server. If the hosting provider shows a
fingerprint, compare it. After that, the app refuses to talk to any other machine that pretends to be yours.

### First start

The downloads are not signed with a paid developer certificate, so the system asks once:

| System | What to press |
|---|---|
| Windows | **More info** → **Run anyway** |
| macOS | Open it once, then **System Settings → Privacy & Security → Open Anyway** |
| Linux | Unpack, then run `./tunvi-app`. Install `zenity` for the image chooser. |
| Android | Allow your browser to install unknown apps |

To be sure that a file is genuine, compare it with `SHA256SUMS` of the
[release](https://github.com/honorens/tunvi/releases/latest).

### iPhone and iPad

Building the VPN requires an Apple Developer team with Network Extension and shared Keychain
capabilities for the app and its extension. A Personal Team isn't enough. See
[signing and device checks](../apple/README.md). With a Mac, Xcode, [Go](https://go.dev/dl/)
and [XcodeGen](https://github.com/yonaskolb/XcodeGen):

```sh
git clone https://github.com/honorens/tunvi && cd tunvi
make ios DEVELOPMENT_TEAM=<your team ID>
open ios/Tunvi.xcodeproj      # select your iPhone and press ▶
```

You do not need this to *use* the VPN on an iPhone: set the server up from any other device and scan the code.

## npx and npm

<img src="images/npx.svg" alt="Run npx tunvi, enter your server and password, wait, scan the code with the VPN app, connect" width="100%">

```sh
npx tunvi                 # run once, nothing stays installed
npm install -g tunvi      # or install it, then run: tunvi
```

Needs [Node.js](https://nodejs.org) 18 or newer on Windows, macOS or Linux. The package contains the
[command line app](#command-line-app): it downloads nothing else and runs no install scripts.
Update with `npm install -g tunvi@latest`.

## Command line app

Without Node.js, download `tunvi-cli-<system>-<processor>` from the
[latest release](https://github.com/honorens/tunvi/releases/latest). On macOS and Linux:

```sh
chmod +x tunvi-cli-*
./tunvi-cli-macos-arm64
```

| Command | What it does |
|---|---|
| `tunvi` | asks everything it needs |
| `tunvi check -domain vpn.example.com my-vps` | previews the mode, Docker and ingress changes |
| `tunvi install root@203.0.113.7` | sets up or updates the server |
| `tunvi link root@203.0.113.7` | shows the link and QR code again |
| `tunvi uninstall root@203.0.113.7` | removes everything except Docker |

`tunvi -h` lists the options. Put flags before the server address. With an IP or DNS hostname,
scripts can pass a password in `TUNVI_PASSWORD` and the server identity with `-fingerprint`.
`check` prints one plan line. `install` and `link` print **a secret** on stdout. Keep it out of
terminal transcripts, CI logs and agent reports.

### OpenSSH aliases

If `ssh my-vps` works, use `my-vps` or `ssh my-vps` at the wizard's server prompt, or:

```sh
npx tunvi check -domain vpn.example.com my-vps
npx tunvi install -domain vpn.example.com my-vps
```

The CLI uses system OpenSSH for single-label aliases other than `localhost`. First verify the
server's host key with your provider and connect normally with SSH. Use an SSH agent or configured
key, and root or passwordless sudo. Alias connections are non-interactive and do not accept
`TUNVI_PASSWORD`, `-key` or `-fingerprint`; OpenSSH enforces its known hosts file. An alias is
never used as a public domain. IPs, fully qualified hostnames and the graphical app use the built-in
SSH client instead.

## One command

On the server:

```sh
curl -fsSL https://github.com/honorens/tunvi/releases/latest/download/install.sh | sudo bash
```

With your own domain, or later on:

```sh
sudo bash /opt/tunvi/install.sh --link            # show the link again
sudo bash /opt/tunvi/install.sh --new-link        # new keys, old links stop working
sudo bash /opt/tunvi/install.sh --uninstall       # remove everything except Docker
curl -fsSL https://github.com/honorens/tunvi/releases/latest/download/install.sh | sudo bash -s -- vpn.example.com
```

## Your own domain

At the company where you bought the domain, add one record:

```text
  Type   Name   Value
 ┌──────┬──────┬───────────────┐
 │  A   │ vpn  │ 203.0.113.7   │   vpn.example.com ──▶ your server
 └──────┴──────┴───────────────┘
```

Use a direct A record. Do not add an `AAAA` record pointing elsewhere. At Cloudflare, select
**DNS only** for the VPN hostname. This is independent of your other sites' proxy settings.
See [mixed direct and proxied domains](advanced.md#mixed-direct-and-proxied-domains).

## Update

Run the same setup again, in any of these ways. The link stays the same.

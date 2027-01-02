| Your device | Download |
|---|---|
| Windows | `Tunvi-windows-amd64.exe` |
| macOS | `Tunvi-macos.zip` |
| Linux | `Tunvi-linux-amd64.tar.gz` |
| Android | `Tunvi-android.apk` |
| Terminal | `tunvi-cli-<system>-<processor>` |

ARM computers: choose the file that ends with `arm64`. First start and all other ways to install:
[docs/install.md](https://github.com/honorens/tunvi/blob/main/docs/install.md)

Share a connection with an invitation link, a QR code, sound, or digits. Six digits
are enough in the same Wi-Fi network, also for a computer without a camera and a
microphone; longer digits work without any network. The camera and the microphone
now work at the same time. A connection can be saved as a picture, a sound, or a text
file. Both devices need this version. Tunvi can open saved QR images, connection text files, and Tunvi WAV files. To close the scanner
and stop the camera or microphone, tap the close button or an empty part of the
screen. Share invitations privately: they contain the server's access credentials.

New: a kill switch keeps the internet blocked while a lost VPN reconnects. Tunvi can connect when the
app opens or the device starts, and supports the always-on VPN of Android. Servers named after a country,
such as `NL-2`, show its flag and are grouped. See
[protection](https://github.com/honorens/tunvi/blob/main/docs/clients.md#protection).

Fixed: on Windows a VPN no longer breaks when the address lease of the network ends, on Linux the kill switch
holds while the server cannot be reached, and Android connects on mobile networks that have only IPv6 and
reconnects less often.

The server list is saved in encrypted storage. On computers Tunvi stays in the
menu bar or notification area, where you can switch servers. It speaks 20 languages.

Windows and Android include a preview of the built-in VPN. On Windows, press the power button and
allow the installation of the VPN service once. On macOS and Linux, portable packages work with
[external clients](https://github.com/honorens/tunvi/blob/main/docs/clients.md)
when a privileged VPN component isn't installed. This release does not include an
iPhone or iPad installer; local Full and Server-only iOS builds are documented
in [docs/development.md](https://github.com/honorens/tunvi/blob/main/docs/development.md#ios--ipados-builds).
See [platform requirements](https://github.com/honorens/tunvi/blob/main/docs/vpn-preview.md).

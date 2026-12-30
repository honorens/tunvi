# ADR 0001: Embedded VPN and native tunnel ownership

Status: accepted architecture; **not a release approval**.

## Context

The installer returns a credential-bearing `Result.Link`. The same link is
encoded in the QR and can be used on another device without SSH. `client.json`
is an example for external clients, not a device-wide VPN. TLS and proxy
deployments intentionally have the same client wire format. Reality has a
separate security configuration. Keep the current installer and Gio UI.

## Engine and boundaries

- Use Xray-core `v26.12.22` (commit
  [`cb0b20ee851d`](https://github.com/XTLS/Xray-core/tree/cb0b20ee851d7fd68a903756b0c6ae3cd6486349)).
  The Dockerfile defines the server release; the embedded Go module resolves
  that commit as `v1.260327.1-0.20261222153708-cb0b20ee851d` and requires Go 1.27.
  Use Xray's packet stack (`proxy/tun.NewStack`) and dispatcher in the VPN
  process. There is no external Xray executable or publicly reachable proxy.
  Wrap the platform's packet I/O instead of assuming every TUN exposes an FD.
- Import a bounded, validated Tunvi share link into an immutable profile.
  Construct Xray settings from typed fields; never accept executable arguments
  or opaque Xray JSON from imports. Keep normal certificate verification and
  send the supplied SNI, HTTP host, VLESS encryption and Reality parameters.
  Never print engine errors that could include them.
- The OS owner handles consent, packet I/O, transport socket protection,
  network configuration, secure storage, cleanup and status. The UI requests
  actions and reconciles with owner state on launch/resume. UI exit alone
  must not abandon routes or an orphan process. An import never connects by
  itself. Secret storage failure must not fall back to plaintext persistence.

## Network and recovery policy

Strict is the default. Route IPv4 TCP, UDP and DNS through the tunnel; capture
and drop IPv6 until IPv6 egress is supported. The physical-network exception
is for the engine's connection to the resolved VPS address and port, and
bootstrap DNS to resolve its hostname before applying VPN routes. An endpoint
exception must not accidentally give other apps direct access. Do not migrate
from a protected socket to an unprotected one on error. Strict mode deliberately
does not compensate for `BLOCK_RU=1`; blocked sites stay blocked. ICMP and
other IP protocols are not part of the TCP/UDP connectivity guarantee.

Russia bypass is an explicit split-routing option, not “all traffic.” Match
`.ru`, `.su`, `.xn--p1ai` and a pinned `geoip:ru` dataset. Domain-based rules
must not silently become IP-only or substitute private-network bypass.
Do not enable or advertise the option until the adapter supports the same
DNS and bypass policy; encrypted or otherwise unclassifiable traffic follows
the tunnel unless the destination IP matches.

Only report connected after a bounded probe takes the TUN data path through
the authenticated Xray transport to a controlled endpoint. Starting an engine
or receiving the OS's connected notification alone is insufficient. Avoid
automatic third-party IP checks and telemetry. A controlled endpoint for
acceptance is not a dependency on someone else's public IP-check site.
On failure, restart only while ownership is retained. Tear down per-session
routes, DNS and the interface on cancel or terminal failure. Reconcile prior
session state before reconnecting; never overwrite unrelated settings.
The kill switch extends this: after a tunnel has been verified, a lost server
or network no longer releases its routes or firewall. The owner reports
Reconnecting and retries with growing pauses until an explicit disconnect.
Starts without the app (boot, always-on, on demand) are protected from the
beginning on Android, because nobody would notice their failure.

## Release targets and gates

| Target | Initial architectures and baseline | Owner, storage and release prerequisites |
|---|---|---|
| Android | arm64, arm, amd64; API 24+ | `VpnService`, `protect()`, foreground notification and Android Keystore. Include native libraries in the signed APK; use the same signing key on updates. |
| iOS / iPadOS | arm64; iOS/iPadOS 16+ | In-process engine in `NEPacketTunnelProvider`, manager in the app, shared Keychain access group. Provision and sign both targets. Verify Network Extension entitlements and memory on hardware; App Store distribution also depends on Apple VPN review requirements. |
| macOS | arm64, amd64; minimum to be confirmed by testing | Direct distribution: Network Extension **system extension**, Developer ID signing/profiles for the app and extension, notarization and Gatekeeper assessment. Keychain for credentials. Do not ship an ad-hoc-signed Packet Tunnel app. |
| Windows | amd64, arm64; Windows 10/11 | Use the official signed Wintun 0.14.1 DLL alongside a privileged owner, never elevated Gio. Restrict IPC to the owning user and authenticate requests; use DPAPI or Credential Manager. The app contains the owner, and installs it after the consent of an administrator. |
| Linux | amd64, arm64; first target with systemd-resolved | `/dev/net/tun` with a restricted privileged owner and per-link DNS; refuse unsupported resolver/network states rather than editing global DNS. Secret Service or session-only. Verify on native Linux, not WSL. |

See the primary sources for
[Apple provider deployment](https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment),
[notarization](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution),
[VPN review](https://developer.apple.com/app-store/review/guidelines/#vpn-apps),
[Android VPN](https://developer.android.com/develop/connectivity/vpn),
[Wintun](https://www.wintun.net/),
[Linux TUN](https://docs.kernel.org/networking/tuntap.html) and
[systemd-resolved](https://www.freedesktop.org/software/systemd/man/latest/systemd-resolved.service.html).

Xray-core is MPL-2.0: distribute its license, notices and exact corresponding
source (including any MPL-covered changes). Use the official Wintun binary
package's redistribution terms, not assumptions from the GPL source tree.
Audit the dependencies of the executable actually shipped and any GeoIP
dataset's provenance, license and attribution before including it. Build
through the existing packaging workflows, pin and verify artifacts, and keep
private signing material out of the repository. Do not enable an advertised
VPN release for a target before signed package, live TCP/UDP/DNS/IPv6
observations, rollback and update retention have passed on that target.

# Linux VPN preview

The ordinary Linux archive runs as a portable installer and profile/QR tool.
It does not install or authorize networking components. The amd64/arm64
**preview** includes a separate privileged helper; do not enable it on a
production host or advertise Linux VPN support until the native acceptance
gates in ADR 0001 pass.

## Owner and policy

Run Gio as an ordinary desktop user. Only after an administrator enables the
preview does the app expose Connect. Before applying routes it resolves the
profile hostname to a public IPv4 address, pins one answer for this attempt
and launches the fixed `/usr/libexec/tunvi-linux-helper` through `pkexec`.
The supplied polkit action requires explicit administrator authentication
from an active local session, without cached permission; inspect local
polkit overrides before qualifying a host. The helper authenticates the
private descriptor-only peer against `PKEXEC_UID`. No profile, key,
hostname, file path or executable argument enters the wire protocol.

The helper owns the system lock, exclusive nonpersistent TUN and nftables
egress guard. It keeps the real TUN queue and all marked TCP sockets private.
The app exchanges IP datagrams over an unnamed Unix packet socket; Xray's
pinned dialer gets only an unmarked Unix byte stream for TCP to the original
public endpoint on port 443. The administrator authorizes access to the
host's tunnel packet stream as well as its route changes. This is not a
security boundary against root, raw packet injection by an administrator,
or another program deliberately reconfiguring the kernel firewall.

The dual-stack kernel guard is installed atomically *before* capture or DNS.
Locally generated and forwarded traffic cannot leave on a physical interface
except the root relay's marked IPv4 TCP flow to the pinned endpoint. Local
loopback stays available. IPv4 TCP/UDP uses a policy-routed TUN; physical
IPv6 traffic is dropped, not tunneled. Only the relay has its own route
table, with an unreachable fallback if its endpoint route disappears. No
endpoint route is added to the normal route tables. The helper rejects
competing IP rules, nftables or legacy firewall state, an ambiguous uplink,
unexpected live links, and unsupported resolver configurations. There is no
Russia bypass.

The resolver must be systemd-resolved, with its local stub at
`/run/systemd/resolve/stub-resolv.conf`, a supported `hosts:` line in
`/etc/nsswitch.conf`, no global DNS servers and no existing DNS search or
route-only domains. The helper configures only DNS and `~.` on the owned
link, never edits resolver files, and checks the effective scopes and
resolver owner. A controlled IPv4 DNS resolver is required; it must answer
`invalid.` with NXDOMAIN over UDP/53 from the VPN server. The app verifies
that both the exact query and response cross the packet path and has the
helper verify enforcement before reporting Connected. It refreshes this
proof, invalidates stale proof, and tears down after sustained probe failure
or loss of enforcement. It never contacts a public IP-check service.

With the kill switch, neither ends a tunnel that has worked. The guard stays and the app tries
again; when the same uplink is back, the helper restores its routes. If the uplink has another
address, everything stays blocked until the user disconnects and connects again. The guard ends
when the app or the helper is gone, because the recovery timer then removes it.

## Explicit preview installation

Use an approved preview archive for the host architecture, native systemd
Linux (not WSL), systemd-resolved exposing `DNSEx` and `DNSStubListener`,
polkit with an active GUI agent, nftables, `/dev/net/tun`, and one active
ordinary Ethernet/Wi-Fi uplink. Strict IPv4 reverse-path filtering on that
uplink is unsupported. This deliberately rejects many normal desktop
networks rather than adapting firewall, DNS, or other owners' settings.

Have an administrator extract the verified archive to a root-owned,
non-user-writable directory (including its parents) and run
`linux-install-preview.sh BUNDLE_DIRECTORY CONTROLLED_DNS_IPV4` as root.
The installer installs the fixed helper, action and recovery timer and
writes the root-controlled `/etc/tunvi/linux-vpn.enabled` only after
starting the timer. Start or restart the ordinary desktop app afterwards.
It does not add setuid bits to the helper or elevate the desktop GUI.

Disconnect before disabling the preview. Stop the app and verify there is
no pending `/run/tunvi-linux-vpn/session` before removing the opt-in file;
leave the recovery timer and helper installed if cleanup is unconfirmed.
The installer refuses to replace an enabled or unrecovered installation.

## Failure and validation

The helper watches peer loss during startup and service, closes all relays,
and removes only recorded objects on stop or failure. The TUN FD stays in
the helper so a process crash releases the link; policy rules and nftables
objects need explicit recovery. A root-only boot-local journal records
owned identities before mutation. The recovery timer uses the same
exclusive lock and removes only matching objects. The guard is removed
last, after routes, link and resolved's per-link state are verified gone.
If cleanup is unconfirmed, the journal blocks new attempts and the guard
may continue blocking traffic; never manually flush global firewall or
routing state. A normal reboot clears these boot-local objects and the
owner does not restore a prior connection. An app which cannot reconcile
the owner reports status unavailable, not a clean disconnection.

Portable and unprivileged native tests:

```sh
go test ./internal/vpn/linux ./cmd/tunvi-linux-helper
```

With `/dev/net/tun`, test the kernel TUN lifetime and the nftables/routing
transactions only in a new network namespace on a test machine:

```sh
sudo unshare --net env TUNVI_TEST_ISOLATED_NETNS=1 \
  go test ./internal/vpn/linux -run '^Test(OwnedTUN|Policy)InIsolatedNamespace$'
```

Before enabling beyond the preview, qualify the signed package, active and
denied polkit launch, resolver conflict and restart, TCP/UDP/DNS and blocked
IPv6 including established sockets, endpoint pinning, competing route and
link changes, app/helper loss, partial startup, repeated rollback and update
retention. Use a dedicated native Linux test host and a controlled Xray/DNS
endpoint; pointing the preview at a public third-party resolver is not an
acceptance test.

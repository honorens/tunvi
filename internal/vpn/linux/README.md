# Linux embedded VPN boundary

This build doesn't have a Linux system VPN. `linux.Driver{}` implements the
shared driver interface with an explicit unsupported result. The code here
only validates control records; no helper is installed or invoked, and no
TUN, route, resolver, or firewall is modified. The repository has a Tunvi
profile parser, but not an unprivileged IP packet engine that implements the
profile's VLESS/XHTTP modes and accepts an injected transport dialer.

## Proposed helper contract, version 1

- The unprivileged owner pre-resolves the profile's endpoint to public IPv4
  before VPN activation. Failure ends startup; no post-activation resolver or
  direct dial fallback is permitted. This bootstrap lookup is outside the VPN.
- Execute `/usr/bin/pkexec --disable-internal-agent /usr/libexec/tunvi-linux-helper`
  without a shell. Installation must use a root-owned executable and
  non-user-writable directory chain, with a polkit action bound to that exact
  helper path, requiring per-launch authorization from the active local user.
  No retained authorization or command arguments. Use a private, connected
  `AF_UNIX/SOCK_SEQPACKET` pair created with `CLOEXEC`, with the child end passed
  on stdin; no publicly reachable socket for privileged requests and no use of
  caller-controlled environment, working directory, paths, or external
  commands. Require a root effective UID and match the kernel peer UID against
  the invoking UID set by pkexec before accepting any request. Do not emit
  profile or wire contents to logs.
- The app sends one `Start`, carrying only four address bytes. The port is
  fixed to TCP 443; no hostname, link, key, secret, resolver config, marks,
  routes, or command strings. A valid address still requires kernel route
  validation: reject local, tunnel, ambiguous, broadcast, or unsupported
  uplinks even if the supplied address is syntactically public.
- Each record is version, opcode, and just the fixed payload in
  `protocol.go`. Reject truncation (`MSG_TRUNC` or `MSG_CTRUNC`), extra
  ancillary messages and wrong descriptor counts; use `MSG_CMSG_CLOEXEC`.
  The receiver must close every received descriptor on any rejection, including
  truncated records. The app sends no descriptors. `TunReady` offers exactly
  one nonpersistent `/dev/net/tun` (`IFF_TUN|IFF_NO_PI`) descriptor, only after
  capture and resolver configuration are active. This is not a successful
  data-plane check.
- After `TunReady`, serialize `Dial` requests. Each `StreamReady` offers one
  end of an unmarked Unix stream pair; the helper relays bytes to a new TCP
  connection to the original endpoint. Retain the real TCP sockets and their
  routing marks exclusively on the privileged side. Passing a marked TCP
  descriptor to the app would give the app the bypass capability, not just a
  byte stream. Bound connection count and dialing time; cancel all relays on
  teardown. There is no protocol operation to dial another host, change ports,
  or set options. Do not allow a canceled `Dial` reply to satisfy another dial:
  drain that whole reply or close the entire control channel.
- `Stop` or any control EOF, malformed packet, unhandled dial failure,
  deadline, or loss of enforcement stops that attempt. `Stopped` and
  `FailedClean` are possible only after successful cleanup; `RejectedBusy`
  and `RejectedUnsupported` mean no changes were made by this attempt.
  EOF alone is never positive confirmation of cleanup. Unexpected messages
  or messages out of order must terminate the attempt. Privileged setup and
  teardown must be bounded independently of a responsive app.

## Routing and resolver requirements before enabling the driver

1. Serialize with a root-owned system lock; discover pre-existing state without
   updating it. Reject anything outside the supported host model (including
   competing route policy, conflicting firewall/mark facilities and unknown
   resolver states). Allocate a unique TUN and owned route tables, rules and
   firewall objects. Create exclusively, never replace, and track ownership
   of each successful change before proceeding. A restarted helper must not
   delete objects it cannot prove belong to Tunvi.
2. Stage a dual-stack kernel egress guard atomically before exposing any
   capture routes or resolver settings. Leave loopback and the owned TUN path
   usable. Do not allow general physical egress: the only IP exception is the
   private mark **and** original IPv4 TCP endpoint **and** expected uplink.
   Endpoint sockets need their own validated route lookup and an explicit
   reject if that route disappears; unmarked traffic to the same endpoint goes
   to the TUN, never the uplink. Do not add an endpoint `/32` to a global table
   or rely on IPv4 split-default routes: more-specific routes can bypass those.
   Capture IPv6 when verified end to end; otherwise block it in the guard.
   Verify the policy with both address families, existing sockets, and route
   changes. The guard must stay closed if a capture rule or TUN disappears.
3. Require `systemd-resolved` and a verified local stub resolver configuration.
   Set only owned per-link DNS and route-only root (`~.`) via resolved's
   D-Bus API. Reject other scopes that can win or tie (including more-specific
   domains, another `~.`, and unsupported local resolver paths); never rewrite
   `/etc/resolv.conf` or use global resolver settings. Keep the egress guard
   active if resolved restarts, configuration changes, or a competing scope
   appears; invalidate verification and tear down on loss of enforcement.
4. Observe control-peer loss throughout startup and service; roll back every
   applied step on normal stop, partial setup or peer failure, retaining the
   egress guard until resolver, link and route restoration are confirmed.
   Stop relays first. A handed-off TUN fd can keep the device alive after the
   helper closes its own copy, so teardown must explicitly delete the owned
   link and verify removal. Helper crash recovery also needs an authoritative
   ownership/cleanup mechanism (e.g. a supervised owner with protected
   recovery state); process exits don't automatically remove nftables objects
   or policy rules. Do not report idle on unknown rollback. None of this
   kernel lifecycle is implemented by the control codec.
5. Mark the session connected only after an independent fresh probe travels
   through the TUN while the requested policy is active. Distinguish the
   privileged owner lifetime from any UI observer and fence canceled starts.
   No Russia-bypass mode until explicitly implemented and verified.

Native Linux tests are required before enabling this path: use an isolated
network namespace, dummy uplink and controlled endpoint and resolver, not a
developer's host or production network. Verify launch/authorization and
descriptor permissions, both families and custom route conflicts, resolver
conflicts/restarts, probe authenticity, repeated/partial startup, peer and
helper loss, and unrelated network state during and after teardown.

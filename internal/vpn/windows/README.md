# Windows VPN component boundary

This package is the packet plane only. It does not install a service, change
Windows networking, implement `vpn.Driver`, or make Windows VPN available in the
app. Creating an adapter is **not** evidence of connectivity. No existing UI or
CLI gains elevation or a dependency on Wintun.

## Packaging contract

- Take [Wintun 0.14.1](https://www.wintun.net/builds/wintun-0.14.1.zip) directly
  from upstream. Check the ZIP's SHA-256 **before extraction**:
  `07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`.
- Package the original, unmodified `wintun/bin/<arch>/wintun.dll` for `amd64` or
  `arm64` beside the software using its public API. Retain the ZIP's
  `wintun/LICENSE.txt` alongside that DLL. Do not ship a standalone DLL bundle
  or download the DLL at service startup.
- A privileged installer owns `Tunvi\VPN` under the system Program Files known
  folder. Install `tunvi-windows-service.exe` and `wintun.dll` side by side in
  that directory. Set trusted ownership (SYSTEM or Administrators) and do not
  grant modification to ordinary users. Do not use junctions, symlinks,
  hard-linked binaries, `.local` redirection, user-controlled service arguments,
  or writable working/installation directories. Quote the absolute service
  executable path in the SCM registration. Do not stage updates over a running
  service. No installer or service executable is produced by this package.
- Release validation on native Windows must check the DLL's Authenticode
  signature and publisher (`Get-AuthenticodeSignature`), plus actual driver
  install/start/stop. The runtime check is a pin of the **entire signed DLL**
  from the verified ZIP, not an Authenticode trust-chain evaluation.

`Open()` requires the installed service image path and a LocalSystem process in
session 0. It pins the directory chain and component against substitution
during verification and loading, checks their Windows owners and DACLs, rejects
noncanonical/reparse paths, and loads the pinned DLL by absolute path with
System32-only dependency search. There is no search-path or environment
fallback. The service must call it without impersonating an IPC client.
Entrypoints are resolved before creating an adapter. `Close()` shuts down
in-flight packet operations, ends the ring, closes the created adapter, and
releases the module. It does not remove the shared Wintun driver.

## Privileged service and route rollback contract

The eventual Windows `vpn.Driver` should be an unprivileged SCM/IPC client. A
dedicated SCM service owns the adapter, tunnel sockets, routes, state, and
startup deadlines. Do not elevate the app, let clients pass file paths or
commands, or run routing shell scripts. Use local-only authenticated IPC with an
explicit DACL; authorize commands for the controlling Windows SID, validate
bounded requests, and keep profile secrets out of journal files and diagnostics.
Observe service state on reattachment; do not reconstruct it from app memory.

The service must serialize attempts and fence startup, stop, and cancel by
attempt ID. A canceled attempt cannot publish health or mutate networking after
a replacement begins. The route implementation must follow these rules:

1. Preflight the requested policy, both IP families and DNS, endpoint reachability,
   and the ability to enforce and reverse each network change. Reject unsupported
   policies *before* mutation, rather than falling back to a weaker policy. Capture
   the newly created adapter's interface GUID and LUID; never select an adapter for
   cleanup by display name.
2. Prefer active-only settings bound to the newly created, exclusively owned
   interface. Never replace the machine's existing default routes, reset global
   DNS, or edit another application's routes. Before any change that can outlive
   the adapter/service, persist its intent to a protected write-ahead journal
   keyed by the attempt ID. Record the exact OS object identity, expected prior
   absence or value, and expected resulting state. If ownership cannot be
   distinguished after crash or concurrent changes, do not perform that mutation.
3. Apply protections before sending traffic, then require an independent in-tunnel
   probe under the effective policy before reporting `Connected`. Revoke probe
   validity on network/route change. A request deadline, failed probe, service
   stop, or explicit cancellation uses the same rollback path.
4. Cancel and drain workers, then undo owned mutations in reverse order; retain
   any leak-prevention filters until traffic is quiesced and routing has rolled
   back. Use exact identities and compare current state before undoing a change;
   never delete by prefix, route name, or metric alone. Close the packet session
   even if route cleanup fails. Verify remaining network state before clearing
   the journal or reporting terminal `Idle`/`Failed`. On restart, recover matching
   journaled effects before accepting another start. Surface unconfirmed cleanup
   and block new sessions rather than deleting ambiguous artifacts.

Route mutation and service IPC are deliberately not implemented here. Real
Windows tests must cover failed/aborted startup, crash recovery, competing
routes, both IP families, DNS, and routing-policy enforcement before those
features are exposed.

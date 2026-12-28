# Windows VPN preview

**VPN startup is off by default.** Native Windows acceptance is outstanding;
the default preview service rejects start with `CodeUnsupported`, before
loading Wintun or changing networking. A running service only proves IPC availability. The
default Gio build continues to install servers and export profiles. Only a
Gio build with `-tags tunvi_windows_preview` includes the Windows VPN UI.
The UI needs no elevation and never runs an installer or SCM command.

## Package, install and remove

Build the matching preview Gio executable, then assemble it with the
repository’s Windows packaging script. Example from the repository root:

```bash
go tool gogio -target windows -arch amd64 -minsdk 10 \
  -tags tunvi_windows_preview -o dist/Tunvi-windows-amd64-preview.exe ./cmd/tunvi-app
bash scripts/windows-package.sh amd64 dist/Tunvi-windows-amd64-preview.exe dist
```

Use `arm64` consistently for Windows on ARM. The script packages the original
DLL and its redistribution license from the upstream Wintun 0.14.1 ZIP, after
checking both the ZIP and architecture-specific DLL SHA-256 pins. It also
includes Go dependency notices and the pinned Xray module source. The DLL
is never downloaded at runtime. Windows packages built without signing
are for inspection only; the installer refuses unsigned or untrusted code.

Set `TUNVI_WINDOWS_SIGN` to the path of a trusted signing executable that
signs one supplied `.exe` or `.ps1` path in place. Sign both Tunvi executables
and the management script with the same trusted Authenticode code-signing
certificate. Never re-sign or replace the upstream Wintun DLL. Publishing
an Authenticode package is not, by itself, approval to enable the native
VPN gate.

For **IPC/install validation only**, extract the signed preview ZIP and obtain
the intended account’s SID from that user’s unelevated `whoami /user`. From
native 64-bit **Windows PowerShell 5.1** running as Administrator, use:

```powershell
.\Manage-TunviPreview.ps1 -Action Install `
  -OwnerSID '<canonical account SID>' `
  -ExpectedTunviSignerThumbprint '<trusted Tunvi code-signing thumbprint>'
```

Obtain the signer thumbprint from a trusted source outside the ZIP. Do not
bypass execution policy or trust a certificate from the package. The script
checks signatures on the protected copies before SCM registration. It
installs under the Windows Program Files known folder, places the service
binary and DLL side by side in `Tunvi\VPN`, and provisions the owner before
starting the quoted LocalSystem SCM service `TunviVPN`. It refuses any
existing `Tunvi` directory or `TunviVPN` service rather than overwriting it.
For end-to-end acceptance **only**, on an isolated Windows device, freshly
install the same signed preview with the additional arguments
`-EnableNativeAcceptance -ProbeDNS '<controlled IPv4 resolver>'`. This
provisions both an explicit `REG_DWORD` opt-in and the resolver address
under the service’s protected `Parameters`. The same signed binaries are
used for both configurations; the opt-in is never set by a standard package
install and cannot be enabled through the app, IPC or an environment
variable. Use your own public IPv4 Xray endpoint and a resolver that is
reachable through it and answers `invalid.` with NXDOMAIN. The installer
does not connect the VPN; only the designated user can submit a start.

Launch `Tunvi\Tunvi.exe` from the owning user’s regular desktop; do not run it
as Administrator. To remove the service and package, quit the UI and run
`.\Manage-TunviPreview.ps1 -Action Uninstall` from elevated Windows PowerShell.
The script does not remove Wintun’s shared driver or the user’s profile data,
and will not delete an unresolved rollback journal. An interrupted removal
with an SCM handle still open may leave protected files; close Services and
wait for SCM deletion. Inspect the recorded installation before any manual
repair. In-place upgrades and account transfers are not supported; use a
clean uninstall/reinstall without clearing user data.

## Privilege and IPC

- Service startup verifies the system Program Files directory chain and
  matches the installed image and LocalSystem session-0 identity. It checks
  restrictive ACLs and opens the canonical DLL without following reparse
  points or permitting `.local` redirection. Only the service loads the
  exact pinned DLL by absolute path with System32-only dependency lookup.
- `\\.\pipe\TunviVPN.v2` is first-instance, message-mode and local-only.
  SYSTEM owns it; the protected `Parameters\OwnerSID` grants exactly one
  account data I/O and read-control but not pipe instance creation. The
  client authenticates the pipe’s SYSTEM owner before writing and offers
  identification-level access only. The server authenticates the sender
  of the actual message by exact `TokenUser` SID and reverts before parsing
  or doing work. Transactions are bounded to three seconds including
  connection contention.
- One bounded binary request per pipe connection: `TNV`, byte `2`, then
  operation `1` (query), `2` (start: 16-byte nonzero attempt ID, policy byte,
  and validated link, at most 4096 bytes), or `3` (stop/cancel: attempt ID).
  Replies carry `op | 0x80`, safe state/code bytes and the current attempt ID
  for query only. No file paths, credentials, commands or engine logs are
  returned. The service does not persist profiles. The app’s vault owns
  any user-scoped profile persistence; no plaintext service fallback exists.
- The service serializes starts and accepts cancellation only for a
  matching attempt. The client retains its own ID if an acknowledgement
  is lost; reconnecting controllers query the current owner rather than
  replaying old app state. SCM stop/shutdown drain IPC and cancel the owner.
  Service-specific codes: `1` installation/configuration, `2` IPC failure,
  `3` unconfirmed cleanup after service stop.

## Native path and rollback (gated)

The service accepts the administrator opt-in only from a checked, non-link
registry key below SCM with trusted ownership and no untrusted
modification rights. Missing or zero opt-in leaves startup disabled;
malformed opt-in or missing/invalid DNS for an enabled installation fails
service startup. Keep native startup off in normal installs until the
acceptance checks below pass.

The narrow implementation supports strict policy only. It resolves a public
IPv4 VPS endpoint and checks TCP reachability before changing the network.
The engine pins that address and port and binds every endpoint socket to
the physical interface and source address with Winsock `IP_UNICAST_IF`.
There is no machine-wide endpoint route or generic service exemption. One
dynamic Windows Filtering Platform transaction restricts direct traffic by
layer; ALE checks the service image and LocalSystem token, and packet and
transport layers constrain egress to the adapter or endpoint. This is
intended to cover already-open traffic as well as new connects. Loopback
is retained; forwarding and off-tunnel traffic are blocked. The interface
gets an IPv4 and IPv6 address and active-store split-default routes. IPv6
enters the packet path but the engine discards it. More-specific physical
routes are not rewritten; their direct traffic is blocked rather than
permitted. There is no DHCP exception or LAN bypass.

The service sets only the new adapter’s IPv4 DNS and restricts ordinary
port 53 traffic to the controlled resolver on that adapter. The `invalid.`
probe binds a socket to Wintun and requires the same randomized request
and response at both the socket and Wintun boundary. An OS interface-up
event, TCP bootstrap or engine start never confirms service health.
The owner rechecks DNS and routes around probes and tears down on IP
change notifications, engine loss or failed probes. A fresh attempt is
required after change; there is no automatic transport migration.

Append-only system effects are restricted to a fresh Wintun adapter, with
route/address rollback compare-checked against the exact recorded rows.
Before creating the adapter or writing interface settings, the owner
flushes a protected registry journal with the attempt and, once available,
its GUID/LUID and intended DNS address. The journal contains no profile or
VPS address. Cleanup stops the probe and engine, restores per-adapter
settings, removes the exact owned adapter, verifies GUID absence and
releases the dynamic WFP session. The system routes normally afterwards;
this is **not** an always-on kill switch.

After crash, WFP dynamic objects are released by Windows. Recovery only
clears a journal for a confirmed-absent GUID; it never deletes an adapter
by name or replays stale configuration against a recycled LUID. If the
process died before the GUID was recorded or the adapter still exists, the
service reports unconfirmed cleanup and blocks starts. Native crash tests
must establish actual Wintun/PnP and per-GUID DNS persistence behavior
before automatic recovery or release; do not blindly remove artifacts or
clear the journal. There is no live Russia bypass, IPv6 egress, compatibility
guarantee with other VPNs, or verified enterprise DNS policy support.

## Acceptance before enabling

On actual Windows 10/11 amd64 and Windows 11 arm64 (not an emulator), verify
the signed installer and Wintun Authenticode publisher, driver install and
removal, SCM identity and ACLs, denial to other accounts/remote callers,
UI reattachment, and cancellation of outstanding pipe I/O. Verify
separate-app TCP/UDP/DNS and IPv6, pre-existing flows, competing routes
and existing firewall policy, resolver selection, route changes, rapid
retries, service shutdown and forced-process-loss recovery, plus profile
retention across updates. Run all policy tests on an isolated test
network with a controlled Xray endpoint and resolver; never use an
unconsenting third-party IP check. No privileged native checks have run
for this implementation; only use the opt-in for controlled validation.

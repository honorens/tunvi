# Windows VPN

`Tunvi.exe` contains everything: the unprivileged app, a small service that owns the
tunnel, and the unmodified, Microsoft-signed Wintun 0.14.1 driver library. The app runs
without administrator rights. The first time someone presses the power button, Windows
asks once for an administrator, and the app installs the service from its own file into
`C:\Program Files\Tunvi\VPN`. Later starts need no question. After an update of the app the
question comes back once, because the service has to match the app.

## Build

`make package-windows` runs `scripts/windows-payload.sh` for each architecture: it builds
`cmd/tunvi-windows-service`, downloads Wintun, checks the SHA-256 of the ZIP and the library,
collects the licenses, and embeds the result with `-tags tunvi_windows_vpn`. A plain `go build`
has no service, so the app sets up and shares servers but offers no VPN.

The files are not signed with a code-signing certificate. Windows therefore shows an unknown
publisher in the question, and SmartScreen warns about a downloaded file. The administrator
approves the content of `Tunvi.exe`, and only that content is installed; nothing is downloaded.
A certificate would add a verified publisher name, but needs a paid identity check.

## Install, repair and remove

`Tunvi.exe -setup-vpn-service <account SID>` is what the app runs elevated. It can be repeated: it
stops the service, waits for the rollback of a tunnel, replaces the files, and starts the service.
It refuses directories that others may change and a service of the same name from another program.
Only the given account may use the service; another account that presses the power button is asked
for an administrator, and takes the service over.

**Settings → Apps → Tunvi VPN → Uninstall** removes the service and its files, but neither the app
nor its server list. The Wintun driver is shared with other programs and stays.

## Privilege and IPC

- Service startup verifies the system Program Files directory chain and
  matches the installed image and LocalSystem session-0 identity. It checks
  restrictive ACLs and opens the canonical DLL without following reparse
  points or permitting `.local` redirection. Only the service loads the
  exact pinned DLL by absolute path with System32-only dependency lookup.
- `\\.\pipe\TunviVPN.v3` is first-instance, message-mode and local-only.
  SYSTEM owns it; the protected `Parameters\OwnerSID` grants exactly one
  account data I/O and read-control but not pipe instance creation. The
  client authenticates the pipe’s SYSTEM owner before writing and offers
  identification-level access only. The server authenticates the sender
  of the actual message by exact `TokenUser` SID and reverts before parsing
  or doing work. Transactions are bounded to three seconds including
  connection contention.
- One bounded binary request per pipe connection: `TNV`, byte `3`, then
  operation `1` (query), `2` (start: 16-byte nonzero attempt ID, policy byte, flags byte
  with bit 0 for the kill switch, and validated link, at most 4096 bytes), or `3` (stop/cancel: attempt ID).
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

## Native path and rollback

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
permitted. There is no LAN bypass. The only other exception is the DHCP client
of the physical link (UDP from port 68 to 67): a tunnel would not survive the
end of the address lease below it.

The service sets only the new adapter’s IPv4 DNS, 1.1.1.1 inside the tunnel,
and restricts ordinary port 53 traffic to it. The `invalid.`
probe binds a socket to Wintun and requires the same randomized request
and response at both the socket and Wintun boundary. An OS interface-up
event, TCP bootstrap or engine start never confirms service health.
The owner rechecks DNS and routes around probes every ten seconds and after every
network change. If the same physical link does not carry the tunnel again
within 45 seconds, it tears down. Until then the firewall keeps all other
traffic blocked.

With the kill switch the owner then connects again, also over another link, with pauses from one to
30 seconds. Before the firewall of the old tunnel closes, a second dynamic session takes over. It
permits only loopback, DHCP, and TCP from this service to the pinned address of the server, and it
closes after the firewall of the next tunnel is in place. Only a disconnect, a stopped service or an
unconfirmed cleanup ends it.

Append-only system effects are restricted to a fresh Wintun adapter, with
route/address rollback compare-checked against the exact recorded rows.
Before creating the adapter or writing interface settings, the owner
flushes a protected registry journal with the attempt and, once available,
its GUID/LUID and intended DNS address. The journal contains no profile or
VPS address. Cleanup stops the probe and engine, restores per-adapter
settings, removes the exact owned adapter, verifies GUID absence and
releases the dynamic WFP session. Without the kill switch the system routes
normally afterwards.

After a crash Windows releases the firewall objects at once, and the service starts
again. It waits up to 20 seconds until the old adapter takes no part in
networking any more, then clears its journal. A disconnected record of the
adapter may stay in the device tree until the next attempt, when Wintun
deletes it. If an adapter stays active, the service reports unconfirmed cleanup
and blocks starts. A cleanup that fails without a crash ends the process, so
that the next one starts without its handles.

There is no live Russia bypass, no IPv6 egress, no access to the local network
while connected, no guarantee of compatibility with other VPNs, and no
verified enterprise DNS policy support.

## What was tested

On Windows 10 22H2 amd64 with Wi-Fi, WSL and Defender, against a real server: installation and
repair, connect (about 1.5 seconds), exit address, DNS, blocked local traffic, recovery under load,
disconnect with a complete rollback, a killed service process, the kill switch, and the renewal of an
address lease behind the firewall. Not yet tested on hardware: arm64,
sleep and wake, a change of the network while connected, and IPv6 networks.

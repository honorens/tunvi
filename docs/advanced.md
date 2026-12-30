# For experts

## Images

| Image | Contents | Size |
|---|---|---|
| `ghcr.io/honorens/tunvi` | official Xray release binary (SHA-256 verified) + `geoip.dat` on `scratch`; ~20 MiB RAM | ~49 MB |
| `ghcr.io/honorens/tunvi-guard` | Alpine + nftables + `guard.sh` + bundled scanner list | ~18 MB |

Both are published for `linux/amd64` and `linux/arm64`.

## Modes

**TLS** (default without an existing proxy configuration)

```text
             :443 ┌─────────┐  secret path   ┌──────┐
 client ─────────▶│  Caddy  │───────────────▶│ Xray │──▶ internet
 anyone else ────▶│  (TLS)  │──▶ 404         └──────┘
                  └─────────┘                127.0.0.1
```

Caddy terminates TLS with a certificate for your domain and forwards only the secret XHTTP path.

**Reality** (`--mode reality`, in the app **More options → Reality mode**)

```text
             :443 ┌───────────┐
 client ─────────▶│   Xray    │──▶ internet
 anyone else ────▶│ (Reality) │───────────────▶┌───────┐
                  └───────────┘  byte for byte │ Caddy │──▶ 404
                                               └───────┘ 127.0.0.1:8443
```

Clients with the Reality key get the tunnel; any other TLS connection is forwarded to Caddy, which
serves your domain with its real certificate. The SNI is your own domain ("self-SNI"), so the server
never impersonates a third-party site. Caddy still needs port 80 for the ACME HTTP-01 challenge.

**Proxy** (automatic on an opted-in host, or `--mode proxy`): see [below](#behind-an-existing-web-server).

In all modes: `flow: xtls-rprx-vision`, VLESS Encryption (X25519 auth), egress over IPv4 only, private
ranges blocked (clients cannot reach services on the VPS loopback), and by default Russian
destinations blackholed (`.ru`, `.su`, `.xn--p1ai`, `geoip:ru`).

## What the installer does

```text
 your computer or phone                        server
 ──────────────────────                        ──────────────────────────────────────
 app / CLI ── SSH ── install.sh + files ─────▶ check   ownership, sockets or shared proxy
     ▲                                         docker  reuse, or bootstrap on a new host
     │                                         config  stage keys and validate Compose
     │                                         start   compose up, publish managed route
     └──────────── progress, link ──────────── verify  valid certificate, 404 page
```

- The server files are embedded in the apps, so an app always installs exactly its own version.
  The one-line command downloads them from the latest release.
- The password is sent only after the host key is accepted, travels over standard input and is never stored.
- The installer owns a private `/opt/tunvi` directory and the Compose project `tunvi`. It checks
  an installation marker and Docker labels, ignores ambient Compose overrides, and never cleans up
  other projects or orphans. It won't adopt an old or manual installation. Back those up separately.
- `--new-link` rotates credentials. Repeating an unchanged installation keeps the link and
  container. Switching deployment modes or replacing a shared hostname requires explicit removal.
- It never edits UFW or firewalld. Standalone ports must be open at the provider and on the host.
  On systems without a container runtime, a standalone install can add curl, CA certificates and
  Docker from existing signed APT repositories without package removals. If the distribution
  does not provide a modern Compose plugin, install Docker and Compose first. On existing Docker
  hosts install missing dependencies yourself.

| `install.sh` | Effect |
|---|---|
| `--check` | preview without changing packages, files in the installation, or services |
| `--mode tls\|reality\|proxy` | require a mode instead of automatic selection |
| `--new-link` | replace all keys and apply the options below |
| `--link`, `--uninstall` | show the link; remove everything except Docker |
| `TUNVI_NAME=NL-2` | the [name in the apps](clients.md#names-and-countries) (CLI: `-name NL-2`); keeps the keys. By default the country of the server, which the installer asks Cloudflare for once; an own name is kept |
| `BLOCK_RU=0` | do not blackhole Russian destinations (CLI: `-allow-ru`) |
| `OUTBOUND_IP=203.0.113.7` | send traffic out through a second public IPv4 |
| `GUARD=0` or `GUARD=1` | standalone only; enabled by default only when bootstrapping Docker |
| `XRAY_IMAGE=…`, `GUARD_IMAGE=…` | use other images |

Variables go after `sudo`: `sudo BLOCK_RU=0 bash /opt/tunvi/install.sh --new-link`.

## By hand

`setup.sh` only generates files; you need Docker with the Compose plugin and a domain with an A record.
Use a private directory: the container user also needs read access to `xray/config.json`.

```sh
git clone https://github.com/honorens/tunvi && cd tunvi
./setup.sh vpn.example.com                  # or: ./setup.sh --mode reality vpn.example.com
docker compose up -d
```

It writes `xray/config.json`, `.env`, `allow.txt` and `client/` (`link.txt`, `client.json`,
`caddy.txt`). These contain secrets and are git-ignored. After `./setup.sh --force`, which regenerates
all keys, run `docker compose up -d --force-recreate`.

## Behind an existing web server

```text
             :443 ┌──────────────┐  secret path   ┌───────┐
 client ─────────▶│  your Caddy  │───────────────▶│ tunvi │──▶ internet
 visitors ───────▶│              │──▶ your sites  └───────┘
                  └──────────────┘        Docker network "web"
```

### Managed Docker Caddy

The installer never guesses which web server to modify. A host administrator enables this mode once.
Use a dedicated DNS name with a direct A record, Linux, rootful local Docker with a recent Compose
plugin, Python 3.9+, `ip`, `getent`, `flock`, `curl` and CA certificates. Caddy needs a readable
root-owned directory bind, the `caddy`, `test` and `wget` commands, the local admin API on
`127.0.0.1:2019` **inside** its container, and HTTPS reachable on host loopback. Never publish the
admin API. The official Alpine image works.

1. Create a root-owned `sites.d` directory alongside your Caddyfile. Bind the **directory**, not
   a single file, read-only to `/etc/caddy` so atomic renames are visible. Keep an independent,
   user-defined Docker bridge for Caddy and the tunnel if possible. Example additions to your
   proxy's existing Compose file (merge them, don't replace existing networks or data volumes):

   ```yaml
   services:
     caddy:
       volumes:
         - /srv/proxy/conf:/etc/caddy:ro
       networks: [web, vpn]
   networks:
     vpn: { name: shared-vpn }
   ```

2. Add `import sites.d/*.caddy` at the top level of `/srv/proxy/conf/Caddyfile`. Validate the
   configuration, apply any mount/network changes to Caddy alone and verify your existing sites.
   Use the actual paths, network **name** and container **name** on your machine.
3. Create `/etc/tunvi/proxy.json` as root (0600). All ancestors and the sites directory must be
   root-owned, not symlinks and not writable by group or others:

   ```json
   {
     "container": "caddy",
     "network": "shared-vpn",
     "config": "/etc/caddy/Caddyfile",
     "sites": "/srv/proxy/conf/sites.d"
   }
   ```

4. Run `npx tunvi check -domain vpn.example.com my-vps` and then
   `npx tunvi install -domain vpn.example.com my-vps`. The default mode notices the descriptor.
   `-mode proxy` explicitly requires it. `check` inspects live state; only `install` can test
   image availability, certificate issuance and the final route.

One unprivileged Xray container joins that network. It has no host ports, firewall privileges or
Docker socket. The installer adds just `<domain>.caddy` and never edits the main Caddyfile. It
checks live configuration against the files, refuses exact or wildcard collisions, validates the
result before reloading, and checks that unrelated routes didn't change. On a failed activation
it tries to restore the previous installation. Investigate any reported recovery directory
before retrying. Updates and removal require the managed site to match its saved bytes.
Removal does not delete shared certificates, networks, the opt-in descriptor or other sites.

### Other proxies and existing hostnames

For nginx, host Caddy or a name already served by a site, manage the route yourself. Keep the manual
project separate from the installer. Use an external Docker network reachable by your proxy:

```sh
PROXY_NETWORK=web ./setup.sh --mode proxy vpn.example.com
docker compose up -d                      # the "tunvi" service on network "web"
```

Paste `client/caddy.txt` into the site block of `vpn.example.com` and reload Caddy. No ports are
published. A subdomain covered by an existing wildcard certificate works well: no new certificate is
issued, so the name does not appear in Certificate Transparency logs, and every other path on that
host keeps going to the site's normal handlers. Response compression (`encode`) in the block is fine.

`PROXY_NETWORK`, `PROXY_UPSTREAM` and `XRAY_PORT` set the network, DNS alias and port.
Proxy mode never runs a host firewall guard.

### Mixed direct and proxied domains

Moving authoritative DNS to Cloudflare and enabling its web proxy are separate changes. Export
the full zone, verify records at the new nameservers, handle [DNSSEC delegation](https://developers.cloudflare.com/dns/dnssec/)
before switching NS, and check ACME renewal (especially DNS-01 for wildcards). Start with DNS-only
records. Keep the VPN hostname **DNS only**, whichever name you use. Proxy eligible HTTPS/WSS
hosts individually after edge certificate activation, using **Full (strict)**. Check non-HTTP
services against [supported ports](https://developers.cloudflare.com/fundamentals/reference/network-ports/).

A direct name publishes its IP. If that IP is shared, protect the **web virtual hosts** at the
origin too: require trusted proxy source ranges or per-host authenticated origin pulls, reject
direct web requests, and trust forwarded client IPs only from verified peers. Do not globally
restrict 443 to the CDN while a direct VPN uses it. Separate infrastructure is needed to isolate
the web origin from direct network attacks. Test both the direct VPN and web origin restrictions
before retiring the previous DNS configuration.

## Guard

The guard drops packets from known scanner networks, **only on ports 80 and 443**, so it can
never lock you out of SSH. It filters in `prerouting` before Docker's DNAT, so it covers every
service on those ports, including ones published by other containers. It owns a single nftables
table (`inet tunvi_guard`) that is removed when the container stops.

- The list is `guard/scanners.txt` in this repository. `guard/update.py` rebuilds it from the
  upstream sources listed in its header; the `blocklist` workflow runs it daily and opens a pull
  request, so every change is reviewed before it reaches servers.
- The container starts with the list bundled in the image and then refreshes it daily from
  this repository (`GUARD_LIST_URL`). A download that is invalid or has fewer than 50 networks
  is ignored and the current rules stay in place.
- `allow.txt` lists addresses that are never blocked; the setup adds your SSH client address.
  Run `docker compose restart guard` after editing it.
- `docker compose exec guard nft list table inet tunvi_guard` shows the rules and drop counters.

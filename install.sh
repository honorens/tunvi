#!/usr/bin/env bash
# Install a private Compose project, either standalone or behind an opted-in Docker Caddy.
#
#   curl -fsSL https://github.com/honorens/tunvi/releases/latest/download/install.sh | sudo bash
#   sudo ./install.sh vpn.example.com                   the same, with your own domain
#   sudo ./install.sh --check vpn.example.com           plan without installing anything
#   sudo ./install.sh --mode reality vpn.example.com    Reality instead of TLS
#   sudo ./install.sh --new-link                        replace all keys (old links stop working)
#   sudo ./install.sh --link                            show the link again
#   sudo ./install.sh --uninstall                       remove tunvi (Docker stays)
#
# Without a domain it uses <server-ip>.sslip.io, which works out of the box.
# Running it again updates the server and keeps the link.
#
# Environment: BLOCK_RU, GUARD, OUTBOUND_IP, XRAY_IMAGE, GUARD_IMAGE (see setup.sh)
#              TUNVI_NAME=<name in the apps, such as NL-2; default: the country of the server>
#              DEFAULT_DOMAIN=<domain for a new setup when none is given>
#              TUNVI_DIR=/opt/tunvi  TUNVI_RELEASE=<base URL of the release files>
set -Eeuo pipefail
umask 077

DIR=${TUNVI_DIR:-/opt/tunvi}
RELEASE=${TUNVI_RELEASE:-https://github.com/honorens/tunvi/releases/latest/download}
FILES=(VERSION install.sh setup.sh compose.yaml compose.proxy.yaml Dockerfile .dockerignore caddy guard)
VERIFY_SECONDS=${VERIFY_SECONDS:-120}
PROXY_CONFIG=/etc/tunvi/proxy.json
ACTION=install MODE='' DOMAIN='' NEW_LINK=0 EVENTS=0 TMP='' SRC=''
OWNER='' TX='' SWAPPED=0 ROUTED=0 NEED_DOCKER=0

usage() {
  cat <<'USAGE'
Usage: install.sh [--check] [--mode tls|reality|proxy] [--new-link] [domain]
       install.sh --link | --uninstall

  --check       show the plan; do not install or change services
  --mode MODE   auto by default: proxy with /etc/tunvi/proxy.json, otherwise tls
  --new-link    replace all keys; old links stop working
  --link        show the link of the installed server
  --uninstall   remove tunvi, its keys and certificates (Docker stays)
  --events      machine-readable progress, used by the tunvi apps

Without a domain, <server-ip>.sslip.io is used.
USAGE
}

# --- output -------------------------------------------------------------------------------
# With --events every line on stdout is "@tv <event> <arguments>"; everything else is on stderr.
if [[ -t 1 ]]; then BOLD=$'\e[1m' DIM=$'\e[2m' AMBER=$'\e[33m' GREEN=$'\e[32m' RED=$'\e[31m' OFF=$'\e[0m'
else BOLD='' DIM='' AMBER='' GREEN='' RED='' OFF=''; fi

emit() { printf '@tv %s\n' "$*"; }
step() { # id title
  if [[ $EVENTS == 1 ]]; then emit "step $1"; else printf '%s●%s %s\n' "$AMBER" "$OFF" "$2"; fi
}
warn() { # code message
  if [[ $EVENTS == 1 ]]; then emit "warn $1 $2"; else printf '%s!%s %s\n' "$AMBER" "$OFF" "$2" >&2; fi
}
die() { # code message
  trap - ERR
  if [[ $EVENTS == 1 ]]; then emit "error $1 $2"; else printf '%s✗ %s%s\n' "$RED" "$2" "$OFF" >&2; fi
  exit 1
}
trap 'die internal "Unexpected error in install.sh, line $LINENO."' ERR

# Command output is only interesting when something fails, or as a log in the apps.
quiet() {
  # 9>&-: background services must not inherit the lock.
  if [[ $EVENTS == 1 ]]; then "$@" </dev/null >&2 9>&-; return; fi
  local log="$TMP/command.log"
  "$@" </dev/null >"$log" 2>&1 9>&- || { tail -n 20 "$log" >&2; return 1; }
}

# --- helpers ------------------------------------------------------------------------------
setting() { sed -n "s/^$1=//p" "${2:-$DIR}/.env"; }
installed() { [[ -n "$OWNER" ]]; }

# Never inherit a different project, override file, profile, or image from the SSH session.
compose_at() {
  local root=$1 file=compose.yaml
  shift
  [[ $(setting MODE "$root") != proxy ]] || file=compose.proxy.yaml
  env -u MODE -u XRAY_IMAGE -u GUARD_IMAGE -u XRAY_USER -u TUNVI_ID -u PROXY_NETWORK -u PROXY_UPSTREAM \
    docker compose -p tunvi --env-file "$root/.env" -f "$root/$file" "$@"
}
compose() { compose_at "$DIR" "$@"; }

site() { python3 -I "$SRC/caddy/sites.py" --config "$PROXY_CONFIG" "$@"; }

# Never replace a hand-edited Compose file or discard an operator's unrelated files.
# The guard allowlist is intentionally editable and is preserved on update.
manifest() {
  (cd "$1" && find . -mindepth 1 ! -path ./.managed ! -path ./allow.txt -print0 |
    LC_ALL=C sort -z | while IFS= read -r -d $'\0' path; do
      if [[ -d "$path" ]]; then printf 'dir %q\n' "$path"
      elif [[ -f "$path" ]]; then sha256sum -- "$path" || exit 1
      else exit 1; fi
    done)
}

# Never delete an unrecognised directory, including a previous manual setup.
check_directory() {
  local parent
  parent=$(dirname -- "$DIR")
  [[ "$DIR" == /* && "$DIR" != / && "$(realpath -m -- "$DIR")" == "$DIR" && -d "$parent" ]] ||
    die conflict 'Use an absolute installation path under an existing directory, without symlinks.'
  while [[ "$parent" != / ]]; do
    [[ -O "$parent" && -z $(find "$parent" -maxdepth 0 -perm /022 -print) ]] ||
      die conflict 'The installation path must be controlled by root.'
    parent=$(dirname -- "$parent")
  done
  [[ -e "$DIR" ]] || return 0
  [[ -d "$DIR" && -O "$DIR" && $(stat -c %a "$DIR") == 700 &&
     -s "$DIR/.tunvi" && -s "$DIR/.managed" && -s "$DIR/.env" && -f "$DIR/allow.txt" &&
     -s "$DIR/client/link.txt" && -s "$DIR/xray/config.json" &&
     -z $(find "$DIR" -type l -print -quit) ]] || die conflict "$DIR is not a complete managed tunvi installation."
  OWNER=$(<"$DIR/.tunvi")
  [[ "$OWNER" =~ ^[a-f0-9]{32}$ && $(setting TUNVI_ID) == "$OWNER" ]] ||
    die conflict 'The installation marker does not match the configuration.'
  if [[ "$ACTION" != link ]] && ! manifest "$DIR" | cmp -s - "$DIR/.managed"; then
    die conflict 'Files in the managed installation have changed. Back up and review them first.'
  fi
}

check_project() {
  local resources name id
  # Compose uses project labels, not directory names, to decide what it may replace.
  resources=$(docker ps -a --filter label=com.docker.compose.project=tunvi \
    --format '{{.Names}}:{{.Label "io.github.honorens.tunvi.install"}}')
  while IFS=: read -r name id; do
    [[ -z "$name" || ( -n "$OWNER" && "$id" == "$OWNER" ) ]] ||
      die conflict 'The Docker Compose project "tunvi" is already in use.'
  done <<<"$resources"
  resources=$(docker volume ls --format '{{.Name}}:{{.Label "io.github.honorens.tunvi.install"}}')
  while IFS=: read -r name id; do
    case "$name" in
      tunvi_caddy_data|tunvi_caddy_config)
        [[ -n "$OWNER" && "$id" == "$OWNER" ]] || die conflict "Docker volume $name is not owned by this installation." ;;
    esac
  done <<<"$resources"
}

# "curl --retry" gives up on dropped connections, and --retry-all-errors needs a newer curl.
download() { # url file
  local attempt
  for attempt in 1 2 3 4 5; do
    if curl -fsSL --connect-timeout 20 -o "$2" "$1"; then return 0; fi
    sleep "$attempt"
  done
  return 1
}

public_ipv4() {
  local ip
  ip=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -nE 's/.* src ([0-9.]+).*/\1/p' | head -n1)
  # Many clouds give the machine a private address and translate it.
  if [[ -z "$ip" || "$ip" =~ ^(10\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.) ]]; then
    ip=$(curl -4fsS --max-time 10 https://checkip.amazonaws.com || true)
  fi
  [[ "$ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || return 1
  printf '%s' "$ip"
}

# --- preflight: no package, service, firewall or configuration changes ----------------------
check_system() {
  [[ $(uname -s) == Linux ]] || die unsupported_os 'tunvi needs a Linux server.'
  case "$(uname -m)" in
    x86_64|aarch64|arm64) ;;
    *) die unsupported_arch "Unsupported processor: $(uname -m). A 64-bit x86 or ARM server is needed." ;;
  esac
  if ! command -v docker >/dev/null; then
    if installed || [[ "$MODE" == proxy ]] || command -v containerd >/dev/null || command -v podman >/dev/null ||
      command -v dockerd >/dev/null || [[ -S /var/run/docker.sock || -e /etc/docker/daemon.json ]] ||
      { [[ -d /var/lib/docker ]] && [[ -n $(find /var/lib/docker -mindepth 1 -maxdepth 1 -print -quit) ]]; }; then
      die docker 'No working Docker CLI. Refusing to replace an existing container runtime.'
    fi
    if ! command -v apt-get >/dev/null || ! command -v apt-cache >/dev/null; then
      die packages 'Install Docker Engine and Compose v2 on this distribution before running tunvi.'
    fi
    NEED_DOCKER=1
    return
  fi
  if ! docker info >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
    die docker 'Docker is installed but the local daemon or Compose plugin is unavailable.'
  fi
  check_project
  command -v curl >/dev/null || die packages 'This server needs curl and ca-certificates.'
}

check_ports() {
  local port ports=(80 443) used published=''
  [[ "$MODE" != reality ]] || ports+=(8443)
  [[ -r /proc/net/tcp && -r /proc/net/udp ]] || die port_busy 'Cannot inspect the listening sockets on this server.'
  # Check both IP families, including UDP/443. No reliance on ss, process names or docker-proxy.
  used=$(awk 'FNR>1 && (($4=="0A" && FILENAME~/tcp/) || ($4=="07" && FILENAME~/udp/ && $2~/:01BB$/)) {
    sub(/^.*:/, "", $2); print $2
  }' /proc/net/tcp* /proc/net/udp*)
  if [[ $NEED_DOCKER == 0 ]]; then published=$(docker ps --format '{{.Ports}}'); fi
  for port in "${ports[@]}"; do
    if grep -qx "$(printf '%04X' "$port")" <<<"$used" || [[ "$published" == *":$port->"* ]]; then
      die port_busy "Port $port is already in use. No services were stopped."
    fi
  done
}

check_proxy() {
  local args=(check "$DOMAIN" --upstream tunvi) network
  [[ -f "$PROXY_CONFIG" ]] || die proxy "Shared mode requires $PROXY_CONFIG."
  [[ ${GUARD:-0} == 0 && -z ${OUTBOUND_IP:-} ]] || die usage 'Shared mode never uses a firewall guard or OUTBOUND_IP.'
  command -v python3 >/dev/null || die packages 'Shared mode needs Python 3 on the server.'
  if installed; then
    [[ -s "$DIR/client/site.caddy" ]] || die conflict 'The managed site is missing.'
    args+=(--expected "$DIR/client/site.caddy")
  fi
  network=$(site "${args[@]}") || die proxy 'The shared proxy is not ready or the domain is already in use.'
  if installed && [[ $(setting PROXY_NETWORK) != "$network" ]]; then
    die conflict 'The configured proxy network has changed.'
  fi
  export PROXY_NETWORK="$network" PROXY_UPSTREAM=tunvi GUARD=0
}

source_files() {
  # Piped into bash there is no script file, so fetch the files of the latest release.
  if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then SRC=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd); fi
  if [[ -z "$SRC" || ! -f "$SRC/setup.sh" ]]; then
    SRC="$TMP/release"; mkdir -p "$SRC"
    download "$RELEASE/tunvi-server.tar.gz" "$TMP/server.tar.gz" ||
      die download 'Could not download tunvi.'
    tar -xzf "$TMP/server.tar.gz" -C "$SRC"
  fi
}

# The apps show the flag and the servers of a country together if the name of a server is a
# country code with an optional number. Without TUNVI_NAME this asks Cloudflare, once, where
# the server is. Any other name stays, also when the keys change.
name_link() {
  local file=$1 link previous='' name=${TUNVI_NAME:-}
  link=$(<"$file")
  if [[ -z "$name" ]]; then
    ! installed || previous=$(<"$DIR/client/link.txt")
    name=${previous#*#}
    if [[ "$name" =~ ^(tunvi-|tunnelvision-|$) ]]; then
      name=$(curl -qfsS --max-time 5 https://www.cloudflare.com/cdn-cgi/trace 2>/dev/null |
        sed -nE 's/^loc=([A-Z]{2})$/\1/p') || return 0
      [[ -n "$name" && "$name" != XX ]] || return 0
    fi
  fi
  printf '%s#%s\n' "${link%%#*}" "${name// /%20}" > "$file"
}

candidate() { LC_ALL=C apt-cache policy "$1" | awk '$1=="Candidate:" && $2!="(none)" {print $2}'; }

install_docker() {
  step docker 'Preparing Docker'
  [[ $NEED_DOCKER == 1 ]] || return 0
  # Only bootstrap a server that has no container runtime. Never enable, upgrade or
  # restart a pre-existing Docker daemon, and never touch a shared host's packages.
  if command -v cloud-init >/dev/null; then cloud-init status --wait >/dev/null 2>&1 </dev/null || true; fi
  printf 'DPkg::Lock::Timeout "300";\nAcquire::Retries "5";\n' > "$TMP/apt.conf"
  export APT_CONFIG="$TMP/apt.conf"
  # Use only the system's signed repositories, never run a downloaded shell script as root.
  quiet apt-get -q update || die packages 'Could not refresh the package lists.'
  local packages=() version
  version=$(candidate docker-compose)
  if [[ -n $(candidate docker-compose-v2) ]]; then
    packages=(docker.io docker-compose-v2)
  elif [[ -n "$version" ]] && dpkg --compare-versions "$version" ge 2.24; then
    packages=(docker.io docker-compose)
  elif [[ -n $(candidate docker-ce) && -n $(candidate docker-compose-plugin) ]]; then
    packages=(docker-ce docker-ce-cli containerd.io docker-compose-plugin)
  else
    die packages 'No Compose v2 package is available. Install Docker Engine and Compose first.'
  fi
  command -v curl >/dev/null || packages+=(curl)
  [[ -s /etc/ssl/certs/ca-certificates.crt ]] || packages+=(ca-certificates)
  quiet env DEBIAN_FRONTEND=noninteractive apt-get install -yq --no-remove --no-install-recommends "${packages[@]}" ||
    die docker 'Docker could not be installed without removing packages.'
  if ! docker info >/dev/null 2>&1; then quiet systemctl enable --now docker || die docker 'Docker did not start.'; fi
  if ! docker info >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
    die docker 'Docker or its Compose plugin is unavailable.'
  fi
  check_project
}

# --- prepare and validate everything before replacing a working installation -----------------
configure() {
  step config 'Preparing the tunnel configuration'
  local next f image version
  TX=$(mktemp -d "$(dirname "$DIR")/.tunvi.XXXXXXXX")
  next="$TX/next"
  mkdir "$next"
  for f in "${FILES[@]}"; do cp -R "$SRC/$f" "$next/"; done
  if installed; then
    cp -a "$DIR/.tunvi" "$DIR/allow.txt" "$next/"
    if [[ $NEW_LINK == 0 ]]; then cp -a "$DIR/.env" "$DIR/client" "$DIR/xray" "$next/"; fi
  else
    od -An -tx1 -N16 /dev/urandom | tr -d ' \n' > "$next/.tunvi"
  fi
  TUNVI_ID=$(<"$next/.tunvi")
  # The image workflow publishes the exact Xray release named by this Dockerfile.
  version=$(sed -n 's/^ARG XRAY_VERSION=//p' "$next/Dockerfile")
  XRAY_IMAGE=${XRAY_IMAGE:-ghcr.io/honorens/tunvi:xray-$version}
  GUARD_IMAGE=${GUARD_IMAGE:-ghcr.io/honorens/tunvi-guard:$(<"$next/VERSION")}
  export TUNVI_ID XRAY_IMAGE GUARD_IMAGE
  if [[ ! -s "$next/.env" ]]; then
    # A guard changes host-wide nftables rules. Default it on only for a fresh Docker bootstrap.
    if installed && [[ $(setting COMPOSE_PROFILES) == guard ]]; then GUARD=${GUARD:-1}; fi
    export GUARD=${GUARD:-$NEED_DOCKER}
    if [[ "$MODE" == proxy ]]; then
      docker image inspect "$XRAY_IMAGE" >/dev/null 2>&1 || quiet docker pull -q "$XRAY_IMAGE" ||
        die download 'The published Xray image is unavailable. No local build was attempted.'
    fi
    # setup.sh writes the secret link to stdout. Never send it to the progress log.
    bash "$next/setup.sh" --force --mode "$MODE" "$DOMAIN" </dev/null >/dev/null ||
      die config 'Could not create the server configuration.'
  else
    sed -i '/^XRAY_IMAGE=/d; /^GUARD_IMAGE=/d' "$next/.env"
    printf 'XRAY_IMAGE=%s\nGUARD_IMAGE=%s\n' "$XRAY_IMAGE" "$GUARD_IMAGE" >> "$next/.env"
  fi
  name_link "$next/client/link.txt"
  quiet compose_at "$next" config -q || die config 'The Docker Compose configuration is invalid.'
  local images
  images=$(compose_at "$next" config --images)
  while read -r image; do
    if ! docker image inspect "$image" >/dev/null 2>&1 && ! quiet docker pull -q "$image"; then
      if [[ "$image" == "$GUARD_IMAGE" ]]; then
        quiet compose_at "$next" build -q guard || die download 'Could not prepare the guard image.'
      else
        die download "Could not prepare $image."
      fi
    fi
  done <<<"$images"
  manifest "$next" > "$next/.managed"
  if installed; then
    if diff -qr "$DIR" "$next" >/dev/null; then return; fi
    mv "$DIR" "$TX/previous"
  fi
  mv "$next" "$DIR"
  SWAPPED=1
}

start() {
  step start 'Starting the tunnel'
  local args=(up -d --no-build --pull never --wait --wait-timeout 30)
  # File bind mounts pin an inode. A changed config requires a new container.
  [[ $SWAPPED == 0 ]] || args+=(--force-recreate)
  quiet compose "${args[@]}" || die start 'The containers did not start.'
  if [[ "$MODE" == proxy && $SWAPPED == 1 ]]; then
    args=(put "$DOMAIN" "$DIR/client/site.caddy")
    if installed; then args+=(--expected "$TX/previous/client/site.caddy"); fi
    site "${args[@]}" >/dev/null || die proxy 'Could not publish the new site.'
    ROUTED=1
  fi
}

# Roll back only resources staged by this invocation. Keep the old files on disk if recovery fails.
rollback() {
  if [[ $ROUTED == 1 ]]; then
    if installed; then
      site put "$DOMAIN" "$TX/previous/client/site.caddy" --expected "$DIR/client/site.caddy" >/dev/null || return 1
    else
      site remove "$DOMAIN" --expected "$DIR/client/site.caddy" >/dev/null || return 1
    fi
  fi
  if installed; then
    if [[ $SWAPPED == 1 ]]; then mv "$DIR" "$TX/failed" || return 1; fi
    mv "$TX/previous" "$DIR" || return 1
    quiet compose up -d --no-build --pull never --force-recreate || return 1
  else
    quiet compose down -v || return 1
    mv "$DIR" "$TX/failed" || return 1
  fi
}

cleanup() {
  local status=$?
  trap - EXIT ERR HUP INT TERM
  if [[ -n "$TX" ]]; then
    if [[ $status != 0 && ( $SWAPPED == 1 || -d "$TX/previous" ) ]] && ! rollback; then
      echo "Automatic recovery was incomplete. Inspect $TX and $DIR before retrying." >&2
    else
      rm -rf -- "$TX"
    fi
  fi
  [[ -z "$TMP" ]] || rm -rf -- "$TMP"
  exit "$status"
}

# The decoy site answers 404 with a trusted certificate as soon as everything works.
verify() {
  step verify 'Verifying HTTPS'
  local deadline=$((SECONDS + VERIFY_SECONDS)) code reason
  while ((SECONDS < deadline)); do
    code=$(curl -qs --noproxy '*' -o /dev/null -w '%{http_code}' --max-time 10 --resolve "$DOMAIN:443:127.0.0.1" "https://$DOMAIN/" || true)
    if [[ "$code" == 404 ]]; then return; fi
    sleep 2
  done
  # A crashing container is our problem, not one of the firewall or the domain.
  if [[ -n $(compose ps -q --status restarting --status exited) ]]; then
    die start 'A container keeps stopping.'
  fi
  if [[ "$MODE" == proxy ]]; then die certificate "Could not verify the shared HTTPS route for $DOMAIN."; fi
  reason=$(compose logs --no-color --tail 200 caddy 2>/dev/null | grep -oE '"detail":"[^"]+' | tail -n1 | cut -d'"' -f4 || true)
  warn certificate "No certificate for $DOMAIN yet.${reason:+ $reason}"
}

show_link() {
  local link; link=$(<"$DIR/client/link.txt")
  if [[ $EVENTS == 1 ]]; then emit "domain $(setting DOMAIN)"; emit "link $link"; return; fi
  printf '\n%s✓ Your server is set up.%s Import this link in your VPN app:\n\n%s%s%s\n\n' "$GREEN" "$OFF" "$BOLD" "$link" "$OFF"
  if [[ -t 1 ]] && command -v qrencode >/dev/null; then
    printf %s "$link" | qrencode -t ANSIUTF8 -m 1
  fi
  printf '%sAnyone with this link can use your server: share it only privately.\n' "$DIM"
  printf 'Apps: https://github.com/honorens/tunvi/blob/main/docs/clients.md%s\n' "$OFF"
}

choose_domain() {
  local ip answer=''
  if installed && [[ $NEW_LINK == 0 ]]; then
    # Another domain or mode needs new keys; never break working links silently.
    if [[ -n "$DOMAIN" && "$DOMAIN" != "$(setting DOMAIN)" || -n "$MODE" && "$MODE" != "$(setting MODE)" ]]; then
      die exists "This server is already set up for $(setting DOMAIN) ($(setting MODE) mode). Create a new link to replace it."
    fi
  fi
  if installed; then
    DOMAIN=${DOMAIN:-$(setting DOMAIN)} MODE=${MODE:-$(setting MODE)}
    if [[ "$MODE" != "$(setting MODE)" || ( "$MODE" == proxy && "$DOMAIN" != "$(setting DOMAIN)" ) ]]; then
      die conflict 'To change installation mode or replace a shared domain, first remove the managed installation.'
    fi
  elif [[ -z "$MODE" && ( -e "$PROXY_CONFIG" || -L "$PROXY_CONFIG" ) ]]; then
    MODE=proxy
  fi
  MODE=${MODE:-tls} DOMAIN=${DOMAIN:-${DEFAULT_DOMAIN:-}}
  if [[ -z "$DOMAIN" ]]; then
    ip=$(public_ipv4) || die no_ipv4 'This server has no public IPv4 address.'
    DOMAIN="${ip//./-}.sslip.io"
    if [[ $EVENTS == 0 && "$ACTION" == install ]] && { : </dev/tty; } 2>/dev/null; then
      printf 'Domain that points to %s [%s%s%s]: ' "$ip" "$BOLD" "$DOMAIN" "$OFF" >/dev/tty
      read -r answer </dev/tty || true
      DOMAIN=${answer:-$DOMAIN}
    fi
  fi
  [[ "$MODE" =~ ^(tls|reality|proxy)$ && ${#DOMAIN} -le 253 &&
     "$DOMAIN" =~ ^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])$ ]] ||
    die usage 'Invalid domain or installation mode.'
  [[ -z ${TUNVI_NAME:-} || "$TUNVI_NAME" =~ ^[A-Za-z0-9][A-Za-z0-9\ ._-]{0,63}$ ]] ||
    die usage 'TUNVI_NAME takes letters, digits, spaces, dots, dashes and underscores.'
}

check_dns() {
  # A shared site must be dedicated to this origin, not another server or a CDN.
  local addresses local_ips addr public=''
  addresses=$(getent ahosts "$DOMAIN" | awk '{print $1}' | sort -u) ||
    die dns "No address found for $DOMAIN."
  local_ips=$(ip -o addr show | awk '{split($4,a,"/"); print a[1]}')
  while read -r addr; do
    if ! grep -Fxq "$addr" <<<"$local_ips"; then
      if [[ -z "$public" ]]; then public=$(public_ipv4) || die dns 'Could not identify the origin address.'; fi
      [[ "$addr" == "$public" ]] || die dns "$DOMAIN does not point directly to this server."
    fi
  done <<<"$addresses"
}

plan() {
  local action=install details
  if installed; then action=update; fi
  if [[ "$MODE" == proxy ]]; then
    details="existing Caddy on $PROXY_NETWORK, one unprivileged container, no published ports or firewall changes"
  else
    details="standalone, ports 80 and 443"
    if [[ $NEED_DOCKER == 1 ]]; then details+=", install Docker"; else details+=", reuse Docker"; fi
    if [[ "$MODE" == reality ]]; then details+=", loopback port 8443"; fi
    if [[ ${GUARD:-$NEED_DOCKER} == 1 ]] || { installed && [[ $(setting COMPOSE_PROFILES) == guard ]]; }; then
      details+=", host firewall guard"
    fi
  fi
  if [[ $EVENTS == 1 ]]; then emit "plan $action $DOMAIN ($MODE): $details"
  else printf '%s %s (%s): %s\n' "$action" "$DOMAIN" "$MODE" "$details"; fi
}

uninstall() {
  step remove 'Removing tunvi'
  if [[ "$MODE" == proxy ]]; then
    site remove "$DOMAIN" --expected "$DIR/client/site.caddy" >/dev/null ||
      die proxy 'Refusing to remove a changed or unverified shared route.'
  fi
  if ! quiet compose down -v; then
    if [[ "$MODE" == proxy ]]; then site put "$DOMAIN" "$DIR/client/site.caddy" >/dev/null || true; fi
    die docker 'The containers could not be removed.'
  fi
  rm -rf -- "${DIR:?}"
  if [[ $EVENTS == 0 ]]; then printf '%s✓ Removed.%s\n' "$GREEN" "$OFF"; fi
}

main() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --mode) [[ $# -ge 2 ]] || die usage '--mode needs tls, reality or proxy'; MODE=$2; shift ;;
      --new-link) NEW_LINK=1 ;;
      --check|--link|--uninstall)
        [[ $ACTION == install ]] || die usage 'Choose only one action.'
        ACTION=${1#--} ;;
      --events) EVENTS=1 ;;
      -h|--help) usage; exit ;;
      -*) die usage "Unknown option: $1" ;;
      *) [[ -z "$DOMAIN" ]] || die usage 'Choose only one domain.'
         DOMAIN=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]'); DOMAIN=${DOMAIN%.} ;;
    esac
    shift
  done
  [[ "$MODE" =~ ^(|tls|reality|proxy)$ ]] || die usage 'The mode must be tls, reality or proxy.'
  [[ $ACTION == install || $NEW_LINK == 0 ]] || die usage '--new-link is for installation only.'
  [[ $EUID == 0 ]] || die not_root 'Administrator rights are needed: run this with sudo.'
  [[ "$VERIFY_SECONDS" =~ ^[0-9]{1,4}$ ]] || die usage 'Invalid HTTPS verification timeout.'
  # Docker must operate on this server. In particular, never use a remote Docker context.
  unset DOCKER_CONTEXT
  export DOCKER_HOST=unix:///var/run/docker.sock
  unset "${!COMPOSE_@}"
  unset TUNVI_ID
  TMP=$(mktemp -d)
  trap cleanup EXIT
  trap 'exit 1' HUP INT TERM
  if [[ "$ACTION" != check ]]; then
    exec 9>/run/tunvi.lock
    flock -n 9 || die conflict 'Another tunvi operation is in progress.'
  fi
  check_directory
  if [[ "$ACTION" == link || "$ACTION" == uninstall ]]; then
    installed || die not_installed 'tunvi is not installed on this server.'
    if [[ "$ACTION" == link ]]; then show_link; return; fi
  fi
  step check 'Checking the server'
  choose_domain
  check_system
  if [[ "$MODE" == proxy ]]; then
    source_files
    check_proxy
    if [[ $ACTION != uninstall ]]; then check_dns; fi
  elif ! installed; then
    check_ports
  fi
  case "$ACTION" in
    check) plan; return ;;
    uninstall) uninstall; return ;;
  esac
  install_docker
  [[ -n "$SRC" ]] || source_files
  configure
  start
  verify
  show_link
}

main "$@"

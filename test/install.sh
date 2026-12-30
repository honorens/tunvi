#!/usr/bin/env bash
# Exercise the CLI against both an empty Ubuntu server and a multi-project Docker Caddy host.
#   test/install.sh             ports 127.0.0.1:2222 and 127.0.0.1:443 must be free
#   KEEP=1 test/install.sh      keep the server: ssh -p 2222 root@127.0.0.1 (password: test-password)
set -Eeuo pipefail
cd "$(dirname "$0")/.."
NAME=tunvi-install-test
T=$(mktemp -d /tmp/tunvi-install.XXXXXX)
export TUNVI_PASSWORD=test-password
CLI=$T/tunvi

cleanup() { docker rm -fv "$NAME" >/dev/null 2>&1 || true; }
finish() {
  local code=$?
  [[ $code == 0 ]] || docker exec "$NAME" bash -c 'cd /opt/tunvi && docker compose ps -a && docker compose logs --tail 20' 2>&1 | tail -n 40 || true
  [[ -n "${KEEP:-}" ]] || { cleanup; rm -rf "$T"; }
  exit $code
}
trap finish EXIT
fail() { echo "FAIL $1"; exit 1; }
pass() { echo "PASS $1"; }
server() { docker exec "$NAME" "$@"; }

mkdir -p "$T/home" "$T/context/edge/sites.d" "$T/src/cmd" "$T/src/internal"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -pkeyopt ec_param_enc:named_curve -nodes -days 30 -subj '/CN=tunvi test' \
  -keyout "$T/context/root.key" -out "$T/context/root.crt" 2>/dev/null
# The only difference to a real server: certificates come from this test CA instead of Let's Encrypt.
awk '{print}
  /^\tadmin off/ {print "\tpki {\n\t\tca local {\n\t\t\troot {\n\t\t\t\tcert /test/root.crt\n\t\t\t\tkey /test/root.key\n\t\t\t}\n\t\t}\n\t}"}
  /^\{\$DOMAIN\} \{$/ {print "\ttls internal"}' caddy/tls.Caddyfile > "$T/context/Caddyfile"
grep -q 'tls internal' "$T/context/Caddyfile"
# Build a real bundle that mounts the test CA. SSH's ambient Compose settings must NOT be trusted.
cp -R .dockerignore VERSION go.mod go.sum embed.go install.sh setup.sh compose.proxy.yaml Dockerfile caddy guard "$T/src/"
cp -R cmd/tunvi "$T/src/cmd/"
cp -R internal/clients internal/deploy "$T/src/internal/"
awk '/\.Caddyfile:\/etc\/caddy\/Caddyfile:ro/ {
    print "      - /test/Caddyfile:/etc/caddy/Caddyfile:ro\n      - /test:/test:ro"; next
  } {print}' compose.yaml > "$T/src/compose.yaml"
(cd "$T/src" && CGO_ENABLED=0 go build -o "$CLI" ./cmd/tunvi)
{
  sed '/^}/q' "$T/context/Caddyfile" | sed 's/admin off/local_certs/'
  printf 'existing.test, *.occupied.test {\n\trespond "still here"\n}\nimport sites.d/*.caddy\n'
} > "$T/context/edge/Caddyfile"
cat > "$T/context/proxy.json" <<'JSON'
{"container":"shared","config":"/etc/caddy/Caddyfile","network":"shared-web","sites":"/test/edge/sites.d"}
JSON
cat > "$T/context/Dockerfile" <<'DOCKER'
FROM ubuntu:24.04
RUN apt-get update -q && apt-get install -yq --no-install-recommends systemd systemd-sysv dbus openssh-server sudo \
      iproute2 ca-certificates python3 && rm -rf /var/lib/apt/lists/* \
 && echo 'root:test-password' | chpasswd && useradd -m -s /bin/bash -G sudo admin && echo 'admin:test-password' | chpasswd \
 && printf 'PermitRootLogin yes\nSetEnv COMPOSE_FILE=/test/foreign.yaml COMPOSE_PROJECT_NAME=foreign COMPOSE_REMOVE_ORPHANS=1\n' > /etc/ssh/sshd_config.d/test.conf \
 && systemctl enable ssh
COPY root.crt /usr/local/share/ca-certificates/tunvi-test.crt
RUN update-ca-certificates >/dev/null 2>&1
COPY . /test
CMD ["/sbin/init"]
DOCKER

docker build -q -t "$NAME" "$T/context" >/dev/null
cleanup
docker run -d --name "$NAME" --privileged --tmpfs /run --tmpfs /tmp -v /var/lib/docker -v /var/lib/containerd \
  --add-host vpn.test:127.0.0.1 -p 127.0.0.1:2222:22 -p 127.0.0.1:443:443 "$NAME" >/dev/null
for _ in $(seq 30); do server systemctl is-active -q ssh 2>/dev/null && break; sleep 1; done

FINGERPRINT=$(server ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub | cut -d' ' -f2)
# A separate home directory: the test never touches the keys and known hosts of the developer.
cli() { env HOME="$T/home" XDG_CONFIG_HOME="$T/home/.config" SSH_AUTH_SOCK='' "$CLI" "$@"; }
tv() { cli "$1" -fingerprint "$FINGERPRINT" "${@:2}" 2>"$T/stderr"; }
error() { tr '\n' ' ' < "$T/stderr"; }

if cli install -fingerprint SHA256:wrong root@127.0.0.1:2222 2>/dev/null; then fail 'wrong fingerprint accepted'; fi
pass 'a wrong fingerprint is refused'

if TUNVI_PASSWORD=wrong tv install root@127.0.0.1:2222; then fail 'wrong password accepted'; fi
grep -q 'did not let us in' "$T/stderr" || fail "wrong password: $(error)"
pass 'a wrong password is explained'

server mkdir -p /opt/tunvi
server touch /opt/tunvi/unrelated
if tv install root@127.0.0.1:2222 || tv uninstall root@127.0.0.1:2222; then fail 'adopted a foreign directory'; fi
server test -f /opt/tunvi/unrelated
server rm /opt/tunvi/unrelated
server rmdir /opt/tunvi
[[ $(tv check -domain vpn.test root@127.0.0.1:2222) == *'install Docker'* ]] || fail "fresh preflight: $(error)"
server test ! -e /opt/tunvi
pass 'preflight does not install anything; a foreign directory is left alone'

LINK=$(tv install -domain vpn.test root@127.0.0.1:2222) || fail "install: $(error)"
[[ "$LINK" == vless://*@vpn.test:443?* ]] || fail 'not a VPN link'
if grep -q '✗ .*\(certificate\|reached\)' "$T/stderr"; then fail "server not reachable: $(error)"; fi
if grep -qF "${LINK:8:36}" "$T/stderr"; then fail 'the secret is in the log'; fi
pass 'Docker and tunvi installed on an empty server, certificate valid, port 443 reachable'

[[ $(server docker ps -q | wc -l) -eq 3 ]] || fail "containers: $(server docker ps)"
pass 'xray, caddy and guard are running'

[[ $(tv install root@127.0.0.1:2222) == "$LINK" ]] || fail "update: $(error)"
pass 'running it again keeps the link'
NAMED=$(tv install -name NL-2 root@127.0.0.1:2222) || fail "name: $(error)"
[[ "$NAMED" == "${LINK%%#*}#NL-2" && $(tv install root@127.0.0.1:2222) == "$NAMED" ]] || fail "wrong name: ${NAMED#*#}"
LINK=$NAMED
pass 'a server can be renamed without new keys'

if tv install -domain other.test root@127.0.0.1:2222; then fail 'another domain replaced a working setup'; fi
grep -q 'already set up for vpn.test' "$T/stderr" || fail "other domain: $(error)"
pass 'another domain does not silently break links'

[[ $(tv link admin@127.0.0.1:2222) == "$LINK" ]] || fail "sudo user: $(error)"
pass 'a user with sudo gets the link'

NEW=$(tv install -new-link root@127.0.0.1:2222) || fail "new link: $(error)"
[[ "$NEW" == vless://*@vpn.test:443?* && "$NEW" != "$LINK" ]] || fail 'the link did not change'
server docker exec tunvi-xray-1 /xray version >/dev/null
STARTED=$(server docker inspect -f '{{.State.StartedAt}}' tunvi-xray-1)
GENERATED=$(server date -u -r /opt/tunvi/xray/config.json +%FT%T)
[[ "$STARTED" > "$GENERATED" ]] ||
  fail 'xray still runs with the old keys'
pass 'a new link replaces the keys'

tv uninstall root@127.0.0.1:2222 >/dev/null || fail "uninstall: $(error)"
[[ -z $(server docker ps -aq) ]] || fail 'containers were left behind'
server test ! -e /opt/tunvi || fail 'files were left behind'
pass 'uninstall removes everything'

# A second Compose project is not an orphan. Do not touch it, even on a name collision.
server docker network create shared-web >/dev/null
server docker run --name shared --network shared-web -d -p 80:80 -p 443:443 \
  --label com.docker.compose.project=foreign --label com.docker.compose.service=caddy \
  -v /test/edge:/etc/caddy:ro -v /test:/test:ro caddy:2.11.9-alpine >/dev/null
existing() { server curl -fsS --resolve existing.test:443:127.0.0.1 https://existing.test/; }
for _ in $(seq 20); do [[ $(existing 2>/dev/null) == 'still here' ]] && break; sleep 1; done
[[ $(existing) == 'still here' ]] || fail 'existing site unavailable'
shared_started=$(server docker inspect -f '{{.State.StartedAt}}' shared)
if tv install -domain vpn.test root@127.0.0.1:2222; then fail 'occupied ports ignored'; fi
grep -q 'already in use' "$T/stderr" || fail "busy host: $(error)"
server install -Dm600 /test/proxy.json /etc/tunvi/proxy.json
for name in existing.test shop.occupied.test; do
  if tv install -domain "$name" root@127.0.0.1:2222; then fail 'existing hostname was taken over'; fi
  grep -q 'already in use' "$T/stderr" || fail "existing site: $(error)"
done
server docker create --name foreign --label com.docker.compose.project=tunvi caddy:2.11.9-alpine >/dev/null
if tv install -domain vpn.test root@127.0.0.1:2222; then fail 'foreign project name was reused'; fi
server docker rm foreign >/dev/null
[[ $(tv check -domain vpn.test root@127.0.0.1:2222) == *'(proxy)'* ]] || fail "proxy preflight: $(error)"
server test ! -e /opt/tunvi
pass 'occupied ports, hostnames and Compose projects are protected'

LINK=$(tv install -domain vpn.test root@127.0.0.1:2222) || fail "shared install: $(error)"
[[ "$LINK" == vless://*@vpn.test:443?* ]] || fail 'missing proxy link'
[[ $(server docker ps -q | wc -l) -eq 2 ]] || fail 'unexpected containers on a shared host'
service=$(server docker ps -q --filter label=com.docker.compose.project=tunvi)
[[ -n "$service" && -z $(server docker port "$service") ]] || fail 'published a port in proxy mode'
[[ $(tv install root@127.0.0.1:2222) == "$LINK" ]] || fail "shared update: $(error)"
[[ $(server docker ps -q --filter label=com.docker.compose.project=tunvi) == "$service" ]] || fail 'unchanged proxy restarted'
server touch /opt/tunvi/foreign-data
if tv install root@127.0.0.1:2222 || tv uninstall root@127.0.0.1:2222; then fail 'discarded foreign data'; fi
server rm /opt/tunvi/foreign-data
# A failed HTTPS verification after the route changed must restore both credentials and Caddy.
if server env VERIFY_SECONDS=0 bash /opt/tunvi/install.sh --events --new-link >"$T/rollback" 2>&1; then
  fail 'accepted an unverified rotation'
fi
grep -q '^@tv error certificate ' "$T/rollback" || fail 'rotation failed before verification'
[[ $(tv link root@127.0.0.1:2222) == "$LINK" ]] || fail 'failed rotation lost a working link'
server cmp /opt/tunvi/client/site.caddy /test/edge/sites.d/vpn.test.caddy
pass 'failed rotation restores both the previous link and its live route'
NEW=$(tv install -new-link root@127.0.0.1:2222) || fail "shared rotate: $(error)"
[[ "$NEW" == vless://*@vpn.test:443?* && "$NEW" != "$LINK" ]] || fail 'shared keys unchanged'
server sh -c 'echo "# operator edit" >> /test/edge/sites.d/vpn.test.caddy'
if tv uninstall root@127.0.0.1:2222; then fail 'removed an edited site'; fi
server sed -i '/^# operator edit$/d' /test/edge/sites.d/vpn.test.caddy
tv uninstall root@127.0.0.1:2222 >/dev/null || fail "shared uninstall: $(error)"
server test ! -e /test/edge/sites.d/vpn.test.caddy
[[ $(existing) == 'still here' && $(server docker inspect -f '{{.State.StartedAt}}' shared) == "$shared_started" ]] ||
  fail 'existing Caddy restarted or its site broke'
pass 'shared install, idempotence, rotation, ownership and uninstall without restarting Caddy'
server docker rm -f shared >/dev/null
server rm /etc/tunvi/proxy.json

# The one-line installation, with the files served locally instead of from GitHub.
"$CLI" bundle "$T/tunvi-server.tar.gz"
docker cp -q "$T/tunvi-server.tar.gz" "$NAME:/test/"
docker exec -i -e TUNVI_RELEASE=file:///test \
  "$NAME" bash -s -- vpn.test < install.sh > "$T/oneliner" 2>&1 || fail "one-liner: $(tail -n 5 "$T/oneliner")"
grep -q '^vless://.*@vpn.test:443' "$T/oneliner" || fail "one-liner printed no link: $(tail -n 5 "$T/oneliner")"
pass 'curl | bash installs from the release files'

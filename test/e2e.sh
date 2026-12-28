#!/usr/bin/env bash
# Local end-to-end test without a VPS: real setup.sh output and Caddyfiles (plus
# `tls internal`), an Xray client built from link.txt, curl through its SOCKS port.
# RUN_EMBEDDED=1 also exercises the built-in Xray engine with raw UDP packets.
#   test/e2e.sh                 all modes (tls, reality, proxy)
#   test/e2e.sh reality         one mode
#   KEEP=1 test/e2e.sh tls      keep containers and the work directory
set -Eeuo pipefail
cd "$(dirname "$0")/.."
ROOT=$PWD
export XRAY_IMAGE=${XRAY_IMAGE:-tunvi:e2e}
export GUARD_IMAGE=${GUARD_IMAGE:-tunvi-guard:e2e}
if [[ -z "${SKIP_BUILD:-}" ]]; then
  docker build -q -t "$XRAY_IMAGE" "$ROOT" >/dev/null
  docker build -q -t "$GUARD_IMAGE" "$ROOT/guard" >/dev/null
elif ! docker image inspect "$XRAY_IMAGE" "$GUARD_IMAGE" >/dev/null 2>&1; then
  echo 'SKIP_BUILD requires both fixture images to be present.' >&2
  exit 1
fi
docker pull -q curlimages/curl >/dev/null   # keep pull output out of the checks
MODES=("$@"); [[ ${#MODES[@]} -gt 0 ]] || MODES=(tls reality proxy)

ENGINE_TMP=''
ACTIVE_DIR='' ACTIVE_PROJECT=''
cleanup_mode() {
  if [[ -n $ACTIVE_DIR && -z ${KEEP:-} ]]; then
    if [[ -f $ACTIVE_DIR/compose.yaml ]]; then
      docker compose -p "$ACTIVE_PROJECT" -f "$ACTIVE_DIR/compose.yaml" --profile guard down -v >/dev/null 2>&1 || true
    fi
    rm -rf -- "$ACTIVE_DIR"
  fi
  ACTIVE_DIR='' ACTIVE_PROJECT=''
}
trap 'cleanup_mode; if [[ -n $ENGINE_TMP ]]; then rm -rf -- "$ENGINE_TMP"; fi' EXIT
if [[ "${RUN_EMBEDDED:-0}" == 1 ]]; then
  ENGINE_TMP=$(mktemp -d)
  case "$(docker info --format '{{.Architecture}}')" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo 'Unsupported Docker architecture for the embedded engine test' >&2; exit 1 ;;
  esac
  GOOS=linux GOARCH=$arch CGO_ENABLED=0 go test -c -o "$ENGINE_TMP/check" ./internal/vpn/engine
fi

FAILED=0
pass() { echo "PASS [$MODE] $1"; }
fail() { echo "FAIL [$MODE] $1"; FAILED=1; }
expect() { if [[ "$2" == "$3" ]]; then pass "$1 ($2)"; else fail "$1: got '$2', want '$3'"; fi; }
expect_not() { if [[ "$2" != "$3" ]]; then pass "$1 (${2:0:60})"; else fail "$1: got '$2'"; fi; }

run_mode() {
  MODE=$1
  local T P DC NET
  T=$(mktemp -d "/tmp/tunvi-e2e-$MODE.XXXXXX")
  P="tunvi-e2e-$MODE-$$"
  ACTIVE_DIR=$T ACTIVE_PROJECT=$P
  DC=(docker compose -p "$P" -f "$T/compose.yaml")
  NET="${P}_net"
  echo "== $MODE (workdir $T)"

  mkdir -p "$T/src"
  cp -R "$ROOT/setup.sh" "$ROOT/Dockerfile" "$ROOT/compose.yaml" "$ROOT/compose.proxy.yaml" "$ROOT/caddy" "$ROOT/guard" "$T/src/"
  (cd "$T/src" && SSH_CONNECTION='' ./setup.sh --mode "$MODE" vpn.test >/dev/null)
  local XRAY_USER
  XRAY_USER=$(sed -n 's/^XRAY_USER=//p' "$T/src/.env")
  if [[ "$MODE" == proxy ]]; then
    # An existing Caddy that compresses everything in the block, like a typical shared site.
    { printf '{\n\tadmin off\n}\nvpn.test {\n\ttls internal\n\tencode zstd gzip\n'
      grep -v '^#' "$T/src/client/caddy.txt" | sed 's/^/\t/'
      printf '\thandle {\n\t\trespond "existing site" 404\n\t}\n}\n'; } > "$T/Caddyfile"
  else
    awk '{print} /^(https:\/\/)?\{\$DOMAIN\}(:8443)? \{$/ {print "\ttls internal"}' \
      "$T/src/caddy/$MODE.Caddyfile" > "$T/Caddyfile"
  fi
  grep -q 'tls internal' "$T/Caddyfile"

  (umask 077; python3 -I - 3<"$T/src/client/link.txt" > "$T/client.json" <<'PY'
import json, os
from urllib.parse import urlsplit, parse_qs
with os.fdopen(3) as link:
    u = urlsplit(link.read().strip())
q = {k: v[0] for k, v in parse_qs(u.query).items()}
stream = {"network": q["type"], "security": q["security"],
          "xhttpSettings": {"path": q["path"], "mode": q["mode"], **({"host": q["host"]} if "host" in q else {})}}
if q["security"] == "reality":
    stream["realitySettings"] = {"serverName": q["sni"], "fingerprint": q["fp"], "publicKey": q["pbk"],
                                 "shortId": q["sid"], "spiderX": q.get("spx", "/")}
else:  # test-only: trust Caddy's local CA
    stream["tlsSettings"] = {"serverName": q["sni"], "fingerprint": q["fp"], "alpn": q["alpn"].split(","),
        "certificates": [{"usage": "verify", "certificateFile": "/data/caddy/pki/authorities/local/root.crt"}]}
print(json.dumps({"log": {"access": "none", "error": "none", "loglevel": "none"},
  "inbounds": [{"listen": "0.0.0.0", "port": 1080, "protocol": "socks", "settings": {"udp": False}}],
  "outbounds": [{"protocol": "vless", "streamSettings": stream, "settings": {
    "address": u.hostname, "port": u.port,
    "id": u.username, "encryption": q["encryption"], "flow": q["flow"]}}]}))
PY
  )
  : > "$T/allow.txt"
  # The guard is root without CAP_DAC_OVERRIDE: it needs world-readable files, like on a server.
  chmod 755 "$T"
  chmod 644 "$T/allow.txt"

  # tls/reality: Caddy shares Xray's network namespace (host networking on a VPS).
  # proxy: Xray and an independent Caddy on one Docker network (an existing reverse proxy).
  local CLIENT_IP=10.250.73.200 entry=xray xray_net="networks: { net: { aliases: [vpn.test] } }" caddy_net="network_mode: service:xray"
  if [[ "$MODE" == proxy ]]; then
    entry=caddy
    xray_net="networks: { net: { aliases: [tunvi] } }"
    caddy_net="networks: { net: { aliases: [vpn.test] } }"
  fi
  local dns_ip=10.250.73.201 dns_service=''
  if [[ -n "$ENGINE_TMP" ]]; then
    # Allow only the private fixture DNS tuple; leave all other server
    # blocking rules in place for the ordinary client assertions below.
    python3 -I - "$T/src/xray/config.json" "$dns_ip" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as source:
    config = json.load(source)
config["routing"]["rules"].insert(0, {
    "type": "field", "ip": [sys.argv[2]], "port": "53535",
    "network": "udp", "outboundTag": "direct",
})
# Xray's freedom outbound refuses private addresses of its own accord.
direct = next(o for o in config["outbounds"] if o["tag"] == "direct")
direct.setdefault("settings", {})["firewall"] = [
    {"action": "allow", "network": "udp", "ip": [sys.argv[2]], "port": "53535"}]
with open(sys.argv[1], "w", encoding="utf-8") as destination:
    json.dump(config, destination)
PY
    dns_service=$(cat <<EOF
  dns-fixture:
    image: python:3.13-alpine
    read_only: true
    cap_drop: [ALL]
    user: "65532:65532"
    command: ["python3", "-B", "/dns.py"]
    volumes: ["$ROOT/internal/vpn/engine/testdata/live_dns.py:/dns.py:ro"]
    networks: { net: { ipv4_address: $dns_ip } }
EOF
)
  fi
  cat > "$T/compose.yaml" <<EOF
services:
  xray:
    image: $XRAY_IMAGE
    user: "$XRAY_USER"
    read_only: true
    cap_drop: [ALL]
    cap_add: [NET_BIND_SERVICE]
    environment: { GOMEMLIMIT: 96MiB }
    volumes: ["$T/src/xray/config.json:/etc/xray/config.json:ro"]
    $xray_net
  caddy:
    image: caddy:2.11.9-alpine
    $caddy_net
    env_file: ["$T/src/.env"]
    volumes: ["$T/Caddyfile:/etc/caddy/Caddyfile:ro", "pki:/data"]
  guard:
    image: $GUARD_IMAGE
    profiles: [guard]
    network_mode: service:$entry
    read_only: true
    tmpfs: [/tmp]
    cap_drop: [ALL]
    cap_add: [NET_ADMIN]
    environment: { GUARD_LIST: /test/list.txt, GUARD_LIST_URL: "", GUARD_MIN_ENTRIES: "1" }
    volumes: ["$T:/test:ro", "$T/allow.txt:/etc/tunvi/allow.txt:ro"]
  client:
    image: $XRAY_IMAGE
    user: "0"
    volumes: ["$T/client.json:/etc/xray/config.json:ro", "pki:/data:ro"]
    # Fixed address: Docker may hand out a new IP on restart, and the guard checks target this one.
    networks: { net: { ipv4_address: $CLIENT_IP } }
    depends_on: [caddy]
$dns_service
networks: { net: { ipam: { config: [{ subnet: 10.250.73.0/24 }] } } }
volumes: { pki: {} }
EOF
  local services=(xray caddy)
  [[ -z "$ENGINE_TMP" ]] || services+=(dns-fixture)
  "${DC[@]}" up -d "${services[@]}" >/dev/null 2>&1
  for _ in $(seq 30); do
    "${DC[@]}" exec -T caddy test -s /data/caddy/pki/authorities/local/root.crt && break; sleep 1
  done
  "${DC[@]}" up -d client >/dev/null 2>&1; sleep 2

  local curl=(docker run --rm --network "$NET" curlimages/curl -sS -o /dev/null -w '%{http_code}' --max-time 15)
  via() { "${curl[@]}" --socks5-hostname client:1080 "$1" 2>&1 || true; }
  expect "decoy site returns 404" "$("${curl[@]}" -k https://vpn.test/ 2>&1 || true)" 404
  if [[ "$MODE" == proxy ]]; then
    expect "existing site still served" "$("${curl[@]}" -k https://vpn.test/anything 2>&1 || true)" 404
  fi
  if [[ "$MODE" == reality ]]; then
    expect "port 80 redirects" "$("${curl[@]}" http://vpn.test/ 2>&1 || true)" 301
  fi
  expect "tunnel to example.com" "$(via https://example.com/)" 200
  expect_not "RU domain blocked" "$(via https://ya.ru/)" 200
  expect_not "private IP blocked" "$(via http://172.17.0.1/)" 200

  if [[ -n "$ENGINE_TMP" ]]; then
    local endpoint
    endpoint=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$NET\").IPAddress}}" "$P-$entry-1")
    if docker run --rm -i --network "container:$P-xray-1" --cap-drop ALL --user 65532:65532 \
      python:3.13-alpine python3 -B - "$dns_ip" <<'PY'
import socket, sys
with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as resolver:
    resolver.settimeout(3)
    try:
        resolver.sendto(bytes.fromhex("123401000001000000000000") + b"\x06engine\x04test\x00\x00\x01\x00\x01",
                        (sys.argv[1], 53535))
        sys.exit(0 if resolver.recv(512).endswith(b"\xc0\x00\x02\x7b") else 1)
    except OSError:
        sys.exit(1)
PY
    then pass "isolated resolver reachable from the server namespace"
    else fail "isolated resolver unreachable from the server namespace"
    fi
    if docker run --rm -i --network "$NET" --read-only --cap-drop ALL --user 0:0 \
      -e TUNVI_ENGINE_LIVE=1 -e "TUNVI_ENGINE_ENDPOINT=$endpoint" -e "TUNVI_ENGINE_DNS=$dns_ip:53535" \
      -e TUNVI_ENGINE_TEST_CA=/data/caddy/pki/authorities/local/root.crt \
      -v "$ENGINE_TMP/check:/check:ro" -v "${P}_pki:/data:ro" --entrypoint /check \
      "$XRAY_IMAGE" -test.run '^TestLiveEngineUDP$' -test.timeout=70s < "$T/src/client/link.txt"; then
      pass "embedded UDP and socket protection"
    else
      fail "embedded UDP or socket protection"
    fi
  fi

  # Guard: block the client's address, then allow it, then make sure rules are removed on stop.
  local client_ip
  client_ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$NET\").IPAddress}}" "$P-client-1")
  expect "client has the fixed address" "$client_ip" "$CLIENT_IP"
  echo "$client_ip/32" > "$T/list.txt"; chmod 644 "$T/list.txt"
  "${DC[@]}" --profile guard up -d guard >/dev/null 2>&1; sleep 2
  local nft=(docker run --rm --network "container:$P-$entry-1" --cap-add NET_ADMIN --entrypoint nft "$GUARD_IMAGE")
  expect "guard loaded its table" "$("${nft[@]}" list tables | grep -c tunvi_guard || true)" 1
  "${DC[@]}" restart client >/dev/null 2>&1; sleep 2
  expect_not "guard blocks listed network" "$(via https://example.com/)" 200
  echo "$client_ip" > "$T/allow.txt"
  "${DC[@]}" --profile guard restart guard >/dev/null 2>&1; sleep 2
  "${DC[@]}" restart client >/dev/null 2>&1; sleep 2
  expect "guard allowlist wins" "$(via https://example.com/)" 200
  "${DC[@]}" --profile guard stop guard >/dev/null 2>&1
  expect "guard removes its table on stop" "$("${nft[@]}" list tables | grep -c tunvi_guard || true)" 0

  docker stats --no-stream --format "info [$MODE] xray memory: {{.MemUsage}}" "$P-xray-1"
  cleanup_mode
}

for m in "${MODES[@]}"; do run_mode "$m"; done
docker image ls --format '{{.Repository}}:{{.Tag}} {{.Size}}' | grep -E "^(${XRAY_IMAGE}|${GUARD_IMAGE}) " || true
exit $FAILED

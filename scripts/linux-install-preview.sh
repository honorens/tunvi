#!/usr/bin/env bash
# Explicit administrator installation; never run by package extraction or Gio.
set -euo pipefail
PATH=/usr/sbin:/usr/bin:/sbin:/bin
umask 022

if [[ $EUID != 0 || $# != 2 ]]; then
  echo "Usage (as root): $0 ROOT_OWNED_PREVIEW_BUNDLE CONTROLLED_DNS_IPV4" >&2
  exit 2
fi

bundle=$(realpath -- "$1")
dns=$2
if [[ ! $dns =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]]; then
  echo "Supply the IPv4 address of an administrator-controlled DNS resolver." >&2
  exit 2
fi
if [[ -e /etc/tunvi/linux-vpn.enabled || -L /etc/tunvi/linux-vpn.enabled || -e /run/tunvi-linux-vpn/session ]]; then
  echo "An existing Tunvi Linux VPN preview or unconfirmed recovery is present; refusing to replace it." >&2
  exit 1
fi
if [[ ! -c /dev/net/tun || ! -x /usr/bin/pkexec ]] || ! command -v nft >/dev/null ||
    ! systemctl is-active --quiet systemd-resolved.service; then
  echo "The preview requires /dev/net/tun, pkexec, nftables, and a running systemd-resolved." >&2
  exit 1
fi

# Root must extract the approved bundle into a root-controlled directory,
# not install executables from a changing user-writable extraction directory.
trusted() {
  local path=$1 info uid mode
  while :; do
    [[ -e $path && ! -L $path ]] || return 1
    info=$(stat -c '%u %a' -- "$path")
    read -r uid mode <<< "$info"
    [[ $uid == 0 ]] && (( (8#$mode & 022) == 0 )) || return 1
    [[ $path == / ]] && return 0
    path=$(dirname -- "$path")
  done
}

assets=(
  tunvi-linux-helper
  linux/app.tunvi.linux-vpn.policy
  linux/tunvi-linux-vpn-recover.service
  linux/tunvi-linux-vpn-recover.timer
)
for file in "${assets[@]}"; do
  if [[ ! -f $bundle/$file ]] || ! trusted "$bundle/$file"; then
    echo "Missing or non-root-controlled preview asset: $file" >&2
    exit 1
  fi
done
if ! "$bundle/tunvi-linux-helper" --check-dns "$dns"; then
  echo "The preview requires a public IPv4 address for its controlled DNS resolver." >&2
  exit 1
fi

for directory in /usr/libexec /usr/share/polkit-1/actions /etc/systemd/system /etc/tunvi; do
  if [[ ! -e $directory && ! -L $directory ]]; then
    install -d -m 0755 -o root -g root -- "$directory"
  fi
  if [[ ! -d $directory ]] || ! trusted "$directory"; then
    echo "Untrusted installation directory: $directory" >&2
    exit 1
  fi
done

destinations=(
  /usr/libexec/tunvi-linux-helper
  /usr/share/polkit-1/actions/app.tunvi.linux-vpn.policy
  /etc/systemd/system/tunvi-linux-vpn-recover.service
  /etc/systemd/system/tunvi-linux-vpn-recover.timer
)
for i in "${!assets[@]}"; do
  dest=${destinations[$i]}
  if [[ -L $dest || ( -e $dest && ! -f $dest ) ]]; then
    echo "Unexpected installation target: $dest" >&2
    exit 1
  fi
  mode=0644
  [[ $i == 0 ]] && mode=0755
  install -m "$mode" -o root -g root -- "$bundle/${assets[$i]}" "$dest"
done

systemctl daemon-reload
systemctl enable --now tunvi-linux-vpn-recover.timer
set -o noclobber
printf '%s\n' "$dns" > /etc/tunvi/linux-vpn.enabled
echo "Tunvi Linux VPN preview installed. Run tunvi-app as your ordinary desktop user."

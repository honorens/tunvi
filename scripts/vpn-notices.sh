#!/usr/bin/env bash
# Collect license texts and pinned source references from the Go packages
# that actually enter a selected VPN build. Run from the repository root.
set -Eeuo pipefail
out=${1:?output directory required}
shift
[[ $# -gt 0 ]] || exit 64
mkdir -p "$out"
list=$(mktemp)
trap 'rm -f "$list"' EXIT
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Version}}{{"\t"}}{{.Dir}}{{end}}{{end}}' "$@" \
  | LC_ALL=C sort -u > "$list"
cp LICENSE "$out/Tunvi-LICENSE"
cp internal/country/flags/LICENSE.md "$out/circle-flags-LICENSE.md"
cp internal/country/names/LICENSE "$out/Unicode-CLDR-LICENSE"
cp "$(go env GOROOT)/LICENSE" "$out/Go-LICENSE"
if [[ -f "$(go env GOROOT)/PATENTS" ]]; then cp "$(go env GOROOT)/PATENTS" "$out/Go-PATENTS"; fi
{
  echo "Tunvi third-party Go software and source versions"
  echo "Go standard library: https://go.dev/dl/#source"
  echo "Xray-core: https://github.com/XTLS/Xray-core/tree/cb0b20ee851d7fd68a903756b0c6ae3cd6486349"
  while IFS=$'\t' read -r module version dir; do
    [[ -n $module ]] || continue
    [[ -d $dir && -n $version ]] || { echo "Unresolved Go module: $module" >&2; exit 1; }
    target="$out/$module"
    mkdir -p "$target"
    found=0
    for document in "$dir"/LICENSE* "$dir"/License* "$dir"/COPYING* "$dir"/NOTICE* "$dir"/PATENTS*; do
      [[ -f $document ]] || continue
      cp "$document" "$target/"
      found=1
    done
    (( found )) || { echo "Missing license text for $module" >&2; exit 1; }
    printf '%s %s — https://pkg.go.dev/%s@%s\n' "$module" "$version" "$module" "$version"
  done < "$list"
} > "$out/SOURCES.txt"

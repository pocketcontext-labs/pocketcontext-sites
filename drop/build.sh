#!/usr/bin/env bash
# Build the single executable Drop stages into a Linux/amd64 NibRunner guest.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ $(uname -sm) == 'Linux x86_64' ]] || { echo 'Build on Linux/amd64' >&2; exit 1; }

version="${DROP_VERSION:-}"
revision="${DROP_COMMIT:-}"
output_path="${DROP_OUTPUT:-drop/build/pocketcontext-sites-drop-linux-amd64}"
skip_ui="${SKIP_UI:-0}"
dev_mode="${DROP_DEV_BUILD:-0}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) version="$2"; shift 2 ;;
    --commit) revision="$2"; shift 2 ;;
    --output) output_path="$2"; shift 2 ;;
    --skip-ui) skip_ui=1; shift ;;
    --dev) dev_mode=1; shift ;;
    *) echo "usage: drop/build.sh [--version X.Y.Z] [--commit SHA] [--output PATH] [--skip-ui] [--dev]" >&2; exit 2 ;;
  esac
done

if [[ -z "$version" ]]; then
  version=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
  version="${version#v}"
fi
if [[ -z "$revision" ]]; then
  revision=$(git rev-parse HEAD)
  if [[ -n "$(git status --porcelain --untracked-files=normal)" ]]; then revision="$revision-dirty"; fi
fi

asset=internal/dropsupervisor/assets/litestream-linux-amd64.gz
raw_sha=f2d452c1527be81f06d5f135655b81b0e8d9a338cb4c2825cf2243134bc2dbd6
out_dir=$(dirname "$output_path")
out_name=$(basename "$output_path")
mkdir -p "$out_dir"
tmp=$(mktemp -d "$out_dir/.compile.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT

if [[ "$dev_mode" == "1" && -s "$asset" ]]; then
  :
elif [[ ! -f "$asset" ]] || ! gzip -dc "$asset" | sha256sum | grep -Fqx "$raw_sha  -"; then
  archive=litestream-0.5.18-linux-x86_64.tar.gz
  curl -fsSL --retry 3 "https://github.com/benbjohnson/litestream/releases/download/v0.5.18/$archive" -o "$tmp/$archive"
  echo "d3687b9fd0f2e9426bbd3da828429ff3f1dfc5c9b74d54fdf028e4ee510e7dea  $tmp/$archive" | sha256sum -c
  tar -xzf "$tmp/$archive" -C "$tmp" --wildcards --no-anchored litestream
  lsbin=$(find "$tmp" -type f -name litestream -print -quit)
  echo "$raw_sha  $lsbin" | sha256sum -c
  gzip -n -c "$lsbin" > "$tmp/litestream.gz"
  mv "$tmp/litestream.gz" "$asset"
fi

if [[ "$skip_ui" != "1" || ! -f ui/dist/index.html ]]; then
  VITE_DROP_WORKSPACE=1 make ui
fi

tags="$(cat build-tags.txt),sites_drop"
pkg=github.com/pocketcontext-labs/pocketcontext-sites/internal/buildinfo
# Keep -trimpath -buildvcs=false and -s -w even in --dev so GOCACHE stays warm
# for CGO/go-sqlite3 and the uploaded static ELF stays compact (~25 MiB smaller).
CC="${CC:-musl-gcc}" CGO_ENABLED=1 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -tags "$tags" \
  -ldflags "-s -w -linkmode external -extldflags=-static -X $pkg.Version=$version -X $pkg.Commit=$revision" \
  -o "$tmp/$out_name" ./cmd/pocketcontext-sites
if readelf -lW "$tmp/$out_name" | grep -E 'INTERP|DYNAMIC'; then echo 'Expected a static ELF' >&2; exit 1; fi
bytes=$(stat -c %s "$tmp/$out_name")
(( bytes <= 90 * 1024 * 1024 )) || { echo "Drop release exceeds 90 MiB: $bytes bytes" >&2; exit 1; }
mv "$tmp/$out_name" "$output_path"
(cd "$out_dir" && sha256sum "$out_name")
echo "$bytes bytes"

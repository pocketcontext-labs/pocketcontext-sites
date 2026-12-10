#!/usr/bin/env bash
# Fast developer iteration helper: build the Drop guest binary (no git commit
# required) and PUT it to a one-time Drop upload URL (from developer.build_upload
# or developer.upload_link). Never prints the upload URL or token.
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
  echo "usage: scripts/drop-dev-push.sh <upload-url> [--skip-ui] [--host HOST] [--version VER]" >&2
  exit 2
}

[[ $# -ge 1 ]] || usage
upload_url="$1"
shift

build_args=(--dev)
curl_args=(-fsS)

while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-ui) build_args+=(--skip-ui); shift ;;
    --version) build_args+=(--version "$2"); shift 2 ;;
    --host) curl_args+=(-H "Host: $2"); shift 2 ;;
    -h|--help) usage ;;
    *) usage ;;
  esac
done

case "$upload_url" in
  https://*/*|http://127.0.0.1:*/*|http://localhost:*/*) ;;
  *) echo "upload URL must be https://... or loopback http://127.0.0.1:..." >&2; exit 2 ;;
esac

binary="drop/build/pocketcontext-sites-drop-linux-amd64"
bash drop/build.sh "${build_args[@]}" --output "$binary" >&2
curl "${curl_args[@]}" -T "$binary" "$upload_url"
echo

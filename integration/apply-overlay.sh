#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: bash integration/apply-overlay.sh /path/to/ARTEX" >&2
  exit 2
fi

upstream_dir=$1
overlay_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

if [[ ! -f "$upstream_dir/server/server.go" || ! -f "$upstream_dir/go.mod" ]]; then
  echo "target is not an ARTEX source tree: $upstream_dir" >&2
  exit 2
fi

mkdir -p "$upstream_dir/competition" "$upstream_dir/docs/ev-red"
cp "$overlay_dir"/competition/*.go "$upstream_dir/competition/"
cp "$overlay_dir/integration/server/competition_routes.go.template" "$upstream_dir/server/competition_routes.go"
cp "$overlay_dir/docs/competition-api.md" "$upstream_dir/docs/ev-red/competition-api.md"
cp "$overlay_dir/docs/result.schema.json" "$upstream_dir/docs/ev-red/result.schema.json"
cp "$overlay_dir/UPSTREAM.md" "$upstream_dir/docs/ev-red/UPSTREAM.md"
patch --directory="$upstream_dir" --strip=1 --forward < "$overlay_dir/integration/server-handler.patch"

echo "Ev-red overlay applied. Run: go test ./competition && go test ./server"

#!/usr/bin/env bash
# Build the ZimaOS v2 store (store/ -> dist/) using IceWhaleTech's build script.
# Usage: BASE_URL=https://andre0xff.github.io/<repo> ./scripts/build_dist.sh
set -euo pipefail
cd "$(dirname "$0")/.."

BASE_URL="${BASE_URL:-}"
OUT="${OUT:-dist}"
VENV=".cache/venv"
SCRIPT=".cache/build_appstore.py"

docker compose -f store/Apps/zimaos-mcp/docker-compose.yml config -q

mkdir -p .cache
[ -d "$VENV" ] || python3 -m venv "$VENV"
"$VENV/bin/pip" install -q ruamel.yaml pillow
[ -f "$SCRIPT" ] || curl -fsSL -o "$SCRIPT" \
  https://raw.githubusercontent.com/IceWhaleTech/build-appstore-action/v1/scripts/build_appstore.py

"$VENV/bin/python" "$SCRIPT" --source store --output "$OUT" --base-url "$BASE_URL" \
  --cache-file .cache/image-size-cache.json --digest-cache-file .cache/image-digest-cache.json

# Upstream strips services.*.x-casaos (env field labels); put it back.
"$VENV/bin/python" scripts/restore_service_xcasaos.py store "$OUT" "$SCRIPT"

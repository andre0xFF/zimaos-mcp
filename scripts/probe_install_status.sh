#!/usr/bin/env bash
# Records the appgrid status sequence ZimaOS reports during installs (OUTS-189).
# Installs two throwaway apps, polls appgrid every 2s, then removes ONLY those two apps.
#   probe-healthy: alpine running `sleep infinity`            (healthy install)
#   probe-exits:   alpine running `false`, restart: "no"      (exits at once)
# Usage: ZIMAOS_URL=http://zimanode.home ZIMAOS_USERNAME=... ZIMAOS_PASSWORD=... scripts/probe_install_status.sh
# Credentials and the token are never printed.
set -euo pipefail
: "${ZIMAOS_URL:?}" "${ZIMAOS_USERNAME:?}" "${ZIMAOS_PASSWORD:?}"
POLLS=${POLLS:-30}

TOKEN=$(jq -n --arg u "$ZIMAOS_USERNAME" --arg p "$ZIMAOS_PASSWORD" '{username:$u,password:$p}' |
  curl -sf -H 'Content-Type: application/json' -d @- "$ZIMAOS_URL/v1/users/login" |
  jq -r '.data.token.access_token')
[ -n "$TOKEN" ] && [ "$TOKEN" != null ] || { echo "login failed" >&2; exit 1; }
api() { curl -sf -H "Authorization: $TOKEN" "$@"; }

status() { api "$ZIMAOS_URL/v2/app_management/web/appgrid" | jq -r --arg n "$1" '[.data[]? | select(.name==$n) | .status][0] // "-"'; }

for app in probe-healthy probe-exits; do
  [ "$(status "$app")" = "-" ] || { echo "$app already exists; refusing to touch it" >&2; exit 1; }
done

cleanup() {
  for app in probe-healthy probe-exits; do
    api -X DELETE "$ZIMAOS_URL/v2/app_management/compose/$app?delete_config_folder=true" >/dev/null || true
  done
}
trap cleanup EXIT

compose() { # name, command
  printf 'name: %s\nservices:\n  main:\n    image: alpine:3.20\n    command: %s\n    restart: "no"\n' "$1" "$2"
}
compose probe-healthy '["sleep","infinity"]' | api -X POST -H 'Content-Type: application/yaml' --data-binary @- "$ZIMAOS_URL/v2/app_management/compose" >/dev/null
compose probe-exits '["false"]' | api -X POST -H 'Content-Type: application/yaml' --data-binary @- "$ZIMAOS_URL/v2/app_management/compose" >/dev/null

echo "poll  probe-healthy  probe-exits"
for i in $(seq 1 "$POLLS"); do
  printf '%4d  %-13s  %s\n' "$i" "$(status probe-healthy)" "$(status probe-exits)"
  sleep 2
done
echo "removing probe apps..."

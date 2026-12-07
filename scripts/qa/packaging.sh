#!/usr/bin/env bash
# Packaging QA (OUTS-187). Needs no ZimaOS credentials; the container gets dummy values.
# Usage: scripts/qa/packaging.sh        (SKIP_DOCKER=1 / SKIP_DIST=1 to skip those parts)
# DIST needs network (pip, curl, registry digests) and docker; Docker part needs a daemon.
set -uo pipefail
cd "$(dirname "$0")/../.."
fail=0
ok()  { echo "PASS  $*"; }
bad() { echo "FAIL  $*"; fail=1; }
skip(){ echo "SKIP  $*"; }
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"; docker rm -f zqa-packaging >/dev/null 2>&1' EXIT

just test >"$tmp/test.log" 2>&1 && ok "just test (vet + race)" || { bad "just test"; tail -20 "$tmp/test.log"; }
VERSION=qa-ldflags just build >/dev/null 2>&1 && [ "$(./zimaos-mcp -version)" = qa-ldflags ] \
  && ok "just build injects version via ldflags" || bad "version ldflags"

if [ -z "${SKIP_DOCKER:-}" ] && docker info >/dev/null 2>&1; then
  docker build -q --build-arg VERSION=qa-img -t zimaos-mcp:qa . >/dev/null && ok "docker build" || bad "docker build"
  docker run -d --name zqa-packaging -p 127.0.0.1:18080:8080 \
    -e ZIMAOS_URL=http://fake.invalid -e ZIMAOS_USERNAME=u -e ZIMAOS_PASSWORD=p zimaos-mcp:qa >/dev/null
  sleep 3
  [ "$(curl -s localhost:18080/healthz)" = ok ] && ok "container /healthz returns ok" || bad "container /healthz"
  [ "$(docker exec zqa-packaging id -u)" != 0 ] && ok "container runs as non-root" || bad "container runs as root"
  [ "$(docker exec zqa-packaging zimaos-mcp -version)" = qa-img ] && ok "image version injected" || bad "image version"
  [ "$(docker inspect zqa-packaging --format '{{json .Config.Healthcheck.Test}}' | grep -c healthz)" = 1 ] \
    && ok "HEALTHCHECK targets /healthz" || bad "HEALTHCHECK"
  docker inspect zimaos-mcp:qa | grep -Eiq 'ZIMAOS_(PASSWORD|MCP_TOKEN)=.+' \
    && bad "credentials baked into image env" || ok "no credentials baked into image env"
else
  skip "docker (no daemon or SKIP_DOCKER set); Dockerfile is checked statically by TestDockerfileHardening"
fi

if [ -z "${SKIP_DIST:-}" ] && command -v docker >/dev/null && command -v python3 >/dev/null; then
  for i in 1 2; do OUT="$tmp/dist$i" BASE_URL=https://example.test/x ./scripts/build_dist.sh >"$tmp/dist$i.log" 2>&1 || { bad "build_dist.sh run $i"; tail -5 "$tmp/dist$i.log"; }; done
  # Upstream stamps index.json "updated_at" and the metadata.tar.gz gzip mtime, so those are compared by content.
  diff -r -x index.json -x 'metadata.*' "$tmp/dist1" "$tmp/dist2" >/dev/null \
    && diff <(grep -v updated_at "$tmp/dist1/index.json") <(grep -v updated_at "$tmp/dist2/index.json") >/dev/null \
    && diff <(gzip -dc "$tmp/dist1/metadata.tar.gz") <(gzip -dc "$tmp/dist2/metadata.tar.gz") >/dev/null \
    && ok "dist output is deterministic (ignoring upstream timestamps)" || bad "dist output differs between runs"
  c="$(ls "$tmp"/dist1/apps/*/docker-compose.yml 2>/dev/null | head -1)"
  if [ -n "$c" ]; then
    for v in ZIMAOS_URL ZIMAOS_USERNAME ZIMAOS_PASSWORD; do
      grep -q "container: $v" "$c" && ok "dist compose labels $v" || bad "dist compose lacks x-casaos label for $v"
    done
    grep -Eq '^\s+ZIMAOS_[A-Z_]+: "[^"]+"' "$c" && bad "dist compose ships a non-empty env value" || ok "dist compose env fields are empty"
    grep -q '"author"' "$tmp"/dist1/apps/*/meta.json && grep -q '"developer"' "$tmp"/dist1/apps/*/meta.json \
      && ok "meta.json has author and developer" || bad "meta.json lacks author/developer"
  else bad "no dist compose produced"; fi
else
  skip "dist build (SKIP_DIST set or docker/python3 missing)"
fi
exit $fail

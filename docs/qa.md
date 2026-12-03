# QA checklist: packaging, store dist and docs

Rerun before a release. No ZimaOS credentials needed; Docker is used only with dummy values.

## One command

    scripts/qa/packaging.sh          # SKIP_DOCKER=1 / SKIP_DIST=1 skip the slow parts

It covers: `make test` (go vet + `go test -race`), `make build` with the version injected via ldflags, `docker build`,
the container answering `/healthz`, non-root user, HEALTHCHECK, no credentials in the image env, `scripts/build_dist.sh`
run twice (deterministic apart from upstream timestamps in `index.json` and the gzip header), service-level `x-casaos`
env labels restored in `dist/`, empty env values, and author/developer in `meta.json`.
`build_dist.sh` needs network (pip, the upstream build script, registry digests).

## Live API contract check (before tagging)

    make contract

Compares the live ZimaOS box with `internal/tools/testdata/contract/` (GET only, plus login; needs `ZIMAOS_URL`,
`ZIMAOS_USERNAME` and `ZIMAOS_PASSWORD`, or the env file `$(CONTRACT_ENV)`). It must pass before a release tag. If
ZimaOS changed on purpose, run `make contract-update`, review `git diff internal/tools/testdata` and update the README
"Compatibility" line.

### Scheduled runs (OUTS-198)

The `API watch` GitHub workflow (weekly, or run it via `workflow_dispatch`) compares the latest `IceWhaleTech/ZimaOS`
release with `internal/tools/testdata/contract/upstream-release.txt` and probes the IceWhale spec URLs. A weekly
Multica autopilot runs `make contract` on the daemon host and files one unassigned `backlog` drift issue only on
drift. It needs `~/.config/zimaos-mcp/contract.env` (mode 600, keys `ZIMAOS_URL`, `ZIMAOS_USERNAME`,
`ZIMAOS_PASSWORD`); if missing, the run stops naming that path. Fix loop: `make contract-update`, review the diff,
adapt the parser plus a regression test, bump Compatibility and `upstream-release.txt`, merge and push.

## Covered by `go test` (`cmd/zimaos-mcp/docs_test.go`)

- Every `ZIMAOS_*` variable the code reads is in the README, and the README names no variable the code ignores.
- Every registered tool is in the README, and the README names no tool the code does not register.
- No README shell snippet puts a `# comment` after a line-continuation backslash.
- Store compose: image tag equals `x-casaos.version`; author, developer, id and title set; `index: /healthz`, port 8080;
  amd64 and arm64; every env entry labelled, empty and read by the code; URL, username and password present.
- Dockerfile: non-root `USER`, `HEALTHCHECK` on `/healthz`, version via ldflags, no credential `ENV`/`ARG`, `.git` in `.dockerignore`.

- Recorded ZimaOS responses (`internal/tools/testdata/contract/`) parse with the real parsers and meet the required
  paths; they hold no non-placeholder strings, IPs, MACs or tokens; the past drift incidents are flagged; the README
  "Compatibility" version equals `zimaos-version.txt`.

## Manual checks

- [ ] README connection snippets: start `ZIMAOS_MCP_LISTEN=:8080 ZIMAOS_MCP_TOKEN=t ./zimaos-mcp` against a fake ZimaOS and run
      `claude mcp add --transport http zimaos http://localhost:8080/mcp --header "Authorization: Bearer t"`, then `claude mcp list`.
- [ ] Stdio snippet: `claude mcp add zimaos -e ZIMAOS_URL=... -- ./zimaos-mcp` (see `smoke.sh`, `make smoke`).
- [ ] After `scripts/build_dist.sh`, open `dist/apps/*/docker-compose.yml`: service `x-casaos.envs` present.
- [ ] Live install through the ZimaOS store (run by the coordinator on zimaos.local).
- [ ] Live write canary before a release that touches `internal/tools/writes.go` or `internal/zimaos/client.go`, or after a ZimaOS version change: `make canary CONFIRM=zimaos.local` (changes the live box; human-run only).

## Known limitations

- The ZimaOS `x-casaos.envs` schema has no "secret" flag, so `ZIMAOS_PASSWORD` is labelled but not masked in the UI.
- Dockerfile base images (`golang:1.27`, `alpine:3.20`) are tag-pinned, not digest-pinned; the HEALTHCHECK port is fixed at 8080
  even if `ZIMAOS_MCP_LISTEN` is overridden.
- The `Build store` GitHub workflow uses the upstream action, which strips service-level `x-casaos`; only `scripts/build_dist.sh` restores it.

# zimaos-mcp

MCP server (stdio, read-only by default) for the ZimaOS HTTP API, written in Go with the official
[`modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk).
Proof of concept: LAN/VPN use only, never expose the API publicly.

## Tools

`zimaos_app_install_compose` rejects composes whose services use `privileged: true`, `pid: host`, `ipc: host`,
any `cap_add`, `devices` or `volumes_from`, `network_mode: container:…`/`service:…` (`host` is fine), or a bind mount of
`/`, `/etc`, `/root`, `/boot` or `/var/run/docker.sock` (paths are normalised first). The error lists every violation
and nothing is posted. Set `ZIMAOS_ALLOW_PRIVILEGED=1` to bypass the check. Store installs are exempt.

| Tool | Endpoint |
|---|---|
| `zimaos_system_hardware` | `GET /v1/sys/hardware` |
| `zimaos_system_utilization` | `GET /v1/sys/utilization` |
| `zimaos_disks` | `GET /v2/local_storage/disk` |
| `zimaos_storage` | `GET /v2/local_storage/storage` |
| `zimaos_raid` | `GET /v2/local_storage/raid` |
| `zimaos_apps` | `GET /v2/app_management/web/appgrid` (trimmed) |
| `zimaos_version` | probes `/v2/zimaos/zimaos/version`, `/v1/sys/version`, `/v2/zimaos/info` |

### Write tools (opt-in)

Not registered at all unless `ZIMAOS_ALLOW_WRITE=1` is set in the server's environment.
Each submits the async operation, then polls `appgrid` (every 2s) and reports the final status.
The timeout defaults to 120s and is set with `ZIMAOS_WRITE_TIMEOUT` (a Go duration such as `300s` or `5m`;
invalid or non-positive values log a warning and use the default).
A timeout is **not** an error: the result says the operation is still in progress with the last status seen,
and the model should check `zimaos_apps` rather than resubmit. Installs fail up front, with no POST,
if an app of that name already exists. If the client sends a progress token, each poll emits a progress notification with the current status.

| Tool | Endpoint |
|---|---|
| `zimaos_app_install_compose(yaml)` | `POST /v2/app_management/compose`; app name is the YAML's top-level `name:`; polls until `running` |
| `zimaos_app_install_store(store_app_id)` | `GET /v2/app_management/apps/{id}/compose`, fetched as YAML (`Accept: application/yaml`), `networks.*.external` bools normalised, posts it, polls until `running` |
| `zimaos_app_remove(name, delete_data)` | `DELETE /v2/app_management/compose/{name}?delete_config_folder=<delete_data>`; polls until the app is gone (destructive) |
| `zimaos_app_control(name, action)` | `PUT /v2/app_management/compose/{name}/status` with JSON string body `"start"`, `"stop"` or `"restart"`; fails if the app is not installed; polls until running (start/restart) or not running (stop) |

App names must match `^[a-z0-9][a-z0-9_-]*$` (validated before any request).

Auth: logs in at `POST /v1/users/login` on first use, keeps the token in memory, and re-logs in once on a 401.

## Install

    make build                    # needs Go 1.27.4+ (see go.mod); or: go build -o zimaos-mcp .
    ./zimaos-mcp -version         # prints the build version and exits (no env vars needed)

`make test` runs `go vet` and `go test -race`; `make cover` prints coverage.

## Register with Claude Code

    claude mcp add zimaos \
      -e ZIMAOS_URL=http://zimanode.home \
      -e ZIMAOS_USERNAME=<user> \
      -e ZIMAOS_PASSWORD=<password> \
      -e ZIMAOS_ALLOW_WRITE=1 \   # optional: enables the write tools
      -e ZIMAOS_WRITE_TIMEOUT=300s \   # optional: write-tool wait, default 120s
      -e ZIMAOS_ALLOW_PRIVILEGED=1 \   # optional: disable the compose safety check
      -- /absolute/path/to/zimaos-mcp

Credentials come only from env vars; nothing is hardcoded.

## HTTP transport (optional)

By default the server speaks MCP over stdio. Set `ZIMAOS_MCP_LISTEN` (e.g. `:8080`) to serve streamable HTTP at `/mcp` instead:

    ZIMAOS_MCP_LISTEN=:8080 ZIMAOS_MCP_TOKEN=<token> ./zimaos-mcp
    claude mcp add --transport http zimaos http://localhost:8080/mcp --header "Authorization: Bearer <token>"

- `ZIMAOS_MCP_TOKEN`: when set, `/mcp` requires `Authorization: Bearer <token>` (401 otherwise). Listening on a non-loopback address without a token logs a warning; keep such a server on a trusted LAN/VPN only.
- `/healthz` needs no auth and returns 200 (for Docker healthchecks).
- SIGTERM/SIGINT shut the server down gracefully.

## Container image

    make image                                   # local build, tagged ghcr.io/owner/zimaos-mcp:<git version>
    make image-push IMAGE=ghcr.io/<owner>/zimaos-mcp VERSION=v0.1.0   # multi-arch (amd64+arm64) push

The image runs as a non-root user, listens on `:8080` (`ZIMAOS_MCP_LISTEN`) and has a `/healthz` HEALTHCHECK. Registry: `ghcr.io`, always pushed with a pinned version tag (not only `latest`).

## Smoke test

    ZIMAOS_URL=... ZIMAOS_USERNAME=... ZIMAOS_PASSWORD=... ./smoke.sh

Lists the tools and calls each one, printing only byte counts and error flags.

## Development

    go vet ./...
    go test ./... -race

Tests use `net/http/httptest` mocks; no ZimaOS instance or credentials are needed.

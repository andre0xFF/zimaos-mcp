# zimaos-mcp

MCP server (stdio, read-only by default) for the ZimaOS HTTP API, written in Go with the official
[`modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk).
Proof of concept: LAN/VPN use only, never expose the API publicly.

## Tools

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
Each submits the async operation, then polls `appgrid` (every 2s, 120s timeout) and reports the final status;
a timeout is returned as an error with the last status seen.

| Tool | Endpoint |
|---|---|
| `zimaos_app_install_compose(yaml)` | `POST /v2/app_management/compose`; app name is the YAML's top-level `name:`; polls until `running` |
| `zimaos_app_install_store(store_app_id)` | `GET /v2/app_management/apps/{id}/compose`, fetched as YAML (`Accept: application/yaml`), `networks.*.external` bools normalised, posts it, polls until `running` |
| `zimaos_app_remove(name, delete_data)` | `DELETE /v2/app_management/compose/{name}?delete_config_folder=<delete_data>`; polls until the app is gone (destructive) |

App names must match `^[a-z0-9][a-z0-9_-]*$` (validated before any request). Start/stop is not supported.

Auth: logs in at `POST /v1/users/login` on first use, keeps the token in memory, and re-logs in once on a 401.

## Install

    go build -o zimaos-mcp .      # needs Go 1.23+

## Register with Claude Code

    claude mcp add zimaos \
      -e ZIMAOS_URL=http://zimanode.home \
      -e ZIMAOS_USERNAME=<user> \
      -e ZIMAOS_PASSWORD=<password> \
      -e ZIMAOS_ALLOW_WRITE=1 \   # optional: enables the write tools
      -- /absolute/path/to/zimaos-mcp

Credentials come only from env vars; nothing is hardcoded.

## Smoke test

    ZIMAOS_URL=... ZIMAOS_USERNAME=... ZIMAOS_PASSWORD=... ./smoke.sh

Lists the tools and calls each one, printing only byte counts and error flags.

## Development

    go vet ./...
    go test ./... -race

Tests use `net/http/httptest` mocks; no ZimaOS instance or credentials are needed.

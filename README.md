# zimaos-mcp

MCP server (read-only by default) for the ZimaOS HTTP API, written in Go with the official
[`modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk).
It works with any MCP client, over stdio or streamable HTTP.
Proof of concept: LAN/VPN use only, never expose the API publicly.

Compatibility: tested against ZimaOS 1.8.0.

## Tools

`zimaos_app_install_compose` rejects composes whose services use `privileged: true`, `pid`/`ipc`/`uts`/`cgroup`/`userns_mode: host`,
any `cap_add`, `devices` or `volumes_from`, any `security_opt` other than `no-new-privileges`,
`network_mode: container:…`/`service:…` (`host` is fine), or a bind mount (short or long syntax, or a named volume
with `o: bind`) of a protected host tree: `/etc`, `/root`, `/boot`, `/proc`, `/sys`, `/dev`, `/run`, `/var/run`,
`/var/lib/docker`, `/var/lib/containerd`, `/usr`, `/bin`, `/sbin`, `/lib`, `/lib64`, anything under them, or a parent
that contains one (`/`, `/var`). Sources starting with `~` or climbing out of the project directory (`../`) are
rejected too. Time-zone files (`/etc/localtime`, `/etc/timezone`, `/usr/share/zoneinfo`) are allowed. The server
expands compose variables and normalises paths first. The error lists every violation and the server posts nothing.
Set `ZIMAOS_ALLOW_PRIVILEGED=1` to bypass the check. Store installs are exempt. Known limit: the server cannot see
host symlinks, so a bind of a symlink under `/DATA` that points into a protected tree is not caught.

Both install tools return an error when the app shows a failed status (`error`, `failed`, `dead`, `exited`) on 3 checks
in a row, or is listed and then disappears from appgrid; other statuses keep waiting until `ZIMAOS_WRITE_TIMEOUT`.

| Tool | Endpoint |
|---|---|
| `zimaos_system_hardware` | `GET /v1/sys/hardware` |
| `zimaos_system_utilization` | `GET /v1/sys/utilization` |
| `zimaos_disks` | `GET /v2/local_storage/disk` |
| `zimaos_storage` | `GET /v2/local_storage/storage` |
| `zimaos_raid` | `GET /v2/local_storage/raid` |
| `zimaos_mounts` | `GET /v2/local_storage/mount` (trimmed; pseudo-filesystems and container overlays hidden) |
| `zimaos_apps` | `GET /v2/app_management/web/appgrid` (trimmed) |
| `zimaos_version` | probes `/v2/zimaos/zimaos/version`, `/v1/sys/version`, `/v1/sys/version/current`, `/v2/zimaos/info`. Uses the first that answers 200 |
| `zimaos_apps_upgradable` | `GET /v2/app_management/apps/upgradable` (trimmed). Installed apps with a store update: `store_app_id`, title, status, `type`, `current_version`, `target_version` |
| `zimaos_store_apps(query, category)` | `GET /v2/app_management/apps` (optional `?category=`). Filters by `query`. Returns at most 100 apps with `store_app_id`, title, category, tagline, port and `installed`. Use the `store_app_id` with `zimaos_app_install_store` |
| `zimaos_app_containers(name)` | `GET /v2/app_management/compose/{name}/containers`. Per service: container name, image, state, status, health, exit code. Drops env, labels and mounts |
| `zimaos_app_logs(name, lines)` (needs `ZIMAOS_ALLOW_LOGS=1`) | `GET /v2/app_management/compose/{name}/logs?lines=N`. Plain-text tail of an installed app's logs. `lines` defaults to 100 (max 500); output is capped at 64 KiB. Logs are app output and may contain sensitive data |
| `zimaos_store_categories` | `GET /v2/app_management/categories`. Returns each category's id, name, description and app count. Use a name as `category` of `zimaos_store_apps` |
| `zimaos_store_app_detail(store_app_id)` | `GET /v2/app_management/apps/{store_app_id}`. Returns description (capped at 2000 characters), version, image, and the ports, volumes and env variable names with their descriptions. It never returns env values. Use before `zimaos_app_install_store` |

### Resources

Compose files are MCP resources, not tools. A client reads them by URI. Claude Code reads them with an `@`
mention, for example `@zimaos:zimaos://apps/jellyfin/compose`. Clients with weak resource support may not list them.

| Resource template | Returns |
|---|---|
| `zimaos://store/apps/{store_app_id}/compose` | `GET /v2/app_management/apps/{store_app_id}/compose`. Compose YAML of a store app, exactly as the store publishes it. Always available. Find ids with `zimaos_store_apps` |
| `zimaos://apps/{name}/compose` | `GET /v2/app_management/compose/{name}` as YAML. Compose of an installed app: images, ports, volumes, env var names and networks. Only available when `ZIMAOS_COMPOSE` is `redacted` or `full`. `zimaos_apps` lists the names |

Both return `application/yaml`. A compose larger than 64 KiB is an error, never truncated. An unknown app or store id is
a "resource not found" error.

`ZIMAOS_COMPOSE` is set by the operator. An agent cannot change it.

| Value | Effect |
|---|---|
| unset, `off` (default) | The installed compose resource is not registered. An invalid value logs a warning and means `off` |
| `redacted` | Secret values become `<redacted>`. Keys, images, ports, volumes, paths and networks stay |
| `full` | The compose is returned as ZimaOS stores it, **secrets included**. They go to the MCP client and its LLM provider. The server logs a warning at startup |

Do not post a `redacted` compose back with `zimaos_app_install_compose`: it contains `<redacted>` placeholders and
would overwrite the real values. `full` allows read, edit and repost, at the cost of exposing the secrets.

Redaction rules (over-redaction is accepted):

- Every value under `environment` (map and list form). Empty values and bare names stay, because they mean pass-through.
- Any value whose key looks secret, anywhere in the document (labels, `x-casaos` and so on). A key looks secret when it
  contains `password`, `passwd`, `pwd`, `secret`, `token`, `apikey`, `api_key`, `access_key`, `private_key`, `credential`,
  `basicauth`, `_auth`, `auth_`, `salt`, `dsn` or `connection_string`, after lower-casing and treating `-`, `.` and `/` as `_`.
- In `command`, `entrypoint` and `healthcheck.test`: `KEY=value` with a secret key, the value of a secret flag such as
  `--password`, and `-u user:password`. Short flags such as `-p` are ambiguous and are not redacted.
- Any string with URL credentials (`scheme://user:pass@host`).

Redaction is best-effort. It cannot find a secret hidden in a free-form string that these rules do not match,
for example a token inside a shell script in `command`. Use `off` if that risk is not acceptable.
The server never logs compose content. It logs one line per read with the template, duration and outcome.

### Raw GET (opt-in, debugging)

`zimaos_api_get(path)` exists only when `ZIMAOS_ALLOW_RAW_GET=1`. `ZIMAOS_ALLOW_WRITE` has no effect on it.
It sends an authenticated GET to the configured `ZIMAOS_URL`. It returns the body as-is (JSON compact and not
unwrapped from `data`, otherwise text). It truncates the body at 64 KiB and adds a `[truncated N bytes]` note.
The path must start with `/v1/` or `/v2/`, may carry a query string, and must not contain `..`, `//`, `\`, `#`,
percent-encoded dots or slashes, spaces or control characters.
Secret guard: `/v2/app_management/compose` (the list and `/{name}` with sub-paths) and `/v1/users/…` are refused,
because they return compose env values or account data. This holds in every `ZIMAOS_COMPOSE` mode: the installed compose
resource is the only controlled way to read it. The tool allows store compose (`/v2/app_management/apps/…`).

### Write tools (opt-in)

The server does not register them unless `ZIMAOS_ALLOW_WRITE=1` is in its environment.
Each submits the async operation, then polls `appgrid` (every 2s) and reports the final status.
The timeout is 120s by default. Change it with `ZIMAOS_WRITE_TIMEOUT` (a Go duration such as `300s` or `5m`).
Invalid or non-positive values log a warning and use the default.
A timeout is **not** an error. The result says the operation is still in progress and gives the last status seen.
The client or agent must check `zimaos_apps` and must not resubmit. Installs fail up front, with no POST,
if an app of that name already exists. If the client sends a progress token, each poll emits a progress notification with the current status.

| Tool | Endpoint |
|---|---|
| `zimaos_app_install_compose(yaml)` | `POST /v2/app_management/compose`. The app name is the YAML's top-level `name:`. Polls until `running` |
| `zimaos_app_install_store(store_app_id)` | `GET /v2/app_management/apps/{id}/compose`, get as YAML (`Accept: application/yaml`). Normalises `networks.*.external` booleans, posts the YAML, and polls until `running` |
| `zimaos_app_remove(name, delete_data)` | `DELETE /v2/app_management/compose/{name}?delete_config_folder=<delete_data>`. Polls until the app is gone (destructive) |
| `zimaos_app_control(name, action)` | `PUT /v2/app_management/compose/{name}/status` with JSON string body `"start"`, `"stop"` or `"restart"`. Fails if the app is not installed. Polls until running (start/restart) or not running (stop) |

App names must match `^[a-z0-9][a-z0-9_-]*$` (the server checks them before any request).

Auth: logs in at `POST /v1/users/login` on first use, keeps the token in memory, and re-logs in once on a 401.

## Install

Task runner: [just](https://github.com/casey/just) 1.39+ (`brew install just`, `cargo install just`, or your package manager).

    just build                    # needs Go 1.27.4+ (see go.mod); or: go build -o zimaos-mcp ./cmd/zimaos-mcp
    ./zimaos-mcp -version         # prints the build version and exits (no env vars needed)

`just test` runs `go vet` and `go test -race`. `just cover` prints coverage.

## Connect a client over stdio

Any MCP client can start the binary as a stdio server. Give it the command (the absolute path to `zimaos-mcp`)
and these env vars: `ZIMAOS_URL`, `ZIMAOS_USERNAME`, `ZIMAOS_PASSWORD`, plus the optional `ZIMAOS_ALLOW_WRITE`,
`ZIMAOS_WRITE_TIMEOUT`, `ZIMAOS_ALLOW_PRIVILEGED`, `ZIMAOS_ALLOW_RAW_GET`, `ZIMAOS_ALLOW_LOGS` and `ZIMAOS_COMPOSE`.

Generic `mcpServers` JSON, accepted by most clients (Cursor, Claude Desktop, Cline and others):

    {
      "mcpServers": {
        "zimaos": {
          "command": "/absolute/path/to/zimaos-mcp",
          "args": [],
          "env": {
            "ZIMAOS_URL": "http://zimaos.local",
            "ZIMAOS_USERNAME": "<user>",
            "ZIMAOS_PASSWORD": "<password>"
          }
        }
      }
    }

Example with Claude Code:

    claude mcp add zimaos \
      -e ZIMAOS_URL=http://zimaos.local \
      -e ZIMAOS_USERNAME=<user> \
      -e ZIMAOS_PASSWORD=<password> \
      -- /absolute/path/to/zimaos-mcp

Optional env vars, added with more `-e` flags (or in the `env` block):

| Variable | Effect |
|---|---|
| `ZIMAOS_ALLOW_WRITE=1` | Registers the write tools. |
| `ZIMAOS_WRITE_TIMEOUT=300s` | Wait time of write tools. Default `120s`. |
| `ZIMAOS_ALLOW_PRIVILEGED=1` | Disables the compose safety check. |
| `ZIMAOS_ALLOW_RAW_GET=1` | Registers `zimaos_api_get`. |
| `ZIMAOS_ALLOW_LOGS=1` | Registers `zimaos_app_logs`. |
| `ZIMAOS_COMPOSE=redacted` | Serves the compose of installed apps as a resource. `off` (default), `redacted` or `full`. See Resources. |
| `ZIMAOS_LOG_LEVEL` | `debug`, `info` (default), `warn` or `error`. |
| `ZIMAOS_LOG_FORMAT` | `text` (default) or `json`. |

Credentials come only from env vars. The code contains no credentials.

### Logging

Logs go to stderr (stdout is the MCP protocol in stdio mode) through `log/slog`. At `info` you get the startup
config (version, transport, which opt-in flags are on), logins, one line per tool call (name, duration,
outcome), an audit line per write (app name and action only), safety-policy rejections and rejected bearer tokens.
`debug` adds one line per upstream ZimaOS request (method, path without query, status, duration). Tokens, passwords,
tool arguments, compose YAML and response bodies are never logged.

## Install from the ZimaOS app store

Prerequisites:

- A ZimaOS v2 box that can reach the published store and the container registry.
- A ZimaOS user for the server to log in as.

1. In ZimaOS, open **App Store** -> **Community Store** and add the store source URL: `<BASE_URL>/store.json`.
   `<BASE_URL>` is the public URL of the built `dist/` folder (the `BASE_URL` of `scripts/build_dist.sh`, for example `https://andre0xff.github.io/<repo>`).
2. Open the **ZimaOS MCP** app and click **Install**.
3. Fill in the environment variables on the install screen:
   - `ZIMAOS_URL`, `ZIMAOS_USERNAME`, `ZIMAOS_PASSWORD`: required. The server logs in to ZimaOS with these.
   - `ZIMAOS_MCP_TOKEN`: set a long random string. Clients must send it as a bearer token.
   - `ZIMAOS_ALLOW_RAW_GET`: leave empty, or set to `1` to enable the `zimaos_api_get` debug tool.
   - `ZIMAOS_ALLOW_LOGS`: leave empty, or set to `1` to enable the `zimaos_app_logs` tool.
   - `ZIMAOS_ALLOW_WRITE`: leave empty for read-only tools, or set to `1` to enable the write tools.
   - `ZIMAOS_COMPOSE`: leave empty, or set to `redacted` or `full` to serve installed-app compose files as resources.
4. Start the app. Port `8080` serves MCP at `/mcp`. The app has no web interface: its open button shows `/healthz`, which returns `ok`.

Expected result: `http://zimaos.local:8080/healthz` returns `ok`.

### First run: unconfigured state

The store compose ships the variables empty and labels each one (service-level `x-casaos.envs`). `scripts/build_dist.sh` restores it after the upstream build removes it. ZimaOS may still install the app without asking for them. In HTTP mode the server does not exit when `ZIMAOS_URL`, `ZIMAOS_USERNAME` or `ZIMAOS_PASSWORD` is missing. It stays up so ZimaOS shows the app as running:

- `/healthz` returns `200` with `not configured: missing ZIMAOS_URL, ...` (variable names only, never values).
- `/mcp` returns `503` with the same message.
- The log prints the missing names once at startup.

To finish setup, open the app's menu in ZimaOS, choose **Settings**, fill in the environment variables listed above, and save. ZimaOS recreates the container, and `/healthz` then returns `ok`.

Stdio mode (no `ZIMAOS_MCP_LISTEN`) still exits with an error when the variables are missing.

## Connect a client over HTTP

Point any client that supports streamable HTTP at `http://zimaos.local:8080/mcp` and send the header
`Authorization: Bearer <token>`, where `<token>` is the value of `ZIMAOS_MCP_TOKEN`.
`http://zimaos.local:8080/healthz` returns `ok` without auth.

Generic JSON for clients that take `url` + `headers`:

    {
      "mcpServers": {
        "zimaos": {
          "url": "http://zimaos.local:8080/mcp",
          "headers": { "Authorization": "Bearer <token>" }
        }
      }
    }

Example with Claude Code:

    claude mcp add --transport http zimaos http://zimaos.local:8080/mcp --header "Authorization: Bearer <token>"

Run `claude mcp list` to check the connection.

## Security notes

- Use on a LAN or VPN only. Never expose port `8080` to the internet.
- Set `ZIMAOS_MCP_TOKEN`. Without it, `/mcp` accepts any client.
- Write tools are off unless `ZIMAOS_ALLOW_WRITE=1`. Keep them off if you only need to read.
- `zimaos_api_get` is off unless `ZIMAOS_ALLOW_RAW_GET=1`. It refuses compose and user endpoints.
- `zimaos_app_logs` is off unless `ZIMAOS_ALLOW_LOGS=1`. App logs can contain tokens, database URLs and env dumps.
- The installed compose resource is off unless `ZIMAOS_COMPOSE` is `redacted` or `full`. `full` sends secrets to the client. `redacted` is best-effort: see Resources.
- The compose safety check stays on unless `ZIMAOS_ALLOW_PRIVILEGED=1`.
- This repository holds no credentials. Set them only as environment variables on the app or the client.

## Release flow

0. Run `just contract` against the box (see Development) and do not tag if it fails. Then, if `internal/tools/writes.go` or `internal/zimaos/client.go` changed since the last tag, or the box's ZimaOS version changed, run the live write canary: `just canary zimaos.local` (see Development).
1. Pick a version, for example `0.1.1`, and tag it: `git tag v0.1.1`.
2. Build and push the multi-arch image: `IMAGE=ghcr.io/andre0xff/zimaos-mcp VERSION=0.1.1 just image-push`.
3. In `store/Apps/zimaos-mcp/docker-compose.yml`, set the image tag and `x-casaos.version` to the same version.
4. Rebuild the store: `BASE_URL=<BASE_URL> ./scripts/build_dist.sh`. The `Build store` GitHub workflow does the same on a push to `main` that changes `store/**`.
5. Publish the new `dist/` folder at `<BASE_URL>`.

Expected result: ZimaOS shows the new version in the store.

## HTTP transport (optional)

By default the server speaks MCP over stdio. Set `ZIMAOS_MCP_LISTEN` (e.g. `:8080`) to serve streamable HTTP at `/mcp` instead:

    ZIMAOS_MCP_LISTEN=:8080 ZIMAOS_MCP_TOKEN=<token> ./zimaos-mcp
    # example client registration (Claude Code); any streamable HTTP client works
    claude mcp add --transport http zimaos http://localhost:8080/mcp --header "Authorization: Bearer <token>"

- `ZIMAOS_MCP_TOKEN`: when set, `/mcp` requires `Authorization: Bearer <token>` (401 otherwise). Listening on a non-loopback address without a token logs a warning. Keep such a server on a trusted LAN/VPN only.
- `/healthz` needs no auth and returns 200 (for Docker healthchecks).
- SIGTERM/SIGINT shut the server down gracefully.

## Container image

    just image                                   # local build, tagged ghcr.io/owner/zimaos-mcp:<git version>
    IMAGE=ghcr.io/andre0xff/zimaos-mcp VERSION=0.1.0 just image-push   # multi-arch (amd64+arm64) push

The image runs as a non-root user, listens on `:8080` (`ZIMAOS_MCP_LISTEN`) and has a `/healthz` HEALTHCHECK. Registry: `ghcr.io`, always pushed with a pinned version tag (not only `latest`).

## Testing a local change against the live box

Everything here builds and runs **your working tree** on your machine against the box's API; nothing replaces the `zimaos-mcp` app already installed on the box.

    just dev-check                           # test, smoke, contract: read-only
    just dev-check zimaos.local      # also runs the live canary: changes the box (throwaway app only)

Credentials (`ZIMAOS_URL`, `ZIMAOS_USERNAME`, `ZIMAOS_PASSWORD`) come from the environment or `~/.config/zimaos-mcp/contract.env`.

| You changed | Run | Changes the box? |
| --- | --- | --- |
| anything | `just test` | no |
| read tools or parsers | `just smoke` | no |
| how the box's API is used | `just contract` | no |
| write tools, client or policy | `just canary zimaos.local` | yes, throwaway app only |
| full end-to-end, as Claude Code uses it | register the local binary (below) | only if you call write tools |

`just smoke` (`smoke.sh`) starts the binary with write, raw-GET, privileged and listen modes forced off, calls every read-only tool that needs no arguments, and exits non-zero on any error or missing response. It prints tool names, byte counts and error flags only.

End-to-end with Claude Code:

    just build
    claude mcp add zimaos-dev -e ZIMAOS_URL=http://zimaos.local -e ZIMAOS_USERNAME=... -e ZIMAOS_PASSWORD=... -- "$PWD/zimaos-mcp"

Add `-e ZIMAOS_ALLOW_WRITE=1` only when you need write tools, and try those on throwaway apps.

`dev-check` does **not** cover: the MCP layer against the real box (that runs against a fake in `go test -run Stdio ./cmd/zimaos-mcp`), the `zimaos_app_install_store` POST, HTTP mode, the Docker image and the store package.

## Development

    go vet ./...
    go test ./... -race

`just test` is hermetic: `net/http/httptest` mocks plus recorded, redacted ZimaOS responses in
`internal/tools/testdata/contract/`. You do not need a ZimaOS instance, network or credentials.

Live API contract check (GET only, plus login; does not change the box):

    just contract           # compare the live box with the recorded shapes
    just contract-update    # re-record shapes, redacted fixtures and the version

`just contract` reads the logs of an installed app named `zimaos-mcp` (like the store check assumes `jellyfin`), so install this server under that name or the `app_logs` check returns 404.

Both need `ZIMAOS_URL`, `ZIMAOS_USERNAME` and `ZIMAOS_PASSWORD`, from the environment or from the env file
`CONTRACT_ENV` (default `~/.config/zimaos-mcp/contract.env`, sourced and never printed).
`just contract` fails when a required field is missing, or a recorded key is removed or changes type, and it
names paths and types only, never a value. New keys are reported as information. `just contract-update`
redacts by default (every string becomes `s<N>`, every number `0`, except a short per-endpoint allowlist),
then re-reads what it wrote and deletes it if a live string, credential, host, IP or MAC is in it. After
an update, review `git diff internal/tools/testdata` and update the "Compatibility" line above if
`zimaos-version.txt` changed. ZimaOS does not expose its version over the API, so set `zimaos-version.txt` by hand after an OS update; `just contract-update` keeps it. The endpoint list lives in `internal/tools/endpoints.go`.

Scheduled drift detection (OUTS-198), two independent jobs:

- **Upstream watch** (`.github/workflows/api-watch.yml`, weekly + `workflow_dispatch`, no secrets, no box): fails when
  the latest `IceWhaleTech/ZimaOS` release differs from `internal/tools/testdata/contract/upstream-release.txt`
  ("new ZimaOS release: run `just contract`"), or when an IceWhale OpenAPI spec URL answers 200 again (they all 404 today).
- **Live contract autopilot** (Multica, agent Operator, Mondays 08:00 `Europe/Lisbon`, runs on the daemon host that
  can reach the box): runs `just contract` and, only on drift, creates one unassigned `backlog` issue
  `ZimaOS API drift <date> (<old>→<new>)` holding the shape diff, failing required paths and versions.

Create the credentials file on the daemon host (keys only, never commit or echo it):

    mkdir -p ~/.config/zimaos-mcp && install -m 600 /dev/null ~/.config/zimaos-mcp/contract.env
    # then edit it to contain: ZIMAOS_URL=...  ZIMAOS_USERNAME=...  ZIMAOS_PASSWORD=...

Fix loop for a drift issue: 1. `just contract-update`; 2. review `git diff internal/tools/testdata`; 3. adapt the
parser and add a regression test from the new fixture; 4. bump the Compatibility line (and `upstream-release.txt`);
5. merge to `main` and push.

Live write canary (human-run only, **changes the live box**):

    just canary zimaos.local                              # install, stop, start, restart, remove
    just canary zimaos.local -canary.failure                # also check the failed-install verdict
    just canary-cleanup zimaos.local                              # remove a leftover canary

It drives the real write code against the box in `ZIMAOS_URL` (credentials from the environment or
`~/.config/zimaos-mcp/contract.env`, override with `CONTRACT_ENV=`). It only touches the throwaway apps
`zimaos-mcp-canary` and `zimaos-mcp-canary-exits` (`alpine:3.20`, no ports, volumes or env, `restart: "no"`),
refuses if one already exists, refuses unless the host argument equals the `ZIMAOS_URL` host, and removes its app on
failure or Ctrl-C. It never runs in `just test` or CI.

Layout:

| Path | Contents |
| --- | --- |
| `cmd/zimaos-mcp` | `main`: flags, env config, transport selection |
| `internal/zimaos` | authenticated ZimaOS API client (lazy login, 401 re-login) |
| `internal/tools` | MCP tool definitions and registration (`tools.NewServer`) |
| `internal/compose` | compose safety policy for `zimaos_app_install_compose` |
| `internal/httpserver` | streamable HTTP transport, bearer auth, `/healthz` |

## Contributing and license

See [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md) and the [MIT License](LICENSE).

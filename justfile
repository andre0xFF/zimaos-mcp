image := env("IMAGE", "ghcr.io/andre0xff/zimaos-mcp")
platforms := env("PLATFORMS", "linux/amd64,linux/arm64")
version := env("VERSION", `git describe --always --dirty 2>/dev/null || echo dev`)
contract_env := env("CONTRACT_ENV", home_directory() / ".config/zimaos-mcp/contract.env")

# Live API credentials: from the environment or the contract env file. The file is sourced, never printed.
load_contract_env := 'set -a; if [ -f "' + contract_env + '" ]; then . "' + contract_env + '"; fi; set +a'

default:
    @just --list

build:
    go build -ldflags "-X main.version={{ version }}" -o zimaos-mcp ./cmd/zimaos-mcp

test:
    go vet ./...
    go vet -tags canary ./...
    go vet -tags contract ./...
    go test -race ./...

cover:
    go test -coverprofile=coverage.out ./...
    go tool cover -func=coverage.out | tail -1

# Local single-arch image, loaded into the Docker daemon.
image:
    docker build --build-arg VERSION={{ version }} -t {{ image }}:{{ version }} .

# Multi-arch build, pushed to the registry. Requires `docker login` and a buildx builder.
image-push:
    docker buildx build --platform {{ platforms }} --build-arg VERSION={{ version }} -t {{ image }}:{{ version }} --push .

# Live API contract check (OUTS-197): GET only, plus the client's login.
contract:
    @{{ load_contract_env }}; go test -tags contract -run '^TestContract$' -count=1 -v ./internal/tools

# Re-record internal/tools/testdata/contract (shapes, redacted fixtures, version) from the live box.
contract-update:
    @{{ load_contract_env }}; go test -tags contract -run '^TestContract$' -count=1 -v ./internal/tools -args -update

# Changes the live box: installs, stops, starts, restarts and removes a throwaway
# app. Human-run only; never from `just test` or CI.
# just canary zimaos.local [-canary.failure]
canary confirm flags="":
    @{{ load_contract_env }}; go test -tags canary -run '^TestCanary$' -count=1 -timeout 20m -v ./internal/tools -args -canary.confirm={{ confirm }} {{ flags }}

canary-cleanup confirm:
    @{{ load_contract_env }}; go test -tags canary -run '^TestCanaryCleanup$' -count=1 -timeout 20m -v ./internal/tools -args -canary.confirm={{ confirm }}

# Read-only smoke test of the local binary against the live box (OUTS-205).
smoke: build
    @{{ load_contract_env }}; ./smoke.sh ./zimaos-mcp

# Check the working tree against the live box: test, smoke, contract. The live canary runs only when confirm is given.
dev-check confirm="" flags="": test smoke contract
    @if [ -n "{{ confirm }}" ]; then {{ just_executable() }} canary "{{ confirm }}" {{ flags }}; else echo "dev-check: read-only (pass a confirm host to also run the live canary)"; fi

# Single local entrypoint, same checks as CI.
ci: test

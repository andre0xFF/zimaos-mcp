IMAGE ?= ghcr.io/andre0xff/zimaos-mcp
PLATFORMS ?= linux/amd64,linux/arm64
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)

.PHONY: build test cover image image-push contract contract-update

build:
	go build -ldflags "-X main.version=$(VERSION)" -o zimaos-mcp .

test:
	go vet ./...
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

# Live API contract check against the ZimaOS box (GET only, plus login). Credentials come
# from $(CONTRACT_ENV) if it exists (ZIMAOS_URL, ZIMAOS_USERNAME, ZIMAOS_PASSWORD), else
# from the environment. The file is sourced, never printed.
CONTRACT_ENV ?= $(HOME)/.config/zimaos-mcp/contract.env
CONTRACT_LOAD = set -a; if [ -f "$(CONTRACT_ENV)" ]; then . "$(CONTRACT_ENV)"; fi; set +a

contract:
	@$(CONTRACT_LOAD); go test -tags contract -run TestContract -count=1 -v .

# Re-record testdata/contract (shapes, redacted fixtures, version) from the live box.
contract-update:
	@$(CONTRACT_LOAD); go test -tags contract -run TestContract -count=1 -v . -update

# Local single-arch image, loaded into the Docker daemon.
image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

# Multi-arch build, pushed to the registry. Requires `docker login` and a buildx builder.
image-push:
	docker buildx build --platform $(PLATFORMS) --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) --push .

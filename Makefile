IMAGE ?= ghcr.io/andre0xff/zimaos-mcp
PLATFORMS ?= linux/amd64,linux/arm64
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)

.PHONY: build test cover image image-push canary canary-cleanup

# Live write canary (OUTS-200): credentials from the environment or this file.
CONTRACT_ENV ?= $(HOME)/.config/zimaos-mcp/contract.env

build:
	go build -ldflags "-X main.version=$(VERSION)" -o zimaos-mcp ./cmd/zimaos-mcp

test:
	go vet ./...
	go vet -tags canary ./...
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

# Local single-arch image, loaded into the Docker daemon.
image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

# Multi-arch build, pushed to the registry. Requires `docker login` and a buildx builder.
image-push:
	docker buildx build --platform $(PLATFORMS) --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) --push .

# Changes the live box: installs, stops, starts, restarts and removes a throwaway
# app. Human-run only; never from `make test` or CI.
#   make canary CONFIRM=zimaos.local [CANARY_FLAGS=-canary.failure]
canary canary-cleanup:
	@if [ -z "$(CONFIRM)" ]; then echo "usage: make $@ CONFIRM=<host of ZIMAOS_URL> [CANARY_FLAGS=-canary.failure]" >&2; exit 2; fi
	@set -a; if [ -f "$(CONTRACT_ENV)" ]; then . "$(CONTRACT_ENV)"; fi; set +a; \
	go test -tags canary -run '^$(if $(filter canary,$@),TestCanary,TestCanaryCleanup)$$' -count=1 -timeout 20m -v ./internal/tools -args -canary.confirm=$(CONFIRM) $(CANARY_FLAGS)

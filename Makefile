IMAGE ?= ghcr.io/andre0xff/zimaos-mcp
PLATFORMS ?= linux/amd64,linux/arm64
VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)

.PHONY: build test cover image image-push

build:
	go build -ldflags "-X main.version=$(VERSION)" -o zimaos-mcp ./cmd/zimaos-mcp

test:
	go vet ./...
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

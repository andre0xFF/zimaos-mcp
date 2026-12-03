VERSION ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)

.PHONY: build test cover

build:
	go build -ldflags "-X main.version=$(VERSION)" -o zimaos-mcp .

test:
	go vet ./...
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

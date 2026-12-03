# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/zimaos-mcp ./cmd/zimaos-mcp

# alpine (not distroless) so HEALTHCHECK can use busybox wget.
FROM alpine:3.24
RUN adduser -D -u 10001 app
COPY --from=build /out/zimaos-mcp /usr/local/bin/zimaos-mcp
USER app
ENV ZIMAOS_MCP_LISTEN=:8080
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["zimaos-mcp"]

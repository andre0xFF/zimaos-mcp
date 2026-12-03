#!/bin/sh
# QA of the stdio MCP contract (OUTS-184): builds the real binary, runs it over
# stdio against a fake ZimaOS (httptest) and checks tool lists, every read tool
# and the error paths. No ZimaOS credentials or network needed.
set -eu
cd "$(dirname "$0")/../.."
exec go test -race -count=1 -run 'Stdio' -v ./cmd/zimaos-mcp

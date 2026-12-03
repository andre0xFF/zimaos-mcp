# Contributing

Thanks for helping. This is a small Go MCP server for the ZimaOS HTTP API.

## Ground rules

- **Never test destructive calls against a ZimaOS server you care about.** Unit tests use fake servers; keep it that way.
- **Never log or commit tokens, passwords or compose env values.**
- Write tools must keep honoring the policy gates (`ZIMAOS_ALLOW_WRITE`, the privileged-compose check).
- For anything larger than a small fix, open an issue first so we can agree on the approach.

## Development

```sh
make build   # build ./zimaos-mcp
make test    # go vet + go test -race ./...
```

Go version is pinned in `go.mod`. Add or update tests with your change. `cmd/zimaos-mcp/docs_test.go` checks that the README
matches the registered tools, so update the README when you add or change a tool.

## Pull requests

1. Fork the repo and branch from `main`.
2. Keep the change focused; one concern per PR.
3. Fill in the PR template (intent, what did and did not change, how you checked it).
4. CI must pass. A maintainer will review; PRs are squash-merged.

By contributing you agree your work is licensed under the [MIT License](LICENSE).
Please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

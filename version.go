package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var versionCandidates = []string{"/v2/zimaos/zimaos/version", "/v1/sys/version", "/v1/sys/version/current", "/v2/zimaos/info"}

const versionUnavailable = "ZimaOS version is not exposed by this ZimaOS (probed: "

// probeVersion returns the first candidate endpoint that answers 200.
// 404s are skipped; any other error aborts the probe.
func probeVersion(ctx context.Context, c *client) (*mcp.CallToolResult, any, error) {
	for _, p := range versionCandidates {
		raw, err := c.get(ctx, p)
		if err == nil {
			if !json.Valid(raw) { // e.g. CasaOS /v1/sys/version/current returns plain text
				return text(strings.TrimSpace(string(raw))), nil, nil
			}
			return data(raw, nil)
		}
		var se *statusError
		if errors.As(err, &se) && se.code == 404 {
			continue
		}
		return fail(err)
	}
	return text(versionUnavailable + strings.Join(versionCandidates, ", ") + ")"), nil, nil
}

func addVersion(s *mcp.Server, c *client) {
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_version",
		Description: fmt.Sprintf("ZimaOS version/info; probes %d candidate endpoints, reports if none is exposed.", len(versionCandidates)),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			return probeVersion(ctx, c)
		})
}

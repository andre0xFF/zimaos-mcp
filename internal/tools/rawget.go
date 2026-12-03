package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const rawGetMax = 64 << 10

type rawGetArgs struct {
	Path string `json:"path" jsonschema:"API path starting with /v1/ or /v2/, optionally with a query string"`
}

// blockedPaths are refused because upstream returns secrets there (compose with env
// values filled in, account data). Matched on the lower-cased path without query.
var blockedPaths = []struct{ prefix, why string }{
	{"/v2/app_management/compose", "compose endpoints return installed compose with env values filled in, which can contain secrets"},
	{"/v1/users", "user and account endpoints are not exposed"},
}

// checkRawPath validates a zimaos_api_get path. It returns an error describing
// the first violated rule.
func checkRawPath(p string) error {
	if !strings.HasPrefix(p, "/v1/") && !strings.HasPrefix(p, "/v2/") {
		return errors.New("path must start with /v1/ or /v2/")
	}
	for _, r := range p {
		if unicode.IsControl(r) || r == ' ' {
			return errors.New("path must not contain control characters or spaces")
		}
	}
	if strings.Contains(p, "..") || strings.Contains(p, "//") || strings.Contains(p, `\`) || strings.Contains(p, "#") {
		return errors.New(`path must not contain "..", "//", "\" or "#"`)
	}
	lower := strings.ToLower(p)
	if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return errors.New("path must not contain percent-encoded dots or slashes")
	}
	base, _, _ := strings.Cut(lower, "?")
	// Match against the decoded path: the server decodes %XX, so "/v1/user%73"
	// must be treated as "/v1/users".
	dec, err := url.PathUnescape(base)
	if err != nil {
		return errors.New("path has invalid percent-encoding")
	}
	base = strings.TrimRight(strings.ToLower(dec), "/")
	for _, b := range blockedPaths {
		if base == b.prefix || strings.HasPrefix(base, b.prefix+"/") {
			return fmt.Errorf("refused: %s", b.why)
		}
	}
	return nil
}

// rawBody renders a response body: compact JSON as-is, else text, capped at rawGetMax.
func rawBody(raw []byte) string {
	var buf bytes.Buffer
	if json.Valid(raw) && json.Compact(&buf, raw) == nil {
		raw = buf.Bytes()
	}
	if len(raw) > rawGetMax {
		return fmt.Sprintf("%s\n[truncated %d bytes]", raw[:rawGetMax], len(raw)-rawGetMax)
	}
	return string(raw)
}

func rawGet(ctx context.Context, c *zimaos.Client, path string) (*mcp.CallToolResult, any, error) {
	if err := checkRawPath(path); err != nil {
		return fail(err)
	}
	raw, err := c.Get(ctx, path)
	if err != nil {
		return fail(err)
	}
	return text(rawBody(raw)), nil, nil
}

func addRawGet(s *mcp.Server, c *zimaos.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_api_get",
		Description: "Debug: raw authenticated GET against the ZimaOS API. Path must start with /v1/ or /v2/. Returns the body as-is (not unwrapped), truncated at 64 KiB. Compose and user endpoints are refused.",
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, a rawGetArgs) (*mcp.CallToolResult, any, error) {
			return rawGet(ctx, c, a.Path)
		})
}

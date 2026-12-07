package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

const (
	defaultLogLines = 100
	maxLogLines     = 500
	maxLogBytes     = 64 << 10
)

type logsArgs struct {
	Name  string `json:"name" jsonschema:"installed app name, as listed by zimaos_apps"`
	Lines int    `json:"lines,omitempty" jsonschema:"number of recent log lines, default 100, max 500"`
}

// appLogs extracts the plain-text log from a compose logs response, keeping the tail
// when it exceeds maxLogBytes.
func appLogs(raw []byte) (*mcp.CallToolResult, any, error) {
	var env struct {
		Data *string `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(badJSON(raw, err))
	}
	if env.Data == nil {
		return fail(fmt.Errorf("response has no string \"data\" field"))
	}
	out := *env.Data
	if len(out) > maxLogBytes {
		cut := len(out) - maxLogBytes
		for cut < len(out) && !utf8.RuneStart(out[cut]) {
			cut++
		}
		out = fmt.Sprintf("[truncated %d bytes]\n", cut) + out[cut:]
	}
	return text(out), nil, nil
}

func addLogs(s *mcp.Server, c *zimaos.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_logs",
		Description: "Recent logs of an installed app (plain text, default 100 lines, max 500, capped at 64 KiB). Logs are app output and may contain sensitive data.",
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, a logsArgs) (*mcp.CallToolResult, any, error) {
			if err := validName(a.Name); err != nil {
				return fail(err)
			}
			lines := a.Lines
			if lines == 0 {
				lines = defaultLogLines
			}
			if lines < 1 || lines > maxLogLines {
				return fail(fmt.Errorf("invalid lines %d: must be between 1 and %d", lines, maxLogLines))
			}
			raw, err := c.Get(ctx, pathComposeLogs(a.Name, lines))
			if err != nil {
				return fail(err)
			}
			return appLogs(raw)
		})
}

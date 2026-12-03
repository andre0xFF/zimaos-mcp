// zimaos-mcp: read-only MCP server (stdio) for the ZimaOS HTTP API.
// Config via env: ZIMAOS_URL, ZIMAOS_USERNAME, ZIMAOS_PASSWORD.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noArgs struct{}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func fail(err error) (*mcp.CallToolResult, any, error) {
	r := text(err.Error())
	r.IsError = true
	return r, nil, nil
}

// data extracts the "data" field and pretty-prints it, optionally transformed.
func data(raw []byte, f func(any) any) (*mcp.CallToolResult, any, error) {
	var env struct {
		Data any `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(err)
	}
	v := env.Data
	if f != nil {
		v = f(v)
	}
	out, _ := json.MarshalIndent(v, "", "  ")
	return text(string(out)), nil, nil
}

func addGet(s *mcp.Server, c *client, name, desc, path string, f func(any) any) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			raw, err := c.get(ctx, path)
			if err != nil {
				return fail(err)
			}
			return data(raw, f)
		})
}

// keep returns a transform that retains only the given keys of each list item.
func keep(keys ...string) func(any) any {
	return func(v any) any {
		list, ok := v.([]any)
		if !ok {
			return v
		}
		out := make([]any, 0, len(list))
		for _, it := range list {
			m, _ := it.(map[string]any)
			n := map[string]any{}
			for _, k := range keys {
				if x, ok := m[k]; ok {
					n[k] = x
				}
			}
			out = append(out, n)
		}
		return out
	}
}

func main() {
	log.SetOutput(os.Stderr)
	base := strings.TrimRight(os.Getenv("ZIMAOS_URL"), "/")
	user, pass := os.Getenv("ZIMAOS_USERNAME"), os.Getenv("ZIMAOS_PASSWORD")
	if base == "" || user == "" || pass == "" {
		log.Fatal("ZIMAOS_URL, ZIMAOS_USERNAME and ZIMAOS_PASSWORD must be set")
	}
	c := &client{base: base, user: user, pass: pass, http: &http.Client{Timeout: 15 * time.Second}}

	s := mcp.NewServer(&mcp.Implementation{Name: "zimaos-mcp", Version: "0.1.0"}, nil)
	addGet(s, c, "zimaos_system_hardware", "Hardware info (CPU arch, drive model) of the ZimaOS host.", "/v1/sys/hardware", nil)
	addGet(s, c, "zimaos_system_utilization", "Live utilization: CPU, GPU, memory, network, system disk.", "/v1/sys/utilization", nil)
	addGet(s, c, "zimaos_disks", "Physical disks with model, size, health, temperature, partitions.", "/v2/local_storage/disk", nil)
	addGet(s, c, "zimaos_storage", "Storage volumes: mount point, filesystem, size/used/avail, health.", "/v2/local_storage/storage", nil)
	addGet(s, c, "zimaos_raid", "RAID arrays configured on the host.", "/v2/local_storage/raid", nil)
	addGet(s, c, "zimaos_apps", "Installed apps with name, title, status, port and store id.", "/v2/app_management/web/appgrid",
		keep("name", "title", "status", "app_type", "port", "scheme", "store_app_id"))

	addVersion(s, c)
	if os.Getenv("ZIMAOS_ALLOW_WRITE") == "1" {
		addWrites(s, c, writeTimeout(os.Getenv("ZIMAOS_WRITE_TIMEOUT")))
	}

	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

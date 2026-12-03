// zimaos-mcp: read-only MCP server (stdio, or streamable HTTP via ZIMAOS_MCP_LISTEN) for the ZimaOS HTTP API.
// Config via env: ZIMAOS_URL, ZIMAOS_USERNAME, ZIMAOS_PASSWORD.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}

type noArgs struct{}

// handleFlags parses command-line flags; it reports true when the process
// should exit without starting the server (e.g. -version).
func handleFlags(args []string, out io.Writer) (bool, error) {
	fs := flag.NewFlagSet("zimaos-mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return true, err
	}
	if *showVersion {
		fmt.Fprintln(out, version)
		return true, nil
	}
	return false, nil
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func fail(err error) (*mcp.CallToolResult, any, error) {
	r := text(err.Error())
	r.IsError = true
	return r, nil, nil
}

// data extracts the "data" field and returns it as compact JSON, optionally
// transformed. A response without a "data" key is an error.
func data(raw []byte, f func(any) any) (*mcp.CallToolResult, any, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(badJSON(raw, err))
	}
	v, ok := env["data"]
	if !ok {
		return fail(errors.New("response has no \"data\" field"))
	}
	if f != nil {
		v = f(v)
	}
	out, _ := json.Marshal(v)
	return text(string(out)), nil, nil
}

func addGet(s *mcp.Server, c *client, name, desc, path string, f func(any) any) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc,
		Annotations: readOnly},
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

// buildServer registers all tools on a new MCP server.
func buildServer(c *client) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "zimaos-mcp", Version: version}, nil)
	s.AddReceivingMiddleware(loggingMiddleware)
	addGet(s, c, "zimaos_system_hardware", "Hardware info (CPU arch, drive model) of the ZimaOS host.", "/v1/sys/hardware", nil)
	addGet(s, c, "zimaos_system_utilization", "Live utilization: CPU, GPU, memory, network, system disk.", "/v1/sys/utilization", nil)
	addGet(s, c, "zimaos_disks", "Physical disks with model, size, health, temperature, partitions.", "/v2/local_storage/disk", nil)
	addGet(s, c, "zimaos_storage", "Storage volumes: mount point, filesystem, size/used/avail, health.", "/v2/local_storage/storage", nil)
	addGet(s, c, "zimaos_raid", "RAID arrays configured on the host.", "/v2/local_storage/raid", nil)
	addGet(s, c, "zimaos_apps", "Installed apps with name, title, status, port and store id.", "/v2/app_management/web/appgrid",
		keep("name", "title", "status", "app_type", "port", "scheme", "store_app_id"))

	addVersion(s, c)
	addStore(s, c)
	if os.Getenv("ZIMAOS_ALLOW_RAW_GET") == "1" {
		addRawGet(s, c)
	}
	if os.Getenv("ZIMAOS_ALLOW_WRITE") == "1" {
		addWrites(s, c, writeTimeout(os.Getenv("ZIMAOS_WRITE_TIMEOUT")))
	}
	return s
}

func main() {
	setupLogging(os.Stderr, os.Getenv("ZIMAOS_LOG_LEVEL"), os.Getenv("ZIMAOS_LOG_FORMAT"))
	if exit, err := handleFlags(os.Args[1:], os.Stdout); err != nil {
		fatal("invalid arguments", err)
	} else if exit {
		return
	}
	base := strings.TrimRight(os.Getenv("ZIMAOS_URL"), "/")
	user, pass := os.Getenv("ZIMAOS_USERNAME"), os.Getenv("ZIMAOS_PASSWORD")
	listen := os.Getenv("ZIMAOS_MCP_LISTEN")
	missing := missingConfig(base, user, pass)
	if len(missing) > 0 && listen == "" {
		fatal("not configured: set the missing variables", nil, "missing", strings.Join(missing, ","))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if len(missing) > 0 {
		// HTTP mode: stay up so the app platform (e.g. ZimaOS) sees the
		// container running and lets the user edit its settings.
		slog.Warn("not configured; serving /healthz only until set", "missing", strings.Join(missing, ","))
		if err := serveUnconfigured(ctx, listen, missing); err != nil {
			fatal("server failed", err)
		}
		return
	}
	c := &client{base: base, user: user, pass: pass, http: &http.Client{Timeout: 15 * time.Second}}

	s := buildServer(c)
	transport := "stdio"
	if listen != "" {
		transport = "http"
	}
	slog.Info("starting", "version", version, "transport", transport, "url", base,
		"allow_write", os.Getenv("ZIMAOS_ALLOW_WRITE") == "1",
		"allow_raw_get", os.Getenv("ZIMAOS_ALLOW_RAW_GET") == "1",
		"allow_privileged", os.Getenv("ZIMAOS_ALLOW_PRIVILEGED") == "1")
	if listen == "" {
		if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			fatal("stdio server failed", err)
		}
		slog.Info("stopped")
		return
	}
	if err := serveHTTP(ctx, listen, s, os.Getenv("ZIMAOS_MCP_TOKEN")); err != nil {
		fatal("server failed", err)
	}
	slog.Info("stopped")
}

// fatal logs at error level and exits 1.
func fatal(msg string, err error, args ...any) {
	if err != nil {
		args = append(args, "error", err)
	}
	slog.Error(msg, args...)
	os.Exit(1)
}

// missingConfig returns the names (never values) of required env vars that are empty.
func missingConfig(base, user, pass string) []string {
	var m []string
	for _, kv := range [][2]string{{"ZIMAOS_URL", base}, {"ZIMAOS_USERNAME", user}, {"ZIMAOS_PASSWORD", pass}} {
		if kv[1] == "" {
			m = append(m, kv[0])
		}
	}
	return m
}

// badJSON explains an undecodable ZimaOS response; an empty body or one cut at
// respBodyMax would otherwise surface as a bare "unexpected end of JSON input".
func badJSON(raw []byte, err error) error {
	switch {
	case len(raw) == 0:
		return errors.New("ZimaOS returned an empty response body")
	case len(raw) >= respBodyMax:
		return fmt.Errorf("ZimaOS response exceeds %d MiB and was truncated: %w", respBodyMax>>20, err)
	}
	return fmt.Errorf("ZimaOS returned invalid JSON: %w", err)
}

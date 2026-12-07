// Command zimaos-mcp is an MCP server (stdio, or streamable HTTP via
// ZIMAOS_MCP_LISTEN) for the ZimaOS HTTP API. Read-only by default; write
// tools are opt-in. Config via env: ZIMAOS_URL, ZIMAOS_USERNAME, ZIMAOS_PASSWORD.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/andre0xFF/zimaos-mcp/internal/httpserver"
	"github.com/andre0xFF/zimaos-mcp/internal/logging"
	"github.com/andre0xFF/zimaos-mcp/internal/tools"
	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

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

func main() {
	logging.Setup(os.Stderr, os.Getenv("ZIMAOS_LOG_LEVEL"), os.Getenv("ZIMAOS_LOG_FORMAT"))
	if err := run(os.Args[1:]); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

// run reads the configuration from flags and the environment and serves MCP
// over stdio, or over HTTP when ZIMAOS_MCP_LISTEN is set, until the context
// is cancelled by SIGTERM/SIGINT.
func run(args []string) error {
	if exit, err := handleFlags(args, os.Stdout); err != nil || exit {
		return err
	}
	base := os.Getenv("ZIMAOS_URL")
	user, pass := os.Getenv("ZIMAOS_USERNAME"), os.Getenv("ZIMAOS_PASSWORD")
	listen := os.Getenv("ZIMAOS_MCP_LISTEN")
	missing := missingConfig(base, user, pass)
	if len(missing) > 0 && listen == "" {
		return errors.New("ZIMAOS_URL, ZIMAOS_USERNAME and ZIMAOS_PASSWORD must be set")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if len(missing) > 0 {
		// HTTP mode: stay up so the app platform (e.g. ZimaOS) sees the
		// container running and lets the user edit its settings.
		slog.Warn("not configured; serving /healthz only until set", "missing", strings.Join(missing, ","))
		return httpserver.ServeUnconfigured(ctx, listen, missing)
	}
	compose := composeModeFromEnv(os.Getenv("ZIMAOS_COMPOSE"))
	s := tools.NewServer(zimaos.New(base, user, pass, nil), tools.Options{
		Version:         version,
		AllowRawGet:     os.Getenv("ZIMAOS_ALLOW_RAW_GET") == "1",
		AllowLogs:       os.Getenv("ZIMAOS_ALLOW_LOGS") == "1",
		AllowWrite:      os.Getenv("ZIMAOS_ALLOW_WRITE") == "1",
		WriteTimeout:    tools.ParseWriteTimeout(os.Getenv("ZIMAOS_WRITE_TIMEOUT")),
		AllowPrivileged: os.Getenv("ZIMAOS_ALLOW_PRIVILEGED") == "1",
		Compose:         compose,
	})
	transport := "stdio"
	if listen != "" {
		transport = "http"
	}
	slog.Info("starting", "version", version, "transport", transport,
		"allow_write", os.Getenv("ZIMAOS_ALLOW_WRITE") == "1",
		"allow_logs", os.Getenv("ZIMAOS_ALLOW_LOGS") == "1",
		"allow_raw_get", os.Getenv("ZIMAOS_ALLOW_RAW_GET") == "1",
		"allow_privileged", os.Getenv("ZIMAOS_ALLOW_PRIVILEGED") == "1",
		"compose", compose.String())
	warnIfComposeFull(compose)
	if listen == "" {
		return s.Run(ctx, &mcp.StdioTransport{})
	}
	return httpserver.Serve(ctx, listen, s, os.Getenv("ZIMAOS_MCP_TOKEN"))
}

// composeModeFromEnv parses ZIMAOS_COMPOSE. An unknown value warns and maps to
// off, so a typo never exposes more than intended.
func composeModeFromEnv(v string) tools.ComposeMode {
	mode, ok := tools.ParseComposeMode(v)
	if !ok {
		slog.Warn("invalid ZIMAOS_COMPOSE; using off", "value", v)
	}
	return mode
}

func warnIfComposeFull(mode tools.ComposeMode) {
	if mode == tools.ComposeFull {
		slog.Warn("compose secrets are exposed to MCP clients (ZIMAOS_COMPOSE=full)")
	}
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

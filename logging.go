package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// setupLogging installs the default slog logger writing to w (always stderr in
// production: stdout carries the MCP stdio protocol). level is one of
// debug|info|warn|error (default info); format is "text" (default) or "json".
// Unknown values fall back to the defaults and are reported as a warning.
func setupLogging(w io.Writer, level, format string) {
	var lv slog.Level
	badLevel := false
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "info":
		lv = slog.LevelInfo
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		badLevel = true
	}
	opts := &slog.HandlerOptions{Level: lv}
	var h slog.Handler = slog.NewTextHandler(w, opts)
	badFormat := false
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text":
	case "json":
		h = slog.NewJSONHandler(w, opts)
	default:
		badFormat = true
	}
	slog.SetDefault(slog.New(h))
	if badLevel {
		slog.Warn("invalid ZIMAOS_LOG_LEVEL; using info", "value", level)
	}
	if badFormat {
		slog.Warn("invalid ZIMAOS_LOG_FORMAT; using text", "value", format)
	}
}

// loggingMiddleware logs every tools/call: tool name, duration and outcome.
// Arguments are deliberately never logged (compose YAML can contain secrets)
// and neither are results.
func loggingMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "tools/call" {
			return next(ctx, method, req)
		}
		tool := ""
		if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
			tool = p.Name
		}
		start := time.Now()
		res, err := next(ctx, method, req)
		attrs := []any{"tool", tool, "duration", time.Since(start).Round(time.Millisecond)}
		switch {
		case err != nil:
			slog.Error("tool call failed", append(attrs, "error", err)...)
		default:
			if r, ok := res.(*mcp.CallToolResult); ok && r != nil && r.IsError {
				slog.Warn("tool call returned error", attrs...)
			} else {
				slog.Info("tool call", attrs...)
			}
		}
		return res, err
	}
}

// logPath strips the query string, which may carry arbitrary caller data.
func logPath(p string) string {
	p, _, _ = strings.Cut(p, "?")
	return p
}

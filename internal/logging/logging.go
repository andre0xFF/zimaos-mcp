package logging

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Setup installs the default slog logger writing to w (always stderr in
// production: stdout carries the MCP stdio protocol). level is one of
// debug|info|warn|error (default info); format is "text" (default) or "json".
// Unknown values fall back to the defaults and are reported as a warning.
func Setup(w io.Writer, level, format string) {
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

// resourceTemplates are the URI templates of the served resources. A read is
// logged under its template, never its URI.
var resourceTemplates = []string{
	"zimaos://apps/{name}/compose",
	"zimaos://store/apps/{store_app_id}/compose",
}

// TemplateOf returns the template that uri matches, or "unknown".
func TemplateOf(uri string) string {
	parts := strings.Split(uri, "/")
	for _, t := range resourceTemplates {
		tp := strings.Split(t, "/")
		if len(tp) != len(parts) {
			continue
		}
		match := true
		for i := range tp {
			if !strings.HasPrefix(tp[i], "{") && tp[i] != parts[i] {
				match = false
				break
			}
		}
		if match {
			return t
		}
	}
	return "unknown"
}

func logResourceRead(next mcp.MethodHandler, ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
	template := "unknown"
	if p, ok := req.GetParams().(*mcp.ReadResourceParams); ok {
		template = TemplateOf(p.URI)
	}
	start := time.Now()
	res, err := next(ctx, method, req)
	attrs := []any{"resource", template, "duration", time.Since(start).Round(time.Millisecond)}
	switch {
	case err == nil:
		slog.Info("resource read", append(attrs, "outcome", "ok")...)
	case isNotFound(err):
		slog.Info("resource read", append(attrs, "outcome", "not_found")...)
	default:
		// The error text is not logged: it may quote upstream content.
		slog.Warn("resource read", append(attrs, "outcome", "error")...)
	}
	return res, err
}

func isNotFound(err error) bool {
	var re *jsonrpc.Error
	return errors.As(err, &re) && re.Code == mcp.CodeResourceNotFound
}

// Middleware logs every tools/call (tool name, duration and outcome) and every
// resources/read (template, duration and outcome). Arguments, URIs and results
// are deliberately never logged: compose YAML can contain secrets.
func Middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method == "resources/read" {
			return logResourceRead(next, ctx, method, req)
		}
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

// Path strips the query string, which may carry arbitrary caller data.
func Path(p string) string {
	p, _, _ = strings.Cut(p, "?")
	return p
}

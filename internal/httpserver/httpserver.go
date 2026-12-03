// Package httpserver serves an MCP server over streamable HTTP with a /healthz probe.
package httpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newHTTPHandler serves MCP over streamable HTTP at /mcp and an
// unauthenticated /healthz. When token is non-empty, /mcp requires
// "Authorization: Bearer <token>".
func newHTTPHandler(s *mcp.Server, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("ok\n"))
	})
	var mcpH http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	if token != "" {
		mcpH = requireBearer(token, mcpH)
	}
	mux.Handle("/mcp", mcpH)
	return mux
}

// newUnconfiguredHandler serves the placeholder used in HTTP mode when required
// env vars are missing: /healthz answers 200 so the container counts as running,
// /mcp answers 503. Both bodies name the missing vars, never their values.
func newUnconfiguredHandler(missing []string) http.Handler {
	msg := "not configured: missing " + strings.Join(missing, ", ") + "\n"
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(msg))
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, strings.TrimSuffix(msg, "\n"), http.StatusServiceUnavailable)
	})
	return mux
}

// ServeUnconfigured serves newUnconfiguredHandler on addr until ctx is cancelled.
func ServeUnconfigured(ctx context.Context, addr string, missing []string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveListener(ctx, ln, newUnconfiguredHandler(missing))
}

func requireBearer(token string, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			slog.Warn("rejected /mcp request: bad or missing bearer token", "remote", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackAddr reports whether a listen address only binds loopback.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Serve listens on addr until ctx is cancelled, then shuts down gracefully.
func Serve(ctx context.Context, addr string, s *mcp.Server, token string) error {
	if token == "" && !isLoopbackAddr(addr) {
		slog.Warn("listening without ZIMAOS_MCP_TOKEN: anyone who can reach this port can use the server; set ZIMAOS_MCP_TOKEN", "addr", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveListener(ctx, ln, newHTTPHandler(s, token))
}

func serveListener(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	slog.Info("serving MCP over HTTP", "addr", ln.Addr().String())
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		// Long-lived MCP SSE streams can outlive the grace period; drop them
		// so SIGTERM still ends in a clean exit instead of log.Fatal.
		slog.Warn("graceful shutdown incomplete; closing remaining connections", "error", err)
		srv.Close()
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

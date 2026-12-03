package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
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

func requireBearer(token string, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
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

// serveHTTP listens on addr until ctx is cancelled, then shuts down gracefully.
func serveHTTP(ctx context.Context, addr string, s *mcp.Server, token string) error {
	if token == "" && !isLoopbackAddr(addr) {
		log.Printf("WARNING: listening on %s without ZIMAOS_MCP_TOKEN: anyone who can reach this port can use the server. Set ZIMAOS_MCP_TOKEN.", addr)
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
	log.Printf("serving MCP over HTTP on %s", ln.Addr())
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
		log.Printf("graceful shutdown incomplete (%v); closing remaining connections", err)
		srv.Close()
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

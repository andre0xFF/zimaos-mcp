package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRawGetRejectsBadPaths(t *testing.T) {
	bad := []string{
		"", "v1/sys/hardware", "/v3/x", "/etc/passwd", "http://evil/v1/x", "//evil/v1/x",
		"/v1/../v2/x", "/v1/a//b", `/v1/a\b`, "/v1/a\x00b", "/v1/a\nb", "/v1/a b", "/v1/a#frag",
		"/v1/%2e%2e/x", "/v1/a%2Fb", "/v1/a%5cb", "/v1/x?u=http://h",
		"/v2/app_management/compose", "/v2/app_management/compose/", "/v2/app_management/compose?x=1",
		"/v2/app_management/compose/foo", "/v2/app_management/compose/foo/logs", "/v2/app_management/Compose/foo",
		"/v1/users/login", "/v1/users", "/v1/users/me?x=1",
		"/v1/user%73", "/v2/app_management/c%6fmpose/foo", "/v1/a%zz",
	}
	var hits int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Write([]byte(loginOK))
	}))
	defer srv.Close()
	for _, p := range bad {
		r, _, _ := rawGet(context.Background(), c, p)
		if !r.IsError {
			t.Errorf("%q accepted: %s", p, resultText(t, r))
		}
	}
	if hits != 0 {
		t.Fatalf("blocked paths reached the server %d times", hits)
	}
}

func TestRawGetGuardMessage(t *testing.T) {
	c, srv := newClient(http.NotFoundHandler())
	defer srv.Close()
	r, _, _ := rawGet(context.Background(), c, "/v2/app_management/compose/x")
	if !strings.Contains(resultText(t, r), "secrets") {
		t.Fatal(resultText(t, r))
	}
}

func rawServer(body string, status int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		if r.Header.Get("Authorization") != "tok1" || r.Method != "GET" {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(status)
		w.Write([]byte(body + r.URL.RawQuery))
	})
}

func TestRawGetAllowedReturnsBodyAsIs(t *testing.T) {
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		w.Write([]byte("{\n \"data\": {\"a\": 1},\n \"message\": \"ok\"\n}"))
	}))
	defer srv.Close()
	for _, p := range []string{"/v1/sys/hardware?x=1", "/v2/app_management/apps/foo/compose"} {
		r, _, _ := rawGet(context.Background(), c, p)
		if r.IsError || resultText(t, r) != `{"data":{"a":1},"message":"ok"}` {
			t.Errorf("%s: %v %s", p, r.IsError, resultText(t, r))
		}
	}
}

func TestRawGetNonJSONAndQuery(t *testing.T) {
	c, srv := newClient(rawServer("plain text ", 200))
	defer srv.Close()
	r, _, _ := rawGet(context.Background(), c, "/v1/x?a=b")
	if r.IsError || resultText(t, r) != "plain text a=b" {
		t.Fatal(resultText(t, r))
	}
}

func TestRawGetTruncates(t *testing.T) {
	c, srv := newClient(rawServer(strings.Repeat("x", 70000), 200))
	defer srv.Close()
	r, _, _ := rawGet(context.Background(), c, "/v1/x")
	out := resultText(t, r)
	if !strings.HasSuffix(out, "[truncated 4464 bytes]") || len(out) > rawGetMax+40 {
		t.Fatalf("len=%d tail=%q", len(out), out[len(out)-30:])
	}
}

func TestRawGetHTTPErrorIncludesMessage(t *testing.T) {
	c, srv := newClient(rawServer(`{"message":"no such thing"}`, 404))
	defer srv.Close()
	r, _, _ := rawGet(context.Background(), c, "/v1/x")
	if !r.IsError || !strings.Contains(resultText(t, r), "no such thing") {
		t.Fatal(resultText(t, r))
	}
}

func TestRawGetRegistration(t *testing.T) {
	for flag, want := range map[string]bool{"": false, "1": true} {
		t.Setenv("ZIMAOS_ALLOW_RAW_GET", flag)
		t.Setenv("ZIMAOS_ALLOW_WRITE", "")
		c, srv := newClient(http.NotFoundHandler())
		ct, st := mcp.NewInMemoryTransports()
		ctx := context.Background()
		s := buildServer(c)
		if _, err := s.Connect(ctx, st, nil); err != nil {
			t.Fatal(err)
		}
		sess, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for tl := range sess.Tools(ctx, nil) {
			if tl.Name == "zimaos_api_get" {
				got = true
			}
		}
		if got != want {
			t.Errorf("flag %q: registered=%v want %v", flag, got, want)
		}
		sess.Close()
		srv.Close()
	}
}

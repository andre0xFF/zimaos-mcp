package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerRT struct{ tok string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func testHTTP(t *testing.T, token string) *httptest.Server {
	t.Helper()
	c := &client{base: "http://unused", user: "u", pass: "p", http: http.DefaultClient}
	srv := httptest.NewServer(newHTTPHandler(buildServer(c), token))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPListTools(t *testing.T) {
	srv := testHTTP(t, "s3cret")
	cl := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	sess, err := cl.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{"s3cret"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	res, err := sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tl := range res.Tools {
		if tl.Name == "zimaos_apps" {
			found = true
		}
	}
	if !found {
		t.Fatalf("zimaos_apps missing in %d tools", len(res.Tools))
	}
}

func TestHTTPAuthRejected(t *testing.T) {
	srv := testHTTP(t, "s3cret")
	for name, hdr := range map[string]string{"none": "", "wrong": "Bearer nope", "no prefix": "s3cret", "empty": "Bearer "} {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(`{}`))
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Errorf("%s: status %d, want 401", name, resp.StatusCode)
		}
	}
}

func TestHTTPNoTokenConfiguredAllows(t *testing.T) {
	srv := testHTTP(t, "")
	resp, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == 401 {
		t.Fatal("got 401 with no token configured")
	}
}

func TestHealthzNoAuth(t *testing.T) {
	srv := testHTTP(t, "s3cret")
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || strings.TrimSpace(string(b)) != "ok" {
		t.Fatalf("%d %q", resp.StatusCode, b)
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	for a, want := range map[string]bool{"127.0.0.1:8080": true, "[::1]:8080": true, "localhost:1": true,
		":8080": false, "0.0.0.0:8080": false, "192.168.1.2:80": false, "bad": false} {
		if got := isLoopbackAddr(a); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
}

func TestGracefulShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveListener(ctx, ln, http.NewServeMux()) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

func TestUnconfiguredHandler(t *testing.T) {
	missing := missingConfig("", "u", "")
	srv := httptest.NewServer(newUnconfiguredHandler(missing))
	defer srv.Close()
	want := "not configured: missing ZIMAOS_URL, ZIMAOS_PASSWORD"

	res, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != want {
		t.Fatalf("/healthz: %d %q", res.StatusCode, body)
	}
	for _, m := range []string{"GET", "POST"} {
		req, _ := http.NewRequest(m, srv.URL+"/mcp", strings.NewReader(`{}`))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(string(body)) != want {
			t.Fatalf("%s /mcp: %d %q", m, res.StatusCode, body)
		}
	}
}

func TestMissingConfig(t *testing.T) {
	if m := missingConfig("x", "u", "p"); len(m) != 0 {
		t.Fatalf("got %v", m)
	}
	if m := strings.Join(missingConfig("", "", ""), ","); m != "ZIMAOS_URL,ZIMAOS_USERNAME,ZIMAOS_PASSWORD" {
		t.Fatalf("got %s", m)
	}
}

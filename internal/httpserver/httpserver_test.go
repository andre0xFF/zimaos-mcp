package httpserver

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andre0xFF/zimaos-mcp/internal/tools"
	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"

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
	c := zimaos.New("http://unused", "u", "p", nil)
	srv := httptest.NewServer(newHTTPHandler(tools.NewServer(c, tools.Options{}), token))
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
	for name, hdr := range map[string]string{
		"none": "", "wrong": "Bearer nope", "no prefix": "s3cret", "empty": "Bearer ",
		"lowercase scheme": "bearer s3cret", "wrong scheme": "Basic s3cret", "extra space": "Bearer  s3cret",
	} {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(`{}`))
		if hdr != "" {
			req.Header.Set("Authorization", hdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 401 {
			t.Errorf("%s: status %d, want 401", name, resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Errorf("%s: read body: %v", name, err)
		}
		if strings.Contains(string(body), "s3cret") {
			t.Errorf("%s: response leaked configured token: %q", name, body)
		}
		resp.Body.Close()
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
	if strings.Contains(string(b), "s3cret") {
		t.Fatalf("/healthz leaked the configured token: %q", b)
	}
}

func TestHTTPConcurrentClients(t *testing.T) {
	srv := testHTTP(t, "s3cret")
	const clients = 12
	var wg sync.WaitGroup
	errs := make(chan error, clients)
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cl := mcp.NewClient(&mcp.Implementation{Name: "concurrent-test", Version: "1"}, nil)
			sess, err := cl.Connect(context.Background(), &mcp.StreamableClientTransport{
				Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{"s3cret"}},
			}, nil)
			if err != nil {
				errs <- err
				return
			}
			defer sess.Close()
			for range 2 {
				if _, err := sess.ListTools(context.Background(), nil); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestHTTPRejectsWrongContentTypeAndLargeMalformedBody(t *testing.T) {
	srv := testHTTP(t, "")
	tests := []struct {
		name        string
		contentType string
		body        string
	}{
		{name: "wrong content type", contentType: "text/plain", body: `{}`},
		{name: "large malformed body", contentType: "application/json", body: strings.Repeat("x", 1<<20)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", tt.contentType)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode < 400 || resp.StatusCode >= 500 {
				t.Fatalf("status %d, want a client error", resp.StatusCode)
			}
		})
	}
	t.Run("body over SDK limit", func(t *testing.T) {
		// The go-sdk caps request bodies at mcp.DefaultMaxRequestBodyBytes;
		// pin that so an SDK change cannot silently remove the OOM guard.
		body := strings.Repeat(" ", int(mcp.DefaultMaxRequestBodyBytes)+1)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status %d, want 413", resp.StatusCode)
		}
	})
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server stopped responding after invalid request: status %d", resp.StatusCode)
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
	missing := []string{"ZIMAOS_URL", "ZIMAOS_PASSWORD"}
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

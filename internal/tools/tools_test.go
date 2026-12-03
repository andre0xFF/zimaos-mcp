package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const loginOK = `{"data":{"token":{"access_token":"tok1"}}}`

func newClient(h http.Handler) (*zimaos.Client, *httptest.Server) {
	srv := httptest.NewServer(h)
	return zimaos.New(srv.URL, "u", "p", srv.Client()), srv
}

func resultText(t *testing.T, r *mcp.CallToolResult) string {
	t.Helper()
	return r.Content[0].(*mcp.TextContent).Text
}

func TestDataUnwrap(t *testing.T) {
	r, _, _ := data([]byte(`{"data":{"a":1},"message":"x"}`), nil)
	var m map[string]any
	if err := json.Unmarshal([]byte(resultText(t, r)), &m); err != nil || m["a"] != float64(1) || len(m) != 1 {
		t.Fatalf("got %s", resultText(t, r))
	}
	r, _, _ = data([]byte(`not json`), nil)
	if !r.IsError {
		t.Fatal("expected error result")
	}
}

func TestKeep(t *testing.T) {
	in := []any{map[string]any{"a": 1, "b": 2, "c": 3}, map[string]any{"b": 5}}
	out := keep("a", "b")(in).([]any)
	if len(out) != 2 {
		t.Fatal(out)
	}
	if m := out[0].(map[string]any); len(m) != 2 || m["a"] != 1 || m["b"] != 2 {
		t.Fatal(m)
	}
	if m := out[1].(map[string]any); len(m) != 1 || m["b"] != 5 {
		t.Fatal(m)
	}
	if got := keep("a")("str"); got != "str" {
		t.Fatal(got)
	}
}

func versionServer(answers map[string]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		if body, ok := answers[r.URL.Path]; ok {
			w.Write([]byte(body))
			return
		}
		w.WriteHeader(404)
	})
}

func TestVersionFirstAnswering(t *testing.T) {
	c, srv := newClient(versionServer(map[string]string{"/v1/sys/version": `{"data":{"version":"1.5"}}`}))
	defer srv.Close()
	r, _, _ := probeVersion(context.Background(), c)
	if r.IsError || !strings.Contains(resultText(t, r), "1.5") {
		t.Fatalf("got %s", resultText(t, r))
	}
}

func TestVersionNotExposed(t *testing.T) {
	c, srv := newClient(versionServer(nil))
	defer srv.Close()
	r, _, _ := probeVersion(context.Background(), c)
	if r.IsError || !strings.Contains(resultText(t, r), "not exposed by this ZimaOS") {
		t.Fatalf("got %s", resultText(t, r))
	}
}

func TestVersionHardError(t *testing.T) {
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		w.WriteHeader(500)
	}))
	defer srv.Close()
	r, _, _ := probeVersion(context.Background(), c)
	if !r.IsError {
		t.Fatal("expected error")
	}
}

func TestDataCompact(t *testing.T) {
	r, _, _ := data([]byte(`{"data":{"a":[1,2],"b":"x"}}`), nil)
	got := resultText(t, r)
	if strings.ContainsAny(got, "\n ") || !json.Valid([]byte(got)) {
		t.Fatalf("not compact valid JSON: %q", got)
	}
}

func TestDataMissing(t *testing.T) {
	for _, in := range []string{`{}`, `{"message":"x"}`} {
		r, _, _ := data([]byte(in), nil)
		if !r.IsError {
			t.Fatalf("%s: expected IsError", in)
		}
	}
	if r, _, _ := data([]byte(`{"data":null}`), nil); r.IsError {
		t.Fatal("explicit null data is not an error")
	}
}

func TestVersionPlainText(t *testing.T) {
	c, srv := newClient(versionServer(map[string]string{"/v1/sys/version/current": "v0.4.8\n"}))
	defer srv.Close()
	r, _, _ := probeVersion(context.Background(), c)
	if r.IsError || resultText(t, r) != "v0.4.8" {
		t.Fatalf("got %q", resultText(t, r))
	}
}

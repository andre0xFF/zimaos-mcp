package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const loginOK = `{"data":{"token":{"access_token":"tok1"}}}`

func newClient(h http.Handler) (*client, *httptest.Server) {
	srv := httptest.NewServer(h)
	return &client{base: srv.URL, user: "u", pass: "p", http: srv.Client()}, srv
}

func TestLoginSuccessAndTokenReuse(t *testing.T) {
	var logins, gets int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			atomic.AddInt32(&logins, 1)
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			if b["username"] != "u" || b["password"] != "p" {
				t.Errorf("bad login body %v", b)
			}
			w.Write([]byte(loginOK))
			return
		}
		atomic.AddInt32(&gets, 1)
		if r.Header.Get("Authorization") != "tok1" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		w.Write([]byte(`{"data":1}`))
	}))
	defer srv.Close()
	for i := 0; i < 3; i++ {
		if _, err := c.get(context.Background(), "/x"); err != nil {
			t.Fatal(err)
		}
	}
	if logins != 1 || gets != 3 {
		t.Fatalf("logins=%d gets=%d", logins, gets)
	}
}

func TestLoginFailure(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"http error": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) },
		"no token":   func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"data":{}}`)) },
		"bad json":   func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`nope`)) },
	} {
		t.Run(name, func(t *testing.T) {
			c, srv := newClient(h)
			defer srv.Close()
			_, err := c.get(context.Background(), "/x")
			if err == nil || !strings.Contains(err.Error(), "login") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestReloginOnce401(t *testing.T) {
	var logins int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			n := atomic.AddInt32(&logins, 1)
			w.Write([]byte(`{"data":{"token":{"access_token":"tok` + string(rune('0'+n)) + `"}}}`))
			return
		}
		if r.Header.Get("Authorization") != "tok2" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"data":"ok"}`))
	}))
	defer srv.Close()
	raw, err := c.get(context.Background(), "/x")
	if err != nil || !strings.Contains(string(raw), "ok") {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
	if logins != 2 {
		t.Fatalf("logins=%d", logins)
	}
}

func TestSecond401(t *testing.T) {
	var logins int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			atomic.AddInt32(&logins, 1)
			w.Write([]byte(loginOK))
			return
		}
		w.WriteHeader(401)
	}))
	defer srv.Close()
	_, err := c.get(context.Background(), "/x")
	if err == nil || !strings.Contains(err.Error(), "unauthorized after re-login") {
		t.Fatalf("err = %v", err)
	}
	if logins != 2 {
		t.Fatalf("logins=%d", logins)
	}
}

func TestNon200(t *testing.T) {
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		w.WriteHeader(500)
	}))
	defer srv.Close()
	_, err := c.get(context.Background(), "/x")
	if err == nil || err.Error() != "GET /x: HTTP 500" {
		t.Fatalf("err = %v", err)
	}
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

func TestHandleFlagsVersion(t *testing.T) {
	var b strings.Builder
	exit, err := handleFlags([]string{"-version"}, &b)
	if !exit || err != nil || b.String() != version+"\n" {
		t.Fatalf("exit=%v err=%v out=%q", exit, err, b.String())
	}
	if exit, _ := handleFlags(nil, &b); exit {
		t.Fatal("no flags should not exit")
	}
	if _, err := handleFlags([]string{"-bogus"}, &b); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestBuildInjectsVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "zimaos-mcp")
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version=1.2.3-test", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "-version").Output() // no ZIMAOS_* env needed
	if err != nil || strings.TrimSpace(string(out)) != "1.2.3-test" {
		t.Fatalf("err=%v out=%q", err, out)
	}
}

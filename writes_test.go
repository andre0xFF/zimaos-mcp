package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newWriter(h http.Handler, timeout time.Duration) (*writer, func()) {
	c, srv := newClient(h)
	return &writer{c: c, timeout: timeout, pollEvery: time.Millisecond}, srv.Close
}

func authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		next(w, r)
	}
}

func TestInstallComposeHappyPath(t *testing.T) {
	var polls int32
	var posted string
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v2/app_management/compose":
			b, _ := io.ReadAll(r.Body)
			posted = string(b)
			rw.Write([]byte(`{"data":"ok"}`))
		case r.URL.Path == appgridPath:
			st := "installing"
			if atomic.AddInt32(&polls, 1) >= 3 {
				st = "running"
			}
			rw.Write([]byte(`{"data":[{"name":"other","status":"stopped"},{"name":"my-app","status":"` + st + `"}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}), 5*time.Second)
	defer closeFn()
	y := "name: my-app\nservices:\n  a:\n    image: x\n"
	res, _, _ := w.install(context.Background(), []byte(y))
	if res.IsError || !strings.Contains(resultText(t, res), "running") {
		t.Fatalf("res = %v", resultText(t, res))
	}
	if posted != y {
		t.Fatalf("posted %q", posted)
	}
}

func TestInstallTimeout(t *testing.T) {
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			rw.Write([]byte(`{}`))
			return
		}
		rw.Write([]byte(`{"data":[{"name":"my-app","status":"installing"}]}`))
	}), 30*time.Millisecond)
	defer closeFn()
	res, _, _ := w.install(context.Background(), []byte("name: my-app\n"))
	if !res.IsError || !strings.Contains(resultText(t, res), `last status "installing"`) {
		t.Fatalf("res = %v %v", res.IsError, resultText(t, res))
	}
}

func TestInstallRejectsBadYAMLName(t *testing.T) {
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		t.Errorf("no request expected, got %s", r.URL)
	}), time.Second)
	defer closeFn()
	for _, y := range []string{"services: {}\n", "name: ../x\n", "name: Foo\n", ": : :"} {
		res, _, _ := w.install(context.Background(), []byte(y))
		if !res.IsError {
			t.Errorf("yaml %q accepted", y)
		}
	}
}

func TestInstallStoreKeepsNetworks(t *testing.T) {
	var posted string
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/app_management/apps/store1/compose":
			if got := r.Header.Get("Accept"); got != "application/yaml" {
				t.Errorf("Accept %q", got)
			}
			rw.Write([]byte("name: shop\nservices:\n  a:\n    image: x\n    networks: [foo]\nnetworks:\n  foo:\n    external: true\n"))
		case r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			posted = string(b)
			rw.Write([]byte(`{}`))
		case r.URL.Path == appgridPath:
			rw.Write([]byte(`{"data":[{"name":"shop","status":"running"}]}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}), time.Second)
	defer closeFn()
	res, _, _ := w.installStore(context.Background(), "store1")
	if res.IsError {
		t.Fatal(resultText(t, res))
	}
	if !strings.Contains(posted, "shop") || strings.Count(posted, "foo") != 3 || strings.Contains(posted, "external: true") || !strings.Contains(posted, "name: foo") {
		t.Fatalf("posted %q", posted)
	}
}

func TestInstallStoreJSONEnvelopeFallback(t *testing.T) {
	var posted string
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/app_management/apps/store1/compose":
			rw.Write([]byte(`{"data":{"compose":{"name":"shop","services":{"a":{"image":"x"}}}}}`))
		case r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			posted = string(b)
			rw.Write([]byte(`{}`))
		default:
			rw.Write([]byte(`{"data":[{"name":"shop","status":"running"}]}`))
		}
	}), time.Second)
	defer closeFn()
	res, _, _ := w.installStore(context.Background(), "store1")
	if res.IsError || !strings.Contains(posted, "name: shop") {
		t.Fatalf("posted %q", posted)
	}
}

func TestNormalizeNetworks(t *testing.T) {
	cases := map[string]struct{ in, want, notWant string }{
		"false removed":      {"networks:\n  a:\n    external: false\n    driver: bridge\n", "driver: bridge", "external"},
		"true no name":       {"networks:\n  a:\n    external: true\n", "name: a", "external: true"},
		"true with name":     {"networks:\n  a:\n    name: real\n    external: true\n", "name: real", "external: true"},
		"object unchanged":   {"networks:\n  a:\n    external:\n      name: keep\n", "name: keep", "external: true"},
		"service refs":       {"services:\n  s:\n    networks:\n      - a\n      - b\n  t:\n    networks:\n      a:\n        aliases: [x]\nnetworks:\n  a: {}\n  b: {}\n", "- a", ""},
		"no networks":        {"name: x\nservices:\n  s:\n    image: i\n", "image: i", "networks"},
		"empty network body": {"networks:\n  a:\n", "networks:", "external"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := normalizeNetworks([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), c.want) || (c.notWant != "" && strings.Contains(string(out), c.notWant)) {
				t.Fatalf("got %s", out)
			}
		})
	}
	if _, err := normalizeNetworks([]byte("")); err == nil {
		t.Error("empty compose accepted")
	}
}

func TestNormalizeNetworksPetio(t *testing.T) {
	in := "name: petio\nservices:\n  petio:\n    image: p\n    networks: [default, petio-network]\n  mongo:\n    image: m\n    networks: [default, petio-network]\nnetworks:\n  default:\n    external: false\n  petio-network:\n    name: petio-network\n    external: false\n"
	out, err := normalizeNetworks([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Count(s, "petio-network") != 4 || strings.Contains(s, "external") {
		t.Fatalf("got %s", s)
	}
}

func TestRemoveHappyPathAndFlag(t *testing.T) {
	var polls int32
	var query string
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			if r.URL.Path != "/v2/app_management/compose/my-app" {
				t.Errorf("path %s", r.URL.Path)
			}
			query = r.URL.RawQuery
			rw.Write([]byte(`{}`))
			return
		}
		if atomic.AddInt32(&polls, 1) < 2 {
			rw.Write([]byte(`{"data":[{"name":"my-app","status":"running"}]}`))
			return
		}
		rw.Write([]byte(`{"data":[]}`))
	}), 5*time.Second)
	defer closeFn()
	res, _, _ := w.remove(context.Background(), "my-app", true)
	if res.IsError || query != "delete_config_folder=true" {
		t.Fatalf("%v %q", resultText(t, res), query)
	}
	polls = 0
	w.remove(context.Background(), "my-app", false)
	if query != "delete_config_folder=false" {
		t.Fatalf("query %q", query)
	}
}

func TestRemoveNameValidationAndTimeout(t *testing.T) {
	var reqs int32
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&reqs, 1)
		rw.Write([]byte(`{"data":[{"name":"app","status":"running"}]}`))
	}), 20*time.Millisecond)
	defer closeFn()
	for _, n := range []string{"", "../etc", "a/b", "A", "-x", "a?b=1", "a b"} {
		if res, _, _ := w.remove(context.Background(), n, false); !res.IsError {
			t.Errorf("name %q accepted", n)
		}
	}
	if reqs != 0 {
		t.Fatalf("%d requests for invalid names", reqs)
	}
	if res, _, _ := w.remove(context.Background(), "app", false); !res.IsError {
		t.Fatal("expected timeout error")
	}
}

func toolNames(t *testing.T, register func(*mcp.Server)) map[string]*mcp.Tool {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	register(s)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	out := map[string]*mcp.Tool{}
	for tl, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		out[tl.Name] = tl
	}
	return out
}

func TestWriteToolsRegistration(t *testing.T) {
	c, srv := newClient(http.NotFoundHandler())
	defer srv.Close()
	if got := toolNames(t, func(s *mcp.Server) { addVersion(s, c) }); got["zimaos_app_remove"] != nil || got["zimaos_app_install_compose"] != nil {
		t.Fatal("write tools registered without opt-in")
	}
	got := toolNames(t, func(s *mcp.Server) { addWrites(s, c, time.Second) })
	for _, n := range []string{"zimaos_app_install_compose", "zimaos_app_install_store", "zimaos_app_remove"} {
		if got[n] == nil {
			t.Errorf("%s missing", n)
		}
	}
	if d := got["zimaos_app_remove"].Annotations.DestructiveHint; d == nil || !*d {
		t.Error("remove must be destructive")
	}
}

func TestStoreComposeUnwrapsComposeKey(t *testing.T) {
	raw := []byte(`{"data":{"compose":{"name":"memos","services":{"m":{"image":"x"}}},"x-casaos":{}}}`)
	y, err := storeCompose(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(y), "name: memos") || strings.Contains(string(y), "x-casaos") {
		t.Fatalf("unexpected: %s", y)
	}
}

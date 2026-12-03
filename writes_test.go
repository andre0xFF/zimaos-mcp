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
			n := atomic.AddInt32(&polls, 1)
			if n == 1 {
				rw.Write([]byte(`{"data":[{"name":"other","status":"stopped"}]}`))
				return
			}
			st := "installing"
			if n >= 3 {
				st = "running"
			}
			rw.Write([]byte(`{"data":[{"name":"other","status":"stopped"},{"name":"my-app","status":"` + st + `"}]}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}), 5*time.Second)
	defer closeFn()
	y := "name: my-app\nservices:\n  a:\n    image: x\n"
	res, _, _ := w.install(context.Background(), []byte(y), nil)
	if res.IsError || !strings.Contains(resultText(t, res), "running") {
		t.Fatalf("res = %v", resultText(t, res))
	}
	if posted != y {
		t.Fatalf("posted %q", posted)
	}
}

func TestInstallTimeout(t *testing.T) {
	var posted int32
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			atomic.StoreInt32(&posted, 1)
			rw.Write([]byte(`{}`))
			return
		}
		if atomic.LoadInt32(&posted) == 0 {
			rw.Write([]byte(`{"data":[]}`))
			return
		}
		rw.Write([]byte(`{"data":[{"name":"my-app","status":"installing"}]}`))
	}), 30*time.Millisecond)
	defer closeFn()
	res, _, _ := w.install(context.Background(), []byte("name: my-app\n"), nil)
	if res.IsError || !strings.Contains(resultText(t, res), "still in progress") || !strings.Contains(resultText(t, res), `last status "installing"`) {
		t.Fatalf("res = %v %v", res.IsError, resultText(t, res))
	}
}

func TestInstallRejectsExistingName(t *testing.T) {
	var posts int32
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			atomic.AddInt32(&posts, 1)
		}
		rw.Write([]byte(`{"data":[{"name":"my-app","status":"running"}]}`))
	}), time.Second)
	defer closeFn()
	res, _, _ := w.install(context.Background(), []byte("name: my-app\n"), nil)
	if !res.IsError || posts != 0 || !strings.Contains(resultText(t, res), `already installed (status running)`) {
		t.Fatalf("res = %v %v posts=%d", res.IsError, resultText(t, res), posts)
	}
}

func TestWriteTimeoutParsing(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"": 120 * time.Second, "5m": 5 * time.Minute, "300s": 300 * time.Second,
		"abc": 120 * time.Second, "0": 120 * time.Second, "-5s": 120 * time.Second,
	} {
		if got := writeTimeout(in); got != want {
			t.Errorf("writeTimeout(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestProgressNotifications(t *testing.T) {
	var polls int32
	c, srv := newClient(authed(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			rw.Write([]byte(`{}`))
			return
		}
		if atomic.AddInt32(&polls, 1) < 3 {
			rw.Write([]byte(`{"data":[]}`))
			return
		}
		rw.Write([]byte(`{"data":[{"name":"my-app","status":"running"}]}`))
	}))
	defer srv.Close()
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	addWritesPoll(s, c, 5*time.Second, time.Millisecond)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	var got int32
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(context.Context, *mcp.ProgressNotificationClientRequest) { atomic.AddInt32(&got, 1) },
	}).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	params := &mcp.CallToolParams{Name: "zimaos_app_install_compose", Arguments: map[string]any{"yaml": "name: my-app\n"}}
	params.SetProgressToken("tok")
	res, err := cs.CallTool(ctx, params)
	if err != nil || res.IsError {
		t.Fatalf("%v %v", err, res)
	}
	deadline := time.Now().Add(2 * time.Second)
	for atomic.LoadInt32(&got) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&got) == 0 {
		t.Fatal("no progress notification received")
	}
}

func TestInstallRejectsBadYAMLName(t *testing.T) {
	w, closeFn := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		t.Errorf("no request expected, got %s", r.URL)
	}), time.Second)
	defer closeFn()
	for _, y := range []string{"services: {}\n", "name: ../x\n", "name: Foo\n", ": : :"} {
		res, _, _ := w.install(context.Background(), []byte(y), nil)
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
		case r.URL.Path == appgridPath && posted == "":
			rw.Write([]byte(`{"data":[]}`))
		case r.URL.Path == appgridPath:
			rw.Write([]byte(`{"data":[{"name":"shop","status":"running"}]}`))
		default:
			t.Errorf("unexpected %s", r.URL)
		}
	}), time.Second)
	defer closeFn()
	res, _, _ := w.installStore(context.Background(), "store1", nil)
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
		case posted == "":
			rw.Write([]byte(`{"data":[]}`))
		default:
			rw.Write([]byte(`{"data":[{"name":"shop","status":"running"}]}`))
		}
	}), time.Second)
	defer closeFn()
	res, _, _ := w.installStore(context.Background(), "store1", nil)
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
	res, _, _ := w.remove(context.Background(), "my-app", true, nil)
	if res.IsError || query != "delete_config_folder=true" {
		t.Fatalf("%v %q", resultText(t, res), query)
	}
	polls = 0
	w.remove(context.Background(), "my-app", false, nil)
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
		if res, _, _ := w.remove(context.Background(), n, false, nil); !res.IsError {
			t.Errorf("name %q accepted", n)
		}
	}
	if reqs != 0 {
		t.Fatalf("%d requests for invalid names", reqs)
	}
	if res, _, _ := w.remove(context.Background(), "app", false, nil); res.IsError || !strings.Contains(resultText(t, res), "still in progress") {
		t.Fatalf("expected in-progress result, got %v", resultText(t, res))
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
	for _, n := range []string{"zimaos_app_install_compose", "zimaos_app_install_store", "zimaos_app_remove", "zimaos_app_control"} {
		if got[n] == nil {
			t.Errorf("%s missing", n)
		}
	}
	if d := got["zimaos_app_remove"].Annotations.DestructiveHint; d == nil || !*d {
		t.Error("remove must be destructive")
	}
	if a := got["zimaos_app_control"].Annotations; a.DestructiveHint == nil || *a.DestructiveHint || !a.IdempotentHint {
		t.Error("control must be non-destructive and idempotent")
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

func controlServer(t *testing.T, statuses []string, puts *[]string, reqs *int32) http.HandlerFunc {
	var polls int32
	return authed(func(rw http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(reqs, 1)
		if r.Method == "PUT" {
			b, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/v2/app_management/compose/my-app/status" || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("bad PUT %s %s", r.URL.Path, r.Header.Get("Content-Type"))
			}
			*puts = append(*puts, string(b))
			rw.Write([]byte(`{}`))
			return
		}
		i := int(atomic.AddInt32(&polls, 1)) - 1
		if i >= len(statuses) {
			i = len(statuses) - 1
		}
		if statuses[i] == "-" {
			rw.Write([]byte(`{"data":[]}`))
			return
		}
		rw.Write([]byte(`{"data":[{"name":"my-app","status":"` + statuses[i] + `"}]}`))
	})
}

func TestControlSendsJSONStringBody(t *testing.T) {
	for action, seq := range map[string][]string{
		"start":   {"exited", "exited", "running"},
		"restart": {"running", "restarting", "running"},
		"stop":    {"running", "running", "exited"},
	} {
		var puts []string
		var reqs int32
		w, closeFn := newWriter(controlServer(t, seq, &puts, &reqs), 5*time.Second)
		res, _, _ := w.control(context.Background(), "my-app", action, nil)
		closeFn()
		if res.IsError || len(puts) != 1 || puts[0] != `"`+action+`"` {
			t.Fatalf("%s: %v %v", action, resultText(t, res), puts)
		}
	}
}

func TestControlStopWaitsForNotRunning(t *testing.T) {
	var puts []string
	var reqs int32
	w, closeFn := newWriter(controlServer(t, []string{"running", "running", "exited"}, &puts, &reqs), 5*time.Second)
	defer closeFn()
	res, _, _ := w.control(context.Background(), "my-app", "stop", nil)
	if !strings.Contains(resultText(t, res), "exited") {
		t.Fatalf("got %s", resultText(t, res))
	}
}

func TestControlRejectsBeforeHTTP(t *testing.T) {
	var puts []string
	var reqs int32
	w, closeFn := newWriter(controlServer(t, []string{"running"}, &puts, &reqs), time.Second)
	defer closeFn()
	for _, c := range [][2]string{{"my-app", "pause"}, {"my-app", ""}, {"../x", "start"}} {
		if res, _, _ := w.control(context.Background(), c[0], c[1], nil); !res.IsError {
			t.Errorf("%v accepted", c)
		}
	}
	if reqs != 0 {
		t.Fatalf("%d requests", reqs)
	}
}

func TestControlMissingAppNoPut(t *testing.T) {
	var puts []string
	var reqs int32
	w, closeFn := newWriter(controlServer(t, []string{"-"}, &puts, &reqs), time.Second)
	defer closeFn()
	if res, _, _ := w.control(context.Background(), "my-app", "start", nil); !res.IsError || len(puts) != 0 {
		t.Fatalf("expected error without PUT, puts=%v", puts)
	}
}

func TestControlTimeoutInProgress(t *testing.T) {
	var puts []string
	var reqs int32
	w, closeFn := newWriter(controlServer(t, []string{"exited"}, &puts, &reqs), 20*time.Millisecond)
	defer closeFn()
	res, _, _ := w.control(context.Background(), "my-app", "start", nil)
	if res.IsError || !strings.Contains(resultText(t, res), "still in progress") {
		t.Fatalf("got %v", resultText(t, res))
	}
}

func appgridWriter(body string) (*writer, func()) {
	return newWriter(authed(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			rw.Write([]byte(`{}`))
			return
		}
		rw.Write([]byte(body))
	}), 100*time.Millisecond)
}

func TestAppgridDriftFailsLoudly(t *testing.T) {
	w, closeFn := appgridWriter(`{"data":[{"name":"my-app","state":"running"}]}`)
	defer closeFn()
	for name, fn := range map[string]func() (*mcp.CallToolResult, any, error){
		"remove": func() (*mcp.CallToolResult, any, error) { return w.remove(context.Background(), "my-app", false, nil) },
		"control": func() (*mcp.CallToolResult, any, error) {
			return w.control(context.Background(), "my-app", "stop", nil)
		},
	} {
		res, _, _ := fn()
		msg := resultText(t, res)
		if !res.IsError || !strings.Contains(msg, "unexpected appgrid shape") || !strings.Contains(msg, "name, state") {
			t.Fatalf("%s: %v %q", name, res.IsError, msg)
		}
		if strings.Contains(msg, "running") || strings.Contains(msg, "removed") {
			t.Fatalf("%s leaked value or claimed removal: %q", name, msg)
		}
	}
}

func TestAppStatusShapeErrors(t *testing.T) {
	for name, body := range map[string]string{
		"item without name": `{"data":[{"title":"x","status":"running"}]}`,
		"data missing":      `{"apps":[]}`,
		"data not array":    `{"data":{"list":[]}}`,
	} {
		w, closeFn := appgridWriter(body)
		_, err := w.appStatus(context.Background(), "my-app")
		closeFn()
		if err == nil || !strings.Contains(err.Error(), "unexpected appgrid shape") {
			t.Fatalf("%s: err=%v", name, err)
		}
	}
}

func TestAppStatusAbsentIsNotError(t *testing.T) {
	w, closeFn := appgridWriter(`{"data":[{"name":"other","status":"running"}]}`)
	defer closeFn()
	st, err := w.appStatus(context.Background(), "my-app")
	if err != nil || st != "" {
		t.Fatalf("st=%q err=%v", st, err)
	}
}

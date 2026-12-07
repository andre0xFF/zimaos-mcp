package tools

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/andre0xFF/zimaos-mcp/internal/logging"
)

const liveCompose = "services:\n  web:\n    image: x/web:1\n    environment:\n      DB_PASSWORD: hunter2-live\n"

type composeFake struct {
	requests atomic.Int32
	accept   atomic.Value
	paths    []string
	body     map[string]string
}

func (f *composeFake) handler() http.Handler {
	return authed(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		f.accept.Store(r.Header.Get("Accept"))
		f.paths = append(f.paths, r.URL.EscapedPath())
		if b, ok := f.body[r.URL.EscapedPath()]; ok {
			w.Write([]byte(b))
			return
		}
		http.NotFound(w, r)
	})
}

func composeSession(t *testing.T, mode ComposeMode, f *composeFake) *mcp.ClientSession {
	t.Helper()
	c, srv := newClient(f.handler())
	t.Cleanup(srv.Close)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := NewServer(c, Options{Compose: mode}).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func templateURIs(t *testing.T, s *mcp.ClientSession) []string {
	t.Helper()
	var out []string
	for rt, err := range s.ResourceTemplates(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, rt.URITemplate)
	}
	return out
}

func read(s *mcp.ClientSession, uri string) (string, error) {
	r, err := s.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", err
	}
	return r.Contents[0].Text, nil
}

func TestComposeTemplatesByMode(t *testing.T) {
	for mode, wantInstalled := range map[ComposeMode]bool{ComposeOff: false, ComposeRedacted: true, ComposeFull: true} {
		f := &composeFake{}
		s := composeSession(t, mode, f)
		uris := templateURIs(t, s)
		has := func(u string) bool {
			for _, x := range uris {
				if x == u {
					return true
				}
			}
			return false
		}
		if !has(StoreComposeTemplate) {
			t.Errorf("%v: store template missing: %v", mode, uris)
		}
		if has(InstalledComposeTemplate) != wantInstalled {
			t.Errorf("%v: installed template listed=%v want %v", mode, has(InstalledComposeTemplate), wantInstalled)
		}
		if !wantInstalled {
			if _, err := read(s, "zimaos://apps/web/compose"); err == nil {
				t.Errorf("%v: read must fail", mode)
			}
			if f.requests.Load() != 0 {
				t.Errorf("%v: upstream was called", mode)
			}
		}
	}
}

func TestParseComposeMode(t *testing.T) {
	for in, want := range map[string]struct {
		m  ComposeMode
		ok bool
	}{
		"": {ComposeOff, true}, "off": {ComposeOff, true}, " OFF ": {ComposeOff, true},
		"Redacted": {ComposeRedacted, true}, "full": {ComposeFull, true},
		"yes": {ComposeOff, false}, "1": {ComposeOff, false},
	} {
		if m, ok := ParseComposeMode(in); m != want.m || ok != want.ok {
			t.Errorf("%q: got %v,%v", in, m, ok)
		}
	}
}

func TestStoreComposeReturnsUpstreamVerbatim(t *testing.T) {
	body := "# upstream\nservices:   {a:   {image: x}}\n"
	f := &composeFake{body: map[string]string{"/v2/app_management/apps/my%2Fapp/compose": body}}
	s := composeSession(t, ComposeOff, f)
	got, err := read(s, "zimaos://store/apps/my%2Fapp/compose")
	if err != nil || got != body {
		t.Fatalf("got %q, %v", got, err)
	}
	if f.accept.Load() != "application/yaml" {
		t.Errorf("Accept=%v", f.accept.Load())
	}
}

func TestStoreComposeEmptyIDAndNotFound(t *testing.T) {
	f := &composeFake{}
	s := composeSession(t, ComposeOff, f)
	if _, err := read(s, "zimaos://store/apps//compose"); err == nil {
		t.Error("empty id must fail")
	}
	if f.requests.Load() != 0 {
		t.Error("empty id reached upstream")
	}
	_, err := read(s, "zimaos://store/apps/nope/compose")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("want not found, got %v", err)
	}
}

func TestInstalledComposeModes(t *testing.T) {
	f := &composeFake{body: map[string]string{"/v2/app_management/compose/web": liveCompose}}
	full, err := read(composeSession(t, ComposeFull, f), "zimaos://apps/web/compose")
	if err != nil || full != liveCompose {
		t.Fatalf("full: %q, %v", full, err)
	}
	if f.accept.Load() != "application/yaml" {
		t.Errorf("Accept=%v", f.accept.Load())
	}
	red, err := read(composeSession(t, ComposeRedacted, f), "zimaos://apps/web/compose")
	if err != nil || strings.Contains(red, "hunter2-live") || !strings.Contains(red, "DB_PASSWORD: <redacted>") || !strings.Contains(red, "x/web:1") {
		t.Fatalf("redacted: %q, %v", red, err)
	}
}

func TestInstalledComposeNameValidationNotFoundAndSize(t *testing.T) {
	f := &composeFake{body: map[string]string{
		"/v2/app_management/compose/big":    "services:\n  a:\n    image: " + strings.Repeat("x", 70<<10) + "\n",
		"/v2/app_management/compose/broken": "a: [unclosed\nPASSWORD: leaked",
	}}
	s := composeSession(t, ComposeRedacted, f)
	for _, bad := range []string{"zimaos://apps/Bad_Name/compose", "zimaos://apps/..%2Fx/compose", "zimaos://apps//compose", "zimaos://apps/a%2Fb/compose"} {
		if _, err := read(s, bad); err == nil {
			t.Errorf("%s must fail", bad)
		}
	}
	if n := f.requests.Load(); n != 0 {
		t.Errorf("invalid names caused %d upstream requests", n)
	}
	if _, err := read(s, "zimaos://apps/missing/compose"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("404: %v", err)
	}
	if _, err := read(s, "zimaos://apps/big/compose"); err == nil || !strings.Contains(err.Error(), "limit 65536") {
		t.Errorf("size: %v", err)
	}
	_, err := read(s, "zimaos://apps/broken/compose")
	if err == nil || strings.Contains(err.Error(), "leaked") {
		t.Errorf("broken yaml: %v", err)
	}
}

func TestComposeReadsLogOneLineWithoutContent(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	f := &composeFake{body: map[string]string{"/v2/app_management/compose/web": liveCompose}}
	for _, mode := range []ComposeMode{ComposeRedacted, ComposeFull} {
		buf.Reset()
		s := composeSession(t, mode, f)
		if _, err := read(s, "zimaos://apps/web/compose"); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if strings.Contains(out, "hunter2-live") || strings.Contains(out, "DB_PASSWORD") || strings.Contains(out, "zimaos://apps/web") {
			t.Errorf("%v: log leaks content:\n%s", mode, out)
		}
		if n := strings.Count(out, "resource read"); n != 1 || !strings.Contains(out, "resource=zimaos://apps/{name}/compose") || !strings.Contains(out, "outcome=ok") {
			t.Errorf("%v: want one resource read line, got:\n%s", mode, out)
		}
	}
}

func TestLoggingTemplatesMatchServedTemplates(t *testing.T) {
	for tpl, uri := range map[string]string{
		InstalledComposeTemplate: "zimaos://apps/x/compose",
		StoreComposeTemplate:     "zimaos://store/apps/x/compose",
	} {
		if got := logging.TemplateOf(uri); got != tpl {
			t.Errorf("TemplateOf(%q)=%q want %q", uri, got, tpl)
		}
	}
}

func TestRawGetStillRefusesComposeInEveryMode(t *testing.T) {
	for _, mode := range []ComposeMode{ComposeOff, ComposeRedacted, ComposeFull} {
		f := &composeFake{body: map[string]string{"/v2/app_management/compose/web": liveCompose}}
		c, srv := newClient(f.handler())
		ct, st := mcp.NewInMemoryTransports()
		ctx := context.Background()
		if _, err := NewServer(c, Options{AllowRawGet: true, Compose: mode}).Connect(ctx, st, nil); err != nil {
			t.Fatal(err)
		}
		sess, err := mcp.NewClient(&mcp.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_api_get", Arguments: map[string]any{"path": "/v2/app_management/compose/web"}})
		if err != nil || !res.IsError {
			t.Errorf("%v: raw GET of compose must be refused: %v %v", mode, res, err)
		}
		if f.requests.Load() != 0 {
			t.Errorf("%v: guard let the request through", mode)
		}
		sess.Close()
		srv.Close()
	}
}

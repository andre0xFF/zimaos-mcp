package tools

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func callLogs(t *testing.T, h http.HandlerFunc, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	c, srv := newClient(authed(h))
	defer srv.Close()
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	addLogs(s, c)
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
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_app_logs", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestAppLogsFixture(t *testing.T) {
	r, _, _ := appLogs(fixture(t, "app_logs"))
	if r.IsError {
		t.Fatal(resultText(t, r))
	}
}

func TestAppLogsRequestAndDefault(t *testing.T) {
	var got string
	res := callLogs(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		w.Write([]byte(`{"data":"line1\nline2\n"}`))
	}, map[string]any{"name": "plex"})
	if got != "/v2/app_management/compose/plex/logs?lines=100" || resultText(t, res) != "line1\nline2\n" {
		t.Errorf("got %q %q", got, resultText(t, res))
	}
}

func TestAppLogsRejectsBadInput(t *testing.T) {
	for _, args := range []map[string]any{
		{"name": "../x"}, {"name": "Plex"}, {"name": ""},
		{"name": "plex", "lines": 501}, {"name": "plex", "lines": -1},
	} {
		called := false
		res := callLogs(t, func(http.ResponseWriter, *http.Request) { called = true }, args)
		if !res.IsError || called {
			t.Errorf("%v: IsError=%v called=%v", args, res.IsError, called)
		}
	}
}

func TestAppLogsTruncatesToTail(t *testing.T) {
	body := `{"data":"` + strings.Repeat("a", maxLogBytes) + "TAIL" + `"}`
	r, _, _ := appLogs([]byte(body))
	got := resultText(t, r)
	if !strings.HasPrefix(got, "[truncated 4 bytes]\n") || !strings.HasSuffix(got, "TAIL") {
		t.Errorf("got prefix %q", got[:30])
	}
}

func TestAppLogsTruncationKeepsRuneBoundary(t *testing.T) {
	body := `{"data":"é` + strings.Repeat("a", maxLogBytes-1) + `"}`
	r, _, _ := appLogs([]byte(body))
	got := resultText(t, r)
	if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
		t.Errorf("truncation split a rune: %q", got[:30])
	}
	if !strings.HasSuffix(got, "a") || !strings.HasPrefix(got, "[truncated 2 bytes]\n") {
		t.Errorf("got prefix %q", got[:30])
	}
}

func TestAppLogsErrors(t *testing.T) {
	for _, in := range []string{`{}`, `{"data":null}`, `{"data":{"a":1}}`, `nope`} {
		if r, _, _ := appLogs([]byte(in)); !r.IsError {
			t.Errorf("%s: expected error", in)
		}
	}
	res := callLogs(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		w.Write([]byte(`{"message":"app 'x' not found"}`))
	}, map[string]any{"name": "x"})
	if !res.IsError {
		t.Error("404 should be an error result")
	}
}

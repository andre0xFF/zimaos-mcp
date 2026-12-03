package tools

// Live write canary (OUTS-200): the lifecycle logic and its hermetic tests.
// The live entry point is canary_test.go (build tag "canary"); this file runs
// in `make test` against a fake ZimaOS only.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andre0xFF/zimaos-mcp/internal/compose"
	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Fixed canary apps. Never taken from input: the canary only ever touches these names.
const (
	canaryHealthy = "zimaos-mcp-canary"
	canaryExits   = "zimaos-mcp-canary-exits"
)

// canaryCompose returns a minimal compose: no ports, volumes, env, labels or
// networks; restart "no" so a leftover never comes back after a reboot.
func canaryCompose(name, command string) []byte {
	return fmt.Appendf(nil, "name: %s\nservices:\n  canary:\n    image: alpine:3.20\n    command: %s\n    restart: \"no\"\n", name, command)
}

var (
	canaryHealthyYAML = canaryCompose(canaryHealthy, `["sleep", "infinity"]`)
	canaryExitsYAML   = canaryCompose(canaryExits, `["false"]`)
)

var canaryNames = []string{canaryHealthy, canaryExits}

type logFunc func(format string, args ...any)

func resText(r *mcp.CallToolResult) string {
	if r == nil || len(r.Content) == 0 {
		return ""
	}
	if tc, ok := r.Content[0].(*mcp.TextContent); ok {
		return tc.Text
	}
	return ""
}

// canaryStep runs one write, logs its name, duration and the statuses seen, and
// checks the outcome with an independent appStatus read.
func canaryStep(ctx context.Context, w *writer, logf logFunc, step, name string, op func(progress func(string)) (*mcp.CallToolResult, any, error), want func(string) bool, wantDesc string) error {
	var seen []string
	start := time.Now()
	res, _, err := op(func(msg string) { seen = append(seen, msg) })
	logf("step %s: %s, statuses seen: %d", step, time.Since(start).Round(time.Millisecond), len(seen))
	for _, s := range seen {
		logf("  %s", s)
	}
	if err != nil {
		return fmt.Errorf("step %s: %w", step, err)
	}
	if res.IsError {
		return fmt.Errorf("step %s: %s", step, resText(res))
	}
	st, err := w.appStatus(ctx, name)
	if err != nil {
		return fmt.Errorf("step %s: status check: %w", step, err)
	}
	if !want(st) {
		return fmt.Errorf("step %s: status %q, want %s (result: %s)", step, st, wantDesc, resText(res))
	}
	logf("step %s: ok, status %q", step, st)
	return nil
}

// canaryPreflight checks the compose passes the real safety policy and that the
// app is absent. Errors here mean no write was sent.
func canaryPreflight(ctx context.Context, w *writer, name string, yml []byte) error {
	if v := compose.Check(yml); len(v) > 0 {
		return fmt.Errorf("preflight: canary compose fails safety policy: %s", strings.Join(v, "; "))
	}
	st, err := w.appStatus(ctx, name)
	if err != nil {
		return fmt.Errorf("preflight: %w", err)
	}
	if st != "" {
		return fmt.Errorf("preflight: app %q already exists (status %q); no writes sent. Run `make canary-cleanup CONFIRM=<host>` first", name, st)
	}
	return nil
}

// removeIfPresent removes the named canary (with its data) if it is listed.
func removeIfPresent(ctx context.Context, w *writer, logf logFunc, name string) error {
	st, err := w.appStatus(ctx, name)
	if err != nil {
		return fmt.Errorf("cleanup %q: %w", name, err)
	}
	if st == "" {
		return nil
	}
	logf("cleanup: removing leftover %q (status %q)", name, st)
	res, _, err := w.remove(ctx, name, true, nil)
	if err == nil && res.IsError {
		err = errors.New(resText(res))
	}
	if err == nil {
		if st, err = w.appStatus(ctx, name); err == nil && st != "" {
			err = fmt.Errorf("still listed with status %q", st)
		}
	}
	if err != nil {
		return fmt.Errorf("cleanup %q failed: %w; remove it by hand with zimaos_app_remove or `make canary-cleanup CONFIRM=<host>`", name, err)
	}
	logf("cleanup: %q removed", name)
	return nil
}

// cleanupCanaries removes each fixed canary name, only if present.
func cleanupCanaries(ctx context.Context, w *writer, logf logFunc) error {
	var errs []error
	for _, n := range canaryNames {
		errs = append(errs, removeIfPresent(ctx, w, logf, n))
	}
	return errors.Join(errs...)
}

// canaryCleanupFunc returns the cleanup for name. It runs on a fresh context so
// it still works after the step context was cancelled (Ctrl-C, step failure).
func canaryCleanupFunc(w *writer, logf logFunc, name string) func() error {
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*w.timeout+30*time.Second)
		defer cancel()
		return removeIfPresent(ctx, w, logf, name)
	}
}

// runCanary drives the healthy canary through install, stop, start, restart and
// remove. The caller must run canaryCleanupFunc afterwards whatever the outcome;
// preflight errors happen before any write.
func runCanary(ctx context.Context, w *writer, logf logFunc) error {
	name := canaryHealthy
	if err := canaryPreflight(ctx, w, name, canaryHealthyYAML); err != nil {
		return err
	}
	is := func(want string) func(string) bool { return func(s string) bool { return s == want } }
	steps := []struct {
		step, desc string
		op         func(func(string)) (*mcp.CallToolResult, any, error)
		want       func(string) bool
	}{
		{"install", `"running"`, func(p func(string)) (*mcp.CallToolResult, any, error) {
			return w.installCompose(ctx, canaryHealthyYAML, p)
		}, is("running")},
		{"stop", `not "running" and not absent`, func(p func(string)) (*mcp.CallToolResult, any, error) {
			return w.control(ctx, name, "stop", p)
		}, func(s string) bool { return s != "running" && s != "" }},
		{"start", `"running"`, func(p func(string)) (*mcp.CallToolResult, any, error) {
			return w.control(ctx, name, "start", p)
		}, is("running")},
		// Weak: the app is already running, so this proves only that the request is accepted.
		{"restart (request accepted only)", `"running"`, func(p func(string)) (*mcp.CallToolResult, any, error) {
			return w.control(ctx, name, "restart", p)
		}, is("running")},
		{"remove", "absent", func(p func(string)) (*mcp.CallToolResult, any, error) {
			return w.remove(ctx, name, true, p)
		}, is("")},
	}
	for _, s := range steps {
		if err := canaryStep(ctx, w, logf, s.step, name, s.op, s.want, s.desc); err != nil {
			return err
		}
	}
	return nil
}

// runCanaryFailure installs an app that exits at once and checks that install
// reports a failure, logging the status sequence to confirm installFailedStatuses.
func runCanaryFailure(ctx context.Context, w *writer, logf logFunc) error {
	name := canaryExits
	if err := canaryPreflight(ctx, w, name, canaryExitsYAML); err != nil {
		return err
	}
	var seen []string
	start := time.Now()
	res, _, err := w.installCompose(ctx, canaryExitsYAML, func(msg string) { seen = append(seen, msg) })
	logf("step install-failing: %s, statuses seen: %d", time.Since(start).Round(time.Millisecond), len(seen))
	for _, s := range seen {
		logf("  %s", s)
	}
	if err != nil {
		return fmt.Errorf("step install-failing: %w", err)
	}
	if !res.IsError {
		return fmt.Errorf("step install-failing: install of an exiting app was not reported as failed: %s", resText(res))
	}
	msg := resText(res)
	if !strings.Contains(msg, "failed") {
		return fmt.Errorf("step install-failing: unexpected error (not a failed-install verdict): %s", msg)
	}
	logf("step install-failing: ok, verdict: %s", msg)
	return nil
}

// --- hermetic tests against a fake ZimaOS ---

// fakeBox is a stateful fake ZimaOS: POST compose installs, PUT status changes
// state, DELETE removes. Every write request is recorded.
type fakeBox struct {
	mu     sync.Mutex
	apps   map[string]string
	writes []string
	// hooks, all optional
	installStatus func(name string, polls int) string // status while installing; "" = vanished
	failPUT       string                              // action whose PUT returns 500
	stopStatus    string
	polls         map[string]int
}

func newFakeBox() *fakeBox {
	return &fakeBox{apps: map[string]string{}, polls: map[string]int{}, stopStatus: "exited"}
}

func (f *fakeBox) handler(t *testing.T) http.HandlerFunc {
	return authed(func(rw http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		const composePrefix = "/v2/app_management/compose/"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == pathAppgrid:
			var items []string
			for n, st := range f.apps {
				if f.installStatus != nil && strings.HasPrefix(st, "installing") {
					f.polls[n]++
					st = f.installStatus(n, f.polls[n])
					if st == "" {
						delete(f.apps, n)
						continue
					}
				}
				items = append(items, fmt.Sprintf(`{"name":%q,"status":%q}`, n, st))
			}
			fmt.Fprintf(rw, `{"data":[%s]}`, strings.Join(items, ","))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/app_management/compose":
			b, _ := io.ReadAll(r.Body)
			name := ""
			for line := range strings.SplitSeq(string(b), "\n") {
				if v, ok := strings.CutPrefix(line, "name: "); ok {
					name = v
					break
				}
			}
			f.writes = append(f.writes, "POST "+name)
			f.apps[name] = "running"
			if f.installStatus != nil {
				f.apps[name] = "installing"
			}
			rw.Write([]byte(`{"data":"ok"}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, composePrefix):
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, composePrefix), "/status")
			action := strings.Trim(readAll(r), `"`)
			f.writes = append(f.writes, "PUT "+name+" "+action)
			if action == f.failPUT {
				http.Error(rw, `{"message":"boom"}`, http.StatusInternalServerError)
				return
			}
			if action == "stop" {
				f.apps[name] = f.stopStatus
			} else {
				f.apps[name] = "running"
			}
			rw.Write([]byte(`{}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, composePrefix):
			name := strings.TrimPrefix(r.URL.Path, composePrefix)
			f.writes = append(f.writes, "DELETE "+name+"?"+r.URL.RawQuery)
			delete(f.apps, name)
			rw.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})
}

func readAll(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func (f *fakeBox) writeLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.writes...)
}

func canaryWriter(t *testing.T, f *fakeBox, timeout time.Duration) *writer {
	t.Helper()
	w, closeFn := newWriter(f.handler(t), timeout)
	t.Cleanup(closeFn)
	return w
}

func assertWrites(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("writes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestCanaryComposesPassPolicy(t *testing.T) {
	for _, y := range [][]byte{canaryHealthyYAML, canaryExitsYAML} {
		if v := compose.Check(y); len(v) > 0 {
			t.Errorf("%s: %v", y, v)
		}
		for _, bad := range []string{"ports", "volumes", "environment", "labels", "networks"} {
			if strings.Contains(string(y), bad) {
				t.Errorf("canary compose must not contain %s: %s", bad, y)
			}
		}
	}
}

func TestCanaryLifecycleHappyPath(t *testing.T) {
	f := newFakeBox()
	f.apps["other"] = "running"
	w := canaryWriter(t, f, 5*time.Second)
	if err := runCanary(context.Background(), w, t.Logf); err != nil {
		t.Fatal(err)
	}
	if err := canaryCleanupFunc(w, t.Logf, canaryHealthy)(); err != nil {
		t.Fatal(err)
	}
	assertWrites(t, f.writeLog(),
		"POST "+canaryHealthy,
		"PUT "+canaryHealthy+" stop",
		"PUT "+canaryHealthy+" start",
		"PUT "+canaryHealthy+" restart",
		"DELETE "+canaryHealthy+"?delete_config_folder=true")
	if f.apps["other"] != "running" || len(f.apps) != 1 {
		t.Fatalf("other apps changed: %v", f.apps)
	}
}

func TestCanaryRefusesWhenPresent(t *testing.T) {
	f := newFakeBox()
	f.apps[canaryHealthy] = "exited"
	w := canaryWriter(t, f, 5*time.Second)
	err := runCanary(context.Background(), w, t.Logf)
	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "make canary-cleanup") {
		t.Fatalf("err = %v", err)
	}
	assertWrites(t, f.writeLog())
}

func TestCanaryStopFailureCleansUp(t *testing.T) {
	f := newFakeBox()
	f.apps["other"] = "running"
	f.failPUT = "stop"
	w := canaryWriter(t, f, 5*time.Second)
	err := runCanary(context.Background(), w, t.Logf)
	if err == nil || !strings.HasPrefix(err.Error(), "step stop:") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v", err)
	}
	if err := canaryCleanupFunc(w, t.Logf, canaryHealthy)(); err != nil {
		t.Fatal(err)
	}
	assertWrites(t, f.writeLog(),
		"POST "+canaryHealthy,
		"PUT "+canaryHealthy+" stop",
		"DELETE "+canaryHealthy+"?delete_config_folder=true")
	if len(f.apps) != 1 {
		t.Fatalf("apps = %v", f.apps)
	}
}

func TestCanaryInstallTimeoutCleansUp(t *testing.T) {
	f := newFakeBox()
	f.installStatus = func(string, int) string { return "installing" }
	w := canaryWriter(t, f, 30*time.Millisecond)
	err := runCanary(context.Background(), w, t.Logf)
	if err == nil || !strings.HasPrefix(err.Error(), "step install:") {
		t.Fatalf("err = %v", err)
	}
	if err := canaryCleanupFunc(w, t.Logf, canaryHealthy)(); err != nil {
		t.Fatal(err)
	}
	assertWrites(t, f.writeLog(), "POST "+canaryHealthy, "DELETE "+canaryHealthy+"?delete_config_folder=true")
}

func TestCanaryCancelledContextStillCleansUp(t *testing.T) {
	f := newFakeBox()
	w := canaryWriter(t, f, 5*time.Second)
	f.stopStatus = "running" // stop never settles, so the step waits for the cancel
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if err := runCanary(ctx, w, t.Logf); err == nil {
		t.Fatal("want error after cancel")
	}
	if err := canaryCleanupFunc(w, t.Logf, canaryHealthy)(); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.apps[canaryHealthy]; ok {
		t.Fatal("canary left behind")
	}
}

func TestCanaryFailureScenario(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status func(string, int) string
	}{
		{"exited", func(_ string, n int) string {
			if n < 2 {
				return "installing"
			}
			return "exited"
		}},
		{"vanished", func(_ string, n int) string {
			if n < 2 {
				return "installing"
			}
			return ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeBox()
			f.installStatus = tc.status
			w := canaryWriter(t, f, 5*time.Second)
			if err := runCanaryFailure(context.Background(), w, t.Logf); err != nil {
				t.Fatal(err)
			}
			if err := canaryCleanupFunc(w, t.Logf, canaryExits)(); err != nil {
				t.Fatal(err)
			}
			for _, wr := range f.writeLog() {
				if !strings.Contains(wr, canaryExits) {
					t.Fatalf("write outside canary: %s", wr)
				}
			}
			if len(f.apps) != 0 {
				t.Fatalf("apps = %v", f.apps)
			}
		})
	}
}

func TestCleanupCanariesOnlyTouchesPresentCanaries(t *testing.T) {
	f := newFakeBox()
	f.apps["other"] = "running"
	f.apps[canaryExits] = "exited"
	w := canaryWriter(t, f, 5*time.Second)
	if err := cleanupCanaries(context.Background(), w, t.Logf); err != nil {
		t.Fatal(err)
	}
	assertWrites(t, f.writeLog(), "DELETE "+canaryExits+"?delete_config_folder=true")
	if len(f.apps) != 1 || f.apps["other"] != "running" {
		t.Fatalf("apps = %v", f.apps)
	}
}

// TestCanaryLogHasNoSecrets: the canary's own log lines and any slog output
// (write audit, upstream errors) must not carry the token, password or
// Authorization header.
func TestCanaryLogHasNoSecrets(t *testing.T) {
	const pass, token = "canary-pass-XYZZY", "canary-token-PLUGH"
	f := newFakeBox()
	f.failPUT = "stop" // exercise the error path too
	h := f.handler(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			fmt.Fprintf(rw, `{"data":{"token":{"access_token":%q}}}`, token)
			return
		}
		h(rw, r)
	}))
	t.Cleanup(srv.Close)
	w := &writer{c: zimaos.New(srv.URL, "u", pass, srv.Client()), timeout: 5 * time.Second, pollEvery: time.Millisecond}

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	logf := func(format string, args ...any) { fmt.Fprintf(&buf, format+"\n", args...) }

	if err := runCanary(context.Background(), w, logf); err == nil {
		t.Fatal("want stop failure")
	} else {
		fmt.Fprintln(&buf, err)
	}
	if err := canaryCleanupFunc(w, logf, canaryHealthy)(); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, s := range []string{pass, token, "Authorization"} {
		if strings.Contains(out, s) {
			t.Errorf("canary output contains %q:\n%s", s, out)
		}
	}
}

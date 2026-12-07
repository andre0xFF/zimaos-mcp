package main

// Black-box QA of the stdio MCP contract (OUTS-184): the real binary is built
// once, started over stdio against a fake ZimaOS (httptest) and driven by the
// SDK's MCP client. Fixtures mirror live ZimaOS shapes.

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

const (
	qaToken = "QA-TOKEN-s3cr3t-value"
	qaPass  = "QA-PASSWORD-hunter2"
	qaUser  = "qa-user"
)

var (
	binOnce sync.Once
	binPath string
	binErr  error
)

func qaBinary(t *testing.T) string {
	t.Helper()
	binOnce.Do(func() {
		dir, err := os.MkdirTemp("", "zimaos-mcp-qa")
		if err != nil {
			binErr = err
			return
		}
		binPath = filepath.Join(dir, "zimaos-mcp")
		if out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput(); err != nil {
			binErr = &buildError{err, string(out)}
		}
	})
	if binErr != nil {
		t.Fatal(binErr)
	}
	return binPath
}

type buildError struct {
	err error
	out string
}

func (b *buildError) Error() string { return "build: " + b.err.Error() + "\n" + b.out }

// fakeZima serves live-shaped fixtures. override maps a path to a custom handler.
func fakeZima(override map[string]http.HandlerFunc) *httptest.Server {
	fixtures := map[string]string{
		"/v1/sys/hardware":                            `{"data":{"cpu":{"arch":"amd64"},"drive_model":"QA"}}`,
		"/v1/sys/utilization":                         `{"data":{"cpu":{"percent":3.5},"mem":{"total":1}}}`,
		"/v2/local_storage/disk":                      `{"data":[{"name":"sda","model":"QA"}]}`,
		"/v2/local_storage/storage":                   `{"data":[{"mount_point":"/DATA"}]}`,
		"/v2/local_storage/raid":                      `{"data":[]}`,
		"/v2/app_management/web/appgrid":              `{"data":[{"name":"petio","title":"Petio","status":"running","app_type":"v2app","port":"7777","scheme":"http","store_app_id":"petio","icon":"x"}]}`,
		"/v2/app_management/apps":                     storeFixtureLive,
		"/v2/app_management/apps/petio":               `{"data":{"store_app_id":"petio","title":{"en_US":"Petio"},"main":"petio","apps":{"petio":{"image":"x/petio:1","envs":[{"container":"TZ","description":{"en_US":"Zone"}}]}}}}`,
		"/v2/app_management/categories":               `{"data":[{"count":1,"description":"Media Apps","font":"x","id":6,"name":"Media"}]}`,
		"/v2/zimaos/zimaos/version":                   `{"data":"1.5.0"}`,
		"/v2/app_management/compose/petio/logs":       `{"data":"started\nlistening\n"}`,
		"/v2/app_management/apps/upgradable":          `{"data":[{"store_app_id":"petio","title":"Petio","icon":"x","type":"v2app","status":"running","version":"1","current_version":"1","target_version":"2","release_note":"n"}]}`,
		"/v2/app_management/apps/petio/compose":       "services:\n  petio:\n    image: x/petio:1\n",
		"/v2/local_storage/mount":                     `{"data":[{"id":1,"mount_point":"/DATA","options":"rw"}]}`,
		"/v2/app_management/compose/petio/containers": `{"data":{"containers":{"petio":{"Name":"petio-1","State":"running","Health":"healthy"}}}}`,
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h, ok := override[r.URL.Path]; ok {
			h(w, r)
			return
		}
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(`{"data":{"token":{"access_token":"` + qaToken + `"}}}`))
			return
		}
		if r.Header.Get("Authorization") != qaToken {
			w.WriteHeader(401)
			return
		}
		if f, ok := fixtures[r.URL.Path]; ok {
			w.Write([]byte(f))
			return
		}
		w.WriteHeader(404)
	}))
}

func qaSession(t *testing.T, url string, extraEnv ...string) *mcp.ClientSession {
	t.Helper()
	cmd := exec.Command(qaBinary(t))
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "ZIMAOS_URL=" + url,
		"ZIMAOS_USERNAME=" + qaUser, "ZIMAOS_PASSWORD=" + qaPass}, extraEnv...)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	c := mcp.NewClient(&mcp.Implementation{Name: "qa", Version: "0"}, nil)
	cs, err := c.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func qaToolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	return names
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), res.IsError
}

// readToolsWithArgs are read tools that need an argument, so the no-argument sweep in
// TestStdioReadTools skips them; each has its own call below.
var readToolsWithArgs = []string{"zimaos_app_containers"}

var readTools = []string{"zimaos_disks", "zimaos_raid", "zimaos_storage", "zimaos_store_apps",
	"zimaos_store_categories", "zimaos_store_app_detail", "zimaos_system_hardware", "zimaos_system_utilization", "zimaos_version", "zimaos_apps", "zimaos_apps_upgradable", "zimaos_mounts"}

const logsTool = "zimaos_app_logs"

func qaContains(l []string, s string) bool {
	return slices.Contains(l, s)
}

func TestStdioToolListDefaultAndFlags(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	want := append(slices.Clone(readToolsWithArgs), readTools...)
	sort.Strings(want)
	if got := qaToolNames(t, qaSession(t, srv.URL)); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("default tools = %v, want %v", got, want)
	}
	if qaContains(qaToolNames(t, qaSession(t, srv.URL)), logsTool) {
		t.Error("logs tool registered without ZIMAOS_ALLOW_LOGS=1")
	}
	if got := qaToolNames(t, qaSession(t, srv.URL, "ZIMAOS_ALLOW_LOGS=1")); !qaContains(got, logsTool) || qaContains(got, "zimaos_api_get") {
		t.Errorf("logs flag only: %v", got)
	}
	got := qaToolNames(t, qaSession(t, srv.URL, "ZIMAOS_ALLOW_RAW_GET=1"))
	if !qaContains(got, "zimaos_api_get") || qaContains(got, "zimaos_app_remove") {
		t.Errorf("raw get only: %v", got)
	}
	got = qaToolNames(t, qaSession(t, srv.URL, "ZIMAOS_ALLOW_WRITE=1"))
	for _, n := range []string{"zimaos_app_install_compose", "zimaos_app_install_store", "zimaos_app_remove", "zimaos_app_control"} {
		if !qaContains(got, n) {
			t.Errorf("write flag: %s missing in %v", n, got)
		}
	}
	if qaContains(got, "zimaos_api_get") {
		t.Error("write flag must not enable raw get")
	}
}

func TestStdioReadTools(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	cs := qaSession(t, srv.URL)
	for _, n := range readTools {
		var args map[string]any
		if n == "zimaos_store_app_detail" {
			args = map[string]any{"store_app_id": "petio"}
		}
		out, isErr := callTool(t, cs, n, args)
		if isErr || out == "" {
			t.Errorf("%s: isError=%v out=%q", n, isErr, out)
		}
		if strings.Contains(out, qaToken) || strings.Contains(out, qaPass) {
			t.Errorf("%s leaked a secret", n)
		}
	}
	if out, isErr := callTool(t, cs, "zimaos_app_containers", map[string]any{"name": "petio"}); isErr || !strings.Contains(out, `"state":"running"`) {
		t.Errorf("zimaos_app_containers: isError=%v out=%q", isErr, out)
	}
	// apps keeps only the whitelisted fields; store handles live data.list array.
	if out, _ := callTool(t, cs, "zimaos_apps", nil); strings.Contains(out, "icon") || !strings.Contains(out, `"store_app_id":"petio"`) {
		t.Errorf("apps = %s", out)
	}
	if out, _ := callTool(t, cs, "zimaos_mounts", nil); strings.Contains(out, "options") || !strings.Contains(out, `"mount_point":"/DATA"`) {
		t.Errorf("mounts = %s", out)
	}
	if out, _ := callTool(t, cs, "zimaos_apps_upgradable", nil); strings.Contains(out, "icon") || strings.Contains(out, "release_note") || !strings.Contains(out, `"target_version":"2"`) {
		t.Errorf("upgradable = %s", out)
	}
	if out, _ := callTool(t, cs, "zimaos_store_apps", map[string]any{"query": "petio"}); !strings.Contains(out, `"installed":true`) {
		t.Errorf("store = %s", out)
	}
	cs = qaSession(t, srv.URL, "ZIMAOS_ALLOW_LOGS=1")
	if out, isErr := callTool(t, cs, logsTool, map[string]any{"name": "petio", "lines": 2}); isErr || out != "started\nlistening\n" {
		t.Errorf("logs = %q (isError=%v)", out, isErr)
	}
	if _, isErr := callTool(t, cs, logsTool, map[string]any{"name": "../etc"}); !isErr {
		t.Error("logs accepted an invalid app name")
	}
	if out, _ := callTool(t, cs, "zimaos_version", nil); out != `"1.5.0"` {
		t.Errorf("version = %s", out)
	}
}

func TestStdioDisabledToolsRefused(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	cs := qaSession(t, srv.URL)
	for _, n := range []string{"zimaos_app_remove", "zimaos_api_get"} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: n, Arguments: map[string]any{"name": "x", "path": "/v1/sys/hardware"}})
		if err == nil && !res.IsError {
			t.Errorf("%s must be refused when its flag is off", n)
		}
	}
}

func TestStdioErrorPaths(t *testing.T) {
	big := strings.Repeat("a", zimaos.MaxResponseBytes+1024)
	cases := map[string]struct {
		h    http.HandlerFunc
		want string
	}{
		"5xx": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(503)
			w.Write([]byte(`{"message":"overloaded"}`))
		}, "HTTP 503: overloaded"},
		"malformed":  {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{not json`)) }, "invalid JSON"},
		"no wrapper": {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"hardware":1}`)) }, `no "data"`},
		"oversized":  {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"data":"` + big + `"}`)) }, "truncated"},
		"always 401": {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }, "unauthorized after re-login"},
		"empty body": {func(w http.ResponseWriter, r *http.Request) {}, "empty response"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := fakeZima(map[string]http.HandlerFunc{"/v1/sys/hardware": tc.h})
			defer srv.Close()
			out, isErr := callTool(t, qaSession(t, srv.URL), "zimaos_system_hardware", nil)
			if !isErr || out == "" {
				t.Fatalf("isError=%v out=%.200q", isErr, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("want %q in %.200q", tc.want, out)
			}
			if strings.Contains(out, qaToken) || strings.Contains(out, qaPass) {
				t.Errorf("secret leaked: %.200q", out)
			}
		})
	}
}

func TestStdioRelogin401ThenSuccess(t *testing.T) {
	var mu sync.Mutex
	logins := 0
	srv := fakeZima(map[string]http.HandlerFunc{
		"/v1/users/login": func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			logins++
			n := logins
			mu.Unlock()
			tok := "stale"
			if n > 1 {
				tok = qaToken
			}
			w.Write([]byte(`{"data":{"token":{"access_token":"` + tok + `"}}}`))
		},
	})
	defer srv.Close()
	out, isErr := callTool(t, qaSession(t, srv.URL), "zimaos_raid", nil)
	if isErr || out != "[]" {
		t.Fatalf("isError=%v out=%q", isErr, out)
	}
}

func TestStdioLoginFailureAndUnreachable(t *testing.T) {
	srv := fakeZima(map[string]http.HandlerFunc{
		"/v1/users/login": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(400); w.Write([]byte(qaPass)) },
	})
	defer srv.Close()
	out, isErr := callTool(t, qaSession(t, srv.URL), "zimaos_disks", nil)
	if !isErr || !strings.Contains(out, "login failed") || strings.Contains(out, qaPass) {
		t.Errorf("login failure: isError=%v out=%q", isErr, out)
	}

	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + l.Addr().String()
	l.Close()
	out, isErr = callTool(t, qaSession(t, dead), "zimaos_disks", nil)
	if !isErr || out == "" || strings.Contains(out, qaPass) {
		t.Errorf("unreachable: isError=%v out=%q", isErr, out)
	}
}

// TestMain removes the temp dir holding the binary built by qaBinary.
func TestMain(m *testing.M) {
	code := m.Run()
	if binPath != "" {
		os.RemoveAll(filepath.Dir(binPath))
	}
	os.Exit(code)
}

// storeFixtureLive mirrors the live ZimaOS shape: data.list is an array of
// app objects, installed lists ids, and a sort key is present.
const storeFixtureLive = `{"data":{"installed":["petio"],"sort":["petio","nextcloud"],"list":[
{"store_app_id":"petio","title":{"en_us":"Petio"},"tagline":{"en_us":"Request manager"},"category":"Media","port_map":"7777"},
{"id":"nextcloud","title":{"de_de":"Nextcloud DE"},"tagline":{"en_us":"Cloud"},"category":"Cloud","port_map":80}]}}`

func templateList(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	var out []string
	for rt, err := range cs.ResourceTemplates(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, rt.URITemplate)
	}
	sort.Strings(out)
	return out
}

func TestStdioComposeResources(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	const store, installed = "zimaos://store/apps/{store_app_id}/compose", "zimaos://apps/{name}/compose"
	cs := qaSession(t, srv.URL)
	if got := templateList(t, cs); strings.Join(got, ",") != store {
		t.Fatalf("default templates = %v", got)
	}
	r, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "zimaos://store/apps/petio/compose"})
	if err != nil || !strings.Contains(r.Contents[0].Text, "x/petio:1") {
		t.Fatalf("store compose: %v %v", r, err)
	}
	cs = qaSession(t, srv.URL, "ZIMAOS_COMPOSE=redacted")
	if got := templateList(t, cs); strings.Join(got, ",") != installed+","+store {
		t.Fatalf("redacted templates = %v", got)
	}
}

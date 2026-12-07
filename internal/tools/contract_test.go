//go:build contract

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

// Live API contract check. Run with `make contract` (compare) or
// `make contract-update` (re-record). It sends GET requests only, plus the
// client's own login, to the ZimaOS box named by ZIMAOS_URL / ZIMAOS_USERNAME /
// ZIMAOS_PASSWORD. Nothing it prints or writes contains a response value:
// shapes hold keys and types, fixtures are default-deny redacted.

var updateContract = flag.Bool("update", false, "re-record testdata/contract from the live box")

type recording struct {
	key   string
	raw   []byte
	value any // decoded JSON or YAML
	yaml  bool
}

func decodeBody(raw []byte) (any, bool, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err == nil {
		return v, false, nil
	}
	if err := yaml.Unmarshal(raw, &v); err != nil {
		return nil, false, err
	}
	return v, true, nil
}

func optsFor(key string) shapeOpts {
	switch key {
	case "store_compose":
		return composeShapeOpts
	case "app_containers": // keyed by compose service name; Labels vary per image
		return shapeOpts{collapseKeys: map[string]bool{"containers": true, "Labels": true}}
	case "store_apps", "store_app": // apps is keyed by service name
		return shapeOpts{collapseKeys: map[string]bool{"apps": true}}
	}
	return shapeOpts{}
}

// guardTransport is the safety net under the real client: only GET, plus the client's
// own login POST, may leave this test. It also keeps the login response so its shape can
// be recorded; the body is never stored or logged.
type guardTransport struct {
	next  http.RoundTripper
	mu    sync.Mutex
	login []byte
}

func (g *guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	isLogin := r.Method == http.MethodPost && r.URL.Path == pathLogin
	if r.Method != http.MethodGet && !isLogin {
		return nil, fmt.Errorf("contract check refuses to send %s %s", r.Method, r.URL.Path)
	}
	resp, err := g.next.RoundTrip(r)
	if err == nil && isLogin && resp.StatusCode == 200 {
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, zimaos.MaxResponseBytes))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		g.mu.Lock()
		g.login = body
		g.mu.Unlock()
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	return resp, err
}

// liveEnv holds the credentials; used only to build the client and to scan recordings.
var liveEnv struct{ url, user, pass, token string }

func contractClient(t *testing.T) (*zimaos.Client, *guardTransport) {
	t.Helper()
	liveEnv.url, liveEnv.user, liveEnv.pass = os.Getenv("ZIMAOS_URL"), os.Getenv("ZIMAOS_USERNAME"), os.Getenv("ZIMAOS_PASSWORD")
	if liveEnv.url == "" || liveEnv.user == "" || liveEnv.pass == "" {
		t.Fatal("ZIMAOS_URL, ZIMAOS_USERNAME and ZIMAOS_PASSWORD must be set (make contract reads them from $(CONTRACT_ENV))")
	}
	g := &guardTransport{next: http.DefaultTransport}
	return zimaos.New(liveEnv.url, liveEnv.user, liveEnv.pass, &http.Client{Timeout: 30 * time.Second, Transport: g}), g
}

// loginShape returns the decoded login response and its shape. The client logs in
// lazily, so a request must have been made first.
func loginShape(t *testing.T, g *guardTransport) (any, any) {
	t.Helper()
	g.mu.Lock()
	raw := g.login
	g.mu.Unlock()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("login: no JSON response was captured")
	}
	return v, shapeOf(v, shapeOpts{})
}

func fetchAll(t *testing.T, c *zimaos.Client) []recording {
	t.Helper()
	ctx := context.Background()
	var recs []recording
	var firstApp string
	for _, r := range contractReads {
		if r.AppPath != nil {
			if firstApp == "" {
				t.Errorf("%s: appgrid listed no installed app to read it from", r.Key)
				continue
			}
			r.Path = r.AppPath(firstApp)
		} else if r.Path == "" {
			if rec, ok := fetchVersion(t, ctx, c); ok {
				recs = append(recs, rec)
			}
			continue
		}
		// checkRawPath guards the user-supplied paths of zimaos_api_get. An AppPath read is
		// curated here and recorded through the default-deny redaction, so it is exempt.
		if err := checkRawPath(r.Path); err != nil && r.AppPath == nil && !r.OwnTool {
			t.Fatalf("%s: %s is not recordable: %v", r.Key, r.Path, err)
		}
		raw, err := c.Do(ctx, http.MethodGet, r.Path, nil, "", r.Accept)
		if err != nil {
			t.Errorf("%s: %v", r.Key, err)
			continue
		}
		v, isYAML, err := decodeBody(raw)
		if err != nil {
			t.Errorf("%s: response is neither JSON nor YAML", r.Key)
			continue
		}
		recs = append(recs, recording{r.Key, raw, v, isYAML})
		if r.Key == "appgrid" {
			firstApp = firstAppName(v)
		}
	}
	return recs
}

func firstAppName(appgrid any) string {
	list, _ := dig(appgrid, "data").([]any)
	for _, e := range list {
		if name, _ := dig(e, "name").(string); validName(name) == nil {
			return name
		}
	}
	return ""
}

// fetchVersion mirrors probeVersion: the first candidate that answers 200 wins.
func fetchVersion(t *testing.T, ctx context.Context, c *zimaos.Client) (recording, bool) {
	for _, p := range versionCandidates {
		if err := checkRawPath(p); err != nil {
			t.Fatalf("version: %s is not recordable: %v", p, err)
		}
		raw, err := c.Get(ctx, p)
		if err != nil {
			if se, ok := err.(*zimaos.StatusError); ok && se.Code == 404 {
				continue
			}
			t.Errorf("version: %v", err)
			return recording{}, false
		}
		v, isYAML, err := decodeBody(raw)
		if err != nil {
			v = strings.TrimSpace(string(raw))
		}
		return recording{"version", raw, v, isYAML}, true
	}
	return recording{}, false
}

func readJSONFile(path string) (any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v any
	return v, json.Unmarshal(b, &v)
}

func TestContract(t *testing.T) {
	c, g := contractClient(t)
	recs := fetchAll(t, c)
	loginV, loginSh := loginShape(t, g)
	liveEnv.token, _ = dig(loginV, "data", "token", "access_token").(string)

	byKey := map[string]recording{}
	for _, r := range recs {
		byKey[r.key] = r
	}
	shapes := map[string]any{"login": loginSh}
	for _, r := range recs {
		shapes[r.key] = shapeOf(r.value, optsFor(r.key))
	}

	version := "unknown (not exposed by the API)"
	if r, ok := byKey["version"]; ok {
		version = "unknown (exposed in an unrecognised format, see shapes/version.json)"
		if s, ok := r.value.(string); ok && regexp.MustCompile(`^[0-9A-Za-z._+-]{1,40}$`).MatchString(s) {
			version = s
		}
	}
	// ZimaOS does not expose its version over the API, so the owner records it by hand
	// in zimaos-version.txt; keep that value instead of overwriting it with "unknown".
	if strings.HasPrefix(version, "unknown") {
		if b, err := os.ReadFile(filepath.Join(contractDir, "zimaos-version.txt")); err == nil {
			if manual := strings.TrimSpace(string(b)); manual != "" && !strings.HasPrefix(manual, "unknown") {
				version = manual
			}
		}
	}
	t.Logf("ZimaOS version: %s", version)

	// 1. Required paths: the fields our parsers read.
	if missing := checkRequired(loginShapeValue(loginSh), []string{"data.token.access_token"}); len(missing) > 0 {
		t.Errorf("login: required path(s) missing: %s", strings.Join(missing, ", "))
	}
	for _, r := range contractReads {
		rec, ok := byKey[r.Key]
		if !ok {
			continue
		}
		if missing := checkRequired(rec.value, r.Required); len(missing) > 0 {
			t.Errorf("%s: required path(s) missing: %s", r.Key, strings.Join(missing, ", "))
		}
	}

	if *updateContract {
		if t.Failed() {
			t.Fatal("not recording: a required path is missing (see above)")
		}
		recordContract(t, byKey, shapes, version)
		return
	}

	// 2. Shape diff against the recorded goldens.
	if b, err := os.ReadFile(filepath.Join(contractDir, "zimaos-version.txt")); err == nil {
		t.Logf("recorded against: %s", strings.TrimSpace(string(b)))
	}
	keys := make([]string, 0, len(shapes))
	for k := range shapes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		golden, err := readJSONFile(filepath.Join(contractDir, "shapes", k+".json"))
		if err != nil {
			t.Errorf("%s: no recorded shape (%v); run make contract-update", k, err)
			continue
		}
		d := diffShape(golden, shapes[k])
		for _, p := range d.Removed {
			t.Errorf("%s: key removed: %s", k, p)
		}
		for _, p := range d.Retyped {
			t.Errorf("%s: type changed: %s", k, p)
		}
		for _, p := range d.Added {
			t.Logf("%s: key added (informational): %s", k, p)
		}
		if !d.Breaking() && len(d.Added) == 0 {
			t.Logf("%s: shape unchanged", k)
		}
	}
	if _, ok := byKey["version"]; !ok {
		if _, err := os.Stat(filepath.Join(contractDir, "shapes", "version.json")); err == nil {
			t.Errorf("version: recorded shape exists but no version endpoint answers now")
		}
	}
}

// loginShapeValue turns a shape back into a value in which every present path resolves.
func loginShapeValue(s any) any {
	switch t := s.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, c := range t {
			out[k] = loginShapeValue(c)
		}
		return out
	case []any:
		return []any{loginShapeValue(t[0])}
	}
	return "x"
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func recordContract(t *testing.T, byKey map[string]recording, shapes map[string]any, version string) {
	n := &namer{}
	var written []string
	put := func(path string, b []byte) {
		writeFile(t, path, b)
		written = append(written, path)
	}
	put(filepath.Join(contractDir, "zimaos-version.txt"), []byte(version+"\n"))
	for k, s := range shapes {
		b, _ := json.MarshalIndent(s, "", "  ")
		put(filepath.Join(contractDir, "shapes", k+".json"), append(b, '\n'))
	}
	// A stale shape from an endpoint that no longer answers must not linger.
	if _, ok := byKey["version"]; !ok {
		os.Remove(filepath.Join(contractDir, "shapes", "version.json"))
	}

	pub, priv := map[string]bool{"string": true, "number": true, "bool": true, "null": true, "object": true, "array": true, shapeUnknown: true, "*": true}, map[string]bool{}
	for k, r := range byKey {
		allow := fixtureAllow[k]
		allStrings(r.value, "", allow, pub, priv)
		v := r.value
		if k == "store_apps" {
			v = capStoreList(v)
		}
		red := redact(v, "", allow, n)
		if r.yaml {
			b, err := yaml.Marshal(red)
			if err != nil {
				t.Fatal(err)
			}
			put(filepath.Join(contractDir, "fixtures", k+".yaml"), b)
			continue
		}
		b, _ := json.MarshalIndent(red, "", "  ")
		put(filepath.Join(contractDir, "fixtures", k+".json"), append(b, '\n'))
	}

	// Self-check, before anything can be committed. Re-read what was written: every
	// string value in a fixture must be a placeholder or sit under an allowlisted key,
	// and every shape leaf must be a type name. A live string that was not allowlisted
	// (>= 4 chars) may not appear as a value anywhere. No credential, token, host, IP
	// or MAC may appear in any file.
	secrets := map[string]bool{}
	for s := range priv {
		if len(s) >= 4 && !pub[s] {
			secrets[s] = true
		}
	}
	explicit := []string{liveEnv.user, liveEnv.pass, liveEnv.url, liveEnv.token}
	if u, err := url.Parse(liveEnv.url); err == nil {
		explicit = append(explicit, u.Hostname())
	}
	ipRE := regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)
	macRE := regexp.MustCompile(`(?i)\b([0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b`)
	types := setOf("string", "number", "bool", "null", "object", "array", shapeUnknown)
	for _, p := range written {
		b, _ := os.ReadFile(p)
		text := string(b)
		for _, s := range explicit {
			if len(s) >= 4 && strings.Contains(text, s) {
				t.Errorf("redaction self-check: %s contains a credential, token or host", p)
			}
		}
		if ipRE.MatchString(text) || macRE.MatchString(text) {
			t.Errorf("redaction self-check: %s contains an IP or MAC address", p)
		}
		if strings.HasSuffix(p, ".txt") {
			continue
		}
		var v any
		if err := yaml.Unmarshal(b, &v); err != nil { // YAML parses JSON too
			t.Errorf("redaction self-check: %s does not parse", p)
			continue
		}
		key := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		var bad []string
		if strings.Contains(p, "/shapes/") {
			var walk func(any)
			walk = func(x any) {
				switch t := x.(type) {
				case map[string]any:
					for _, c := range t {
						walk(c)
					}
				case []any:
					for _, c := range t {
						walk(c)
					}
				case string:
					for _, part := range strings.Split(t, "|") {
						if !types[part] {
							bad = append(bad, t)
						}
					}
				}
			}
			walk(v)
		} else {
			bad = leakyStrings(v, "", fixtureAllow[key])
		}
		if len(bad) > 0 {
			t.Errorf("redaction self-check: %s holds value(s) that are neither placeholders nor allowlisted, under keys %v", p, bad)
		}
		pubFile, privFile := map[string]bool{}, map[string]bool{}
		allStrings(v, "", nil, pubFile, privFile)
		for val := range privFile {
			if secrets[val] {
				t.Errorf("redaction self-check: %s contains a live string (%d chars)", p, len(val))
			}
		}
	}
	if t.Failed() {
		for _, p := range written {
			os.Remove(p)
		}
		t.Fatal("redaction self-check FAILED: recording removed, nothing to commit")
	}
	t.Logf("recorded %d files; redaction self-check passed", len(written))
}

// capStoreList keeps the first storeListKeep entries of data.list, always including
// the pinned app.
func capStoreList(v any) any {
	list, _ := dig(v, "data", "list").([]any)
	if len(list) <= storeListKeep {
		return v
	}
	keep := list[:storeListKeep]
	for _, e := range list[storeListKeep:] {
		if id, _ := dig(e, "store_app_id").(string); id == contractStoreApp {
			keep = append(keep, e)
		}
	}
	data := map[string]any{}
	for k, x := range v.(map[string]any)["data"].(map[string]any) {
		data[k] = x
	}
	data["list"] = keep
	out := map[string]any{}
	for k, x := range v.(map[string]any) {
		out[k] = x
	}
	out["data"] = data
	return out
}

var _ = fmt.Sprintf

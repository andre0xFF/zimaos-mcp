package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Parser tests on recorded, redacted ZimaOS responses (testdata/contract, written by
// `just contract-update`). Hermetic: no network, no credentials.

func fixturePath(key string) string {
	for _, ext := range []string{".json", ".yaml"} {
		p := filepath.Join(contractDir, "fixtures", key+ext)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

const contractDir = "testdata/contract"

func fixture(t *testing.T, key string) []byte {
	t.Helper()
	p := fixturePath(key)
	if p == "" {
		t.Fatalf("no fixture for %s; run just contract-update", key)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decoded(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal(raw, &v); err != nil { // YAML parses JSON too
		t.Fatal(err)
	}
	return v
}

func fixtureServer(overrides map[string]string) http.Handler {
	return authed(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := overrides[r.URL.Path]; ok {
			w.Write([]byte(body))
			return
		}
		for _, cr := range contractReads {
			if cr.Path == r.URL.Path {
				if p := fixturePath(cr.Key); p != "" {
					b, _ := os.ReadFile(p)
					w.Write(b)
					return
				}
			}
		}
		http.NotFound(w, r)
	})
}

func TestFixturesMeetRequiredPaths(t *testing.T) {
	for _, cr := range contractReads {
		if fixturePath(cr.Key) == "" {
			continue
		}
		if missing := checkRequired(decoded(t, fixture(t, cr.Key)), cr.Required); len(missing) > 0 {
			t.Errorf("%s fixture: required path(s) missing: %v", cr.Key, missing)
		}
	}
}

func TestFixturePassThroughReads(t *testing.T) {
	for _, key := range []string{"hardware", "utilization", "disk", "storage", "raid"} {
		r, _, _ := data(fixture(t, key), nil)
		if r.IsError {
			t.Errorf("%s: data() rejected the recorded response: %s", key, resultText(t, r))
		}
	}
	r, _, _ := data(fixture(t, "mount"), mountsView)
	if got := resultText(t, r); r.IsError || strings.Contains(got, "options") || !strings.Contains(got, `"mount_point"`) {
		t.Errorf("mount: %s", got)
	}
	up, _, _ := data(fixture(t, "upgradable"), keep(upgradableFields...))
	if up.IsError {
		t.Errorf("upgradable: %s", resultText(t, up))
	}
	for _, dropped := range []string{"icon", "release_note", `"version"`} {
		if strings.Contains(resultText(t, up), dropped) {
			t.Errorf("upgradable output still contains %s: %s", dropped, resultText(t, up))
		}
	}
	r, _, _ = data(fixture(t, "appgrid"), keep("name", "title", "status", "app_type", "port", "scheme", "store_app_id"))
	if r.IsError || !strings.Contains(resultText(t, r), `"status"`) {
		t.Errorf("appgrid: %s", resultText(t, r))
	}
}

func TestFixtureStoreApps(t *testing.T) {
	r, _, _ := storeApps(fixture(t, "store_apps"), "")
	if r.IsError {
		t.Fatal(resultText(t, r))
	}
	var out struct {
		Apps []storeApp `json:"apps"`
	}
	if err := json.Unmarshal([]byte(resultText(t, r)), &out); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range out.Apps {
		if a.StoreAppID == "" {
			t.Errorf("app without store_app_id: %+v", a)
		}
		found = found || a.StoreAppID == contractStoreApp
	}
	if len(out.Apps) == 0 || !found {
		t.Errorf("parsed %d apps, pinned app %q found: %v", len(out.Apps), contractStoreApp, found)
	}
}

func TestFixtureAppStatus(t *testing.T) {
	apps, _ := decoded(t, fixture(t, "appgrid")).(map[string]any)["data"].([]any)
	if len(apps) == 0 {
		t.Skip("recorded box had no apps")
	}
	want := apps[0].(map[string]any)
	w, done := newWriter(fixtureServer(nil), 0)
	defer done()
	got, err := w.appStatus(context.Background(), want["name"].(string))
	if err != nil || got != want["status"] {
		t.Errorf("appStatus = %q, %v; want %q", got, err, want["status"])
	}
	if got, err := w.appStatus(context.Background(), "not-installed-app"); err != nil || got != "" {
		t.Errorf("absent app: %q, %v", got, err)
	}
}

func TestFixtureStoreCompose(t *testing.T) {
	y, err := storeCompose(fixture(t, "store_compose"))
	if err != nil {
		t.Fatal(err)
	}
	y, err = normalizeNetworks(y)
	if err != nil {
		t.Fatal(err)
	}
	if missing := checkRequired(decoded(t, y), []string{"services"}); len(missing) > 0 {
		t.Errorf("normalised compose lost %v", missing)
	}
}

func TestFixtureVersionProbe(t *testing.T) {
	c, srv := newClient(fixtureServer(nil))
	defer srv.Close()
	r, _, _ := probeVersion(context.Background(), c)
	if r.IsError {
		t.Fatal(resultText(t, r))
	}
	txt := strings.TrimSpace(string(mustRead(t, filepath.Join(contractDir, "zimaos-version.txt"))))
	exposed := fixturePath("version") != ""
	if !exposed && !strings.Contains(resultText(t, r), "not exposed by this ZimaOS") {
		t.Errorf("version is recorded as %q but the probe says %q", txt, resultText(t, r))
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ---- leak guard ----

var (
	ipRE   = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`)
	macRE  = regexp.MustCompile(`(?i)\b([0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b`)
	hostRE = regexp.MustCompile(`(?i)\b[a-z0-9-]+\.(home|local|lan|internal)\b`)
)

func TestFixturesDoNotLeak(t *testing.T) {
	n := 0
	err := filepath.Walk(filepath.Join(contractDir, "fixtures"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		n++
		b := mustRead(t, p)
		key := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		if bad := leakyStrings(decoded(t, b), "", fixtureAllow[key]); len(bad) > 0 {
			t.Errorf("%s: value(s) that are neither s<N> placeholders nor allowlisted, under keys %v", p, bad)
		}
		if strings.Contains(string(b), "access_token") {
			t.Errorf("%s: contains access_token", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no fixtures found")
	}
	filepath.Walk(contractDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		s := string(mustRead(t, p))
		if ipRE.MatchString(s) || macRE.MatchString(s) || hostRE.MatchString(s) {
			t.Errorf("%s: contains an IP, MAC address or local hostname", p)
		}
		return nil
	})
	// The login shape may name access_token, but never carry a value for it.
	if v, ok := dig(decoded(t, mustRead(t, filepath.Join(contractDir, "shapes", "login.json"))), "data", "token", "access_token").(string); !ok || v != "string" {
		t.Errorf("login shape: access_token must be the type name, got %v", v)
	}
}

// ---- past drift incidents (0b9e1a7, b699cd3, db05033): the contract machinery must flag each ----

func goldenShape(t *testing.T, key string) any {
	t.Helper()
	return decoded(t, mustRead(t, filepath.Join(contractDir, "shapes", key+".json")))
}

func TestIncidentDataStringInsteadOfCompose(t *testing.T) {
	v := map[string]any{"data": "services:\n  a:\n    image: x\n"}
	if missing := checkRequired(v, []string{"data.compose"}); len(missing) != 1 {
		t.Errorf("checkRequired did not flag data as a string: %v", missing)
	}
	raw, _ := json.Marshal(v)
	if y, err := storeCompose(raw); err != nil || !strings.Contains(string(y), "services") {
		t.Errorf("storeCompose must still unwrap a string data: %q, %v", y, err)
	}
}

func TestIncidentStoreListObjectVsArray(t *testing.T) {
	list := map[string]any{"jellyfin": map[string]any{"store_app_id": "jellyfin", "title": "Jellyfin"}}
	obj := map[string]any{"data": map[string]any{"list": list}}
	if d := diffShape(goldenShape(t, "store_apps"), shapeOf(obj, shapeOpts{})); !d.Breaking() {
		t.Error("diffShape did not flag data.list turning from array into object")
	}
	if missing := checkRequired(obj, []string{"data.list[].store_app_id"}); len(missing) == 0 {
		t.Error("checkRequired did not flag data.list as an object")
	}
	raw, _ := json.Marshal(obj)
	if r, _, _ := storeApps(raw, ""); r.IsError { // old CasaOS shape is still accepted
		t.Errorf("object-shaped list rejected: %s", resultText(t, r))
	}
	bad, _ := json.Marshal(map[string]any{"data": map[string]any{"list": "oops"}})
	if r, _, _ := storeApps(bad, ""); !r.IsError {
		t.Error("storeApps accepted data.list as a string")
	}
}

func TestIncidentStoreComposeJSONVsYAML(t *testing.T) {
	asJSON := map[string]any{"data": map[string]any{"compose": map[string]any{"services": map[string]any{"a": map[string]any{}}}}}
	if d := diffShape(goldenShape(t, "store_compose"), shapeOf(asJSON, composeShapeOpts)); !d.Breaking() {
		t.Error("diffShape did not flag the compose response turning from YAML into a JSON envelope")
	}
	if missing := checkRequired(asJSON, []string{"services"}); len(missing) == 0 {
		t.Error("checkRequired did not flag the JSON envelope")
	}
	raw, _ := json.Marshal(asJSON)
	if y, err := storeCompose(raw); err != nil || !strings.Contains(string(y), "services") {
		t.Errorf("storeCompose must still unwrap the JSON envelope: %q, %v", y, err)
	}
}

func TestIncidentAppgridNotAnArray(t *testing.T) {
	body := `{"data":{"apps":[]}}`
	w, done := newWriter(authed(func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte(body)) }), 0)
	defer done()
	if _, err := w.appStatus(context.Background(), "x"); err == nil {
		t.Error("appStatus accepted data as an object")
	}
	if missing := checkRequired(decoded(t, []byte(body)), []string{"data[].name"}); len(missing) == 0 {
		t.Error("checkRequired did not flag appgrid data as an object")
	}
}

// ---- shape helper behaviour ----

func TestShapeEmptyArrayIsNeverARemoval(t *testing.T) {
	old := shapeOf(decoded(t, []byte(`{"data":[{"a":1,"b":"x"}]}`)), shapeOpts{})
	cur := shapeOf(decoded(t, []byte(`{"data":[]}`)), shapeOpts{})
	if d := diffShape(old, cur); d.Breaking() || len(d.Added) > 0 {
		t.Errorf("live empty array reported as a change: %+v", d)
	}
	if d := diffShape(cur, old); d.Breaking() || len(d.Added) > 0 {
		t.Errorf("recorded empty array reported as a change: %+v", d)
	}
}

func TestShapeNullFieldIsNeverARemoval(t *testing.T) {
	withItems := shapeOf(decoded(t, []byte(`{"p":[{"port":1}]}`)), shapeOpts{})
	withNull := shapeOf(decoded(t, []byte(`{"p":null}`)), shapeOpts{})
	if d := diffShape(withItems, withNull); d.Breaking() || len(d.Added) > 0 {
		t.Errorf("live null reported as a change: %+v", d)
	}
	if d := diffShape(withNull, withItems); d.Breaking() || len(d.Added) > 0 {
		t.Errorf("recorded null reported as a change: %+v", d)
	}
}

func TestShapeMergeKeepsStructureOverNull(t *testing.T) {
	for name, body := range map[string]string{"array": `[{"port":1}]`, "object": `{"a":"x"}`} {
		shape := shapeOf(decoded(t, []byte(body)), shapeOpts{})
		for _, vague := range []any{"null", shapeUnknown} {
			if got := mergeShape(vague, shape); !reflect.DeepEqual(got, shape) {
				t.Errorf("%s: mergeShape(%v, shape) = %v", name, vague, got)
			}
			if got := mergeShape(shape, vague); !reflect.DeepEqual(got, shape) {
				t.Errorf("%s: mergeShape(shape, %v) = %v", name, vague, got)
			}
		}
	}
}

func TestShapeMergeScalarAndStructureUnionIsStable(t *testing.T) {
	obj := shapeOf(decoded(t, []byte(`{"a":"x"}`)), shapeOpts{})
	got := mergeShape(mergeShape("string", obj), obj)
	if got != "object|string" {
		t.Errorf("merge = %v, want object|string", got)
	}
	if rev := mergeShape(obj, mergeShape(obj, "string")); rev != got {
		t.Errorf("merge depends on order: %v vs %v", rev, got)
	}
}

func TestShapeVagueFieldDoesNotHideSiblingWithSamePrefix(t *testing.T) {
	old := shapeOf(decoded(t, []byte(`{"tip":null,"tips":{"before":"x"}}`)), shapeOpts{})
	cur := shapeOf(decoded(t, []byte(`{"tip":null,"tips":{}}`)), shapeOpts{})
	d := diffShape(old, cur)
	if !reflect.DeepEqual(d.Removed, []string{"tips.before"}) {
		t.Errorf("Removed = %v, want [tips.before]", d.Removed)
	}
}

func TestShapeDiffRemovedRetypedAdded(t *testing.T) {
	old := shapeOf(decoded(t, []byte(`{"a":1,"b":"x","c":{"d":true}}`)), shapeOpts{})
	cur := shapeOf(decoded(t, []byte(`{"a":"s","c":{},"e":1}`)), shapeOpts{})
	d := diffShape(old, cur)
	if strings.Join(d.Removed, ",") != "b,c.d" || len(d.Retyped) != 1 || !strings.HasPrefix(d.Retyped[0], "a:") || strings.Join(d.Added, ",") != "e" {
		t.Errorf("diff = %+v", d)
	}
}

func TestShapeLocalisedMapAndMergedElements(t *testing.T) {
	s := shapeOf(decoded(t, []byte(`{"t":{"en_US":"a","zh_CN":"b"},"l":[{"x":1},{"y":null}]}`)), shapeOpts{})
	b, _ := json.Marshal(s)
	if string(b) != `{"l":[{"x":"number","y":"null"}],"t":{"*":"string"}}` {
		t.Errorf("shape = %s", b)
	}
}

func TestMountsViewDropsPseudoAndContainerFilesystems(t *testing.T) {
	in := []any{
		map[string]any{"id": 1.0, "fstype": "ext4", "mount_point": "/DATA", "options": "rw"},
		map[string]any{"id": 2.0, "fstype": "overlay", "mount_point": "/var/lib/docker/overlay2/x"},
		map[string]any{"id": 3.0, "fstype": "proc", "mount_point": "/proc"},
		map[string]any{"id": 4.0, "fstype": "cifs", "mount_point": "/mnt/share"},
		map[string]any{"id": 5.0, "fstype": "fuse.rclone", "mount_point": "/mnt/cloud"},
	}
	out, _ := mountsView(in).([]any)
	var types []string
	for _, it := range out {
		m, _ := it.(map[string]any)
		if _, has := m["options"]; has {
			t.Errorf("options leaked: %v", m)
		}
		types = append(types, m["fstype"].(string))
	}
	if got := strings.Join(types, ","); got != "ext4,cifs,fuse.rclone" {
		t.Errorf("kept fstypes = %s", got)
	}
}

func TestFixtureStoreCategories(t *testing.T) {
	r, _, _ := storeCategories(fixture(t, "store_categories"))
	if r.IsError || !strings.Contains(resultText(t, r), `"name":"Media"`) {
		t.Errorf("categories: %s", resultText(t, r))
	}
}

func TestFixtureStoreAppDetail(t *testing.T) {
	r, _, _ := storeAppDetail(fixture(t, "store_app"))
	if r.IsError {
		t.Fatal(resultText(t, r))
	}
	var d storeDetail
	if err := json.Unmarshal([]byte(resultText(t, r)), &d); err != nil {
		t.Fatal(err)
	}
	if d.StoreAppID != contractStoreApp || d.Image == "" || len(d.Ports) == 0 || len(d.Envs) == 0 {
		t.Errorf("detail: %+v", d)
	}
}

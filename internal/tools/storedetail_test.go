package tools

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const categoriesFixture = `{"data":[{"count":668,"description":"All apps","font":"apps","id":0,"name":"All"},{"count":92,"description":"Media Apps","font":"play","id":6,"name":"Media"}]}`

const appDetailFixture = `{"data":{"store_app_id":"jellyfin","title":{"en_US":"Jellyfin"},"tagline":{"de_DE":"x","en_US":"Media server"},
"description":{"en_US":"  Long text  "},"category":"Media","author":"ZimaOS Team","developer":"Jellyfin","version":"12.2.0",
"architectures":["amd64","arm64"],"port_map":"8097","scheme":"http","main":"jellyfin",
"apps":{"jellyfin":{"image":"linuxserver/jellyfin:1","envs":[{"container":"TZ","value":"SECRET","description":{"en_US":"TimeZone"}}],
"ports":[{"container":"8096","description":{"en_US":"WebUI"}}],"volumes":[{"container":"/config","description":{"en_US":"Config"}}]}}}}`

func TestStoreCategories(t *testing.T) {
	r, _, _ := storeCategories([]byte(categoriesFixture))
	if r.IsError {
		t.Fatal(resultText(t, r))
	}
	if out := resultText(t, r); !strings.Contains(out, `{"id":6,"name":"Media","description":"Media Apps","count":92}`) {
		t.Errorf("got %s", out)
	}
	for _, bad := range []string{`not json`, `{"data":{}}`, `{"data":[{"id":1}]}`} {
		if r, _, _ := storeCategories([]byte(bad)); !r.IsError {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestStoreAppDetail(t *testing.T) {
	r, _, _ := storeAppDetail([]byte(appDetailFixture))
	if r.IsError {
		t.Fatal(resultText(t, r))
	}
	out := resultText(t, r)
	for _, want := range []string{`"title":"Jellyfin"`, `"tagline":"Media server"`, `"description":"Long text"`, `"image":"linuxserver/jellyfin:1"`,
		`"ports":[{"container":"8096","description":"WebUI"}]`, `"envs":[{"container":"TZ","description":"TimeZone"}]`, `"port":"8097"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	if strings.Contains(out, "SECRET") {
		t.Errorf("env value leaked: %s", out)
	}
	for _, bad := range []string{`not json`, `{"data":"x"}`, `{"data":{"title":"x"}}`} {
		if r, _, _ := storeAppDetail([]byte(bad)); !r.IsError {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestStoreAppDetailNoAppsAndCap(t *testing.T) {
	long := strings.Repeat("é", storeDescriptionCap+10)
	r, _, _ := storeAppDetail([]byte(`{"data":{"store_app_id":"x","description":"` + long + `"}}`))
	out := resultText(t, r)
	if r.IsError || !strings.Contains(out, `"ports":[]`) || !strings.Contains(out, "…") || strings.Contains(out, long) {
		t.Errorf("got %s", out)
	}
}

func TestStoreDetailToolsEndToEnd(t *testing.T) {
	var paths []string
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		paths = append(paths, r.URL.RequestURI())
		if strings.HasSuffix(r.URL.Path, "/categories") {
			w.Write([]byte(categoriesFixture))
			return
		}
		w.Write([]byte(appDetailFixture))
	}))
	defer srv.Close()
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	addStoreDetail(s, c)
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
	for tl, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s must be read-only", tl.Name)
		}
	}
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_store_categories"}); err != nil || res.IsError {
		t.Fatalf("categories: %v %v", err, res)
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_store_app_detail", Arguments: map[string]any{"store_app_id": "jellyfin"}})
	if err != nil || res.IsError {
		t.Fatalf("detail: %v %v", err, res)
	}
	for _, bad := range []string{"../x", "a/b", "", "a?b", "a b"} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_store_app_detail", Arguments: map[string]any{"store_app_id": bad}})
		if err != nil || !res.IsError {
			t.Errorf("accepted %q", bad)
		}
	}
	if len(paths) != 2 || paths[0] != "/v2/app_management/categories" || paths[1] != "/v2/app_management/apps/jellyfin" {
		t.Errorf("paths %v", paths)
	}
}

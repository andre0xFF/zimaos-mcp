package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const storeFixture = `{"data":{"installed":["petio"],"list":{
"petio":{"title":{"en_us":"Petio"},"tagline":{"en_us":"Request manager"},"category":"Media","port_map":"7777"},
"nextcloud":{"title":{"de_de":"Nextcloud DE","fr_fr":"x"},"tagline":{"en_us":"Cloud"},"category":"Cloud","port_map":80},
"zeta":{"title":{"en_us":"Zeta"},"tagline":{"en_us":"Mentions PETIO here"},"category":"Misc"}}}}`

// storeFixtureLive mirrors the live ZimaOS shape: data.list is an array of
// app objects, installed lists ids, and a sort key is present.
const storeFixtureLive = `{"data":{"installed":["petio"],"sort":["petio","nextcloud"],"list":[
{"store_app_id":"petio","title":{"en_us":"Petio"},"tagline":{"en_us":"Request manager"},"category":"Media","port_map":"7777"},
{"id":"nextcloud","title":{"de_de":"Nextcloud DE"},"tagline":{"en_us":"Cloud"},"category":"Cloud","port_map":80}]}}`

func TestStoreAppsLiveShape(t *testing.T) {
	out, isErr := runStore(t, storeFixtureLive, "")
	if isErr {
		t.Fatal(out)
	}
	if !strings.Contains(out, `"store_app_id":"petio","title":"Petio","category":"Media","tagline":"Request manager","port":"7777","installed":true`) ||
		!strings.Contains(out, `"store_app_id":"nextcloud","title":"Nextcloud DE"`) {
		t.Errorf("live shape: %s", out)
	}
	if _, isErr := runStore(t, `{"data":{"list":[{"title":"x"}]}}`, ""); !isErr {
		t.Error("entry without id should error")
	}
}

func runStore(t *testing.T, raw, query string) (string, bool) {
	t.Helper()
	r, _, _ := storeApps([]byte(raw), query)
	return resultText(t, r), r.IsError
}

func TestStoreAppsAllSortedAndFlags(t *testing.T) {
	out, isErr := runStore(t, storeFixture, "")
	if isErr {
		t.Fatal(out)
	}
	if !(strings.Index(out, "nextcloud") < strings.Index(out, "petio") && strings.Index(out, "petio") < strings.Index(out, "zeta")) {
		t.Errorf("not sorted: %s", out)
	}
	if !strings.Contains(out, `"store_app_id":"petio","title":"Petio","category":"Media","tagline":"Request manager","port":"7777","installed":true`) {
		t.Errorf("petio entry: %s", out)
	}
	if !strings.Contains(out, `"title":"Nextcloud DE"`) || !strings.Contains(out, `"port":"80"`) {
		t.Errorf("fallback/port: %s", out)
	}
}

func TestStoreAppsQuery(t *testing.T) {
	out, _ := runStore(t, storeFixture, "PETIO")
	if !strings.Contains(out, `"petio"`) || !strings.Contains(out, `"zeta"`) || strings.Contains(out, "nextcloud") {
		t.Errorf("query: %s", out)
	}
}

func TestStoreAppsCap(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"data":{"list":{`)
	for i := 0; i < 105; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`"app` + string(rune('a'+i/26)) + string(rune('a'+i%26)) + `":{}`)
	}
	sb.WriteString(`}}}`)
	out, isErr := runStore(t, sb.String(), "")
	if isErr || !strings.Contains(out, "5 more, narrow with query/category") || strings.Count(out, "store_app_id") != 100 {
		t.Errorf("cap: %v %s", isErr, out)
	}
}

func TestStoreAppsUnexpectedShape(t *testing.T) {
	for _, raw := range []string{`{"data":[]}`, `{"foo":1}`, `{"data":{"apps":{}}}`, `{"data":{"list":"x"}}`, `nope`} {
		out, isErr := runStore(t, raw, "")
		if !isErr {
			t.Errorf("%s: want error, got %s", raw, out)
		}
	}
	out, _ := runStore(t, `{"data":{"apps":{}}}`, "")
	if !strings.Contains(out, "apps") {
		t.Errorf("keys missing: %s", out)
	}
}

func TestStoreAppsCategoryPassThrough(t *testing.T) {
	var got string
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		got = r.URL.RequestURI()
		w.Write([]byte(storeFixture))
	}))
	defer srv.Close()
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	addStore(s, c)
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
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_store_apps", Arguments: map[string]any{"category": "Media & TV", "query": "petio"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "/v2/app_management/apps?category=Media+%26+TV" || !strings.Contains(resultText(t, res), "petio") {
		t.Errorf("got %q %s", got, resultText(t, res))
	}
}

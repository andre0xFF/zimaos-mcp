package tools

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const liveContainers = `{"data":{"containers":{
 "web":{"ID":"abc","Name":"app-web-1","Image":"img:1","State":"running","Status":"Up 2 hours","Health":"healthy","ExitCode":0,"Created":1700000000,
  "Labels":{"icon":"http://x/i.png","com.docker.compose.project.working_dir":"/DATA/AppData/app"},"Mounts":["/DATA/secret"],"Networks":["n"],"Environment":{"TOKEN":"hunter2"}},
 "db":{"Name":"app-db-1","Image":"pg","State":"exited","Status":"Exited (1)","Health":"","ExitCode":1,"Created":1700000001}}}}`

func TestAppContainersAllowlist(t *testing.T) {
	r, _, _ := appContainers([]byte(liveContainers))
	got := resultText(t, r)
	if r.IsError {
		t.Fatal(got)
	}
	want := `{"containers":[{"service":"db","name":"app-db-1","image":"pg","state":"exited","status":"Exited (1)","health":"","exit_code":1,"created":1700000001},` +
		`{"service":"web","name":"app-web-1","image":"img:1","state":"running","status":"Up 2 hours","health":"healthy","exit_code":0,"created":1700000000}]}`
	if got != want {
		t.Errorf("got %s", got)
	}
	for _, leak := range []string{"hunter2", "/DATA", "icon", "Labels"} {
		if strings.Contains(got, leak) {
			t.Errorf("output leaks %q", leak)
		}
	}
}

func TestAppContainersBadShape(t *testing.T) {
	for _, body := range []string{`{"data":{}}`, `{"data":[]}`, `{}`, `nope`} {
		if r, _, _ := appContainers([]byte(body)); !r.IsError {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestAppContainersFixture(t *testing.T) {
	r, _, _ := appContainers(fixture(t, "app_containers"))
	if r.IsError || strings.Contains(resultText(t, r), `"state":""`) || !strings.Contains(resultText(t, r), `"state":"`) {
		t.Errorf("fixture not parsed: %s", resultText(t, r))
	}
}

func TestAppContainersTool(t *testing.T) {
	var got string
	c, srv := newClient(authed(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path
		w.Write([]byte(liveContainers))
	}))
	defer srv.Close()
	s := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	addContainers(s, c)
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
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_app_containers", Arguments: map[string]any{"name": "app"}})
	if err != nil || res.IsError || got != "/v2/app_management/compose/app/containers" {
		t.Fatalf("path %q err %v %s", got, err, resultText(t, res))
	}
	got = ""
	res, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "zimaos_app_containers", Arguments: map[string]any{"name": "../x"}})
	if !res.IsError || got != "" {
		t.Errorf("invalid name must fail before any request (path %q)", got)
	}
}

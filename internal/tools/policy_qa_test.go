package tools

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// OUTS-186/189: install tool behaviour around the compose policy.
// Malformed YAML and a missing top-level name are rejected before any write.
func TestInstallComposeMalformedNoPost(t *testing.T) {
	for _, y := range []string{": not yaml: [", "services:\n  a:\n    image: x\n", "name: Bad Name\n"} {
		var posts int32
		w, closeFn := newWriter(postCounter(&posts), time.Second)
		res, _, _ := w.installCompose(context.Background(), []byte(y), nil)
		closeFn()
		if !res.IsError || posts != 0 {
			t.Errorf("%q: isError=%v posts=%d", y, res.IsError, posts)
		}
	}
}

// installSeq serves an empty appgrid until the POST, then each status in seq in turn
// (the last one repeats); "-" means the app is not listed.
func installSeq(t *testing.T, timeout time.Duration, seq ...string) (string, bool, time.Duration) {
	t.Helper()
	var posted, i int32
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
		n := int(atomic.AddInt32(&i, 1)) - 1
		st := seq[min(n, len(seq)-1)]
		if st == "-" {
			rw.Write([]byte(`{"data":[]}`))
			return
		}
		rw.Write([]byte(`{"data":[{"name":"my-app","status":"` + st + `"}]}`))
	}), timeout)
	defer closeFn()
	start := time.Now()
	res, _, _ := w.install(context.Background(), []byte("name: my-app\n"), nil)
	return resultText(t, res), res.IsError, time.Since(start)
}

// OUTS-189: a failed or rolled-back install fails fast instead of timing out.
func TestInstallPollFailFast(t *testing.T) {
	msg, isErr, d := installSeq(t, 10*time.Second, "error")
	if !isErr || d > time.Second || strings.Contains(msg, "still in progress") || !strings.Contains(msg, `status "error" on 3 consecutive checks`) {
		t.Errorf("error status: isErr=%v d=%s %q", isErr, d, msg)
	}
	msg, isErr, d = installSeq(t, 10*time.Second, "installing", "-")
	if !isErr || d > time.Second || !strings.Contains(msg, "disappeared") || !strings.Contains(msg, `last status "installing"`) {
		t.Errorf("vanished: isErr=%v d=%s %q", isErr, d, msg)
	}
	msg, isErr, _ = installSeq(t, 10*time.Second, "exited", "exited", "running")
	if isErr || !strings.Contains(msg, "status: running") {
		t.Errorf("transient exited: isErr=%v %q", isErr, msg)
	}
	msg, isErr, _ = installSeq(t, 10*time.Second, "error", "running")
	if isErr || !strings.Contains(msg, "status: running") {
		t.Errorf("error once: isErr=%v %q", isErr, msg)
	}
	msg, isErr, _ = installSeq(t, 30*time.Millisecond, "pulling")
	if isErr || !strings.Contains(msg, "still in progress") || !strings.Contains(msg, `"pulling"`) {
		t.Errorf("unknown status: isErr=%v %q", isErr, msg)
	}
	msg, isErr, d = installSeq(t, 10*time.Second, "exited")
	if !isErr || d > time.Second || !strings.Contains(msg, `status "exited" on 3 consecutive checks`) {
		t.Errorf("sustained exited fails fast: isErr=%v d=%s %q", isErr, d, msg)
	}
	msg, isErr, _ = installSeq(t, 30*time.Millisecond, "-")
	if isErr || !strings.Contains(msg, "not yet listed") {
		t.Errorf("never listed: isErr=%v %q", isErr, msg)
	}
}

// With writes disabled, a client calling a write tool directly is refused
// and nothing reaches ZimaOS.
func TestWriteToolDirectCallRefusedWhenOff(t *testing.T) {
	var hits int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hits, 1) }))
	defer srv.Close()
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := NewServer(c, Options{}).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	for _, n := range []string{"zimaos_app_install_compose", "zimaos_app_install_store", "zimaos_app_remove", "zimaos_app_control"} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: n, Arguments: map[string]any{"name": "x", "action": "stop"}})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("%s accepted with writes off", n)
		}
	}
	if hits != 0 {
		t.Fatalf("%d requests reached ZimaOS", hits)
	}
}

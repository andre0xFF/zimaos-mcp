package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// OUTS-186: attempts to slip a forbidden setting past checkCompose.
func TestCheckComposeBypassAttempts(t *testing.T) {
	cases := []struct{ name, yaml, want string }{
		{"privileged yes", svc("    privileged: 'yes'\n"), "privileged: true"},
		{"privileged on", svc("    privileged: \"on\"\n"), "privileged: true"},
		{"privileged quoted True", svc("    privileged: \"True\"\n"), "privileged: true"},
		{"privileged interpolated default", svc("    privileged: ${PRIV:-true}\n"), "privileged: true"},
		{"privileged nested default", svc("    privileged: \"${P:-${Q:-true}}\"\n"), "privileged: true"},
		{"bind nested default", svc("    volumes:\n      - \"${A:-${B-/var/run/docker.sock}}:/s\"\n"), "docker.sock"},
		{"pid interpolated default", svc("    pid: ${P-host}\n"), "pid: host"},
		{"ipc interpolated default", svc("    ipc: \"${I:-host}\"\n"), "ipc: host"},
		{"netmode interpolated", svc("    network_mode: container:${C:-abc}\n"), "network_mode: container:abc"},
		{"bind interpolated root", svc("    volumes:\n      - ${ROOT:-/}:/host\n"), "bind mount of /"},
		{"bind interpolated sock", svc("    volumes:\n      - type: bind\n        source: ${S:-/var/run/docker.sock}\n        target: /s\n"), "docker.sock"},
		{"anchor merge key", "name: app\nx-base: &base\n  privileged: true\nservices:\n  web:\n    <<: *base\n    image: x\n", "privileged: true"},
		{"anchor alias list", "name: app\nx-caps: &caps [SYS_ADMIN]\nservices:\n  web:\n    image: x\n    cap_add: *caps\n", "cap_add"},
		{"long devices", svc("    devices:\n      - source: /dev/sda\n        target: /dev/sda\n"), "devices"},
		{"named volume bind root", "name: app\nservices:\n  web:\n    image: x\n    volumes: [hostroot:/h]\nvolumes:\n  hostroot:\n    driver_opts:\n      type: none\n      o: bind\n      device: /\n", `volume "hostroot": bind mount of /`},
		{"named volume rbind sock", "name: app\nservices:\n  web:\n    image: x\nvolumes:\n  s:\n    driver: local\n    driver_opts: {type: none, o: 'ro,rbind', device: /var/run/docker.sock}\n", "docker.sock"},
		{"service not a mapping", "name: app\nservices:\n  web: [privileged]\n", "must be a mapping"},
		{"services not a mapping", "name: app\nservices: [web]\n", "services: must be a mapping"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := checkCompose([]byte(c.yaml))
			if len(v) != 1 || !strings.Contains(v[0], c.want) {
				t.Fatalf("got %v, want one violation containing %q", v, c.want)
			}
		})
	}
}

func TestCheckComposeInterpolationAllows(t *testing.T) {
	ok := svc("    privileged: ${PRIV:-false}\n    environment:\n      PASS: $$notavar\n      X: ${UNSET:?required}\n"+
		"    volumes:\n      - ${DATA:-/DATA/app}:/data\n") +
		"volumes:\n  named:\n    driver_opts: {type: none, o: bind, device: /DATA/named}\n  plain:\n"
	if v := checkCompose([]byte(ok)); len(v) != 0 {
		t.Fatalf("clean compose rejected: %v", v)
	}
	for _, y := range []string{"name: app\n", "name: app\nservices:\n"} {
		if v := checkCompose([]byte(y)); len(v) != 0 {
			t.Errorf("%q rejected: %v", y, v)
		}
	}
}

func TestCheckComposeMultiService(t *testing.T) {
	y := "name: app\nservices:\n  db:\n    image: x\n    volumes: ['/root:/r']\n  ok:\n    image: x\n  web:\n    image: x\n    ipc: host\n    devices: ['/dev/x:/dev/x']\n"
	v := checkCompose([]byte(y))
	want := []string{`service "db": bind mount of /root (protected path /root)`, `service "web": ipc: host`, `service "web": devices is not allowed`}
	if strings.Join(v, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", v)
	}
}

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
	msg, isErr, _ = installSeq(t, 30*time.Millisecond, "exited")
	if isErr || !strings.Contains(msg, "still in progress") {
		t.Errorf("exited is not a failure until confirmed live: isErr=%v %q", isErr, msg)
	}
	msg, isErr, _ = installSeq(t, 30*time.Millisecond, "-")
	if isErr || !strings.Contains(msg, "not yet listed") {
		t.Errorf("never listed: isErr=%v %q", isErr, msg)
	}
}

// With ZIMAOS_ALLOW_WRITE unset, a client calling a write tool directly is refused
// and nothing reaches ZimaOS.
func TestWriteToolDirectCallRefusedWhenOff(t *testing.T) {
	t.Setenv("ZIMAOS_ALLOW_WRITE", "")
	var hits int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hits, 1) }))
	defer srv.Close()
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := buildServer(c).Connect(ctx, st, nil); err != nil {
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

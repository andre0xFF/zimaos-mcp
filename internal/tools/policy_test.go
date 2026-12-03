package tools

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const privCompose = "name: priv\nservices:\n  a:\n    image: x\n    privileged: true\n    volumes: ['/var/run/docker.sock:/s']\n"

func postCounter(posts *int32) http.Handler {
	return authed(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			atomic.AddInt32(posts, 1)
			rw.Write([]byte(`{}`))
		case r.URL.Path == appgridPath && atomic.LoadInt32(posts) == 0:
			rw.Write([]byte(`{"data":[]}`))
		case r.URL.Path == appgridPath:
			rw.Write([]byte(`{"data":[{"name":"priv","status":"running"}]}`))
		}
	})
}

// OUTS-189: each new path and hardening rule stops the install before any POST.
func TestInstallComposeNewRulesNeverPost(t *testing.T) {
	for _, body := range []string{
		"    volumes: ['/etc/shadow:/s:ro']\n",
		"    volumes: ['/var:/v']\n",
		"    volumes: ['~/.ssh:/k']\n",
		"    volumes: ['../../etc:/e']\n",
		"    security_opt: ['seccomp:unconfined']\n",
		"    userns_mode: host\n",
		"    uts: host\n",
		"    cgroup: host\n",
	} {
		var posts int32
		w, closeFn := newWriter(postCounter(&posts), time.Second)
		y := "name: app\nservices:\n  web:\n    image: x\n" + body
		res, _, _ := w.installCompose(context.Background(), []byte(y), nil)
		closeFn()
		if !res.IsError || posts != 0 {
			t.Errorf("%q: isError=%v posts=%d", body, res.IsError, posts)
		}
	}
}

func TestInstallComposeRejectedNeverPosts(t *testing.T) {
	var posts int32
	w, closeFn := newWriter(postCounter(&posts), time.Second)
	defer closeFn()
	res, _, _ := w.installCompose(context.Background(), []byte(privCompose), nil)
	msg := resultText(t, res)
	if !res.IsError || posts != 0 {
		t.Fatalf("isError=%v posts=%d", res.IsError, posts)
	}
	for _, s := range []string{`service "a": privileged: true`, "docker.sock", "set ZIMAOS_ALLOW_PRIVILEGED=1 to bypass"} {
		if !strings.Contains(msg, s) {
			t.Errorf("missing %q in %q", s, msg)
		}
	}
	if !strings.HasSuffix(msg, "set ZIMAOS_ALLOW_PRIVILEGED=1 to bypass") {
		t.Errorf("message must end with bypass hint: %q", msg)
	}
}

func TestInstallComposeOverrideAllows(t *testing.T) {
	var posts int32
	w, closeFn := newWriter(postCounter(&posts), time.Second)
	defer closeFn()
	w.allowPrivileged = true
	res, _, _ := w.installCompose(context.Background(), []byte(privCompose), nil)
	if res.IsError || posts != 1 {
		t.Fatalf("isError=%v posts=%d %s", res.IsError, posts, resultText(t, res))
	}
}

func TestInstallStoreExemptFromPolicy(t *testing.T) {
	var posts int32
	h := authed(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/app_management/apps/s1/compose":
			rw.Write([]byte(privCompose))
		case r.Method == "POST":
			atomic.AddInt32(&posts, 1)
			rw.Write([]byte(`{}`))
		case posts == 0:
			rw.Write([]byte(`{"data":[]}`))
		default:
			rw.Write([]byte(`{"data":[{"name":"priv","status":"running"}]}`))
		}
	})
	w, closeFn := newWriter(h, time.Second)
	defer closeFn()
	res, _, _ := w.installStore(context.Background(), "s1", nil)
	if res.IsError || atomic.LoadInt32(&posts) != 1 {
		t.Fatalf("isError=%v posts=%d %s", res.IsError, posts, resultText(t, res))
	}
}

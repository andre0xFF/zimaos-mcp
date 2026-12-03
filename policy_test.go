package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func svc(body string) string {
	return "name: app\nservices:\n  web:\n    image: x\n" + body
}

func TestCheckComposeRejects(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"privileged", "    privileged: true\n", "privileged: true"},
		{"pid host", "    pid: host\n", "pid: host"},
		{"ipc host", "    ipc: host\n", "ipc: host"},
		{"cap_add", "    cap_add: [NET_ADMIN]\n", "cap_add"},
		{"devices", "    devices: ['/dev/sda:/dev/sda']\n", "devices"},
		{"volumes_from", "    volumes_from: [other]\n", "volumes_from"},
		{"netmode container", "    network_mode: container:abc\n", "network_mode: container:abc"},
		{"netmode service", "    network_mode: service:db\n", "network_mode: service:db"},
		{"short root", "    volumes:\n      - /:/host\n", "bind mount of /"},
		{"short etc ro", "    volumes:\n      - /etc:/e:ro\n", "bind mount of /etc"},
		{"short etc slash", "    volumes:\n      - /etc/:/e\n", "bind mount of /etc"},
		{"short root dir", "    volumes:\n      - /root:/r\n", "bind mount of /root"},
		{"short boot", "    volumes:\n      - /boot:/b\n", "bind mount of /boot"},
		{"short sock", "    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n", "docker.sock"},
		{"short sock dotdot", "    volumes:\n      - /var/run/../run/docker.sock:/s\n", "docker.sock"},
		{"long etc", "    volumes:\n      - type: bind\n        source: /etc\n        target: /e\n", "bind mount of /etc"},
		{"long sock", "    volumes:\n      - type: bind\n        source: /var/run/docker.sock\n        target: /s\n", "docker.sock"},
		{"short var run dir", "    volumes:\n      - /var/run:/vr\n", "bind mount of /var/run"},
		{"long run dir", "    volumes:\n      - type: bind\n        source: /run/\n        target: /r\n", "bind mount of /run"},
		{"long root", "    volumes:\n      - type: bind\n        source: //\n        target: /h\n", "bind mount of /"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := checkCompose([]byte(svc(c.body)))
			if len(v) != 1 || !strings.HasPrefix(v[0], `service "web": `) || !strings.Contains(v[0], c.want) {
				t.Fatalf("got %v, want one violation containing %q", v, c.want)
			}
		})
	}
}

// OUTS-189: protected trees match by path, parent directories that contain them are
// rejected too, and confinement-weakening options are refused.
func TestCheckComposeRejectsHardening(t *testing.T) {
	bind := func(src string) string { return "    volumes:\n      - " + src + ":/x\n" }
	long := func(src string) string {
		return "    volumes:\n      - type: bind\n        source: " + src + "\n        target: /x\n"
	}
	cases := []struct{ name, body, want string }{
		{"etc sub", bind("/etc/foo"), "protected path /etc"},
		{"ssh", bind("/root/.ssh"), "protected path /root"},
		{"shadow", bind("/etc/shadow"), "protected path /etc"},
		{"sudoers", bind("/etc/sudoers.d"), "protected path /etc"},
		{"grub", bind("/boot/grub"), "protected path /boot"},
		{"proc", bind("/proc"), "protected path /proc"},
		{"cgroup fs", bind("/sys/fs/cgroup"), "protected path /sys"},
		{"dev", bind("/dev/sda"), "protected path /dev"},
		{"docker lib", bind("/var/lib/docker"), "protected path /var/lib/docker"},
		{"containerd sock", bind("/run/containerd/containerd.sock"), "protected path /run"},
		{"var", bind("/var"), "contains protected path /var/run"},
		{"var lib", bind("/var/lib"), "contains protected path /var/lib/docker"},
		{"usr bin", bind("/usr/bin"), "protected path /usr"},
		{"tilde", bind("~"), "home of the root user"},
		{"tilde ssh", bind("~/.ssh"), "home of the root user"},
		{"dotdot", bind("../../etc"), "escapes the project directory"},
		{"dot dotdot", bind("./a/../../x"), "escapes the project directory"},
		{"long shadow", long("/etc/shadow"), "protected path /etc"},
		{"long var", long("/var"), "contains protected path"},
		{"long tilde", long("~/.ssh"), "home of the root user"},
		{"long dotdot", long("../x"), "escapes the project directory"},
		{"interp", bind("${H:-/root}/.ssh"), "protected path /root"},
		{"seccomp colon", "    security_opt: ['seccomp:unconfined']\n", "security_opt: seccomp:unconfined"},
		{"seccomp eq", "    security_opt: ['seccomp=unconfined']\n", "security_opt: seccomp=unconfined"},
		{"apparmor", "    security_opt: ['apparmor:unconfined']\n", "apparmor:unconfined"},
		{"label", "    security_opt: ['label:disable']\n", "label:disable"},
		{"seccomp profile", "    security_opt: ['seccomp:/p.json']\n", "seccomp:/p.json"},
		{"security_opt interp", "    security_opt: ['${X:-seccomp:unconfined}']\n", "seccomp:unconfined"},
		{"security_opt scalar", "    security_opt: seccomp:unconfined\n", "security_opt: must be a list"},
		{"userns", "    userns_mode: host\n", "userns_mode: host"},
		{"uts", "    uts: host\n", "uts: host"},
		{"cgroup", "    cgroup: host\n", "cgroup: host"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := checkCompose([]byte(svc(c.body)))
			if len(v) != 1 || !strings.HasPrefix(v[0], `service "web": `) || !strings.Contains(v[0], c.want) {
				t.Fatalf("got %v, want one violation containing %q", v, c.want)
			}
		})
	}
	v := checkCompose([]byte(svc("") + "volumes:\n  n:\n    driver_opts: {type: none, o: bind, device: /etc/ssh}\n"))
	if len(v) != 1 || v[0] != `volume "n": bind mount of /etc/ssh (protected path /etc)` {
		t.Fatalf("named volume: %v", v)
	}
}

func TestCheckComposeAllowsHardening(t *testing.T) {
	ok := svc("    network_mode: host\n    security_opt: ['no-new-privileges:true', no-new-privileges]\n" +
		"    volumes:\n      - /etc/localtime:/etc/localtime:ro\n      - /etc/timezone:/etc/timezone:ro\n" +
		"      - /usr/share/zoneinfo:/usr/share/zoneinfo:ro\n      - /DATA/AppData/x:/a\n      - /media/disk:/m\n" +
		"      - /mnt/x:/n\n      - /etcetera:/e\n      - /variable:/v\n      - ./data:/d\n      - ./a/../b:/b\n      - named:/c\n")
	if v := checkCompose([]byte(ok)); len(v) != 0 {
		t.Fatalf("clean compose rejected: %v", v)
	}
}

func TestCheckComposeAllows(t *testing.T) {
	ok := svc("    network_mode: host\n    privileged: false\n    pid: bridge\n    cap_add: []\n" +
		"    volumes:\n      - /DATA/app:/data\n      - /etc/localtime:/etc/localtime:ro\n      - named:/n\n      - ./rel:/r\n" +
		"      - type: bind\n        source: /DATA/x\n        target: /x\n      - type: volume\n        source: /\n        target: /y\n")
	if v := checkCompose([]byte(ok)); len(v) != 0 {
		t.Fatalf("clean compose rejected: %v", v)
	}
	if v := checkCompose([]byte(": not yaml: [")); v != nil {
		t.Fatalf("unparseable: %v", v)
	}
}

func TestCheckComposeListsAll(t *testing.T) {
	y := "name: app\nservices:\n  b:\n    image: x\n    pid: host\n  a:\n    image: x\n    privileged: true\n    volumes: ['/:/h']\n"
	v := checkCompose([]byte(y))
	want := []string{`service "a": privileged: true`, `service "a": bind mount of / (contains protected path /etc)`, `service "b": pid: host`}
	if strings.Join(v, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", v)
	}
}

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
		res, _, _ := w.installCompose(context.Background(), []byte(svc(body)), nil)
		closeFn()
		if !res.IsError || posts != 0 {
			t.Errorf("%q: isError=%v posts=%d", body, res.IsError, posts)
		}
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

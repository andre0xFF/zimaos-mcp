package compose

import (
	"strings"
	"testing"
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
			v := Check([]byte(svc(c.body)))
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
			v := Check([]byte(svc(c.body)))
			if len(v) != 1 || !strings.HasPrefix(v[0], `service "web": `) || !strings.Contains(v[0], c.want) {
				t.Fatalf("got %v, want one violation containing %q", v, c.want)
			}
		})
	}
	v := Check([]byte(svc("") + "volumes:\n  n:\n    driver_opts: {type: none, o: bind, device: /etc/ssh}\n"))
	if len(v) != 1 || v[0] != `volume "n": bind mount of /etc/ssh (protected path /etc)` {
		t.Fatalf("named volume: %v", v)
	}
}

func TestCheckComposeAllowsHardening(t *testing.T) {
	ok := svc("    network_mode: host\n    security_opt: ['no-new-privileges:true', no-new-privileges]\n" +
		"    volumes:\n      - /etc/localtime:/etc/localtime:ro\n      - /etc/timezone:/etc/timezone:ro\n" +
		"      - /usr/share/zoneinfo:/usr/share/zoneinfo:ro\n      - /DATA/AppData/x:/a\n      - /media/disk:/m\n" +
		"      - /mnt/x:/n\n      - /etcetera:/e\n      - /variable:/v\n      - ./data:/d\n      - ./a/../b:/b\n      - named:/c\n")
	if v := Check([]byte(ok)); len(v) != 0 {
		t.Fatalf("clean compose rejected: %v", v)
	}
}

func TestCheckComposeAllows(t *testing.T) {
	ok := svc("    network_mode: host\n    privileged: false\n    pid: bridge\n    cap_add: []\n" +
		"    volumes:\n      - /DATA/app:/data\n      - /etc/localtime:/etc/localtime:ro\n      - named:/n\n      - ./rel:/r\n" +
		"      - type: bind\n        source: /DATA/x\n        target: /x\n      - type: volume\n        source: /\n        target: /y\n")
	if v := Check([]byte(ok)); len(v) != 0 {
		t.Fatalf("clean compose rejected: %v", v)
	}
	if v := Check([]byte(": not yaml: [")); v != nil {
		t.Fatalf("unparseable: %v", v)
	}
}

func TestCheckComposeListsAll(t *testing.T) {
	y := "name: app\nservices:\n  b:\n    image: x\n    pid: host\n  a:\n    image: x\n    privileged: true\n    volumes: ['/:/h']\n"
	v := Check([]byte(y))
	want := []string{`service "a": privileged: true`, `service "a": bind mount of / (contains protected path /etc)`, `service "b": pid: host`}
	if strings.Join(v, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", v)
	}
}

// OUTS-186: attempts to slip a forbidden setting past Check.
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
			v := Check([]byte(c.yaml))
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
	if v := Check([]byte(ok)); len(v) != 0 {
		t.Fatalf("clean compose rejected: %v", v)
	}
	for _, y := range []string{"name: app\n", "name: app\nservices:\n"} {
		if v := Check([]byte(y)); len(v) != 0 {
			t.Errorf("%q rejected: %v", y, v)
		}
	}
}

func TestCheckComposeMultiService(t *testing.T) {
	y := "name: app\nservices:\n  db:\n    image: x\n    volumes: ['/root:/r']\n  ok:\n    image: x\n  web:\n    image: x\n    ipc: host\n    devices: ['/dev/x:/dev/x']\n"
	v := Check([]byte(y))
	want := []string{`service "db": bind mount of /root (protected path /root)`, `service "web": ipc: host`, `service "web": devices is not allowed`}
	if strings.Join(v, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", v)
	}
}

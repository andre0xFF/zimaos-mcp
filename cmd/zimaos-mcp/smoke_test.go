package main

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// runSmoke runs smoke.sh against the QA binary with a clean environment plus env.
func runSmoke(t *testing.T, env ...string) (string, int) {
	t.Helper()
	for _, tool := range []string{"jq", "sh", "mkfifo"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	cmd := exec.Command("sh", filepath.Join(repoRoot, "smoke.sh"), qaBinary(t))
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "SMOKE_TIMEOUT=20"}, env...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func smokeEnv(url string) []string {
	return []string{"ZIMAOS_URL=" + url, "ZIMAOS_USERNAME=" + qaUser, "ZIMAOS_PASSWORD=" + qaPass}
}

func assertNoSecrets(t *testing.T, out, url string) {
	t.Helper()
	for _, s := range []string{qaPass, qaUser, qaToken, url} {
		if s != "" && strings.Contains(out, s) {
			t.Errorf("smoke output leaks %q:\n%s", s, out)
		}
	}
}

func TestSmokeHealthy(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	out, code := runSmoke(t, smokeEnv(srv.URL)...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, n := range []string{"zimaos_system_hardware", "zimaos_apps", "zimaos_version", "zimaos_store_apps"} {
		if !strings.Contains(out, n) {
			t.Errorf("output lacks %s:\n%s", n, out)
		}
	}
	if strings.Contains(out, "zimaos_api_get") {
		t.Errorf("zimaos_api_get needs a path and must not be called:\n%s", out)
	}
	assertNoSecrets(t, out, srv.URL)
}

func TestSmokeFailsOnToolError(t *testing.T) {
	srv := fakeZima(map[string]http.HandlerFunc{
		"/v2/local_storage/raid": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) },
	})
	defer srv.Close()
	out, code := runSmoke(t, smokeEnv(srv.URL)...)
	if code == 0 {
		t.Fatalf("want non-zero exit:\n%s", out)
	}
	if !strings.Contains(out, "FAIL zimaos_raid") {
		t.Errorf("output must name the failing tool:\n%s", out)
	}
	assertNoSecrets(t, out, srv.URL)
}

func TestSmokeIgnoresCallerWriteSwitch(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	out, code := runSmoke(t, append(smokeEnv(srv.URL), "ZIMAOS_ALLOW_WRITE=1", "ZIMAOS_ALLOW_RAW_GET=1", "ZIMAOS_ALLOW_PRIVILEGED=1")...)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, n := range []string{"zimaos_app_install_store", "zimaos_app_remove", "zimaos_app_control", "zimaos_api_get"} {
		if strings.Contains(out, n) {
			t.Errorf("write/raw tool %s appears although smoke must run read-only:\n%s", n, out)
		}
	}
	assertNoSecrets(t, out, srv.URL)
}

func TestSmokeMissingCredentials(t *testing.T) {
	srv := fakeZima(nil)
	defer srv.Close()
	out, code := runSmoke(t, "ZIMAOS_URL="+srv.URL, "ZIMAOS_USERNAME="+qaUser)
	if code == 0 || !strings.Contains(out, "ZIMAOS_PASSWORD") {
		t.Fatalf("want non-zero exit naming ZIMAOS_PASSWORD, got %d:\n%s", code, out)
	}
	assertNoSecrets(t, out, srv.URL)
}

// dev-check must reach the live canary only when confirm is set.
func TestDevCheckCanaryIsConditionalOnConfirm(t *testing.T) {
	m := regexp.MustCompile(`(?ms)^dev-check[^:\n]*:([^\n]*)\n((?:[ \t]+[^\n]*\n?)*)`).FindStringSubmatch(readFile(t, "justfile"))
	if m == nil {
		t.Fatal("justfile has no dev-check recipe")
	}
	if strings.Contains(m[1], "canary") {
		t.Errorf("dev-check depends on the canary unconditionally: %s", m[1])
	}
	for _, l := range strings.Split(m[2], "\n") {
		if strings.Contains(l, "canary") && !strings.Contains(l, `[ -n "{{ confirm }}" ]`) {
			t.Errorf("dev-check line runs the canary without a CONFIRM guard: %s", l)
		}
	}
	wfs, _ := filepath.Glob(filepath.Join(repoRoot, ".github/workflows/*.y*ml"))
	for _, p := range wfs {
		b, _ := os.ReadFile(p)
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "dev-check") && strings.Contains(l, "CONFIRM") {
				t.Errorf("%s runs dev-check with CONFIRM: %s", p, l)
			}
		}
	}
}

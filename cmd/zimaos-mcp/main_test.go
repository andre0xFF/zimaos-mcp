package main

import (
	"log/slog"

	"bytes"
	"github.com/andre0xFF/zimaos-mcp/internal/tools"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestHandleFlagsVersion(t *testing.T) {
	var b strings.Builder
	exit, err := handleFlags([]string{"-version"}, &b)
	if !exit || err != nil || b.String() != version+"\n" {
		t.Fatalf("exit=%v err=%v out=%q", exit, err, b.String())
	}
	if exit, _ := handleFlags(nil, &b); exit {
		t.Fatal("no flags should not exit")
	}
	if _, err := handleFlags([]string{"-bogus"}, &b); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestBuildInjectsVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "zimaos-mcp")
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version=1.2.3-test", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "-version").Output() // no ZIMAOS_* env needed
	if err != nil || strings.TrimSpace(string(out)) != "1.2.3-test" {
		t.Fatalf("err=%v out=%q", err, out)
	}
}

func TestMissingConfig(t *testing.T) {
	if m := missingConfig("x", "u", "p"); len(m) != 0 {
		t.Fatalf("got %v", m)
	}
	if m := strings.Join(missingConfig("", "", ""), ","); m != "ZIMAOS_URL,ZIMAOS_USERNAME,ZIMAOS_PASSWORD" {
		t.Fatalf("got %s", m)
	}
}

func TestHTTPFirstRunWithMissingConfiguration(t *testing.T) {
	binary := buildTestBinary(t)
	tests := []struct {
		name    string
		env     map[string]string
		missing string
	}{
		{name: "all unset", env: map[string]string{}, missing: "ZIMAOS_URL, ZIMAOS_USERNAME, ZIMAOS_PASSWORD"},
		{name: "URL only", env: map[string]string{"ZIMAOS_URL": "http://url-marker.invalid"}, missing: "ZIMAOS_USERNAME, ZIMAOS_PASSWORD"},
		{name: "password only", env: map[string]string{"ZIMAOS_PASSWORD": "password-marker"}, missing: "ZIMAOS_URL, ZIMAOS_USERNAME"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			process := startHTTPTestProcess(t, binary, tt.env)
			resp, err := http.Get("http://" + process.addr + "/healthz")
			if err != nil {
				t.Fatal(err)
			}
			body := readResponse(t, resp)
			want := "not configured: missing " + tt.missing + "\n"
			if resp.StatusCode != http.StatusOK || string(body) != want {
				t.Fatalf("/healthz: status=%d body=%q; want status=200 body=%q", resp.StatusCode, body, want)
			}
			for _, secret := range []string{"url-marker.invalid", "password-marker"} {
				if strings.Contains(string(body), secret) {
					t.Errorf("/healthz leaked config value %q", secret)
				}
			}
			resp, err = http.Get("http://" + process.addr + "/mcp")
			if err != nil {
				t.Fatal(err)
			}
			body = readResponse(t, resp)
			if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(string(body)) != strings.TrimSuffix(want, "\n") {
				t.Fatalf("/mcp: status=%d body=%q; want 503 and missing-config message", resp.StatusCode, body)
			}
			process.stop(t)
			for _, secret := range []string{"url-marker.invalid", "password-marker"} {
				if strings.Contains(process.output.String(), secret) {
					t.Errorf("logs leaked config value %q: %s", secret, process.output.String())
				}
			}
		})
	}
}

func TestHTTPConfiguredModeAuthAndSIGTERM(t *testing.T) {
	binary := buildTestBinary(t)
	secrets := []string{"url-marker.invalid", "username-marker", "password-marker", "token-marker", "compose-env-marker"}
	process := startHTTPTestProcess(t, binary, map[string]string{
		"ZIMAOS_URL":         "http://" + secrets[0],
		"ZIMAOS_USERNAME":    secrets[1],
		"ZIMAOS_PASSWORD":    secrets[2],
		"ZIMAOS_MCP_TOKEN":   secrets[3],
		"ZIMAOS_MCP_LISTEN":  "127.0.0.1:0",
		"COMPOSE_ENV_MARKER": secrets[4],
	})
	resp, err := http.Get("http://" + process.addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body := readResponse(t, resp)
	if resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Fatalf("/healthz: status=%d body=%q", resp.StatusCode, body)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+process.addr+"/mcp", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	requestToken := "request-token-marker"
	req.Header.Set("Authorization", "Bearer "+requestToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body = readResponse(t, resp)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/mcp with wrong bearer token: status=%d, want 401", resp.StatusCode)
	}
	if strings.Contains(string(body), requestToken) {
		t.Fatalf("unauthorized response leaked request token: %q", body)
	}
	process.stop(t)
	for _, secret := range append(secrets, requestToken) {
		if strings.Contains(process.output.String(), secret) {
			t.Errorf("logs leaked secret %q: %s", secret, process.output.String())
		}
	}
}

type httpTestProcess struct {
	cmd      *exec.Cmd
	done     chan error
	addr     string
	output   synchronizedBuffer
	finished bool
}

type synchronizedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func buildTestBinary(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "zimaos-mcp")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build server: %v\n%s", err, output)
	}
	return binary
}

func startHTTPTestProcess(t *testing.T, binary string, values map[string]string) *httpTestProcess {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	env := make([]string, 0, len(os.Environ())+len(values)+1)
	overridden := map[string]bool{
		"ZIMAOS_URL": true, "ZIMAOS_USERNAME": true,
		"ZIMAOS_PASSWORD": true, "ZIMAOS_MCP_LISTEN": true, "ZIMAOS_MCP_TOKEN": true,
		"COMPOSE_ENV_MARKER": true,
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !overridden[key] {
			env = append(env, entry)
		}
	}
	env = append(env, "ZIMAOS_MCP_LISTEN="+addr)
	for key, value := range values {
		if key != "ZIMAOS_MCP_LISTEN" {
			env = append(env, key+"="+value)
		}
	}

	process := &httpTestProcess{addr: addr}
	process.cmd = exec.Command(binary)
	process.cmd.Env = env
	process.cmd.Stdout = &process.output
	process.cmd.Stderr = &process.output
	if err := process.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	process.done = make(chan error, 1)
	go func() { process.done <- process.cmd.Wait() }()
	t.Cleanup(func() {
		if !process.finished {
			_ = process.cmd.Process.Kill()
			<-process.done
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			return process
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("HTTP subprocess did not start: %s", process.output.String())
	return nil
}

func (p *httpTestProcess) stop(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatalf("HTTP subprocess exited with %v: %s", err, p.output.String())
		}
		p.finished = true
	case <-time.After(12 * time.Second):
		t.Fatalf("HTTP subprocess did not stop after SIGTERM: %s", p.output.String())
	}
}

func readResponse(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestComposeModeFromEnv(t *testing.T) {
	for in, want := range map[string]tools.ComposeMode{
		"": tools.ComposeOff, "off": tools.ComposeOff, "OFF": tools.ComposeOff,
		"redacted": tools.ComposeRedacted, " Full ": tools.ComposeFull, "bogus": tools.ComposeOff, "1": tools.ComposeOff,
	} {
		if got := composeModeFromEnv(in); got != want {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
}

func TestComposeModeFromEnvWarnsOnInvalidValue(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	composeModeFromEnv("bogus")
	if !strings.Contains(buf.String(), "invalid ZIMAOS_COMPOSE") {
		t.Errorf("no warning: %q", buf.String())
	}
	buf.Reset()
	composeModeFromEnv("full")
	if buf.Len() != 0 {
		t.Errorf("valid value warned: %q", buf.String())
	}
}

func TestFullComposeModeWarnsAtStartup(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	warnIfComposeFull(tools.ComposeRedacted)
	if buf.Len() != 0 {
		t.Fatalf("redacted warned: %q", buf.String())
	}
	warnIfComposeFull(tools.ComposeFull)
	if !strings.Contains(buf.String(), "compose secrets are exposed to MCP clients (ZIMAOS_COMPOSE=full)") {
		t.Fatalf("no warning: %q", buf.String())
	}
}

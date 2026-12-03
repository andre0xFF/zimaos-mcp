//go:build canary

package tools

// Live write canary (OUTS-200). Changes the live box: installs, stops, starts,
// restarts and removes a throwaway app. Run only via `make canary CONFIRM=<host>`.

import (
	"context"
	"flag"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

var (
	canaryConfirm = flag.String("canary.confirm", "", "host of ZIMAOS_URL; required, confirms you mean to change that box")
	canaryFailure = flag.Bool("canary.failure", false, "also run the failed-install scenario (installs a second app that exits)")
)

// liveWriter checks the confirm flag against ZIMAOS_URL before any request.
func liveWriter(t *testing.T) *writer {
	t.Helper()
	base := os.Getenv("ZIMAOS_URL")
	u, err := url.Parse(base)
	if base == "" || err != nil || u.Hostname() == "" {
		t.Fatal("ZIMAOS_URL is not set or invalid")
	}
	if *canaryConfirm == "" || *canaryConfirm != u.Hostname() {
		t.Fatalf("refusing: -canary.confirm=%q must equal the ZIMAOS_URL host %q", *canaryConfirm, u.Hostname())
	}
	if os.Getenv("ZIMAOS_USERNAME") == "" || os.Getenv("ZIMAOS_PASSWORD") == "" {
		t.Fatal("ZIMAOS_USERNAME and ZIMAOS_PASSWORD must be set")
	}
	c := zimaos.New(base, os.Getenv("ZIMAOS_USERNAME"), os.Getenv("ZIMAOS_PASSWORD"), nil)
	return &writer{c: c, timeout: ParseWriteTimeout(os.Getenv("ZIMAOS_WRITE_TIMEOUT")), pollEvery: 2 * time.Second}
}

func TestCanary(t *testing.T) {
	w := liveWriter(t)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if r, _, err := probeVersion(ctx, w.c); err == nil {
		t.Logf("box version: %s", resText(r))
	}
	t.Cleanup(func() {
		if err := canaryCleanupFunc(w, t.Logf, canaryHealthy)(); err != nil {
			t.Error(err)
		}
	})
	if err := runCanary(ctx, w, t.Logf); err != nil {
		t.Fatal(err)
	}
	if !*canaryFailure {
		return
	}
	t.Cleanup(func() {
		if err := canaryCleanupFunc(w, t.Logf, canaryExits)(); err != nil {
			t.Error(err)
		}
	})
	if err := runCanaryFailure(ctx, w, t.Logf); err != nil {
		t.Fatal(err)
	}
}

func TestCanaryCleanup(t *testing.T) {
	w := liveWriter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*w.timeout*time.Duration(len(canaryNames))+time.Minute)
	defer cancel()
	if err := cleanupCanaries(ctx, w, t.Logf); err != nil {
		t.Fatal(err)
	}
}

package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestSetupLogging(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)

	var b bytes.Buffer
	setupLogging(&b, "warn", "json")
	slog.Info("hidden")
	slog.Warn("shown", "k", "v")
	out := b.String()
	if strings.Contains(out, "hidden") || !strings.Contains(out, `"msg":"shown"`) {
		t.Fatalf("unexpected output %q", out)
	}

	b.Reset()
	setupLogging(&b, "bogus", "xml")
	if !strings.Contains(b.String(), "ZIMAOS_LOG_LEVEL") || !strings.Contains(b.String(), "ZIMAOS_LOG_FORMAT") {
		t.Fatalf("expected warnings, got %q", b.String())
	}
}

func TestLogPathStripsQuery(t *testing.T) {
	if got := logPath("/v1/x?secret=1"); got != "/v1/x" {
		t.Fatal(got)
	}
}

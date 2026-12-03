package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

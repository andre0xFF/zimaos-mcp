package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Packaging/docs QA (OUTS-187): the README, the store compose and the code
// must agree. Pure file checks; no network, no Docker.

// repoRoot is the module root relative to this package directory.
const repoRoot = "../.."

// readFile reads p, a path relative to the repository root.
func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// codeSource concatenates the non-test Go sources under cmd/ and internal/.
func codeSource(t *testing.T) string {
	t.Helper()
	var sb strings.Builder
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if n := d.Name(); !d.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				sb.Write(b)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return sb.String()
}

func uniq(re *regexp.Regexp, s string) map[string]bool {
	out := map[string]bool{}
	for _, m := range re.FindAllString(s, -1) {
		out[m] = true
	}
	return out
}

func TestREADMEDocumentsEveryEnvVarAndTool(t *testing.T) {
	readme, code := readFile(t, "README.md"), codeSource(t)
	for v := range uniq(regexp.MustCompile(`ZIMAOS_[A-Z_]+`), code) {
		if !strings.Contains(readme, v) {
			t.Errorf("env var %s is read by the code but not in README.md", v)
		}
	}
	for n := range uniq(regexp.MustCompile(`zimaos_[a-z_]+`), code) {
		if strings.Contains(n, "_") && !strings.Contains(readme, n) {
			t.Errorf("tool %s is registered by the code but not in README.md", n)
		}
	}
}

func TestREADMEMentionsOnlyRealEnvVarsAndTools(t *testing.T) {
	readme, code := readFile(t, "README.md"), codeSource(t)
	for v := range uniq(regexp.MustCompile(`ZIMAOS_[A-Z_]+`), readme) {
		if !strings.Contains(code, v) {
			t.Errorf("README.md documents env var %s, which the code never reads", v)
		}
	}
	for n := range uniq(regexp.MustCompile("`zimaos_[a-z_]+"), readme) {
		if !strings.Contains(code, `"`+strings.TrimPrefix(n, "`")+`"`) {
			t.Errorf("README.md documents tool %s, which the code does not register", n)
		}
	}
}

// A shell line continuation must end the line: `\   # comment` breaks the
// copy-pasted command (the comment swallows the continuation).
func TestREADMEShellSnippetsHaveNoTrailingCommentAfterContinuation(t *testing.T) {
	re := regexp.MustCompile(`\\[ \t]+#`)
	for i, l := range strings.Split(readFile(t, "README.md"), "\n") {
		if re.MatchString(l) {
			t.Errorf("README.md:%d: comment after line-continuation backslash breaks the snippet: %q", i+1, l)
		}
	}
}

type storeFile struct {
	Services map[string]struct {
		Image string         `yaml:"image"`
		Env   map[string]any `yaml:"environment"`
		X     struct {
			Envs []struct {
				Container   string            `yaml:"container"`
				Description map[string]string `yaml:"description"`
			} `yaml:"envs"`
		} `yaml:"x-casaos"`
	} `yaml:"services"`
	X struct {
		ID, Author, Developer, Version, Index, Main string
		PortMap                                     string `yaml:"port_map"`
		Title                                       map[string]string
		Architectures                               []string
	} `yaml:"x-casaos"`
}

func loadStoreCompose(t *testing.T) storeFile {
	t.Helper()
	var c storeFile
	if err := yaml.Unmarshal([]byte(readFile(t, "store/Apps/zimaos-mcp/docker-compose.yml")), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStoreComposeMetadata(t *testing.T) {
	c := loadStoreCompose(t)
	svc, ok := c.Services["zimaos-mcp"]
	if !ok {
		t.Fatal("service zimaos-mcp missing")
	}
	if !strings.HasSuffix(svc.Image, ":"+c.X.Version) {
		t.Errorf("image %q must be pinned to x-casaos.version %q", svc.Image, c.X.Version)
	}
	if c.X.Author == "" || c.X.Developer == "" || c.X.ID == "" || c.X.Title["en_US"] == "" {
		t.Errorf("author/developer/id/title must be set: %+v", c.X)
	}
	if c.X.Index != "/healthz" || c.X.PortMap != "8080" {
		t.Errorf("index/port_map = %q/%q, want /healthz and 8080", c.X.Index, c.X.PortMap)
	}
	if len(c.X.Architectures) != 2 {
		t.Errorf("architectures = %v, want amd64+arm64", c.X.Architectures)
	}
}

func TestStoreComposeEnvFieldsLabelledAndEmpty(t *testing.T) {
	svc := loadStoreCompose(t).Services["zimaos-mcp"]
	labelled := map[string]bool{}
	for _, e := range svc.X.Envs {
		labelled[e.Container] = true
		if e.Description["en_US"] == "" {
			t.Errorf("env %s has no en_US description", e.Container)
		}
	}
	for _, must := range []string{"ZIMAOS_URL", "ZIMAOS_USERNAME", "ZIMAOS_PASSWORD"} {
		if _, ok := svc.Env[must]; !ok || !labelled[must] {
			t.Errorf("%s must be an environment entry and labelled in x-casaos.envs", must)
		}
	}
	code := codeSource(t)
	for k, v := range svc.Env {
		if s, _ := v.(string); s != "" {
			t.Errorf("env %s ships a value; the store compose must ship empty fields (never commit values)", k)
		}
		if !labelled[k] {
			t.Errorf("env %s has no x-casaos.envs label", k)
		}
		if !strings.Contains(code, k) {
			t.Errorf("env %s is not read by the code", k)
		}
	}
	for k := range labelled {
		if _, ok := svc.Env[k]; !ok {
			t.Errorf("x-casaos.envs labels %s, which is not in environment", k)
		}
	}
}

func TestDockerfileHardening(t *testing.T) {
	d := readFile(t, "Dockerfile")
	for _, want := range []string{"USER app", "HEALTHCHECK", "/healthz", "-X main.version=${VERSION}", "CGO_ENABLED=0"} {
		if !strings.Contains(d, want) {
			t.Errorf("Dockerfile lacks %q", want)
		}
	}
	if regexp.MustCompile(`(?mi)^\s*(ENV|ARG)\s+\S*(PASSWORD|TOKEN|USERNAME)`).MatchString(d) {
		t.Error("Dockerfile must not bake credentials into ENV/ARG")
	}
	if !strings.Contains(readFile(t, ".dockerignore"), ".git") {
		t.Error(".dockerignore must exclude .git")
	}
}

// The live write canary (OUTS-200) changes the live box: it must never run from
// `just test` or CI. `go vet -tags canary` is the one allowed mention.
func TestCanaryNeverRunsAutomatically(t *testing.T) {
	mk := readFile(t, "justfile")
	recipe := regexp.MustCompile(`(?ms)^test:[^\n]*\n((?:[ \t]+[^\n]*\n?)*)`).FindStringSubmatch(mk)
	if recipe == nil {
		t.Fatal("justfile has no test recipe")
	}
	check := func(where, s string) {
		for line := range strings.SplitSeq(s, "\n") {
			l := strings.TrimSpace(line)
			if strings.Contains(l, "go vet -tags canary") {
				continue
			}
			if strings.Contains(l, "-tags canary") || strings.Contains(l, "just canary") || strings.Contains(l, "canary.confirm") {
				t.Errorf("%s runs the live canary: %s", where, l)
			}
		}
	}
	check("justfile test recipe", recipe[1])
	wfs, err := filepath.Glob(filepath.Join(repoRoot, ".github/workflows/*.y*ml"))
	if err != nil || len(wfs) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	for _, p := range wfs {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		check(p, string(b))
	}
}

func TestREADMECompatibilityMatchesRecordedVersion(t *testing.T) {
	ver := strings.TrimSpace(readFile(t, "internal/tools/testdata/contract/zimaos-version.txt"))
	want := "Compatibility: tested against ZimaOS " + ver + "."
	if !strings.Contains(readFile(t, "README.md"), want) {
		t.Errorf("README.md must contain the line %q", want)
	}
}

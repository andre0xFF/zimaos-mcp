package main

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// bypassHint ends every policy rejection and names the override.
const bypassHint = "set ZIMAOS_ALLOW_PRIVILEGED=1 to bypass"

// forbiddenBindSources are host paths that must not be bind-mounted (after path.Clean).
var forbiddenBindSources = map[string]bool{
	"/":                    true,
	"/etc":                 true,
	"/root":                true,
	"/boot":                true,
	"/var/run/docker.sock": true,
	"/run/docker.sock":     true, // /var/run is a symlink to /run
	"/var/run":             true, // parent dirs expose docker.sock
	"/run":                 true,
}

// checkCompose returns one message per policy violation, formatted `service "x": <rule>`,
// sorted by service name. A compose that cannot be parsed yields no violations here;
// the caller's own YAML validation reports that.
func checkCompose(composeYAML []byte) []string {
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil
	}
	names := make([]string, 0, len(doc.Services))
	for n := range doc.Services {
		names = append(names, n)
	}
	sort.Strings(names)

	var out []string
	for _, n := range names {
		for _, rule := range serviceViolations(doc.Services[n]) {
			out = append(out, fmt.Sprintf("service %q: %s", n, rule))
		}
	}
	return out
}

func serviceViolations(svc map[string]any) []string {
	var v []string
	if isTrue(svc["privileged"]) {
		v = append(v, "privileged: true")
	}
	if s, _ := svc["pid"].(string); s == "host" {
		v = append(v, "pid: host")
	}
	if s, _ := svc["ipc"].(string); s == "host" {
		v = append(v, "ipc: host")
	}
	for _, k := range []string{"cap_add", "devices", "volumes_from"} {
		if l, ok := svc[k].([]any); ok && len(l) > 0 {
			v = append(v, k+" is not allowed")
		}
	}
	if s, _ := svc["network_mode"].(string); strings.HasPrefix(s, "container:") || strings.HasPrefix(s, "service:") {
		v = append(v, "network_mode: "+s)
	}
	if vols, ok := svc["volumes"].([]any); ok {
		for _, e := range vols {
			if src, ok := bindSource(e); ok && forbiddenBindSources[path.Clean(src)] {
				v = append(v, fmt.Sprintf("bind mount of %s", path.Clean(src)))
			}
		}
	}
	return v
}

func isTrue(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(x, "true")
	}
	return false
}

// bindSource extracts the host source of an absolute-path bind mount, from short
// (`/src:/dst[:mode]`) or long (`type: bind, source: /src`) syntax.
func bindSource(e any) (string, bool) {
	switch x := e.(type) {
	case string:
		src, _, found := strings.Cut(x, ":")
		if found && strings.HasPrefix(src, "/") {
			return src, true
		}
	case map[string]any:
		if t, _ := x["type"].(string); t == "bind" {
			if src, _ := x["source"].(string); strings.HasPrefix(src, "/") {
				return src, true
			}
		}
	}
	return "", false
}

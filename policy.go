package main

import (
	"fmt"
	"path"
	"regexp"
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

// checkCompose returns one message per policy violation, formatted `service "x": <rule>`
// (sorted by service name), then `volume "x": <rule>` for top-level named volumes.
// Compose variables (${VAR:-default}) are expanded with an empty environment first,
// as compose would on a host without those variables, so defaults cannot hide a
// forbidden value. A compose that cannot be parsed yields no violations here;
// the caller's own YAML validation reports that. A compose that parses but whose
// services or volumes are not mappings is rejected, since it cannot be checked.
func checkCompose(composeYAML []byte) []string {
	var doc map[string]any
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return nil
	}
	expanded, _ := interpolate(doc).(map[string]any)

	var out []string
	services, ok := asMap(expanded["services"])
	if !ok {
		return []string{"services: must be a mapping"}
	}
	for _, n := range sortedKeys(services) {
		svc, ok := asMap(services[n])
		if !ok {
			out = append(out, fmt.Sprintf("service %q: must be a mapping", n))
			continue
		}
		for _, rule := range serviceViolations(svc) {
			out = append(out, fmt.Sprintf("service %q: %s", n, rule))
		}
	}
	volumes, ok := asMap(expanded["volumes"])
	if !ok {
		return append(out, "volumes: must be a mapping")
	}
	for _, n := range sortedKeys(volumes) {
		if src, ok := namedVolumeBindSource(volumes[n]); ok && forbiddenBindSources[path.Clean(src)] {
			out = append(out, fmt.Sprintf("volume %q: bind mount of %s", n, path.Clean(src)))
		}
	}
	return out
}

// asMap accepts a mapping or null (an empty section).
func asMap(v any) (map[string]any, bool) {
	if v == nil {
		return map[string]any{}, true
	}
	m, ok := v.(map[string]any)
	return m, ok
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// namedVolumeBindSource returns the host device of a local-driver named volume that
// is really a bind mount (driver_opts: {o: bind, device: /src}).
func namedVolumeBindSource(v any) (string, bool) {
	m, _ := v.(map[string]any)
	opts, _ := m["driver_opts"].(map[string]any)
	o, _ := opts["o"].(string)
	dev, _ := opts["device"].(string)
	for _, opt := range strings.Split(o, ",") {
		if opt = strings.TrimSpace(opt); (opt == "bind" || opt == "rbind") && strings.HasPrefix(dev, "/") {
			return dev, true
		}
	}
	return "", false
}

// varRE matches one innermost variable: its default contains no further ${...}.
var varRE = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])([^${}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// interpolate expands compose variables in every string with an empty environment:
// ${V:-d} and ${V-d} become d, ${V:+x} and plain $V/${V} become "", $$ becomes $.
// Nested defaults (${A:-${B:-x}}) are resolved innermost first.
func interpolate(v any) any {
	switch x := v.(type) {
	case string:
		const esc = "\x00"
		x = strings.ReplaceAll(x, "$$", esc)
		for {
			next := varRE.ReplaceAllStringFunc(x, func(m string) string {
				g := varRE.FindStringSubmatch(m)
				if g[2] == "-" || g[2] == ":-" {
					return g[3]
				}
				return ""
			})
			if next == x {
				break
			}
			x = next
		}
		return strings.ReplaceAll(x, esc, "$")
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = interpolate(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = interpolate(e)
		}
		return out
	}
	return v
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
		// Accept every spelling compose or YAML 1.1 loaders may treat as true.
		switch strings.ToLower(x) {
		case "true", "yes", "y", "on", "1":
			return true
		}
	case int:
		return x != 0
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

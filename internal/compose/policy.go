// Package compose holds the safety policy applied to user-supplied docker compose files.
package compose

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// BypassHint ends every policy rejection and names the override.
const BypassHint = "set ZIMAOS_ALLOW_PRIVILEGED=1 to bypass"

// protectedPaths are host trees that must not be bind-mounted: neither the path itself,
// anything under it, nor any parent directory that contains it (so "/" and "/var" fail).
// /run and /var/run cover docker.sock and containerd.sock.
var protectedPaths = []string{"/etc", "/root", "/boot", "/proc", "/sys", "/dev",
	"/run", "/var/run", "/var/lib/docker", "/var/lib/containerd",
	"/usr", "/bin", "/sbin", "/lib", "/lib64"}

// allowedBinds are exceptions inside protected trees (the path or anything under it):
// time-zone data, which apps commonly mount read-only.
var allowedBinds = []string{"/etc/localtime", "/etc/timezone", "/usr/share/zoneinfo"}

// under reports whether p is base or inside it (path-component aware: /etcetera is not under /etc).
func under(p, base string) bool {
	return p == base || base == "/" || strings.HasPrefix(p, base+"/")
}

// bindViolation returns "" if src may be bind-mounted, else the rule it breaks.
// Relative sources resolve from the app's project directory; ~ is root's home,
// as ZimaOS runs compose as root.
func bindViolation(src string) string {
	if strings.HasPrefix(src, "~") {
		return fmt.Sprintf("bind mount of %s (home of the root user)", src)
	}
	c := path.Clean(src)
	if !strings.HasPrefix(c, "/") {
		if c == ".." || strings.HasPrefix(c, "../") {
			return fmt.Sprintf("bind mount of %s (relative bind mount escapes the project directory)", src)
		}
		return ""
	}
	for _, a := range allowedBinds {
		if under(c, a) {
			return ""
		}
	}
	for _, p := range protectedPaths {
		if under(c, p) {
			return fmt.Sprintf("bind mount of %s (protected path %s)", c, p)
		}
	}
	for _, p := range protectedPaths {
		if under(p, c) {
			return fmt.Sprintf("bind mount of %s (contains protected path %s)", c, p)
		}
	}
	return ""
}

// allowedSecurityOpts are the only security_opt entries accepted; everything else
// (seccomp/apparmor unconfined, label:disable, custom profiles) weakens confinement.
var allowedSecurityOpts = map[string]bool{
	"no-new-privileges": true, "no-new-privileges:true": true, "no-new-privileges=true": true,
}

// Check returns one message per policy violation, formatted `service "x": <rule>`
// (sorted by service name), then `volume "x": <rule>` for top-level named volumes.
// Compose variables (${VAR:-default}) are expanded with an empty environment first,
// as compose would on a host without those variables, so defaults cannot hide a
// forbidden value. A compose that cannot be parsed yields no violations here;
// the caller's own YAML validation reports that. A compose that parses but whose
// services or volumes are not mappings is rejected, since it cannot be checked.
func Check(composeYAML []byte) []string {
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
		if src, ok := namedVolumeBindSource(volumes[n]); ok {
			if r := bindViolation(src); r != "" {
				out = append(out, fmt.Sprintf("volume %q: %s", n, r))
			}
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
	return slices.Sorted(maps.Keys(m))
}

// namedVolumeBindSource returns the host device of a local-driver named volume that
// is really a bind mount (driver_opts: {o: bind, device: /src}).
func namedVolumeBindSource(v any) (string, bool) {
	m, _ := v.(map[string]any)
	opts, _ := m["driver_opts"].(map[string]any)
	o, _ := opts["o"].(string)
	dev, _ := opts["device"].(string)
	for opt := range strings.SplitSeq(o, ",") {
		if opt = strings.TrimSpace(opt); (opt == "bind" || opt == "rbind") && dev != "" {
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
	for _, k := range []string{"ipc", "userns_mode", "uts", "cgroup"} {
		if s, _ := svc[k].(string); s == "host" {
			v = append(v, k+": host")
		}
	}
	if opts, ok := svc["security_opt"].([]any); ok {
		for _, o := range opts {
			if s, isStr := o.(string); !isStr || !allowedSecurityOpts[s] {
				v = append(v, fmt.Sprintf("security_opt: %v is not allowed", o))
			}
		}
	} else if svc["security_opt"] != nil {
		v = append(v, "security_opt: must be a list")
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
			if src, ok := bindSource(e); ok {
				if r := bindViolation(src); r != "" {
					v = append(v, r)
				}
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

// isBindPath reports whether a short-syntax source is a host path rather than a named
// volume: per the compose spec it starts with /, . or ~.
func isBindPath(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~")
}

// bindSource extracts the host source of a bind mount, from short
// (`src:/dst[:mode]`) or long (`type: bind, source: src`) syntax.
func bindSource(e any) (string, bool) {
	switch x := e.(type) {
	case string:
		src, _, found := strings.Cut(x, ":")
		if found && isBindPath(src) {
			return src, true
		}
	case map[string]any:
		if t, _ := x["type"].(string); t == "bind" {
			if src, _ := x["source"].(string); src != "" {
				return src, true
			}
		}
	}
	return "", false
}

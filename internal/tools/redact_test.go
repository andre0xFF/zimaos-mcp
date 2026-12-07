package tools

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

var placeholderRE = regexp.MustCompile(`^s\d+$`)

// Default-deny redaction for recorded fixtures: every string becomes s<N> and every
// number 0, except values under allowlisted keys. The allowlist is per endpoint.

// storeAllow is the only data kept verbatim in appgrid and store responses.
var storeAllow = setOf("status", "app_type", "scheme", "name", "store_app_id", "id", "category", "title", "tagline", "port_map", "port")

// storeAppAllow extends storeAllow with the descriptive fields of one store app.
var storeAppAllow = setOf("status", "app_type", "scheme", "name", "store_app_id", "id", "category", "title", "tagline", "port_map", "port",
	"description", "container", "image", "version", "author", "developer", "main")

// categoriesAllow keeps the public store category names and ids.
var categoriesAllow = setOf("id", "name", "description")

// appgridAllow is much narrower: names, ids, titles and ports of installed apps
// fingerprint the owner's server, and the repo is public. Only enum-like fields stay.
var appgridAllow = setOf("status", "app_type", "scheme")

// upgradableAllow keeps only enum-like fields; ids, titles and versions of installed apps
// fingerprint the owner's server.
var upgradableAllow = setOf("status", "type")

// fixtureAllow maps a contract key to its allowlist. Keys not listed are fully
// placeholdered (local_storage/*, sys/*, version, store compose).
var fixtureAllow = map[string]map[string]bool{
	"appgrid":          appgridAllow,
	"store_apps":       storeAllow,
	"store_app":        storeAppAllow,
	"store_categories": categoriesAllow,
	"upgradable":       upgradableAllow,
	"app_containers":   setOf("State", "Health"),
}

// storeListKeep caps data.list in the store fixture; the full catalogue (hundreds of
// apps) adds nothing to the parser tests. The pinned app is always kept.
// dataKeyedMaps are maps whose keys come from the live box rather than from the API's
// structure: app_containers keys its containers by the installed app's service name.
var dataKeyedMaps = setOf("containers")

const storeListKeep = 8

func setOf(ks ...string) map[string]bool {
	m := map[string]bool{}
	for _, k := range ks {
		m[k] = true
	}
	return m
}

// namer hands out stable placeholders: the same string always maps to the same s<N>.
type namer struct{ seen map[string]string }

func (n *namer) name(s string) string {
	if n.seen == nil {
		n.seen = map[string]string{}
	}
	if p, ok := n.seen[s]; ok {
		return p
	}
	p := fmt.Sprintf("s%d", len(n.seen)+1)
	n.seen[s] = p
	return p
}

// redact returns a redacted deep copy of a decoded JSON/YAML value. parent is the
// key of the enclosing field; array elements inherit it.
func redact(v any, parent string, allow map[string]bool, n *namer) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		if isLocalised(t) {
			en, _ := localisedEn(t)
			out[en] = redact(t[en], parent, allow, n) // the text is allowlisted via its field (title, tagline)
			return out
		}
		for k, c := range t {
			outKey := k
			if dataKeyedMaps[parent] {
				outKey = n.name(k)
			}
			if k == "environment" {
				out[outKey] = blankEnv(c)
				continue
			}
			out[outKey] = redact(c, k, allow, n)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, c := range t {
			out[i] = redact(c, parent, allow, n)
		}
		return out
	case string:
		if allow[parent] {
			return t
		}
		return n.name(t)
	case nil, bool:
		return t
	default:
		if allow[parent] {
			return t
		}
		return 0
	}
}

// blankEnv empties every compose environment value, keeping only variable names.
func blankEnv(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k := range t {
			out[k] = ""
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, c := range t {
			s, _ := c.(string)
			k, _, _ := strings.Cut(s, "=")
			out[i] = k + "="
		}
		return out
	}
	return ""
}

// leakyStrings walks v and returns every string value that is neither a placeholder
// nor under an allowlisted key. Map keys are structure and are not checked, except the
// keys of dataKeyedMaps, which must be placeholders.
func leakyStrings(v any, parent string, allow map[string]bool) []string {
	var out []string
	switch t := v.(type) {
	case map[string]any:
		if en, ok := localisedEn(t); ok {
			return leakyStrings(t[en], parent, allow)
		}
		for k, c := range t {
			if dataKeyedMaps[parent] && !placeholderRE.MatchString(k) {
				out = append(out, parent+" (map key)")
			}
			if k == "environment" { // blanked by redact: map values empty, list items "NAME="
				switch e := c.(type) {
				case map[string]any:
					for _, x := range e {
						if x != "" {
							out = append(out, k)
						}
					}
					continue
				case []any:
					for _, x := range e {
						if s, _ := x.(string); !strings.HasSuffix(s, "=") || strings.Count(s, "=") != 1 {
							out = append(out, k)
						}
					}
					continue
				}
			}
			out = append(out, leakyStrings(c, k, allow)...)
		}
	case []any:
		for _, c := range t {
			out = append(out, leakyStrings(c, parent, allow)...)
		}
	case string:
		if !allow[parent] && !placeholderRE.MatchString(t) {
			out = append(out, parent) // the key, never the value
		}
	}
	return out
}

// allStrings returns every string value (not key) in v, with whether its key was allowlisted.
func allStrings(v any, parent string, allow map[string]bool, pub, priv map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		if en, ok := localisedEn(t); ok {
			for k, c := range t {
				pub[k] = true
				if k == en {
					allStrings(c, parent, allow, pub, priv)
				} else {
					allStrings(c, "", nil, pub, priv)
				}
			}
			return
		}
		for k, c := range t {
			if dataKeyedMaps[parent] {
				priv[k] = true
			} else {
				pub[k] = true
			}
			allStrings(c, k, allow, pub, priv)
		}
	case []any:
		for _, c := range t {
			allStrings(c, parent, allow, pub, priv)
		}
	case string:
		if allow[parent] {
			pub[t] = true
		} else {
			priv[t] = true
		}
	}
}

func TestRedactReplacesDataKeyedMapKeys(t *testing.T) {
	live := map[string]any{"data": map[string]any{"containers": map[string]any{
		"liveapp": map[string]any{"State": "running"},
	}}}
	red := redact(live, "", fixtureAllow["app_containers"], &namer{})
	containers := red.(map[string]any)["data"].(map[string]any)["containers"].(map[string]any)
	for k := range containers {
		if !placeholderRE.MatchString(k) {
			t.Errorf("map key %q was not redacted", k)
		}
	}
	if bad := leakyStrings(red, "", fixtureAllow["app_containers"]); len(bad) != 0 {
		t.Errorf("redacted value flagged: %v", bad)
	}
}

func TestSelfCheckFlagsLiveDataKeyedMapKey(t *testing.T) {
	leaky := map[string]any{"containers": map[string]any{"liveapp": map[string]any{"State": "running"}}}
	if bad := leakyStrings(leaky, "", fixtureAllow["app_containers"]); len(bad) == 0 {
		t.Error("self-check did not flag a live key in a data-keyed map")
	}
	priv, pub := map[string]bool{}, map[string]bool{}
	allStrings(leaky, "", fixtureAllow["app_containers"], pub, priv)
	if !priv["liveapp"] || pub["liveapp"] {
		t.Error("live map key was not recorded as private")
	}
}

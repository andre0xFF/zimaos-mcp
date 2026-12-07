package tools

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Structure-only helpers for the live API contract check (see contract_test.go)
// and the fixture tests. A "shape" never carries values: objects become their
// keys, arrays their merged element shape, scalars a type name.

const shapeUnknown = "unknown" // element type of an empty array: nothing can be said

var localeKeyRE = regexp.MustCompile(`^[a-zA-Z]{2}(_[a-zA-Z0-9]{2,4})?$|^custom$`)

// localisedEn returns the English key of a localised-text map such as
// {"en_us": "...", "zh_CN": "..."} (key case varies live), or ok=false if m is not one.
func localisedEn(m map[string]any) (string, bool) {
	en := ""
	for k, v := range m {
		if _, ok := v.(string); !ok || !localeKeyRE.MatchString(k) {
			return "", false
		}
		if strings.EqualFold(k, "en_us") && (en == "" || k == "en_us") {
			en = k
		}
	}
	return en, en != ""
}

func isLocalised(m map[string]any) bool { _, ok := localisedEn(m); return ok }

// shapeOpts tune shapeOf for endpoints whose maps are keyed by data.
type shapeOpts struct {
	maxDepth     int             // containers deeper than this collapse to "object"/"array"; 0 = unlimited
	collapseKeys map[string]bool // maps under these keys merge all children under "*"
}

func scalarType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "number"
	default:
		return "string"
	}
}

// mergeShape merges two shapes of the same position (e.g. two array elements).
func mergeShape(a, b any) any {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if structured, ok := structuredOverNull(a, b); ok {
		return structured
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		out := map[string]any{}
		for k, v := range am {
			out[k] = v
		}
		for k, v := range bm {
			out[k] = mergeShape(out[k], v)
		}
		return out
	}
	al, aok := a.([]any)
	bl, bok := b.([]any)
	if aok && bok {
		return []any{mergeShape(al[0], bl[0])}
	}
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		if as == shapeUnknown {
			return bs
		}
		if bs == shapeUnknown {
			return as
		}
		return typeUnion(as, bs)
	}
	// object vs array vs scalar: report the mismatch as a type union
	return typeUnion(kindOf(a), kindOf(b))
}

// typeUnion joins two "|"-separated type lists into one sorted list without duplicates.
func typeUnion(a, b string) string {
	set := map[string]bool{}
	for _, t := range strings.Split(a+"|"+b, "|") {
		set[t] = true
	}
	ts := make([]string, 0, len(set))
	for t := range set {
		ts = append(ts, t)
	}
	sort.Strings(ts)
	return strings.Join(ts, "|")
}

// structuredOverNull resolves a vague type (null, or the element of an empty array)
// against an object or array so the merge does not depend on which sibling was visited
// first: the structure is kept.
func structuredOverNull(a, b any) (any, bool) {
	if isVagueShape(a) && isStructure(b) {
		return b, true
	}
	if isVagueShape(b) && isStructure(a) {
		return a, true
	}
	return nil, false
}

func isVagueShape(s any) bool {
	t, ok := s.(string)
	return ok && vague(t)
}

func isStructure(s any) bool {
	k := kindOf(s)
	return k == "object" || k == "array"
}

func kindOf(s any) string {
	switch t := s.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return t
	}
	return "?"
}

// shapeOf builds the skeleton of a decoded JSON/YAML value.
func shapeOf(v any, o shapeOpts) any { return shapeAt(v, o, 0, "") }

func shapeAt(v any, o shapeOpts, depth int, key string) any {
	switch t := v.(type) {
	case map[string]any:
		if o.maxDepth > 0 && depth >= o.maxDepth {
			return "object"
		}
		if isLocalised(t) {
			return map[string]any{"*": "string"}
		}
		if o.collapseKeys[key] {
			var merged any
			for _, c := range t {
				merged = mergeShape(merged, shapeAt(c, o, depth+1, "*"))
			}
			if merged == nil {
				merged = shapeUnknown
			}
			return map[string]any{"*": merged}
		}
		out := map[string]any{}
		for k, c := range t {
			out[k] = shapeAt(c, o, depth+1, k)
		}
		return out
	case []any:
		if o.maxDepth > 0 && depth >= o.maxDepth {
			return "array"
		}
		var merged any
		for _, c := range t {
			merged = mergeShape(merged, shapeAt(c, o, depth+1, key))
		}
		if merged == nil {
			merged = shapeUnknown
		}
		return []any{merged}
	default:
		return scalarType(v)
	}
}

// flattenShape maps every path in a shape to its type: "object", "array", a scalar
// type or shapeUnknown. Array elements are addressed as "[]".
func flattenShape(s any) map[string]string {
	out := map[string]string{}
	var walk func(path string, s any)
	walk = func(path string, s any) {
		switch t := s.(type) {
		case map[string]any:
			if path != "" {
				out[path] = "object"
			}
			for k, c := range t {
				p := k
				if path != "" {
					p = path + "." + k
				}
				walk(p, c)
			}
		case []any:
			out[path] = "array"
			walk(path+"[]", t[0])
		case string:
			out[path] = t
		}
	}
	walk("", s)
	return out
}

// shapeDiff is a structural difference between two shapes. Paths and types only.
type shapeDiff struct {
	Removed, Retyped, Added []string
}

func (d shapeDiff) Breaking() bool { return len(d.Removed)+len(d.Retyped) > 0 }

// vague types say nothing definite, so they never conflict: an empty array, or a field
// that was only ever null in one recording.
func vague(t string) bool { return t == shapeUnknown || t == "null" }

// vagueAncestor reports whether any strict ancestor of p is vague (null or empty array) in m.
func vagueAncestor(m map[string]string, p string) bool {
	for q, t := range m {
		if vague(t) && strings.HasPrefix(p, q) && len(p) > len(q) && (p[len(q)] == '.' || p[len(q)] == '[') {
			return true
		}
	}
	return false
}

// diffShape compares a recorded (old) shape with a live (new) one. A key under an
// empty array or null in either side is never reported as removed or added.
func diffShape(old, cur any) shapeDiff {
	o, n := flattenShape(old), flattenShape(cur)
	var d shapeDiff
	for p, ot := range o {
		nt, ok := n[p]
		switch {
		case !ok:
			if !vagueAncestor(n, p) {
				d.Removed = append(d.Removed, p)
			}
		case vague(ot) || vague(nt) || ot == nt:
		case strings.Contains(ot, "|") && strings.Contains(nt, "|") && sameSet(ot, nt):
		default:
			d.Retyped = append(d.Retyped, fmt.Sprintf("%s: %s -> %s", p, ot, nt))
		}
	}
	for p := range n {
		if _, ok := o[p]; !ok && !vagueAncestor(o, p) {
			d.Added = append(d.Added, p)
		}
	}
	sort.Strings(d.Removed)
	sort.Strings(d.Retyped)
	sort.Strings(d.Added)
	return d
}

func sameSet(a, b string) bool {
	x, y := strings.Split(a, "|"), strings.Split(b, "|")
	sort.Strings(x)
	sort.Strings(y)
	return strings.Join(x, "|") == strings.Join(y, "|")
}

// checkRequired verifies that every dotted path resolves in v. "[]" in a path means
// every element of an array must satisfy the rest; an empty array satisfies it
// (an empty app list is legitimate). It returns the paths that do not resolve.
func checkRequired(v any, paths []string) []string {
	var missing []string
	for _, p := range paths {
		if !resolves(v, strings.Split(strings.ReplaceAll(p, "[]", ".[]"), ".")) {
			missing = append(missing, p)
		}
	}
	return missing
}

func resolves(v any, parts []string) bool {
	if len(parts) == 0 {
		return true
	}
	if parts[0] == "" {
		return resolves(v, parts[1:])
	}
	if parts[0] == "[]" {
		arr, ok := v.([]any)
		if !ok {
			return false
		}
		for _, e := range arr {
			if !resolves(e, parts[1:]) {
				return false
			}
		}
		return true
	}
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	c, ok := m[parts[0]]
	if !ok {
		return false
	}
	return resolves(c, parts[1:])
}

// dig walks nested objects by key; nil if any step is missing.
func dig(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

// composeShapeOpts keeps compose goldens to structure: services and networks are keyed by data.
var composeShapeOpts = shapeOpts{maxDepth: 4, collapseKeys: map[string]bool{"services": true, "networks": true}}

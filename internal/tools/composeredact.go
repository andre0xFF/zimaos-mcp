package tools

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const redactedValue = "<redacted>"

var secretKeyParts = []string{
	"password", "passwd", "pwd", "secret", "token", "apikey", "api_key", "access_key",
	"private_key", "credential", "basicauth", "_auth", "auth_", "salt", "dsn", "connection_string",
}

var secretKeyNormalizer = strings.NewReplacer("-", "_", ".", "_", "/", "_")

func isSecretKey(key string) bool {
	k := secretKeyNormalizer.Replace(strings.ToLower(key))
	for _, part := range secretKeyParts {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

var (
	userinfoRE       = regexp.MustCompile(`://[^/\s]*@`)
	userinfoPasswdRE = regexp.MustCompile(`://[^/\s:@]*:\S*@`)
	tokenRE          = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|\S)+|\s+`)
	freeFormKeys     = map[string]bool{"command": true, "entrypoint": true}
)

func redactUserinfo(s string, re *regexp.Regexp) string {
	return re.ReplaceAllString(s, "://"+redactedValue+"@")
}

// takesSecretValue reports whether the token after flag is a secret: the flag
// has a secret name, or is a curl-style "-u user:password" flag.
func takesSecretValue(flag, next string) bool {
	if !strings.HasPrefix(flag, "-") || strings.Contains(flag, "=") {
		return false
	}
	return isSecretKey(flag) || ((flag == "-u" || flag == "--user") && strings.Contains(next, ":"))
}

// redactFreeForm applies R3 to a command-like string; it includes R4. It walks
// the tokens, so a secret flag right after another flag is still found.
func redactFreeForm(s string) string {
	s = redactUserinfo(redactUserinfo(s, userinfoRE), userinfoPasswdRE)
	tokens := tokenRE.FindAllString(s, -1)
	redactNext := false
	for i, t := range tokens {
		if strings.TrimSpace(t) == "" {
			continue
		}
		if redactNext {
			tokens[i], redactNext = redactedValue, false
			continue
		}
		if inner, quote, ok := unquote(t); ok {
			tokens[i] = quote + redactFreeForm(inner) + quote
			continue
		}
		if key, _, found := strings.Cut(t, "="); found {
			if isSecretKey(key) {
				tokens[i] = key + "=" + redactedValue
			}
			continue
		}
		if next := nextWord(tokens, i+1); takesSecretValue(t, next) {
			redactNext = true
		}
	}
	return strings.Join(tokens, "")
}

// unquote splits a token that is wholly wrapped in one pair of quotes.
func unquote(t string) (inner, quote string, ok bool) {
	if len(t) >= 2 && (t[0] == '"' || t[0] == '\'') && t[len(t)-1] == t[0] {
		return t[1 : len(t)-1], t[:1], true
	}
	return "", "", false
}

func nextWord(tokens []string, from int) string {
	for _, t := range tokens[from:] {
		if strings.TrimSpace(t) != "" {
			return t
		}
	}
	return ""
}

// redactScalarString applies R2's list-form KEY=value rule and R4.
func redactScalarString(s string) string {
	if key, _, found := strings.Cut(s, "="); found && isSecretKey(key) {
		return key + "=" + redactedValue
	}
	return redactUserinfo(s, userinfoPasswdRE)
}

type rule int

const (
	ruleAll rule = iota
	ruleEnvironment
	ruleFreeForm
	ruleGeneral
)

type visit struct {
	node *yaml.Node
	rule rule
	key  string
}

// redactor rewrites a yaml.Node tree in place. Aliases are resolved and the
// anchored node is rewritten with the same rule; seen stops repeated work on
// shared nodes, so nested aliases cannot blow up.
type redactor struct{ seen map[visit]bool }

func isPassThrough(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && (n.Tag == "!!null" || n.Value == "")
}

func setRedacted(n *yaml.Node) {
	n.Tag, n.Style, n.Value = "!!str", 0, redactedValue
}

func (r *redactor) first(n *yaml.Node, ru rule, key string) bool {
	v := visit{n, ru, key}
	if r.seen[v] {
		return false
	}
	r.seen[v] = true
	return true
}

func (r *redactor) all(n *yaml.Node) {
	if !r.first(n, ruleAll, "") {
		return
	}
	switch n.Kind {
	case yaml.AliasNode:
		r.all(n.Alias)
	case yaml.ScalarNode:
		if !isPassThrough(n) {
			setRedacted(n)
		}
	case yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			plainMergeKey(n.Content[i-1])
			r.all(n.Content[i])
		}
		for i := 0; i < len(n.Content); i += 2 {
			if n.Content[i].Kind == yaml.AliasNode {
				r.all(n.Content[i].Alias)
			}
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, c := range n.Content {
			r.all(c)
		}
	}
}

func (r *redactor) environment(n *yaml.Node) {
	if !r.first(n, ruleEnvironment, "") {
		return
	}
	switch n.Kind {
	case yaml.AliasNode:
		r.environment(n.Alias)
	case yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			plainMergeKey(n.Content[i-1])
			if v := n.Content[i]; v.Kind == yaml.ScalarNode {
				if !isPassThrough(v) {
					setRedacted(v)
				}
			} else {
				r.all(v)
			}
		}
	case yaml.SequenceNode:
		for _, entry := range n.Content {
			item := resolve(entry)
			switch item.Kind {
			case yaml.ScalarNode:
				if key, _, found := strings.Cut(item.Value, "="); found {
					item.Tag, item.Style, item.Value = "!!str", 0, key+"="+redactedValue
				}
			default:
				r.all(item)
			}
		}
	}
}

func (r *redactor) freeForm(n *yaml.Node) {
	if !r.first(n, ruleFreeForm, "") {
		return
	}
	switch n.Kind {
	case yaml.AliasNode:
		r.freeForm(n.Alias)
	case yaml.ScalarNode:
		if n.Tag == "!!str" || n.Tag == "" {
			n.Value = redactFreeForm(n.Value)
		}
	case yaml.SequenceNode:
		redactNextAfterSecretFlag(n.Content)
		for _, item := range n.Content {
			r.freeForm(item)
		}
	}
}

func resolve(n *yaml.Node) *yaml.Node {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	return n
}

func redactNextAfterSecretFlag(items []*yaml.Node) {
	for i := 0; i+1 < len(items); i++ {
		flag, next := resolve(items[i]), resolve(items[i+1])
		if flag.Kind == yaml.ScalarNode && next.Kind == yaml.ScalarNode && takesSecretValue(flag.Value, next.Value) {
			setRedacted(next)
		}
	}
}

// plainMergeKey drops the explicit !!merge tag, which the encoder would print.
func plainMergeKey(k *yaml.Node) {
	if k.Tag == "!!merge" {
		k.Tag = ""
	}
}

func isHealthcheckTest(parentKey, key string) bool {
	return parentKey == "healthcheck" && key == "test"
}

// mapping applies R1 to R4 to the pairs of one mapping.
func (r *redactor) mapping(n *yaml.Node, parentKey string) {
	envSecret := secretEnvDeclaration(n)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, val := n.Content[i], n.Content[i+1]
		plainMergeKey(k)
		key := k.Value
		switch {
		case key == "environment":
			r.environment(val)
		case freeFormKeys[key] || isHealthcheckTest(parentKey, key):
			r.freeForm(val)
		case isSecretKey(key) && key != "secrets":
			r.all(val)
		case envSecret && (key == "default" || key == "value"):
			r.all(val)
		default:
			r.node(val, key)
		}
	}
}

// secretEnvDeclaration reports whether a mapping declares an env var by name
// (x-casaos envs: container: NAME) whose name looks secret.
func secretEnvDeclaration(n *yaml.Node) bool {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "container" && n.Content[i+1].Kind == yaml.ScalarNode {
			return isSecretKey(n.Content[i+1].Value)
		}
	}
	return false
}

func (r *redactor) node(n *yaml.Node, parentKey string) {
	if !r.first(n, ruleGeneral, parentKey) {
		return
	}
	switch n.Kind {
	case yaml.AliasNode:
		r.node(n.Alias, parentKey)
	case yaml.DocumentNode:
		for _, c := range n.Content {
			r.node(c, parentKey)
		}
	case yaml.MappingNode:
		r.mapping(n, parentKey)
	case yaml.SequenceNode:
		for _, item := range n.Content {
			r.node(item, parentKey)
		}
	case yaml.ScalarNode:
		if n.Tag == "!!str" || n.Tag == "" {
			n.Value = redactScalarString(n.Value)
		}
	}
}

// redactCompose replaces secret values of a compose document with "<redacted>",
// keeping keys, order and comments. Over-redaction is acceptable; an input that
// is not valid YAML is an error, never returned as is.
func redactCompose(in []byte) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(in, &doc); err != nil {
		return nil, errors.New("compose is not valid YAML; refusing to return it unredacted")
	}
	if doc.Kind == 0 {
		return nil, errors.New("compose is empty")
	}
	(&redactor{seen: map[visit]bool{}}).node(&doc, "")
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encoding redacted compose: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encoding redacted compose: %w", err)
	}
	return out.Bytes(), nil
}

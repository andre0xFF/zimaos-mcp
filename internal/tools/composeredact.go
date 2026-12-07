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

const quotedOrWord = `"[^"]*"|'[^']*'|\S+`

var (
	userinfoRE       = regexp.MustCompile(`://[^/\s]*@`)
	userinfoPasswdRE = regexp.MustCompile(`://[^/\s:@]*:[^/\s]*@`)
	keyValueRE       = regexp.MustCompile(`(-{0,2}[\w./-]+)=(` + quotedOrWord + `)`)
	flagSpaceValueRE = regexp.MustCompile(`(--?[\w./-]+)(\s+)(` + quotedOrWord + `)`)
	freeFormKeys     = map[string]bool{"command": true, "entrypoint": true}
)

func redactUserinfo(s string, re *regexp.Regexp) string {
	return re.ReplaceAllString(s, "://"+redactedValue+"@")
}

func redactKeyValues(s string) string {
	s = keyValueRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := keyValueRE.FindStringSubmatch(m)
		if isSecretKey(sub[1]) {
			return sub[1] + "=" + redactedValue
		}
		return m
	})
	return flagSpaceValueRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := flagSpaceValueRE.FindStringSubmatch(m)
		if (isSecretKey(sub[1]) || isCredentialPairFlag(sub[1], sub[3])) && !strings.Contains(sub[3], redactedValue) {
			return sub[1] + sub[2] + redactedValue
		}
		return m
	})
}

// isCredentialPairFlag matches curl-style "-u user:password" flags.
func isCredentialPairFlag(flag, value string) bool {
	return (flag == "-u" || flag == "--user") && strings.Contains(value, ":")
}

// redactFreeForm applies R3 to a command-like string; it includes R4.
func redactFreeForm(s string) string {
	return redactKeyValues(redactUserinfo(redactUserinfo(s, userinfoRE), userinfoPasswdRE))
}

// redactScalarString applies R2's list-form KEY=value rule and R4.
func redactScalarString(s string) string {
	if key, _, found := strings.Cut(s, "="); found && isSecretKey(key) {
		return key + "=" + redactedValue
	}
	return redactUserinfo(s, userinfoPasswdRE)
}

func isPassThrough(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && (n.Tag == "!!null" || n.Value == "")
}

func setRedacted(n *yaml.Node) {
	n.Tag, n.Style, n.Value = "!!str", 0, redactedValue
}

func redactAllScalars(n *yaml.Node) {
	switch n.Kind {
	case yaml.ScalarNode:
		if !isPassThrough(n) {
			setRedacted(n)
		}
	case yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			redactAllScalars(n.Content[i])
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, c := range n.Content {
			redactAllScalars(c)
		}
	}
}

func redactEnvironment(n *yaml.Node) {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 1; i < len(n.Content); i += 2 {
			if v := n.Content[i]; v.Kind == yaml.ScalarNode {
				if !isPassThrough(v) {
					setRedacted(v)
				}
			} else {
				redactAllScalars(v)
			}
		}
	case yaml.SequenceNode:
		for _, item := range n.Content {
			if item.Kind != yaml.ScalarNode {
				redactAllScalars(item)
				continue
			}
			if key, _, found := strings.Cut(item.Value, "="); found {
				item.Tag, item.Style, item.Value = "!!str", 0, key+"="+redactedValue
			}
		}
	}
}

func redactFreeFormNode(n *yaml.Node) {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == "!!str" || n.Tag == "" {
			n.Value = redactFreeForm(n.Value)
		}
	case yaml.SequenceNode:
		redactNextAfterSecretFlag(n.Content)
		for _, item := range n.Content {
			redactFreeFormNode(item)
		}
	}
}

func redactNextAfterSecretFlag(items []*yaml.Node) {
	for i := 0; i+1 < len(items); i++ {
		flag := items[i]
		if flag.Kind == yaml.ScalarNode && strings.HasPrefix(flag.Value, "-") &&
			!strings.Contains(flag.Value, "=") && isSecretKey(flag.Value) && items[i+1].Kind == yaml.ScalarNode {
			setRedacted(items[i+1])
		}
	}
}

func isHealthcheckTest(parentKey, key string) bool {
	return parentKey == "healthcheck" && key == "test"
}

// redactMapping applies R1 to R4 to the pairs of one mapping.
func redactMapping(n *yaml.Node, parentKey string) {
	envSecret := secretEnvDeclaration(n)
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, val := n.Content[i].Value, n.Content[i+1]
		switch {
		case key == "environment":
			redactEnvironment(val)
		case freeFormKeys[key] || isHealthcheckTest(parentKey, key):
			redactFreeFormNode(val)
		case isSecretKey(key) && key != "secrets":
			redactAllScalars(val)
		case envSecret && (key == "default" || key == "value"):
			redactAllScalars(val)
		default:
			redactNode(val, key)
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

func redactNode(n *yaml.Node, parentKey string) {
	switch n.Kind {
	case yaml.DocumentNode:
		for _, c := range n.Content {
			redactNode(c, parentKey)
		}
	case yaml.MappingNode:
		redactMapping(n, parentKey)
	case yaml.SequenceNode:
		for _, item := range n.Content {
			redactNode(item, parentKey)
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
	redactNode(&doc, "")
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

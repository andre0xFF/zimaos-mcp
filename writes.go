package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

const appgridPath = "/v2/app_management/web/appgrid"

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

func validName(n string) error {
	if !nameRE.MatchString(n) {
		return fmt.Errorf("invalid app name %q: must match %s", n, nameRE)
	}
	return nil
}

// writer holds what the write tools need; pollEvery is overridable for tests.
type writer struct {
	c         *client
	timeout   time.Duration
	pollEvery time.Duration
}

// appStatus returns the appgrid status of the named app ("" if absent).
func (w *writer) appStatus(ctx context.Context, name string) (string, error) {
	raw, err := w.c.get(ctx, appgridPath)
	if err != nil {
		return "", err
	}
	var env struct {
		Data []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", err
	}
	for _, a := range env.Data {
		if a.Name == name {
			return a.Status, nil
		}
	}
	return "", nil
}

// poll waits until done(status) holds or the timeout passes; returns the last status seen.
func (w *writer) poll(ctx context.Context, name string, done func(status string) bool) (string, bool, error) {
	deadline := time.Now().Add(w.timeout)
	for {
		st, err := w.appStatus(ctx, name)
		if err != nil {
			return st, false, err
		}
		if done(st) {
			return st, true, nil
		}
		if time.Now().After(deadline) {
			return st, false, nil
		}
		select {
		case <-ctx.Done():
			return st, false, ctx.Err()
		case <-time.After(w.pollEvery):
		}
	}
}

func (w *writer) install(ctx context.Context, composeYAML []byte) (*mcp.CallToolResult, any, error) {
	var doc struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return fail(fmt.Errorf("invalid compose YAML: %w", err))
	}
	if err := validName(doc.Name); err != nil {
		return fail(fmt.Errorf("compose top-level name: %w", err))
	}
	if _, err := w.c.do(ctx, "POST", "/v2/app_management/compose", composeYAML, "application/yaml", ""); err != nil {
		return fail(err)
	}
	st, ok, err := w.poll(ctx, doc.Name, func(s string) bool { return s == "running" })
	if err != nil {
		return fail(err)
	}
	if !ok {
		return fail(fmt.Errorf("install of %q submitted but not running after %s (last status %q)", doc.Name, w.timeout, st))
	}
	return text(fmt.Sprintf("app %q status: %s", doc.Name, st)), nil, nil
}

// storeCompose extracts compose YAML from the store response (raw YAML, or JSON {"data": string|object}).
func storeCompose(raw []byte) ([]byte, error) {
	var env struct {
		Data any `json:"data"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Data != nil {
		if s, ok := env.Data.(string); ok {
			return []byte(s), nil
		}
		if m, ok := env.Data.(map[string]any); ok {
			// Live API shape: {"data":{"compose":{...}}}
			if c, ok := m["compose"]; ok {
				if cs, ok := c.(string); ok {
					return []byte(cs), nil
				}
				return yaml.Marshal(c)
			}
		}
		return yaml.Marshal(env.Data)
	}
	return raw, nil
}

// normalizeNetworks keeps the top-level networks block and all service references,
// rewriting only the boolean forms of `external` that the installer rejects:
// false is dropped, true becomes {name: <network name or key>}.
func normalizeNetworks(in []byte) ([]byte, error) {
	var m map[string]any
	if err := yaml.Unmarshal(in, &m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("empty compose")
	}
	nets, _ := m["networks"].(map[string]any)
	for key, v := range nets {
		n, ok := v.(map[string]any)
		if !ok {
			continue
		}
		switch ext := n["external"].(type) {
		case bool:
			if !ext {
				delete(n, "external")
				break
			}
			name := key
			if s, ok := n["name"].(string); ok && s != "" {
				name = s
			}
			n["external"] = map[string]any{"name": name}
		}
	}
	return yaml.Marshal(m)
}

func (w *writer) installStore(ctx context.Context, id string) (*mcp.CallToolResult, any, error) {
	if id == "" {
		return fail(errors.New("store_app_id is required"))
	}
	raw, err := w.c.do(ctx, "GET", "/v2/app_management/apps/"+url.PathEscape(id)+"/compose", nil, "", "application/yaml")
	if err != nil {
		return fail(err)
	}
	y, err := storeCompose(raw)
	if err != nil {
		return fail(err)
	}
	y, err = normalizeNetworks(y)
	if err != nil {
		return fail(fmt.Errorf("store compose: %w", err))
	}
	return w.install(ctx, y)
}

func (w *writer) remove(ctx context.Context, name string, deleteData bool) (*mcp.CallToolResult, any, error) {
	if err := validName(name); err != nil {
		return fail(err)
	}
	p := fmt.Sprintf("/v2/app_management/compose/%s?delete_config_folder=%t", name, deleteData)
	if _, err := w.c.do(ctx, "DELETE", p, nil, "", ""); err != nil {
		return fail(err)
	}
	st, ok, err := w.poll(ctx, name, func(s string) bool { return s == "" })
	if err != nil {
		return fail(err)
	}
	if !ok {
		return fail(fmt.Errorf("removal of %q submitted but app still present after %s (last status %q)", name, w.timeout, st))
	}
	return text(fmt.Sprintf("app %q removed", name)), nil, nil
}

type installComposeArgs struct {
	YAML string `json:"yaml" jsonschema:"docker compose YAML; top-level name: is the app name"`
}
type installStoreArgs struct {
	StoreAppID string `json:"store_app_id" jsonschema:"store app id as shown by zimaos_apps"`
}
type removeArgs struct {
	Name       string `json:"name" jsonschema:"app name, matches ^[a-z0-9][a-z0-9_-]*$"`
	DeleteData bool   `json:"delete_data" jsonschema:"also delete the app's config/data folder"`
}

// addWrites registers the opt-in write tools; call only when ZIMAOS_ALLOW_WRITE=1.
func addWrites(s *mcp.Server, c *client, timeout time.Duration) {
	addWritesPoll(s, c, timeout, 2*time.Second)
}

func addWritesPoll(s *mcp.Server, c *client, timeout, every time.Duration) {
	w := &writer{c: c, timeout: timeout, pollEvery: every}
	f := boolPtr(false)
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_install_compose",
		Description: "Install an app from compose YAML, then wait until it is running (or timeout).",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: f}},
		func(ctx context.Context, _ *mcp.CallToolRequest, a installComposeArgs) (*mcp.CallToolResult, any, error) {
			return w.install(ctx, []byte(a.YAML))
		})
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_install_store",
		Description: "Install an app from the ZimaOS app store by store_app_id, then wait until it is running (or timeout).",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: f}},
		func(ctx context.Context, _ *mcp.CallToolRequest, a installStoreArgs) (*mcp.CallToolResult, any, error) {
			return w.installStore(ctx, a.StoreAppID)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_remove",
		Description: "Remove an installed app, optionally deleting its data folder, and wait until it is gone.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)}},
		func(ctx context.Context, _ *mcp.CallToolRequest, a removeArgs) (*mcp.CallToolResult, any, error) {
			return w.remove(ctx, a.Name, a.DeleteData)
		})
}

func boolPtr(b bool) *bool { return &b }

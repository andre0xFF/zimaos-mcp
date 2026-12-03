package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/andre0xFF/zimaos-mcp/internal/compose"
	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"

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
	c         *zimaos.Client
	timeout   time.Duration
	pollEvery time.Duration
	// allowPrivileged disables checkCompose for zimaos_app_install_compose.
	allowPrivileged bool
}

// installCompose applies the compose safety policy, then installs. Store installs
// call install directly and are exempt.
func (w *writer) installCompose(ctx context.Context, composeYAML []byte, progress func(string)) (*mcp.CallToolResult, any, error) {
	if !w.allowPrivileged {
		if v := compose.Check(composeYAML); len(v) > 0 {
			slog.Warn("compose rejected by safety policy", "violations", len(v))
			return fail(fmt.Errorf("compose rejected by safety policy: %s; %s", strings.Join(v, "; "), compose.BypassHint))
		}
	}
	return w.install(ctx, composeYAML, progress)
}

// appStatus returns the appgrid status of the named app ("" if absent).
func (w *writer) appStatus(ctx context.Context, name string) (string, error) {
	raw, err := w.c.Get(ctx, appgridPath)
	if err != nil {
		return "", err
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", err
	}
	items, ok := env["data"].([]any)
	if !ok {
		return "", fmt.Errorf("unexpected appgrid shape: data is missing or not an array; top-level keys [%s]", topKeys(env))
	}
	// Check every item so a renamed field is never mistaken for "app absent".
	status := ""
	for _, it := range items {
		m, _ := it.(map[string]any)
		n, ok := m["name"].(string)
		if !ok {
			return "", fmt.Errorf("unexpected appgrid shape: item keys [%s]", topKeys(m))
		}
		if n != name {
			continue
		}
		st, ok := m["status"].(string)
		if !ok {
			return "", fmt.Errorf("unexpected appgrid shape: item keys [%s]", topKeys(m))
		}
		status = st
	}
	return status, nil
}

// pollResult is what a classifier makes of one status reading.
type pollResult int

const (
	pollWait pollResult = iota
	pollDone
	pollFailed
)

// failConfirm is how many pollFailed readings in a row poll needs before it gives up,
// so one bad reading during a container restart does not fail an install.
const failConfirm = 3

// installFailedStatuses are appgrid statuses that mean an install failed. Unknown
// statuses keep waiting, so a missing entry only costs speed. "exited" counts as failed
// only because poll requires failConfirm consecutive readings; a transient "exited"
// during a restart resets the count. Confirm the live vocabulary when possible (OUTS-189).
var installFailedStatuses = map[string]bool{"error": true, "failed": true, "dead": true, "exited": true}

// doneWhen adapts a done predicate to a classifier that never fails.
func doneWhen(done func(string) bool) func(string) pollResult {
	return func(s string) pollResult {
		if done(s) {
			return pollDone
		}
		return pollWait
	}
}

// poll reads the app status until classify returns pollDone (at once), pollFailed
// (failConfirm times in a row) or the timeout passes (pollWait). It returns the last
// status seen. progress, if non-nil, is called with a message after every poll.
func (w *writer) poll(ctx context.Context, name string, progress func(string), classify func(status string) pollResult) (string, pollResult, error) {
	deadline := time.Now().Add(w.timeout)
	fails := 0
	for {
		st, err := w.appStatus(ctx, name)
		if err != nil {
			return st, pollWait, err
		}
		if progress != nil {
			progress(fmt.Sprintf("app %q status: %q", name, st))
		}
		switch classify(st) {
		case pollDone:
			return st, pollDone, nil
		case pollFailed:
			if fails++; fails >= failConfirm {
				return st, pollFailed, nil
			}
		default:
			fails = 0
		}
		if time.Now().After(deadline) {
			slog.Warn("timed out waiting for app state", "app", name, "last_status", st, "timeout", w.timeout.String())
			return st, pollWait, nil
		}
		select {
		case <-ctx.Done():
			return st, pollWait, ctx.Err()
		case <-time.After(w.pollEvery):
		}
	}
}

func (w *writer) install(ctx context.Context, composeYAML []byte, progress func(string)) (*mcp.CallToolResult, any, error) {
	var doc struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(composeYAML, &doc); err != nil {
		return fail(fmt.Errorf("invalid compose YAML: %w", err))
	}
	if err := validName(doc.Name); err != nil {
		return fail(fmt.Errorf("compose top-level name: %w", err))
	}
	if cur, err := w.appStatus(ctx, doc.Name); err != nil {
		return fail(err)
	} else if cur != "" {
		return fail(fmt.Errorf("app %q already installed (status %s); remove it first", doc.Name, cur))
	}
	slog.Info("write: installing app", "app", doc.Name)
	if _, err := w.c.Do(ctx, http.MethodPost, "/v2/app_management/compose", composeYAML, "application/yaml", ""); err != nil {
		return fail(err)
	}
	seen, last := false, ""
	st, res, err := w.poll(ctx, doc.Name, progress, func(s string) pollResult {
		switch {
		case s == "running":
			return pollDone
		case s == "" && seen:
			return pollFailed // listed, then gone: ZimaOS rolled it back
		case s == "":
			return pollWait
		}
		seen, last = true, s
		if installFailedStatuses[s] {
			return pollFailed
		}
		return pollWait
	})
	if err != nil {
		return fail(err)
	}
	switch {
	case res == pollFailed && st == "":
		return fail(fmt.Errorf("install of %q failed: app was listed (last status %q) then disappeared from appgrid; ZimaOS likely rolled it back", doc.Name, last))
	case res == pollFailed:
		return fail(fmt.Errorf("install of %q failed: status %q on %d consecutive checks; inspect with zimaos_apps and remove with zimaos_app_remove before retrying", doc.Name, st, failConfirm))
	case res == pollWait && !seen:
		return text(fmt.Sprintf("install of %q not yet listed in appgrid after %s; check zimaos_apps — do not resubmit", doc.Name, w.timeout)), nil, nil
	case res == pollWait:
		return text(fmt.Sprintf("install of %q still in progress after %s (last status %q); check zimaos_apps — do not resubmit", doc.Name, w.timeout, st)), nil, nil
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

func (w *writer) installStore(ctx context.Context, id string, progress func(string)) (*mcp.CallToolResult, any, error) {
	if id == "" {
		return fail(errors.New("store_app_id is required"))
	}
	raw, err := w.c.Do(ctx, http.MethodGet, "/v2/app_management/apps/"+url.PathEscape(id)+"/compose", nil, "", "application/yaml")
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
	return w.install(ctx, y, progress)
}

func (w *writer) remove(ctx context.Context, name string, deleteData bool, progress func(string)) (*mcp.CallToolResult, any, error) {
	if err := validName(name); err != nil {
		return fail(err)
	}
	slog.Info("write: removing app", "app", name, "delete_data", deleteData)
	p := fmt.Sprintf("/v2/app_management/compose/%s?delete_config_folder=%t", name, deleteData)
	if _, err := w.c.Do(ctx, http.MethodDelete, p, nil, "", ""); err != nil {
		return fail(err)
	}
	st, res, err := w.poll(ctx, name, progress, doneWhen(func(s string) bool { return s == "" }))
	ok := res == pollDone
	if err != nil {
		return fail(err)
	}
	if !ok {
		return text(fmt.Sprintf("removal of %q still in progress after %s (last status %q); check zimaos_apps — do not resubmit", name, w.timeout, st)), nil, nil
	}
	return text(fmt.Sprintf("app %q removed", name)), nil, nil
}

// control starts, stops or restarts an installed app and waits for the resulting state.
func (w *writer) control(ctx context.Context, name, action string, progress func(string)) (*mcp.CallToolResult, any, error) {
	if err := validName(name); err != nil {
		return fail(err)
	}
	var done func(string) bool
	switch action {
	case "start", "restart":
		done = func(s string) bool { return s == "running" }
	case "stop":
		done = func(s string) bool { return s != "running" && s != "" }
	default:
		return fail(fmt.Errorf("invalid action %q: must be start, stop or restart", action))
	}
	cur, err := w.appStatus(ctx, name)
	if err != nil {
		return fail(err)
	}
	if cur == "" {
		return fail(fmt.Errorf("app %q is not installed", name))
	}
	slog.Info("write: controlling app", "app", name, "action", action, "from_status", cur)
	body, _ := json.Marshal(action)
	if _, err := w.c.Do(ctx, http.MethodPut, "/v2/app_management/compose/"+name+"/status", body, "application/json", ""); err != nil {
		return fail(err)
	}
	st, res, err := w.poll(ctx, name, progress, doneWhen(done))
	ok := res == pollDone
	if err != nil {
		return fail(err)
	}
	if !ok {
		return text(fmt.Sprintf("%s of %q still in progress after %s (last status %q); check zimaos_apps — do not resubmit", action, name, w.timeout, st)), nil, nil
	}
	return text(fmt.Sprintf("app %q status: %s", name, st)), nil, nil
}

type controlArgs struct {
	Name   string `json:"name" jsonschema:"app name, matches ^[a-z0-9][a-z0-9_-]*$"`
	Action string `json:"action" jsonschema:"one of start, stop, restart"`
}
type installComposeArgs struct {
	YAML string `json:"yaml" jsonschema:"docker compose YAML; top-level name: is the app name"`
}
type installStoreArgs struct {
	StoreAppID string `json:"store_app_id" jsonschema:"store app id, as found with zimaos_store_apps"`
}
type removeArgs struct {
	Name       string `json:"name" jsonschema:"app name, matches ^[a-z0-9][a-z0-9_-]*$"`
	DeleteData bool   `json:"delete_data" jsonschema:"also delete the app's config/data folder"`
}

// progressFn returns a poll callback that sends MCP progress notifications,
// or nil when the client did not supply a progress token.
func progressFn(ctx context.Context, req *mcp.CallToolRequest) func(string) {
	if req == nil || req.Session == nil || req.Params == nil {
		return nil
	}
	tok := req.Params.GetProgressToken()
	if tok == nil {
		return nil
	}
	var n float64
	return func(msg string) {
		n++
		// Best effort: a failed notification must not fail the operation.
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: tok, Progress: n, Message: msg})
	}
}

// DefaultWriteTimeout is how long write tools wait for an app to settle.
const DefaultWriteTimeout = 120 * time.Second

// ParseWriteTimeout parses ZIMAOS_WRITE_TIMEOUT (a Go duration); invalid or
// non-positive values fall back to DefaultWriteTimeout with a warning.
func ParseWriteTimeout(raw string) time.Duration {
	if raw == "" {
		return DefaultWriteTimeout
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		slog.Warn("invalid ZIMAOS_WRITE_TIMEOUT; using default", "value", raw, "default", DefaultWriteTimeout.String())
		return DefaultWriteTimeout
	}
	return d
}

// addWrites registers the opt-in write tools; call only when writes are enabled.
func addWrites(s *mcp.Server, c *zimaos.Client, timeout time.Duration, allowPrivileged bool) {
	registerWrites(s, &writer{c: c, timeout: timeout, pollEvery: 2 * time.Second, allowPrivileged: allowPrivileged})
}

func registerWrites(s *mcp.Server, w *writer) {
	f := new(false)
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_install_compose",
		Description: "Install an app from compose YAML, then wait until it is running. Fails if the name already exists. Rejects privileged containers, host pid/ipc/uts/cgroup/userns_mode, cap_add, devices, volumes_from, any security_opt except no-new-privileges, and bind mounts of protected host trees (/etc, /root, /boot, /proc, /sys, /dev, /run, /var/run, /var/lib/docker, /var/lib/containerd, /usr, /bin, /sbin, /lib, /lib64), their parents (/, /var), ~ and ../ paths; time-zone files are allowed. Returns an error if ZimaOS reports a failed status or the app disappears. On timeout the install is still in progress: check zimaos_apps, do not resubmit.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: f}},
		func(ctx context.Context, req *mcp.CallToolRequest, a installComposeArgs) (*mcp.CallToolResult, any, error) {
			return w.installCompose(ctx, []byte(a.YAML), progressFn(ctx, req))
		})
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_install_store",
		Description: "Install an app from the ZimaOS app store by store_app_id, then wait until it is running. Fails if the name already exists. Returns an error if ZimaOS reports a failed status or the app disappears. On timeout the install is still in progress: check zimaos_apps, do not resubmit.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: f}},
		func(ctx context.Context, req *mcp.CallToolRequest, a installStoreArgs) (*mcp.CallToolResult, any, error) {
			return w.installStore(ctx, a.StoreAppID, progressFn(ctx, req))
		})
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_remove",
		Description: "Remove an installed app, optionally deleting its data folder, and wait until it is gone. On timeout the removal is still in progress: check zimaos_apps, do not resubmit.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true}},
		func(ctx context.Context, req *mcp.CallToolRequest, a removeArgs) (*mcp.CallToolResult, any, error) {
			return w.remove(ctx, a.Name, a.DeleteData, progressFn(ctx, req))
		})
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_control",
		Description: "Start, stop or restart an installed app (action: start|stop|restart) and wait for the new state. Fails if the app is not installed. On timeout the operation is still in progress: check zimaos_apps, do not resubmit.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: f, IdempotentHint: true}},
		func(ctx context.Context, req *mcp.CallToolRequest, a controlArgs) (*mcp.CallToolResult, any, error) {
			return w.control(ctx, a.Name, a.Action, progressFn(ctx, req))
		})
}

//go:fix inline

// Package tools registers the ZimaOS MCP tools on an MCP server.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/andre0xFF/zimaos-mcp/internal/logging"
	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

var readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: new(false)}

type noArgs struct{}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func fail(err error) (*mcp.CallToolResult, any, error) {
	r := text(err.Error())
	r.IsError = true
	return r, nil, nil
}

// data extracts the "data" field and returns it as compact JSON, optionally
// transformed. A response without a "data" key is an error.
func data(raw []byte, f func(any) any) (*mcp.CallToolResult, any, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(badJSON(raw, err))
	}
	v, ok := env["data"]
	if !ok {
		return fail(errors.New("response has no \"data\" field"))
	}
	if f != nil {
		v = f(v)
	}
	out, _ := json.Marshal(v)
	return text(string(out)), nil, nil
}

func addGet(s *mcp.Server, c *zimaos.Client, name, desc, path string, f func(any) any) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc,
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			raw, err := c.Get(ctx, path)
			if err != nil {
				return fail(err)
			}
			return data(raw, f)
		})
}

// keep returns a transform that retains only the given keys of each list item.
func keep(keys ...string) func(any) any {
	return func(v any) any {
		list, ok := v.([]any)
		if !ok {
			return v
		}
		out := make([]any, 0, len(list))
		for _, it := range list {
			m, _ := it.(map[string]any)
			n := map[string]any{}
			for _, k := range keys {
				if x, ok := m[k]; ok {
					n[k] = x
				}
			}
			out = append(out, n)
		}
		return out
	}
}

var mountFields = []string{"id", "source", "mount_point", "fstype"}

var hiddenMountTypes = map[string]bool{
	"overlay": true, "nsfs": true, "proc": true, "sysfs": true, "cgroup": true, "cgroup2": true,
	"bpf": true, "debugfs": true, "tracefs": true, "securityfs": true, "configfs": true,
	"fusectl": true, "pstore": true, "devpts": true, "mqueue": true, "hugetlbfs": true,
	"devtmpfs": true, "tmpfs": true, "squashfs": true,
}

// mountsView drops pseudo and container filesystems, then keeps only mountFields.
func mountsView(v any) any {
	list, ok := v.([]any)
	if !ok {
		return v
	}
	real := make([]any, 0, len(list))
	for _, it := range list {
		m, _ := it.(map[string]any)
		if t, _ := m["fstype"].(string); hiddenMountTypes[t] {
			continue
		}
		real = append(real, it)
	}
	return keep(mountFields...)(real)
}

// Options selects the opt-in tool groups. The zero value registers only the
// read-only tools.
type Options struct {
	// Version is reported as the MCP server implementation version.
	Version string
	// AllowRawGet registers the zimaos_api_get debug tool.
	AllowRawGet bool
	// AllowLogs registers the zimaos_app_logs tool; app logs can contain secrets.
	AllowLogs bool
	// AllowWrite registers the app install/remove/control tools.
	AllowWrite bool
	// WriteTimeout bounds how long write tools wait for the app to settle;
	// zero means DefaultWriteTimeout.
	WriteTimeout time.Duration
	// AllowPrivileged disables the compose safety policy for
	// zimaos_app_install_compose.
	AllowPrivileged bool
	// Compose selects how the installed-app compose resource is served; the
	// zero value ComposeOff does not register it.
	Compose ComposeMode
}

// NewServer returns an MCP server with every tool selected by opts registered
// against c.
func NewServer(c *zimaos.Client, opts Options) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "zimaos-mcp", Version: opts.Version}, nil)
	s.AddReceivingMiddleware(logging.Middleware)
	addGet(s, c, "zimaos_system_hardware", "Hardware info (CPU arch, drive model) of the ZimaOS host.", pathHardware, nil)
	addGet(s, c, "zimaos_system_utilization", "Live utilization: CPU, GPU, memory, network, system disk.", pathUtilization, nil)
	addGet(s, c, "zimaos_disks", "Physical disks with model, size, health, temperature, partitions.", pathDisk, nil)
	addGet(s, c, "zimaos_storage", "Storage volumes: mount point, filesystem, size/used/avail, health.", pathStorage, nil)
	addGet(s, c, "zimaos_raid", "RAID arrays configured on the host.", pathRaid, nil)
	addGet(s, c, "zimaos_mounts", "Mounted filesystems: id, source, mount point and filesystem type. Kernel pseudo-filesystems and container overlays (overlay, nsfs, proc, sysfs, cgroup, tmpfs, ...) and mount options are omitted.", pathMount,
		mountsView)
	addGet(s, c, "zimaos_apps", "Installed apps with name, title, status, port and store id.", pathAppgrid,
		keep("name", "title", "status", "app_type", "port", "scheme", "store_app_id"))

	addGet(s, c, "zimaos_apps_upgradable", "Installed apps with a store update available: store_app_id, title, status, type, current_version and target_version.", pathUpgradable,
		keep(upgradableFields...))

	addVersion(s, c)
	addStore(s, c)
	addContainers(s, c)
	addStoreDetail(s, c)
	addComposeResources(s, c, opts.Compose)
	if opts.AllowRawGet {
		addRawGet(s, c)
	}
	if opts.AllowLogs {
		addLogs(s, c)
	}
	if opts.AllowWrite {
		timeout := opts.WriteTimeout
		if timeout <= 0 {
			timeout = DefaultWriteTimeout
		}
		addWrites(s, c, timeout, opts.AllowPrivileged)
	}
	return s
}

// badJSON explains an undecodable ZimaOS response; an empty body or one cut at
// zimaos.MaxResponseBytes would otherwise surface as "unexpected end of JSON input".
func badJSON(raw []byte, err error) error {
	switch {
	case len(raw) == 0:
		return errors.New("ZimaOS returned an empty response body")
	case len(raw) >= zimaos.MaxResponseBytes:
		return fmt.Errorf("ZimaOS response exceeds %d MiB and was truncated: %w", zimaos.MaxResponseBytes>>20, err)
	}
	return fmt.Errorf("ZimaOS returned invalid JSON: %w", err)
}

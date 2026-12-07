package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"
)

type containersArgs struct {
	Name string `json:"name" jsonschema:"installed app name, matches ^[a-z0-9][a-z0-9_-]*$"`
}

type containerInfo struct {
	Service  string `json:"service"`
	Name     string `json:"name"`
	Image    string `json:"image"`
	State    string `json:"state"`
	Status   string `json:"status"`
	Health   string `json:"health"`
	ExitCode int    `json:"exit_code"`
	Created  int64  `json:"created"`
}

// appContainers keeps an allowlist of container fields. Labels, mounts and
// networks are dropped because they can carry paths and project metadata.
func appContainers(raw []byte) (*mcp.CallToolResult, any, error) {
	var env struct {
		Data *struct {
			Containers map[string]map[string]any `json:"containers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(badJSON(raw, err))
	}
	if env.Data == nil || env.Data.Containers == nil {
		return fail(errors.New("unexpected containers response: no data.containers object"))
	}
	list := make([]containerInfo, 0, len(env.Data.Containers))
	for svc, m := range env.Data.Containers {
		str := func(k string) string { s, _ := m[k].(string); return s }
		num := func(k string) float64 { f, _ := m[k].(float64); return f }
		list = append(list, containerInfo{Service: svc, Name: str("Name"), Image: str("Image"),
			State: str("State"), Status: str("Status"), Health: str("Health"),
			ExitCode: int(num("ExitCode")), Created: int64(num("Created"))})
	}
	slices.SortFunc(list, func(a, b containerInfo) int { return cmp.Compare(a.Service, b.Service) })
	b, _ := json.Marshal(map[string]any{"containers": list})
	return text(string(b)), nil, nil
}

func addContainers(s *mcp.Server, c *zimaos.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_app_containers",
		Description: "Container state for one installed app: per service the container name, image, state, status, health and exit code. Environment, labels and mounts are not returned.",
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, a containersArgs) (*mcp.CallToolResult, any, error) {
			if err := validName(a.Name); err != nil {
				return fail(err)
			}
			raw, err := c.Get(ctx, pathComposeContainers(a.Name))
			if err != nil {
				return fail(fmt.Errorf("app containers: %w", err))
			}
			return appContainers(raw)
		})
}

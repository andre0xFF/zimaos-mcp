package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/andre0xFF/zimaos-mcp/internal/zimaos"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const storeDescriptionCap = 2000

var storeIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

type storeDetailArgs struct {
	StoreAppID string `json:"store_app_id" jsonschema:"store app id, as found with zimaos_store_apps"`
}

type storeCategory struct {
	ID          any    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Count       any    `json:"count"`
}

type storeDescribed struct {
	Container   string `json:"container"`
	Description string `json:"description"`
}

type storeDetail struct {
	StoreAppID    string           `json:"store_app_id"`
	Title         string           `json:"title"`
	Category      string           `json:"category"`
	Tagline       string           `json:"tagline"`
	Description   string           `json:"description"`
	Author        string           `json:"author"`
	Developer     string           `json:"developer"`
	Version       string           `json:"version"`
	Architectures []string         `json:"architectures"`
	Port          string           `json:"port"`
	Scheme        string           `json:"scheme"`
	Image         string           `json:"image"`
	Ports         []storeDescribed `json:"ports"`
	Volumes       []storeDescribed `json:"volumes"`
	Envs          []storeDescribed `json:"envs"`
}

func describedList(v any) []storeDescribed {
	out := []storeDescribed{}
	arr, _ := v.([]any)
	for _, x := range arr {
		if m, ok := x.(map[string]any); ok {
			out = append(out, storeDescribed{Container: scalar(m["container"]), Description: localized(m["description"])})
		}
	}
	return out
}

func stringList(v any) []string {
	out := []string{}
	arr, _ := v.([]any)
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func capRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// storeCategories turns a /v2/app_management/categories response into a list of
// categories. An unexpected shape is an error, never an empty list.
func storeCategories(raw []byte) (*mcp.CallToolResult, any, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(badJSON(raw, err))
	}
	arr, ok := env["data"].([]any)
	if !ok {
		return fail(fmt.Errorf("unexpected categories response: top-level keys [%s], expected data array", topKeys(env)))
	}
	cats := []storeCategory{}
	for i, x := range arr {
		m, ok := x.(map[string]any)
		if !ok || scalar(m["name"]) == "" {
			return fail(fmt.Errorf("unexpected categories response: data[%d] has no name", i))
		}
		cats = append(cats, storeCategory{ID: m["id"], Name: scalar(m["name"]), Description: scalar(m["description"]), Count: m["count"]})
	}
	b, _ := json.Marshal(map[string]any{"categories": cats})
	return text(string(b)), nil, nil
}

// storeAppDetail trims a /v2/app_management/apps/{id} response. Only names and
// descriptions of ports, volumes and envs are kept, never default values.
func storeAppDetail(raw []byte) (*mcp.CallToolResult, any, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(badJSON(raw, err))
	}
	d, ok := env["data"].(map[string]any)
	if !ok || scalar(d["store_app_id"]) == "" {
		return fail(fmt.Errorf("unexpected store app response: top-level keys [%s], expected data object with store_app_id", topKeys(env)))
	}
	out := storeDetail{StoreAppID: scalar(d["store_app_id"]), Title: localized(d["title"]), Category: scalar(d["category"]),
		Tagline: localized(d["tagline"]), Description: capRunes(strings.TrimSpace(localized(d["description"])), storeDescriptionCap),
		Author: scalar(d["author"]), Developer: scalar(d["developer"]), Version: scalar(d["version"]),
		Architectures: stringList(d["architectures"]), Port: scalar(d["port_map"]), Scheme: scalar(d["scheme"]),
		Ports: []storeDescribed{}, Volumes: []storeDescribed{}, Envs: []storeDescribed{}}
	if apps, ok := d["apps"].(map[string]any); ok {
		main, _ := d["main"].(string)
		svc, ok := apps[main].(map[string]any)
		if !ok {
			for _, k := range slices.Sorted(maps.Keys(apps)) {
				if svc, ok = apps[k].(map[string]any); ok {
					break
				}
			}
		}
		out.Image = scalar(svc["image"])
		out.Ports, out.Volumes, out.Envs = describedList(svc["ports"]), describedList(svc["volumes"]), describedList(svc["envs"])
	}
	b, _ := json.Marshal(out)
	return text(string(b)), nil, nil
}

func addStoreDetail(s *mcp.Server, c *zimaos.Client) {
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_store_categories",
		Description: "List ZimaOS app store categories with id, name, description and app count. Use a name as the category of zimaos_store_apps.",
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			raw, err := c.Get(ctx, pathCategories)
			if err != nil {
				return fail(err)
			}
			return storeCategories(raw)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_store_app_detail",
		Description: "Detail of one app in the ZimaOS app store: description, version, image, and the ports, volumes and env variable names with their descriptions (no values). Use before zimaos_app_install_store.",
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, a storeDetailArgs) (*mcp.CallToolResult, any, error) {
			if !storeIDRE.MatchString(a.StoreAppID) {
				return fail(fmt.Errorf("store_app_id %q is invalid: use letters, digits, '.', '_' or '-'", a.StoreAppID))
			}
			raw, err := c.Get(ctx, pathStoreApp(a.StoreAppID))
			if err != nil {
				return fail(err)
			}
			return storeAppDetail(raw)
		})
}

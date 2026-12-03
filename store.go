package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const storeListCap = 100

type storeArgs struct {
	Query    string `json:"query,omitempty" jsonschema:"case-insensitive substring matched against store app id, title or tagline"`
	Category string `json:"category,omitempty" jsonschema:"store category, passed to the server"`
}

type storeApp struct {
	StoreAppID string `json:"store_app_id"`
	Title      string `json:"title"`
	Category   string `json:"category"`
	Tagline    string `json:"tagline"`
	Port       string `json:"port"`
	Installed  bool   `json:"installed"`
}

// localized picks en_us from a localised map, else the first value by key
// order. Plain strings pass through.
func localized(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if s, ok := t["en_us"].(string); ok {
			return s
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s, ok := t[k].(string); ok {
				return s
			}
		}
	}
	return ""
}

func scalar(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return fmt.Sprint(int64(t))
	}
	return ""
}

func topKeys(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

// storeApps turns a /v2/app_management/apps response into a filtered,
// sorted, capped result. An unexpected shape is an error, never an empty list.
func storeApps(raw []byte, query string) (*mcp.CallToolResult, any, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(err)
	}
	d, ok := env["data"].(map[string]any)
	if !ok {
		return fail(fmt.Errorf("unexpected store response: top-level keys [%s], expected data object", topKeys(env)))
	}
	list, ok := d["list"].(map[string]any)
	if !ok {
		return fail(fmt.Errorf("unexpected store response: data keys [%s], expected data.list object", topKeys(d)))
	}
	installed := map[string]bool{}
	if arr, ok := d["installed"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				installed[s] = true
			}
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	apps := []storeApp{}
	for id, v := range list {
		m, _ := v.(map[string]any)
		a := storeApp{StoreAppID: id, Title: localized(m["title"]), Category: scalar(m["category"]),
			Tagline: localized(m["tagline"]), Port: scalar(m["port_map"]), Installed: installed[id]}
		if q == "" || strings.Contains(strings.ToLower(id+"\n"+a.Title+"\n"+a.Tagline), q) {
			apps = append(apps, a)
		}
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].StoreAppID < apps[j].StoreAppID })
	more := 0
	if len(apps) > storeListCap {
		more = len(apps) - storeListCap
		apps = apps[:storeListCap]
	}
	out := map[string]any{"apps": apps}
	if more > 0 {
		out["note"] = fmt.Sprintf("%d more, narrow with query/category", more)
	}
	b, _ := json.Marshal(out)
	return text(string(b)), nil, nil
}

func addStore(s *mcp.Server, c *client) {
	mcp.AddTool(s, &mcp.Tool{Name: "zimaos_store_apps",
		Description: "Browse/search the ZimaOS app store. Returns store_app_id, title, category, tagline, port and installed flag (max 100). Use the store_app_id with zimaos_app_install_store.",
		Annotations: readOnly},
		func(ctx context.Context, _ *mcp.CallToolRequest, a storeArgs) (*mcp.CallToolResult, any, error) {
			path := "/v2/app_management/apps"
			if a.Category != "" {
				path += "?category=" + url.QueryEscape(a.Category)
			}
			raw, err := c.get(ctx, path)
			if err != nil {
				return fail(err)
			}
			return storeApps(raw, a.Query)
		})
}

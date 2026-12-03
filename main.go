// zimaos-mcp: read-only MCP server (stdio) for the ZimaOS HTTP API.
// Config via env: ZIMAOS_URL, ZIMAOS_USERNAME, ZIMAOS_PASSWORD.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type client struct {
	base, user, pass string
	http             *http.Client
	mu               sync.Mutex
	token            string
}

func (c *client) login() error {
	body, _ := json.Marshal(map[string]string{"username": c.user, "password": c.pass})
	resp, err := c.http.Post(c.base+"/v1/users/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("login failed: HTTP %d", resp.StatusCode)
	}
	var r struct {
		Data struct {
			Token struct {
				Access string `json:"access_token"`
			} `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.Data.Token.Access == "" {
		return fmt.Errorf("login: no access token in response")
	}
	c.token = r.Data.Token.Access
	return nil
}

// get performs an authenticated GET; logs in lazily and re-logs in once on 401.
func (c *client) get(path string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if c.token == "" {
			if err := c.login(); err != nil {
				return nil, err
			}
		}
		req, _ := http.NewRequest("GET", c.base+path, nil)
		req.Header.Set("Authorization", c.token)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 401 {
			c.token = ""
			continue
		}
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("GET %s: HTTP %d", path, resp.StatusCode)
		}
		return raw, nil
	}
	return nil, fmt.Errorf("GET %s: unauthorized after re-login", path)
}

type noArgs struct{}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func fail(err error) (*mcp.CallToolResult, any, error) {
	r := text(err.Error())
	r.IsError = true
	return r, nil, nil
}

// data extracts the "data" field and pretty-prints it, optionally transformed.
func data(raw []byte, f func(any) any) (*mcp.CallToolResult, any, error) {
	var env struct {
		Data any `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fail(err)
	}
	v := env.Data
	if f != nil {
		v = f(v)
	}
	out, _ := json.MarshalIndent(v, "", "  ")
	return text(string(out)), nil, nil
}

func addGet(s *mcp.Server, c *client, name, desc, path string, f func(any) any) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			raw, err := c.get(path)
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

func main() {
	log.SetOutput(os.Stderr)
	base := strings.TrimRight(os.Getenv("ZIMAOS_URL"), "/")
	user, pass := os.Getenv("ZIMAOS_USERNAME"), os.Getenv("ZIMAOS_PASSWORD")
	if base == "" || user == "" || pass == "" {
		log.Fatal("ZIMAOS_URL, ZIMAOS_USERNAME and ZIMAOS_PASSWORD must be set")
	}
	c := &client{base: base, user: user, pass: pass, http: &http.Client{Timeout: 15 * time.Second}}

	s := mcp.NewServer(&mcp.Implementation{Name: "zimaos-mcp", Version: "0.1.0"}, nil)
	addGet(s, c, "zimaos_system_hardware", "Hardware info (CPU arch, drive model) of the ZimaOS host.", "/v1/sys/hardware", nil)
	addGet(s, c, "zimaos_system_utilization", "Live utilization: CPU, GPU, memory, network, system disk.", "/v1/sys/utilization", nil)
	addGet(s, c, "zimaos_disks", "Physical disks with model, size, health, temperature, partitions.", "/v2/local_storage/disk", nil)
	addGet(s, c, "zimaos_storage", "Storage volumes: mount point, filesystem, size/used/avail, health.", "/v2/local_storage/storage", nil)
	addGet(s, c, "zimaos_raid", "RAID arrays configured on the host.", "/v2/local_storage/raid", nil)
	addGet(s, c, "zimaos_apps", "Installed apps with name, title, status, port and store id.", "/v2/app_management/web/appgrid",
		keep("name", "title", "status", "app_type", "port", "scheme", "store_app_id"))

	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

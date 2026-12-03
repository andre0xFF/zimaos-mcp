// Package zimaos is an authenticated HTTP client for the ZimaOS API.
package zimaos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/andre0xFF/zimaos-mcp/internal/logging"
)

// StatusError is returned for a non-2xx, non-401 response. Body is ZimaOS's own
// error text (at most errBodyMax bytes), never request data.
type StatusError struct {
	Method string
	Path   string
	Code   int
	Body   string
}

func (e *StatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("%s %s: HTTP %d", e.Method, e.Path, e.Code)
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.Code, e.Body)
}

// PathLogin is the login endpoint; the only request this client sends that is not
// a caller-chosen path.
const PathLogin = "/v1/users/login"

const (
	errBodyMax = 512
	// MaxResponseBytes caps how much of a response body is read.
	MaxResponseBytes = 8 << 20
)

// errorText extracts the upstream BaseResponse "message", else the trimmed raw text.
func errorText(raw []byte) string {
	var r struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &r) == nil && strings.TrimSpace(r.Message) != "" {
		return strings.TrimSpace(r.Message)
	}
	return strings.TrimSpace(string(raw))
}

// Client talks to one ZimaOS host. It logs in lazily, reuses the token, and
// re-logs in once when a request is rejected with 401. It is safe for
// concurrent use.
type Client struct {
	base, user, pass string
	http             *http.Client
	mu               sync.Mutex
	token            string
}

// New returns a Client for base (e.g. "http://zimaos.local"; a trailing
// slash is ignored). A nil hc uses a client with a 15 s timeout.
func New(base, user, pass string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{base: strings.TrimRight(base, "/"), user: user, pass: pass, http: hc}
}

// login must be called with c.mu held; it is the only writer of c.token.
func (c *Client) login(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"username": c.user, "password": c.pass})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+PathLogin, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes))
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		slog.Error("ZimaOS login failed", "status", resp.StatusCode)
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
		var top map[string]any
		if json.Unmarshal(raw, &top) != nil {
			return fmt.Errorf("login: no access token in response (body is not a JSON object)")
		}
		if d, ok := top["data"].(map[string]any); ok {
			return fmt.Errorf("login: no access token in response; keys under data [%s]", sortedKeys(d))
		}
		return fmt.Errorf("login: no access token in response; top-level keys [%s]", sortedKeys(top))
	}
	c.token = r.Data.Token.Access
	slog.Info("logged in to ZimaOS")
	return nil
}

// tokenFor returns a usable token. If failed is non-empty it is a token the server
// just rejected: re-login only if nobody else already replaced it, so concurrent
// 401s cause exactly one login. The lock is held only here, never for the request.
func (c *Client) tokenFor(ctx context.Context, failed string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == "" || c.token == failed {
		c.token = ""
		if err := c.login(ctx); err != nil {
			return "", err
		}
	}
	return c.token, nil
}

// Get performs an authenticated GET and returns the response body.
func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	return c.Do(ctx, http.MethodGet, path, nil, "", "")
}

// Do performs an authenticated request; logs in lazily and re-logs in once on 401.
// accept is sent as the Accept header when non-empty.
func (c *Client) Do(ctx context.Context, method, path string, body []byte, contentType, accept string) ([]byte, error) {
	tok, err := c.tokenFor(ctx, "")
	if err != nil {
		return nil, err
	}
	for attempt := range 2 {
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", tok)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		start := time.Now()
		resp, err := c.http.Do(req)
		if err != nil {
			slog.Warn("upstream request failed", "method", method, "path", logging.Path(path), "duration", time.Since(start).Round(time.Millisecond), "error", err)
			return nil, err
		}
		status := resp.StatusCode
		slog.Debug("upstream request", "method", method, "path", logging.Path(path), "status", status, "duration", time.Since(start).Round(time.Millisecond))
		var raw []byte
		if status >= 200 && status <= 299 {
			raw, err = io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes))
		} else {
			raw, err = io.ReadAll(io.LimitReader(resp.Body, errBodyMax))
		}
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s %s: reading response: %w", method, path, err)
		}
		if status == http.StatusUnauthorized {
			slog.Warn("upstream returned 401", "method", method, "path", logging.Path(path), "attempt", attempt+1)
			if attempt == 0 {
				if tok, err = c.tokenFor(ctx, tok); err != nil {
					return nil, err
				}
			}
			continue
		}
		if status < 200 || status > 299 {
			return nil, &StatusError{Method: method, Path: path, Code: status, Body: errorText(raw)}
		}
		return raw, nil
	}
	return nil, fmt.Errorf("%s %s: unauthorized after re-login", method, path)
}

// sortedKeys lists map keys (never values) for shape-drift error messages.
func sortedKeys(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

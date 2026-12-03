package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// statusError is returned for a non-2xx, non-401 response. body is ZimaOS's own
// error text (at most errBodyMax bytes), never request data.
type statusError struct {
	method string
	path   string
	code   int
	body   string
}

func (e *statusError) Error() string {
	if e.body == "" {
		return fmt.Sprintf("%s %s: HTTP %d", e.method, e.path, e.code)
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.method, e.path, e.code, e.body)
}

const (
	errBodyMax  = 512
	respBodyMax = 8 << 20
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

type client struct {
	base, user, pass string
	http             *http.Client
	mu               sync.Mutex
	token            string
}

// login must be called with c.mu held; it is the only writer of c.token.
func (c *client) login(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"username": c.user, "password": c.pass})
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/v1/users/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, respBodyMax))
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	if resp.StatusCode != 200 {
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
		return fmt.Errorf("login: no access token in response")
	}
	c.token = r.Data.Token.Access
	slog.Info("logged in to ZimaOS")
	return nil
}

// tokenFor returns a usable token. If failed is non-empty it is a token the server
// just rejected: re-login only if nobody else already replaced it, so concurrent
// 401s cause exactly one login. The lock is held only here, never for the request.
func (c *client) tokenFor(ctx context.Context, failed string) (string, error) {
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

// get performs an authenticated GET.
func (c *client) get(ctx context.Context, path string) ([]byte, error) {
	return c.do(ctx, "GET", path, nil, "", "")
}

// do performs an authenticated request; logs in lazily and re-logs in once on 401.
// accept is sent as the Accept header when non-empty.
func (c *client) do(ctx context.Context, method, path string, body []byte, contentType, accept string) ([]byte, error) {
	tok, err := c.tokenFor(ctx, "")
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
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
			slog.Warn("upstream request failed", "method", method, "path", logPath(path), "duration", time.Since(start).Round(time.Millisecond), "error", err)
			return nil, err
		}
		status := resp.StatusCode
		slog.Debug("upstream request", "method", method, "path", logPath(path), "status", status, "duration", time.Since(start).Round(time.Millisecond))
		var raw []byte
		if status >= 200 && status <= 299 {
			raw, err = io.ReadAll(io.LimitReader(resp.Body, respBodyMax))
		} else {
			raw, err = io.ReadAll(io.LimitReader(resp.Body, errBodyMax))
		}
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s %s: reading response: %w", method, path, err)
		}
		if status == 401 {
			slog.Warn("upstream returned 401", "method", method, "path", logPath(path), "attempt", attempt+1)
			if attempt == 0 {
				if tok, err = c.tokenFor(ctx, tok); err != nil {
					return nil, err
				}
			}
			continue
		}
		if status < 200 || status > 299 {
			return nil, &statusError{method: method, path: path, code: status, body: errorText(raw)}
		}
		return raw, nil
	}
	return nil, fmt.Errorf("%s %s: unauthorized after re-login", method, path)
}

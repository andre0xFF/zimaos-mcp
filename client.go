package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
)

// statusError is returned by get for a non-200, non-401 response.
type statusError struct {
	path string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.path, e.code) }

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
			return nil, &statusError{path: path, code: resp.StatusCode}
		}
		return raw, nil
	}
	return nil, fmt.Errorf("GET %s: unauthorized after re-login", path)
}

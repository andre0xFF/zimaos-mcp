package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSlowCallDoesNotBlockFast(t *testing.T) {
	release := make(chan struct{})
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/users/login":
			w.Write([]byte(loginOK))
		case "/slow":
			<-release
			w.Write([]byte(`{}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	defer close(release)
	if _, err := c.get(context.Background(), "/fast"); err != nil { // warm token
		t.Fatal(err)
	}
	done := make(chan string, 2)
	go func() { c.get(context.Background(), "/slow"); done <- "slow" }()
	time.Sleep(50 * time.Millisecond)
	go func() { c.get(context.Background(), "/fast"); done <- "fast" }()
	select {
	case first := <-done:
		if first != "fast" {
			t.Fatalf("first = %s", first)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fast call blocked behind slow call")
	}
	release <- struct{}{}
}

func TestContextCancelAbortsRequest(t *testing.T) {
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.get(ctx, "/hang")
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
}

func TestConcurrent401CausesOneRelogin(t *testing.T) {
	var logins int32
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			n := atomic.AddInt32(&logins, 1)
			w.Write([]byte(`{"data":{"token":{"access_token":"tok` + string(rune('0'+n)) + `"}}}`))
			return
		}
		if r.Header.Get("Authorization") != "tok2" {
			time.Sleep(50 * time.Millisecond) // let all callers see the 401
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	if _, err := c.tokenFor(context.Background(), ""); err != nil { // tok1
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.get(context.Background(), "/x"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if logins != 2 {
		t.Fatalf("logins=%d, want 2", logins)
	}
}

func TestErrorBodies(t *testing.T) {
	for name, tc := range map[string]struct {
		code         int
		body, expect string
	}{
		"json message": {400, `{"message":"networks.external is required"}`, "GET /x: HTTP 400: networks.external is required"},
		"plain text":   {500, " boom happened\n", "GET /x: HTTP 500: boom happened"},
		"json no msg":  {422, `{"code":1}`, `GET /x: HTTP 422: {"code":1}`},
		"empty":        {503, ``, "GET /x: HTTP 503"},
	} {
		t.Run(name, func(t *testing.T) {
			c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/users/login" {
					w.Write([]byte(loginOK))
					return
				}
				w.WriteHeader(tc.code)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := c.get(context.Background(), "/x")
			if err == nil || err.Error() != tc.expect {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestOversizedBodies(t *testing.T) {
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		big := []byte(strings.Repeat("a", respBodyMax+1024))
		if r.URL.Path == "/err" {
			w.WriteHeader(500)
		}
		w.Write(big)
	}))
	defer srv.Close()
	raw, err := c.get(context.Background(), "/ok")
	if err != nil || len(raw) != respBodyMax {
		t.Fatalf("len=%d err=%v", len(raw), err)
	}
	_, err = c.get(context.Background(), "/err")
	se, ok := err.(*statusError)
	if !ok || len(se.body) != errBodyMax {
		t.Fatalf("err = %T %v", err, err)
	}
}

func TestAcceptHeader(t *testing.T) {
	var got string
	c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/users/login" {
			w.Write([]byte(loginOK))
			return
		}
		got = r.Header.Get("Accept")
	}))
	defer srv.Close()
	c.do(context.Background(), "GET", "/x", nil, "", "application/yaml")
	if got != "application/yaml" {
		t.Fatalf("Accept=%q", got)
	}
}

func TestLoginMissingTokenListsKeysOnly(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"under data": {`{"data":{"jwt":"SECRETVALUE","user":{}}}`, "keys under data [jwt, user]"},
		"no data":    {`{"result":"SECRETVALUE"}`, "top-level keys [result]"},
	} {
		c, srv := newClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(tc.body)) }))
		_, err := c.get(context.Background(), "/x")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "SECRETVALUE") {
			t.Fatalf("%s: err=%v", name, err)
		}
	}
}

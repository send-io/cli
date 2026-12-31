package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// SENDIO-1272: a request the server never answers ends with a clear
// timeout error (exit 4, request_timeout) instead of hanging.
func TestDoTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c := &Client{BaseURL: srv.URL, Timeout: 100 * time.Millisecond}
	start := time.Now()
	_, err := c.Do(context.Background(), &Request{Method: "GET", Path: "/emails"})
	var e *Error
	if !errors.As(err, &e) || e.Code != "request_timeout" || e.Exit != ExitNetwork || !strings.Contains(e.Message, "within 100ms") {
		t.Fatalf("err = %#v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not time out")
	}
}

// A stream is bounded only until it connects: once the headers are in, it
// keeps flowing past the timeout.
func TestStreamTimeoutOnlyWhileConnecting(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		for i := 0; i < 3; i++ {
			time.Sleep(80 * time.Millisecond)
			io.WriteString(w, "x\n")
			w.(http.Flusher).Flush()
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Timeout: 100 * time.Millisecond}
	if _, err := c.Stream(context.Background(), &Request{Method: "GET", Path: "/slow"}); err == nil || !strings.Contains(err.Error(), "No answer") {
		t.Fatalf("slow connect: %v", err)
	}
	resp, err := c.Stream(context.Background(), &Request{Method: "GET", Path: "/ok"})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || string(b) != "x\nx\nx\n" {
		t.Fatalf("stream cut: %q %v", b, err)
	}
}

func TestCheckAuthTarget(t *testing.T) {
	c := &Client{BaseURL: "https://api.send.io"}
	cases := []struct {
		target string
		want   string // "" = allowed, else a substring of the error
	}{
		{"https://api.send.io/domains", ""},
		{"https://API.send.io/domains?a=1", ""},
		{"https://evil.example/x", "only sent to the configured API host, api.send.io"},
		{"http://api.send.io/x", "plain http"},
		{"https://api.send.io.evil.example/x", "only sent to the configured API host"},
	}
	for _, tc := range cases {
		err := c.CheckAuthTarget(tc.target)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error()+" "+err.(*Error).Hint, tc.want)) {
			t.Errorf("%s: got %v, want %q", tc.target, err, tc.want)
		}
	}

	if err := (&Client{BaseURL: "http://evil.example"}).CheckAuthTarget("http://evil.example/x"); err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Errorf("http non-loopback base: got %v", err)
	}
	for _, h := range []string{"localhost:8080", "127.0.0.1:9", "[::1]:9"} {
		if err := (&Client{BaseURL: "http://" + h}).CheckAuthTarget("http://" + h + "/x"); err != nil {
			t.Errorf("loopback %s refused: %v", h, err)
		}
	}
}

func TestDoSendsKeyOnlyToBaseHost(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached the other host")
	}))
	defer other.Close()

	c := &Client{BaseURL: srv.URL, Auth: StaticToken("k")}
	if _, err := c.Do(context.Background(), &Request{Path: srv.URL + "/x"}); err != nil || got != "Bearer k" {
		t.Fatalf("same host: err=%v auth=%q", err, got)
	}
	if _, err := c.Do(context.Background(), &Request{Path: other.URL + "/x"}); err == nil {
		t.Fatal("other host was not refused")
	}
}

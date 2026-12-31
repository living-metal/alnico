package provider

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		hint   string
		calls  int32
	}{
		{"request timeout", 408, "0", 3},
		{"rate limit", 429, "0", 3},
		{"internal error", 500, "0", 3},
		{"bad gateway", 502, "0", 3},
		{"unavailable", 503, "0", 3},
		{"gateway timeout", 504, "0", 3},
		{"over budget", 429, "60", 1},
		{"invalid retry delay", 429, "later", 1},
		{"future date", 503, time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), 1},
		{"past date", 503, time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), 3},
		{"timeout", 0, "", 3},
		{"oversize", 200, "", 1},
		{"gone is not proof of cursor expiry", 410, "", 1},
		{"bad request", 400, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.status == 0 {
					<-r.Context().Done()
					return
				}
				w.Header().Set("Retry-After", tc.hint)
				w.WriteHeader(tc.status)
				if tc.status == 200 {
					_, _ = w.Write([]byte(strings.Repeat(" ", 1<<20) + `{"available_from":"2026-03-01T00:00:00Z","as_of":"2026-03-04T00:00:00Z","records":[]}`))
				}
			}))
			defer server.Close()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/refunds?cursor=private-cursor", nil)
			if err != nil {
				t.Fatal(err)
			}
			client := server.Client()
			client.Timeout = 200 * time.Millisecond
			_, err = getPage(req, client, 3*time.Second)
			if tc.hint != "" && !errors.Is(err, ErrUnavailable) {
				t.Fatal("lost provider error while handling Retry-After", err)
			}
			if err == nil || strings.Contains(err.Error(), "private-cursor") || calls.Load() != tc.calls || errors.Is(err, ErrCursor) {
				t.Fatal(calls.Load(), err)
			}
		})
	}
}

func TestTruncatedPage(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Length", "20")
		_, _ = w.Write([]byte("partial"))
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	body, err := getPage(req, server.Client(), 3*time.Second)
	if !errors.Is(err, ErrUnavailable) || len(body) != 0 || calls.Load() != 3 {
		t.Fatal(string(body), calls.Load(), err)
	}
}

func TestRetryAfter(t *testing.T) {
	var calls atomic.Int32
	start := time.Now()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		_, _ = w.Write([]byte(`{"available_from":"2026-03-01T00:00:00Z","as_of":"2026-03-04T00:00:00Z","records":[]}`))
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := getPage(req, server.Client(), 3*time.Second); err != nil || calls.Load() != 2 || time.Since(start) < time.Second {
		t.Fatal(calls.Load(), err)
	}
}

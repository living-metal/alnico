package provider

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/living-metal/alnico/internal/contract"
)

func TestHTTPBudget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		hint   string
		calls  int32
	}{
		{"rate limit", 429, "0", 3},
		{"unavailable", 503, "0", 3},
		{"over budget", 429, "60", 1},
		{"future date", 503, time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), 1},
		{"timeout", 0, "", 3},
		{"oversize", 200, "", 1},
		{"expired", 410, "", 1},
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
			_, err := httpReader(server.URL, 200*time.Millisecond, 3*time.Second)(t.Context(), contract.Request{}, "private-cursor")
			if err == nil || strings.Contains(err.Error(), "private-cursor") || calls.Load() != tc.calls || errors.Is(err, ErrCursor) != (tc.status == 410) {
				t.Fatal(calls.Load(), err)
			}
		})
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
	if _, err := HTTP(server.URL)(t.Context(), contract.Request{}, ""); err != nil || calls.Load() != 2 || time.Since(start) < time.Second {
		t.Fatal(calls.Load(), err)
	}
}

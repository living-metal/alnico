package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

var errResponseTooLarge = errors.New("provider response exceeds 1 MiB")
var errPage = errors.New("invalid provider page: check source and preview again")

func getPage(req *http.Request, client *http.Client, budget time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(req.Context(), budget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for attempt := range 3 {
		body, delay, err := fetch(req.Clone(ctx), client)
		if err == nil || delay < 0 || attempt == 2 || delay >= time.Until(deadline) {
			return body, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, ErrUnavailable
}

var ErrUnavailable = errors.New("provider unavailable: retry from the safe checkpoint")

// A negative delay marks a permanent failure. Never forward a transport
// error to the operator: the request URL contains the opaque cursor.
func fetch(req *http.Request, client *http.Client) ([]byte, time.Duration, error) {
	const backoff = 100 * time.Millisecond
	resp, err := client.Do(req)
	if err != nil {
		return nil, backoff, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, -1, errors.New("provider denied access: check credentials and read permissions")
	case 408, 429, 500, 502, 503, 504:
		delay := backoff
		if hint := resp.Header.Get("Retry-After"); hint != "" {
			if seconds, err := strconv.ParseUint(hint, 10, 32); err == nil {
				delay = time.Duration(seconds) * time.Second
			} else if when, err := http.ParseTime(hint); err == nil {
				delay = max(0, time.Until(when))
			} else {
				delay = -1
			}
		}
		return nil, delay, fmt.Errorf("HTTP %d: %w", resp.StatusCode, ErrUnavailable)
	default:
		return nil, -1, fmt.Errorf("provider returned HTTP %d: check request and preview again", resp.StatusCode)
	}
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, backoff, ErrUnavailable
	}
	if len(b) > limit {
		return nil, -1, errResponseTooLarge
	}
	return b, 0, nil
}

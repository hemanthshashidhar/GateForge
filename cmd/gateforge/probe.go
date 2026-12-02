package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"
)

// Only local demo endpoints are accepted by the image health-check command.
func probe(ctx context.Context, target string) error {
	switch target {
	case "http://127.0.0.1:9091/status", "http://127.0.0.1:8101/health", "http://127.0.0.1:8102/health":
	default:
		return fmt.Errorf("unknown probe target")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", target, nil)
	if e != nil {
		return e
	}
	if target == "http://127.0.0.1:9091/status" {
		req.Header.Set("X-Admin-Key", os.Getenv("GATEFORGE_ADMIN_KEY"))
	}
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, e := client.Do(req)
	if e != nil {
		return e
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("probe HTTP %d", r.StatusCode)
	}
	return nil
}

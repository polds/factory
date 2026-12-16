package tf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// allow rejects the publish calls the product does not make: merge, ready,
// label, review, and comment. GitHub is read-only from this driver.
func allow(method, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	p := u.Path
	switch {
	case strings.Contains(p, "/merge"),
		strings.Contains(p, "/labels"),
		strings.Contains(p, "/reviews"),
		strings.Contains(p, "/requested_reviewers"),
		strings.Contains(p, "/comments"):
		return errors.New("publish merge, ready, label, review, or comment is forbidden")
	}
	if strings.Contains(p, "/repos/") && method != http.MethodGet {
		return errors.New("github write is forbidden")
	}
	return nil
}

func doJSON(ctx context.Context, client *http.Client, method, rawURL, key string, body []byte, redact []string) (int, []byte, error) {
	if err := allow(method, rawURL); err != nil {
		return 0, nil, err
	}
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		return 0, nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, got, fmt.Errorf("%s %s: status %d auth=%s body=%s",
			method, req.URL.Path, resp.StatusCode, headerNames(req), clip(redactAll(got, redact), 200))
	}
	return resp.StatusCode, got, nil
}

func headerNames(req *http.Request) string {
	names := make([]string, 0, len(req.Header))
	for name := range req.Header {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ",")
}

func redactAll(body []byte, secrets []string) string {
	out := string(body)
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		out = strings.ReplaceAll(out, secret, "[redacted]")
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

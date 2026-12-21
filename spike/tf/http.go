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

// apiReadCap is the factoryd response cap. A larger body fails the call.
const apiReadCap = 1 << 20

// githubReadCap is the GitHub pull-list response cap.
const githubReadCap = 10 << 20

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
	got, err := readCap(resp.Body, apiReadCap)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, got, fmt.Errorf("%s %s: status %d auth=%s body=%s",
			method, req.URL.Path, resp.StatusCode, headerNames(req), clip(redactAll(got, redact), 200))
	}
	return resp.StatusCode, got, nil
}

func readCap(body io.Reader, cap int64) ([]byte, error) {
	got, err := io.ReadAll(io.LimitReader(body, cap+1))
	if err != nil {
		return nil, err
	}
	if int64(len(got)) > cap {
		return nil, fmt.Errorf("response exceeds %d bytes", cap)
	}
	return got, nil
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

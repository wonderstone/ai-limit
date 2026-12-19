package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestAllRoutes(t *testing.T) {
	want := []string{"/health", "/quota", "/v1/quota", "/quota/codex", "/quota/claude", "/quota/copilot",
		"/quota/grok", "/quota/venice", "/quota/runninghub", "/quota/cloudflare", "/quota/google-flow"}
	var pythonPaths, goPaths []string
	transport := transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.RawQuery != "" {
			t.Error("unexpected request", r.Method, r.URL)
		}
		switch r.Host {
		case "python.test":
			pythonPaths = append(pythonPaths, r.URL.Path)
			return reply(200, `{"checked_at":"2026-01-01T00:00:00Z","balance":1.00}`), nil
		case "go.test":
			goPaths = append(goPaths, r.URL.Path)
			return reply(200, `{"balance":1,"checked_at":"2026-01-01T00:00:01Z"}`), nil
		default:
			t.Error("unexpected host", r.Host)
			return nil, errors.New("unexpected host")
		}
	})
	args := []string{"--python-url", "http://python.test/", "--go-url", "http://go.test", "--tolerance", "1s"}
	var out, stderr bytes.Buffer
	var result report
	if code := run(args, &out, &stderr, transport); code != 0 || json.Unmarshal(out.Bytes(), &result) != nil ||
		!result.Match || len(result.Checks) != len(want) {
		t.Fatalf("exit %d, stderr %s, report %s", code, &stderr, &out)
	}
	if !slices.Equal(pythonPaths, want) || !slices.Equal(goPaths, want) {
		t.Fatalf("routes %v vs %v", pythonPaths, goPaths)
	}
	for i, c := range result.Checks {
		if c.Path != want[i] || !c.Match || c.PythonStatus != 200 || c.GoStatus != 200 || c.Error != "" {
			t.Errorf("bad result %+v", c)
		}
	}
}

func TestMismatchReport(t *testing.T) {
	transport := transportFunc(func(r *http.Request) (*http.Response, error) {
		const good = `{"balance":"PRIVATE"}`
		if r.Host == "127.0.0.1:17665" {
			switch r.URL.Path {
			case "/health":
				return reply(200, `{"balance":1}`), nil
			case "/quota":
				return reply(503, good), nil
			case "/v1/quota":
				return reply(200, "PRIVATE"), nil
			case "/quota/codex":
				return nil, errors.New("PRIVATE")
			case "/quota/claude":
				resp := reply(302, good)
				resp.Header = http.Header{"Location": {"/PRIVATE"}}
				return resp, nil
			}
		}
		return reply(200, good), nil
	})
	var out bytes.Buffer
	var result report
	if code := run(nil, &out, io.Discard, transport); code != 1 || json.Unmarshal(out.Bytes(), &result) != nil ||
		result.Match || len(result.Checks) != 11 || strings.Contains(out.String(), "PRIVATE") {
		t.Fatalf("unexpected report or leaked data, exit %d", code)
	}
	for i, c := range result.Checks {
		if c.Match != (i >= 5) || c.Match != (c.Error == "") {
			t.Errorf("unexpected result %+v", c)
		}
	}
	if !strings.Contains(result.Checks[0].Error, "$.balance") || result.Checks[1].GoStatus != 503 ||
		result.Checks[3].GoStatus != 0 || result.Checks[4].GoStatus != 302 {
		t.Error("missing mismatch details")
	}
}

func TestCacheAgeFlags(t *testing.T) {
	transport := transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Host == "127.0.0.1:17665" {
			return reply(200, `{"fetched_at":"2026-01-01T00:00:03Z","cache":{"age_seconds":10}}`), nil
		}
		return reply(200, `{"fetched_at":"2026-01-01T00:00:00Z","cache":{"age_seconds":0}}`), nil
	})
	for _, c := range []struct {
		name      string
		args      []string
		ignored   bool
		tolerance string
		mismatch  string
	}{
		{"default", nil, false, "5s", "$.cache.age_seconds"},
		{"within tolerance", []string{"--tolerance", "10s"}, false, "10s", ""},
		{"ignore age", []string{"--ignore-cache-age"}, true, "5s", ""},
		{"timestamp still checked", []string{"--ignore-cache-age", "--tolerance", "2s"}, true, "2s", "$.fetched_at"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			var result report
			wantMatch := c.mismatch == ""
			code := run(c.args, &out, io.Discard, transport)
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatalf("invalid report (exit %d): %v", code, err)
			}
			if (code == 0) != wantMatch || result.Match != wantMatch || result.IgnoreCacheAge != c.ignored ||
				result.Tolerance != c.tolerance || len(result.Checks) != len(paths) {
				t.Fatalf("unexpected result (exit %d): %+v", code, result)
			}
			if !wantMatch && !strings.HasPrefix(result.Checks[0].Error, c.mismatch+":") {
				t.Fatalf("expected mismatch at %s, got %s", c.mismatch, result.Checks[0].Error)
			}
		})
	}
}

func TestInvalidFlags(t *testing.T) {
	for _, args := range [][]string{{"--timeout", "0"}, {"--tolerance", "-1s"}, {"--python-url", "not-a-url"}, {"--go-url", "http://localhost/?fresh=1"}} {
		if run(args, io.Discard, io.Discard, nil) != 2 {
			t.Errorf("accepted %v", args)
		}
	}
}

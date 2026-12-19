// Command ai-limit-parity compares two running ai-limit APIs without saving
// quota payloads or printing their values.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/parity"
)

var paths = []string{
	"/health", "/quota", "/v1/quota",
	"/quota/codex", "/quota/claude", "/quota/copilot", "/quota/grok",
	"/quota/venice", "/quota/runninghub", "/quota/cloudflare", "/quota/google-flow",
}

type check struct {
	Path         string `json:"path"`
	PythonStatus int    `json:"python_status"`
	GoStatus     int    `json:"go_status"`
	Match        bool   `json:"match"`
	Error        string `json:"error,omitempty"`
}

type report struct {
	Match          bool    `json:"match"`
	Tolerance      string  `json:"tolerance"`
	IgnoreCacheAge bool    `json:"ignore_cache_age,omitempty"`
	Checks         []check `json:"checks"`
}

type response struct {
	status int
	body   []byte
	err    string
}

func fetch(client *http.Client, endpoint string) response {
	resp, err := client.Get(endpoint)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return response{err: "request timed out"}
		}
		return response{err: "request failed"}
	}
	defer resp.Body.Close()
	r := response{status: resp.StatusCode}
	r.body, err = io.ReadAll(io.LimitReader(resp.Body, parity.MaxBytes+1))
	if err != nil {
		r.err = "response read failed"
	} else if len(r.body) > parity.MaxBytes {
		r.err = "oversized response"
	}
	return r
}

func compare(client *http.Client, pythonURL, goURL, path string, options parity.Options) check {
	// Probe the same path at the same time to minimize clock skew, but
	// finish each pair before starting the next set of provider probes.
	var py, goAPI response
	var wg sync.WaitGroup
	wg.Go(func() { py = fetch(client, pythonURL+path) })
	wg.Go(func() { goAPI = fetch(client, goURL+path) })
	wg.Wait()

	c := check{Path: path, PythonStatus: py.status, GoStatus: goAPI.status}
	switch {
	case py.err != "":
		c.Error = "python: " + py.err
	case goAPI.err != "":
		c.Error = "go: " + goAPI.err
	case py.status != http.StatusOK || goAPI.status != http.StatusOK:
		c.Error = "expected HTTP 200 from both servers"
	default:
		if err := parity.CompareWithOptions(py.body, goAPI.body, options); err != nil {
			c.Error = err.Error()
		}
	}
	c.Match = c.Error == ""
	return c
}

func validBase(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") &&
		u.Hostname() != "" && u.User == nil && !strings.ContainsAny(raw, "?#")
}

func run(args []string, out, stderr io.Writer, transport http.RoundTripper) int {
	flags := flag.NewFlagSet("ai-limit-parity", flag.ContinueOnError)
	flags.SetOutput(stderr)
	pythonURL := flags.String("python-url", "http://127.0.0.1:17655", "Python API base URL")
	goURL := flags.String("go-url", "http://127.0.0.1:17665", "Go API base URL")
	timeout := flags.Duration("timeout", 15*time.Second, "timeout per request")
	tolerance := flags.Duration("tolerance", 5*time.Second, "allowed drift for observation times and durations")
	ignoreCacheAge := flags.Bool("ignore-cache-age", false, "ignore numeric differences in age_seconds and cache_age_seconds")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || *timeout <= 0 || *tolerance < 0 || !validBase(*pythonURL) || !validBase(*goURL) {
		fmt.Fprintln(stderr, "expected HTTP(S) base URLs, positive timeout and nonnegative tolerance")
		return 2
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       *timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	options := parity.Options{Tolerance: *tolerance, IgnoreCacheAge: *ignoreCacheAge}
	result := report{Match: true, Tolerance: tolerance.String(), IgnoreCacheAge: *ignoreCacheAge}
	py, goAPI := strings.TrimRight(*pythonURL, "/"), strings.TrimRight(*goURL, "/")
	for _, path := range paths {
		c := compare(client, py, goAPI, path, options)
		result.Checks = append(result.Checks, c)
		result.Match = result.Match && c.Match
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		fmt.Fprintln(stderr, "could not write parity report")
		return 1
	}
	if !result.Match {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, nil))
}

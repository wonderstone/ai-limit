// Package providers collects usage using explicitly supplied, provider-scoped sessions.
// Configure Client before sharing it. A zero Client uses the standard HTTP transport.
package providers

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	UserAgent = "ai-limit/0.4.16"
	ChatGPTUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
)

type Data = map[string]any

// Client is safe for concurrent use once configured. Do not copy it after
// first use; share a pointer.
type Client struct {
	HTTP    *http.Client
	Timeout time.Duration
	Now     func() time.Time
	BaseURL string // Optional local test server. Never set from a provider response.

	// codexInvalidated records, per Codex account, when this client last saw
	// an authoritative empty or zero credit state. Cached batch files observed
	// at or before it are refused, even when the client may not delete them.
	codexMu          sync.Mutex
	codexInvalidated map[string]time.Time
	// codexBatchOrigin maps each cached batch observation this client served
	// (UnixNano) to its account, so invalidation stays account-scoped without
	// putting the account on any row. "" marks an ambiguous instant.
	codexBatchOrigin map[int64]string
}

// Session belongs to one origin and one account. CacheDir, LogDir and CLIPath
// opt into local state. Do not reuse browser sessions across providers.
type Session struct {
	Cookies                                                               []http.Cookie // Optional host- or domain-scoped jar for Google Flow.
	Cookie, Token, AccountID, Profile, OrgID, ProjectID, BaseURL          string
	RefreshToken, ClientID, ClientSecret, CacheDir, LogDir, CLIPath, CSRF string
	Source, SiteToken, Binding                                            string
	SiteTokens                                                            []string
	Snapshot                                                              Data
	Expiry                                                                time.Time
	Force                                                                 bool
	// CacheReadOnly still reads CacheDir but never creates or writes it
	// (RunningHub points cache), for processes that do not own the cache.
	CacheReadOnly bool
}

func (Session) String() string { return "[redacted session]" }

func (Session) GoString() string { return "[redacted session]" }

func (Session) MarshalJSON() ([]byte, error) { return []byte(`"[redacted session]"`), nil }

type Error struct {
	Code   string
	Status int
	Auth   bool
}

func (e *Error) Error() string { return e.Code }

func fail(code string, auth bool) error { return &Error{Code: code, Auth: auth} }

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	d := c.Timeout
	if d <= 0 {
		d = 15 * time.Second
	}
	return context.WithTimeout(ctx, d)
}

func obj(v any) Data { m, _ := v.(Data); return m }

func arr(v any) []any {
	switch a := v.(type) {
	case []any:
		return a
	case []Data:
		b := make([]any, len(a))
		for i := range a {
			b[i] = a[i]
		}
		return b
	case []string:
		b := make([]any, len(a))
		for i := range a {
			b[i] = a[i]
		}
		return b
	}
	return nil
}

func str(v any) string { s, _ := v.(string); return s }

func number(v any) (float64, bool) {
	var n float64
	var err error
	switch x := v.(type) {
	case float64:
		n = x
	case float32:
		n = float64(x)
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case uint64:
		n = float64(x)
	case json.Number:
		n, err = x.Float64()
	case string:
		n, err = strconv.ParseFloat(strings.TrimSpace(x), 64)
	default:
		return 0, false
	}
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n, true
}

func num(v any) float64 { n, _ := number(v); return n }

func iso(t time.Time) string { return t.Local().Format("2006-01-02T15:04:05-07:00") }

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fail("read_failed", false)
	}
	if int64(len(b)) > limit {
		return nil, fail("response_too_large", false)
	}
	return b, nil
}

func (c *Client) requestHeaders(ctx context.Context, method, endpoint string, headers map[string]string, body []byte, limit int64) ([]byte, http.Header, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	if limit <= 0 {
		limit = 1 << 20
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.Host == "" {
		return nil, nil, fail("invalid_endpoint", false)
	}
	if c.BaseURL != "" {
		base, e := url.Parse(c.BaseURL)
		if e != nil || base.User != nil || !loopback(base) {
			return nil, nil, fail("invalid_test_origin", false)
		}
		u.Scheme = base.Scheme
		u.Host = base.Host
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u)) {
		return nil, nil, fail("invalid_endpoint", false)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, fail("invalid_request", false)
	}
	req.Header.Set("User-Agent", UserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	hc := http.Client{}
	if c.HTTP != nil {
		hc = *c.HTTP
	}
	// Cookies, custom authorization headers and POST bodies must stay on this origin.
	hc.Jar = nil
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	res, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, context.DeadlineExceeded
		}
		return nil, nil, fail("transport_error", false)
	}
	defer res.Body.Close()
	status := res.StatusCode
	if status < 200 || status >= 300 {
		code := "http_" + strconv.Itoa(status)
		if status == 401 && u.Path == "/backend-api/codex/usage" {
			b, _ := readBounded(res.Body, 65536)
			if bytes.Contains(b, []byte("token is expired")) {
				code = "session_expired"
			}
		}
		return nil, res.Header, &Error{Code: code, Status: status, Auth: status == 401 || status == 403}
	}
	b, err := readBounded(res.Body, limit)
	if err == nil && bytes.HasPrefix(b, []byte{31, 139}) {
		gz, e := gzip.NewReader(bytes.NewReader(b))
		if e != nil {
			return nil, nil, fail("invalid_gzip", false)
		}
		b, err = readBounded(gz, limit)
		gz.Close()
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	h := res.Header.Clone()
	if h == nil {
		h = make(http.Header)
	}
	for k, v := range res.Trailer {
		h[k] = v
	}
	return b, h, err
}

func loopback(u *url.URL) bool {
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func (c *Client) request(ctx context.Context, method, endpoint string, headers map[string]string, body []byte, limit int64) ([]byte, error) {
	b, _, err := c.requestHeaders(ctx, method, endpoint, headers, body, limit)
	return b, err
}

func (c *Client) json(ctx context.Context, method, endpoint string, headers map[string]string, body []byte) (Data, error) {
	b, e := c.request(ctx, method, endpoint, headers, body, 1<<20)
	if e != nil {
		return nil, e
	}
	var d Data
	if json.Unmarshal(b, &d) != nil || d == nil {
		return nil, fail("invalid_json", false)
	}
	return d, nil
}

func browserHeaders(origin, ref, cookie string) map[string]string {
	return map[string]string{
		"Accept":          "application/json",
		"Accept-Language": "en-US,en;q=0.9",
		"Origin":          origin,
		"Referer":         origin + ref,
		"Cookie":          cookie,
		"User-Agent":      ChatGPTUA,
		"Sec-Fetch-Dest":  "empty",
		"Sec-Fetch-Mode":  "cors",
		"Sec-Fetch-Site":  "same-origin",
	}
}

func cookieValue(raw, name string) string {
	for _, part := range strings.Split(raw, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		if k == name {
			return v
		}
	}
	return ""
}

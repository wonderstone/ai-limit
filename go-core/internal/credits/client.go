// Package credits collects read-only billing and grant snapshots. It never
// persists credentials. Sessions and environment values belong to the caller.
package credits

import (
	"bytes"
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

	"github.com/wonderstone/ai-limit/go-core/internal/providers"
)

type Data = map[string]any
type Session = providers.Session

// Client is safe for concurrent collection. Configure before first use.
// BaseURL is an optional loopback-only override for offline tests.
type Client struct {
	HTTP    *http.Client
	Timeout time.Duration
	Now     func() time.Time
	BaseURL string

	mu       sync.Mutex
	cache    map[Binding]entry
	order    []Binding
	inflight map[Binding]*flight
	flow     flowSnapshot
	balances map[string]balanceSnapshot
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func iso(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (c *Client) deadline(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if c.Timeout > 0 {
		d = min(d, c.Timeout)
	}
	return context.WithTimeout(ctx, d)
}

func (c *Client) ClearCache() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache = nil
	c.order = nil
	c.flow = flowSnapshot{}
	c.balances = nil
}

func obj(v any) Data { d, _ := v.(Data); return d }

func list(v any) []any {
	switch vs := v.(type) {
	case []any:
		return vs
	case []Data:
		if vs != nil {
			r := make([]any, len(vs))
			for i, e := range vs {
				r[i] = e
			}
			return r
		}
	}
	return nil
}

func at(v any, i int) any {
	a := list(v)
	if len(a) > i {
		return a[i]
	}
	return nil
}

func value(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func str(v any) string { s, _ := v.(string); return s }

func clean(v any, n int) string {
	s := strings.Map(func(r rune) rune {
		if r < ' ' || r == 127 {
			return -1
		}
		return r
	}, strings.TrimSpace(str(v)))
	a := []rune(s)
	return string(a[:min(n, len(a))])
}

func number(v any) any {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case int:
		f = float64(x)
	case int64:
		f = float64(x)
	case json.Number:
		return number(string(x))
	case string:
		var e error
		f, e = strconv.ParseFloat(strings.TrimSpace(x), 64)
		if e != nil {
			return nil
		}
	default:
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return f
}

func nonneg(v any) any {
	if x := number(v); x != nil && x.(float64) >= 0 {
		return x
	}
	return nil
}

func num(v any) float64 { x, _ := number(v).(float64); return x }

func integer(v any) any {
	if _, ok := v.(string); ok {
		return nil
	}
	if x, ok := v.(json.Number); ok {
		if n, e := x.Int64(); e == nil {
			return int(n)
		}
		return nil
	}
	if x, ok := number(v).(float64); ok && float64(int(x)) == x {
		return int(x)
	}
	return nil
}

func instant(v any) time.Time { t, _ := time.Parse(time.RFC3339Nano, str(v)); return t }

func epoch(v any) any {
	s := num(v)
	if s <= 0 || s >= 253402300800 {
		return nil
	}
	return time.Unix(int64(s), int64(math.Round((s-math.Trunc(s))*1e6))*1000).UTC().Format("2006-01-02T15:04:05.999999-07:00")
}

func copyMap(d Data) Data {
	if d == nil {
		return nil
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	var out Data
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

func decode(b []byte, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}

func (c *Client) url(endpoint string) string {
	if c.BaseURL == "" {
		return endpoint
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.User != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" && u.Hostname() != "localhost") {
		return ""
	}
	orig, _ := url.Parse(endpoint)
	return strings.TrimRight(c.BaseURL, "/") + orig.RequestURI()
}

type request struct {
	method, endpoint, body string
	headers                map[string]string
	limit                  int64
	redirect               func(*http.Request, []*http.Request) error
	jar                    http.CookieJar
}

// Only stable codes leave the transport. Error URLs, response bodies and
// exception details can all contain secrets.
func (c *Client) read(ctx context.Context, q request) ([]byte, int, string) {
	if ctx.Err() != nil {
		return nil, 0, "timeout"
	}
	h := http.Client{}
	if c.HTTP != nil {
		h = *c.HTTP
	}
	h.Jar = q.jar
	h.CheckRedirect = q.redirect
	if h.CheckRedirect == nil {
		h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	req, e := http.NewRequestWithContext(ctx, q.method, c.url(q.endpoint), strings.NewReader(q.body))
	if e != nil || req.URL.Host == "" {
		return nil, 0, "request_failed"
	}
	for k, v := range q.headers {
		req.Header.Set(k, v)
	}
	res, e := h.Do(req)
	if e != nil {
		if ctx.Err() != nil || errors.Is(e, context.DeadlineExceeded) {
			return nil, 0, "timeout"
		}
		return nil, 0, "request_failed"
	}
	defer res.Body.Close()
	status := res.StatusCode
	if status >= 300 && status < 400 {
		return nil, status, "redirect_refused"
	}
	if res.Request != nil && res.Request.URL.Host != req.URL.Host {
		return nil, status, "redirect_refused"
	}
	if status >= 400 && strings.HasPrefix(q.endpoint, "https://open.volcengineapi.com/") {
		// Volcengine distinguishes insufficient billing permission from other
		// request failures. Do not forward its diagnostic string to callers.
		body, err := io.ReadAll(io.LimitReader(res.Body, 65537))
		var d Data
		if err == nil && len(body) <= 65536 && decode(body, &d) && obj(obj(d["ResponseMetadata"])["Error"])["Code"] == "AccessDenied" {
			return nil, status, "billing_access_denied"
		}
	}
	if status == 401 || status == 403 {
		return nil, status, "auth_expired"
	}
	if status < 200 || status >= 300 {
		return nil, status, "request_failed"
	}
	if q.limit == 0 {
		q.limit = 1 << 20
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, q.limit+1))
	if e != nil {
		if ctx.Err() != nil {
			return nil, status, "timeout"
		}
		return nil, status, "request_failed"
	}
	if ctx.Err() != nil {
		return nil, status, "timeout"
	}
	if int64(len(body)) > q.limit {
		return nil, status, "response_limit"
	}
	return body, status, ""
}

func (c *Client) json(ctx context.Context, q request) (Data, int, string) {
	b, status, code := c.read(ctx, q)
	if code != "" {
		return nil, status, code
	}
	var d Data
	if !decode(b, &d) || d == nil {
		return nil, status, "response_invalid"
	}
	return d, status, ""
}

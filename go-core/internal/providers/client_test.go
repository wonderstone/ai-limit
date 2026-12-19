package providers

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Exercise real local HTTP when supported. Sandboxed CI may forbid bind(2).
func fixture(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Log("loopback disabled, using in-memory HTTP transport")
		return &Client{HTTP: &http.Client{Transport: quotaTransport{h}}}
	}
	l.Close()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, HTTP: srv.Client()}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestHTTPTimeoutAndCancellation(t *testing.T) {
	calls := 0
	c := Client{Timeout: 20 * time.Millisecond, HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		<-r.Context().Done()
		return nil, errors.New("sentinel")
	})}}
	_, e := c.Codex(t.Context(), Session{Token: "sentinel"})
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Error(e)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, e = c.Collect(ctx, "claude", Session{}); !errors.Is(e, context.Canceled) || calls != 1 {
		t.Error(e, calls)
	}
}
func TestHTTPBoundedBody(t *testing.T) {
	for _, tc := range []struct {
		name       string
		compressed bool
		size       int
		good       bool
	}{
		{"exact", false, 1024, true}, {"raw", false, 1025, false}, {"gzip", true, 1025, false}, {"decoded", true, 1024, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
				data := bytes.Repeat([]byte("x"), tc.size)
				if tc.compressed {
					z := gzip.NewWriter(w)
					_, _ = z.Write(data)
					z.Close()
				} else {
					w.Write(data)
				}
			})
			b, e := c.request(t.Context(), "GET", "https://example.org", nil, nil, 1024)
			if (e == nil) != tc.good || e == nil && len(b) != tc.size || e != nil && e.Error() != "response_too_large" {
				t.Fatal(len(b), e)
			}
		})
	}
}
func TestHTTPNoRedirectOrSecretEcho(t *testing.T) {
	count := 0
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		count++
		http.Redirect(w, r, "https://example.org/sentinel", 302)
	})
	if _, e := c.Codex(t.Context(), Session{Token: "sentinel"}); e == nil || e.Error() != "http_302" || count != 1 {
		t.Fatal(e, count)
	}
	c.HTTP.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("sentinel") })
	if _, e := c.Codex(t.Context(), Session{Token: "sentinel"}); e == nil || e.Error() != "transport_error" {
		t.Fatal(e)
	}
	s := Session{Token: "sentinel", Cookie: "sentinel", ClientSecret: "sentinel"}
	b, _ := json.Marshal(s)
	if strings.Contains(fmt.Sprintf("%v %#v %+v %s", s, s, s, b), "sentinel") {
		t.Error("session log exposed")
	}
}
func TestDispatchRejectsAmbiguousOrigins(t *testing.T) {
	c := quotaClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected request") })
	for _, id := range []string{"unsupported", "cursor"} {
		if _, e := c.Collect(t.Context(), id, Session{Cookie: "sso=private"}); e == nil {
			t.Fatal(id)
		}
	}
	c.BaseURL = "https://example.org"
	if _, e := c.Collect(t.Context(), "codex", Session{Token: "a"}); e == nil {
		t.Fatal("nonlocal override")
	}
}
func TestClaudeRetry(t *testing.T) {
	n := 0
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "https://claude.ai" || r.Header.Get("Referer") != "https://claude.ai/settings/usage" || r.URL.Path != "/api/organizations/org/usage" || r.Header.Get("Sec-Fetch-Mode") != "cors" {
			t.Error("headers or path")
		}
		n++
		if n == 1 {
			http.Error(w, "sentinel", 403)
			return
		}
		io.WriteString(w, `{"five_hour":{"utilization":23}}`)
	})
	good := Session{Cookie: "sessionKey=current; lastActiveOrg=org"}
	got, e := c.Profiles(t.Context(), "claude", []Session{{Cookie: "sessionKey=old; lastActiveOrg=org"}, good})
	if e != nil || obj(got["five_hour"])["utilization"] != 23. {
		t.Error(got, e)
	}
}
func TestClaudeRejectsWrongOrganization(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/organizations" {
			t.Fatal("chose wrong org")
		}
		io.WriteString(w, `[{"uuid":"wanted","billing_type":"stripe_subscription"},{"uuid":"other","billing_type":"prepaid"}]`)
	})
	for _, id := range []string{"", "wanted"} {
		d, e := c.ClaudeCredits(t.Context(), Session{Cookie: "sessionKey=test", OrgID: id})
		if d != nil || id == "" && e != nil || id != "" && (e == nil || e.Error() != "account_mismatch") {
			t.Fatal(d, e)
		}
	}
}
func TestClaudeMoney(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "platform.claude.com" || r.Header.Get("Referer") != "https://platform.claude.com/settings/billing" {
			t.Error("origin")
		}
		switch r.URL.Path {
		case "/api/organizations":
			io.WriteString(w, `[{"uuid":"api","capabilities":["api"]}]`)
		case "/api/organizations/api/prepaid/credits":
			io.WriteString(w, `{"currency":"USD","amount":21234,"balance":{"credits":{"amount_minor":21234}},"tranches":[{"currency":"USD","remaining_amount_minor_units":1234},{"currency":"USD","remaining_amount_minor_units":850,"expires_at":"2025-06-03T00:00:00Z"}],"promo_tranches":[{"currency":"USD","remaining_amount_minor_units":19999,"granted_amount_minor_units":20000}]}`)
		default:
			t.Fatal("unknown endpoint")
		}
	})
	got, e := c.ClaudeCredits(t.Context(), Session{Cookie: "sessionKey=valid", OrgID: "api"})
	if e != nil || got["balance"] != 212.34 || got["purchased_balance"] != 12.34 || len(arr(got["paid_tranches"])) != 1 || got["remaining_percent"] != 100 {
		t.Fatal(got, e)
	}
	for _, d := range []Data{{"amount": 0, "currency": "USD"}, {"tranches": []any{}, "promo_tranches": []any{nil}, "currency": "USD", "amount": 0}} {
		got := NormalizeClaudeCredits(nil, d, c.now())
		if got["purchased_balance"] != nil || got["promo_tranches"] != nil {
			t.Error(got)
		}
	}
}
func TestClaudePlanPrecedence(t *testing.T) {
	for _, tt := range []struct {
		name, response, localTier, want string
		usage                           Data
	}{
		{name: "team organization", response: `{"raven_type":"team","capabilities":["claude_max"]}`, localTier: "ultra", want: "Team"},
		{name: "Ultra subscription", response: `{"subscription_type":"ultra","capabilities":["claude_max"]}`, want: "Ultra"},
		{name: "Ultra rate limit tier", response: `{"rate_limit_tier":"default_claude_ultra","subscription_type":"max"}`, want: "Ultra"},
		{name: "Ultra capability", response: `{"capabilities":["claude_max","claude_ultra"]}`, want: "Ultra"},
		{name: "Ultra in usage", response: `{"capabilities":["claude_max"]}`, usage: Data{"rate_limit_tier": "default_claude_ultra"}, want: "Ultra"},
		{name: "matching legacy Ultra tier", response: `{"capabilities":["claude_max"]}`, localTier: "default_claude_max_20x", want: "Ultra"},
		{name: "web tier overrides local tier", response: `{"rate_limit_tier":"default_claude_max_5x","capabilities":["claude_max"]}`, localTier: "default_claude_max_20x", want: "Max"},
		{name: "generic Max", response: `{"capabilities":["claude_max"]}`, want: "Max"},
		{name: "Pro", response: `{"capabilities":["claude_pro","chat"]}`, localTier: "ultra", want: "Pro"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, tt.response)
			})
			got, e := c.ClaudePlan(t.Context(), Session{Cookie: "sessionKey=key; lastActiveOrg=org"}, tt.usage, tt.localTier)
			if got != tt.want || e != nil {
				t.Fatalf("plan = %q, error = %v; want %q", got, e, tt.want)
			}
		})
	}
}

func TestCursorUsesBoundGrokObservation(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("observation should not make a request") })
	d, e := c.Collect(t.Context(), "cursor", Session{Profile: "chosen", Binding: "chosen", Snapshot: Data{
		"format": "ai-limit.page/v1", "provider": "grok", "source": GrokUsageURL,
		"account": "example", "observed_at": "2026-11-10T09:00:00Z", "reset_time": "2026-11-17T09:00:00Z", "used_percent": 42,
	}})
	if e != nil || obj(d["summary"])["remaining_percent"] != 58. {
		t.Fatal(e, d)
	}
}

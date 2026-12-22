package credits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Use the same HTTP handlers in sandboxed and ordinary test runs. A
// restricted runner may deny even loopback socket creation.
func offline(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	c := &Client{HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("missing deadline")
		}
		w := httptest.NewRecorder()
		h(w, r)
		res := w.Result()
		res.Request = r
		return res, nil
	})}}
	return c
}

var fixtureTime = time.Unix(1735689600, 0).UTC()
var aiBinding = Binding{Provider: "openai", OrgID: "org", Profile: "P", Label: "User", ReusePlatformSession: true}
var aiSession = Session{Token: "synthetic", OrgID: "org", Profile: "P"}

const login = `{"user":{"orgs":{"data":[{"id":"org","title":"Example"}]},"session":{"sensitive_id":"sess-synthetic"}}}`
const balance = `{"total_available":30,"total_paid_available":10,"grants":{"data":[{"id":"in_paid","grant_amount":15,"used_amount":5,"expires_at":1735689660},{"id":"chatgpt_api_credits_promo_trial","grant_amount":30,"used_amount":10,"expires_at":1735689700}]}}`

func noSecrets(t *testing.T, v any) {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil || strings.Contains(string(b), "synthetic") {
		t.Fatal("invalid or sensitive response")
	}
}

func TestPlatformGrantExchange(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "https://platform.openai.com" || r.Header.Get("Referer") != "https://platform.openai.com/" || r.Header.Get("Accept") != "application/json" {
			t.Error("wrong platform headers")
		}
		switch r.URL.Path {
		case "/v1/dashboard/onboarding/login":
			b, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || string(b) != `{"app":"api"}` || r.Header.Get("Authorization") != "Bearer synthetic" {
				t.Error("bad login")
			}
			io.WriteString(w, login)
		case "/v1/dashboard/billing/credit_grants":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer sess-synthetic" || r.Header.Get("OpenAI-Organization") != "org" {
				t.Error("bad grants request")
			}
			io.WriteString(w, balance)
		default:
			t.Error("unexpected endpoint")
			w.WriteHeader(500)
		}
	})
	c := offline(t, h)
	if l, e := net.Listen("tcp4", "127.0.0.1:0"); e == nil {
		l.Close()
		srv := httptest.NewServer(h)
		defer srv.Close()
		c = &Client{HTTP: srv.Client(), BaseURL: srv.URL}
	}
	now := fixtureTime
	c.Now = func() time.Time { return now }
	first := c.Fetch(t.Context(), aiBinding, aiSession, false)
	noSecrets(t, first)
	if first["status"] != "ok" || first["total"] != 30.0 || first["promotional_balance"] != 20.0 || first["purchased_balance"] != 10.0 || obj(first["next_expiring_tranche"])["remaining"] != 10.0 {
		t.Fatal(first)
	}
	first["total"] = 0
	obj(at(first["grants"], 0))["remaining"] = 0
	now = now.Add(time.Minute)
	cached := c.Fetch(t.Context(), aiBinding, aiSession, false)
	if cached["cache_hit"] != true || cached["total"] != 20.0 || obj(at(cached["purchased_grants"], 0))["expired"] != true || obj(cached["next_expiring_tranche"])["remaining"] != 20.0 {
		t.Fatal(cached)
	}
	b := aiBinding
	b.ReusePlatformSession = false
	denied := c.Fetch(t.Context(), b, aiSession, false)
	if denied["total"] != nil || denied["error_code"] != "platform_session_permission_required" {
		t.Fatal(denied)
	}
}

func TestAccountMismatchDiscardsMoney(t *testing.T) {
	calls := 0
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			io.WriteString(w, login)
		case 2:
			io.WriteString(w, balance)
		case 3:
			io.WriteString(w, strings.Replace(login, `"org"`, `"other"`, 1))
		default:
			t.Error("unexpected read")
		}
	})
	c.Now = func() time.Time { return fixtureTime }
	c.Fetch(t.Context(), aiBinding, aiSession, false)
	second := c.Fetch(t.Context(), aiBinding, aiSession, true)
	if second["binding_status"] != "mismatch" || second["total"] != nil || calls != 3 {
		t.Fatal(second)
	}
	s := aiSession
	s.OrgID = "other"
	if r := c.Fetch(t.Context(), aiBinding, s, true); r["error_code"] != "account_mismatch" || calls != 3 {
		t.Fatal(r)
	}
}

func TestCreditBackoffAndRecovery(t *testing.T) {
	now := fixtureTime
	fail := false
	calls := 0
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if fail {
			w.WriteHeader(403)
			io.WriteString(w, "synthetic")
			return
		}
		if r.Method == "POST" {
			io.WriteString(w, login)
		} else {
			now = now.Add(time.Second)
			io.WriteString(w, balance)
		}
	})
	c.Now = func() time.Time { return now }
	first := c.Fetch(t.Context(), aiBinding, aiSession, false)
	if instant(first["observed_at"]) != now {
		t.Fatal(first)
	}
	now = now.Add(CacheTTL - time.Second)
	fail = true
	if c.Fetch(t.Context(), aiBinding, aiSession, false)["cache_hit"] != true {
		t.Fatal("TTL began before completion")
	}
	now = now.Add(time.Second)
	for _, delay := range []int{60, 120, 240, 480, 900, 900} {
		before := calls
		r := c.Fetch(t.Context(), aiBinding, aiSession, false)
		if calls != before+1 || r["status"] != "stale" || r["error_code"] != "platform_auth_expired" || r["total"] != 0.0 || r["observed_at"] != first["observed_at"] {
			t.Fatal(r)
		}
		noSecrets(t, r)
		now = now.Add(time.Duration(delay-1) * time.Second)
		hit := c.Fetch(t.Context(), aiBinding, aiSession, false)
		if calls != before+1 || r["checked_at"] != hit["checked_at"] {
			t.Fatal(hit)
		}
		now = now.Add(time.Second)
	}
	fail = false
	if r := c.Fetch(t.Context(), aiBinding, aiSession, true); r["status"] != "ok" {
		t.Fatal(r)
	}
}

func TestPlatformErrorsAreBounded(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
		body   string
	}{
		{"platform_response_invalid", 200, `{"bad":1}{}`},
		{"platform_response_limit", 200, strings.Repeat("x", 1<<20+1)},
		{"platform_redirect_refused", 302, "synthetic"},
		{"platform_auth_expired", 401, "synthetic"},
		{"platform_request_failed", 500, "synthetic"},
	} {
		c := offline(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://example.invalid/?secret=synthetic")
			w.WriteHeader(tc.status)
			io.WriteString(w, tc.body)
		})
		d := c.Fetch(t.Context(), aiBinding, aiSession, false)
		noSecrets(t, d)
		if d["error_code"] != tc.code {
			t.Fatal(d)
		}
	}
}

func TestSingleFlight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan Data, 3)
	var calls atomic.Int32
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			w.WriteHeader(401)
		case <-r.Context().Done():
		}
	})
	fetch := func() { done <- c.Fetch(t.Context(), aiBinding, aiSession, true) }
	go fetch()
	<-started
	go fetch()
	go fetch()
	deadline := time.Now().Add(time.Second)
	for {
		c.mu.Lock()
		n := c.inflight[aiBinding].waiters
		c.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("waiters failed to attach")
		}
		time.Sleep(time.Millisecond)
	}
	extra := c.Fetch(t.Context(), aiBinding, aiSession, false)
	close(release)
	if extra["error_code"] != "singleflight_capacity" {
		t.Fatal(extra)
	}
	for i := 0; i < 3; i++ {
		if r := <-done; r["error_code"] != "platform_auth_expired" {
			t.Fatal(r)
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	for i := 0; i < 8; i++ {
		b := aiBinding
		b.Label = fmt.Sprint(i)
		c.Fetch(t.Context(), b, aiSession, false)
	}
	if len(c.cache) != 3 || len(c.order) != 3 {
		t.Fatal("cache unbounded")
	}
}

func TestConfiguredImportedPage(t *testing.T) {
	dir := t.TempDir()
	c := offline(t, func(w http.ResponseWriter, r *http.Request) { t.Error("page should supersede network") })
	c.Now = func() time.Time { return fixtureTime }
	put := func(name, s string) {
		if e := os.WriteFile(filepath.Join(dir, name+".json"), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("api-credit-profiles", `{"openai":{"profile":"P","organization_id":"org"},"google":{"reuse_platform_session":true},"claude":{"organization_id":"invalid/"}}`)
	page := `{"reading":{"format":"ai-limit.page/v1","source":"https://platform.openai.com/settings/organization/billing/overview","provider":"openai","observed_at":"2024-12-31T23:55:00Z","currency":"USD","account":"test","total":42},"binding":["P","org",null]}`
	put("page-openai", page)
	r := c.APIBalancesWithSnapshots(t.Context(), dir, nil, false, nil)
	if r["openai"]["total"] != 42.0 || r["openai"]["status"] != "stale" || r["claude"]["error_code"] != "organization_id_invalid" || r["google"]["error_code"] != "binding_required" {
		t.Fatal(r)
	}
	put("page-openai", strings.Replace(page, `"org"`, `"X"`, 1))
	if c.APIBalancesWithSnapshots(t.Context(), dir, nil, false, nil)["openai"]["error_code"] != "account_mismatch" {
		t.Fatal("cross-account page")
	}
	put("api-credit-profiles", strings.Repeat(" ", 16385))
	for _, x := range c.APIBalancesWithSnapshots(t.Context(), dir, nil, false, nil) {
		if x["error_code"] != "profile_config_too_large" {
			t.Fatal(x)
		}
	}
}

func TestBridgeWindowAndRedaction(t *testing.T) {
	now := fixtureTime
	local := base(aiBinding, now, "error", "platform_profile_access_denied", "")
	for _, status := range []string{"error", "stale", "ok"} {
		ttl := 1080 * time.Second
		row := base(aiBinding, now, status, "platform_auth_expired", "")
		row["observed_at"] = iso(now.Add(-2 * time.Hour))
		if status == "ok" {
			ttl = 600 * time.Second
			row["error_code"] = nil
			row["observed_at"] = iso(now)
		}
		row["sensitive_id"] = "synthetic"
		row["grants"] = []Data{{"remaining": 1, "token": "synthetic"}}
		noSecrets(t, BridgeEntry(row))
		for _, age := range []time.Duration{-6 * time.Second, -5 * time.Second, ttl, ttl + time.Nanosecond} {
			d := BridgeFallback(local, row, now.Add(age))
			if age >= -5*time.Second && age <= ttl {
				noSecrets(t, d)
				if d["status"] != status || d["bridge_source"] != "widget-bridge" || d["cache_hit"] != true {
					t.Fatal(age, d)
				}
			} else if d != nil {
				t.Fatal(age, d)
			}
		}
		obj(row["account_identity"])["profile"] = "other"
		if BridgeFallback(local, row, now) != nil {
			t.Fatal("mismatched profile accepted")
		}
	}
	bad := base(aiBinding, now, "error", "network_failure", "")
	if BridgeEntry(bad) != nil || BridgeFallback(local, bad, now) != nil {
		t.Fatal("non-auth error bridged")
	}
}

func TestTimeoutRedaction(t *testing.T) {
	c := &Client{Timeout: time.Millisecond, HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, errors.New("synthetic")
	})}}
	d := c.Fetch(context.Background(), aiBinding, aiSession, false)
	noSecrets(t, d)
	if d["error_code"] != "platform_timeout" {
		t.Fatal(d)
	}
}

func TestClaudeNormalization(t *testing.T) {
	now := fixtureTime
	b := Binding{Provider: "claude", Profile: "Test", OrgID: "org", OrgName: "ACME"}
	d, code := normalizeClaude(Data{"org_id": "org", "org_name": "Acme", "balance": 12, "promo_tranches": []Data{{"granted": 20, "remaining": 7, "expires_at": iso(now.Add(time.Hour))}}, "purchased_balance": 5, "paid_tranches": []Data{{"remaining": 4}}}, b)
	if code != "" || d["promotional_balance"] != 7.0 || d["purchased_grants"] != nil {
		t.Fatal(d)
	}
	d["status"] = "ok"
	if x := model.LegacyCredit(d, now); x["remaining_percent"] != 60.0 || x["granted"] != 20.0 {
		t.Fatal(x)
	}
	if _, code = normalizeClaude(Data{"org_id": "org", "org_name": "different"}, b); code != "account_mismatch" {
		t.Fatal(code)
	}
}

func TestLocalDenialRelay(t *testing.T) {
	local := LocalAccessError(aiBinding, "keychain_locked", fixtureTime)
	for _, code := range []string{"auth_unavailable", "platform_auth_expired", "google_platform_auth_unavailable", "session_expired", "account_session_invalid", "auth_expired", "token_expired"} {
		row := base(aiBinding, fixtureTime, "error", code, "")
		row["refresh_error_code"] = "synthetic"
		row["body"] = "synthetic"
		bridged := BridgeFallback(local, BridgeEntry(row), fixtureTime.Add(18*time.Minute))
		noSecrets(t, bridged)
		if bridged["error_code"] != code || bridged["checked_at"] != iso(fixtureTime) {
			t.Fatal(code, bridged)
		}
		if BridgeFallback(LocalAccessError(aiBinding, "synthetic", fixtureTime), row, fixtureTime) != nil {
			t.Fatal("unknown reason accepted")
		}
	}
}

func TestTrancheRounding(t *testing.T) {
	grant := Data{"remaining": 2.675, "expires_at": iso(fixtureTime.Add(36 * time.Hour))}
	row := NextExpiringTranche([]any{grant}, fixtureTime)
	if row["remaining"] != 2.67 || row["urgency"] != "yellow" {
		t.Fatal(row)
	}
}

// credit_grants can take 6-10s upstream. The exchange must not impose its own
// 5s cap, while Client.Timeout still bounds the daemon's foreground path.
func TestOpenAIDeadlineFollowsClientTimeout(t *testing.T) {
	for _, tc := range []struct {
		timeout  time.Duration
		min, max time.Duration
	}{
		{35 * time.Second, 30 * time.Second, 35 * time.Second},
		{7 * time.Second, 5 * time.Second, 7 * time.Second},
	} {
		var calls atomic.Int32
		c := offline(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			d, ok := r.Context().Deadline()
			if left := time.Until(d); !ok || left <= tc.min || left > tc.max {
				t.Errorf("timeout %v: %s deadline %v left, want (%v, %v]", tc.timeout, r.URL.Path, left, tc.min, tc.max)
			}
			switch r.URL.Path {
			case "/v1/dashboard/onboarding/login":
				io.WriteString(w, login)
			case "/v1/dashboard/billing/credit_grants":
				io.WriteString(w, balance)
			default:
				w.WriteHeader(500)
			}
		})
		c.Timeout = tc.timeout
		c.Now = func() time.Time { return fixtureTime }
		if d, code := c.openAI(t.Context(), aiBinding, aiSession); code != "" || d == nil || calls.Load() != 2 {
			t.Fatalf("timeout %v: code=%q calls=%d", tc.timeout, code, calls.Load())
		}
	}
}

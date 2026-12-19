package credits

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBillingSignatures(t *testing.T) {
	// Test vectors from independent HMAC calculations for empty-body requests.
	a := arkRequest("id", "synthetic", "cn-beijing", fixtureTime)
	if a.method != "GET" || !strings.HasSuffix(a.headers["Authorization"], "Signature=89109033c78232ff4fd53c49bda69a261bc9f9b70e71d26659dd5d1755054409") {
		t.Fatal("Volcengine signature mismatch")
	}
	b := alibabaRequest("id", "synthetic", "cn-hangzhou", "01234567", fixtureTime)
	if b.method != "POST" || !strings.HasSuffix(b.headers["Authorization"], "Signature=d1db6a37c3ed4c12ee7f5102b22ab7a9ee295f5178f0d1b7c5483a9f671fcfda") {
		t.Fatal("Alibaba signature mismatch")
	}
}

func TestAllLLMBalances(t *testing.T) {
	var calls atomic.Int32
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") == "" {
			t.Error("missing authorization")
		}
		switch r.URL.Host + r.URL.Path {
		case "api.openai.com/dashboard/billing/credit_grants":
			if r.Header.Get("Authorization") != "Bearer admin-synthetic" {
				t.Error("failed to prefer admin credential")
			}
			io.WriteString(w, `{"total_granted":30,"total_used":3}`)
		case "openrouter.ai/api/v1/key":
			io.WriteString(w, `{"data":{"usage":1}}`)
		case "openrouter.ai/api/v1/credits":
			io.WriteString(w, `{"data":{"total_credits":15,"total_usage":3}}`)
		case "management-api.x.ai/v1/billing/teams/team/prepaid/balance":
			io.WriteString(w, `{"total":{"val":"-1234"},"changes":[{},{}]}`)
		case "api.moonshot.ai/v1/users/me/balance":
			io.WriteString(w, `{"data":{"available_balance":"2.5","cash_balance":2,"voucher_balance":0.5}}`)
		case "open.volcengineapi.com/":
			if r.URL.Query().Get("Action") != "QueryBalanceAcct" || r.Header.Get("X-Date") != "20250101T000000Z" {
				t.Error("invalid Volcengine request")
			}
			io.WriteString(w, `{"Result":{"AvailableBalance":"50","CreditLimit":500}}`)
		case "business.ap-southeast-1.aliyuncs.com/":
			if r.Method != "POST" || r.Header.Get("X-Acs-Action") != "QueryAccountBalance" || r.Header.Get("X-Acs-Signature-Nonce") == "" {
				t.Error("invalid Alibaba request")
			}
			io.WriteString(w, `{"Success":true,"Data":{"AvailableAmount":100,"Currency":"USD"}}`)
		case "api.deepseek.com/v1/user/balance":
			io.WriteString(w, `{"balance_infos":[{"currency":"USD","total_balance":"0.50"},{"currency":"cny","total_balance":9}]}`)
		default:
			t.Error("unexpected billing request")
			w.WriteHeader(500)
		}
	})
	c.Now = func() time.Time { return fixtureTime }
	env := map[string]string{
		"OPENAI_ADMIN_API_KEY": "admin-synthetic", "OPENROUTER_MANAGEMENT_API_KEY": "synthetic", "XAI_MANAGEMENT_API_KEY": "synthetic", "XAI_TEAM_ID": "team",
		"VOLCENGINE_ACCESS_KEY_ID": "id", "VOLC_ENGINE_SECRET_ACCESS_KEY": "unused", "VOLC_SECRET_ACCESS_KEY": "synthetic",
		"ALICLOUD_ACCESS_KEY_ID": "id", "ALICLOUD_ACCESS_KEY_SECRET": "synthetic", "ALICLOUD_REGION_ID": "us-west-1",
	}
	for _, s := range specs {
		env[s.key] = "synthetic"
	}
	d := c.LLMBalances(t.Context(), env, CacheTTL)
	noSecrets(t, d)
	if d["ready_provider_count"] != 7 || d["balance_warning_count"] != 3 || d["overall_status"] != "warning" {
		t.Fatal(d)
	}
	for i, amount := range []float64{27, 12, 12.34, 2.5, 50, 100, 9} {
		item := obj(at(d["providers"], i))
		b := obj(item["balance"])
		if b["amount"] != amount || item["billing_access_level"] != "full" || b["status"] != "ok" {
			t.Fatal(i, item)
		}
	}
	obj(obj(at(d["providers"], 0))["balance"])["amount"] = 0
	cached := c.LLMBalances(t.Context(), env, CacheTTL)
	if calls.Load() != 8 || obj(obj(at(cached["providers"], 0))["balance"])["amount"] != 27.0 {
		t.Error("cache mutation")
	}
}

func TestCostsFallbackIsNotBalance(t *testing.T) {
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dashboard/billing/credit_grants" {
			w.WriteHeader(403)
			return
		}
		q := r.URL.Query()
		if r.URL.Path != "/v1/organization/costs" || q.Get("start_time") != "1735689600" || q.Get("limit") != "90" || q.Get("bucket_width") != "1d" {
			t.Error("bad costs query")
		}
		if q.Get("page") == "" {
			io.WriteString(w, `{"data":[{"results":[{"amount":{"value":1.2}}]}],"has_more":true,"next_page":"synthetic"}`)
		} else {
			io.WriteString(w, `{"data":[{"results":[{"amount":0.8}]}],"has_more":false}`)
		}
	})
	env := map[string]string{"OPENAI_API_KEY": "synthetic", "OPENAI_BUDGET_CYCLE_START": "2025-01-01T02:00:00+02:00"}
	d := c.Balance(t.Context(), "openai", env)
	noSecrets(t, d)
	b := obj(d["breakdown"])
	if d["threshold"] != nil || d["amount"] != nil || b["financial_metric_type"] != "cost" || b["display_amount"] != 2.0 || b["cost_pages_fetched"] != 2 {
		t.Fatal(d)
	}
	if DescribeBalanceCredentials("openai", env)["access_level"] != "limited" {
		t.Fatal("inference key reported as unrestricted")
	}
}

func TestLimitedBillingAndMissingKeys(t *testing.T) {
	var calls atomic.Int32
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/api/v1/key" {
			io.WriteString(w, `{"data":{"limit":10,"usage":"5"}}`)
			return
		}
		w.WriteHeader(401)
		io.WriteString(w, "synthetic")
	})
	d := c.LLMBalances(t.Context(), nil, CacheTTL)
	if calls.Load() != 0 || d["balance_warning_count"] != 7 || HasLLMConfig(nil) {
		t.Fatal(d)
	}
	env := map[string]string{"OPENROUTER_API_KEY": "synthetic", "XAI_API_KEY": "synthetic", "MOONSHOT_API_KEY": "synthetic"}
	d = c.LLMBalances(t.Context(), env, CacheTTL)
	noSecrets(t, d)
	item := obj(at(d["providers"], 1))
	if calls.Load() != 2 || item["warning_level"] != "warning" || item["billing_access_level"] != "limited" || obj(item["balance"])["amount"] != 5.0 {
		t.Fatal(item)
	}
	if obj(at(d["providers"], 2))["billing_configured"] != false {
		t.Fatal("xAI requires separate management credentials")
	}
	if c.Balance(t.Context(), "unsupported", nil)["status"] != "unsupported" {
		t.Fatal("unsupported provider")
	}
}
func TestEnvironmentPrecedence(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "exported")
	t.Setenv("XAI_API_KEY", "")
	t.Setenv("INFOWEAVE_LLM_ENV_FILES", "")
	file := filepath.Join(t.TempDir(), ".env")
	t.Setenv("AI_LIMIT_LLM_ENV_FILES", file)
	if e := os.WriteFile(file, []byte("OPENAI_API_KEY=discard\nXAI_API_KEY='synthetic'\nIGNORED=oops\nXAI_API_KEY=discard\n"), 0600); e != nil {
		t.Fatal(e)
	}
	env := LLMEnvironment()
	if env["OPENAI_API_KEY"] != "exported" || env["XAI_API_KEY"] != "synthetic" || env["IGNORED"] != "" || os.Getenv("XAI_API_KEY") != "" {
		t.Fatal("env precedence")
	}
}

func TestClaudeCollectorUnknownThenFailure(t *testing.T) {
	step := 0
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		step++
		if step > 2 {
			w.WriteHeader(500)
			return
		}
		switch r.URL.Path {
		case "/api/organizations":
			io.WriteString(w, `[{"uuid":"subscription","billing_type":"other"},{"uuid":"org","billing_type":"prepaid","name":"Example"}]`)
		case "/api/organizations/org/prepaid/credits":
			io.WriteString(w, `{"currency":"USD"}`)
		default:
			t.Error("unexpected endpoint")
		}
	})
	b := Binding{Provider: "claude", OrgID: "org", Profile: "P"}
	s := Session{Cookie: "sessionKey=synthetic"}
	d := c.Fetch(t.Context(), b, s, false)
	if d["status"] != "unknown" || d["error_code"] != "balance_unreported" || d["total"] != nil {
		t.Fatal(d)
	}
	d = c.Fetch(t.Context(), b, s, true)
	if d["status"] != "unknown" || d["error_code"] != "balance_unreported" || d["refresh_error_code"] == nil {
		t.Fatal(d)
	}
	noSecrets(t, d)
}

func TestGrantReconciliationAndUrgency(t *testing.T) {
	raw := Data{"total_available": 10, "total_paid_available": 4, "grants": Data{"data": []Data{{"id": "in_x", "grant_amount": 5, "used_amount": 1}, {"id": "other", "grant_amount": 6, "used_amount": 0}}}}
	d := NormalizeCreditGrants(raw, fixtureTime)
	if d["grants"] != nil || d["promotional_balance"] != 6.0 || len(list(d["purchased_grants"])) != 1 {
		t.Fatal(d)
	}
	obj(raw["grants"])["has_more"] = true
	if NormalizeCreditGrants(raw, fixtureTime)["purchased_grants"] != nil {
		t.Fatal("partial list treated as complete")
	}
	expiry := fixtureTime.Add(48 * time.Hour)
	rows := []any{Data{"expires_at": iso(expiry), "remaining": 3}, Data{"expires_at": expiry.Add(500 * time.Millisecond).Format(time.RFC3339Nano), "remaining": 2, "granted": 2}, Data{"expires_at": iso(expiry.Add(time.Second)), "remaining": 7}}
	n := NextExpiringTranche(rows, fixtureTime)
	if n["granted"] != nil || n["urgency"] != "yellow" || n["remaining"] != 5.0 || n["overlap_count"] != 3 {
		t.Fatal(n)
	}
}

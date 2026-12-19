package engine

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/parity"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func menuFixture(now time.Time) row {
	at := model.ISO(now)
	return row{
		"cached_at": now.Unix(),
		"copilot": row{
			"source": providers.CopilotSource, "available": true, "subscription_status": "active",
			"subscription_source": "access_type_sku", "access_type_sku": " Individual_Pro_Plus ",
			"reported_plan": "individual", "plan": "Pro+", "login": "PRIVATE", "token_source": "PRIVATE",
			"unit": "AI credits", "reset": nil, "left": 40, "remaining": 4, "entitlement": 10, "used": 6,
			"overage_permitted": false, "overage_count": 0,
			"buckets": []any{row{
				"bucket_id": "premium_interactions", "display_name": "AI Credits", "window": "monthly",
				"unlimited": false, "has_quota": true, "remaining_percent": 40, "entitlement": 10,
				"remaining": 4, "used": 6, "overage_permitted": false, "overage_count": 0,
				"reset_time": nil, "observed_at": nil, "cookie": "PRIVATE",
			}},
		},
		"cloudflare": row{
			"source": "browser live", "available": true, "currency": "USD", "total_usd": 12.34,
			"browser_profile": "PRIVATE",
			"accounts": []any{row{
				"account_id": "acct", "account_name": "Test", "balance_usd": 12.34,
				"auto_topup_threshold_usd": 2, "auto_topup_amount_usd": 3,
				"spending_limit_enabled": false, "spending_limit_amount": nil,
				"spending_limit_period": nil, "cookie": "PRIVATE",
			}},
		},
		"google_flow": row{
			"source": "flow.google.com RPC nzlxg", "observed_at": at, "balance_total": 0,
			"browser_profile": "Default", "profile_diagnostics": []any{row{"profile": "Default", "cookie": "PRIVATE"}},
		},
		"api_credits_v1": row{"claude": row{
			"contract": model.CreditContract, "provider": "claude", "binding_status": "bound",
			"account_identity":      row{"profile": "Default", "label": "Default"},
			"organization_identity": row{"id": "org", "name": nil},
			"observed_at":           at, "checked_at": at, "status": "ok", "total": 4, "cookie": "PRIVATE",
			"grants": []any{row{"remaining": 4, "cookie": "PRIVATE"}},
		}},
	}
}

func menuEngine(t *testing.T, c Config, data row) *Engine {
	t.Helper()
	c.WidgetPath = filepath.Join(c.Home, "widget.json")
	if err := store.WriteJSON(c.WidgetPath, data); err != nil {
		t.Fatal(err)
	}
	r := newLiveRegistry(c, &http.Client{Transport: liveTransport(func(*http.Request) string {
		t.Error("menu bridge triggered an outbound request")
		return "{}"
	})})
	e := New(c, r)
	t.Cleanup(e.Close)
	return e
}

func TestMenuQuotaContract(t *testing.T) {
	c := liveConfig(t)
	now := time.Now().Add(-20 * time.Second).UTC().Truncate(time.Second)
	liveFile(t, filepath.Join(c.ConfigDir, "api-credit-profiles.json"), `{"claude":{"profile":"Default","organization_id":"org"},"google":{"profile":"Default"}}`)
	e := menuEngine(t, c, menuFixture(now))
	q := e.Quota(t.Context(), false, true)
	for _, name := range []string{"copilot", "cloudflare", "google_flow"} {
		d := e.Provider(t.Context(), name, false)
		if d["available"] != true || d["observed_at"] != model.ISO(now) {
			t.Fatal(name, "missing or re-dated observation")
		}
		if _, hasCache := d["cache"]; name == "google_flow" && hasCache {
			t.Fatal("primary Flow response includes cache metadata")
		}
		compareQuota(t, d, q.Providers[name])
	}
	p := q.Providers["copilot"]
	if p["access_type_sku"] != "individual_pro_plus" || p["plan"] != "individual_pro_plus" || p["plan_label"] != "Pro+" || obj(p["summary"])["bucket_count"] != 1.0 || p["remaining_percent"] != 40.0 {
		t.Error("SKU precedence or summary lost")
	}
	cf := q.Providers["cloudflare"]
	if cf["source"] != providers.CloudflareSource || len(list(cf["accounts"])) != 1 || obj(list(cf["accounts"])[0])["balance_usd"] != 12.34 {
		t.Error("Cloudflare account mapping")
	}
	credit := q.APICredits.Providers["claude"]
	if credit["binding_status"] != "bound" || credit["bridge_source"] != "widget-bridge" || credit["total"] != 4.0 {
		t.Error("bound credit unavailable")
	}
	if raw, err := json.Marshal(q); err != nil || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("private menu data exposed")
	}
}

func TestFlowWidgetFallbackCache(t *testing.T) {
	now := time.Now()
	e := New(config(t), Registry{})
	t.Cleanup(e.Close)
	d := failure("google_flow", "chrome_cookie_permission_denied")
	p := e.resolve("google_flow", d, menuFixture(now), now)
	if p["available"] != true || obj(p["cache"])["status"] != "widget-hit" {
		t.Fatal("Flow permission-error fallback lost widget provenance")
	}
}

func compareQuota(t *testing.T, a, b row) {
	t.Helper()
	ref, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := parity.Compare(ref, got, time.Second); err != nil {
		t.Error(err)
	}
}

func TestMenuAgainstProviderResponses(t *testing.T) {
	c := liveConfig(t)
	menu := menuEngine(t, c, menuFixture(time.Now().Truncate(time.Second)))
	pilot := menu.Provider(t.Context(), "copilot", false)
	cloud := menu.Provider(t.Context(), "cloudflare", false)

	t.Setenv("GH_TOKEN", "gho_PRIVATE")
	liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"dash.cloudflare.com":[{"cookie":"vses2=PRIVATE"}]}`)
	transport := liveTransport(func(r *http.Request) string {
		switch {
		case r.URL.Host == "api.github.com":
			return `{"access_type_sku":" Individual_Pro_Plus ","copilot_plan":"individual","token_based_billing":true,"quota_snapshots":{"premium_interactions":{"percent_remaining":40,"remaining":4,"entitlement":10}}}`
		case strings.HasSuffix(r.URL.Path, "/accounts"):
			return `{"success":true,"result":[{"id":"acct","name":"Test"}]}`
		case strings.HasSuffix(r.URL.Path, "/credit-balance"):
			return `{"success":true,"result":{"balance":1234,"topup_config":{"threshold":200,"amount":300}}}`
		case strings.HasSuffix(r.URL.Path, "/spending-limit"):
			return `{"success":true,"result":{"enabled":false}}`
		}
		t.Error("unexpected request")
		return "{}"
	})
	direct := New(c, newLiveRegistry(c, &http.Client{Transport: transport}))
	defer direct.Close()
	for name, cached := range map[string]row{"copilot": pilot, "cloudflare": cloud} {
		live := direct.Provider(t.Context(), name, false)
		// Observation clocks are asserted independently in TestMenuQuotaContract.
		cached["observed_at"] = live["observed_at"]
		compareQuota(t, live, cached)
	}
}

func TestMenuQuotaExplicitInputs(t *testing.T) {
	for _, tc := range []struct{ name, file, data string }{
		{"disabled", "browser-sessions.json", `{"flow.google.com":[],"dash.cloudflare.com":[],"platform.claude.com":[],"me.developers.google.com":[]}`},
		{"malformed", "browser-sessions.json", `{`},
		{"expired", "browser-sessions.json", `{"flow.google.com":[{"expires_at":"2001-01-01T00:00:00Z"}],"dash.cloudflare.com":[],"platform.claude.com":[],"me.developers.google.com":[]}`},
		{"export missing", "cookie-export.json", `{"schedule":{"jobs":[{"domain":"cloudflare.com"},{"domain":"google.com"},{"domain":"platform.claude.com"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := liveConfig(t)
			t.Setenv("GH_TOKEN", "invalid")
			liveFile(t, filepath.Join(c.ConfigDir, tc.file), tc.data)
			liveFile(t, filepath.Join(c.ConfigDir, "api-credit-profiles.json"), `{"claude":{"profile":"Default","organization_id":"org"},"google":{"profile":"Default","organization_id":"org","reuse_platform_session":true}}`)
			data := menuFixture(time.Now())
			records := obj(data["api_credits_v1"])
			g := model.Clone(obj(records["claude"]))
			g["provider"] = "google"
			records["google"] = g
			e := menuEngine(t, c, data)
			q := e.Quota(t.Context(), false, true)
			for _, name := range []string{"copilot", "cloudflare", "google_flow"} {
				if e.Provider(t.Context(), name, false)["available"] != false || q.Providers[name]["available"] == true {
					t.Error(name, "bypassed explicit input")
				}
			}
			for _, name := range []string{"claude", "google"} {
				if q.APICredits.Providers[name]["bridge_source"] != nil {
					t.Error(name, "bypassed explicit input")
				}
			}
		})
	}
}

func TestMenuQuotaFreshnessAndIdentity(t *testing.T) {
	now := time.Now()
	c := liveConfig(t)
	liveFile(t, filepath.Join(c.ConfigDir, "api-credit-profiles.json"), `{"claude":{"profile":"Default","organization_id":"other"},"google":{"profile":"other"}}`)
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "other")
	e := menuEngine(t, c, menuFixture(now))
	q := e.Quota(t.Context(), false, true)
	if q.Providers["google_flow"] != nil || q.Providers["cloudflare"] != nil || q.APICredits.Providers["claude"]["bridge_source"] != nil {
		t.Error("wrong account or profile")
	}
	w := e.widget()
	for _, name := range []string{"copilot", "cloudflare", "google_flow"} {
		if menuQuota(w, name, "", now.Add(301*time.Second)) != nil {
			t.Error(name, "expired snapshot")
		}
		d := obj(w.Data[name])
		d["stale_reason"] = "keychain_locked"
		if menuQuota(w, name, "", now) != nil {
			t.Error(name, "stale retained reading")
		}
		delete(d, "stale_reason")
	}
	delete(w.Data, "cached_at")
	if menuQuota(w, "cloudflare", "", now) != nil {
		t.Error("trusted file mtime")
	}
}

func TestMenuQuotaAuthFailure(t *testing.T) {
	c := liveConfig(t)
	liveFile(t, filepath.Join(c.ConfigDir, "api-credit-profiles.json"), `{"claude":{"profile":"Default","organization_id":"org"}}`)
	data := menuFixture(time.Now())
	record := obj(obj(data["api_credits_v1"])["claude"])
	record["status"], record["error_code"] = "stale", "platform_auth_expired"
	record["observed_at"] = model.ISO(time.Now().Add(-24 * time.Hour))
	e := menuEngine(t, c, data)
	d := e.Quota(t.Context(), false, true).APICredits.Providers["claude"]
	if d["status"] != "stale" || d["needs_human"] != true || d["error_code"] != "platform_auth_expired" {
		t.Error("masked expired session")
	}
}

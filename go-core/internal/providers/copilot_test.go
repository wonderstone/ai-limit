package providers

import (
	"fmt"
	"io"
	"net/http"
	"testing"
)

func TestCopilotTokenResolution(t *testing.T) {
	s, err := ResolveCopilotSession(map[string]string{"GH_TOKEN": "gho_2", "COPILOT_GITHUB_TOKEN": " ghu_1 ", "GITHUB_TOKEN": "github_pat_3"})
	if err != nil || s.Token != "ghu_1" || s.Source != "COPILOT_GITHUB_TOKEN" {
		t.Fatal(s, err)
	}
	s, err = ResolveCopilotSession(map[string]string{"GH_TOKEN": "invalid", "gh auth token": "github_pat_3"})
	if err != nil || s.Source != "gh auth token" {
		t.Fatal(s, err)
	}
	s, err = ResolveCopilotSession(map[string]string{"copilot-cli keychain": `{"gho_not_a_value":false,"entries":[{"value":"ghu_from_keychain"}]}`, "gh auth token": "gho_gh"})
	if err != nil || s.Source != "copilot-cli keychain" || s.Token != "ghu_from_keychain" {
		t.Fatal(s, err)
	}
}

func TestCopilotQuota(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.String() != "https://api.github.com/copilot_internal/user" || r.Header.Get("Authorization") != "token key" {
			t.Fatal("bad request")
		}
		io.WriteString(w, `{"copilot_plan":"individual_max","token_based_billing":true,"quota_reset_date_utc":"2026-10-01T00:00:00.000Z",
        "quota_snapshots":{"chat":{"unlimited":true},"premium_interactions":{"percent_remaining":94.5,"entitlement":"20000","quota_remaining":18906.2}}}`)
	})
	d, err := c.Copilot(t.Context(), Session{Token: "key", Source: "GH_TOKEN"})
	summary := obj(d["summary"])
	if err != nil || d["token_source"] != "GH_TOKEN" || d["plan_label"] != "Max" || obj(d["primary"])["display_name"] != "AI Credits" ||
		summary["remaining_percent"] != 94 || summary["remaining"] != 18906 || summary["used"] != 1094 || summary["reset_time"] != "2026-10-01T00:00:00.000Z" ||
		obj(arr(d["buckets"])[0])["remaining_percent"] != 100 {
		t.Fatal(d, err)
	}
}

func TestCopilotUnsubscribed(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "sentinel", 404) })
	d, err := c.Copilot(t.Context(), Session{Token: "key"})
	if err != nil || d["available"] != false || d["subscription_status"] != "inactive" || d["subscription_source"] != "copilot_internal/user HTTP 404" {
		t.Fatal(d, err)
	}
}

func TestCopilotSKUPrecedence(t *testing.T) {
	for _, sku := range []string{`"future"`, "false", "1", "[]", "{}"} {
		d, err := normalizeCopilot([]byte(fmt.Sprintf(`{"copilot_plan":"individual","access_type_sku":%s,"quota_snapshots":{"chat":{"percent_remaining":80}}}`, sku)))
		if err != nil || d["subscription_status"] != "unknown" || d["available"] != false || d["plan_label"] != nil || obj(d["summary"])["remaining_percent"] != nil {
			t.Fatal(d, err)
		}
	}
	d, err := normalizeCopilot([]byte(`{"copilot_plan":"individual","access_type_sku":"free_limited_copilot",
        "quota_snapshots":{"completions":{"percent_remaining":100},"chat":{"percent_remaining":100},"premium_interactions":{"has_quota":false}}}`))
	if err != nil || d["subscription_status"] != "free" || obj(d["primary"])["bucket_id"] != "completions" {
		t.Fatal(d, err)
	}
}

func TestCopilotActiveRequiresSnapshots(t *testing.T) {
	for _, body := range []string{`{"copilot_plan":"individual"}`, `{"access_type_sku":"individual_pro","quota_snapshots":[]}`, "null", "[]", "{"} {
		_, err := normalizeCopilot([]byte(body))
		quotaError(t, err, false)
	}
}

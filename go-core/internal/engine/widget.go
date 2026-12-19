package engine

import (
	"math"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func percent(v any) bool                { n, ok := model.Number(v); return ok && n >= 0 && n <= 100 }
func resetOK(v any, now time.Time) bool { return v == nil || model.Time(v).After(now) }
func cacheMeta(status string, obs any, age, ttl time.Duration) row {
	m := row{"status": status, "age_seconds": model.Round(age.Seconds(), 3), "ttl_seconds": ttl.Seconds()}
	if obs != nil {
		m["observed_at"] = obs
	}
	return m
}
func claudeWidget(d row, now time.Time) row {
	if d["source"] != "browser" || store.Bad(d, "error", "stale_reason", "keychain_locked", "browser_key_unavailable") {
		return nil
	}
	for _, k := range []string{"5h", "7d"} {
		if !percent(d[k+"_left"]) || !resetOK(d[k+"_reset"], now) {
			return nil
		}
	}
	p := model.Project(d, "observed_at source 5h_left 7d_left 5h_reset 7d_reset")
	p["provider"] = "claude"
	p["available"] = true
	p["api_credit"] = nil
	p["plan"] = nil
	if s, ok := d["plan"].(string); ok {
		p["plan"] = s
	}
	weekly := []any{}
	byModel := row{}
	if model.Truth(d["weekly_models"]) && model.List(d["weekly_models"]) == nil {
		return nil
	}
	for _, v := range list(d["weekly_models"]) {
		m := obj(v)
		name, ok := m["model"].(string)
		if !ok || !percent(m["remaining_percent"]) || !resetOK(m["reset_time"], now) {
			return nil
		}
		weekly = append(weekly, model.Project(m, "model window used_percent remaining_percent reset_time severity is_active"))
		byModel[name] = m["remaining_percent"]
	}
	p["weekly_models"] = weekly
	p["7d_left_by_model"] = byModel
	p["cloud_session_credits"] = nil
	if d["cloud_session_credits"] != nil {
		c := obj(d["cloud_session_credits"])
		if c == nil {
			return nil
		}
		p["cloud_session_credits"] = model.Project(c, "remaining reported_remaining limit used expires_at expired locked_reason spendable amount_unit source_field")
	}
	return p
}
func widgetSnapshot(name string, data row, profile string, now time.Time) row {
	d := obj(data[name])
	ttl := 300 * time.Second
	if name == "claude" {
		ttl = 900 * time.Second
	}
	if !store.Fresh(d["observed_at"], now, ttl, 0) {
		return nil
	}
	age := now.Sub(model.Time(d["observed_at"]))
	if name != "claude" && store.Bad(d, "error", "stale_reason") {
		return nil
	}
	if name != "claude" && name != "grok" && model.Truth(d["unavailable_reason"]) {
		return nil
	}
	if name != "google" && store.Bad(d, "keychain_locked", "browser_key_unavailable") {
		return nil
	}
	d = model.Clone(d)
	var p row
	switch name {
	case "claude":
		p = claudeWidget(d, now)
	case "grok":
		if profile == "" || d["profile"] != profile || d["source"] != "grok.com GrokBuildBilling/GetGrokCreditsConfig" || model.Truth(d["page_observed_at"]) || d["window"] != "weekly" || !percent(d["left"]) || !model.Time(d["reset"]).After(now) {
			return nil
		}
		products := []any{}
		for i, v := range list(d["products"]) {
			if i >= 32 {
				break
			}
			m := obj(v)
			if percent(m["used_percent"]) {
				products = append(products, model.Project(m, "product display_name used_percent"))
			}
		}
		left, _ := model.Number(d["left"])
		summary := row{"window": "weekly", "product_count": len(products), "remaining_percent": left, "used_percent": 100 - left, "reset_time": d["reset"]}
		if capCents, ok := model.Number(d["on_demand_cap_cents"]); ok {
			summary["on_demand_enabled"] = capCents > 0
		}
		d["summary"] = summary
		d["reset_time"] = d["reset"]
		d["products"] = products
		delete(d, "page_snapshot")
	case "google":
		groups, buckets := list(d["quota_groups"]), list(d["buckets"])
		if d["quota_state"] != "live" || len(groups) == 0 || len(buckets) == 0 {
			return nil
		}
		if obj(d["summary"]) == nil {
			d["summary"] = row{"remaining_percent": d["daily_left"], "reset_time": d["daily_reset"], "bucket_count": get(d, "bucket_count", len(buckets)), "group_count": get(d, "group_count", len(groups)), "quota_state": "live"}
		}
	case "gemini":
		if d["available"] != true || d["subscription_status"] != "active" || !percent(d["left"]) && len(list(d["buckets"])) == 0 {
			return nil
		}
		if !percent(d["left"]) {
			d["left"] = nil
		}
		if obj(d["summary"]) == nil {
			d["summary"] = row{"remaining_percent": d["left"], "used_percent": d["used"], "reset_time": d["reset"], "reset_text": d["reset_text"], "bucket_count": get(d, "bucket_count", len(list(d["buckets"]))), "model_count": get(d, "model_count", 0)}
		}
		d["cached"] = true
		d["cache_age_seconds"] = model.Round(age.Seconds(), 3)
		d["cache_stale"] = false
		d["unavailable_reason"] = nil
	case "google_flow":
		if d["balance_total"] == nil {
			return nil
		}
		diag := []any{}
		for i, v := range list(d["profile_diagnostics"]) {
			if i >= 16 {
				break
			}
			if m := obj(v); m != nil {
				diag = append(diag, row{"profile": model.Text(m["profile"]), "status": model.Text(m["status"]), "reason": model.Text(m["reason"])})
			}
		}
		d["profile_diagnostics"] = diag
	default:
		return nil
	}
	if name != "claude" {
		p = Normalize(name, d, Options{}, now)
	}
	if p != nil {
		p["cache"] = cacheMeta("widget-hit", d["observed_at"], age, ttl)
	}
	return p
}
func get(d row, key string, def any) any {
	if v, ok := d[key]; ok {
		return v
	}
	return def
}

func runningHubBridge(d, p row, now time.Time) {
	if p["points_expiry_source"] == "browser live" || model.Truth(d["error"]) || d["points_expiry_source"] != "browser live" || !store.Fresh(d["points_expiry_observed_at"], now, 300*time.Second, 5*time.Second) {
		return
	}
	a := list(d["point_batches"])
	if len(a) == 0 {
		return
	}
	sum := 0.0
	for _, v := range a {
		n, ok := model.Number(obj(v)["remaining"])
		if !ok || n < 0 {
			return
		}
		sum += n
	}
	if p["remain_points"] != nil {
		n, ok := model.Number(p["remain_points"])
		if !ok || math.Abs(n-sum) > max(10, math.Abs(n)*.05) {
			return
		}
	}
	for _, k := range []string{"point_batches", "points_next_expiry", "points_expiring_next", "points_expiry_observed_at"} {
		p[k] = d[k]
	}
	p["points_expiry_source"] = "widget-bridge"
}
func (e *Engine) resolve(name string, p, data row, now time.Time) row {
	if p == nil {
		return nil
	}
	if name == "runninghub" && p["available"] == true {
		runningHubBridge(obj(data[name]), p, now)
	}
	code := model.Text(p["error_code"])
	local := model.Truth(p["browser_key_unavailable"]) || contains(strings.ToLower(model.Text(p["error"])), "authorization denied|operation not permitted|permission denied|keychain")
	use := false
	switch name {
	case "google":
		use = obj(p["summary"])["quota_state"] != "live" && classify(p) != "auth_expired" && classify(p) != "not_logged_in" && !strings.Contains(code, "auth")
	case "gemini":
		use = p["available"] != true && (local || code == "gemini_session_missing" || slicesCode(code, "gemini_cookie_unavailable"))
	case "grok":
		use = p["available"] != true && slicesCode(code, "grok_profile_unavailable")
	case "google_flow":
		denied := false
		for _, v := range list(p["profile_diagnostics"]) {
			m := obj(v)
			if m["status"] == "skipped" && m["reason"] == "cookie_access_denied" && (p["available"] != true || obj(data[name])["browser_profile"] == m["profile"]) {
				denied = true
			}
		}
		use = denied || p["available"] != true && (local || classify(p) == "permission_denied" || strings.Contains(model.Text(p["error"]), "chrome_cookie_permission_denied"))
		if use && p["available"] != true && code == "" {
			p["error_code"] = "chrome_cookie_permission_denied"
		}
	}
	if use {
		profile := ""
		if name == "grok" {
			profile = e.pages.GrokProfile()
		}
		if w := widgetSnapshot(name, data, profile, now); w != nil {
			p = w
		}
	}
	if name == "google_flow" {
		e.mu.Lock()
		if p["available"] == true {
			e.flowStreak = 0
		} else if !use && (classify(p) == "auth_expired" || classify(p) == "not_logged_in") && p["auth_failure_streak"] == nil && p["error"] != "No Google cookies for flow.google.com in Chrome" {
			e.flowStreak++
			p["auth_failure_streak"] = e.flowStreak
		}
		e.mu.Unlock()
	}
	if p["available"] == true {
		model.RefreshTranche(name, p, now)
	}
	return p
}
func slicesCode(code, extra string) bool {
	return code == extra || code == "chrome_cookie_permission_denied" || code == "keychain_locked" || code == "browser_key_unavailable"
}

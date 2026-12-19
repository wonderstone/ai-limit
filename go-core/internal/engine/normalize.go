package engine

import (
	"context"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

type row = model.Object

func obj(v any) row { return model.Obj(v) }
func list(v any) []any {
	if a := model.List(v); a != nil {
		return a
	}
	return []any{}
}
func object(v any) row {
	if o := obj(v); o != nil {
		return o
	}
	return row{}
}
func or(v any, fallback string) string {
	if s := model.Text(v); s != "" {
		return s
	}
	return fallback
}

// Adapt accepts a bound raw provider method. Credentials stay in the closure.
// Collectors that already emit public payloads can use ProviderFunc directly.
func Adapt(name string, fetch func(context.Context, Options) (model.Object, error)) ProviderCollector {
	return ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		data, e := fetch(ctx, o)
		if e != nil {
			if failure := publicFailure(name, e, data); failure != nil {
				return failure, nil
			}
			return nil, e
		}
		if data == nil {
			return nil, nil
		}
		return Normalize(name, data, o, time.Now()), nil
	})
}

// Normalize maps a Python live_* result to the read-only API allowlist.
// Pass observed_at and source alongside the provider data when available.
func Normalize(name string, d row, o Options, now time.Time) row {
	p := row{"provider": name, "available": true, "observed_at": or(d["observed_at"], model.ISO(now))}
	copyFields := func(fields string) { maps.Copy(p, model.Project(d, fields)) }
	source := func(fallback string) { p["source"] = or(d["source"], fallback) }
	summary := object(d["summary"])
	switch name {
	case "claude":
		p["source"] = "browser"
		p["plan"] = d["plan"]
		p["api_credit"] = nil
		for k, f := range map[string]string{"5h": "five_hour", "7d": "seven_day"} {
			win := obj(d[f])
			used, _ := model.Amount(win["utilization"])
			p[k+"_left"] = math.RoundToEven(100 - used)
			p[k+"_reset"] = win["resets_at"]
		}
		weekly := []any{}
		byModel := row{}
		for _, v := range list(d["limits"]) {
			item := obj(v)
			if item["kind"] != "weekly_scoped" {
				continue
			}
			m := obj(obj(item["scope"])["model"])
			label := or(m["display_name"], model.Text(m["id"]))
			pct, ok := model.Amount(item["percent"])
			if !ok || label == "" {
				continue
			}
			used := min(100, max(0, math.RoundToEven(pct)))
			byModel[label] = 100 - used
			weekly = append(weekly, row{"model": label, "window": "weekly", "remaining_percent": 100 - used, "used_percent": used, "reset_time": item["resets_at"], "severity": item["severity"], "is_active": model.Truth(item["is_active"])})
		}
		p["weekly_models"] = weekly
		p["7d_left_by_model"] = byModel
		p["cloud_session_credits"] = cloudCredits(d["iguana_necktie"], now)
	case "codex":
		source("web")
		copyFields("limit_id rate_limit_reached_type fallback_reason")
		p["allow_app_server"] = o.AllowAppServer
		p["plan"] = or(d["plan_type"], "?")
		for _, k := range []string{"credits", "rate_limit_reset_credits", "primary", "secondary"} {
			p[k] = model.First(d[k], nil)
		}
		for _, k := range []string{"group", "bucket"} {
			a := list(d[k+"s"])
			p[k+"s"] = a
			p[k+"_count"] = len(a)
		}
		for key, win := range map[string]string{"5h": "5h", "7d": "weekly"} {
			w := codexWindow(d, win)
			field := "weekly"
			if key == "5h" {
				field = "five_hour"
			}
			p[field] = w
			p[key+"_left"] = w["remaining_percent"]
			p[key+"_reset"] = w["reset_time"]
		}
	case "deepseek":
		p["source"] = "api.deepseek.com"
		p["available"] = model.Truth(d["is_available"])
		p["balances"] = list(d["balance_infos"])
	case "venice":
		source("api.venice.ai")
		p["available"] = model.Truth(d["available"])
		p["currency"] = "USD"
		copyFields("total_usd usd bundled_credits earned_credits diem diem_epoch_allocation diem_remaining_percent consumption_currency api_tier")
	case "runninghub":
		source("runninghub accountStatus")
		p["available"] = model.Truth(d["available"])
		copyFields("currency remain_money legacy_remain_coins points_next_expiry points_expiring_next points_expiry_source points_expiry_observed_at point_batches remain_points current_task_counts api_type")
	case "cloudflare":
		source("dash.cloudflare.com")
		p["available"] = model.Truth(d["available"])
		p["currency"] = "USD"
		p["total_usd"] = d["total_usd"]
		p["accounts"] = list(d["accounts"])
	case "google":
		source("google_quota")
		p["summary"] = summary
		p["primary"] = object(d["primary"])
		p["groups"] = list(d["quota_groups"])
		p["buckets"] = list(d["buckets"])
		p["antigravity"] = object(d["antigravity"])
	case "gemini", "copilot":
		copyFields("subscription_source plan")
		p["summary"] = summary
		p["buckets"] = list(d["buckets"])
		p["subscription_status"] = "unknown"
		if s, ok := d["subscription_status"]; ok {
			p["subscription_status"] = s
		}
		if name == "gemini" {
			source("gemini.google.com/usage")
			if v, ok := d["available"]; ok {
				p["available"] = model.Truth(v)
			}
			copyFields("cache_age_seconds unavailable_reason")
			p["cached"] = model.Truth(d["cached"])
			p["cache_stale"] = model.Truth(d["cache_stale"])
			p["models"] = list(d["models"])
		} else {
			source("api.github.com copilot_internal/user")
			p["available"] = model.Truth(d["available"])
			p["window"] = "monthly"
			copyFields("access_type_sku plan_label unit reset_time")
			maps.Copy(p, model.Project(summary, "remaining_percent remaining entitlement used overage_permitted overage_count"))
		}
	case "google_flow":
		source("flow.google.com RPC nzlxg")
		p["profile_diagnostics"] = list(d["profile_diagnostics"])
		copyFields("browser_profile plan paygate_tier credit_mode balance_total subscription_credits top_up_credits monthly_allowance daily_remaining reset_at reset_time")
	case "llm_api":
		p["source"] = "configured_api_keys"
		p["observed_at"] = or(d["generated_at"], model.ISO(now))
		p["balances"] = d
	case "grok":
		source("grok.com")
		p["window"] = model.First(summary["window"], d["period_type"])
		p["summary"] = summary
		p["products"] = list(d["products"])
		p["reset_time"] = d["reset_time"]
		maps.Copy(p, model.Project(summary, "remaining_percent used_percent"))
		if model.Truth(d["page_snapshot"]) {
			p["page_snapshot"] = true
		}
	default:
		return nil
	}
	p = model.Clone(p)
	model.RefreshTranche(name, p, now)
	return p
}
func cloudCredits(v any, now time.Time) row {
	if v == nil {
		return nil
	}
	d := obj(v)
	p := row{"amount_unit": "dollars", "source_field": "iguana_necktie"}
	for _, key := range []string{"remaining", "limit", "used"} {
		p[key] = nil
		if n, ok := model.Number(d[key+"_dollars"]); ok && n >= 0 {
			p[key] = n
		}
	}
	limit, l := model.Number(p["limit"])
	remaining, r := model.Number(p["remaining"])
	if l && r && remaining > limit {
		r = false
		p["remaining"] = nil
	}
	p["reported_remaining"] = p["remaining"]
	exp := model.Time(d["resets_at"])
	expired := !exp.IsZero() && !exp.After(now)
	p["expires_at"] = nil
	if !exp.IsZero() {
		p["expires_at"] = d["resets_at"]
	}
	reason, ok := d["locked_reason"].(string)
	p["locked_reason"] = nil
	if ok {
		p["locked_reason"] = reason
	}
	if reason != "" {
		p["remaining"] = nil
	} else if expired && r {
		p["remaining"] = 0
	}
	p["expired"] = expired
	p["spendable"] = l && r && remaining > 0 && !expired && reason == ""
	return p
}
func codexBucket(d row, window string) row {
	for _, x := range list(d["groups"]) {
		g := obj(x)
		if !model.Truth(g["default_group"]) && !strings.EqualFold(strings.TrimSpace(model.Text(g["display_name"])), "balance") {
			continue
		}
		for _, v := range list(g["buckets"]) {
			if obj(v)["window"] == window {
				return obj(v)
			}
		}
	}
	for _, v := range list(d["buckets"]) {
		b := obj(v)
		if strings.EqualFold(strings.TrimSpace(model.Text(b["group_display_name"])), "balance") && b["window"] == window {
			return b
		}
	}
	return nil
}
func codexWindow(d row, window string) row {
	b := codexBucket(d, window)
	var left, reset, minutes any
	read := func(b row) {
		left = b["remaining_percent"]
		if n, ok := model.Number(b["used_percent"]); left == nil && ok {
			left = 100 - n
		}
		reset = model.First(b["resets_at"], b["reset_time"])
	}
	read(b)
	if left == nil {
		left = obj(d["summary"])[window+"_remaining_percent"]
	}
	if window == "weekly" {
		s := obj(d["secondary"])
		if left == nil {
			if used, ok := model.Number(s["used_percent"]); ok {
				left = 100 - used
			}
		}
		if b == nil {
			reset = model.First(s["resets_at"], s["reset_time"])
		}
	}
	if left == nil && reset == nil {
		for _, k := range []string{"primary", "secondary"} {
			w := obj(d[k])
			if w == nil {
				continue
			}
			m, ok := model.Number(w["window_minutes"])
			if window == "5h" && (ok && m <= 300 || k == "primary" && w["window_minutes"] == nil) || window == "weekly" && (ok && m >= 10080 || k == "secondary" && w["window_minutes"] == nil) {
				read(w)
				minutes = w["window_minutes"]
				break
			}
		}
	}
	if left == nil && reset == nil {
		return nil
	}
	var used any
	if n, ok := model.Number(left); ok {
		used = max(0, min(100, 100-n))
	}
	return row{"window": window, "remaining_percent": left, "used_percent": used, "reset_time": reset, "window_minutes": minutes}
}

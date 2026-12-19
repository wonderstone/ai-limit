package engine

import (
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// menuQuota reads quota observations only. A matching session input always
// takes precedence, even if that input failed. Never return the raw cache.
func menuQuota(w store.Widget, name, pin string, now time.Time) row {
	d := obj(w.Data[name])
	if d == nil || store.Bad(d, "error", "error_code", "stale", "stale_reason", "unavailable_reason", "keychain_locked", "browser_key_unavailable") {
		return nil
	}
	if name == "google_flow" {
		if pin != "" && d["browser_profile"] != pin {
			return nil
		}
		if _, ok := model.Number(d["balance_total"]); !ok || d["source"] != "flow.google.com RPC nzlxg" {
			return nil
		}
		p := widgetSnapshot(name, w.Data, "", now)
		// The primary Flow response omits cache metadata. The separate
		// permission-error fallback retains its widget-hit marker.
		delete(p, "cache")
		return p
	}

	// The menu bar emits no per-row clock for these two providers. Use
	// its explicit snapshot time, never file mtime or the request clock.
	if _, ok := model.Number(w.Data["cached_at"]); !ok || !w.Status.Healthy || w.Status.ObservedAt == nil {
		return nil
	}
	at := *w.Status.ObservedAt
	if v, ok := d["observed_at"]; ok {
		at = model.Text(v)
	}
	if !store.Fresh(at, now, 300*time.Second, 5*time.Second) {
		return nil
	}
	var raw row
	switch name {
	case "copilot":
		raw = menuCopilot(d)
	case "cloudflare":
		raw = menuCloudflare(d, pin)
	}
	if raw == nil {
		return nil
	}
	raw["observed_at"] = at
	p := Normalize(name, raw, Options{}, now)
	widgetStale(p, d)
	return p
}

// Reject missing fields and nested objects in scalar positions. Menu data
// may include private account metadata alongside public quota fields.
func menuFields(d row, fields string) row {
	out := row{}
	for _, key := range strings.Fields(fields) {
		v, ok := d[key]
		if !ok {
			return nil
		}
		switch v.(type) {
		case nil, string, bool, float64:
			out[key] = v
		default:
			return nil
		}
	}
	return out
}

func menuCopilot(d row) row {
	raw := menuFields(d, "available source subscription_status subscription_source access_type_sku reported_plan unit reset")
	if raw == nil || raw["source"] != providers.CopilotSource || model.List(d["buckets"]) == nil {
		return nil
	}
	sku, plan, label, source, status := providers.CopilotPlan(raw["access_type_sku"], raw["reported_plan"])
	if raw["subscription_source"] == "copilot_internal/user HTTP 404" && status == "inactive" {
		source = "copilot_internal/user HTTP 404"
	}
	if status != raw["subscription_status"] || source != raw["subscription_source"] || raw["available"] != (status == "active" || status == "free") {
		return nil
	}
	buckets := []any{}
	for _, value := range list(d["buckets"]) {
		bucket := menuFields(obj(value), "bucket_id display_name window unlimited has_quota remaining_percent entitlement remaining used overage_permitted overage_count reset_time observed_at")
		if bucket == nil {
			return nil
		}
		buckets = append(buckets, bucket)
	}
	summary := menuFields(d, "remaining used entitlement overage_permitted overage_count left")
	if summary == nil || status == "active" && len(buckets) == 0 {
		return nil
	}
	summary["remaining_percent"] = summary["left"]
	delete(summary, "left")
	summary["bucket_count"], summary["reset_time"] = len(buckets), raw["reset"]
	raw["access_type_sku"], raw["plan"], raw["plan_label"] = sku, plan, label
	raw["reset_time"], raw["summary"], raw["buckets"] = raw["reset"], summary, buckets
	return raw
}

func menuCloudflare(d row, pin string) row {
	raw := menuFields(d, "source currency available total_usd")
	if raw == nil || raw["source"] != "browser live" || raw["currency"] != "USD" {
		return nil
	}
	total, numeric := model.Number(raw["total_usd"])
	if !numeric && raw["total_usd"] != nil || raw["available"] != (total > 0) {
		return nil
	}
	items := list(d["accounts"])
	if len(items) == 0 || pin != "" && len(items) != 1 {
		return nil
	}
	accounts := []any{}
	for _, value := range items {
		account := menuFields(obj(value), "account_id account_name balance_usd auto_topup_threshold_usd auto_topup_amount_usd spending_limit_enabled spending_limit_amount spending_limit_period")
		if model.Text(account["account_id"]) == "" || pin != "" && account["account_id"] != pin {
			return nil
		}
		if pin != "" {
			account["account_name"] = nil // pinned probes skip account discovery
		}
		accounts = append(accounts, account)
	}
	raw["source"], raw["accounts"] = providers.CloudflareSource, accounts
	return raw
}

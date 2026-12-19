package credits

import (
	"math"
	"strings"
	"time"
)

func ClaudeWeeklyModelLimits(d Data) []Data {
	out := []Data{}
	for _, v := range list(d["limits"]) {
		x := obj(v)
		if x["kind"] != "weekly_scoped" {
			continue
		}
		m := obj(obj(x["scope"])["model"])
		name := str(m["display_name"])
		if name == "" {
			name = str(m["id"])
		}
		if name == "" || number(x["percent"]) == nil {
			continue
		}
		used := int(max(0, min(100, math.RoundToEven(num(x["percent"])))))
		out = append(out, Data{
			"model":             name,
			"window":            "weekly",
			"used_percent":      used,
			"remaining_percent": 100 - used,
			"reset_time":        x["resets_at"],
			"severity":          x["severity"],
			"is_active":         x["is_active"] == true,
		})
	}
	return out
}

func ClaudeCloudSessionCredits(d Data, now time.Time) Data {
	if d["iguana_necktie"] == nil {
		return nil
	}
	x := obj(d["iguana_necktie"])
	amount := func(v any) any {
		if _, ok := v.(string); ok {
			return nil
		}
		return nonneg(v)
	}
	limit, remaining := amount(x["limit_dollars"]), amount(x["remaining_dollars"])
	if limit != nil && num(remaining) > num(limit) {
		remaining = nil
	}
	end := x["resets_at"]
	t := instant(end)
	if t.IsZero() {
		end = nil
	}
	expired := end != nil && !t.After(now)
	lock, _ := x["locked_reason"].(string)
	reported := remaining
	if lock != "" {
		remaining = nil
	} else if expired && remaining != nil {
		remaining = 0.0
	}
	return Data{
		"remaining":          remaining,
		"reported_remaining": reported,
		"limit":              limit,
		"used":               amount(x["used_dollars"]),
		"expires_at":         end,
		"expired":            expired,
		"locked_reason":      value(lock),
		"spendable":          limit != nil && num(remaining) > 0,
		"amount_unit":        "dollars",
		"source_field":       "iguana_necktie",
	}
}

func restrictions(v any) any {
	if a := list(v); a != nil {
		out := []string{}
		for _, s := range a[:min(32, len(a))] {
			if t := clean(s, 120); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	return value(clean(v, 240))
}

func normalizeClaude(d Data, b Binding) (Data, string) {
	name := clean(d["org_name"], 160)
	if str(d["org_id"]) != b.OrgID || (name != "" && b.OrgName != "" && !strings.EqualFold(name, b.OrgName)) {
		return nil, "account_mismatch"
	}
	r := Data{
		"currency":           value(clean(d["source_currency"], 8)),
		"purchased_balance":  number(d["purchased_balance"]),
		"total":              number(d["balance"]),
		"source_updated_at":  value(clean(d["source_updated_at"], 80)),
		"next_grant_at":      value(clean(d["next_grant_at"], 80)),
		"usage_restrictions": restrictions(d["usage_restrictions"]),
	}
	if name != "" {
		r["organization_identity"] = Data{"id": b.OrgID, "name": name}
	}
	for _, key := range []string{"promo_tranches", "paid_tranches"} {
		raw := list(d[key])
		if raw == nil {
			continue
		}
		grants := []any{}
		total := 0.0
		known := true
		for _, v := range raw {
			x := obj(v)
			if x == nil {
				if key == "paid_tranches" {
					known = false
				}
				continue
			}
			if len(grants) >= MaxGrants {
				return nil, "too_many_grants"
			}
			rem := number(x["remaining"])
			known = known && rem != nil
			total += num(rem)
			grants = append(grants, Data{
				"name":               value(clean(x["name"], 120)),
				"program_id":         value(clean(x["program_id"], 120)),
				"granted":            number(x["granted"]),
				"remaining":          rem,
				"expires_at":         value(clean(x["expires_at"], 80)),
				"granted_at":         value(clean(x["granted_at"], 80)),
				"usage_restrictions": restrictions(x["usage_restrictions"]),
			})
		}
		if key == "promo_tranches" {
			r["grants"] = grants
			if known {
				r["promotional_balance"] = total
			}
		} else if known && r["purchased_balance"] != nil && math.Abs(num(r["purchased_balance"])-total) <= .01*float64(max(1, len(grants))) {
			r["purchased_grants"] = grants
		}
	}
	return r, ""
}

func ClaudeLegacy(r Data, now time.Time) Data {
	if r["status"] != "ok" && r["status"] != "stale" {
		return nil
	}
	grants := list(r["grants"])
	if grants == nil {
		grants = []any{}
	}
	total := 0.0
	known := len(grants) > 0
	exp := ""
	for _, v := range grants {
		g := obj(v)
		total += num(g["granted"])
		known = known && number(g["granted"]) != nil
		if t := str(g["expires_at"]); t != "" && (exp == "" || t < exp) {
			exp = t
		}
	}
	org := obj(r["organization_identity"])
	bal := number(r["total"])
	var granted, pct any
	if known {
		granted = total
		if total > 0 && bal != nil {
			pct = int(max(0, min(100, math.RoundToEven(num(bal)/total*100))))
		}
	}
	return Data{
		"org_id":                org["id"],
		"org_name":              org["name"],
		"currency":              r["currency"],
		"balance":               bal,
		"granted":               granted,
		"remaining_percent":     pct,
		"expires_at":            value(exp),
		"tranches":              grants,
		"next_expiring_tranche": NextExpiringTranche(grants, now),
		"auto_reload":           nil,
		"source":                r["source"],
		"observed_at":           r["observed_at"],
		"status":                r["status"],
	}
}

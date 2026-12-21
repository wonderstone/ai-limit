package credits

import (
	"math"
	"strings"
)

// Claude subscription weekly-model limits, cloud session credits and the
// legacy credit view are produced on the live path by engine.Normalize,
// engine.cloudCredits and model.LegacyCredit; this file only normalizes the
// platform billing payload for an api-credit binding.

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

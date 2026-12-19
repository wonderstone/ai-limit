package model

import (
	"math"
	"strings"
	"time"
)

type Tranche struct {
	Remaining float64  `json:"remaining"`
	Granted   *float64 `json:"granted"`
	ExpiresAt string   `json:"expires_at"`
	Hours     float64  `json:"hours_to_expire"`
	Count     int      `json:"overlap_count"`
	Urgency   string   `json:"urgency"`
}

// NextTranche pools active grants within one second of the earliest expiry.
func NextTranche(items []any, now time.Time) *Tranche {
	var earliest time.Time
	var active []Object
	for _, v := range items {
		g := Obj(v)
		r, ok := Amount(g["remaining"])
		exp := Time(strings.TrimSpace(Text(g["expires_at"])))
		if !ok || r <= 0 || g["expired"] == true || g["spendable"] == false || !exp.After(now) {
			continue
		}
		if earliest.IsZero() || exp.Before(earliest) {
			earliest = exp
		}
		active = append(active, g)
	}
	if len(active) == 0 {
		return nil
	}
	t := Tranche{Count: len(active), Hours: Round(earliest.Sub(now).Hours(), 2), Urgency: "normal"}
	if t.Hours <= 24 {
		t.Urgency = "red"
	} else if t.Hours <= 48 {
		t.Urgency = "yellow"
	}
	all := true
	sum := 0.0
	for _, g := range active {
		s := strings.TrimSpace(Text(g["expires_at"]))
		if Time(s).Sub(earliest) >= time.Second {
			continue
		}
		if t.ExpiresAt == "" {
			t.ExpiresAt = s
		}
		rem, _ := Amount(g["remaining"])
		t.Remaining += rem
		granted, ok := Amount(g["granted"])
		all = all && ok
		sum += granted
	}
	t.Remaining = Round(t.Remaining, 2)
	if all {
		sum = Round(sum, 2)
		t.Granted = &sum
	}
	return &t
}

func RefreshTranche(name string, p Object, now time.Time) {
	var items []any
	switch name {
	case "codex":
		c := Obj(p["credits"])
		if c == nil {
			if _, ok := p["next_expiring_tranche"]; ok {
				p["next_expiring_tranche"] = nil
			}
			return
		}
		if Truth(c["has_credits"]) && !Truth(c["unlimited"]) {
			items = List(c["batches"])
		}
		delete(c, "next_expiring_tranche")
	case "runninghub":
		items = List(p["point_batches"])
		if len(items) == 0 {
			rem := p["points_expiring_next"]
			if rem == nil {
				rem = p["remain_points"]
			}
			items = []any{Object{"remaining": rem, "expires_at": p["points_next_expiry"]}}
		}
	case "google_flow":
		rem := p["subscription_credits"]
		if rem == nil && !Truth(p["top_up_credits"]) {
			rem = p["balance_total"]
		}
		if _, ok := Number(rem); ok {
			items = []any{Object{"remaining": rem, "granted": p["monthly_allowance"], "expires_at": First(p["reset_at"], p["reset_time"])}}
		}
	default:
		return
	}
	p["next_expiring_tranche"] = nil
	if t := NextTranche(items, now); t != nil {
		p["next_expiring_tranche"] = t
		if name == "codex" {
			Obj(p["credits"])["next_expiring_tranche"] = t
		}
	}
}

func Spendable(p Object, now time.Time) {
	var combined []any
	expiredAny := false
	for _, pair := range [][2]string{{"grants", "promotional_balance"}, {"purchased_grants", "purchased_balance"}} {
		expiredAmount := 0.0
		for _, v := range List(p[pair[0]]) {
			g := Obj(v)
			if g == nil {
				continue
			}
			exp := Time(g["expires_at"])
			r, ok := Amount(g["remaining"])
			expired := !exp.IsZero() && !exp.After(now)
			g["expired"] = expired
			g["spendable"] = !expired && ok && r > 0
			if expired {
				if ok && r > 0 {
					expiredAny = true
					expiredAmount += r
				}
				g["remaining"] = 0.0
			}
			combined = append(combined, g)
		}
		if b, ok := Amount(p[pair[1]]); ok && expiredAmount > 0 {
			p[pair[1]] = max(0, b-expiredAmount)
		}
	}
	if expiredAny {
		a, x := Amount(p["promotional_balance"])
		b, y := Amount(p["purchased_balance"])
		p["total"] = nil
		if x && y {
			p["total"] = a + b
		}
	}
	p["next_expiring_tranche"] = NextTranche(combined, now)
}

func LegacyCredit(p Object, now time.Time) Object {
	if p["status"] != "ok" && p["status"] != "stale" {
		return nil
	}
	grants := List(p["grants"])
	if grants == nil {
		grants = []any{}
	}
	org := Obj(p["organization_identity"])
	v := Project(p, "currency source observed_at status")
	v["org_id"] = org["id"]
	v["org_name"] = org["name"]
	v["tranches"] = grants
	v["auto_reload"] = nil
	v["next_expiring_tranche"] = NextTranche(grants, now)
	v["granted"] = nil
	v["balance"] = nil
	v["remaining_percent"] = nil
	v["expires_at"] = nil
	total, ok := Amount(p["total"])
	if ok {
		v["balance"] = total
	}
	all := len(grants) > 0
	sum := 0.0
	for _, item := range grants {
		g := Obj(item)
		n, valid := Amount(g["granted"])
		all = all && valid
		sum += n
		if exp := Text(g["expires_at"]); exp != "" && (v["expires_at"] == nil || exp < Text(v["expires_at"])) {
			v["expires_at"] = exp
		}
	}
	if all {
		v["granted"] = sum
		if sum > 0 && ok {
			v["remaining_percent"] = min(100, max(0, math.RoundToEven(total/sum*100)))
		}
	}
	return v
}

func AuthCode(code string) bool {
	switch code {
	case "platform_auth_expired", "auth_unavailable", "google_platform_auth_unavailable", "session_expired", "account_session_invalid", "auth_expired", "token_expired":
		return true
	}
	return false
}
func BillingURLs() map[string]string {
	return map[string]string{
		"openai": "https://platform.openai.com/settings/organization/billing/overview",
		"google": "https://aistudio.google.com/billing",
		"claude": "https://platform.claude.com/settings/billing",
	}
}

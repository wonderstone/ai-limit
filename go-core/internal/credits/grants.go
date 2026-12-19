package credits

import (
	"math"
	"strconv"
	"strings"
	"time"
)

const MaxGrants = 256

// Format the original float directly. Scaling first changes Python's
// round(x, 2) near half cents such as 2.675.
func round(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return v
}

// NextExpiringTranche combines spendable grants expiring within one second
// of the first expiry, preserving unknown original amounts.
func NextExpiringTranche(grants []any, now time.Time) Data {
	var first time.Time
	active := []Data{}
	for _, v := range grants {
		g := obj(v)
		t := instant(g["expires_at"])
		if g["expired"] == true || g["spendable"] == false || num(g["remaining"]) <= 0 || !t.After(now) {
			continue
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		active = append(active, g)
	}
	if len(active) == 0 {
		return nil
	}
	var rem, total float64
	var expiry any
	known := true
	for _, g := range active {
		if instant(g["expires_at"]).Sub(first) >= time.Second {
			continue
		}
		if expiry == nil {
			expiry = g["expires_at"]
		}
		rem += num(g["remaining"])
		total += num(g["granted"])
		known = known && number(g["granted"]) != nil
	}
	var granted any
	if known {
		granted = round(total)
	}
	hours := round((float64(first.Unix()-now.Unix()) + float64(first.Nanosecond()-now.Nanosecond())/1e9) / 3600)
	urgency := "normal"
	if hours <= 24 {
		urgency = "red"
	} else if hours <= 48 {
		urgency = "yellow"
	}
	return Data{
		"remaining":       round(rem),
		"granted":         granted,
		"expires_at":      expiry,
		"hours_to_expire": hours,
		"overlap_count":   len(active),
		"urgency":         urgency,
	}
}

// SpendableView re-evaluates expiries without mutating cached source data.
func SpendableView(d Data, now time.Time) Data {
	r := copyMap(d)
	if r == nil {
		return nil
	}
	expiredAny := false
	var all []any
	for _, pair := range [][2]string{{"grants", "promotional_balance"}, {"purchased_grants", "purchased_balance"}} {
		grants := list(r[pair[0]])
		all = append(all, grants...)
		var loss float64
		for _, raw := range grants {
			g := obj(raw)
			if g == nil {
				continue
			}
			t := instant(g["expires_at"])
			expired := !t.IsZero() && !t.After(now)
			rem := num(g["remaining"])
			g["expired"] = expired
			g["spendable"] = !expired && rem > 0
			if expired {
				g["remaining"] = 0.0
				loss += max(0, rem)
			}
		}
		if loss > 0 {
			expiredAny = true
			if b := number(r[pair[1]]); b != nil {
				r[pair[1]] = max(0, b.(float64)-loss)
			}
		}
	}
	if expiredAny {
		r["total"] = nil
		if number(r["promotional_balance"]) != nil && number(r["purchased_balance"]) != nil {
			r["total"] = num(r["promotional_balance"]) + num(r["purchased_balance"])
		}
	}
	r["next_expiring_tranche"] = nil
	if n := NextExpiringTranche(all, now); n != nil {
		r["next_expiring_tranche"] = n
	}
	return r
}

func NormalizeCreditGrants(raw Data, now time.Time) Data {
	total, paid := nonneg(raw["total_available"]), nonneg(raw["total_paid_available"])
	var promo any
	if total != nil && paid != nil && num(total) >= num(paid) {
		promo = num(total) - num(paid)
	}
	r := Data{"currency": "USD", "total": total, "purchased_balance": paid, "promotional_balance": promo, "grants": nil, "purchased_grants": nil}
	container := obj(raw["grants"])
	rows := list(container["data"])
	if rows == nil || len(rows) > MaxGrants || container["has_more"] == true {
		return r
	}
	promotional, purchased := []any{}, []any{}
	var promoSum, paidSum float64
	epochNow := float64(now.Unix()) + float64(now.Nanosecond())/1e9
	for _, v := range rows {
		row := obj(v)
		id := str(row["id"])
		isPromo := strings.HasPrefix(id, "chatgpt_api_credits_promo_")
		if !isPromo && !strings.HasPrefix(id, "in_") {
			continue
		}
		amount, used := nonneg(row["grant_amount"]), nonneg(row["used_amount"])
		start, end := nonneg(row["effective_at"]), nonneg(row["expires_at"])
		if amount == nil || used == nil || num(used) > num(amount) {
			return r
		}
		if row["is_scheduled"] == true || row["is_held_for_prepaid_transition"] == true || (start != nil && num(start) > epochNow) {
			continue
		}
		rem := num(amount) - num(used)
		if rem <= 0 || (end != nil && num(end) <= epochNow) {
			continue
		}
		g := Data{"granted": amount, "remaining": rem, "expires_at": epoch(end), "granted_at": epoch(start)}
		if isPromo {
			g["name"] = "ChatGPT API credit"
			g["program_id"] = "chatgpt_api_credits_promo"
			promoSum += rem
			promotional = append(promotional, g)
		} else {
			g["name"] = "Purchased API credit"
			g["program_id"] = "openai_purchased_credit"
			paidSum += rem
			purchased = append(purchased, g)
		}
	}
	if promo != nil && math.Abs(promoSum-num(promo)) <= .00001 {
		r["grants"] = promotional
	}
	if paid != nil && math.Abs(paidSum-num(paid)) <= .01 {
		r["purchased_grants"] = purchased
	}
	return r
}

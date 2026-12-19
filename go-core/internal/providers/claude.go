package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
)

func ClaudeOrganizationID(s Session) string {
	return cookieValue(s.Cookie, "lastActiveOrg")
}

func (c *Client) claudeSubscription(ctx context.Context, s Session, suffix, ref string) (Data, error) {
	id := ClaudeOrganizationID(s)
	if id == "" || cookieValue(s.Cookie, "sessionKey") == "" {
		return nil, fail("auth_unavailable", true)
	}
	if s.OrgID != "" && id != s.OrgID {
		return nil, fail("account_mismatch", false)
	}
	if id == "." || id == ".." {
		return nil, fail("invalid_organization", false)
	}
	const origin = "https://claude.ai"
	return c.json(ctx, "GET", origin+"/api/organizations/"+url.PathEscape(id)+suffix, browserHeaders(origin, ref, s.Cookie), nil)
}

func (c *Client) Claude(ctx context.Context, s Session) (Data, error) {
	return c.claudeSubscription(ctx, s, "/usage", "/settings/usage")
}

func (c *Client) ClaudePlan(ctx context.Context, s Session, usage Data, localTier string) (string, error) {
	d, e := c.claudeSubscription(ctx, s, "", "/settings/billing")
	var genericMax bool
	for _, src := range []Data{d, usage} {
		for _, field := range []string{"raven_type", "organization_rate_limit_tier", "rate_limit_tier", "plan_tier", "seat_tier", "subscription_type", "plan_type", "plan"} {
			tier := claudeTierCode(str(src[field]))
			if tier == "max" {
				genericMax = true
			}
			if plan := claudeTierPlan(tier); plan != "" {
				return plan, nil
			}
		}
		if slices.Contains(arr(src["capabilities"]), any("claude_ultra")) {
			return "Ultra", nil
		}
	}
	if genericMax || slices.Contains(arr(d["capabilities"]), any("claude_max")) {
		if claudeTierPlan(claudeTierCode(localTier)) == "Ultra" {
			return "Ultra", nil
		}
		return "Max", nil
	}
	if e != nil {
		return "", e
	}
	for _, plan := range [][2]string{{"claude_pro", "Pro"}, {"raven", "Enterprise"}, {"chat", "Free"}} {
		if slices.Contains(arr(d["capabilities"]), any(plan[0])) {
			return plan[1], nil
		}
	}
	return "", nil
}

func claudeTierCode(raw string) string {
	tier := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "default_")
	return strings.TrimPrefix(tier, "claude_")
}

func claudeTierPlan(tier string) string {
	switch tier {
	case "ultra", "max_20x": // Claude Code's legacy ID for the web Ultra plan.
		return "Ultra"
	case "max_5x":
		return "Max"
	case "pro":
		return "Pro"
	case "free":
		return "Free"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	default:
		return ""
	}
}

// ClaudeCredits requires an exact prepaid organization. A subscription
// session is separate and must never be substituted for a platform session.
func (c *Client) ClaudeCredits(ctx context.Context, s Session) (Data, error) {
	id := strings.TrimSpace(s.OrgID)
	if id == "" || cookieValue(s.Cookie, "sessionKey") == "" {
		return nil, nil
	}
	if id == "." || id == ".." {
		return nil, fail("account_mismatch", false)
	}
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	const origin = "https://platform.claude.com"
	const orgs = origin + "/api/organizations"
	h := browserHeaders(origin, "/settings/billing", s.Cookie)
	b, e := c.request(ctx, "GET", orgs, h, nil, 1<<20)
	if e != nil {
		return nil, e
	}
	var list []any
	if json.Unmarshal(b, &list) != nil || list == nil {
		return nil, fail("invalid_organizations", false)
	}
	for _, v := range list {
		org := obj(v)
		if org["uuid"] != id || org["billing_type"] != "prepaid" && !slices.Contains(arr(org["capabilities"]), any("api")) {
			continue
		}
		b, e = c.request(ctx, "GET", orgs+"/"+url.PathEscape(id)+"/prepaid/credits", h, nil, 1<<20)
		if e != nil {
			return nil, e
		}
		// Keep integer cents distinguishable from floats for Console's purchased total.
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var credit Data
		if !json.Valid(b) || dec.Decode(&credit) != nil || credit == nil {
			return nil, fail("invalid_credits", false)
		}
		return NormalizeClaudeCredits(org, credit, c.now()), nil
	}
	return nil, fail("account_mismatch", false)
}

func claudeMoney(v any) any {
	for _, k := range []string{"money", "credits"} {
		d := obj(obj(v)[k])
		minor, ok := number(d["amount_minor"])
		if !ok {
			continue
		}
		exp := 2.
		if raw, exists := d["exponent"]; exists {
			exp, ok = number(raw)
			if !ok || exp > 308 || exp < -308 {
				continue
			}
		}
		if n, ok := number(minor / math.Pow10(int(exp))); ok {
			return n
		}
	}
	return nil
}

func claudeTranche(t Data) Data {
	out := Data{"name": t["name"], "program_id": t["program_id"], "expires_at": t["expires_at"], "granted_at": t["granted_at"]}
	for _, k := range []string{"remaining", "granted"} {
		out[k] = claudeMoney(t[k])
		if out[k] == nil {
			if n, ok := number(t[k+"_amount_minor_units"]); ok {
				out[k] = n / 100
			}
		}
	}
	return out
}

func cents(v any) (float64, bool) {
	switch x := v.(type) {
	case string:
		return 0, false
	case json.Number:
		if _, e := x.Int64(); e != nil {
			return 0, false
		}
	}
	n, ok := number(v)
	return n, ok && n >= 0 && n == math.Trunc(n)
}

func claudeActive(t Data, now time.Time) (bool, bool) {
	if t["expires_at"] == nil || t["expires_at"] == "" {
		return true, true
	}
	end, e := time.Parse(time.RFC3339Nano, str(t["expires_at"]))
	return end.After(now), e == nil
}

func purchased(d Data, now time.Time) any {
	if v, ok := d["purchased_balance"]; ok {
		return claudeMoney(v)
	}
	amount, ok := cents(d["amount"])
	if !ok || !strings.EqualFold(str(d["currency"]), "USD") {
		return nil
	}
	// Console tolerates a one-cent rounding error per active tranche.
	var totals [2]float64
	tolerance := 0.
	for i, key := range []string{"tranches", "promo_tranches"} {
		entries := arr(d[key])
		if entries == nil {
			return nil
		}
		for _, entry := range entries {
			t := obj(entry)
			currency := str(t["currency"])
			if currency == "" {
				return nil
			}
			if !strings.EqualFold(currency, "USD") {
				continue
			}
			rem, ok := cents(t["remaining_amount_minor_units"])
			if !ok {
				return nil
			}
			active, ok := claudeActive(t, now)
			if !ok {
				return nil
			}
			if !active {
				continue
			}
			totals[i] += rem
			tolerance++
		}
	}
	paid, promo := totals[0], totals[1]
	if promo > 0 {
		if amount-paid-promo <= tolerance {
			amount = min(paid, amount)
		} else {
			amount = max(0, amount-promo)
		}
	}
	return amount / 100
}

func paidTranches(d Data, now time.Time) any {
	currency := strings.TrimSpace(str(d["currency"]))
	items := arr(d["tranches"])
	if currency == "" || items == nil {
		return nil
	}
	out := []any{}
	for _, item := range items {
		t := obj(item)
		cur := strings.TrimSpace(str(t["currency"]))
		if cur == "" {
			return nil
		}
		if !strings.EqualFold(cur, currency) {
			continue
		}
		active, ok := claudeActive(t, now)
		if !ok {
			return nil
		}
		if !active {
			continue
		}
		row := claudeTranche(t)
		rem, ok := number(row["remaining"])
		if !ok || rem < 0 {
			return nil
		}
		if rem > 0 {
			out = append(out, row)
		}
	}
	return out
}

func NormalizeClaudeCredits(org, d Data, now time.Time) Data {
	balance := claudeMoney(d["balance"])
	if balance == nil {
		if n, ok := number(d["balance_credits"]); ok {
			balance = n
		} else if n, ok := number(d["amount"]); ok {
			balance = n / 100
		}
	}
	tranches := []any{}
	for _, v := range arr(d["tranches"]) {
		if t := obj(v); t != nil {
			tranches = append(tranches, claudeTranche(t))
		}
	}
	var promo, expiry, granted, percent any
	if items := arr(d["promo_tranches"]); items != nil {
		rows := []any{}
		for _, v := range items {
			if obj(v) == nil {
				rows = nil
				break
			}
			rows = append(rows, claudeTranche(obj(v)))
		}
		if rows != nil {
			promo = rows
			tranches = append(tranches, rows...)
		}
	}
	for _, v := range tranches {
		t := obj(v)
		if n, ok := number(t["granted"]); ok {
			granted = num(granted) + n
		}
		if s := str(t["expires_at"]); s != "" && (expiry == nil || s < str(expiry)) {
			expiry = s
		}
	}
	if s := str(d["next_expires_at"]); s != "" {
		expiry = s
	}
	if balance != nil && num(granted) != 0 {
		percent = int(max(0., min(100., math.RoundToEven(num(balance)/num(granted)*100))))
	}
	currency := str(d["currency"])
	if currency == "" {
		currency = "USD"
	}
	return Data{
		"org_id":             org["uuid"],
		"org_name":           org["name"],
		"currency":           currency,
		"balance":            balance,
		"granted":            granted,
		"remaining_percent":  percent,
		"expires_at":         expiry,
		"tranches":           tranches,
		"promo_tranches":     promo,
		"paid_tranches":      paidTranches(d, now),
		"purchased_balance":  purchased(d, now),
		"source_currency":    d["currency"],
		"source_updated_at":  d["source_updated_at"],
		"next_grant_at":      d["next_grant_at"],
		"usage_restrictions": d["usage_restrictions"],
		"auto_reload":        len(obj(d["auto_reload_settings"])) > 0 || d["auto_reload_settings"] == true,
		"source":             "platform.claude.com",
	}
}

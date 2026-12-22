package providers

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var codexAccount = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")

func webWindow(d Data) any {
	if len(d) == 0 {
		return nil
	}
	var minutes, kind any
	if sec := num(d["limit_window_seconds"]); sec != 0 {
		m := int(math.Floor(sec / 60))
		minutes = m
		switch {
		case m <= 300:
			kind = "5h"
		case m >= 10080:
			kind = "weekly"
		default:
			kind = strconv.Itoa(m) + "m"
		}
	}
	used := num(d["used_percent"])
	return Data{
		"used_percent":      used,
		"remaining_percent": int(max(0., min(100., math.RoundToEven(100-used)))),
		"window_minutes":    minutes,
		"window":            kind,
		"resets_at":         d["reset_at"],
		"reset_time":        d["reset_at"],
	}
}

func codexGroup(name string, rate Data, primary bool) Data {
	buckets := []any{}
	for i, k := range []string{"primary_window", "secondary_window"} {
		b := obj(webWindow(obj(rate[k])))
		if b == nil {
			continue
		}
		label := []string{"Primary usage limit", "Secondary usage limit"}[i]
		switch b["window"] {
		case "5h":
			label = "5 hour usage limit"
		case "weekly":
			label = "Weekly usage limit"
		}
		b["display_name"] = label
		b["group_display_name"] = name
		b["default_group"] = primary
		buckets = append(buckets, b)
	}
	allowed := true
	if v, ok := rate["allowed"]; ok {
		allowed = optionalBool(v) == true
	}
	return Data{
		"display_name":  name,
		"default_group": primary,
		"allowed":       allowed,
		"limit_reached": optionalBool(rate["limit_reached"]) == true,
		"buckets":       buckets,
	}
}

func NormalizeCodexWeb(d Data, now time.Time) Data {
	rate := obj(d["rate_limit"])
	nested := obj(d["rateLimits"])
	def := codexGroup("Balance", rate, true)
	groups := []any{def}
	buckets := append([]any{}, arr(def["buckets"])...)
	for _, v := range arr(d["additional_rate_limits"]) {
		row := obj(v)
		name := str(row["limit_name"])
		if name == "" {
			name = str(row["metered_feature"])
		}
		if strings.Contains(strings.ToLower(name), "spark") {
			continue
		}
		if name == "" {
			name = "Additional Codex limit"
		}
		g := codexGroup(name, obj(row["rate_limit"]), false)
		groups = append(groups, g)
		buckets = append(buckets, arr(g["buckets"])...)
	}
	summary := Data{"5h_remaining_percent": nil, "weekly_remaining_percent": nil, "bucket_count": len(buckets), "group_count": len(groups)}
	selected := arr(def["buckets"])
	if len(selected) == 0 {
		selected = buckets
	}
	for _, v := range selected {
		b := obj(v)
		key := str(b["window"]) + "_remaining_percent"
		if prev, ok := summary[key]; ok && (prev == nil || num(prev) > num(b["remaining_percent"])) {
			summary[key] = b["remaining_percent"]
		}
	}
	credits := obj(d["credits"])
	if len(credits) == 0 {
		credits = obj(nested["credits"])
	}
	return Data{
		"limit_id":                 nil,
		"limit_name":               nil,
		"primary":                  webWindow(obj(rate["primary_window"])),
		"secondary":                webWindow(obj(rate["secondary_window"])),
		"groups":                   groups,
		"buckets":                  buckets,
		"summary":                  summary,
		"credits":                  codexCredits(credits, nil, now),
		"rate_limit_reset_credits": resetInventory(d, nested),
		"plan_type":                d["plan_type"],
		"rate_limit_reached_type":  rate["rate_limit_reached_type"],
	}
}

// NormalizeCodexRemote accepts an account/rateLimits/read result or its rateLimits field.
func NormalizeCodexRemote(result Data, now time.Time) Data {
	rate := obj(result["rateLimits"])
	if rate == nil {
		rate = result
	}
	window := func(d Data) any {
		if len(d) == 0 {
			return nil
		}
		return Data{"used_percent": num(d["usedPercent"]), "window_minutes": d["windowDurationMins"], "resets_at": d["resetsAt"]}
	}
	return Data{
		"limit_id":                 rate["limitId"],
		"limit_name":               rate["limitName"],
		"primary":                  window(obj(rate["primary"])),
		"secondary":                window(obj(rate["secondary"])),
		"credits":                  codexCredits(obj(rate["credits"]), nil, now),
		"rate_limit_reset_credits": resetInventory(result, rate),
		"plan_type":                rate["planType"],
		"rate_limit_reached_type":  rate["rateLimitReachedType"],
	}
}

func (c *Client) Codex(ctx context.Context, s Session) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	const origin = "https://chatgpt.com"
	h := browserHeaders(origin, "/codex/cloud/settings/analytics", s.Cookie)
	token, id := s.Token, strings.TrimSpace(s.AccountID)
	if token == "" {
		if s.Cookie == "" {
			return nil, fail("auth_unavailable", true)
		}
		auth, e := c.json(ctx, "GET", origin+"/api/auth/session", h, nil)
		if e != nil {
			return nil, e
		}
		if auth["error"] == "RefreshAccessTokenError" {
			return nil, fail("session_expired", true)
		}
		token = str(auth["accessToken"])
		if token == "" {
			return nil, fail("auth_unavailable", true)
		}
		active := strings.TrimSpace(str(obj(auth["account"])["id"]))
		if id != "" && id != active {
			return nil, fail("account_mismatch", false)
		}
		id = active
	}
	h["Authorization"] = "Bearer " + token
	d, e := c.json(ctx, "GET", origin+"/backend-api/codex/usage", h, nil)
	if e != nil {
		return nil, e
	}
	now := c.now()
	out := NormalizeCodexWeb(d, now)
	if s.Profile != "" {
		out["cookie_source"] = s.Profile
	}
	credits := obj(out["credits"])
	usageID := strings.TrimSpace(str(d["account_id"]))
	if !codexAccount.MatchString(id) {
		id = usageID
	}
	if !codexAccount.MatchString(id) || (usageID != "" && usageID != id) {
		// Unknown account, or usage answered for another account than the
		// session: no batch read and no cache read or write.
		return out, nil
	}
	if liveBal, ok := number(credits["balance"]); credits["has_credits"] == false || (ok && liveBal == 0) {
		// Authoritative zero: an old inventory must not come back later.
		c.clearCodexBatchesCache(s, id, now)
		return out, nil
	}
	if credits["has_credits"] == true && credits["unlimited"] != true {
		out["credits"] = c.codexBatchCredits(ctx, s, origin, id, h, credits, now)
	}
	return out, nil
}

// codexBatchCredits adds per-batch expiry details. They are optional and may
// fail independently of the quota read; base credits are the floor.
func (c *Client) codexBatchCredits(ctx context.Context, s Session, origin, id string, h map[string]string, credits Data, now time.Time) Data {
	sub, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	b, err := c.request(sub, "GET", origin+"/backend-api/accounts/"+id+"/remaining_balance", h, nil, 256<<10)
	var pe *Error
	if errors.As(err, &pe) && pe.Auth {
		return credits // 401/403: fail closed, never mask it with cached batches
	}
	base := credits
	var balance Data
	if err == nil && json.Unmarshal(b, &balance) == nil && balance != nil {
		if enriched := obj(codexCredits(credits, balance, now)); enriched != nil {
			base = enriched
		}
		details, ok := balance["expiring_balance_details"].([]any)
		if ok && len(details) == 0 {
			c.clearCodexBatchesCache(s, id, now) // authoritative live empty
			return base
		}
		if ok && len(arr(base["batches"])) > 0 && codexDetailsUsable(details, base, now) {
			obs := now.UTC().Format(time.RFC3339Nano)
			base["batches_source"] = "live"
			base["batches_observed_at"] = obs
			c.storeCodexBatches(s, id, obs, base)
			return base
		}
		// Missing, non-array, unparseable or partially malformed details: never
		// let them replace the last complete inventory.
	}
	// Local only, so it still runs after the request context expired.
	if cached := c.cachedCodexCredits(credits, s.CacheDir, id, now); cached != nil {
		return cached
	}
	return base
}

// codexDetailsUsable reports whether parsed batches are a complete live
// inventory: at most 128 rows (all retained by codexBatches), every raw row
// is an object with a parseable non-negative remaining amount, every row with
// a positive remaining amount has a parseable expiry, and the active batches
// cover the balance.
func codexDetailsUsable(details []any, base Data, now time.Time) bool {
	if len(details) > 128 {
		return false
	}
	for _, v := range details {
		item := obj(v)
		if item == nil {
			return false
		}
		rem, ok := number(firstKey(item, "amount_remaining", "remaining"))
		if !ok || !validBalance(rem) {
			return false
		}
		if rem > 0 {
			raw := strings.TrimSpace(str(firstKey(item, "expiry_date", "expires_at")))
			if _, e := time.Parse(time.RFC3339Nano, raw); e != nil {
				return false
			}
		}
	}
	activeSum := 0.0
	for _, v := range arr(base["batches"]) {
		row := obj(v)
		exp, e := time.Parse(time.RFC3339Nano, str(row["expires_at"]))
		if rem := num(row["remaining"]); e == nil && exp.After(now) && rem > 0 {
			activeSum += rem
		}
	}
	liveBal, ok := number(base["balance"])
	return !ok || !validBalance(liveBal) || activeSum+0.01 >= liveBal
}

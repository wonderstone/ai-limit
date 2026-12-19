package providers

import (
	"context"
	"encoding/json"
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

// CodexWindow returns the remaining percentage and reset for the Balance
// group. Legacy primary data alone does not prove a five-hour window.
func CodexWindow(d Data, window string) (remaining, reset any) {
	if window != "weekly" && window != "5h" {
		return nil, nil
	}
	var bucket Data
	for _, v := range arr(d["groups"]) {
		g := obj(v)
		if g["default_group"] != true && !strings.EqualFold(strings.TrimSpace(str(g["display_name"])), "balance") {
			continue
		}
		for _, b := range arr(g["buckets"]) {
			if obj(b)["window"] == window {
				bucket = obj(b)
				break
			}
		}
		if bucket != nil {
			break
		}
	}
	if bucket == nil {
		for _, v := range arr(d["buckets"]) {
			b := obj(v)
			if b["window"] == window && strings.EqualFold(strings.TrimSpace(str(b["group_display_name"])), "balance") {
				bucket = b
				break
			}
		}
	}
	remaining = bucket["remaining_percent"]
	if remaining == nil {
		if n, ok := number(bucket["used_percent"]); ok {
			remaining = 100 - n
		}
	}
	if remaining == nil {
		remaining = obj(d["summary"])[window+"_remaining_percent"]
	}
	if window == "weekly" {
		legacy := obj(d["secondary"])
		if remaining == nil {
			if n, ok := number(legacy["used_percent"]); ok {
				remaining = 100 - n
			}
		}
		if bucket == nil {
			bucket = legacy
		}
	}
	reset = bucket["resets_at"]
	if reset == nil || reset == "" || reset == float64(0) {
		reset = bucket["reset_time"]
	}
	return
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
	if !codexAccount.MatchString(id) {
		id = strings.TrimSpace(str(d["account_id"]))
	}
	if credits["has_credits"] == true && credits["unlimited"] != true && codexAccount.MatchString(id) {
		// Optional per-batch details may fail independently of the quota read.
		sub, stop := context.WithTimeout(ctx, 8*time.Second)
		defer stop()
		b, err := c.request(sub, "GET", origin+"/backend-api/accounts/"+id+"/remaining_balance", h, nil, 256<<10)
		var balance Data
		if err == nil && json.Unmarshal(b, &balance) == nil && balance != nil {
			out["credits"] = codexCredits(credits, balance, now)
		}
	}
	return out, nil
}

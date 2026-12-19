package credits

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (c *Client) bearer(ctx context.Context, endpoint, key string) (Data, int, string) {
	return c.json(ctx, request{method: "GET", endpoint: endpoint, headers: map[string]string{"Authorization": "Bearer " + key}})
}

func failed(r Data, status int) {
	r["status"] = "error"
	r["message"] = "Balance API unavailable"
	if status >= 300 {
		r["message"] = fmt.Sprintf("Balance API request failed (%d)", status)
	} else if status > 0 {
		r["message"] = "Balance API parse failed"
	}
}

func (c *Client) simpleBalance(ctx context.Context, r Data, id, key, team string) {
	endpoint := "https://api.deepseek.com/v1/user/balance"
	switch id {
	case "moonshot":
		endpoint = "https://api.moonshot.ai/v1/users/me/balance"
	case "xai":
		if team == "." || team == ".." {
			failed(r, 0)
			return
		}
		endpoint = "https://management-api.x.ai/v1/billing/teams/" + url.PathEscape(team) + "/prepaid/balance"
	}
	d, status, code := c.bearer(ctx, endpoint, key)
	if code != "" {
		failed(r, status)
		return
	}
	switch id {
	case "moonshot":
		x := obj(d["data"])
		if x == nil {
			failed(r, status)
			return
		}
		r["amount"] = number(x["available_balance"])
		r["breakdown"] = Data{"voucher_balance": number(x["voucher_balance"]), "cash_balance": number(x["cash_balance"])}
	case "xai":
		var cents any
		if n, e := strconv.ParseInt(fmt.Sprint(obj(d["total"])["val"]), 10, 64); e == nil {
			cents = n
			r["amount"] = math.Abs(float64(n)) / 100
		}
		r["breakdown"] = Data{"team_id": team, "raw_total_cents": cents, "changes_count": len(list(d["changes"]))}
	case "deepseek":
		var best Data
		rows := []Data{}
		for _, item := range list(d["balance_infos"]) {
			x := obj(item)
			if x == nil {
				continue
			}
			row := Data{
				"currency":          strings.ToUpper(str(x["currency"])),
				"total_balance":     num(x["total_balance"]),
				"granted_balance":   num(x["granted_balance"]),
				"topped_up_balance": num(x["topped_up_balance"]),
			}
			rows = append(rows, row)
			if best == nil || num(row["total_balance"]) > num(best["total_balance"]) {
				best = row
			}
		}
		if best == nil {
			failed(r, status)
			return
		}
		currency := str(best["currency"])
		if currency == "" {
			currency = "USD"
		}
		r["currency"] = currency
		r["threshold"] = map[string]any{"USD": 5.0, "CNY": 20.0}[currency]
		r["amount"] = best["total_balance"]
		r["breakdown"] = Data{"currencies": rows, "granted_balance": best["granted_balance"], "topped_up_balance": best["topped_up_balance"]}
	}
}

func routerData(d Data) Data {
	if x := obj(d["data"]); x != nil {
		return x
	}
	return d
}

func (c *Client) routerBalance(ctx context.Context, r Data, key string, management bool) {
	d, status, code := c.bearer(ctx, "https://openrouter.ai/api/v1/key", key)
	if code != "" {
		failed(r, status)
		return
	}
	x := routerData(d)
	limit, remaining, usage := number(x["limit"]), number(x["limit_remaining"]), number(x["usage"])
	b := Data{
		"usage":               usage,
		"limit":               limit,
		"limit_remaining":     remaining,
		"total_credits":       nil,
		"total_usage":         nil,
		"credits_remaining":   nil,
		"amount_source":       nil,
		"credits_fetch_error": nil,
	}
	r["breakdown"] = b
	switch {
	case remaining != nil:
		r["amount"] = remaining
		b["amount_source"] = "key.limit_remaining"
	case limit != nil && usage != nil:
		r["amount"] = max(0, num(limit)-num(usage))
		b["amount_source"] = "key.limit_minus_usage"
	case management:
		d, _, code = c.bearer(ctx, "https://openrouter.ai/api/v1/credits", key)
		if code != "" {
			b["credits_fetch_error"] = code
			break
		}
		x = routerData(d)
		b["total_credits"] = number(x["total_credits"])
		b["total_usage"] = number(x["total_usage"])
		if b["total_credits"] != nil && b["total_usage"] != nil {
			r["amount"] = max(0, num(b["total_credits"])-num(b["total_usage"]))
			b["credits_remaining"] = r["amount"]
			b["amount_source"] = "credits.total_credits_minus_total_usage"
			r["message"] = "OpenRouter key status did not report remaining credit; using account-level credits from management API"
		}
	}
	if r["amount"] == nil {
		msg := "OpenRouter key status available, but remaining credit was not reported"
		if !management {
			msg += "; add OPENROUTER_MANAGEMENT_API_KEY to query account credits"
		} else if b["credits_fetch_error"] != nil {
			msg += "; account credits lookup failed"
		}
		r["message"] = msg
	}
}

func cycleStart(env map[string]string, now time.Time) time.Time {
	for _, k := range []string{"OPENAI_PREPAID_CYCLE_START", "OPENAI_BUDGET_CYCLE_START"} {
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", time.DateTime, time.DateOnly} {
			if t, e := time.Parse(layout, strings.TrimSpace(env[k])); e == nil {
				return t.UTC()
			}
		}
	}
	utc := now.UTC()
	return time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (c *Client) costs(ctx context.Context, key string, start time.Time) (float64, int, bool) {
	p := url.Values{"start_time": {strconv.FormatInt(start.Unix(), 10)}, "bucket_width": {"1d"}, "limit": {"90"}}
	total := 0.0
	for page := 1; page <= 24; page++ {
		d, _, code := c.bearer(ctx, "https://api.openai.com/v1/organization/costs?"+p.Encode(), key)
		if code != "" || list(d["data"]) == nil {
			return 0, 0, false
		}
		for _, bucket := range list(d["data"]) {
			for _, v := range list(obj(bucket)["results"]) {
				amount := obj(v)["amount"]
				if a := obj(amount); a != nil {
					amount = a["value"]
				}
				total += num(amount)
			}
		}
		next := strings.TrimSpace(str(d["next_page"]))
		if d["has_more"] != true || next == "" {
			return total, page, true
		}
		p.Set("page", next)
	}
	return total, 24, true
}

func (c *Client) openAIBalance(ctx context.Context, r Data, env map[string]string, name, key string) {
	d, status, code := c.bearer(ctx, "https://api.openai.com/dashboard/billing/credit_grants", key)
	if code != "" && status != 403 && status != 404 {
		failed(r, status)
		return
	}
	available, granted, used := number(d["total_available"]), number(d["total_granted"]), number(d["total_used"])
	b := Data{
		"billing_key_env":       name,
		"total_available":       available,
		"total_granted":         granted,
		"total_used":            used,
		"amount_source":         nil,
		"financial_metric_type": "balance",
	}
	r["breakdown"] = b
	if available != nil {
		r["amount"] = available
		b["amount_source"] = "credit_grants.total_available"
		return
	}
	if granted != nil && used != nil {
		r["amount"] = max(0, num(granted)-num(used))
		b["amount_source"] = "credit_grants.total_granted_minus_total_used"
		return
	}
	start := cycleStart(env, c.now())
	if total, pages, ok := c.costs(ctx, key, start); ok {
		r["threshold"] = nil
		r["message"] = "OpenAI cost since cycle start"
		r["breakdown"] = Data{
			"financial_metric_type":  "cost",
			"display_amount":         total,
			"display_currency":       "USD",
			"cost_since_cycle_start": total,
			"cycle_start":            start.Format(time.DateOnly),
			"cost_source":            "organization.costs",
			"cost_pages_fetched":     pages,
			"billing_key_env":        name,
		}
	} else if status == 403 || status == 404 {
		r["message"] = "OpenAI billing credit endpoint unavailable for this account; check the Usage/Billing dashboard"
		r["breakdown"] = Data{"status_code": status, "billing_key_env": name}
	} else {
		r["message"] = "OpenAI billing endpoint responded, but remaining credit was not reported"
	}
}

package providers

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strings"
)

const CloudflareDashAPI = "https://dash.cloudflare.com/api/v4"
const CloudflareSource = "dash.cloudflare.com ai-gateway/billing/credit-balance"

var cloudflareAccountID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (c *Client) cloudflareGet(ctx context.Context, path, cookie string) (any, error) {
	d, err := c.json(ctx, "GET", CloudflareDashAPI+path, map[string]string{
		"Cookie": cookie, "Accept": "application/json", "User-Agent": ChatGPTUA,
		"Referer": "https://dash.cloudflare.com/", "X-Cross-Site-Security": "dash",
	}, nil)
	var e *Error
	if errors.As(err, &e) && e.Status == 400 {
		// An expired dash session can return HTTP 400 with code 9300.
		return nil, &Error{Code: "cloudflare_session_expired", Auth: true, Status: 400}
	}
	if err != nil {
		return nil, err
	}
	if d["success"] != true {
		return nil, fail("cloudflare_api_failed", false)
	}
	return d["result"], nil
}

func cloudflareUSD(v any) any {
	_, text := v.(string)
	f, ok := number(v)
	if !ok || text {
		return nil
	}
	return decimalRound(f/100, 2)
}

func cloudflareAccount(account, balance, spending Data) Data {
	top := obj(balance["topup_config"])
	enabled := spending["enabled"] == true
	var limit Data
	if enabled {
		limit = obj(spending["config"])
	}
	return Data{
		"account_id": account["id"], "account_name": account["name"],
		"balance_usd":              cloudflareUSD(balance["balance"]),
		"auto_topup_threshold_usd": cloudflareUSD(top["threshold"]),
		"auto_topup_amount_usd":    cloudflareUSD(top["amount"]),
		"spending_limit_enabled":   enabled, "spending_limit_amount": limit["amount"], "spending_limit_period": limit["duration"],
	}
}

func (c *Client) Cloudflare(ctx context.Context, s Session) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	if cookieValue(s.Cookie, "vses2") == "" {
		return nil, fail("cloudflare_session_unavailable", true)
	}
	var accounts []any
	if id := strings.TrimSpace(s.AccountID); id != "" {
		if !cloudflareAccountID.MatchString(id) {
			return nil, fail("cloudflare_invalid_account_id", false)
		}
		accounts = []any{Data{"id": id}}
	} else {
		list, err := c.cloudflareGet(ctx, "/accounts?per_page=50", s.Cookie)
		if err != nil {
			return nil, err
		}
		accounts = arr(list)
	}
	results := []Data{}
	var total any
	var lastAuth error
	for _, item := range accounts {
		account := obj(item)
		id := str(account["id"])
		if !cloudflareAccountID.MatchString(id) {
			continue
		}
		base := "/accounts/" + id + "/ai-gateway/billing"
		balance, err := c.cloudflareGet(ctx, base+"/credit-balance", s.Cookie)
		var e *Error
		if errors.As(err, &e) && e.Auth {
			// Some memberships lack billing rights. Keep checking other accounts.
			lastAuth = err
			continue
		}
		if err != nil {
			return nil, err
		}
		spending, _ := c.cloudflareGet(ctx, base+"/spending-limit", s.Cookie)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result := cloudflareAccount(account, obj(balance), obj(spending))
		results = append(results, result)
		if usd, ok := number(result["balance_usd"]); ok {
			total = num(total) + usd
		}
	}
	if len(results) == 0 {
		if lastAuth != nil {
			return nil, lastAuth
		}
		return nil, fail("cloudflare_no_billing_account", true)
	}
	if total != nil {
		if math.IsInf(total.(float64), 0) {
			return nil, fail("cloudflare_invalid_balance", false)
		}
		total = decimalRound(num(total), 2)
	}
	return Data{
		"source": CloudflareSource, "browser_profile": s.Profile,
		"currency": "USD", "total_usd": total, "available": num(total) > 0, "accounts": results,
	}, nil
}

// CloudflareProfiles tries the next explicitly supplied session only for
// expired sign-ins or accounts without permission to read billing.
func (c *Client) CloudflareProfiles(ctx context.Context, sessions []Session) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	var last error
	for _, s := range sessions {
		result, err := c.Cloudflare(ctx, s)
		var e *Error
		if !errors.As(err, &e) || !e.Auth {
			return result, err
		}
		last = err
	}
	if last == nil {
		last = fail("cloudflare_session_unavailable", true)
	}
	return nil, last
}

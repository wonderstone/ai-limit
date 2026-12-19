package providers

import (
	"context"
	"math"
	"strconv"
	"strings"
)

const (
	VeniceBalanceURL    = "https://api.venice.ai/api/v1/billing/balance"
	VeniceRateLimitsURL = "https://api.venice.ai/api/v1/api_keys/rate_limits"
)

// nullableAmount distinguishes missing, boolean and non-finite amounts from zero.
func nullableAmount(v any) any {
	if f, ok := number(v); ok {
		return f
	}
	return nil
}

// Decimal formatting matches Python's round(x, digits) for binary floats,
// including ties where first multiplying x by a power of ten loses precision.
func decimalRound(f float64, digits int) float64 {
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', digits, 64), 64)
	return rounded
}

func normalizeVenice(data Data, billing bool) (Data, error) {
	endpoint := "billing/balance"
	keys := [4]string{"usd", "bundledCredits", "earnedCredits", "diem"}
	consume, currency := data["canConsume"], data["consumptionCurrency"]
	allocation := nullableAmount(data["diemEpochAllocation"])
	var tier any
	if !billing {
		endpoint = "api_keys/rate_limits"
		if nested := obj(data["data"]); nested != nil {
			data = nested
		}
		keys = [4]string{"USD", "BUNDLED_CREDITS", "", "DIEM"}
		consume, currency, allocation = data["accessPermitted"], nil, nil
		tier = obj(data["apiTier"])["id"]
	}
	balances := obj(data["balances"])
	usd, bundled, diem := nullableAmount(balances[keys[0]]), nullableAmount(balances[keys[1]]), nullableAmount(balances[keys[3]])
	var earned, total, percent any
	if billing {
		earned = nullableAmount(balances[keys[2]])
	}
	if usd != nil || bundled != nil || earned != nil {
		sum := num(usd) + num(bundled) + num(earned)
		if math.IsInf(sum, 0) {
			return nil, fail("venice_invalid_balance", false)
		}
		total = decimalRound(sum, 4)
	} else if diem == nil {
		return nil, fail("venice_missing_balances", false)
	}
	if diem != nil && num(allocation) != 0 {
		percent = int(math.RoundToEven(max(0, min(100, num(diem)/num(allocation)*100))))
	}
	available, ok := consume.(bool)
	if !ok {
		available = num(total) > 0 || num(diem) > 0
	}
	return Data{
		"source": "api.venice.ai " + endpoint, "currency": "USD", "available": available,
		"can_consume": consume, "consumption_currency": currency, "api_tier": tier,
		"usd": usd, "bundled_credits": bundled, "earned_credits": earned, "total_usd": total,
		"diem": diem, "diem_epoch_allocation": allocation, "diem_remaining_percent": percent,
	}, nil
}

// Venice falls back even after HTTP 401. Inference-only keys often work
// exclusively with the legacy rate-limits endpoint.
func (c *Client) Venice(ctx context.Context, s Session) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	key := strings.TrimSpace(s.Token)
	if key == "" {
		return nil, fail("venice_missing_api_key", true)
	}
	headers := apiHeaders("Bearer " + key)
	if data, err := c.json(ctx, "GET", VeniceBalanceURL, headers, nil); err == nil {
		if result, err := normalizeVenice(data, true); err == nil {
			return result, nil
		}
	}
	data, err := c.json(ctx, "GET", VeniceRateLimitsURL, headers, nil)
	if err != nil {
		return nil, err
	}
	return normalizeVenice(data, false)
}

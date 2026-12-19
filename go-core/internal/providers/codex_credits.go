package providers

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

func firstKey(d Data, keys ...string) any {
	for _, key := range keys {
		if v, ok := d[key]; ok {
			return v
		}
	}
	return nil
}

func optionalBool(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case bool:
		return x
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "false", "0", "no":
			return false
		case "true", "1", "yes":
			return true
		}
		return x != ""
	case Data:
		return len(x) > 0
	case []any:
		return len(x) > 0
	}
	return num(v) != 0
}

func resetInventory(sources ...Data) any {
	for _, d := range sources {
		for _, key := range []string{"rate_limit_reset_credits", "rateLimitResetCredits"} {
			summary := obj(d[key])
			if len(summary) == 0 {
				continue
			}
			raw := firstKey(summary, "availableCount", "available_count")
			if s, ok := raw.(string); ok {
				n, e := strconv.Atoi(strings.TrimSpace(s))
				if e != nil {
					return nil
				}
				return Data{"available_count": max(0, n)}
			}
			if n, ok := number(raw); ok {
				return Data{"available_count": max(0, int(n))}
			}
			return nil
		}
	}
	return nil
}

type creditBatch struct {
	expiry time.Time
	row    Data
}

func codexBatches(entries []any) []creditBatch {
	var batches []creditBatch
	for _, v := range entries[:min(len(entries), 128)] {
		item := obj(v)
		rem, ok := number(firstKey(item, "amount_remaining", "remaining"))
		if !ok || rem < 0 {
			continue
		}
		raw := strings.TrimSpace(str(firstKey(item, "expiry_date", "expires_at")))
		t, e := time.Parse(time.RFC3339Nano, raw)
		if e != nil {
			continue
		}
		b := Data{"remaining": decimalRound(rem, 6), "expires_at": raw}
		if granted, ok := number(firstKey(item, "amount_granted", "granted")); ok && granted >= 0 {
			b["granted"] = decimalRound(granted, 6)
		}
		name := []rune(strings.Map(func(r rune) rune {
			if r < ' ' || r == 127 {
				return -1
			}
			return r
		}, strings.TrimSpace(str(item["grant_type"]))))
		if len(name) > 0 {
			b["grant_type"] = string(name[:min(len(name), 64)])
		}
		batches = append(batches, creditBatch{t, b})
	}
	slices.SortStableFunc(batches, func(a, b creditBatch) int { return a.expiry.Compare(b.expiry) })
	return batches
}

// Keep reset inventory separate. Expiries less than a second apart are
// one FIFO tranche, while overlap_count includes every active batch.
func codexCredits(d, balance Data, now time.Time) any {
	known := false
	for _, k := range []string{"hasCredits", "has_credits", "balance", "unlimited"} {
		if _, ok := d[k]; ok {
			known = true
			break
		}
	}
	if !known {
		return nil
	}
	out := Data{"has_credits": optionalBool(firstKey(d, "hasCredits", "has_credits")), "unlimited": optionalBool(d["unlimited"]), "balance": d["balance"]}
	details := arr(d["batches"])
	if balance != nil {
		if out["balance"] == nil {
			out["balance"] = balance["balance"]
		}
		details = arr(balance["expiring_balance_details"])
	}
	batches := codexBatches(details)
	if len(batches) == 0 {
		return out
	}
	rows := make([]any, 0, len(batches))
	var first creditBatch
	var rem, granted float64
	complete := true
	count := 0
	for _, b := range batches {
		rows = append(rows, b.row)
		if !b.expiry.After(now) || num(b.row["remaining"]) <= 0 {
			continue
		}
		if count == 0 {
			first = b
		}
		count++
		if b.expiry.Sub(first.expiry) >= time.Second {
			continue
		}
		rem += num(b.row["remaining"])
		granted += num(b.row["granted"])
		if b.row["granted"] == nil {
			complete = false
		}
	}
	out["batches"] = rows
	if count > 0 {
		hours := decimalRound(first.expiry.Sub(now).Hours(), 2)
		urgency := "normal"
		if hours <= 24 {
			urgency = "red"
		} else if hours <= 48 {
			urgency = "yellow"
		}
		next := Data{
			"expires_at":      first.row["expires_at"],
			"granted":         nil,
			"remaining":       decimalRound(rem, 2),
			"hours_to_expire": hours,
			"overlap_count":   count,
			"urgency":         urgency,
		}
		if complete {
			next["granted"] = decimalRound(granted, 2)
		}
		out["next_expiring_tranche"] = next
	}
	return out
}

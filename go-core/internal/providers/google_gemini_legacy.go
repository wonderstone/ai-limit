package providers

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
)

var geminiModelPattern = regexp.MustCompile(`(?i)gemini|flash|pro|thinking|lite|veo|imagen`)

// Legacy RPCs can provide a model inventory and quota hints, but lack plan
// evidence. The same entitlement guard applies to live and cached payloads.
func geminiLegacy(payloads []any, failures []string) Data {
	buckets, models := []any{}, []any{}
	primary := Data{}
	seenModels, seenBuckets := map[string]bool{}, map[string]bool{}
	var walk func(any, int)
	walk = func(value any, depth int) {
		if depth > 64 {
			return
		}
		switch x := value.(type) {
		case []any:
			if len(x) >= 16 {
				id, idOK := x[0].(string)
				label, labelOK := x[1].(string)
				display := cmp.Or(strings.TrimSpace(str(x[15])), strings.TrimSpace(str(x[10])), strings.TrimSpace(label))
				if idOK && labelOK && display != "" && !seenModels[id] && geminiModelPattern.MatchString(display+" "+label+" "+str(x[2])) {
					var description any
					if text, ok := x[2].(string); ok {
						description = text
					}
					models = append(models, Data{"model_id": id, "display_name": display, "label": label, "description": description})
					seenModels[id] = true
				}
			}
			for _, item := range x {
				walk(item, depth+1)
			}
		case Data:
			for _, field := range []string{"quotaInfo", "quota", "usage"} {
				q := obj(x[field])
				if len(q) == 0 {
					continue
				}
				reset := geminiField(q, "Cfa", "resetTime", "reset_time")
				raw := geminiField(q, "remainingPercent", "remaining_percent", "L7c")
				limit := geminiField(q, "limit", "Hna")
				key, _ := json.Marshal([]any{reset, raw, limit})
				if !seenBuckets[string(key)] {
					seenBuckets[string(key)] = true
					var pct any
					if n, ok := number(raw); ok {
						pct = int(math.RoundToEven(n))
					}
					b := Data{"display_name": cmp.Or(str(x["displayName"]), str(x["name"]), "Gemini App quota"),
						"remaining_percent": pct, "reset_time": reset, "raw_limit": limit}
					buckets = append(buckets, b)
					if pct != nil && (len(primary) == 0 || num(pct) < num(primary["remaining_percent"])) {
						primary = b
					}
				}
				break
			}
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k], depth+1)
			}
		}
	}
	walk(payloads, 0)
	var reason any
	if len(buckets) == 0 && len(models) == 0 {
		reason = "Gemini usage RPC returned no quota payload"
	}
	d := Data{"source": "gemini.google.com/usage", "final_url": geminiPage, "available": reason == nil, "unavailable_reason": reason,
		"summary": Data{"remaining_percent": primary["remaining_percent"], "reset_time": primary["reset_time"], "bucket_count": len(buckets), "model_count": len(models)},
		"primary": primary, "buckets": buckets, "models": models}
	if len(failures) > 0 && len(payloads) == 0 {
		d["rpc_errors"] = failures
	}
	return d
}

func geminiField(d Data, keys ...string) any {
	for i, key := range keys {
		v := d[key]
		if i == len(keys)-1 {
			return v
		}
		if v == nil || v == false || v == "" {
			continue
		}
		if n, ok := v.(json.Number); ok && num(n) == 0 {
			continue
		}
		return v
	}
	return nil
}

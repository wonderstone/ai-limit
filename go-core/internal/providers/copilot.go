package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"unicode"
)

const CopilotUserURL = "https://api.github.com/copilot_internal/user"
const CopilotSource = "api.github.com copilot_internal/user"

var copilotPlanLabels = map[string]string{
	"individual": "Pro", "individual_pro": "Pro", "individual_pro_plus": "Pro+", "individual_max": "Max",
	"free": "Free", "free_limited_copilot": "Free", "student": "Student", "business": "Business", "enterprise": "Enterprise",
}

var copilotSources = [...]string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "copilot-cli keychain", "gh auth token"}

func copilotTokenLike(t string) bool {
	return strings.HasPrefix(t, "gho_") || strings.HasPrefix(t, "ghu_") || strings.HasPrefix(t, "github_pat_")
}

// The CLI's authorized Keychain value may be a bare token or a JSON blob.
// Examine values in their original order, without treating field names as keys.
func copilotJSONToken(raw string) string {
	if len(raw) > 64<<10 || !json.Valid([]byte(raw)) {
		return ""
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var visit func() string
	visit = func() string {
		value, err := dec.Token()
		if err != nil {
			return ""
		}
		switch value {
		case json.Delim('{'), json.Delim('['):
			for dec.More() {
				if value == json.Delim('{') {
					_, _ = dec.Token()
				}
				if token := visit(); token != "" {
					return token
				}
			}
			_, _ = dec.Token()
		default:
			if token := strings.TrimSpace(str(value)); copilotTokenLike(token) {
				return token
			}
		}
		return ""
	}
	return visit()
}

// ResolveCopilotSession accepts authorized inputs from the engine in CLI
// precedence order. Never include the credential itself in token_source.
func ResolveCopilotSession(inputs map[string]string) (Session, error) {
	for _, source := range copilotSources {
		token := strings.TrimSpace(inputs[source])
		if source == "copilot-cli keychain" && !copilotTokenLike(token) {
			token = copilotJSONToken(token)
		}
		if copilotTokenLike(token) {
			return Session{Token: token, Source: source}, nil
		}
	}
	return Session{}, fail("copilot_missing_credentials", true)
}

func (c *Client) Copilot(ctx context.Context, s Session) (Data, error) {
	token := strings.TrimSpace(s.Token)
	if token == "" {
		return nil, fail("copilot_missing_credentials", true)
	}
	body, err := c.request(ctx, "GET", CopilotUserURL, apiHeaders("token "+token), nil, 2<<20)
	var e *Error
	inactive := errors.As(err, &e) && e.Status == 404
	if err != nil && !inactive {
		return nil, err
	}
	// GitHub returns 404 for authenticated users with no current entitlement.
	if inactive {
		body = []byte(`{"copilot_plan":"none"}`)
	}
	result, err := normalizeCopilot(body)
	if err != nil {
		return nil, err
	}
	if inactive {
		result["subscription_source"] = "copilot_internal/user HTTP 404"
	}
	result["token_source"] = "provided"
	for _, source := range copilotSources {
		if source == s.Source {
			result["token_source"] = source
			break
		}
	}
	return result, nil
}

func copilotInt(v any) any {
	f, ok := number(v)
	if !ok || f >= math.MaxInt64 || f < math.MinInt64 {
		return nil
	}
	return int(math.RoundToEven(f))
}

func copilotBucketLabel(id string, credits bool) string {
	if id == "premium_interactions" {
		if credits {
			return "AI Credits"
		}
		return "Premium requests"
	}
	words := strings.Split(strings.ToLower(id), "_")
	for i, part := range words {
		r := []rune(part)
		if len(r) > 0 {
			r[0] = unicode.ToUpper(r[0])
			words[i] = string(r)
		}
	}
	return strings.Join(words, " ")
}

func copilotBucket(id string, d Data, reset any, credits bool) Data {
	unlimited := d["unlimited"] == true
	var percent any
	if unlimited {
		percent = 100
	} else if f, ok := number(d["percent_remaining"]); ok {
		percent = int(math.RoundToEven(max(0, min(100, f))))
	}
	quota, remaining, used := copilotInt(d["entitlement"]), copilotInt(d["remaining"]), copilotInt(d["credits_used"])
	if remaining == nil {
		remaining = copilotInt(d["quota_remaining"])
	}
	if used == nil && quota != nil && remaining != nil {
		used = max(0, quota.(int)-remaining.(int))
	}
	count, _ := copilotInt(d["overage_count"]).(int)
	has, exists := d["has_quota"]
	return Data{
		"bucket_id": id, "display_name": copilotBucketLabel(id, credits), "window": "monthly",
		"unlimited": unlimited, "has_quota": !exists || has == true, "remaining_percent": percent,
		"entitlement": quota, "remaining": remaining, "used": used,
		"overage_permitted": d["overage_permitted"] == true, "overage_count": count,
		"reset_time": reset, "observed_at": d["timestamp_utc"],
	}
}

// Maintain the API's iteration order for tied quota buckets. A Go map alone
// would choose nondeterministically between free chat and completions.
func copilotBuckets(raw json.RawMessage, reset any, credits bool) []Data {
	out := []Data{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return out
	}
	for decoder.More() {
		name, _ := decoder.Token()
		var value any
		if decoder.Decode(&value) != nil {
			break
		}
		if d := obj(value); d != nil {
			out = append(out, copilotBucket(str(name), d, reset, credits))
		}
	}
	return out
}

func normalizeCopilot(body []byte) (Data, error) {
	var response struct {
		Plan      any             `json:"copilot_plan"`
		SKU       any             `json:"access_type_sku"`
		Login     any             `json:"login"`
		Credits   any             `json:"token_based_billing"`
		UTC       any             `json:"quota_reset_date_utc"`
		Reset     any             `json:"quota_reset_date"`
		Snapshots json.RawMessage `json:"quota_snapshots"`
	}
	if json.Unmarshal(body, &response) != nil || bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
		return nil, fail("copilot_invalid_response", false)
	}
	sku, plan, label, source, status := CopilotPlan(response.SKU, response.Plan)
	reset := response.UTC
	if str(reset) == "" {
		reset = response.Reset
	}
	credits := response.Credits == true
	unit := "premium requests"
	if credits {
		unit = "AI credits"
	}
	buckets := copilotBuckets(response.Snapshots, reset, credits)
	available := status == "active" || status == "free"
	var primary Data
	smallest := 101
	for _, b := range buckets {
		if status == "free" && b["has_quota"] != true {
			continue
		}
		if b["bucket_id"] == "premium_interactions" {
			primary = b
			break
		}
		if primary == nil {
			primary = b
		}
		if p, ok := b["remaining_percent"].(int); ok && b["unlimited"] != true && p < smallest {
			primary, smallest = b, p
		}
	}
	if primary == nil {
		if status == "active" {
			return nil, fail("copilot_missing_snapshots", false)
		}
		primary = Data{}
	}
	if !available {
		for _, b := range buckets {
			b["remaining_percent"] = nil
		}
		primary["remaining_percent"] = nil
	}
	summary := Data{"reset_time": reset, "bucket_count": len(buckets)}
	for _, key := range []string{"remaining_percent", "remaining", "used", "entitlement", "overage_permitted", "overage_count"} {
		summary[key] = primary[key]
	}
	return Data{
		"source": CopilotSource, "available": available,
		"subscription_status": status, "subscription_source": source, "access_type_sku": sku,
		"reported_plan": response.Plan, "login": response.Login, "plan": plan, "plan_label": label,
		"token_based_billing": credits, "unit": unit, "reset_time": reset,
		"primary": primary, "buckets": buckets, "summary": summary,
	}, nil
}

// CopilotPlan applies the same SKU precedence to API and menu bar readings.
func CopilotPlan(rawSKU, reported any) (sku, plan, label any, source, status string) {
	if value, ok := rawSKU.(string); ok {
		sku = strings.ToLower(strings.TrimSpace(value))
	}
	source = "copilot_plan"
	if rawSKU != nil && sku != "" {
		// Even a malformed supplied SKU must not restore a cancelled plan.
		source = "access_type_sku"
		plan = sku
	} else if p, ok := reported.(string); ok {
		plan = strings.ToLower(strings.TrimSpace(p))
	}
	status = "unknown"
	switch str(plan) {
	case "free", "free_limited_copilot":
		status, label = "free", "Free"
	case "none":
		status, label = "inactive", "None"
	default:
		if l, ok := copilotPlanLabels[str(plan)]; ok {
			status, label = "active", l
		}
	}
	return sku, plan, label, source, status
}

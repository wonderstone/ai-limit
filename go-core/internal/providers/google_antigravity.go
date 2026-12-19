package providers

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const agyService = "/exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary"

var agyGroups = []struct{ name, description string }{
	{"Gemini Models", "Models within this group: Gemini Flash, Gemini Pro"},
	{"Claude and GPT models", "Models within this group: Claude Opus, Claude Sonnet, GPT-OSS"},
}
var agyWindows = []struct{ name, window string }{{"Weekly Limit", "weekly"}, {"Five Hour Limit", "5h"}}

func agyBucketID(group, window string) string {
	return strings.ReplaceAll(strings.ToLower(group), " ", "-") + "-" + window
}

// AntigravityOrigin resolves a caller-specified, local Antigravity DevTools
// port to its HTTPS sidecar. Neither remote targets nor target paths are
// returned. Callers can set Session.BaseURL to the resulting origin.
func (c *Client) AntigravityOrigin(ctx context.Context, port uint16) (string, error) {
	if port == 0 {
		return "", fail("antigravity_port_invalid", false)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	endpoint := "http://127.0.0.1:" + strconv.Itoa(int(port)) + "/json/list"
	raw, err := c.request(ctx, "GET", endpoint, nil, nil, 1<<20)
	if err != nil {
		return "", err
	}
	var targets []struct{ URL, Title string }
	if json.Unmarshal(raw, &targets) != nil {
		return "", fail("antigravity_targets_invalid", false)
	}
	var fallback string
	for _, target := range targets {
		origin := agyOrigin(target.URL)
		if origin == "" {
			continue
		}
		if strings.Contains(target.URL, "/sidecars") || strings.EqualFold(target.Title, "Antigravity") {
			return origin, nil
		}
		if fallback == "" {
			fallback = origin
		}
	}
	if fallback == "" {
		return "", fail("antigravity_endpoint_unavailable", false)
	}
	return fallback, nil
}

func agyOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || u.User != nil {
		return ""
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
		return ""
	}
	return "https://127.0.0.1:" + u.Port()
}

// Antigravity accepts a caller-selected local sidecar origin and CSRF value.
// CLIPath opts into driving the local CLI if the sidecar is unavailable.
func (c *Client) Antigravity(ctx context.Context, s Session) (Data, error) {
	data, reasons := c.antigravitySources(ctx, s)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if data == nil {
		return nil, fail(strings.Join(reasons, "; "), false)
	}
	return data, nil
}

func (c *Client) antigravitySources(ctx context.Context, s Session) (Data, []string) {
	data, err := c.agySidecar(ctx, s)
	if err == nil {
		return data, nil
	}
	if ctx.Err() != nil {
		return nil, nil
	}
	reasons := []string{"antigravity app: " + err.Error()}
	if !s.Force {
		if cached, _ := c.readGoogleCache(s.CacheDir, agyCache, 300); agyComplete(cached) {
			return cached, nil
		}
	}
	timeout := 30 * time.Second
	if c.Timeout > 0 {
		timeout = min(timeout, c.Timeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data, err = runAgyCLI(ctx, s.CLIPath, c.now)
	if err != nil {
		return nil, append(reasons, "agy /usage: "+err.Error())
	}
	c.saveGoogleCache(s.CacheDir, agyCache, data)
	return data, nil
}

func (c *Client) agySidecar(ctx context.Context, s Session) (Data, error) {
	origin := agyOrigin(s.BaseURL)
	if origin == "" || s.CSRF == "" {
		return nil, fail("antigravity_endpoint_unavailable", false)
	}
	h := map[string]string{
		"Content-Type": "application/grpc-web+json", "Accept": "application/grpc-web+json",
		"x-grpc-web": "1", "x-codeium-csrf-token": s.CSRF, "x-user-agent": "CONNECT_ES_USER_AGENT",
		"Referer": origin + "/sidecars?settingsOpen=true&settingsScreen=Models", "User-Agent": UserAgent + " Antigravity",
	}
	payload := []byte(`{"forceRefresh":true}`)
	request := append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(payload))), payload...)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := c.request(ctx, "POST", origin+agyService, h, request, googleMaxBytes)
	if err != nil {
		return nil, err
	}
	for len(raw) >= 5 {
		typ, n := raw[0], binary.BigEndian.Uint32(raw[1:5])
		raw = raw[5:]
		if uint64(n) > uint64(len(raw)) {
			break
		}
		if typ == 0 {
			var data Data
			if json.Unmarshal(raw[:n], &data) != nil || data == nil {
				break
			}
			return normalizeAgy(data, "Antigravity app RetrieveUserQuotaSummary"), nil
		}
		raw = raw[n:]
	}
	return nil, fail("antigravity_grpc_invalid", false)
}

func normalizeAgy(data Data, source string) Data {
	if nested := obj(data["response"]); len(nested) > 0 {
		data = nested
	}
	groups, flat := []any{}, []any{}
	var primary any
	for _, v := range arr(data["groups"]) {
		g := obj(v)
		buckets := []any{}
		for _, row := range arr(g["buckets"]) {
			raw := obj(row)
			fraction, pct := googlePercent(raw["remainingFraction"])
			disabled, _ := raw["disabled"].(bool)
			b := Data{"bucket_id": raw["bucketId"], "display_name": raw["displayName"], "description": raw["description"],
				"window": raw["window"], "remaining_fraction": fraction, "remaining_percent": pct, "reset_time": raw["resetTime"], "disabled": disabled}
			buckets = append(buckets, b)
			item := maps.Clone(b)
			item["group_display_name"] = g["displayName"]
			flat = append(flat, item)
			if !disabled && (primary == nil || agyLess(item, obj(primary))) {
				primary = item
			}
		}
		groups = append(groups, Data{"display_name": g["displayName"], "description": g["description"], "buckets": buckets})
	}
	return Data{"source": source, "quota_groups": groups, "primary": primary, "buckets": flat,
		"summary": Data{"remaining_percent": obj(primary)["remaining_percent"], "reset_time": obj(primary)["reset_time"],
			"bucket_count": len(flat), "group_count": len(groups), "quota_state": "live", "description": data["description"]},
		"antigravity": agyLimit(source, flat)}
}

func agyLess(a, b Data) bool {
	rank := func(d Data) int {
		if n, ok := d["remaining_percent"].(int); ok {
			return n
		}
		return 101
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(str(a["group_display_name"]), str(b["group_display_name"])),
		cmp.Compare(str(a["display_name"]), str(b["display_name"]))) < 0
}

// A disabled window is never exhausted. The first reset, if any, determines
// the banner, independently of the display-name tie-break for primary.
func agyLimit(source string, buckets []any) any {
	var exhausted Data
	for _, v := range buckets {
		b := obj(v)
		n, ok := number(b["remaining_percent"])
		if !ok || n != 0 || b["disabled"] == true {
			continue
		}
		if exhausted == nil || (b["reset_time"] != nil && (exhausted["reset_time"] == nil || str(b["reset_time"]) < str(exhausted["reset_time"]))) {
			exhausted = b
		}
	}
	if exhausted == nil {
		return nil
	}
	parts := []string{}
	for _, k := range []string{"group_display_name", "display_name"} {
		if label := str(exhausted[k]); label != "" {
			parts = append(parts, label)
		}
	}
	var label any
	if len(parts) > 0 {
		label = strings.Join(parts, " / ")
	}
	return Data{
		"limited":     true,
		"source":      source,
		"model_label": label,
		"reset_in":    nil,
		"reset_time":  exhausted["reset_time"],
		"bucket_id":   exhausted["bucket_id"],
	}
}

func degradedGoogle(legacy Data, limit Data, reasons []string) Data {
	groups, flat := []any{}, []any{}
	for _, g := range agyGroups {
		buckets := []any{}
		for _, w := range agyWindows {
			b := Data{"bucket_id": agyBucketID(g.name, w.window), "display_name": w.name, "description": "Quota data unavailable", "window": w.window,
				"remaining_fraction": nil, "remaining_percent": nil, "reset_time": nil, "disabled": false, "quota_state": "unavailable"}
			buckets = append(buckets, b)
			item := maps.Clone(b)
			item["group_display_name"] = g.name
			flat = append(flat, item)
		}
		groups = append(groups, Data{"display_name": g.name, "description": g.description, "buckets": buckets})
	}
	summary := Data{"bucket_count": len(flat), "group_count": len(groups)}
	var banner any
	if limit != nil {
		banner = limit
		summary["remaining_percent"], summary["quota_state"] = 0, "limited"
		summary["reset_time"] = cmp.Or(str(limit["reset_time"]), str(obj(legacy["summary"])["reset_time"]))
	} else {
		banner = agyLimit(str(legacy["source"]), arr(legacy["buckets"]))
		summary["remaining_percent"], summary["reset_time"], summary["quota_state"] = nil, nil, "unavailable"
		summary["unavailable_reason"] = cmp.Or(strings.Join(reasons, "; "), "no live quota source responded")
	}
	return Data{"source": "antigravity quota groups unavailable", "degraded_reasons": reasons, "primary": flat[0], "buckets": flat, "quota_groups": groups,
		"legacy_google_buckets": legacy["buckets"], "legacy_google_source": legacy["source"], "summary": summary, "antigravity": banner}
}

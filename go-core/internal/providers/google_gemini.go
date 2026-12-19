package providers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	geminiOrigin = "https://gemini.google.com"
	geminiPage   = geminiOrigin + "/usage"
	geminiBatch  = geminiOrigin + "/_/BardChatUi/data/batchexecute"
	geminiAgent  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36"
)

func geminiTTL(key string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv("AI_LIMIT_GEMINI_APP_CACHE_" + key + "_SEC")); err == nil {
		return n
	}
	return fallback
}

// Gemini reads the web app's usage RPC. CacheDir must be scoped by account.
// Force bypasses fresh entries but still allows a labelled stale fallback.
func (c *Client) Gemini(ctx context.Context, s Session) (Data, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cached := func(stale bool) Data {
		ttl, label := geminiTTL("TTL", 120), "cached"
		if stale {
			ttl, label = geminiTTL("STALE", 1800), "stale cache"
		}
		d, age := c.readGoogleCache(s.CacheDir, geminiCache, ttl)
		if d == nil {
			return nil
		}
		source, _, _ := strings.Cut(cmp.Or(str(d["source"]), "gemini.google.com/usage"), " (cached")
		d["source"] = fmt.Sprintf("%s (%s %ds)", source, label, age)
		d["cached"], d["cache_age_seconds"], d["cache_stale"] = true, age, stale
		return guardGemini(d)
	}
	if !s.Force {
		if d := cached(false); d != nil {
			return d, nil
		}
	}
	live, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	data, err := c.liveGemini(live, s.Cookie)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if d := cached(true); d != nil {
			return d, nil
		}
		return nil, err
	}
	data = guardGemini(data)
	if data["subscription_source"] != nil || len(arr(data["buckets"])) > 0 {
		c.saveGoogleCache(s.CacheDir, geminiCache, data)
	}
	return data, nil
}

type geminiPageInfo struct {
	bl, fsid, at, cookie string
}

func (c *Client) geminiPageInfo(ctx context.Context, cookie string) (geminiPageInfo, error) {
	if cookieValue(cookie, "SID") == "" && cookieValue(cookie, "__Secure-1PSID") == "" && cookieValue(cookie, "__Secure-3PSID") == "" {
		return geminiPageInfo{}, fail("gemini_session_missing", true)
	}
	h := map[string]string{
		"Cookie":          cookie,
		"User-Agent":      geminiAgent,
		"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Accept-Language": "en-US,en;q=0.9",
	}
	raw, headers, err := c.requestHeaders(ctx, "GET", geminiPage, h, nil, googleMaxBytes)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Status >= 300 && e.Status < 400 {
			return geminiPageInfo{}, fail("gemini_session_redirected", true)
		}
		return geminiPageInfo{}, err
	}
	// Respect any same-origin cookie rotations from the page without reusing
	// the caller's jar on other origins or following login redirects.
	if len(headers.Values("Set-Cookie")) != 0 {
		jar, _ := cookiejar.New(nil)
		page, _ := url.Parse(geminiPage)
		req, _ := http.NewRequest("GET", geminiBatch, nil)
		req.Header.Set("Cookie", cookie)
		jar.SetCookies(page, req.Cookies())
		jar.SetCookies(page, (&http.Response{Header: headers}).Cookies())
		req.Header.Del("Cookie")
		for _, item := range jar.Cookies(req.URL) {
			req.AddCookie(item)
		}
		cookie = req.Header.Get("Cookie")
	}
	param := func(name string) string {
		m := regexp.MustCompile(`"` + name + `":"([^"]+)"`).FindSubmatch(raw)
		if m == nil {
			return ""
		}
		return string(m[1])
	}
	return geminiPageInfo{param("cfb2h"), param("FdrFJe"), param("SNlM0e"), cookie}, nil
}

func (p geminiPageInfo) valid() bool { return p.bl != "" && p.fsid != "" && p.at != "" }

func (c *Client) geminiRPC(ctx context.Context, p geminiPageInfo, rpc, arg string) ([]any, error) {
	q := url.Values{"rpcids": {rpc}, "source-path": {"/usage"}, "bl": {p.bl}, "f.sid": {p.fsid}, "hl": {"en-US"}, "_reqid": {strconv.FormatInt(c.now().UnixMilli()%1000000, 10)}, "rt": {"c"}}
	batch, _ := json.Marshal([]any{[]any{[]any{rpc, arg, nil, "generic"}}})
	form := url.Values{"f.req": {string(batch)}, "at": {p.at}}
	h := map[string]string{"Cookie": p.cookie, "User-Agent": geminiAgent, "Content-Type": "application/x-www-form-urlencoded;charset=UTF-8",
		"Accept": "*/*", "Accept-Language": "en-US,en;q=0.9", "Origin": geminiOrigin, "Referer": geminiPage, "X-Same-Domain": "1"}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := c.request(ctx, "POST", geminiBatch+"?"+q.Encode(), h, []byte(form.Encode()+"&"), googleMaxBytes)
	if err != nil {
		return nil, err
	}
	return parseGeminiBatch(raw), nil
}

func parseGeminiBatch(raw []byte) []any {
	var payloads []any
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '[' {
			continue
		}
		var chunk []any
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		if dec.Decode(&chunk) != nil || dec.Decode(new(any)) != io.EOF {
			continue
		}
		for _, item := range chunk {
			r := arr(item)
			if len(r) < 3 || r[0] != "wrb.fr" || r[2] == nil {
				continue
			}
			value := r[2]
			if text, ok := value.(string); ok {
				dec := json.NewDecoder(strings.NewReader(text))
				dec.UseNumber()
				var parsed any
				if dec.Decode(&parsed) == nil && dec.Decode(new(any)) == io.EOF {
					value = parsed
				}
			}
			payloads = append(payloads, value)
		}
	}
	return payloads
}

func (c *Client) liveGemini(ctx context.Context, cookie string) (Data, error) {
	page, err := c.geminiPageInfo(ctx, cookie)
	if err != nil {
		return nil, err
	}
	if page.valid() {
		payloads, err := c.geminiRPC(ctx, page, "jSf9Qc", "[]")
		if err != nil {
			return nil, err
		}
		if d, err := parseGeminiUsage(payloads); err == nil {
			return d, nil
		}
	}
	page, err = c.geminiPageInfo(ctx, cookie)
	if err != nil {
		return nil, err
	}
	if !page.valid() {
		return nil, fail("gemini_session_expired", true)
	}
	var payloads []any
	var failures []string
	for _, call := range []struct{ rpc, arg string }{
		{"otAQ7b", "[]"}, {"GPRiHf", "[]"}, {"maGuAc", "[1]"}, {"sJBwce", "[]"}, {"Te6DCf", `[["en-US"],[1]]`},
	} {
		items, err := c.geminiRPC(ctx, page, call.rpc, call.arg)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			failures = append(failures, call.rpc+": "+err.Error())
			continue
		}
		payloads = append(payloads, items...)
	}
	return geminiLegacy(payloads, failures), nil
}

func geminiEpoch(value any) any {
	for len(arr(value)) != 0 {
		value = arr(value)[0]
	}
	if _, ok := value.(string); ok {
		return nil
	}
	if n, ok := number(value); ok && n >= -62135596800 && n < 253402300800 {
		return time.Unix(int64(n), 0).UTC().Format(time.RFC3339)
	}
	return nil
}

// UseNumber preserves the distinction between an integer tier and a numeric
// string, bool or float. The overage preference is not entitlement evidence.
func parseGeminiUsage(payloads []any) (Data, error) {
	if len(payloads) == 0 || len(arr(payloads[0])) < 2 {
		return nil, fail("gemini_rpc_invalid", false)
	}
	response := arr(payloads[0])
	if arr(response[1]) == nil {
		return nil, fail("gemini_rpc_invalid", false)
	}
	var tier, plan any
	switch v := response[0].(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			tier = int(n)
		}
	case int:
		tier = v
	}
	status := "unknown"
	if n, ok := tier.(int); ok {
		if label := map[int]string{1: "Free", 2: "Pro", 3: "Ultra", 4: "Plus", 6: "Ultra"}[n]; label != "" {
			plan, status = label, "active"
			if n == 1 {
				status = "inactive"
			}
		}
	}
	buckets := []any{}
	primary := Data{}
	for _, v := range arr(response[1]) {
		b := arr(v)
		if len(b) < 4 {
			continue
		}
		if _, ok := b[2].(string); ok {
			continue
		}
		name, window := "当前用量", "current"
		switch num(b[2]) {
		case 1:
		case 2:
			name, window = "每周限额", "weekly"
		default:
			continue // Type 3 is a balance, not a window.
		}
		_, used := googlePercent(b[1])
		var remaining any
		if used != nil {
			remaining = 100 - used.(int)
		}
		bucket := Data{
			"display_name":      name,
			"window":            window,
			"used_percent":      used,
			"remaining_percent": remaining,
			"reset_time":        geminiEpoch(b[3]),
			"source":            "jSf9Qc",
		}
		buckets = append(buckets, bucket)
		if len(primary) == 0 || remaining != nil && (primary["remaining_percent"] == nil || num(remaining) < num(primary["remaining_percent"])) {
			primary = bucket
		}
	}
	if len(buckets) == 0 && status == "active" {
		return nil, fail("gemini_buckets_missing", false)
	}
	return Data{"source": "gemini.google.com/usage RPC jSf9Qc", "final_url": geminiPage, "available": true,
		"subscription_status": status, "plan": plan, "plan_tier_id": tier, "subscription_source": "jSf9Qc.plan_tier", "unavailable_reason": nil,
		"summary": Data{"remaining_percent": primary["remaining_percent"], "used_percent": primary["used_percent"], "reset_time": primary["reset_time"],
			"reset_text": nil, "bucket_count": len(buckets), "model_count": 0}, "primary": primary, "buckets": buckets, "models": []any{}}, nil
}

func guardGemini(data Data) Data {
	if data["subscription_status"] == "active" && data["available"] == true {
		return data
	}
	status := cmp.Or(str(data["subscription_status"]), "unknown")
	data["available"], data["subscription_status"] = false, status
	data["unavailable_reason"] = "Gemini subscription entitlement is not verified"
	if status == "inactive" {
		data["unavailable_reason"] = "Gemini account is on the free tier"
	}
	for _, key := range []string{"summary", "primary"} {
		if obj(data[key]) == nil {
			data[key] = Data{}
		}
		obj(data[key])["remaining_percent"] = nil
	}
	for _, b := range arr(data["buckets"]) {
		if d := obj(b); d != nil {
			d["remaining_percent"] = nil
		}
	}
	return data
}

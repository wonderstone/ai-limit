package providers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	RunningHubDefaultURL  = "https://www.runninghub.ai"
	runningHubPointsCache = "runninghub_points_cache.json"
)

func runningHubBase(s Session) (string, error) {
	base := cmp.Or(strings.TrimRight(strings.TrimSpace(s.BaseURL), "/"), RunningHubDefaultURL)
	switch base {
	case RunningHubDefaultURL, "https://www.runninghub.cn", "https://runninghub.ai", "https://runninghub.cn":
		return base, nil
	}
	u, err := url.Parse(base)
	if err != nil || u.User != nil || !loopback(u) || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fail("runninghub_invalid_origin", false)
	}
	return base, nil
}

func runningHubSuccess(code any) bool {
	if s, ok := code.(string); ok {
		return s == "0"
	}
	n, ok := number(code)
	return ok && n == 0
}

func normalizeRunningHub(payload Data) (Data, error) {
	if !runningHubSuccess(payload["code"]) {
		detail := payload["msg"]
		if detail == nil || detail == "" {
			detail = payload["errorMessages"]
		}
		b, _ := json.Marshal(detail)
		lower := strings.ToLower(string(b))
		if strings.Contains(lower, "key") || strings.Contains(lower, "auth") || strings.Contains(lower, "token") {
			return nil, fail("runninghub_invalid_key", true)
		}
		return nil, fail("runninghub_api_error", false)
	}
	d := obj(payload["data"])
	if d == nil {
		return nil, fail("runninghub_missing_account", false)
	}
	money, points := nullableAmount(d["remainMoney"]), nullableAmount(d["remainPoint"])
	if money == nil && points == nil {
		return nil, fail("runninghub_missing_balances", false)
	}
	var tasks any
	if f, ok := number(d["currentTaskCounts"]); ok && f < math.MaxInt64 && f >= math.MinInt64 {
		tasks = int(f)
	}
	return Data{
		"source": "runninghub accountStatus", "currency": strings.ToUpper(cmp.Or(str(d["currency"]), "USD")),
		"remain_money": money, "legacy_remain_coins": nullableAmount(d["remainCoins"]),
		"remain_points": points, "current_task_counts": tasks, "api_type": d["apiType"],
		"available": num(money) > 0 || num(points) > 0,
	}, nil
}

func (c *Client) RunningHub(ctx context.Context, s Session) (Data, error) {
	return c.RunningHubStatus(ctx, s, true)
}

// RunningHubStatus reads the wallet with Token. The separate short-lived
// SiteToken authorizes only the optional point expiry lookup.
func (c *Client) RunningHubStatus(ctx context.Context, s Session, withExpiry bool) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	base, err := runningHubBase(s)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(s.Token)
	if key == "" {
		return nil, fail("runninghub_missing_api_key", true)
	}
	body, _ := json.Marshal(Data{"apikey": key})
	payload, err := c.json(ctx, "POST", base+"/uc/openapi/accountStatus", map[string]string{
		"Content-Type": "application/json", "Accept": "application/json", "User-Agent": UserAgent,
	}, body)
	if err != nil {
		return nil, err
	}
	result, err := normalizeRunningHub(payload)
	if err != nil {
		return nil, err
	}
	result["base_url"] = base
	if withExpiry {
		expiry, err := c.runningHubOptionalExpiry(ctx, s)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && expiry != nil {
			if expiry["points_expiry_source"] == "cached" && !RunningHubBatchesMatch(expiry["point_batches"], result["remain_points"]) {
				result["points_expiry_source"] = "stale_mismatch"
			} else {
				maps.Copy(result, expiry)
			}
		}
	}
	return result, nil
}

const (
	runningHubExpiryBudget   = 2 * time.Second
	runningHubExpiryHeadroom = 500 * time.Millisecond
)

// runningHubOptionalExpiry bounds the optional site lookup so a slow or
// hanging pointRecords call can never discard an already-read wallet. When
// the bounded lookup fails while the parent is still alive, it falls back to
// the on-disk batch cache.
func (c *Client) runningHubOptionalExpiry(ctx context.Context, s Session) (Data, error) {
	budget := runningHubExpiryBudget
	if d, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(d)-runningHubExpiryHeadroom)
	}
	if budget > 0 {
		child, cancel := context.WithTimeout(ctx, budget)
		expiry, err := c.RunningHubPointsExpiry(child, s)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && expiry != nil {
			return expiry, nil
		}
	}
	cache, err := loadRunningHubCache(s.CacheDir)
	if err != nil || cache.Batches == nil {
		return nil, err
	}
	return runningHubSummary(cache.Batches, cache.Observed, "cached", c.now()), nil
}

// RunningHubBatchesMatch also validates batches supplied by the widget bridge.
func RunningHubBatchesMatch(batches, live any) bool {
	items := arr(batches)
	if len(items) == 0 {
		return false
	}
	total := 0.0
	for _, item := range items {
		value := obj(item)["remaining"]
		v, ok := number(value)
		_, text := value.(string)
		if !ok || text || v < 0 {
			return false
		}
		total += v
	}
	if math.IsInf(total, 0) {
		return false
	}
	if live == nil {
		return true
	}
	points, ok := number(live)
	_, text := live.(string)
	return ok && !text && math.Abs(total-points) <= max(10, math.Abs(points)*.05)
}

var runningHubLocation = time.FixedZone("UTC+8", 8*3600)

func runningHubTime(v any) any {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", str(v), runningHubLocation)
	if err != nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func runningHubBatches(records []any) []Data {
	batches := []Data{}
	for _, raw := range records {
		d := obj(raw)
		rem := num(d["remainedUnit"])
		if d["expired"] == true || rem <= 0 {
			continue
		}
		source := d["sourceTypeDesc"]
		if source == nil || source == "" {
			source = d["sourceType"]
		}
		batches = append(batches, Data{
			"source": source, "granted": num(d["amountUnit"]) / 1000, "remaining": rem / 1000,
			"granted_at": runningHubTime(d["gainTime"]), "expires_at": runningHubTime(d["expiredTime"]),
		})
	}
	sort.SliceStable(batches, func(i, j int) bool {
		return cmp.Or(str(batches[i]["expires_at"]), "9999") < cmp.Or(str(batches[j]["expires_at"]), "9999")
	})
	return batches
}

func (c *Client) runningHubRecords(ctx context.Context, base, token string) ([]any, error) {
	headers := apiHeaders("Bearer " + token)
	headers["Content-Type"] = "application/json"
	var records []any
	for page := 1; page <= 5; page++ {
		body, _ := json.Marshal(Data{"current": page, "size": 50})
		reply, err := c.json(ctx, "POST", base+"/uc/bill/v2/pointRecords", headers, body)
		if err != nil {
			return nil, err
		}
		if !runningHubSuccess(reply["code"]) {
			return nil, fail("runninghub_site_expired", true)
		}
		d := obj(reply["data"])
		items := arr(d["records"])
		records = append(records, items...)
		if len(items) == 0 || float64(page) >= num(d["pages"]) {
			break
		}
	}
	return records, nil
}

func runningHubSummary(batches []Data, observed, source string, now time.Time) Data {
	live := []Data{}
	var next, amount any
	for _, b := range batches {
		expiry := str(b["expires_at"])
		t, err := time.Parse(time.RFC3339, expiry)
		if err == nil && !t.After(now) {
			continue
		}
		live = append(live, b)
		if expiry == "" {
			continue
		}
		if next == nil {
			next = expiry
		}
		if expiry == next {
			amount = num(amount) + num(b["remaining"])
		}
	}
	if amount != nil {
		amount = decimalRound(num(amount), 3)
	}
	return Data{
		"point_batches": live, "points_next_expiry": next, "points_expiring_next": amount,
		"points_expiry_source": source, "points_expiry_observed_at": observed,
	}
}

type runningHubCache struct {
	Observed string `json:"observed_at"`
	Batches  []Data `json:"batches"`
}

func saveRunningHubCache(dir string, cache runningHubCache) {
	if dir == "" || os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".runninghub-points.*.tmp")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cache)
	if closeErr := f.Close(); err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), filepath.Join(dir, runningHubPointsCache))
	}
}

func loadRunningHubCache(dir string) (runningHubCache, error) {
	var cache runningHubCache
	if dir == "" {
		return cache, nil
	}
	f, err := os.Open(filepath.Join(dir, runningHubPointsCache))
	if errors.Is(err, os.ErrNotExist) {
		return cache, nil
	}
	if err != nil {
		return cache, fail("runninghub_cache_unreadable", false)
	}
	defer f.Close()
	b, err := readBounded(f, 5<<20)
	if err != nil || json.Unmarshal(b, &cache) != nil || cache.Batches == nil {
		return runningHubCache{}, fail("runninghub_invalid_cache", false)
	}
	return cache, nil
}

// RunningHubPointsExpiry opts into the Python-compatible atomic 0600 cache
// only when CacheDir is supplied and CacheReadOnly is false. Scope that
// directory to one account.
func (c *Client) RunningHubPointsExpiry(ctx context.Context, s Session) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	base, err := runningHubBase(s)
	if err != nil {
		return nil, err
	}
	if token := strings.TrimSpace(s.SiteToken); token != "" {
		records, err := c.runningHubRecords(ctx, base, token)
		if err == nil {
			now := c.now().UTC()
			cache := runningHubCache{Observed: now.Format(time.RFC3339Nano), Batches: runningHubBatches(records)}
			if !s.CacheReadOnly {
				saveRunningHubCache(s.CacheDir, cache)
			}
			return runningHubSummary(cache.Batches, cache.Observed, "browser live", now), nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cache, err := loadRunningHubCache(s.CacheDir)
	if err != nil || cache.Batches == nil {
		return nil, err
	}
	return runningHubSummary(cache.Batches, cache.Observed, "cached", c.now()), nil
}

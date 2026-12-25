package providers

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	runningHubCacheMaxAge = 35 * 24 * time.Hour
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
		expiry, err := c.runningHubOptionalExpiry(ctx, s, result["remain_points"])
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && expiry != nil {
			maps.Copy(result, expiry)
		}
	}
	return result, nil
}

const (
	runningHubExpiryBudget   = 4 * time.Second
	runningHubExpiryHeadroom = 500 * time.Millisecond
)

// runningHubOptionalExpiry bounds the optional site lookup so a slow or
// hanging pointRecords call can never discard an already-read wallet. When
// the bounded lookup fails while the parent is still alive, it falls back to
// the on-disk batch cache.
func (c *Client) runningHubOptionalExpiry(ctx context.Context, s Session, livePoints any) (Data, error) {
	budget := runningHubExpiryBudget
	if d, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(d)-runningHubExpiryHeadroom)
	}
	if budget > 0 {
		child, cancel := context.WithTimeout(ctx, budget)
		expiry, err := c.runningHubPointsExpiry(child, s, livePoints)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && expiry != nil {
			return expiry, nil
		}
	}
	cache, err := loadRunningHubCache(s.CacheDir, s.Token)
	if err != nil || cache.Batches == nil {
		return nil, err
	}
	return runningHubCachedSummary(cache, livePoints, c.now()), nil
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
		if d == nil {
			return nil, fail("runninghub_invalid_records", false)
		}
		items, ok := d["records"].([]any)
		if !ok {
			return nil, fail("runninghub_invalid_records", false)
		}
		records = append(records, items...)
		if len(items) == 0 || float64(page) >= num(d["pages"]) {
			break
		}
	}
	return records, nil
}

type runningHubBatchEntry struct {
	batch     Data
	remaining float64
	hasExpiry bool
	expiresAt time.Time
	canonical string
}

func canonicalRFC3339(raw string) (time.Time, string, bool) {
	if raw == "" {
		return time.Time{}, "", false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, "", false
	}
	utc := t.UTC()
	return utc, utc.Format(time.RFC3339Nano), true
}

func runningHubAccountHash(apiKey string) string {
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:8])
}

func sortRunningHubEntries(entries []runningHubBatchEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].hasExpiry != entries[j].hasExpiry {
			return entries[i].hasExpiry
		}
		if !entries[i].hasExpiry {
			return false
		}
		return entries[i].expiresAt.Before(entries[j].expiresAt)
	})
}

func runningHubActiveBatchesMatch(batches []Data, livePoints any) bool {
	if livePoints == nil {
		return true
	}
	points, ok := number(livePoints)
	_, text := livePoints.(string)
	if !ok || text || points < 0 {
		return false
	}
	if points == 0 {
		return len(batches) == 0
	}
	if len(batches) == 0 {
		return false
	}
	total := 0.0
	for _, b := range batches {
		v, ok := number(b["remaining"])
		if _, isStr := b["remaining"].(string); !ok || isStr || v < 0 {
			return false
		}
		total += v
	}
	return !math.IsInf(total, 0) && math.Abs(total-points) <= 1.0
}

func runningHubCachedSummary(cache runningHubCache, livePoints any, now time.Time) Data {
	summary := runningHubSummary(cache.Batches, cache.Observed, "cached", now)
	if livePoints == nil || RunningHubBatchesMatch(summary["point_batches"], livePoints) {
		return summary
	}
	if fifo := runningHubFIFOSummary(cache.Batches, cache.Observed, livePoints, now); fifo != nil {
		return fifo
	}
	return Data{"points_expiry_source": "stale_mismatch"}
}

func runningHubSummary(batches []Data, observed, source string, now time.Time) Data {
	entries := make([]runningHubBatchEntry, 0, len(batches))
	for _, b := range batches {
		expiry := str(b["expires_at"])
		if t, canonical, ok := canonicalRFC3339(expiry); ok {
			if !t.After(now) {
				continue
			}
			item := b
			if expiry != canonical {
				item = maps.Clone(b)
				item["expires_at"] = canonical
			}
			entries = append(entries, runningHubBatchEntry{
				batch:     item,
				hasExpiry: true,
				expiresAt: t,
				canonical: canonical,
			})
			continue
		}
		entries = append(entries, runningHubBatchEntry{batch: b})
	}
	sortRunningHubEntries(entries)
	live := make([]Data, 0, len(entries))
	var next, amount any
	var nextTime time.Time
	for _, e := range entries {
		live = append(live, e.batch)
		if !e.hasExpiry {
			continue
		}
		if next == nil {
			next = e.canonical
			nextTime = e.expiresAt
		}
		if e.expiresAt.Equal(nextTime) {
			amount = num(amount) + num(e.batch["remaining"])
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

func runningHubDataSlice(v any) []Data {
	switch items := v.(type) {
	case []Data:
		return items
	case []any:
		out := make([]Data, 0, len(items))
		for _, item := range items {
			d := obj(item)
			if d == nil {
				return nil
			}
			out = append(out, d)
		}
		return out
	default:
		return nil
	}
}

// runningHubFIFOSummary derives spend-only earliest-expiry-first (FIFO) batch
// balances when the site token has expired and live points dropped below the
// cached total. Every validation check fails closed (nil) so top-ups, stale
// caches, expired boundaries, malformed data, or undated-only balances still
// report stale_mismatch.
func runningHubFIFOSummary(batches []Data, observed string, live any, now time.Time) Data {
	if observed == "" {
		return nil
	}
	obs, err := time.Parse(time.RFC3339Nano, observed)
	if err != nil || obs.IsZero() || obs.After(now.Add(5*time.Second)) || now.Sub(obs) > runningHubCacheMaxAge {
		return nil
	}
	livePoints, ok := number(live)
	if _, text := live.(string); !ok || text || livePoints <= 0 {
		return nil
	}
	active := make([]runningHubBatchEntry, 0, len(batches))
	activeSum := 0.0
	for _, b := range batches {
		if b == nil {
			return nil
		}
		remVal := b["remaining"]
		rem, ok := number(remVal)
		if _, text := remVal.(string); !ok || text || rem < 0 {
			return nil
		}
		entry := runningHubBatchEntry{batch: b, remaining: rem}
		if rawExpiry, exists := b["expires_at"]; exists && rawExpiry != nil {
			s, isStr := rawExpiry.(string)
			if !isStr {
				return nil
			}
			if s != "" {
				t, canonical, ok := canonicalRFC3339(s)
				if !ok || !t.After(now) {
					return nil
				}
				entry.hasExpiry = true
				entry.expiresAt = t
				entry.canonical = canonical
			}
		}
		active = append(active, entry)
		activeSum += rem
	}
	if math.IsInf(activeSum, 0) || activeSum <= 0 || livePoints >= activeSum {
		return nil
	}
	sortRunningHubEntries(active)
	spent := activeSum - livePoints
	deducted := make([]Data, 0, len(active))
	for _, entry := range active {
		rem := entry.remaining
		if spent > 0 {
			take := min(rem, spent)
			rem = decimalRound(rem-take, 3)
			spent -= take
		} else {
			rem = decimalRound(rem, 3)
		}
		if rem > 0 {
			cloned := maps.Clone(entry.batch)
			cloned["remaining"] = rem
			if entry.hasExpiry {
				cloned["expires_at"] = entry.canonical
			}
			deducted = append(deducted, cloned)
		}
	}
	summary := runningHubSummary(deducted, observed, "cached_fifo", now)
	if summary["points_next_expiry"] == nil || num(summary["points_expiring_next"]) <= 0 {
		return nil
	}
	return summary
}

type runningHubCache struct {
	Observed    string `json:"observed_at"`
	AccountHash string `json:"account_hash,omitempty"`
	Batches     []Data `json:"batches"`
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

func loadRunningHubCache(dir, apiKey string) (runningHubCache, error) {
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
	if accountHash := runningHubAccountHash(apiKey); cache.AccountHash != "" && accountHash != "" && cache.AccountHash != accountHash {
		return runningHubCache{}, nil
	}
	return cache, nil
}

func runningHubSiteTokens(s Session) []string {
	tokens := make([]string, 0, 1+len(s.SiteTokens))
	seen := make(map[string]struct{}, 1+len(s.SiteTokens))
	add := func(raw string) {
		token := strings.TrimSpace(raw)
		if token == "" {
			return
		}
		if _, ok := seen[token]; ok {
			return
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	add(s.SiteToken)
	for _, raw := range s.SiteTokens {
		add(raw)
	}
	return tokens
}

// RunningHubPointsExpiry opts into the Python-compatible atomic 0600 cache
// only when CacheDir is supplied and CacheReadOnly is false. Scope that
// directory to one account.
func (c *Client) RunningHubPointsExpiry(ctx context.Context, s Session) (Data, error) {
	return c.runningHubPointsExpiry(ctx, s, nil)
}

func (c *Client) runningHubPointsExpiry(ctx context.Context, s Session, livePoints any) (Data, error) {
	ctx, cancel := c.deadline(ctx)
	defer cancel()
	base, err := runningHubBase(s)
	if err != nil {
		return nil, err
	}
	for _, token := range runningHubSiteTokens(s) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		records, err := c.runningHubRecords(ctx, base, token)
		if err != nil {
			continue
		}
		now := c.now().UTC()
		observed := now.Format(time.RFC3339Nano)
		summary := runningHubSummary(runningHubBatches(records), observed, "browser live", now)
		active := runningHubDataSlice(summary["point_batches"])
		if !runningHubActiveBatchesMatch(active, livePoints) {
			continue
		}
		if !s.CacheReadOnly {
			saveRunningHubCache(s.CacheDir, runningHubCache{
				Observed:    observed,
				AccountHash: runningHubAccountHash(s.Token),
				Batches:     active,
			})
		}
		return summary, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cache, err := loadRunningHubCache(s.CacheDir, s.Token)
	if err != nil || cache.Batches == nil {
		return nil, err
	}
	return runningHubCachedSummary(cache, livePoints, c.now()), nil
}

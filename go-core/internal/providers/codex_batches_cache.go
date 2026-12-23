package providers

import (
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"time"
)

const codexBatchesCacheFile = "codex-credit-batches-cache.json"

// CodexBatchesCacheTTL bounds how long a cached batch inventory may be served,
// both here and by consumers of persisted widget snapshots.
const CodexBatchesCacheTTL = 6 * time.Hour

// codexBatchesCache keeps the last live remaining_balance batches so a
// transient batch-detail failure does not drop the expiry inventory.
type codexBatchesCache struct {
	AccountID string  `json:"account_id"`
	Observed  string  `json:"observed_at"`
	Balance   float64 `json:"balance"`
	Batches   []Data  `json:"batches"`
}

func validBalance(v float64) bool {
	return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// saveCodexBatchesCache writes an atomic 0600 file (CreateTemp is 0600).
func saveCodexBatchesCache(dir string, cache codexBatchesCache) {
	if dir == "" || os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".codex-credit-batches.*.tmp")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cache)
	if closeErr := f.Close(); err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), filepath.Join(dir, codexBatchesCacheFile))
	}
}

func loadCodexBatchesCache(dir string) (codexBatchesCache, bool) {
	var cache codexBatchesCache
	path := filepath.Join(dir, codexBatchesCacheFile)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return cache, false
	}
	f, err := os.Open(path)
	if err != nil {
		return cache, false
	}
	defer f.Close()
	b, err := readBounded(f, 1<<20)
	if err != nil || json.Unmarshal(b, &cache) != nil || cache.Batches == nil {
		return codexBatchesCache{}, false
	}
	return cache, true
}

// storeCodexBatches persists live batches. It is a no-op for read-only
// consumers or an invalid balance. Once written, the file is newer than any
// earlier invalidation, so the in-memory watermark is dropped.
func (c *Client) storeCodexBatches(s Session, id, observed string, enriched Data) {
	if s.CacheDir == "" || s.CacheReadOnly {
		return
	}
	bal, ok := number(enriched["balance"])
	if !ok || !validBalance(bal) {
		return
	}
	rows := arr(enriched["batches"])
	batches := make([]Data, 0, len(rows))
	for _, v := range rows {
		if row := obj(v); row != nil {
			batches = append(batches, row)
		}
	}
	saveCodexBatchesCache(s.CacheDir, codexBatchesCache{AccountID: id, Observed: observed, Balance: bal, Batches: batches})
	c.codexMu.Lock()
	delete(c.codexInvalidated, id)
	c.codexMu.Unlock()
}

// clearCodexBatchesCache runs after an authoritative live empty or zero
// balance, so a later transient failure cannot resurrect old batches. The
// in-memory watermark is always recorded; only the writable cache owner
// deletes the shared file, and never when it holds another account's
// inventory (that account's recovery file is not ours to drop).
func (c *Client) clearCodexBatchesCache(s Session, id string, now time.Time) {
	c.codexMu.Lock()
	if c.codexInvalidated == nil {
		c.codexInvalidated = map[string]time.Time{}
	}
	if prev, ok := c.codexInvalidated[id]; !ok || now.After(prev) {
		c.codexInvalidated[id] = now
	}
	c.codexMu.Unlock()
	if s.CacheDir == "" || s.CacheReadOnly {
		return
	}
	path := filepath.Join(s.CacheDir, codexBatchesCacheFile)
	if !shouldRemoveCodexBatchesCache(path, id) {
		return
	}
	// Same account, unscoped, or readable-corrupt: remove; errors are best effort.
	_ = os.Remove(path)
}

// shouldRemoveCodexBatchesCache reports whether path may be deleted after an
// authoritative empty/zero read for id. It preserves another account's file
// and any file whose ownership cannot be checked due to an I/O error.
func shouldRemoveCodexBatchesCache(path, id string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := readBounded(f, 1<<20)
	if err != nil {
		return false
	}
	var cache codexBatchesCache
	if json.Unmarshal(b, &cache) != nil {
		return true
	}
	return cache.AccountID == "" || cache.AccountID == id
}

func (c *Client) codexInvalidatedAt(id string) (time.Time, bool) {
	c.codexMu.Lock()
	defer c.codexMu.Unlock()
	t, ok := c.codexInvalidated[id]
	return t, ok
}

// codexBatchOriginCap bounds the provenance map; an evicted observation
// falls back to the all-accounts check, which fails closed.
const codexBatchOriginCap = 64

// noteCodexBatchOrigin records that this client served cached batches
// observed at obs for account id. Entries past the cache TTL are pruned:
// engine rows that old have already lost their batches.
func (c *Client) noteCodexBatchOrigin(obs time.Time, id string, now time.Time) {
	c.codexMu.Lock()
	defer c.codexMu.Unlock()
	if c.codexBatchOrigin == nil {
		c.codexBatchOrigin = map[int64]string{}
	}
	cutoff := now.Add(-CodexBatchesCacheTTL).UnixNano()
	for k := range c.codexBatchOrigin {
		if k < cutoff {
			delete(c.codexBatchOrigin, k)
		}
	}
	key := obs.UnixNano()
	if prev, ok := c.codexBatchOrigin[key]; ok {
		if prev != id {
			c.codexBatchOrigin[key] = "" // two accounts at one instant: unscoped
		}
		return
	}
	if len(c.codexBatchOrigin) >= codexBatchOriginCap {
		oldest := key
		for k := range c.codexBatchOrigin {
			oldest = min(oldest, k)
		}
		delete(c.codexBatchOrigin, oldest)
		if oldest == key {
			return
		}
	}
	c.codexBatchOrigin[key] = id
}

// CodexBatchInvalidated reports whether a cached batch observation at obs
// is at or older than an authoritative empty/zero credit observation for
// any account on this client. It never consults local provenance, so it is
// the safe check for rows without verified local origin (widget snapshots,
// disk payloads): such a row may share its timestamp with another
// account's locally served batches.
func (c *Client) CodexBatchInvalidated(obs time.Time) bool {
	c.codexMu.Lock()
	defer c.codexMu.Unlock()
	return c.anyCodexInvalidatedLocked(obs)
}

// CodexLocalBatchInvalidated is the account-scoped variant for a row this
// client collected itself: when it served the observation for one account,
// only that account's watermark applies. A missing, ambiguous or evicted
// observation falls back to the all-accounts check.
func (c *Client) CodexLocalBatchInvalidated(obs time.Time) bool {
	c.codexMu.Lock()
	defer c.codexMu.Unlock()
	if id := c.codexBatchOrigin[obs.UnixNano()]; id != "" {
		inv, ok := c.codexInvalidated[id]
		return ok && !obs.After(inv)
	}
	return c.anyCodexInvalidatedLocked(obs)
}

func (c *Client) anyCodexInvalidatedLocked(obs time.Time) bool {
	for _, inv := range c.codexInvalidated {
		if !obs.After(inv) {
			return true
		}
	}
	return false
}

// cachedCodexCredits re-derives batches from the last live observation.
// Every check fails closed (nil): base credits then carry no batches rather
// than stale or wrong ones. Spending since the observation is deducted from
// the earliest-expiring batch first.
func (c *Client) cachedCodexCredits(credits Data, dir, id string, now time.Time) Data {
	if credits == nil || dir == "" || id == "" {
		return nil
	}
	cache, ok := loadCodexBatchesCache(dir)
	if !ok || cache.AccountID != id {
		return nil
	}
	obs, err := time.Parse(time.RFC3339Nano, cache.Observed)
	if err != nil || obs.IsZero() || obs.After(now.Add(5*time.Second)) || now.Sub(obs) > CodexBatchesCacheTTL {
		return nil
	}
	if inv, ok := c.codexInvalidatedAt(id); ok && !obs.After(inv) {
		return nil // this client saw an authoritative empty or zero after it
	}
	liveBal, ok := number(credits["balance"])
	if !ok || !validBalance(liveBal) || !validBalance(cache.Balance) || liveBal > cache.Balance+0.01 {
		return nil // a balance increase means a new grant or top-up
	}
	entries := make([]any, len(cache.Batches))
	for i, b := range cache.Batches {
		entries[i] = b
	}
	var active []creditBatch
	activeSum := 0.0
	for _, b := range codexBatches(entries) {
		if rem := num(b.row["remaining"]); b.expiry.After(now) && rem > 0 {
			active = append(active, b)
			activeSum += rem
		}
	}
	if activeSum <= 0 || liveBal > activeSum+0.01 {
		return nil // cached batches cannot account for the live balance
	}
	spent := max(0, activeSum-liveBal)
	rows := []any{}
	for _, b := range active {
		rem := num(b.row["remaining"])
		if spent > 0 {
			take := min(rem, spent)
			rem = decimalRound(rem-take, 6)
			spent -= take
		}
		if rem > 0 {
			row := maps.Clone(b.row)
			row["remaining"] = rem
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	base := maps.Clone(credits)
	base["batches"] = rows
	enriched := obj(codexCredits(base, nil, now))
	if enriched == nil || len(arr(enriched["batches"])) == 0 {
		return nil
	}
	enriched["batches_source"] = "cached"
	enriched["batches_observed_at"] = cache.Observed
	c.noteCodexBatchOrigin(obs, id, now)
	return enriched
}

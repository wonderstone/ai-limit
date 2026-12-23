// Package engine coordinates independent provider probes. Cached values and
// completed flights are immutable. Each caller gets its own response tree.
package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

type Config struct {
	ReadOnly                                  bool // Do not update the shared Codex disk cache during shadow comparisons.
	Home, ConfigDir, WidgetPath, CodexPath    string
	Deadline, ProviderTimeout, CreditsTimeout time.Duration
	CacheTTL, StaleTTL, EvictAfter            time.Duration
	CodexTTL, CodexDiskTTL, BridgeTTL         time.Duration
}

func Seconds(key string, defaultSeconds float64) time.Duration {
	n, err := strconv.ParseFloat(os.Getenv("AI_LIMIT_API_"+key), 64)
	if err != nil || !(n >= 0 && n <= 1e9) {
		n = defaultSeconds
	}
	return time.Duration(n * float64(time.Second))
}
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	return Config{
		Home:            home,
		Deadline:        Seconds("AGGREGATE_DEADLINE_SECONDS", 8),
		ProviderTimeout: 5 * time.Second,
		CreditsTimeout:  7 * time.Second,
		CacheTTL:        Seconds("AGGREGATE_CACHE_SECONDS", 5),
		StaleTTL:        Seconds("STALE_FALLBACK_MAX_AGE_SECONDS", 900),
		EvictAfter:      Seconds("PROBE_EVICT_SECONDS", 60),
		CodexTTL:        Seconds("CODEX_CACHE_TTL_SECONDS", 300),
		CodexDiskTTL:    Seconds("CODEX_DISK_STALE_SECONDS", 3600),
		BridgeTTL:       Seconds("WIDGET_BRIDGE_TTL_SECONDS", 300),
	}
}

// entry.local marks a Codex value with verified local provenance: it was
// collected by this engine's collector, not a widget snapshot or the disk
// payload. Only such values get the account-scoped batch invalidation check.
type entry[T any] struct {
	saved time.Time
	value T
	local bool
}
type flight struct {
	started    time.Time
	finished   time.Time
	done       chan struct{}
	ctx        context.Context
	result     row
	localCodex bool // result has verified local provenance (see entry.local)
	credits    model.Records
}
type Engine struct {
	cfg        Config
	reg        Registry
	pages      *store.Pages
	mu         sync.Mutex
	flights    map[string]*flight
	good       map[string]entry[row]
	cache      map[bool]entry[model.Quota]
	codex      map[bool]entry[row]
	rejected   map[string]time.Time // last non-retryable auth failure per provider
	flowStreak int
	lifetime   context.Context
	cancel     context.CancelFunc
}

func New(c Config, r Registry) *Engine {
	if c.ConfigDir == "" {
		c.ConfigDir = store.ConfigDir(c.Home)
	}
	if c.WidgetPath == "" {
		c.WidgetPath = filepath.Join(c.Home, ".ai-limit-menubar-cache.json")
	}
	if c.CodexPath == "" {
		c.CodexPath = filepath.Join(c.Home, ".cache", "ai-limit", "codex-quota-api-cache.json")
	}
	if c.Deadline <= 0 {
		c.Deadline = 8 * time.Second
	}
	if c.ProviderTimeout <= 0 {
		c.ProviderTimeout = 5 * time.Second
	}
	if c.CreditsTimeout <= 0 {
		c.CreditsTimeout = 7 * time.Second
	}
	if c.EvictAfter <= 0 {
		c.EvictAfter = time.Minute
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.Providers = maps.Clone(r.Providers)
	return &Engine{cfg: c, reg: r, pages: &store.Pages{Dir: c.ConfigDir}, flights: map[string]*flight{}, good: map[string]entry[row]{}, cache: map[bool]entry[model.Quota]{}, codex: map[bool]entry[row]{}, rejected: map[string]time.Time{}, lifetime: ctx, cancel: cancel}
}
func (e *Engine) Close() { e.cancel() }
func (e *Engine) widget() store.Widget {
	return store.ReadWidget(e.cfg.WidgetPath, time.Now(), e.cfg.BridgeTTL)
}
func (e *Engine) Health() model.Health {
	return model.Health{Module: model.Module, Version: model.Version, Build: model.Build, Status: "ready", ObservedAt: model.ISO(time.Now()), WidgetBridge: e.widget().Status}
}
func failure(name, msg string) row {
	return row{"provider": name, "available": false, "observed_at": model.ISO(time.Now()), "error": msg}
}
func (e *Engine) submit(name string, o Options, w store.Widget) *flight {
	slot := name
	if name != "codex" {
		o.AllowAppServer = false
	}
	if o.AllowAppServer {
		slot += ":app_server"
	}
	if o.Required {
		slot += ":direct"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if f := e.flights[slot]; f != nil && time.Since(f.started) < e.cfg.EvictAfter {
		return f
	}
	timeout := e.cfg.ProviderTimeout
	if name == "api_credits" {
		timeout = e.cfg.CreditsTimeout
	}
	// A disconnected client must not cancel the same probe for other callers.
	ctx, cancel := context.WithTimeout(e.lifetime, timeout)
	f := &flight{started: time.Now(), done: make(chan struct{}), ctx: ctx}
	e.flights[slot] = f
	go func() {
		defer cancel()
		defer func() {
			if recover() != nil {
				f.result = failure(name, "collector failed")
				f.localCodex = false
				f.credits = nil
			}
			e.mu.Lock()
			if e.flights[slot] == f {
				delete(e.flights, slot)
				if ctx.Err() == nil && name != "api_credits" && goodReading(name, f.result) {
					// A newer good reading supersedes an earlier auth rejection.
					delete(e.rejected, name)
				}
				if ctx.Err() == nil && !o.Required && name != "api_credits" {
					if goodReading(name, f.result) {
						e.good[name] = entry[row]{saved: time.Now(), value: f.result, local: f.localCodex}
					} else if !retryable(name, f.result) {
						// A later timeout must never resurrect a signed-out account.
						delete(e.good, name)
					}
				}
			}
			f.finished = time.Now()
			close(f.done)
			e.mu.Unlock()
		}()
		if name == "api_credits" {
			if e.reg.Credits != nil {
				records, err := collectCredits(ctx, e.reg.Credits, w)
				if err == nil && ctx.Err() == nil {
					f.credits = model.Clone(records)
				}
			}
			return
		}
		f.result, f.localCodex = e.collect(ctx, name, o, w)
	}()
	return f
}

// collect also reports whether a Codex row has verified local provenance:
// true only for a row this engine's collector produced itself (never a
// widget-hit or disk payload).
func (e *Engine) collect(ctx context.Context, name string, o Options, w store.Widget) (row, bool) {
	now := time.Now()
	if name == "claude" {
		if p := widgetSnapshot(name, w.Data, "", now); p != nil {
			return p, false
		}
	}
	if name == "codex" {
		if p, local := e.cachedCodex(o.AllowAppServer, now); p != nil {
			if w := codexWidget(w, now, e.reg.CodexBatchInvalidated); w == nil || model.Time(p["observed_at"]).After(model.Time(w["observed_at"])) {
				return p, local
			}
		}
	}
	collector := e.reg.Providers[name]
	if collector == nil {
		return missing(name), false
	}
	o.widget = w
	p, err := collector.Collect(ctx, o)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			if snap := e.freshWidget(name, w, time.Now()); snap != nil {
				return snap, false
			}
			return failure(name, "network timeout"), false
		}
		p := failure(name, "collector failed")
		var typed *providers.Error
		if errors.As(err, &typed) && !probeFailure(err) {
			// An auth failure keeps its sanitized code so status asks for a
			// human, and is remembered so no older observation can mask it.
			p["error_code"] = typed.Code
			e.reject(name, time.Now())
			return p, false
		}
		if name == "google" {
			// Prefer a fresh real observation from the menu bar bridge; the
			// aggregate path may still fall back to the last good reading.
			if snap := e.freshWidget(name, w, time.Now()); snap != nil {
				return snap, false
			}
			p["error_code"] = probeError
		}
		return p, false
	}
	if p == nil {
		if o.Required {
			return missing(name), false
		}
		return nil, false
	}
	p = model.Clone(p)
	if p == nil {
		return failure(name, "invalid collector payload"), false
	}
	p["provider"] = name
	if p["observed_at"] == nil {
		p["observed_at"] = model.ISO(time.Now())
	}
	p = e.resolve(name, p, w.Data, time.Now())
	if name != "codex" {
		return p, false
	}
	if obj(p["cache"])["status"] == "widget-hit" {
		return p, false // the collector relayed the menu bar snapshot
	}
	if ctx.Err() == nil && (p["available"] == true || p["allow_app_server"] != nil && !transient(p)) {
		if p["available"] == true {
			p["cache"] = cacheMeta("miss", nil, 0, e.cfg.CodexTTL)
		}
		e.saveCodex(p, o.AllowAppServer, now, true)
	}
	return p, true
}

// reject records a non-retryable auth failure and drops the last good
// reading, so neither a stale fallback nor an older widget can resurrect it.
func (e *Engine) reject(name string, at time.Time) {
	e.mu.Lock()
	e.rejected[name] = at
	delete(e.good, name)
	e.mu.Unlock()
}

// freshWidget returns the menu bar bridge's Google observation when it is
// fresh and strictly newer than the last auth rejection. Other providers
// return nil: they do not use the bridge as a probe-failure fallback.
func (e *Engine) freshWidget(name string, w store.Widget, now time.Time) row {
	if name != "google" {
		return nil
	}
	snap := widgetSnapshot(name, w.Data, "", now)
	if snap == nil {
		return nil
	}
	e.mu.Lock()
	at, rejected := e.rejected[name]
	e.mu.Unlock()
	if rejected && !model.Time(snap["observed_at"]).After(at) {
		return nil
	}
	return snap
}
func localized(en, zh string) string {
	if model.Lang() == "zh" {
		return zh
	}
	return en
}
func missing(name string) row {
	var msg string
	switch name {
	case "claude":
		msg = localized("No Claude browser session found; please sign in at claude.ai", "未找到有效的 Claude 浏览器登录，请先打开 claude.ai 登录")
	case "copilot":
		msg = localized("GitHub Copilot sign-in not found. Run copilot login or gh auth login first", "未找到 GitHub Copilot 登录态，请先运行 copilot login 或 gh auth login")
	case "grok":
		msg = localized("grok.com sign-in cookies not found; sign in to grok.com in your browser", "未找到 grok.com 登录 cookie，请先在浏览器登录 grok.com")
	case "cloudflare":
		msg = localized("Cloudflare sign-in cookies not found; sign in to dash.cloudflare.com in Chrome", "未找到 Cloudflare 登录 cookie，请先在 Chrome 登录 dash.cloudflare.com")
	case "google_flow":
		msg = "No Google cookies for flow.google.com in Chrome"
	case "gemini":
		p := failure(name, "No Google cookies for gemini.google.com in Chrome")
		p["error_code"] = "gemini_session_missing"
		return p
	case "venice":
		msg = localized("Venice API key not found. Set VENICE_API_KEY or ~/.venice_api_key", "未找到 Venice API Key，请设置 VENICE_API_KEY 或 ~/.venice_api_key")
	case "runninghub":
		msg = localized("RunningHub API key not found. Set RUNNINGHUB_API_KEY or ~/.runninghub_api_key", "未找到 RunningHub API Key，请设置 RUNNINGHUB_API_KEY 或 ~/.runninghub_api_key")
	default:
		msg = "collector unavailable"
	}
	return failure(name, msg)
}

// cachedCodex also reports the row's local provenance. The disk payload may
// have been written by another process or account, so it and every later
// memory hit on it stay non-local.
func (e *Engine) cachedCodex(allow bool, now time.Time) (row, bool) {
	e.mu.Lock()
	v, ok := e.codex[allow]
	e.mu.Unlock()
	if ok && now.Sub(v.saved) <= e.cfg.CodexTTL {
		p := e.expireCodexRowBatches(model.Clone(v.value), now, v.local)
		model.RefreshTranche("codex", p, now)
		p["cache"] = cacheMeta("hit", nil, now.Sub(v.saved), e.cfg.CodexTTL)
		return p, v.local
	}
	if allow {
		return nil, false
	}
	var disk model.DiskCache
	if store.ReadJSON(e.cfg.CodexPath, 4<<20, &disk) != nil || disk.Payload == nil {
		return nil, false
	}
	age := now.Sub(time.UnixMicro(int64(disk.CachedAt * 1e6)))
	if age < 0 || age > e.cfg.CodexTTL || age > e.cfg.CodexDiskTTL {
		return nil, false
	}
	p := e.expireCodexRowBatches(disk.Payload, now, false)
	model.RefreshTranche("codex", p, now)
	meta := cacheMeta("disk-hit", nil, age, e.cfg.CodexTTL)
	meta["stale_after_seconds"] = e.cfg.CodexDiskTTL.Seconds()
	p["cache"] = meta
	e.mu.Lock()
	e.codex[false] = entry[row]{saved: now, value: p}
	e.mu.Unlock()
	return p, false
}
func (e *Engine) saveCodex(p row, allow bool, now time.Time, local bool) {
	e.mu.Lock()
	e.codex[allow] = entry[row]{saved: now, value: p, local: local}
	e.mu.Unlock()
	if !e.cfg.ReadOnly && p["available"] == true {
		_ = store.WriteJSON(e.cfg.CodexPath, model.DiskCache{CachedAt: float64(now.UnixMicro()) / 1e6, Payload: p})
	}
}
func goodReading(name string, p row) bool {
	return p["available"] == true && !model.Truth(p["stale"]) && p["cache_stale"] != true && (name != "google" || obj(p["summary"])["quota_state"] == "live") && !model.Time(p["observed_at"]).IsZero()
}

// stale also reports the last good reading's local provenance.
func (e *Engine) stale(name, reason, msg string) (row, bool) {
	e.mu.Lock()
	v, ok := e.good[name]
	e.mu.Unlock()
	if !ok {
		return nil, false
	}
	now := time.Now()
	age := now.Sub(v.saved)
	obsAge := now.Sub(model.Time(v.value["observed_at"]))
	if age < 0 || obsAge < -5*time.Second || max(age, obsAge) > e.cfg.StaleTTL {
		return nil, false
	}
	p := model.Clone(v.value)
	if name == "codex" {
		p = e.expireCodexRowBatches(p, now, v.local)
	}
	model.RefreshTranche(name, p, now)
	p["stale"] = true
	p["stale_reason"] = reason
	p["stale_error"] = msg
	p["cache"] = cacheMeta("stale-fallback", p["observed_at"], max(age, obsAge), e.cfg.StaleTTL)
	return p, v.local
}

// wait respects the original shared deadline, even when another slow
// provider consumed the request budget before this result was inspected.
func (f *flight) wait(ctx context.Context, budget time.Duration) bool {
	remaining := budget - time.Since(f.started)
	if remaining > 0 {
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		select {
		case <-f.done:
		case <-ctx.Done():
		case <-f.ctx.Done():
		case <-timer.C:
		}
	}
	select {
	case <-f.done:
		if d, ok := ctx.Deadline(); ok && f.finished.After(d) {
			return false
		}
		if d, ok := f.ctx.Deadline(); ok && f.finished.After(d) {
			return false
		}
		return f.finished.Sub(f.started) <= budget
	default:
		return false
	}
}

// provider also reports the returned row's local provenance.
func (e *Engine) provider(ctx context.Context, name string, f *flight, direct bool, w store.Widget) (row, bool) {
	if !f.wait(ctx, e.cfg.Deadline) {
		msg := fmt.Sprintf("aggregate probe exceeded %gs deadline", e.cfg.Deadline.Seconds())
		if !direct {
			if p, local := e.stale(name, "aggregate_timeout", msg); p != nil {
				return p, local
			}
		}
		// A cold engine has no last good reading; a fresh real Google
		// observation from the menu bar beats a timeout.
		if p := e.freshWidget(name, w, time.Now()); p != nil {
			return p, false
		}
		if direct {
			return failure(name, "network timeout"), false
		}
		return failure(name, msg), false
	}
	p, local := model.Clone(f.result), f.localCodex
	if name == "codex" && p != nil {
		// A shared flight result may be read after the cached-batch cutoff.
		p = e.expireCodexRowBatches(p, time.Now(), local)
	}
	if !direct && retryable(name, p) {
		if fallback, fallbackLocal := e.stale(name, "probe_error", model.Text(p["error"])); fallback != nil {
			return fallback, fallbackLocal
		}
	}
	return p, local
}

// CachedProvider serves a recent observation immediately. Once the short
// TTL expires it marks the reading stale and starts a shared refresh. The
// HTTP single-provider routes use Provider instead, as Python does. Credits
// use a separate identity-bound cache and never participate in this path.
func (e *Engine) CachedProvider(ctx context.Context, name string) model.Object {
	if _, ok := e.reg.Providers[name]; !ok || name == "api_credits" || ctx.Err() != nil {
		return nil
	}
	e.mu.Lock()
	prior, ok := e.good[name]
	e.mu.Unlock()
	now := time.Now()
	if ok && store.Fresh(prior.value["observed_at"], now, e.cfg.StaleTTL, 5*time.Second) && now.Sub(prior.saved) <= e.cfg.CacheTTL {
		p := model.Clone(prior.value)
		if name == "codex" {
			p = e.expireCodexRowBatches(p, now, prior.local)
		}
		model.RefreshTranche(name, p, now)
		annotate(name, p, false, now)
		return p
	}
	p, _ := e.stale(name, "revalidating", "")
	w := e.widget()
	f := e.submit(name, Options{}, w)
	if p != nil {
		annotate(name, p, false, now)
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, e.cfg.Deadline)
	defer cancel()
	p, _ = e.provider(ctx, name, f, false, w)
	annotate(name, p, false, time.Now())
	return p
}

func (e *Engine) Provider(ctx context.Context, name string, allow bool) model.Object {
	ctx, cancel := context.WithTimeout(ctx, e.cfg.Deadline)
	defer cancel()
	w := e.widget()
	f := e.submit(name, Options{AllowAppServer: allow, Required: true}, w)
	p, _ := e.provider(ctx, name, f, true, w)
	annotate(name, p, false, time.Now())
	return p
}
func (e *Engine) Quota(ctx context.Context, allow, fresh bool) model.Quota {
	if !fresh && e.cfg.CacheTTL > 0 {
		e.mu.Lock()
		v, ok := e.cache[allow]
		e.mu.Unlock()
		if age := time.Since(v.saved); ok && age <= e.cfg.CacheTTL {
			q := model.Clone(v.value)
			if p := q.Providers["codex"]; p != nil {
				q.Providers["codex"] = e.expireCodexRowBatches(p, time.Now(), v.local)
			}
			q.CacheHit = true
			q.CacheAgeSeconds = model.Round(age.Seconds(), 3)
			return q
		}
	}
	ctx, cancel := context.WithTimeout(ctx, e.cfg.Deadline)
	defer cancel()
	w := e.widget()
	probes := map[string]*flight{}
	for name := range e.reg.Providers {
		if name != "api_credits" {
			probes[name] = e.submit(name, Options{AllowAppServer: allow}, w)
		}
	}
	cf := e.submit("api_credits", Options{}, w)
	providers := model.Records{}
	codexLocal := false
	for name, f := range probes {
		if p, local := e.provider(ctx, name, f, false, w); p != nil {
			providers[name] = p
			if name == "codex" {
				codexLocal = local
			}
		}
	}
	var records model.Records
	if cf.wait(ctx, e.cfg.Deadline) {
		records = model.Clone(cf.credits)
	}
	now := time.Now()
	// Waiting for api_credits may have pushed a cached batch inventory past
	// its cutoff, or an invalidation may have landed meanwhile.
	if p := providers["codex"]; p != nil {
		providers["codex"] = e.expireCodexRowBatches(p, now, codexLocal)
	}
	if records == nil {
		records = timeoutRecords(now)
	}
	for name, r := range records {
		annotate(name, r, true, now)
	}
	if p, c := providers["claude"], records["claude"]; p != nil && c != nil {
		p["api_credit_v1"] = c
		p["api_credit"] = model.LegacyCredit(c, now)
	}
	for name, p := range providers {
		annotate(name, p, false, now)
	}
	at := model.ISO(now)
	q := model.Quota{Module: model.Module, ObservedAt: at, GeneratedAt: at, WidgetBridge: w.Status, Providers: providers, APICredits: model.Credits{Contract: model.CreditContract, Providers: records}}
	if ctx.Err() != context.Canceled && e.cfg.CacheTTL > 0 {
		copy := model.Clone(q)
		e.mu.Lock()
		e.cache[allow] = entry[model.Quota]{saved: time.Now(), value: copy, local: codexLocal}
		e.mu.Unlock()
	}
	return q
}

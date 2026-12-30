package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func config(t *testing.T) Config {
	home := t.TempDir()
	return Config{Home: home, ConfigDir: home, Deadline: time.Second, ProviderTimeout: time.Second, CacheTTL: time.Minute, StaleTTL: 900 * time.Second, CodexTTL: 300 * time.Second, CodexDiskTTL: time.Hour, BridgeTTL: 300 * time.Second}
}
func testEngine(t *testing.T, c Config, name string, f ProviderFunc) *Engine {
	t.Helper()
	e := New(c, Registry{Providers: map[string]ProviderCollector{name: f}})
	t.Cleanup(e.Close)
	return e
}
func TestDeadlineAndStale(t *testing.T) {
	c := config(t)
	c.Deadline = 50 * time.Millisecond
	var calls atomic.Int32
	gate := make(chan struct{})
	good := row{"available": true, "observed_at": model.ISO(time.Now().Add(-30 * time.Second)), "total_usd": 21.5}
	venice := ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		if calls.Add(1) > 1 {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return good, nil
	})
	fast := ProviderFunc(func(context.Context, Options) (row, error) { return row{"available": true}, nil })
	e := New(c, Registry{Providers: map[string]ProviderCollector{"venice": venice, "claude": fast}, Credits: CreditsFunc(func(context.Context) (model.Records, error) { return model.Records{}, nil })})
	defer e.Close()
	defer close(gate)
	first := e.Quota(t.Context(), false, true)
	if first.Providers["venice"]["available"] != true {
		t.Fatal("missing initial reading")
	}
	for range 2 {
		q := e.Quota(t.Context(), false, true)
		p := q.Providers["venice"]
		if p["stale"] != true || p["stale_reason"] != "aggregate_timeout" || p["total_usd"] != 21.5 || q.Providers["claude"]["available"] != true {
			t.Fatal("deadline isolation")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("hung probe duplicated")
	}
	if good["stale"] != nil {
		t.Fatal("collector mutated")
	}
}
func TestProviderContext(t *testing.T) {
	c := config(t)
	c.ProviderTimeout = 20 * time.Millisecond
	done := make(chan struct{})
	e := testEngine(t, c, "claude", func(ctx context.Context, o Options) (row, error) { <-ctx.Done(); close(done); return nil, ctx.Err() })
	p := e.Quota(t.Context(), false, true).Providers["claude"]
	if p["error_class"] != "timeout" {
		t.Fatal("missing timeout classification")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("context not cancelled")
	}
}
func TestStalePolicy(t *testing.T) {
	var call atomic.Int32
	e := testEngine(t, config(t), "venice", func(ctx context.Context, o Options) (row, error) {
		switch call.Add(1) {
		case 1:
			return row{"available": true}, nil
		case 2:
			return failure("venice", "network timeout"), nil
		case 3:
			return failure("venice", "HTTP 401 auth expired timeout"), nil
		case 4:
			return row{"available": true, "observed_at": model.ISO(time.Now().Add(-time.Hour))}, nil
		default:
			return failure("venice", "network timeout"), nil
		}
	})
	for i, want := range []bool{false, true, false, false, false} {
		p := e.Quota(t.Context(), false, true).Providers["venice"]
		if (p["stale"] == true) != want {
			t.Fatalf("wrong fallback %d", i)
		}
	}
}
func TestConcurrentOwnership(t *testing.T) {
	c := config(t)
	shared := row{"available": true, "weekly_models": []any{row{"model": "Fable", "remaining_percent": 50}}}
	e := New(c, Registry{Providers: map[string]ProviderCollector{"claude": ProviderFunc(func(context.Context, Options) (row, error) { return shared, nil })}, Credits: CreditsFunc(func(context.Context) (model.Records, error) {
		return model.Records{"claude": {"status": "ok", "total": 2}}, nil
	})})
	defer e.Close()
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			q := e.Quota(t.Context(), false, i%2 == 0)
			p := q.Providers["claude"]
			if obj(p["api_credit"])["balance"] != 2.0 {
				t.Error("missing legacy view")
			}
			obj(list(p["weekly_models"])[0])["remaining_percent"] = 0
			q.APICredits.Providers["claude"]["total"] = 0
		})
	}
	wg.Wait()
	if shared["api_credit"] != nil || obj(list(shared["weekly_models"])[0])["remaining_percent"] != 50 {
		t.Fatal("shared data changed")
	}
	if !e.Quota(t.Context(), false, false).CacheHit || e.Quota(t.Context(), true, false).CacheHit {
		t.Fatal("mixed cache slots")
	}
}
func TestCodexCache(t *testing.T) {
	c := config(t)
	var calls atomic.Int32
	fetch := func(ctx context.Context, o Options) (row, error) {
		calls.Add(1)
		return row{"available": true, "allow_app_server": o.AllowAppServer, "source": "web"}, nil
	}
	e := testEngine(t, c, "codex", fetch)
	p := e.Provider(t.Context(), "codex", true)
	if obj(p["cache"])["status"] != "miss" {
		t.Fatal("initial")
	}
	other := testEngine(t, c, "codex", fetch)
	for _, want := range []string{"disk-hit", "hit"} {
		if obj(other.Provider(t.Context(), "codex", false)["cache"])["status"] != want {
			t.Fatal(want)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("disk not reused")
	}
	stale := model.DiskCache{CachedAt: float64(time.Now().Unix() - 301), Payload: p}
	if e := store.WriteJSON(other.cfg.CodexPath, stale); e != nil {
		t.Fatal(e)
	}
	testEngine(t, c, "codex", fetch).Provider(t.Context(), "codex", false)
	if calls.Load() != 2 {
		t.Fatal("stale disk served")
	}
}
func TestErrorClasses(t *testing.T) {
	for _, tc := range []struct {
		code, msg, class string
		human            bool
	}{
		{"", "登录已失效", "auth_expired", true}, {"", "permission denied", "permission_denied", true}, {"", "读取凭据超时", "timeout", false}, {"google_flow_tokens_missing", "expired", "upstream_error", false}, {"gemini_session_missing", "", "not_logged_in", true}, {"gemini_session_redirected", "", "auth_expired", true}, {"", "HTTP 500", "upstream_error", false}, {"", "", "unknown_error", false},
	} {
		p := row{"available": false, "error_code": tc.code, "error": tc.msg}
		annotate("claude", p, false, time.Now())
		if p["error_class"] != tc.class || p["needs_human"] != tc.human {
			t.Fatal(tc)
		}
	}
	c := row{"status": "error", "error_code": "chrome_cookie_permission_denied"}
	annotate("openai", c, true, time.Now())
	if c["needs_human"] != false || c["human_action"] != nil {
		t.Fatal(c)
	}
}
func TestWaiting(t *testing.T) {
	now := time.Now()
	reset := model.ISO(now.Add(time.Hour))
	p := row{"available": true, "5h_left": 0, "5h_reset": reset, "buckets": []any{
		row{"remaining_percent": 0, "reset_time": reset, "entitlement": 0},
		row{"remaining_percent": 0, "reset_time": reset, "unlimited": true},
		row{"remaining_percent": 0, "reset_time": reset, "model": "A"},
		row{"remaining_percent": 0, "reset_time": reset, "model": "A"},
	}}
	annotate("copilot", p, false, now)
	if p["error_class"] != "waiting_reset" || p["needs_human"] != false || strings.Join(p["waiting_reset_buckets"].([]string), ",") != "5h,A" {
		t.Fatal(p)
	}
}
func TestFlowStreak(t *testing.T) {
	var calls atomic.Int32
	e := testEngine(t, config(t), "google_flow", func(context.Context, Options) (row, error) {
		if calls.Add(1) == 3 {
			return row{"available": true}, nil
		}
		return failure("google_flow", "HTTP 403 expired"), nil
	})
	for _, want := range []bool{false, true, false, false} {
		if e.Provider(t.Context(), "google_flow", false)["needs_human"] != want {
			t.Fatal("auth streak")
		}
	}
}
func TestWidget(t *testing.T) {
	now := time.Now()
	d := row{"observed_at": model.ISO(now), "5h_left": 0, "7d_left": 20, "source": "browser", "private": "hidden"}
	w := row{"claude": d}
	if p := widgetSnapshot("claude", w, "", now); p == nil || p["private"] != nil || p["5h_left"] != 0.0 {
		t.Fatal("allowlist")
	}
	d["5h_reset"] = model.ISO(now.Add(-time.Second))
	if widgetSnapshot("claude", w, "", now) != nil {
		t.Fatal("elapsed reset")
	}
	g := row{"profile": "Default", "source": "grok.com GrokBuildBilling/GetGrokCreditsConfig", "observed_at": model.ISO(now), "window": "weekly", "left": 50, "reset": model.ISO(now.Add(time.Hour))}
	w["grok"] = g
	if widgetSnapshot("grok", w, "Profile 1", now) != nil || widgetSnapshot("grok", w, "Default", now) == nil {
		t.Fatal("profile")
	}
	for _, tc := range []struct{ cap, enabled any }{{nil, nil}, {0, false}, {100, true}} {
		g["on_demand_cap_cents"] = tc.cap
		p := widgetSnapshot("grok", w, "Default", now)
		if got := obj(p["summary"])["on_demand_enabled"]; got != tc.enabled {
			t.Errorf("Grok on_demand_cap_cents = %v: got %v, want %v", tc.cap, got, tc.enabled)
		}
	}
	w["gemini"] = row{"available": true, "observed_at": model.ISO(now), "subscription_status": "active", "left": 50}
	if widgetSnapshot("gemini", w, "", now) == nil || widgetSnapshot("gemini", w, "", now.Add(301*time.Second)) != nil {
		t.Fatal("age")
	}
}
func TestRedactionAndRecovery(t *testing.T) {
	var calls atomic.Int32
	e := testEngine(t, config(t), "claude", func(context.Context, Options) (row, error) {
		switch calls.Add(1) {
		case 1:
			panic("SECRET")
		case 2:
			return nil, errors.New("SECRET")
		}
		return row{"available": true}, nil
	})
	for i := range 3 {
		p := e.Provider(t.Context(), "claude", false)
		data, _ := json.Marshal(p)
		if strings.Contains(string(data), "SECRET") || p["available"] != (i == 2) {
			t.Fatal("redaction or recovery")
		}
	}
}
func TestLocalPages(t *testing.T) {
	c := config(t)
	p := store.Pages{Dir: c.ConfigDir}
	if err := store.WriteJSON(filepath.Join(c.ConfigDir, "api-credit-profiles.json"), row{"openai": store.Binding{Profile: "Chrome/Default", ID: "org", Name: "Org"}}); err != nil {
		t.Fatal(err)
	}
	amount := 0.0
	if _, err := p.Save(store.Reading{Format: store.PageFormat, Source: store.PageSource("openai"), Provider: "openai", Account: "Org", Total: &amount, Currency: "USD", ObservedAt: model.ISO(time.Now().Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	e := New(c, LocalRegistry(c))
	defer e.Close()
	rec := e.Quota(t.Context(), false, true).APICredits.Providers["openai"]
	if rec["status"] != "stale" || rec["total"] != 0.0 || rec["promotional_balance"] != nil || rec["error_class"] != nil {
		t.Fatal("page balance")
	}
}

func TestStaleWhileRevalidate(t *testing.T) {
	c := config(t)
	var calls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{})
	e := testEngine(t, c, "venice", func(ctx context.Context, o Options) (row, error) {
		n := calls.Add(1)
		if n == 2 {
			close(started)
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return row{"available": true, "total_usd": n}, nil
	})
	for range 2 {
		p := e.CachedProvider(t.Context(), "venice")
		if p["total_usd"] != 1.0 || p["stale"] != nil {
			t.Fatal("fresh read")
		}
	}
	e.mu.Lock()
	prior := e.good["venice"]
	prior.saved = prior.saved.Add(-2 * time.Minute)
	e.good["venice"] = prior
	e.mu.Unlock()
	for range 2 {
		p := e.CachedProvider(t.Context(), "venice")
		if p["stale_reason"] != "revalidating" || p["total_usd"] != 1.0 {
			t.Fatal("expected stale reading")
		}
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no revalidation")
	}
	e.mu.Lock()
	f := e.flights["venice"]
	e.mu.Unlock()
	close(gate)
	if f == nil || !f.wait(t.Context(), time.Second) {
		t.Fatal("revalidation failed")
	}
	if p := e.CachedProvider(t.Context(), "venice"); p["total_usd"] != 2.0 || p["stale"] != nil || calls.Load() != 2 {
		t.Fatal("refresh not published")
	}
}

// A brief non-auth Google failure (agy /usage hiccup, sidecar outage,
// degraded payload, timeout) must serve the last good reading marked stale
// instead of flipping to available=false/unknown_error, and must never ask
// for a human. An auth failure still clears the last good reading.
func TestGoogleTransientFallback(t *testing.T) {
	live := func() row {
		return row{"available": true, "observed_at": model.ISO(time.Now()), "summary": row{"quota_state": "live", "remaining_percent": 75}}
	}
	type googleStep struct {
		name  string
		fetch func() (row, error)
		stale bool
	}
	steps := []googleStep{
		{"live", func() (row, error) { return live(), nil }, false},
		{"agy /usage unknown error", func() (row, error) { return nil, errors.New("agy /usage: exit status 1") }, true},
		{"sidecar and cli unavailable", func() (row, error) {
			return nil, &providers.Error{Code: "antigravity app: antigravity_endpoint_unavailable; agy /usage: agy_partial_screen"}
		}, true},
		{"degraded payload", func() (row, error) {
			return row{"available": true, "summary": row{"quota_state": "unavailable", "remaining_percent": nil}}, nil
		}, true},
		{"timeout", func() (row, error) { return failure("google", "network timeout"), nil }, true},
		{"recovered", func() (row, error) { return live(), nil }, false},
	}
	var step atomic.Int32
	e := testEngine(t, config(t), "google", func(context.Context, Options) (row, error) {
		return steps[step.Load()].fetch()
	})
	for i, s := range steps {
		step.Store(int32(i))
		p := e.Quota(t.Context(), false, true).Providers["google"]
		if p["available"] != true || (p["stale"] == true) != s.stale || p["needs_human"] != false || p["error_class"] != nil ||
			obj(p["summary"])["remaining_percent"] != 75.0 {
			t.Fatalf("%s: %v", s.name, p)
		}
		if s.stale && p["stale_reason"] != "probe_error" {
			t.Fatalf("%s: stale_reason %v", s.name, p["stale_reason"])
		}
	}

	// Auth failures are not transient: no stale masking, and the last good
	// reading is dropped so a later probe error cannot resurrect it.
	steps = append(steps,
		googleStep{"auth", func() (row, error) {
			return nil, &providers.Error{Code: "google_auth_expired", Status: 401, Auth: true}
		}, false},
		googleStep{"probe after auth", func() (row, error) { return nil, errors.New("agy /usage: exit status 1") }, false},
	)
	for i := len(steps) - 2; i < len(steps); i++ {
		step.Store(int32(i))
		p := e.Quota(t.Context(), false, true).Providers["google"]
		if p["available"] != false || p["stale"] == true {
			t.Fatalf("%s: %v", steps[i].name, p)
		}
		if steps[i].name == "probe after auth" && (p["error_class"] != "unknown_error" || p["needs_human"] != false || p["error_code"] != probeError) {
			t.Fatalf("%s: %v", steps[i].name, p)
		}
	}
}

// With a fresh menu bar snapshot, a Google probe error uses that real
// observation instead of failing.
func TestGoogleProbeErrorUsesWidget(t *testing.T) {
	c := config(t)
	c.WidgetPath = filepath.Join(c.Home, "widget.json")
	now := time.Now()
	g := row{"observed_at": model.ISO(now), "quota_state": "live", "quota_groups": []any{row{"display_name": "Gemini Models"}},
		"buckets": []any{row{"group_display_name": "Gemini Models", "remaining_percent": 60}}, "summary": row{"remaining_percent": 60, "quota_state": "live"}}
	if err := store.WriteJSON(c.WidgetPath, row{"cached_at": float64(now.Unix()), "google": g}); err != nil {
		t.Fatal(err)
	}
	e := testEngine(t, c, "google", func(context.Context, Options) (row, error) { return nil, errors.New("agy /usage: exit status 1") })
	p := e.Quota(t.Context(), false, true).Providers["google"]
	if p["available"] != true || p["needs_human"] != false || obj(p["summary"])["remaining_percent"] != 60.0 || obj(p["cache"])["status"] != "widget-hit" {
		t.Fatal(p)
	}
}

func writeGoogleWidget(t *testing.T, path string, observed time.Time) {
	t.Helper()
	g := row{"observed_at": model.ISO(observed), "quota_state": "live", "quota_groups": []any{row{"display_name": "Gemini Models"}},
		"buckets": []any{row{"group_display_name": "Gemini Models", "remaining_percent": 60}}, "summary": row{"remaining_percent": 60, "quota_state": "live"}}
	if err := store.WriteJSON(path, row{"cached_at": float64(time.Now().Unix()), "google": g}); err != nil {
		t.Fatal(err)
	}
}

// A Google auth failure keeps its sanitized code (so it asks for a human)
// and a widget observation from before the rejection can never resurrect the
// signed-out account on a later probe error or timeout. A widget observed
// after the rejection is used again.
func TestGoogleAuthRejectionBlocksOlderWidget(t *testing.T) {
	c := config(t)
	c.WidgetPath = filepath.Join(c.Home, "widget.json")
	writeGoogleWidget(t, c.WidgetPath, time.Now().Add(-10*time.Second))
	var fetch atomic.Value
	fetch.Store(func(context.Context) (row, error) {
		return nil, &providers.Error{Code: "google_auth_expired", Status: 401, Auth: true}
	})
	e := testEngine(t, c, "google", func(ctx context.Context, _ Options) (row, error) {
		return fetch.Load().(func(context.Context) (row, error))(ctx)
	})
	p := e.Quota(t.Context(), false, true).Providers["google"]
	if p["available"] != false || p["error_code"] != "google_auth_expired" || p["error_class"] != "auth_expired" || p["needs_human"] != true {
		t.Fatalf("auth failure hidden: %v", p)
	}
	fetch.Store(func(context.Context) (row, error) { return nil, errors.New("agy /usage: exit status 1") })
	if p = e.Quota(t.Context(), false, true).Providers["google"]; p["available"] != false || p["error_code"] != probeError {
		t.Fatalf("older widget resurrected after auth rejection (probe error): %v", p)
	}
	fetch.Store(func(context.Context) (row, error) { return nil, context.DeadlineExceeded })
	if p = e.Quota(t.Context(), false, true).Providers["google"]; p["available"] != false || p["error"] != "network timeout" {
		t.Fatalf("older widget resurrected after auth rejection (deadline): %v", p)
	}
	time.Sleep(5 * time.Millisecond)
	writeGoogleWidget(t, c.WidgetPath, time.Now())
	fetch.Store(func(context.Context) (row, error) { return nil, errors.New("agy /usage: exit status 1") })
	if p = e.Quota(t.Context(), false, true).Providers["google"]; p["available"] != true || obj(p["cache"])["status"] != "widget-hit" {
		t.Fatalf("newer widget rejected: %v", p)
	}
}

// On a cold engine (no last good reading), a Google timeout uses a fresh
// widget observation on both deadline paths: the collector's own
// context.DeadlineExceeded and the aggregate wait expiring in provider().
func TestGoogleDeadlineUsesWidgetColdStart(t *testing.T) {
	widgetHit := func(t *testing.T, label string, p row) {
		t.Helper()
		if p["available"] != true || p["needs_human"] != false || obj(p["cache"])["status"] != "widget-hit" || obj(p["summary"])["remaining_percent"] != 60.0 {
			t.Fatalf("%s: %v", label, p)
		}
	}
	t.Run("collector deadline", func(t *testing.T) {
		c := config(t)
		c.WidgetPath = filepath.Join(c.Home, "widget.json")
		writeGoogleWidget(t, c.WidgetPath, time.Now())
		e := testEngine(t, c, "google", func(context.Context, Options) (row, error) {
			return nil, fmt.Errorf("agy /usage: %w", context.DeadlineExceeded)
		})
		widgetHit(t, "aggregate", e.Quota(t.Context(), false, true).Providers["google"])
		widgetHit(t, "direct", e.Provider(t.Context(), "google", false))
	})
	t.Run("aggregate wait", func(t *testing.T) {
		c := config(t)
		c.WidgetPath = filepath.Join(c.Home, "widget.json")
		c.Deadline = 50 * time.Millisecond
		c.ProviderTimeout = 300 * time.Millisecond
		writeGoogleWidget(t, c.WidgetPath, time.Now())
		var hung atomic.Int32
		e := testEngine(t, c, "google", func(ctx context.Context, _ Options) (row, error) {
			hung.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		widgetHit(t, "aggregate", e.Quota(t.Context(), false, true).Providers["google"])
		widgetHit(t, "cached", e.CachedProvider(t.Context(), "google"))
		widgetHit(t, "direct", e.Provider(t.Context(), "google", false))
		if hung.Load() == 0 {
			t.Fatal("collector not called")
		}
		// The same timeout after an auth rejection newer than the widget fails.
		e.reject("google", time.Now())
		if p := e.Quota(t.Context(), false, true).Providers["google"]; p["available"] != false {
			t.Fatalf("older widget resurrected on aggregate timeout: %v", p)
		}
		if p := e.Provider(t.Context(), "google", false); p["available"] != false || p["error"] != "network timeout" {
			t.Fatalf("older widget resurrected on direct timeout: %v", p)
		}
	})
}

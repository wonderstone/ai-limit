package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func TestSecondsAndDefaultConfig(t *testing.T) {
	const key = "AI_LIMIT_API_AGGREGATE_DEADLINE_SECONDS"
	for raw, want := range map[string]time.Duration{
		"2.5": 2500 * time.Millisecond, "0": 0, "": 8 * time.Second, "abc": 8 * time.Second,
		"-1": 8 * time.Second, "1e10": 8 * time.Second, "NaN": 8 * time.Second, "Inf": 8 * time.Second,
	} {
		t.Setenv(key, raw)
		if got := Seconds("AGGREGATE_DEADLINE_SECONDS", 8); got != want {
			t.Errorf("%q: got %v", raw, got)
		}
	}
	t.Setenv(key, "3")
	t.Setenv("AI_LIMIT_API_WIDGET_BRIDGE_TTL_SECONDS", "bad")
	c := DefaultConfig()
	home, _ := os.UserHomeDir()
	if c.Home != home || c.Deadline != 3*time.Second || c.BridgeTTL != 300*time.Second ||
		c.ProviderTimeout != 5*time.Second || c.CreditsTimeout != 7*time.Second || c.StaleTTL != 900*time.Second ||
		c.EvictAfter != time.Minute || c.CodexTTL != 300*time.Second || c.CodexDiskTTL != time.Hour || c.CacheTTL != 5*time.Second {
		t.Fatalf("default config: %+v", c)
	}
}

func TestEngineDefaultsAndHealth(t *testing.T) {
	home := t.TempDir()
	e := New(Config{Home: home}, Registry{})
	t.Cleanup(e.Close)
	if e.cfg.ConfigDir != store.ConfigDir(home) || e.cfg.WidgetPath != filepath.Join(home, ".ai-limit-menubar-cache.json") ||
		e.cfg.CodexPath != filepath.Join(home, ".cache", "ai-limit", "codex-quota-api-cache.json") ||
		e.cfg.Deadline != 8*time.Second || e.cfg.ProviderTimeout != 5*time.Second || e.cfg.CreditsTimeout != 7*time.Second || e.cfg.EvictAfter != time.Minute {
		t.Fatalf("engine defaults: %+v", e.cfg)
	}
	h := e.Health()
	if h.Status != "ready" || h.Module != model.Module || h.Version != model.Version || h.Build != model.Build || model.Time(h.ObservedAt).IsZero() {
		t.Fatalf("health: %+v", h)
	}
	if h.WidgetBridge.ObservedAt != nil {
		t.Fatal("health reported a missing widget as observed")
	}
	c := config(t)
	c.WidgetPath = filepath.Join(c.Home, "widget.json")
	if err := store.WriteJSON(c.WidgetPath, row{"cached_at": float64(time.Now().UnixMicro()) / 1e6}); err != nil {
		t.Fatal(err)
	}
	e = New(c, Registry{})
	t.Cleanup(e.Close)
	if e.Health().WidgetBridge.ObservedAt == nil {
		t.Fatal("health lost the widget bridge clock")
	}
}

func TestWidgetCreditsFuncAndCollect(t *testing.T) {
	var saw store.Widget
	f := widgetCreditsFunc(func(_ context.Context, w store.Widget) (model.Records, error) {
		saw = w
		return model.Records{"claude": {"status": "ok"}}, nil
	})
	if r, err := f.CollectCredits(t.Context()); err != nil || r["claude"]["status"] != "ok" || saw.Data != nil {
		t.Fatal("widget credits adapter must pass an empty widget")
	}
	w := store.Widget{Data: row{"cached_at": 1.0}}
	if _, err := collectCredits(t.Context(), f, w); err != nil || saw.Data == nil {
		t.Fatal("live credits collector lost the widget")
	}
	boom := errors.New("boom")
	if r, err := collectCredits(t.Context(), CreditsFunc(func(context.Context) (model.Records, error) { return nil, boom }), w); !errors.Is(err, boom) || r != nil {
		t.Fatal("credits error swallowed")
	}
}

func TestStatusActions(t *testing.T) {
	for _, name := range []string{"claude", "codex", "google_flow", "gemini", "google", "grok", "copilot", "cloudflare", "deepseek", "venice", "runninghub"} {
		if a := providerAction(name); a == "" || strings.Contains(a, "账户") {
			t.Errorf("%s has no specific action", name)
		}
	}
	if a := providerAction("other"); !strings.Contains(a, "other") {
		t.Fatal("generic provider action")
	}
	for name, url := range map[string]string{"claude": "platform.claude.com", "openai": "platform.openai.com", "google": "me.developers.google.com"} {
		if a := creditAction(name); !strings.Contains(a, url) {
			t.Errorf("%s credit action: %s", name, a)
		}
	}
	if a := creditAction("deepseek"); a != "刷新 deepseek API 账单页" {
		t.Fatal(a)
	}
	r := row{"status": "stale", "error_code": "auth_unavailable", "error": "expired"}
	annotate("openai", r, true, time.Now())
	if r["needs_human"] != true || !strings.Contains(model.Text(r["human_action"]), "platform.openai.com") {
		t.Fatalf("credit auth failure: %v", r)
	}
}

func TestPublicFailureCodes(t *testing.T) {
	for code, want := range map[string]string{
		"sign_in_required": "Sign-in required", "copilot_missing_credentials": "Sign-in required",
		"session_expired": "session_expired", "timeout": "timeout",
	} {
		p := publicFailure("grok", errors.New(code), nil)
		if p == nil || p["error"] != want || p["error_code"] != code {
			t.Errorf("%s: %v", code, p)
		}
	}
	if p := publicFailure("venice", errors.New("venice_missing_api_key"), nil); p == nil || p["error_code"] != nil || !strings.Contains(model.Text(p["error"]), "Venice") {
		t.Fatalf("missing key: %v", p)
	}
	if publicFailure("grok", errors.New("GET https://x?token=PRIVATE: 500"), nil) != nil {
		t.Fatal("raw error forwarded")
	}
	diag := []any{row{"profile": "Default"}}
	if p := publicFailure("google_flow", errors.New("google_flow_timeout"), row{"profile_diagnostics": diag}); p["profile_diagnostics"] == nil {
		t.Fatal("flow diagnostics dropped")
	}
	if p := publicFailure("grok", errors.New("timeout"), row{"profile_diagnostics": diag}); p["profile_diagnostics"] != nil {
		t.Fatal("non-flow diagnostics forwarded")
	}
}

func TestRunningHubBridge(t *testing.T) {
	now := time.Now()
	fresh := model.ISO(now.Add(-time.Minute))
	widget := func() row {
		return row{"points_expiry_source": "browser live", "points_expiry_observed_at": fresh,
			"point_batches":      []any{row{"remaining": 60.0}, row{"remaining": 40.0}},
			"points_next_expiry": "2027-01-01T00:00:00Z", "points_expiring_next": 60.0}
	}
	merged := func(p row) bool { return p["points_expiry_source"] == "widget-bridge" && p["point_batches"] != nil }
	p := row{"available": true}
	runningHubBridge(widget(), p, now)
	if !merged(p) || p["points_next_expiry"] != "2027-01-01T00:00:00Z" || p["points_expiry_observed_at"] != fresh {
		t.Fatalf("bridge not merged: %v", p)
	}
	p = row{"available": true, "remain_points": 103.0}
	runningHubBridge(widget(), p, now)
	if !merged(p) {
		t.Fatal("within-tolerance batches rejected")
	}
	for name, tc := range map[string]struct {
		edit func(d, p row)
	}{
		"live already":   {func(d, p row) { p["points_expiry_source"] = "browser live" }},
		"widget error":   {func(d, p row) { d["error"] = "x" }},
		"other source":   {func(d, p row) { d["points_expiry_source"] = "cache" }},
		"stale":          {func(d, p row) { d["points_expiry_observed_at"] = model.ISO(now.Add(-time.Hour)) }},
		"future clock":   {func(d, p row) { d["points_expiry_observed_at"] = model.ISO(now.Add(time.Hour)) }},
		"no batches":     {func(d, p row) { d["point_batches"] = []any{} }},
		"negative":       {func(d, p row) { d["point_batches"] = []any{row{"remaining": -1.0}} }},
		"non-number":     {func(d, p row) { d["point_batches"] = []any{row{"remaining": "10"}} }},
		"mismatch":       {func(d, p row) { p["remain_points"] = 500.0 }},
		"bad remain":     {func(d, p row) { p["remain_points"] = "100" }},
		"small mismatch": {func(d, p row) { p["remain_points"] = 111.0 }},
	} {
		d, p := widget(), row{"available": true}
		tc.edit(d, p)
		runningHubBridge(d, p, now)
		if p["points_expiry_source"] == "widget-bridge" {
			t.Errorf("%s: bridge merged", name)
		}
	}
	// Through the engine resolve path only an available row is bridged.
	e := New(config(t), Registry{})
	t.Cleanup(e.Close)
	data := row{"runninghub": widget()}
	if p := e.resolve("runninghub", row{"available": true}, data, now); !merged(p) {
		t.Fatal("resolve skipped RunningHub bridge")
	}
	if p := e.resolve("runninghub", row{"available": false}, data, now); merged(p) {
		t.Fatal("resolve bridged an unavailable reading")
	}
}

func TestClaudeWidget(t *testing.T) {
	now := time.Now()
	reset := model.ISO(now.Add(time.Hour))
	base := func() row {
		return row{"source": "browser", "observed_at": model.ISO(now), "plan": "max", "5h_left": 80.0, "7d_left": 60.0,
			"5h_reset": reset, "7d_reset": reset,
			"weekly_models":         []any{row{"model": "opus", "remaining_percent": 50.0, "reset_time": reset, "raw": "PRIVATE"}},
			"cloud_session_credits": row{"remaining": 3.0, "limit": 5.0, "token": "PRIVATE"}}
	}
	p := claudeWidget(base(), now)
	if p == nil || p["provider"] != "claude" || p["available"] != true || p["plan"] != "max" || p["api_credit"] != nil ||
		obj(p["7d_left_by_model"])["opus"] != 50.0 || len(list(p["weekly_models"])) != 1 ||
		obj(p["cloud_session_credits"])["remaining"] != 3.0 || obj(p["cloud_session_credits"])["token"] != nil ||
		obj(list(p["weekly_models"])[0])["raw"] != nil {
		t.Fatalf("claude widget: %v", p)
	}
	d := base()
	d["plan"], d["weekly_models"], d["cloud_session_credits"] = 5, nil, nil
	if p := claudeWidget(d, now); p == nil || p["plan"] != nil || len(list(p["weekly_models"])) != 0 || p["cloud_session_credits"] != nil {
		t.Fatalf("minimal claude widget: %v", p)
	}
	for name, edit := range map[string]func(row){
		"source":          func(d row) { d["source"] = "web" },
		"error":           func(d row) { d["error"] = "x" },
		"keychain":        func(d row) { d["keychain_locked"] = true },
		"5h percent":      func(d row) { d["5h_left"] = 101.0 },
		"7d missing":      func(d row) { delete(d, "7d_left") },
		"past reset":      func(d row) { d["7d_reset"] = model.ISO(now.Add(-time.Hour)) },
		"models not list": func(d row) { d["weekly_models"] = "opus" },
		"model name":      func(d row) { d["weekly_models"] = []any{row{"model": 1, "remaining_percent": 1.0}} },
		"model percent":   func(d row) { d["weekly_models"] = []any{row{"model": "opus", "remaining_percent": -1.0}} },
		"model reset": func(d row) {
			d["weekly_models"] = []any{row{"model": "opus", "remaining_percent": 1.0, "reset_time": "bad"}}
		},
		"credits type": func(d row) { d["cloud_session_credits"] = "3" },
	} {
		d := base()
		edit(d)
		if p := claudeWidget(d, now); p != nil {
			t.Errorf("%s accepted: %v", name, p)
		}
	}
	// widgetSnapshot uses the 900s Claude window and the projection above.
	data := row{"claude": base()}
	if p := widgetSnapshot("claude", data, "", now); p == nil || obj(p["cache"])["ttl_seconds"] != 900.0 {
		t.Fatalf("claude snapshot: %v", p)
	}
	obj(data["claude"])["observed_at"] = model.ISO(now.Add(-901 * time.Second))
	if widgetSnapshot("claude", data, "", now) != nil {
		t.Fatal("expired claude snapshot served")
	}
}

func TestWidgetSnapshotRejections(t *testing.T) {
	now := time.Now()
	at := model.ISO(now.Add(-time.Minute))
	for name, d := range map[string]row{
		"gemini":      {"observed_at": at, "available": true, "subscription_status": "active", "error": "x"},
		"google_flow": {"observed_at": at, "available": true, "unavailable_reason": "x", "balance_total": 1},
		"codex":       {"observed_at": at, "available": true},
		"grok":        {"observed_at": at, "available": true, "keychain_locked": true},
	} {
		if p := widgetSnapshot(name, row{name: d}, "", now); p != nil {
			t.Errorf("%s accepted: %v", name, p)
		}
	}
	if p := widgetSnapshot("google_flow", row{"google_flow": row{"observed_at": at, "available": true}}, "", now); p != nil {
		t.Fatal("flow without balance accepted")
	}
	if p := widgetSnapshot("gemini", row{"gemini": row{"observed_at": at, "available": true, "subscription_status": "active", "left": 200.0, "buckets": []any{row{"id": "b"}}}}, "", now); p == nil || p["cache_stale"] != false {
		t.Fatalf("gemini bucket-only snapshot: %v", p)
	}
	if get(row{"a": nil}, "a", 1) != nil || get(row{}, "a", 1) != 1 {
		t.Fatal("get")
	}
}

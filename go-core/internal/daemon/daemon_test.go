package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pid")
	if err := store.AtomicWrite(path, []byte(strconv.Itoa(os.Getppid()))); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); !errors.Is(err, ErrRunning) {
		t.Fatal("live PID accepted", err)
	}
	if err := store.AtomicWrite(path, []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Acquire(path); !errors.Is(err, ErrRunning) {
		t.Fatal("lock not exclusive", err)
	}
	if err = store.AtomicWrite(path, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(path); e != nil || string(b) != "replacement" {
		t.Fatal("replacement removed")
	}
}

type fake func(context.Context) model.Quota

func (f fake) Quota(ctx context.Context, allow, fresh bool) model.Quota {
	if allow || !fresh {
		panic("unsafe request")
	}
	return f(ctx)
}
func TestShutdown(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	started := make(chan struct{})
	r := Runner{Home: home, Source: fake(func(ctx context.Context) model.Quota { close(started); <-ctx.Done(); return model.Quota{} })}
	go func() { done <- r.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("missing startup check")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown timeout")
	}
	if _, err := os.Stat(filepath.Join(home, ".ai-limit-daemon.pid")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pid leaked")
	}
}
func TestThresholds(t *testing.T) {
	home := t.TempDir()
	notifications := 0
	providers := model.Records{
		"claude":   {"available": true, "5h_left": 20},
		"codex":    {"available": true, "source": "snapshot", "5h_left": 5},
		"google":   {"available": true, "summary": model.Object{"remaining_percent": 9}},
		"deepseek": {"balances": []any{model.Object{"currency": "CNY", "total_balance": "0"}, model.Object{"currency": "USD", "total_balance": "2"}}},
	}
	r := Runner{Home: home, Source: fake(func(context.Context) model.Quota { return model.Quota{Providers: providers} }), Notify: func(context.Context, string, string) { notifications++ }}
	check := func(n int) {
		t.Helper()
		if err := r.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		if notifications != n {
			t.Fatalf("got %d alerts want %d", notifications, n)
		}
	}
	check(2)
	check(2)
	var s model.DaemonState
	if err := store.ReadJSON(filepath.Join(home, ".ai-limit-daemon-state.json"), 4096, &s); err != nil || s.Codex != nil || s.DeepSeek != "2" {
		t.Fatal("bad state", err)
	}
	providers["codex"]["source"] = "web"
	providers["claude"]["5h_left"] = 10
	providers["deepseek"]["balances"] = []any{model.Object{"currency": "CNY", "total_balance": "0"}}
	check(5)
	check(5)
}

// Fix A: a one-tick transient skip must keep the previous reading, so the
// recovery tick does not re-fire the same CRITICAL alert.
func TestTransientSkipPreservesPrev(t *testing.T) {
	home := t.TempDir()
	var titles []string
	healthy := func() model.Records {
		return model.Records{
			"claude":   {"available": true, "5h_left": 5},
			"codex":    {"available": true, "source": "web", "5h_left": 5},
			"google":   {"available": true, "summary": model.Object{"remaining_percent": 5}},
			"deepseek": {"balances": []any{model.Object{"currency": "CNY", "total_balance": "0"}}},
		}
	}
	providers := healthy()
	r := Runner{Home: home, Source: fake(func(context.Context) model.Quota { return model.Quota{Providers: providers} }),
		Notify: func(_ context.Context, title, _ string) { titles = append(titles, title) }}
	check := func(want int) model.DaemonState {
		t.Helper()
		if err := r.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(titles) != want {
			t.Fatalf("got %d alerts %v want %d", len(titles), titles, want)
		}
		var s model.DaemonState
		if err := store.ReadJSON(filepath.Join(home, ".ai-limit-daemon-state.json"), 4096, &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	check(4)
	flickers := []model.Records{
		{}, // every provider missing
		{
			"claude":   {"available": true, "stale": true, "5h_left": 5},
			"codex":    {"available": true, "source": "snapshot", "5h_left": 5},
			"google":   {"available": false, "error": "collector failed"},
			"deepseek": {"cache_stale": true, "balances": []any{}},
		},
		{
			"claude":   {"available": false},
			"codex":    {"available": true, "source": "web", "5h_left": nil},
			"google":   {"available": true, "summary": model.Object{"remaining_percent": nil}},
			"deepseek": {"error": "network timeout"},
		},
	}
	for i, flicker := range flickers {
		providers = flicker
		s := check(4)
		if s.Claude == nil || *s.Claude != 5 || s.Codex == nil || *s.Codex != 5 || s.Google == nil || *s.Google != 5 || s.DeepSeek != "0" {
			t.Fatalf("flicker %d dropped prev: %+v", i, s)
		}
		providers = healthy()
		check(4)
	}
}

// Fix B: the Antigravity Gemini Models group drives the Google alert; an
// exhausted Claude and GPT group waiting for reset must not raise CRITICAL.
func TestGoogleGeminiGroupAwareness(t *testing.T) {
	groups := []any{
		model.Object{"display_name": "Claude and GPT models", "buckets": []any{
			model.Object{"window": "5h", "remaining_percent": 0, "disabled": false},
			model.Object{"window": "weekly", "remaining_percent": 0, "disabled": false},
		}},
		model.Object{"display_name": "Gemini Models", "buckets": []any{
			model.Object{"window": "5h", "remaining_percent": 90, "disabled": false},
			model.Object{"window": "weekly", "remaining_percent": 75, "disabled": false},
			model.Object{"window": "daily", "remaining_percent": 0, "disabled": true},
		}},
	}
	flat := []any{}
	for _, g := range groups {
		for _, b := range model.List(model.Obj(g)["buckets"]) {
			item := model.Clone(model.Obj(b))
			item["group_display_name"] = model.Obj(g)["display_name"]
			flat = append(flat, item)
		}
	}
	summary := model.Object{"remaining_percent": 0, "quota_state": "live"}
	for _, tc := range []struct {
		name   string
		google model.Object
		alerts int
		want   float64
	}{
		{"groups", model.Object{"available": true, "summary": summary, "groups": groups}, 0, 75},
		{"buckets", model.Object{"available": true, "summary": summary, "buckets": flat}, 0, 75},
		{"summary fallback", model.Object{"available": true, "summary": summary}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			var logged []string
			r := Runner{Home: home, Source: fake(func(context.Context) model.Quota {
				return model.Quota{Providers: model.Records{"google": tc.google}}
			}), Notify: func(_ context.Context, title, body string) { logged = append(logged, title+" "+body) }}
			for range 2 {
				if err := r.Check(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if len(logged) != tc.alerts {
				t.Fatalf("alerts %v want %d", logged, tc.alerts)
			}
			var s model.DaemonState
			if err := store.ReadJSON(filepath.Join(home, ".ai-limit-daemon-state.json"), 4096, &s); err != nil || s.Google == nil || *s.Google != tc.want {
				t.Fatalf("state %+v err %v", s, err)
			}
		})
	}
	low := model.Clone(model.Obj(groups[1]))
	low["buckets"] = []any{model.Object{"remaining_percent": 8}, model.Object{"remaining_percent": 60}}
	if v, metric := googleRemaining(model.Object{"groups": []any{groups[0], low}}); v != 8.0 || metric != googleGeminiMetric {
		t.Fatalf("lowest Gemini bucket = %v", v)
	}
}

// A DeepSeek tick without a parseable balance keeps the positive baseline and
// never fires a false CRITICAL; an explicit 0 still alerts even though the
// API reports is_available=false exactly when the balance is exhausted.
func TestDeepSeekMissingBalanceKeepsBaseline(t *testing.T) {
	home := t.TempDir()
	var titles []string
	var deepseek model.Object
	r := Runner{Home: home, Source: fake(func(context.Context) model.Quota {
		return model.Quota{Providers: model.Records{"deepseek": deepseek}}
	}), Notify: func(_ context.Context, title, _ string) { titles = append(titles, title) }}
	check := func(want int, balance any) {
		t.Helper()
		if err := r.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(titles) != want {
			t.Fatalf("alerts %v want %d", titles, want)
		}
		var s model.DaemonState
		if err := store.ReadJSON(filepath.Join(home, ".ai-limit-daemon-state.json"), 4096, &s); err != nil || s.DeepSeek != balance {
			t.Fatalf("state %+v err %v want %v", s, err, balance)
		}
	}
	deepseek = model.Object{"available": true, "balances": []any{model.Object{"currency": "CNY", "total_balance": "5.00"}}}
	check(0, "5.00")
	for _, flicker := range []model.Object{
		{"available": false},
		{"available": false, "balances": []any{}},
		{"available": true, "balances": []any{}},
		{"available": true, "balances": []any{model.Object{"currency": "CNY", "total_balance": "n/a"}, model.Object{"currency": "USD"}}},
	} {
		deepseek = flicker
		check(0, "5.00")
	}
	deepseek = model.Object{"available": false, "balances": []any{model.Object{"currency": "CNY", "total_balance": "0.00"}}}
	check(1, "0.00")
	check(1, "0.00")
}

// The Google baseline only suppresses an alert on the same metric. A legacy
// state (no metric) holding a summary 0 from the exhausted Claude and GPT
// group must not hide a real Gemini Models CRITICAL after upgrade.
func TestGoogleMetricBaseline(t *testing.T) {
	gemini := func(n float64) model.Object {
		return model.Object{"available": true, "summary": model.Object{"remaining_percent": 0}, "groups": []any{
			model.Object{"display_name": "Gemini Models", "buckets": []any{model.Object{"remaining_percent": n}}},
		}}
	}
	summary := func(n float64) model.Object {
		return model.Object{"available": true, "summary": model.Object{"remaining_percent": n}}
	}
	zero, five := 0.0, 5.0
	for _, tc := range []struct {
		name   string
		prev   model.DaemonState
		google model.Object
		alerts int
		metric string
	}{
		{"legacy summary 0 cannot hide Gemini", model.DaemonState{Google: &zero}, gemini(8), 1, googleGeminiMetric},
		{"summary baseline cannot hide Gemini", model.DaemonState{Google: &zero, GoogleMetric: googleSummaryMetric}, gemini(8), 1, googleGeminiMetric},
		{"Gemini baseline cannot hide summary", model.DaemonState{Google: &five, GoogleMetric: googleGeminiMetric}, summary(8), 1, googleSummaryMetric},
		{"same Gemini metric suppresses", model.DaemonState{Google: &five, GoogleMetric: googleGeminiMetric}, gemini(8), 0, googleGeminiMetric},
		{"legacy baseline seeds summary", model.DaemonState{Google: &five}, summary(8), 0, googleSummaryMetric},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".ai-limit-daemon-state.json")
			if err := store.WriteJSON(path, tc.prev); err != nil {
				t.Fatal(err)
			}
			google := tc.google
			var titles []string
			r := Runner{Home: home, Source: fake(func(context.Context) model.Quota {
				return model.Quota{Providers: model.Records{"google": google}}
			}), Notify: func(_ context.Context, title, _ string) { titles = append(titles, title) }}
			state := func() model.DaemonState {
				t.Helper()
				if err := r.Check(t.Context()); err != nil {
					t.Fatal(err)
				}
				var s model.DaemonState
				if err := store.ReadJSON(path, 4096, &s); err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := state()
			if len(titles) != tc.alerts || s.Google == nil || *s.Google != 8 || s.GoogleMetric != tc.metric {
				t.Fatalf("alerts %v state %+v", titles, s)
			}
			// A skipped tick carries both the value and its metric.
			google = model.Object{"available": false, "error": "collector failed"}
			if s = state(); s.Google == nil || *s.Google != 8 || s.GoogleMetric != tc.metric {
				t.Fatalf("carry dropped metric: %+v", s)
			}
			google = tc.google
			if state(); len(titles) != tc.alerts {
				t.Fatalf("re-fired after carry: %v", titles)
			}
		})
	}
}

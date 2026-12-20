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
	if v := googleRemaining(model.Object{"groups": []any{groups[0], low}}); v != 8.0 {
		t.Fatalf("lowest Gemini bucket = %v", v)
	}
}

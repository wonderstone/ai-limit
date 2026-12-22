package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// settleGoroutines waits until the goroutine count drops back to the
// baseline, so a leaked probe, timer or flight fails the test.
func settleGoroutines(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			t.Fatalf("goroutine leak: %d > %d\n%s", runtime.NumGoroutine(), baseline, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stressRegistry returns collectors that alternate good readings, transient
// failures, auth errors and slow probes that honor ctx.
func stressRegistry(calls *atomic.Int64) Registry {
	reset := func() string { return model.ISO(time.Now().Add(time.Hour)) }
	return Registry{
		Providers: map[string]ProviderCollector{
			"codex": ProviderFunc(func(ctx context.Context, o Options) (row, error) {
				if calls.Add(1)%4 == 0 {
					return failure("codex", "network timeout"), nil
				}
				return row{"source": "web", "available": true, "5h_left": 50.0, "5h_reset": reset(), "7d_left": 40.0, "7d_reset": reset()}, nil
			}),
			"grok": ProviderFunc(func(ctx context.Context, o Options) (row, error) {
				if calls.Add(1)%5 == 0 {
					return nil, &providers.Error{Code: "grok_session_expired", Auth: true}
				}
				return row{"available": true, "summary": row{"remaining_percent": 70.0, "reset_time": reset()}}, nil
			}),
			"google": ProviderFunc(func(ctx context.Context, o Options) (row, error) {
				select {
				case <-time.After(time.Duration(calls.Add(1)%3) * 5 * time.Millisecond):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return row{"available": true, "summary": row{"quota_state": "live", "remaining_percent": 10.0}}, nil
			}),
			"google_flow": ProviderFunc(func(ctx context.Context, o Options) (row, error) {
				if calls.Add(1)%2 == 0 {
					return row{"available": false, "error": "session expired", "error_code": "auth_expired"}, nil
				}
				return row{"available": true, "balance_total": 5.0}, nil
			}),
			"venice": ProviderFunc(func(context.Context, Options) (row, error) { return nil, nil }),
		},
		Credits: CreditsFunc(func(ctx context.Context) (model.Records, error) {
			at := model.ISO(time.Now())
			return model.Records{"claude": {"provider": "claude", "status": "ok", "observed_at": at, "checked_at": at, "total": 1.0}}, nil
		}),
	}
}

// Hammer every public Engine entry point while a menu bridge keeps
// republishing the widget file the engine reads. Callers also mutate their
// result trees; no caller may observe another caller's mutation.
func TestEngineAndBridgeConcurrentRace(t *testing.T) {
	baseline := runtime.NumGoroutine()
	c := config(t)
	c.CacheTTL = 15 * time.Millisecond
	c.EvictAfter = 50 * time.Millisecond
	c.WidgetPath = filepath.Join(c.Home, "widget.json")
	var calls atomic.Int64
	e := New(c, stressRegistry(&calls))

	observed := model.ISO(time.Now().Add(-30 * time.Second))
	b := stubBridge(t, map[string]ProviderCollector{
		"claude": ProviderFunc(func(context.Context, Options) (row, error) {
			return row{"source": "browser", "available": true, "observed_at": observed, "5h_left": 80.0, "7d_left": 60.0}, nil
		}),
		"google": ProviderFunc(func(context.Context, Options) (row, error) {
			return row{"available": true, "observed_at": observed, "quota_state": "live",
				"quota_groups": []any{row{"group_id": "g"}}, "buckets": []any{row{"bucket_id": "b"}}}, nil
		}),
	}, nil)
	b.path = c.WidgetPath

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var leaked atomic.Int64
	for w := range 12 {
		wg.Go(func() {
			for i := range 30 {
				switch (w + i) % 6 {
				case 0, 1:
					q := e.Quota(ctx, i%2 == 0, (w+i)%3 == 0)
					for _, p := range q.Providers {
						if p["mutated"] != nil {
							leaked.Add(1)
						}
						p["mutated"] = w
					}
					for _, r := range q.APICredits.Providers {
						r["mutated"] = w
					}
				case 2:
					if h := e.Health(); h.Status != "ready" {
						leaked.Add(1)
					}
				case 3:
					p := e.Provider(ctx, []string{"codex", "grok", "google", "google_flow"}[i%4], i%2 == 0)
					p["mutated"] = w
				case 4:
					if p := e.CachedProvider(ctx, "google"); p != nil {
						if p["mutated"] != nil {
							leaked.Add(1)
						}
						p["mutated"] = w
					}
				case 5:
					if err := b.Refresh(ctx, MenuInput{Profiles: []MenuProfile{{Profile: "Chrome/Default"}}}); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	wg.Wait()
	if leaked.Load() != 0 {
		t.Fatalf("%d results shared a mutable tree across callers", leaked.Load())
	}
	if calls.Load() == 0 {
		t.Fatal("collectors never ran")
	}
	if w := store.ReadWidget(c.WidgetPath, time.Now(), 300*time.Second); obj(w.Data["claude"])["5h_left"] != 80.0 {
		t.Fatal("concurrent bridge publish corrupted the widget file")
	}
	e.Close()
	settleGoroutines(t, baseline)
}

// Concurrent Refresh calls on one bridge must serialize: each collector run
// sees exactly the input of the Refresh that started it.
func TestMenuBridgeConcurrentRefreshRace(t *testing.T) {
	baseline := runtime.NumGoroutine()
	var mismatched atomic.Int64
	var b *MenuBridge
	b = stubBridge(t, map[string]ProviderCollector{
		"grok": ProviderFunc(func(context.Context, Options) (row, error) {
			s, _ := b.sessions("grok.com")
			if len(s) != 1 {
				mismatched.Add(1)
				return nil, nil
			}
			time.Sleep(time.Millisecond)
			if s2, _ := b.sessions("grok.com"); len(s2) != 1 || s2[0].Cookie != s[0].Cookie {
				mismatched.Add(1)
			}
			return row{"available": true, "observed_at": model.ISO(time.Now()), "summary": row{"remaining_percent": 50.0}}, nil
		}),
	}, nil)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 10 {
				in := MenuInput{Profiles: []MenuProfile{{Profile: "Chrome/Default", Headers: map[string]string{"grok.com": fmt.Sprintf("sso=%d-%d", w, i)}}}}
				if err := b.Refresh(t.Context(), in); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if mismatched.Load() != 0 {
		t.Fatalf("%d collector runs saw another Refresh's private input", mismatched.Load())
	}
	if b.input.Profiles != nil {
		t.Fatal("private input outlived Refresh")
	}
	settleGoroutines(t, baseline)
}

// A probe that never returns on its own is released by Engine.Close.
func TestEngineCloseReleasesHungProbes(t *testing.T) {
	baseline := runtime.NumGoroutine()
	c := config(t)
	c.Deadline = 30 * time.Millisecond
	c.ProviderTimeout = time.Hour
	started := make(chan struct{}, 64)
	e := New(c, Registry{Providers: map[string]ProviderCollector{
		"codex": ProviderFunc(func(ctx context.Context, _ Options) (row, error) {
			started <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}),
	}})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			q := e.Quota(t.Context(), i%2 == 0, true)
			if p := q.Providers["codex"]; p["available"] != false {
				t.Errorf("hung probe reported available: %v", p)
			}
		})
	}
	wg.Wait()
	<-started
	e.Close()
	settleGoroutines(t, baseline)
}

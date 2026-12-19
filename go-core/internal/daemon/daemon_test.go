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

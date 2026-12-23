package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/daemon"
)

// notified counts desktop notifications the worker tried to send. TestMain
// swaps the real osascript notifier out so no test (including the signal
// child process) can raise a live OS notification.
var notified atomic.Int64

func TestMain(m *testing.M) {
	notify = func(context.Context, string, string) { notified.Add(1) }
	os.Exit(m.Run())
}

// isolate points every home-derived path at a fresh temp dir.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("AI_LIMIT_LANG", "en")
	t.Setenv("AI_LIMIT_API_HOST", "127.0.0.1")
	t.Setenv("AI_LIMIT_API_PORT", "0")
	return home
}

func noListen(t *testing.T) func(string, string) (net.Listener, error) {
	return func(string, string) (net.Listener, error) {
		t.Error("listen called for rejected input")
		return nil, errors.New("unexpected listen")
	}
}

// loopback opens a real 127.0.0.1 listener and hands it back to the test.
func loopback(got chan<- net.Listener) func(string, string) (net.Listener, error) {
	return func(network, address string) (net.Listener, error) {
		l, err := net.Listen(network, address)
		if err == nil {
			got <- l
		}
		return l, err
	}
}

// settle waits for goroutines started by the test to exit.
func settle(t *testing.T, base int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > base {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutines leaked: %d > %d\n%s", runtime.NumGoroutine(), base, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestServeRejectsInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name, port string
		args       []string
		want       string
		is         error
	}{
		{name: "bad env port", port: "abc", want: "invalid port"},
		{name: "non-loopback host", port: "0", args: []string{"--host", "0.0.0.0"}},
		{name: "extra positional", port: "0", args: []string{"extra"}, want: "invalid arguments"},
		{name: "zero interval", port: "0", args: []string{"--interval", "0"}, want: "invalid arguments"},
		{name: "negative interval", port: "0", args: []string{"--interval", "-1s"}, want: "invalid arguments"},
		{name: "unknown flag", port: "0", args: []string{"--bogus"}, want: "flag provided but not defined"},
		{name: "help", port: "0", args: []string{"--help"}, is: flag.ErrHelp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			t.Setenv("AI_LIMIT_API_PORT", tc.port)
			err := serve(t.Context(), tc.args, noListen(t))
			switch {
			case err == nil:
				t.Fatal("accepted")
			case tc.is != nil && !errors.Is(err, tc.is):
				t.Fatalf("err = %v, want %v", err, tc.is)
			case tc.want != "" && !strings.Contains(err.Error(), tc.want):
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestServeMissingHome(t *testing.T) {
	isolate(t)
	t.Setenv("HOME", "")
	err := serve(t.Context(), []string{"--shadow", "--local-only"}, noListen(t))
	if err == nil || err.Error() != "home directory unavailable" {
		t.Fatalf("err = %v", err)
	}
}

func TestServeListenError(t *testing.T) {
	isolate(t)
	boom := errors.New("listen boom")
	err := serve(t.Context(), []string{"--shadow", "--local-only"}, func(network, address string) (net.Listener, error) {
		if network != "tcp" || address != "127.0.0.1:0" {
			t.Errorf("listen(%q, %q)", network, address)
		}
		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestServeShadowLoopbackHealth(t *testing.T) {
	home := isolate(t)
	base := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got := make(chan net.Listener, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, []string{"--shadow", "--local-only"}, loopback(got)) }()
	var l net.Listener
	select {
	case l = <-got:
	case err := <-done:
		t.Fatalf("serve exited early: %v", err)
	}
	addr := l.Addr().(*net.TCPAddr)
	if !addr.IP.IsLoopback() || addr.Port == 0 {
		t.Fatalf("addr = %v", addr)
	}
	tr := &http.Transport{DisableKeepAlives: true}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	res, err := client.Get("http://" + addr.String() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	tr.CloseIdleConnections()
	if res.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("health = %d %q", res.StatusCode, body)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if c, err := net.DialTimeout("tcp", addr.String(), time.Second); err == nil {
		c.Close()
		t.Fatal("listener still open after shutdown")
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatalf("shadow wrote to home: %v %v", files, err)
	}
	settle(t, base)
}

func TestServeWorkerAlreadyRunning(t *testing.T) {
	home := isolate(t)
	lock, err := daemon.Acquire(filepath.Join(home, ".ai-limit-daemon.pid"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	base := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got := make(chan net.Listener, 1)
	err = serve(ctx, []string{"--local-only"}, loopback(got))
	if !errors.Is(err, daemon.ErrRunning) {
		t.Fatalf("err = %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("serve waited for the context instead of the worker")
	}
	l := <-got
	if c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second); err == nil {
		c.Close()
		t.Fatal("listener leaked")
	}
	settle(t, base)
}

func TestServeWorkerCancel(t *testing.T) {
	home := isolate(t)
	before := notified.Load()
	base := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"--local-only"}, func(string, string) (net.Listener, error) {
			return &idleListener{closed: make(chan struct{})}, nil
		})
	}()
	state := filepath.Join(home, ".ai-limit-daemon-state.json")
	for {
		if _, err := os.Stat(state); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("serve exited early: %v", err)
		case <-ctx.Done():
			t.Fatal("worker did not complete first refresh")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ai-limit-daemon.pid")); !os.IsNotExist(err) {
		t.Fatal("PID file leaked")
	}
	if notified.Load() != before {
		t.Fatal("empty home raised a notification")
	}
	settle(t, base)
}

// failingListener reports a permanent Accept error, so srv.Serve returns at once.
type failingListener struct {
	idleListener
	err error
}

func (l *failingListener) Accept() (net.Conn, error) { return nil, l.err }

func TestServeAPIError(t *testing.T) {
	isolate(t)
	base := runtime.NumGoroutine()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	boom := errors.New("accept boom")
	l := &failingListener{idleListener{closed: make(chan struct{})}, boom}
	err := serve(ctx, []string{"--shadow", "--local-only"}, func(string, string) (net.Listener, error) { return l, nil })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("serve waited for the context instead of the API error")
	}
	settle(t, base)
}

func TestExitCode(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		isolate(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var stderr bytes.Buffer
		if code := exitCode(ctx, []string{"--shadow", "--local-only"}, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("code = %d stderr = %q", code, stderr.String())
		}
	})
	t.Run("help", func(t *testing.T) {
		isolate(t)
		var stderr bytes.Buffer
		if code := exitCode(t.Context(), []string{"--help"}, &stderr); code != 0 || stderr.Len() != 0 {
			t.Fatalf("code = %d stderr = %q", code, stderr.String())
		}
	})
	t.Run("error", func(t *testing.T) {
		isolate(t)
		var stderr bytes.Buffer
		if code := exitCode(t.Context(), []string{"--interval", "0"}, &stderr); code != 1 || stderr.String() != "ai-limitd: invalid arguments\n" {
			t.Fatalf("code = %d stderr = %q", code, stderr.String())
		}
	})
	t.Run("already running", func(t *testing.T) {
		home := isolate(t)
		lock, err := daemon.Acquire(filepath.Join(home, ".ai-limit-daemon.pid"))
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var stderr bytes.Buffer
		if code := exitCode(ctx, []string{"--local-only"}, &stderr); code != 0 || stderr.String() != daemon.ErrRunning.Error()+"\n" {
			t.Fatalf("code = %d stderr = %q", code, stderr.String())
		}
	})
}

func TestSignalContextStop(t *testing.T) {
	ctx, stop := signalContext()
	if ctx.Err() != nil {
		t.Fatal("signal context done before any signal")
	}
	stop()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel the signal context")
	}
}

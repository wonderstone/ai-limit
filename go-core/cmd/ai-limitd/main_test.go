package main

import (
	"context"
	"errors"
	"flag"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestFlags(t *testing.T) {
	t.Setenv("AI_LIMIT_API_PORT", "17655")
	for _, args := range [][]string{{"--port", "65536"}, {"--host", "0.0.0.0"}, {"--interval", "0"}} {
		if run(t.Context(), args) == nil {
			t.Error("invalid flags accepted")
		}
	}
	if !errors.Is(run(t.Context(), []string{"--help"}), flag.ErrHelp) {
		t.Fatal("help")
	}
}

// An idle listener keeps the real HTTP server in Accept without needing
// a local port. Deliver signals only to a process created by this test.
type idleListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *idleListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l *idleListener) Close() error              { l.once.Do(func() { close(l.closed) }); return nil }
func (l *idleListener) Addr() net.Addr            { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func TestSignals(t *testing.T) {
	if os.Getenv("AILIMIT_SIGNAL_CHILD") == "1" {
		ctx, cancel := signalContext()
		defer cancel()
		err := serve(ctx, []string{"--host", "127.0.0.1", "--port", "0"}, func(string, string) (net.Listener, error) { return &idleListener{closed: make(chan struct{})}, nil })
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignals$")
			cmd.Env = append(os.Environ(), "AILIMIT_SIGNAL_CHILD=1", "HOME="+home, "XDG_CONFIG_HOME="+home, "AI_LIMIT_API_PORT=0")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(home, ".ai-limit-daemon-state.json")
			for {
				if _, err := os.Stat(state); err == nil {
					break
				}
				select {
				case <-ctx.Done():
					_ = cmd.Wait()
					t.Fatal("daemon did not complete first refresh")
				case <-time.After(10 * time.Millisecond):
				}
			}
			if err := cmd.Process.Signal(sig); err != nil {
				cancel()
				_ = cmd.Wait()
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(home, ".ai-limit-daemon.pid")); !os.IsNotExist(err) {
				t.Fatal("PID leaked")
			}
		})
	}
}

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"net/http"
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
		err := serve(ctx, []string{"--local-only", "--host", "127.0.0.1", "--port", "0"}, func(string, string) (net.Listener, error) { return &idleListener{closed: make(chan struct{})}, nil })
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

// Simulate a loopback peer without opening a port. Exercise the actual HTTP
// server and its shutdown path with no background worker.
type localConn struct{ net.Conn }

func (localConn) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

type singleListener struct {
	*idleListener
	conn net.Conn
}

func (l *singleListener) Accept() (net.Conn, error) {
	if l.conn == nil {
		return l.idleListener.Accept()
	}
	c := l.conn
	l.conn = nil
	return localConn{c}, nil
}

func TestShadow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("AI_LIMIT_LANG", "en")
	t.Setenv("AI_LIMIT_API_PORT", "0")
	t.Setenv("AI_LIMIT_API_HOST", "127.0.0.1")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(4 * time.Second))
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{"--shadow"}, func(string, string) (net.Listener, error) {
			return &singleListener{&idleListener{closed: make(chan struct{})}, server}, nil
		})
	}()
	req, _ := http.NewRequest("GET", "http://127.0.0.1/quota/claude", nil)
	req.Close = true
	if err := req.Write(client); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(client), req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var p map[string]any
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&p) != nil || p["error_class"] != "not_logged_in" {
		t.Fatal("shadow did not serve live missing-auth response")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal("shadow wrote daemon state")
	}
}

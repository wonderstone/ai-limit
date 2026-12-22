package server

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func TestAddress(t *testing.T) {
	for _, tc := range []struct {
		host string
		port int
		want string
	}{
		{"127.0.0.1", 17655, "127.0.0.1:17655"},
		{"LOCALHOST", 0, "127.0.0.1:0"},
		{"::1", 65535, "[::1]:65535"},
		{"127.8.9.10", 1, "127.8.9.10:1"},
	} {
		if got, err := Address(tc.host, tc.port); err != nil || got != tc.want {
			t.Errorf("%s:%d: %q %v", tc.host, tc.port, got, err)
		}
	}
	for _, tc := range []struct {
		host string
		port int
	}{{"0.0.0.0", 1}, {"::", 1}, {"", 1}, {"example.com", 1}, {"192.168.1.1", 1}, {"127.0.0.1", -1}, {"127.0.0.1", 65536}, {"localhost", 70000}} {
		if got, err := Address(tc.host, tc.port); err == nil || got != "" {
			t.Errorf("%s:%d accepted as %q", tc.host, tc.port, got)
		}
	}
}

func TestNewServerTimeouts(t *testing.T) {
	h := setup(t)
	for raw, want := range map[string]time.Duration{"": 15 * time.Second, "0": 15 * time.Second, "bad": 15 * time.Second, "2.5": 2500 * time.Millisecond} {
		t.Setenv("AI_LIMIT_API_SOCKET_TIMEOUT_SECONDS", raw)
		s := New(h.Engine)
		if s.ReadTimeout != want || s.ReadHeaderTimeout != want || s.WriteTimeout != want || s.IdleTimeout != want ||
			s.MaxHeaderBytes != 64<<10 || s.ErrorLog == nil || s.Addr != "" {
			t.Errorf("%q: %+v", raw, s)
		}
		if hh, ok := s.Handler.(Handler); !ok || hh.Engine != h.Engine {
			t.Fatal("server lost its engine handler")
		}
	}
}

// Serve the real *http.Server from New on an ephemeral loopback port.
func TestNewServerServesLoopback(t *testing.T) {
	addr, err := Address("localhost", 0)
	if err != nil {
		t.Fatal(err)
	}
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp4", addr)
	if err != nil {
		t.Skipf("loopback bind unavailable: %v", err)
	}
	s := New(setup(t).Engine)
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	resp, err := http.Get("http://" + l.Addr().String() + "/health")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"status": "ready"`) || resp.Header.Get("Server") != serverHeader {
		t.Fatalf("health over New(): %d %s", resp.StatusCode, b)
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != http.ErrServerClosed {
		t.Fatal(err)
	}
}

func TestFlag(t *testing.T) {
	for raw, want := range map[string]bool{
		"x=1": true, "x=%20TRUE%20": true, "x=on": true, "x=yes": true, "x=0": false, "x=no": false, "x=": false,
		"x=&x=1": true, "x=&x=": false, "x=0&x=1": false, "y=1": false, "": false,
	} {
		v, _ := url.ParseQuery(raw)
		if got := Flag(v, "x"); got != want {
			t.Errorf("%q: got %v", raw, got)
		}
	}
}

func TestLoopbackEdges(t *testing.T) {
	h := setup(t)
	for _, tc := range []struct {
		host, peer string
		status     int
	}{
		{"[::1]:17655", "[::1]:5000", 200},
		{"localhost", "127.0.0.1:5000", 200},
		{"127.0.0.2", "127.0.0.3:1", 200},
		{"[::1]", "192.0.2.1:1", 403},
		{"0.0.0.0", "127.0.0.1:1", 403},
		{"localhost.example.com", "127.0.0.1:1", 403},
		{"127.0.0.1", "garbage", 403},
	} {
		r := httptest.NewRequest("GET", "http://x/health", nil)
		r.Host, r.RemoteAddr = tc.host, tc.peer
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Server") != serverHeader {
			t.Errorf("host %s peer %s: %d", tc.host, tc.peer, w.Code)
		}
		if tc.status == 403 && !strings.Contains(w.Body.String(), `"forbidden"`) {
			t.Error("forbidden body")
		}
	}
	// A rejected peer is refused before the method check.
	r := httptest.NewRequest("POST", "http://127.0.0.1/quota", nil)
	r.RemoteAddr = "192.0.2.1:1"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("remote POST not forbidden")
	}
	// Method names are HTML-escaped in the 501 page.
	r = httptest.NewRequest("GET", "http://127.0.0.1/quota", nil)
	r.Method, r.RemoteAddr = "<X>", "127.0.0.1:1"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 501 || strings.Contains(w.Body.String(), "<X>") || !strings.Contains(w.Body.String(), "&lt;X&gt;") || w.Header().Get("Connection") != "close" {
		t.Fatalf("unsafe 501 page: %s", w.Body.String())
	}
	// Path parameters on the last segment are ignored, as in urlparse.
	r = httptest.NewRequest("GET", "http://127.0.0.1/v1/quota/codex;p=1", nil)
	r.RemoteAddr = "127.0.0.1:1"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"provider": "codex"`) {
		t.Fatalf("path parameters: %d %s", w.Code, w.Body.String())
	}
}

// The engine already rejects a collector payload that cannot be cloned or
// serialized, so the route stays a 200 with a sanitized failure. writeJSON
// still has its own defense: a fixed 500 body, never a partial response.
func TestSerializationFailure(t *testing.T) {
	w := httptest.NewRecorder()
	writeJSON(w, 200, model.Object{"bad": math.Inf(1)})
	if w.Code != 500 || w.Body.String() != `{"error":"serialization_failed"}` || w.Header().Get("Content-Length") != "32" ||
		w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("serialization failure: %d %q", w.Code, w.Body.String())
	}

	cfg := engine.DefaultConfig()
	cfg.Home = t.TempDir()
	cfg.ConfigDir = cfg.Home
	e := engine.New(cfg, engine.Registry{Providers: map[string]engine.ProviderCollector{
		"codex": engine.ProviderFunc(func(context.Context, engine.Options) (model.Object, error) {
			return model.Object{"available": true, "bad": math.NaN()}, nil
		}),
	}})
	t.Cleanup(e.Close)
	r := httptest.NewRequest("GET", "http://127.0.0.1/v1/quota/codex", nil)
	r.RemoteAddr = "127.0.0.1:1"
	w = httptest.NewRecorder()
	Handler{e}.ServeHTTP(w, r)
	var p model.Object
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p["available"] != false || p["error"] != "invalid collector payload" {
		t.Fatalf("NaN payload not sanitized: %d %q", w.Code, w.Body.String())
	}
}

// Hammer every route over real HTTP while the widget bridge file is being
// atomically rewritten, then require all server and engine goroutines to exit.
func TestConcurrentHTTPRace(t *testing.T) {
	baseline := runtime.NumGoroutine()
	cfg := engine.DefaultConfig()
	cfg.Home = t.TempDir()
	cfg.ConfigDir = cfg.Home
	cfg.CacheTTL = 10 * time.Millisecond
	cfg.EvictAfter = 50 * time.Millisecond
	cfg.WidgetPath = filepath.Join(cfg.Home, "widget.json")
	var calls atomic.Int64
	reg := engine.Registry{Providers: map[string]engine.ProviderCollector{}, Credits: engine.CreditsFunc(func(context.Context) (model.Records, error) {
		return model.Records{"claude": {"provider": "claude", "status": "ok", "observed_at": model.ISO(time.Now()), "total": 1.0}}, nil
	})}
	for _, name := range strings.Fields("claude codex copilot grok venice runninghub cloudflare google_flow") {
		reg.Providers[name] = engine.ProviderFunc(func(ctx context.Context, o engine.Options) (model.Object, error) {
			if calls.Add(1)%3 == 0 {
				return model.Object{"available": false, "error": "network timeout"}, nil
			}
			return model.Object{"available": true, "remaining_percent": 50.0}, nil
		})
	}
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback bind unavailable: %v", err)
	}
	probe.Close()
	e := engine.New(cfg, reg)
	srv := httptest.NewServer(Handler{e})
	base, client := srv.URL, srv.Client()
	client.Timeout = 10 * time.Second

	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = store.WriteJSON(cfg.WidgetPath, model.Object{"cached_at": float64(time.Now().UnixMicro()) / 1e6, "n": i})
			time.Sleep(time.Millisecond)
		}
	})
	paths := []string{"/health", "/v1/quota", "/v1/quota?fresh=1", "/quota?allow_app_server=1", "/v1/quota/codex?allow_app_server=1",
		"/quota/google-flow", "/v1/quota/grok", "/page-sync", "/nope"}
	var wg sync.WaitGroup
	var failures atomic.Int64
	for w := range 16 {
		wg.Go(func() {
			for i := range 20 {
				path := paths[(w+i)%len(paths)]
				resp, err := client.Get(base + path)
				if err != nil {
					failures.Add(1)
					continue
				}
				b, err := io.ReadAll(resp.Body)
				resp.Body.Close()
				want := 200
				if path == "/nope" {
					want = 404
				}
				if err != nil || resp.StatusCode != want || int64(len(b)) != resp.ContentLength {
					failures.Add(1)
					continue
				}
				if path != "/page-sync" && !json.Valid(b) {
					failures.Add(1)
				}
			}
		})
	}
	wg.Wait()
	close(stop)
	writer.Wait()
	if failures.Load() != 0 {
		t.Fatalf("%d concurrent requests failed", failures.Load())
	}
	srv.Close() // also closes the client's idle connections
	e.Close()
	settle := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(settle) {
			buf := make([]byte, 1<<20)
			t.Fatalf("goroutine leak: %d > %d\n%s", runtime.NumGoroutine(), baseline, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

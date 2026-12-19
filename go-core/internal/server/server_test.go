package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/parity"
)

func setup(t *testing.T) Handler {
	t.Helper()
	cfg := engine.DefaultConfig()
	cfg.Home = t.TempDir()
	cfg.ConfigDir = cfg.Home
	reg := engine.Registry{Providers: map[string]engine.ProviderCollector{}, Credits: engine.CreditsFunc(func(context.Context) (model.Records, error) { return model.Records{}, nil })}
	for _, name := range strings.Fields("claude codex copilot grok venice runninghub cloudflare google_flow") {
		reg.Providers[name] = engine.ProviderFunc(func(ctx context.Context, o engine.Options) (model.Object, error) {
			return model.Object{"available": true, "allow_app_server": o.AllowAppServer}, nil
		})
	}
	e := engine.New(cfg, reg)
	t.Cleanup(e.Close)
	return Handler{e}
}
func TestHTTP(t *testing.T) {
	h := setup(t)
	base, client := testClient(t, h)
	client.Timeout = 3 * time.Second
	check := func(t *testing.T, method, path string, status int) model.Object {
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", "https://example.invalid")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status || resp.ContentLength != int64(len(b)) || resp.Header.Get("Server") != serverHeader || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("unexpected status or headers on %s (%d)", path, resp.StatusCode)
		}
		if path == "/page-sync" || status == 501 {
			if resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatal("missing html")
			}
			if path == "/page-sync" && (resp.Header.Get("Referrer-Policy") != "no-referrer" || string(b) != page) {
				t.Fatal("page mismatch")
			}
			return nil
		}
		if resp.Header.Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatal("wrong media type")
		}
		var v model.Object
		if err = json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if p := check(t, "GET", "/health", 200); p["version"] != model.Version || p["build"] != model.Build || p["status"] != "ready" {
		t.Fatal("health")
	}
	check(t, "GET", "/page-sync", 200)
	for _, root := range []string{"/quota", "/v1/quota"} {
		for _, name := range strings.Fields("claude codex copilot grok venice runninghub cloudflare google-flow") {
			t.Run(root+"/"+name, func(t *testing.T) {
				p := check(t, "GET", root+"/"+name+"?allow_app_server=YES", 200)
				if p["provider"] != strings.ReplaceAll(name, "-", "_") || p["allow_app_server"] != (name == "codex") || p["needs_human"] != false {
					t.Fatal("provider mismatch")
				}
			})
		}
		if check(t, "GET", root+"?fresh=on", 200)["cache_hit"] != false || check(t, "GET", root, 200)["cache_hit"] != true {
			t.Fatal("cache semantics")
		}
	}
	for _, path := range []string{"/api/quota", "/quota/", "/v1/quota/google_flow", "/quota/deepseek", "/v1/quota/google", "/quota/gemini", "/v1/quota/api_credits", "/quota/%63odex"} {
		p := check(t, "GET", path+"?x=y", 404)
		if p["path"] != path || p["error"] != "not_found" || len(p) != 2 {
			t.Fatal(path)
		}
	}
	for _, method := range []string{"POST", "OPTIONS", "PUT", "DELETE"} {
		check(t, method, "/quota", 501)
	}
}
func TestGuard(t *testing.T) {
	if _, e := Address("0.0.0.0", 17655); e == nil {
		t.Fatal("nonlocal binding allowed")
	}
	h := setup(t)
	for _, s := range []struct{ host, addr string }{{"example.net", "127.0.0.1:1"}, {"localhost", "192.0.2.1:1"}} {
		r := httptest.NewRequest("GET", "http://"+s.host+"/health", nil)
		r.RemoteAddr = s.addr
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("expected rejection")
		}
	}
}
func TestReference(t *testing.T) {
	h := setup(t)
	path := "/api/quota"
	err := parity.Check(t.Context(), h, path, 404, []byte(fmt.Sprintf(`{"path":%q,"error":"not_found"}`, path)), 0)
	if err != nil {
		t.Fatal(err)
	}
	b, e := os.ReadFile("../../../ai_limit/page_sync.html")
	if e == nil && string(b) != page {
		t.Fatal("embedded page drift")
	}
}

// Some CI sandboxes prohibit even a loopback bind. Keep the wire-level
// assertions identical, including real net/http framing and parsing.
func testClient(t *testing.T, h Handler) (string, *http.Client) {
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	if err == nil {
		probe.Close()
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return s.URL, s.Client()
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	t.Log("loopback bind denied, running HTTP over net.Pipe")
	l := &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
	srv := New(h.Engine)
	tr := &http.Transport{DialContext: l.dial}
	go srv.Serve(l)
	t.Cleanup(func() { tr.CloseIdleConnections(); srv.Close() })
	return "http://127.0.0.1", &http.Client{Transport: tr}
}

type localConn struct{ net.Conn }

func (c localConn) RemoteAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1} }

type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case l.conns <- localConn{b}:
		return a, nil
	case <-ctx.Done():
	case <-l.done:
	}
	a.Close()
	b.Close()
	return nil, net.ErrClosed
}

// quota.json was produced by ai_limit.api_server._serve_quota_payload
// at 0c26a8b with the live_* calls replaced by input.json, no widget or
// disk cache, and a fixed observation clock. Only the outer request clock
// is moved to the test run. This test never invokes Python or the network.
func TestPythonAggregate(t *testing.T) {
	var fixture struct {
		Raw     model.Records
		Credits model.Records
	}
	b, err := os.ReadFile("testdata/input.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	expected, err := os.ReadFile("testdata/quota.json")
	if err != nil {
		t.Fatal(err)
	}
	var tree model.Object
	if err = json.Unmarshal(expected, &tree); err != nil {
		t.Fatal(err)
	}
	at := tree["observed_at"]
	cfg := engine.DefaultConfig()
	cfg.Home = t.TempDir()
	cfg.ConfigDir = cfg.Home
	cfg.CodexTTL = 300 * time.Second
	cfg.BridgeTTL = 300 * time.Second
	r := engine.Registry{Providers: map[string]engine.ProviderCollector{}, Credits: engine.CreditsFunc(func(context.Context) (model.Records, error) { return fixture.Credits, nil })}
	for name, data := range fixture.Raw {
		if name != "llm_api" {
			data["observed_at"] = at
		}
		r.Providers[name] = engine.Adapt(name, func(context.Context, engine.Options) (model.Object, error) { return data, nil })
	}
	e := engine.New(cfg, r)
	defer e.Close()
	now := model.ISO(time.Now())
	tree["generated_at"] = now
	tree["observed_at"] = now
	expected, err = json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	if err = parity.Check(t.Context(), Handler{e}, "/v1/quota?fresh=1", 200, expected, 2*time.Second); err != nil {
		t.Fatal(err)
	}
}

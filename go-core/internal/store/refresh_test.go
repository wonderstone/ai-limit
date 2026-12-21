package store

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newReceiver(p *Pages, started time.Time, wanted map[string]challenge) *receiver {
	outcome := map[string]bool{}
	for name := range wanted {
		outcome[name] = false
	}
	return &receiver{pages: p, wanted: wanted, outcome: outcome, started: started, done: make(chan struct{})}
}

func post(body []byte) *http.Request {
	req := httptest.NewRequest("POST", "http://"+ReceiverAddr+"/website-reading", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", ExtensionOrigin)
	return req
}

func ticketBody(t *testing.T, ticket string, r any) []byte {
	t.Helper()
	b, err := json.Marshal(row{"ticket": ticket, "reading": r})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReceiverRejectsMalformedRequests(t *testing.T) {
	p := pages(t)
	now := time.Now()
	rec := newReceiver(p, now, map[string]challenge{"openai": {"secret", "Default", "Org", []string{"Chrome/Default", "org", "Org"}}})
	valid := ticketBody(t, "secret", reading("openai", now.Add(time.Second)))
	for _, tc := range []struct {
		name string
		req  func() *http.Request
		code int
	}{
		{"get", func() *http.Request { r := post(valid); r.Method = "GET"; return r }, 501},
		{"options", func() *http.Request { r := post(valid); r.Method = "OPTIONS"; return r }, 501},
		{"path", func() *http.Request {
			return httptest.NewRequest("POST", "http://"+ReceiverAddr+"/other", bytes.NewReader(valid))
		}, 403},
		{"query", func() *http.Request {
			r := httptest.NewRequest("POST", "http://"+ReceiverAddr+"/website-reading?x=1", bytes.NewReader(valid))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", ExtensionOrigin)
			return r
		}, 403},
		{"no origin", func() *http.Request { r := post(valid); r.Header.Del("Origin"); return r }, 403},
		{"no type", func() *http.Request { r := post(valid); r.Header.Del("Content-Type"); return r }, 403},
		{"empty", func() *http.Request { return post(nil) }, 400},
		{"chunked", func() *http.Request { r := post(valid); r.ContentLength = -1; return r }, 400},
		{"short declared", func() *http.Request { r := post(valid); r.ContentLength = int64(len(valid) - 1); return r }, 400},
		{"long declared", func() *http.Request { r := post(valid); r.ContentLength = int64(len(valid) + 1); return r }, 400},
		{"not json", func() *http.Request { return post([]byte("{nope")) }, 400},
		{"invalid reading", func() *http.Request {
			r := reading("openai", now.Add(time.Second))
			r.Currency = "EUR"
			return post(ticketBody(t, "secret", r))
		}, 400},
		{"not requested", func() *http.Request {
			return post(ticketBody(t, "secret", reading("grok", now.Add(time.Second))))
		}, 400},
		{"empty ticket", func() *http.Request { return post(ticketBody(t, "", reading("openai", now.Add(time.Second)))) }, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			rec.ServeHTTP(w, tc.req())
			if w.Code != tc.code {
				t.Fatalf("got %d want %d", w.Code, tc.code)
			}
		})
	}
	if rec.outcome["openai"] || len(rec.wanted) != 1 {
		t.Fatal("refused request changed the challenge state")
	}
	if s, err := p.Load("openai"); err != nil || s != nil {
		t.Fatalf("refused request saved a reading: %+v %v", s, err)
	}
}

func TestReceiverBindingChangeRefused(t *testing.T) {
	p := pages(t)
	now := time.Now()
	// The challenge was issued for another profile than the one now configured.
	rec := newReceiver(p, now, map[string]challenge{"grok": {"secret", "Profile 2", "Org", []string{"Profile 2"}}})
	w := httptest.NewRecorder()
	rec.ServeHTTP(w, post(ticketBody(t, "secret", reading("grok", now.Add(time.Second)))))
	if w.Code != 400 || rec.outcome["grok"] {
		t.Fatalf("binding change accepted: %d", w.Code)
	}
	if s, _ := p.Load("grok"); s != nil {
		t.Fatal("reading saved under a changed binding")
	}
}

func TestReceiverCompletesOnlyWhenAllAnswered(t *testing.T) {
	p := pages(t)
	now := time.Now()
	rec := newReceiver(p, now, map[string]challenge{
		"openai": {"t1", "Default", "Org", []string{"Chrome/Default", "org", "Org"}},
		"grok":   {"t2", "Default", "Org", []string{"Default"}},
	})
	closed := func() bool {
		select {
		case <-rec.done:
			return true
		default:
			return false
		}
	}
	w := httptest.NewRecorder()
	rec.ServeHTTP(w, post(ticketBody(t, "t1", reading("openai", now.Add(time.Second)))))
	if w.Code != 204 || !rec.outcome["openai"] || rec.outcome["grok"] || closed() {
		t.Fatalf("first answer: code=%d outcome=%v closed=%v", w.Code, rec.outcome, closed())
	}
	// A ticket for one provider cannot answer another.
	w = httptest.NewRecorder()
	rec.ServeHTTP(w, post(ticketBody(t, "t1", reading("grok", now.Add(time.Second)))))
	if w.Code != 400 || closed() {
		t.Fatalf("cross-provider ticket: %d", w.Code)
	}
	w = httptest.NewRecorder()
	rec.ServeHTTP(w, post(ticketBody(t, "t2", reading("grok", now.Add(time.Second)))))
	if w.Code != 204 || !rec.outcome["grok"] || !closed() || len(rec.wanted) != 0 {
		t.Fatalf("second answer: code=%d outcome=%v closed=%v", w.Code, rec.outcome, closed())
	}
	if s, err := p.Load("grok"); err != nil || s == nil || s.Binding[0] != "Default" {
		t.Fatalf("grok reading not saved: %+v %v", s, err)
	}
}

// The handler behind a real loopback listener: the Host header is pinned to
// the fixed receiver address and oversized bodies are refused before decoding.
func TestReceiverOverLoopbackHTTP(t *testing.T) {
	p := pages(t)
	now := time.Now()
	rec := newReceiver(p, now, map[string]challenge{"openai": {"secret", "Default", "Org", []string{"Chrome/Default", "org", "Org"}}})
	srv := httptest.NewServer(rec)
	defer srv.Close()
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1:") {
		t.Fatalf("test server not on loopback: %s", srv.URL)
	}
	send := func(host string, body []byte) int {
		req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/website-reading", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", ExtensionOrigin)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if b, _ := io.ReadAll(resp.Body); len(b) != 0 {
			t.Errorf("response body leaked: %q", b)
		}
		return resp.StatusCode
	}
	body := ticketBody(t, "secret", reading("openai", now.Add(time.Second)))
	padded := append(bytes.Clone(bytes.TrimSuffix(body, []byte("}"))), []byte(`,"pad":"`+strings.Repeat("x", 4096)+`"}`)...)
	if code := send(ReceiverAddr, padded); code != 400 {
		t.Fatalf("oversized body: %d", code)
	}
	if code := send(strings.TrimPrefix(srv.URL, "http://"), body); code != 403 {
		t.Fatalf("unpinned host: %d", code)
	}
	if code := send(ReceiverAddr, body); code != 204 {
		t.Fatalf("valid reading: %d", code)
	}
	if code := send(ReceiverAddr, body); code != 400 {
		t.Fatalf("replay: %d", code)
	}
}

// Refresh launches Chrome and binds the fixed receiver port only when at
// least one bound page is eligible and the context is live. These cases stop
// before either side effect.
func TestRefreshWithoutEligiblePages(t *testing.T) {
	p := pages(t)
	if got := p.Refresh(t.Context(), nil); len(got) != 0 {
		t.Fatalf("no pages: %v", got)
	}
	// Unknown names and pages that were never saved are skipped.
	if got := p.Refresh(t.Context(), []string{"openai", "grok", "../grok", "claude"}); len(got) != 0 {
		t.Fatalf("unsaved pages: %v", got)
	}

	// A saved OpenAI binding without the Chrome/ prefix, and a Grok profile
	// name outside the allowlist, are never handed to the browser.
	dir := t.TempDir()
	q := &Pages{Dir: dir}
	if err := WriteJSON(filepath.Join(dir, "api-credit-profiles.json"), row{"openai": Binding{Profile: "Default", ID: "org", Name: "Org"}}); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(dir, "grok-chrome-profile"), []byte("Profile 1 --evil")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, name := range []string{"openai", "grok"} {
		if _, err := q.Save(reading(name, now)); err != nil {
			t.Fatal(name, err)
		}
	}
	if got := q.Refresh(t.Context(), []string{"openai", "grok"}); len(got) != 0 {
		t.Fatalf("ineligible profiles reached the browser: %v", got)
	}
}

func TestRefreshCanceledBeforeLaunch(t *testing.T) {
	p := pages(t)
	now := time.Now()
	for _, name := range []string{"openai", "grok"} {
		if _, err := p.Save(reading(name, now)); err != nil {
			t.Fatal(name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got := p.Refresh(ctx, []string{"openai", "grok"})
	if len(got) != 2 || got["openai"] || got["grok"] {
		t.Fatalf("canceled refresh outcome %v", got)
	}
}

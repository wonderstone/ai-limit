package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

type row = model.Object

func TestAtomic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state")
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if err := WriteJSON(path, row{"n": i}); err != nil {
				t.Error(err)
			}
			var value row
			if err := ReadJSON(path, 64, &value); err != nil || value["n"] == nil {
				t.Error("partial read", err)
			}
		})
	}
	wg.Wait()
	stat, e := os.Stat(path)
	if e != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("permissions")
	}
	if _, err := Read(path, 1); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+"-link"); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(path+"-link", 128); err == nil {
		t.Error("read through symlink")
	}
}
func pages(t *testing.T) *Pages {
	t.Helper()
	p := &Pages{Dir: t.TempDir()}
	if err := WriteJSON(filepath.Join(p.Dir, "api-credit-profiles.json"), row{"openai": Binding{Profile: "Chrome/Default", ID: "org", Name: "Org"}}); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Dir, "grok-chrome-profile"), []byte("Default")); err != nil {
		t.Fatal(err)
	}
	return p
}
func reading(name string, now time.Time) Reading {
	n := 0.0
	r := Reading{Provider: name, Source: PageSource(name), Format: PageFormat, Account: "Org", ObservedAt: model.ISO(now)}
	if name == "openai" {
		r.Total = &n
		r.Currency = "USD"
	} else {
		r.Used = &n
		r.Reset = model.ISO(now.Add(24 * time.Hour))
	}
	return r
}
func TestPages(t *testing.T) {
	p := pages(t)
	now := time.Now()
	for _, name := range []string{"openai", "grok"} {
		r := reading(name, now)
		clean, e := p.Save(r)
		if e != nil {
			t.Fatal(e)
		}
		if !strings.HasSuffix(clean.ObservedAt, "+00:00") {
			t.Fatal(clean.ObservedAt)
		}
		if _, e = p.Save(reading(name, now.Add(-time.Second))); e == nil {
			t.Error("accepted older reading")
		}
		r.Account = "Other"
		if _, e = p.Save(r); e == nil {
			t.Error("account changed")
		}
		r = reading(name, now)
		r.Source = "https://example.invalid"
		if _, e = p.Save(r); e == nil {
			t.Error("source")
		}
		if _, e = p.Save(reading(name, now.Add(6*time.Second))); e == nil {
			t.Error("future")
		}
	}
	d, e := p.GrokSnapshot()
	if e != nil || model.Obj(d["summary"])["remaining_percent"] != 100.0 {
		t.Fatal("zero usage", e)
	}
	if err := AtomicWrite(filepath.Join(p.Dir, "grok-chrome-profile"), []byte("Profile 1")); err != nil {
		t.Fatal(err)
	}
	if _, e = p.GrokSnapshot(); e == nil {
		t.Error("profile mismatch")
	}
	if _, e = p.Save(reading("grok", now.Add(-48*time.Hour))); e != nil {
		t.Fatal(e)
	}
	if _, e = p.GrokSnapshot(); e == nil {
		t.Error("expired week")
	}
	if _, e = p.Load("../grok"); e == nil {
		t.Error("unexpected provider")
	}
}
func TestReceiver(t *testing.T) {
	p := pages(t)
	now := time.Now()
	rec := receiver{pages: p, wanted: map[string]challenge{"openai": {"secret", "Default", "Org", nil}}, outcome: map[string]bool{}, started: now, done: make(chan struct{})}
	for _, tc := range []struct {
		edit string
		code int
	}{{"origin", 403}, {"host", 403}, {"size", 400}, {"type", 403}, {"ticket", 400}, {"account", 400}, {"old", 400}, {"ok", 204}, {"replay", 400}} {
		t.Run(tc.edit, func(t *testing.T) {
			r := reading("openai", now.Add(time.Second))
			ticket := "secret"
			switch tc.edit {
			case "old":
				r = reading("openai", now.Add(-time.Second))
			case "account":
				r.Account = "x"
			case "ticket":
				ticket = "invalid"
			}
			body, _ := json.Marshal(row{"ticket": ticket, "reading": r})
			req := httptest.NewRequest("POST", "http://"+ReceiverAddr+"/website-reading", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
			req.Header.Set("Origin", ExtensionOrigin)
			switch tc.edit {
			case "origin":
				req.Header.Set("Origin", "https://example.invalid")
			case "host":
				req.Host = "localhost"
			case "size":
				req.ContentLength = 4097
			case "type":
				req.Header.Set("Content-Type", "text/plain")
			}
			w := httptest.NewRecorder()
			rec.ServeHTTP(w, req)
			if w.Code != tc.code {
				t.Fatalf("got %d want %d", w.Code, tc.code)
			}
		})
	}
	if !rec.outcome["openai"] {
		t.Fatal("did not save")
	}
}
func TestWidgetStatus(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	path := filepath.Join(t.TempDir(), ".cache")
	read := func() model.WidgetBridge { return ReadWidget(path, now, 300*time.Second).Status }
	if s := read(); s.Status != "missing" || s.CacheFile != ".cache" || s.AgeSeconds != nil || s.FreshProviders == nil {
		t.Fatal(s)
	}
	raw := row{"cached_at": now.Unix(), "z": row{"observed_at": model.ISO(now)}, "bad": row{"observed_at": model.ISO(now), "error": "no"}, "a": row{"observed_at": model.ISO(now.Add(5 * time.Second))}}
	for _, tc := range []struct {
		age    int
		status string
	}{{0, "ok"}, {300, "ok"}, {301, "stale"}, {-6, "stale"}} {
		raw["cached_at"] = now.Unix() - int64(tc.age)
		if e := WriteJSON(path, raw); e != nil {
			t.Fatal(e)
		}
		if s := read(); s.Status != tc.status || strings.Join(s.FreshProviders, ",") != "a,z" {
			t.Fatal(s)
		}
	}
	if e := AtomicWrite(path, []byte("{")); e != nil {
		t.Fatal(e)
	}
	if read().Status != "unreadable" {
		t.Fatal("corruption")
	}
}
func TestBridgeTTL(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	local := row{"account_identity": row{"profile": "Default"}, "organization_identity": row{"id": "org"}, "error_code": "platform_profile_access_denied", "status": "error"}
	for _, tc := range []struct {
		status string
		age    int
		ok     bool
	}{{"ok", 600, true}, {"ok", 601, false}, {"error", 750, true}, {"stale", 1080, true}, {"error", 1081, false}, {"error", -5, true}, {"error", -6, false}} {
		d := model.Clone(local)
		d["provider"] = "openai"
		d["contract"] = model.CreditContract
		d["status"] = tc.status
		d["error_code"] = "platform_auth_expired"
		d["raw_cookie"] = "unsafe"
		stamp := model.ISO(now.Add(-time.Duration(tc.age) * time.Second))
		d["observed_at"] = stamp
		d["checked_at"] = stamp
		if tc.status == "stale" {
			d["observed_at"] = model.ISO(now.Add(-24 * time.Hour))
		}
		d["grants"] = []any{row{"remaining": 3, "expires_at": model.ISO(now)}}
		d["promotional_balance"] = 3
		d["purchased_balance"] = 2
		w := Widget{Data: row{"api_credits_v1": row{"openai": d}}}
		bridge := func() row { return w.BridgeCredit("openai", local, now) }
		b := bridge()
		if (b != nil) != tc.ok {
			t.Fatalf("%v", tc)
		}
		if b != nil && (b["total"] != 2.0 || b["raw_cookie"] != nil || b["bridge_source"] != "widget-bridge") {
			t.Fatal("redaction or spendable view")
		}
		d["grants"] = []any{"bad"}
		if bridge() != nil {
			t.Error("invalid grants")
		}
		delete(d, "grants")
		d["organization_identity"] = row{"id": "other"}
		if bridge() != nil {
			t.Error("binding mismatch")
		}
		d["organization_identity"] = local["organization_identity"]
		local["error_code"] = "auth_expired"
		if bridge() != nil {
			t.Error("masked auth")
		}
		local["error_code"] = "platform_profile_access_denied"
	}
}

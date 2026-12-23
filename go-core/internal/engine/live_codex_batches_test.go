package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// codexBatchTransport answers the Codex web chain and records how much time
// the remaining_balance request had left.
func codexBatchTransport(t *testing.T, fail bool, budget *atomic.Int64) *http.Client {
	t.Helper()
	return &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		reply := func(code int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		switch {
		case r.URL.Path == "/api/auth/session":
			return reply(200, `{"accessToken":"tok","account":{"id":"acct_1"}}`)
		case r.URL.Path == "/backend-api/codex/usage":
			return reply(200, `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000}},"credits":{"balance":"26268","has_credits":true,"unlimited":false}}`)
		case r.URL.Path == "/backend-api/accounts/acct_1/remaining_balance":
			if d, ok := r.Context().Deadline(); ok {
				budget.Store(int64(time.Until(d)))
			}
			if fail {
				return reply(500, "sentinel")
			}
			exp := time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
			return reply(200, `{"balance":"26268","expiring_balance_details":[{"amount_remaining":"23643","amount_granted":"25000","grant_type":"promotional_credit","expiry_date":"`+exp+`"},{"amount_remaining":"2625","grant_type":"auto_recharge_credit","expiry_date":"2099-01-01T00:00:00Z"}]}`)
		}
		t.Errorf("unexpected request %s", r.URL)
		return reply(404, "")
	})}
}

func TestLiveCodexBatchCacheOwnershipAndBudget(t *testing.T) {
	c := liveConfig(t)
	// The aggregate deadline (1s here) must not clip the producer's chain.
	c.ProviderTimeout = 10 * time.Second
	cachePath := filepath.Join(c.ConfigDir, "codex-credit-batches-cache.json")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()

	// Menu bar producer: writes the cache and gets more than 2s.
	var budget atomic.Int64
	b := &MenuBridge{input: MenuInput{Profiles: []MenuProfile{{Profile: "Firefox", Headers: map[string]string{"chatgpt.com": "__Secure-next-auth.session-token=x"}}}}}
	r := liveRegistry(c, codexBatchTransport(t, false, &budget), b)
	p, err := r.Providers["codex"].Collect(ctx, Options{})
	credits := model.Obj(p["credits"])
	if err != nil || credits["batches_source"] != "live" {
		t.Fatalf("producer read: %v %v", p, err)
	}
	if got := time.Duration(budget.Load()); got <= 2*time.Second {
		t.Fatalf("producer remaining_balance budget %v, want > 2s", got)
	}
	info, err := os.Stat(cachePath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("producer cache: %v %v", info, err)
	}
	written, _ := os.ReadFile(cachePath)

	// ai-limitd: read-only cache consumer within the 2s foreground budget.
	liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"chatgpt.com":[{"token":"tok","account_id":"acct_1"}]}`)
	c.ProviderTimeout = 5 * time.Second
	budget.Store(0)
	p, err = newLiveRegistry(c, codexBatchTransport(t, true, &budget)).Providers["codex"].Collect(ctx, Options{})
	credits = model.Obj(p["credits"])
	if err != nil || credits["batches_source"] != "cached" || credits["next_expiring_tranche"] == nil {
		t.Fatalf("daemon cached read: %v %v", p, err)
	}
	if got := time.Duration(budget.Load()); got <= 0 || got > 2*time.Second {
		t.Fatalf("daemon remaining_balance budget %v, want <= 2s", got)
	}

	// A successful daemon read never rewrites the producer's cache.
	p, err = newLiveRegistry(c, codexBatchTransport(t, false, &budget)).Providers["codex"].Collect(ctx, Options{})
	if err != nil || model.Obj(p["credits"])["batches_source"] != "live" {
		t.Fatalf("daemon live read: %v %v", p, err)
	}
	if after, _ := os.ReadFile(cachePath); !bytes.Equal(after, written) {
		t.Fatal("ai-limitd wrote the producer-owned batch cache")
	}
}

func TestCodexWidgetExpiresCachedBatches(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	batchKeys := []string{"batches", "next_expiring_tranche", "batches_source", "batches_observed_at"}
	widget := func(source string, observed any) (store.Widget, row) {
		credits := row{"balance": "26268", "has_credits": true, "batches": []any{row{"remaining": 23643.}},
			"next_expiring_tranche": row{"remaining": 23643.}, "batches_source": source}
		if observed != nil {
			credits["batches_observed_at"] = observed
		}
		codex := row{"source": "web", "available": true, "observed_at": now.Add(-time.Minute).Format(time.RFC3339), "credits": credits}
		return store.Widget{Data: row{"codex": codex}}, credits
	}
	rfc := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339Nano) }
	for name, tc := range map[string]struct {
		source   string
		observed any
		keep     bool
	}{
		"cached older than ttl": {"cached", rfc(-providers.CodexBatchesCacheTTL - time.Second), false},
		"cached missing":        {"cached", nil, false},
		"cached invalid":        {"cached", "yesterday", false},
		"cached non-string":     {"cached", 1.0, false},
		"cached future":         {"cached", rfc(6 * time.Second), false},
		"cached within ttl":     {"cached", rfc(-5 * time.Hour), true},
		"cached at ttl":         {"cached", rfc(-providers.CodexBatchesCacheTTL), true},
		"live older than ttl":   {"live", rfc(-7 * time.Hour), true},
	} {
		t.Run(name, func(t *testing.T) {
			w, orig := widget(tc.source, tc.observed)
			p := codexWidget(w, now, nil)
			credits := model.Obj(p["credits"])
			if credits["balance"] != "26268" || credits["has_credits"] != true {
				t.Fatalf("base credits lost: %v", credits)
			}
			for _, k := range batchKeys {
				_, has := credits[k]
				if want := tc.keep && (k != "batches_observed_at" || tc.observed != nil); has != want {
					t.Fatalf("%s present=%v want %v: %v", k, has, want, credits)
				}
			}
			if _, ok := orig["batches"]; !ok {
				t.Fatal("codexWidget mutated the widget snapshot")
			}
		})
	}
}

// codexModeTransport answers the Codex web chain; mode selects the
// remaining_balance reply: "ok" (two batches), "fail" (HTTP 500) or "empty"
// (authoritative live []). Other hosts get 404.
func codexModeTransport(t *testing.T, mode *atomic.Value) *http.Client {
	t.Helper()
	return &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		reply := func(code int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		switch {
		case r.URL.Path == "/api/auth/session":
			return reply(200, `{"accessToken":"tok","account":{"id":"acct_1"}}`)
		case r.URL.Path == "/backend-api/codex/usage":
			return reply(200, `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000}},"credits":{"balance":"26268","has_credits":true,"unlimited":false}}`)
		case r.URL.Path == "/backend-api/accounts/acct_1/remaining_balance":
			switch mode.Load() {
			case "fail":
				return reply(500, "sentinel")
			case "empty":
				return reply(200, `{"balance":"26268","expiring_balance_details":[]}`)
			}
			exp := time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
			return reply(200, `{"balance":"26268","expiring_balance_details":[{"amount_remaining":"23643","amount_granted":"25000","grant_type":"promotional_credit","expiry_date":"`+exp+`"},{"amount_remaining":"2625","grant_type":"auto_recharge_credit","expiry_date":"2099-01-01T00:00:00Z"}]}`)
		}
		return reply(404, "")
	})}
}

// A direct daemon probe that sees an authoritative live empty must also
// invalidate cached batches already held in the engine's aggregate and
// codex memory caches; a newer producer inventory is accepted again.
func TestEngineHonorsCodexBatchInvalidationWatermark(t *testing.T) {
	c := liveConfig(t)
	c.ProviderTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	var mode atomic.Value
	mode.Store("ok")
	client := codexModeTransport(t, &mode)

	producer := liveRegistry(c, client, &MenuBridge{input: MenuInput{Profiles: []MenuProfile{{Profile: "Firefox", Headers: map[string]string{"chatgpt.com": "__Secure-next-auth.session-token=x"}}}}})
	seedProducer := func() {
		t.Helper()
		mode.Store("ok")
		p, err := producer.Providers["codex"].Collect(ctx, Options{})
		if err != nil || model.Obj(p["credits"])["batches_source"] != "live" {
			t.Fatalf("producer seed: %v %v", p, err)
		}
	}
	seedProducer()

	liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"chatgpt.com":[{"token":"tok","account_id":"acct_1"}]}`)
	c.ProviderTimeout = 5 * time.Second
	c.Deadline = 5 * time.Second
	e := New(c, newLiveRegistry(c, client))
	t.Cleanup(e.Close)
	codexCredits := func(q model.Quota) row {
		t.Helper()
		p := q.Providers["codex"]
		credits := model.Obj(p["credits"])
		if p["available"] != true || credits["balance"] != "26268" || credits["has_credits"] != true {
			t.Fatalf("base codex quota lost: %v", p)
		}
		return credits
	}
	stripped := func(t *testing.T, q model.Quota) {
		t.Helper()
		credits := codexCredits(q)
		for _, k := range []string{"batches", "next_expiring_tranche", "batches_source", "batches_observed_at"} {
			if _, ok := credits[k]; ok {
				t.Fatalf("invalidated batches served (%s): %v", k, credits)
			}
		}
		if q.Providers["codex"]["next_expiring_tranche"] != nil {
			t.Fatalf("invalidated row tranche served: %v", q.Providers["codex"])
		}
	}

	mode.Store("fail")
	t0 := codexCredits(e.Quota(ctx, false, false))
	if t0["batches_source"] != "cached" || t0["batches_observed_at"] == nil {
		t.Fatalf("daemon did not serve cached batches: %v", t0)
	}

	mode.Store("empty")
	if p := e.Provider(ctx, "codex", true); model.Obj(p["credits"])["batches_source"] != nil {
		t.Fatalf("direct probe kept batches after live empty: %v", p)
	}

	mode.Store("fail")
	q := e.Quota(ctx, false, false)
	if !q.CacheHit {
		t.Fatal("aggregate cache missed")
	}
	stripped(t, q)
	q = e.Quota(ctx, false, true)
	if q.CacheHit || model.Obj(q.Providers["codex"]["cache"])["status"] != "hit" {
		t.Fatalf("want codex memory cache hit: %v", q.Providers["codex"]["cache"])
	}
	stripped(t, q)

	// The producer writes a newer inventory after the watermark.
	seedProducer()
	e.mu.Lock()
	clear(e.codex)
	clear(e.cache)
	e.mu.Unlock()
	mode.Store("fail")
	newer := codexCredits(e.Quota(ctx, false, true))
	if newer["batches_source"] != "cached" || newer["batches_observed_at"] == t0["batches_observed_at"] || len(model.List(newer["batches"])) != 2 {
		t.Fatalf("newer producer inventory refused: %v", newer)
	}
	if q := e.Quota(ctx, false, false); !q.CacheHit || codexCredits(q)["batches_source"] != "cached" {
		t.Fatalf("newer inventory dropped from aggregate cache: %v", q.Providers["codex"])
	}
}

// twoAccountCodex answers the Codex web chain for accounts A and B. The menu
// bar producer's session is signed in as producer (default acct_B). A's
// remaining_balance is always an authoritative empty; B's returns one batch,
// HTTP 500 when bFails, or an authoritative empty when bEmpty.
type twoAccountCodex struct {
	producer                  atomic.Value
	aRejected, bFails, bEmpty atomic.Bool
}

func (s *twoAccountCodex) client() *http.Client {
	return &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		reply := func(code int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		usage := `{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000}},"credits":{"balance":"1000","has_credits":true,"unlimited":false}}`
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/api/auth/session":
			if s.producer.Load() == "acct_A" {
				return reply(200, `{"accessToken":"tokA","account":{"id":"acct_A"}}`)
			}
			return reply(200, `{"accessToken":"tokB","account":{"id":"acct_B"}}`)
		case r.URL.Path == "/backend-api/codex/usage" && auth == "Bearer tokA":
			if s.aRejected.Load() {
				return reply(401, `{"detail":"unauthorized"}`)
			}
			return reply(200, usage)
		case r.URL.Path == "/backend-api/codex/usage" && auth == "Bearer tokB":
			return reply(200, usage)
		case r.URL.Path == "/backend-api/accounts/acct_A/remaining_balance":
			return reply(200, `{"balance":"1000","expiring_balance_details":[]}`)
		case r.URL.Path == "/backend-api/accounts/acct_B/remaining_balance":
			if s.bFails.Load() {
				return reply(500, "sentinel")
			}
			if s.bEmpty.Load() {
				return reply(200, `{"balance":"1000","expiring_balance_details":[]}`)
			}
			exp := time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
			return reply(200, `{"balance":"1000","expiring_balance_details":[{"amount_remaining":"1000","amount_granted":"1000","grant_type":"promotional_credit","expiry_date":"`+exp+`"}]}`)
		}
		return reply(404, "")
	})}
}

func codexProducer(c Config, client *http.Client) Registry {
	return liveRegistry(c, client, &MenuBridge{input: MenuInput{Profiles: []MenuProfile{{Profile: "Firefox", Headers: map[string]string{"chatgpt.com": "__Secure-next-auth.session-token=x"}}}}})
}

// codexTwoAccountDaemon seeds B's batch file through the menu bar producer,
// then builds a read-only daemon engine with sessions A and B whose direct
// probe records A's authoritative empty. It leaves A rejected and B's
// remaining_balance failing, so the next daemon read serves B's cached
// batches locally.
func codexTwoAccountDaemon(t *testing.T, ctx context.Context) (Config, *Engine) {
	t.Helper()
	c := liveConfig(t)
	c.ProviderTimeout = 10 * time.Second
	s := &twoAccountCodex{}
	client := s.client()

	// The menu bar producer seeds account B's batch file.
	if p, err := codexProducer(c, client).Providers["codex"].Collect(ctx, Options{}); err != nil || model.Obj(p["credits"])["batches_source"] != "live" {
		t.Fatalf("producer seed: %v %v", p, err)
	}

	// ai-limitd: a direct read-only probe sees an authoritative empty for A.
	liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"chatgpt.com":[{"token":"tokA","account_id":"acct_A"},{"token":"tokB","account_id":"acct_B"}]}`)
	c.ProviderTimeout = 5 * time.Second
	c.Deadline = 5 * time.Second
	e := New(c, newLiveRegistry(c, client))
	t.Cleanup(e.Close)
	if p := e.Provider(ctx, "codex", true); p["available"] != true || model.Obj(p["credits"])["batches_source"] != nil {
		t.Fatalf("account A direct probe: %v", p)
	}

	// A's session is rejected; the daemon falls through to B, whose usage
	// succeeds while remaining_balance fails.
	s.aRejected.Store(true)
	s.bFails.Store(true)
	return c, e
}

// Codex R3 two-account case: an authoritative empty for account A must not
// strip account B's valid cached batches from any engine cache, and the
// account scope never appears on the returned rows.
func TestEngineCodexInvalidationIsAccountScoped(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	_, e := codexTwoAccountDaemon(t, ctx)
	preserved := func(t *testing.T, q model.Quota) {
		t.Helper()
		p := q.Providers["codex"]
		credits := model.Obj(p["credits"])
		batches := model.List(credits["batches"])
		if p["available"] != true || credits["balance"] != "1000" || credits["batches_source"] != "cached" || len(batches) != 1 {
			t.Fatalf("account B cached batches stripped: %v", p)
		}
		if n, _ := model.Number(model.Obj(batches[0])["remaining"]); n != 1000 {
			t.Fatalf("account B batch remaining %v", batches[0])
		}
		if credits["next_expiring_tranche"] == nil || p["next_expiring_tranche"] == nil {
			t.Fatalf("account B tranche lost: %v", p)
		}
		for _, r := range []row{p, credits} {
			for _, k := range []string{"account_id", "_batches_account"} {
				if _, ok := r[k]; ok {
					t.Fatalf("account scope leaked (%s): %v", k, r)
				}
			}
		}
		if bytes.Contains(must(t, q), []byte("acct_")) {
			t.Fatalf("account id leaked into quota JSON: %s", must(t, q))
		}
	}
	q := e.Quota(ctx, false, true)
	if q.CacheHit {
		t.Fatal("fresh quota served from aggregate cache")
	}
	preserved(t, q)
	q = e.Quota(ctx, false, false)
	if !q.CacheHit {
		t.Fatal("aggregate cache missed")
	}
	preserved(t, q)
	if q = e.Quota(ctx, false, true); model.Obj(q.Providers["codex"]["cache"])["status"] != "hit" {
		t.Fatalf("want codex memory cache hit: %v", q.Providers["codex"]["cache"])
	}
	preserved(t, q)
	if p := e.CachedProvider(ctx, "codex"); model.Obj(p["credits"])["batches_source"] != "cached" {
		t.Fatalf("cached provider stripped account B batches: %v", p)
	}
}

func TestEngineExternalCodexTimestampCollisionStillInvalidates(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	_, e := codexTwoAccountDaemon(t, ctx)
	ts := model.Text(model.Obj(e.Quota(ctx, false, true).Providers["codex"]["credits"])["batches_observed_at"])
	if ts == "" {
		t.Fatal("missing local batches_observed_at")
	}
	now := time.Now().UTC()
	exp := now.Add(30 * 24 * time.Hour).Format(time.RFC3339)
	ext := row{"provider": "codex", "available": true, "source": "web", "observed_at": model.ISO(now),
		"credits": row{"balance": "1000", "has_credits": true, "unlimited": false,
			"batches":        []any{row{"remaining": 1000., "expires_at": exp, "grant_type": "promotional_credit"}},
			"batches_source": "cached", "batches_observed_at": ts}}
	w := store.Widget{Data: row{"codex": model.Clone(ext)}}
	if got := model.Obj(codexWidget(w, now, e.reg.CodexBatchInvalidated)["credits"]); got["batches"] != nil || got["batches_source"] != nil {
		t.Fatalf("external widget collision bypassed invalidation: %v", got)
	}
	liveFile(t, e.cfg.CodexPath, string(must(t, model.DiskCache{CachedAt: float64(now.UnixMicro()) / 1e6, Payload: ext})))
	e.mu.Lock()
	delete(e.codex, false)
	e.mu.Unlock()
	for i := range 2 {
		if got := model.Obj(rowOf(e.cachedCodex(false, now))["credits"]); got["batches"] != nil || got["batches_source"] != nil {
			t.Fatalf("external disk read %d bypassed invalidation: %v", i+1, got)
		}
	}
}

func TestWritableProducerPreservesOtherAccountBatchCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	c := liveConfig(t)
	c.ProviderTimeout = 10 * time.Second
	s := &twoAccountCodex{}
	reg := codexProducer(c, s.client())
	collect := func() row {
		p, err := reg.Providers["codex"].Collect(ctx, Options{})
		if err != nil {
			t.Fatalf("producer collect: %v", err)
		}
		return model.Obj(p["credits"])
	}
	if cr := collect(); cr["batches_source"] != "live" {
		t.Fatalf("B seed: %v", cr)
	}
	s.producer.Store("acct_A")
	if cr := collect(); cr["batches_source"] != nil {
		t.Fatalf("A empty: %v", cr)
	}
	s.producer.Store("acct_B")
	s.bFails.Store(true)
	if cr := collect(); cr["batches_source"] != "cached" || cr["next_expiring_tranche"] == nil {
		t.Fatalf("A empty deleted B's batch cache: %v", cr)
	}
	s.bFails.Store(false)
	s.bEmpty.Store(true)
	if cr := collect(); cr["batches_source"] != nil {
		t.Fatalf("B empty: %v", cr)
	}
	s.bEmpty.Store(false)
	s.bFails.Store(true)
	if cr := collect(); cr["batches_source"] != nil {
		t.Fatalf("B own empty did not remove B's cache: %v", cr)
	}
}

// rowOf drops the provenance flag returned beside an engine row.
func rowOf(p row, _ bool) row { return p }

func must(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Quota reapplies the cached-batch cutoff after waiting for api_credits, so a
// row that crossed the 6h cutoff during that wait is not served.
func TestQuotaReappliesBatchCutoffAfterCredits(t *testing.T) {
	const margin, wait = 150 * time.Millisecond, 400 * time.Millisecond
	cfg := Config{Home: t.TempDir(), Deadline: 5 * time.Second, CodexTTL: time.Hour, CodexDiskTTL: time.Hour, CacheTTL: time.Hour, StaleTTL: time.Hour, ReadOnly: true}
	codex := ProviderFunc(func(context.Context, Options) (row, error) {
		now := time.Now()
		exp := now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
		return row{"available": true, "source": "web", "observed_at": model.ISO(now),
			"credits": row{"balance": "26268", "has_credits": true, "unlimited": false,
				"batches":        []any{row{"remaining": 23643., "expires_at": exp, "grant_type": "promotional_credit"}},
				"batches_source": "cached", "batches_observed_at": now.Add(-providers.CodexBatchesCacheTTL + margin).UTC().Format(time.RFC3339Nano)}}, nil
	})
	credits := CreditsFunc(func(ctx context.Context) (model.Records, error) {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
		return model.Records{}, nil
	})
	e := New(cfg, Registry{Providers: map[string]ProviderCollector{"codex": codex}, Credits: credits})
	t.Cleanup(e.Close)
	p := e.Quota(t.Context(), false, true).Providers["codex"]
	got := model.Obj(p["credits"])
	if p["available"] != true || got["balance"] != "26268" || got["has_credits"] != true {
		t.Fatalf("base credits lost: %v", p)
	}
	for _, k := range []string{"batches", "next_expiring_tranche", "batches_source", "batches_observed_at"} {
		if _, ok := got[k]; ok {
			t.Fatalf("batches past cutoff served (%s): %v", k, got)
		}
	}
	if p["next_expiring_tranche"] != nil {
		t.Fatalf("row tranche past cutoff served: %v", p)
	}
}

// Every engine path that serves a cached codex row applies the cached-batch
// cutoff, even when the enclosing row itself is fresh.
func TestEngineCodexPathsExpireCachedBatches(t *testing.T) {
	batchKeys := []string{"batches", "next_expiring_tranche", "batches_source", "batches_observed_at"}
	codexRow := func(now time.Time, source string, age time.Duration) row {
		exp := now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)
		tranche := row{"remaining": 23643., "expires_at": exp}
		return row{"provider": "codex", "available": true, "observed_at": now.Format(time.RFC3339Nano), "next_expiring_tranche": tranche,
			"credits": row{"balance": "26268", "has_credits": true, "unlimited": false, "next_expiring_tranche": tranche,
				"batches":        []any{row{"remaining": 23643., "expires_at": exp, "grant_type": "promotional_credit"}},
				"batches_source": source, "batches_observed_at": now.Add(-age).UTC().Format(time.RFC3339Nano)}}
	}
	check := func(t *testing.T, p row, keep bool) {
		t.Helper()
		credits := model.Obj(p["credits"])
		if credits["balance"] != "26268" || credits["has_credits"] != true || credits["unlimited"] != false {
			t.Fatalf("base credits lost: %v", credits)
		}
		for _, k := range batchKeys {
			if _, has := credits[k]; has != keep {
				t.Fatalf("credits %s present=%v want %v: %v", k, has, keep, credits)
			}
		}
		if (p["next_expiring_tranche"] != nil) != keep {
			t.Fatalf("row tranche present=%v want %v: %v", p["next_expiring_tranche"] != nil, keep, p)
		}
	}
	newEngine := func(t *testing.T) *Engine {
		cfg := Config{Home: t.TempDir(), CodexTTL: time.Hour, CodexDiskTTL: time.Hour, CacheTTL: time.Hour, StaleTTL: time.Hour}
		return New(cfg, Registry{Providers: map[string]ProviderCollector{"codex": ProviderFunc(func(context.Context, Options) (row, error) {
			return nil, nil
		})}})
	}
	cases := []struct {
		name   string
		source string
		age    time.Duration
		keep   bool
	}{
		{"cached past cutoff", "cached", providers.CodexBatchesCacheTTL + time.Minute, false},
		{"cached within cutoff", "cached", 5 * time.Hour, true},
		{"live past cutoff", "live", 7 * time.Hour, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("memory", func(t *testing.T) {
				e := newEngine(t)
				now := time.Now()
				orig := codexRow(now, tc.source, tc.age)
				e.codex[true] = entry[row]{saved: now, value: orig}
				check(t, rowOf(e.cachedCodex(true, now)), tc.keep)
				if _, ok := model.Obj(orig["credits"])["batches"]; !ok {
					t.Fatal("memory cache mutated")
				}
			})
			t.Run("disk", func(t *testing.T) {
				e := newEngine(t)
				now := time.Now()
				disk := model.DiskCache{CachedAt: float64(now.UnixMicro()) / 1e6, Payload: codexRow(now, tc.source, tc.age)}
				if err := store.WriteJSON(e.cfg.CodexPath, disk); err != nil {
					t.Fatal(err)
				}
				check(t, rowOf(e.cachedCodex(false, now)), tc.keep)
			})
			t.Run("aggregate", func(t *testing.T) {
				e := newEngine(t)
				now := time.Now()
				orig := codexRow(now, tc.source, tc.age)
				e.cache[false] = entry[model.Quota]{saved: now, value: model.Quota{Providers: model.Records{"codex": orig}}}
				q := e.Quota(t.Context(), false, false)
				if !q.CacheHit {
					t.Fatal("aggregate cache missed")
				}
				check(t, q.Providers["codex"], tc.keep)
				if _, ok := model.Obj(orig["credits"])["batches"]; !ok {
					t.Fatal("aggregate cache mutated")
				}
			})
			t.Run("stale_and_cached_provider", func(t *testing.T) {
				e := newEngine(t)
				now := time.Now()
				e.good["codex"] = entry[row]{saved: now, value: codexRow(now, tc.source, tc.age)}
				check(t, rowOf(e.stale("codex", "probe_error", "x")), tc.keep)
				check(t, e.CachedProvider(t.Context(), "codex"), tc.keep)
			})
		})
	}
}

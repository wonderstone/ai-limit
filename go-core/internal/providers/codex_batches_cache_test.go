package providers

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	promoExpiry = "2027-01-20T00:00:00Z"
	autoExpiry  = "2027-12-01T00:00:00Z"
)

// codexStub serves the Codex web requests. When fail is set, the
// remaining_balance call fails with HTTP 500; status overrides that code.
type codexStub struct {
	balance     string
	usage       string // raw usage body; default derives from balance
	details     string // raw expiring_balance_details; default two batches
	omitDetails bool   // drop expiring_balance_details entirely
	fail        bool
	status      int
	block       bool // wait for the request deadline instead of answering
	calls       int
}

func (st *codexStub) client(t *testing.T, now *time.Time) *Client {
	t.Helper()
	return &Client{Now: func() time.Time { return *now }, HTTP: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		reply := func(code int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		switch {
		case r.URL.Path == "/backend-api/codex/usage":
			if st.usage != "" {
				return reply(200, st.usage)
			}
			return reply(200, `{"credits":{"balance":"`+st.balance+`","has_credits":true,"unlimited":false}}`)
		case strings.HasSuffix(r.URL.Path, "/remaining_balance"):
			st.calls++
			if st.block {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			if st.status != 0 {
				return reply(st.status, "sentinel")
			}
			if st.fail {
				return reply(500, "sentinel")
			}
			if st.omitDetails {
				return reply(200, `{"balance":"`+st.balance+`"}`)
			}
			details := st.details
			if details == "" {
				details = `[{"amount_remaining":"2625","amount_granted":"2625","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"},` +
					`{"amount_remaining":"23643","amount_granted":"25000","grant_type":"promotional_credit","expiry_date":"` + promoExpiry + `"}]`
			}
			return reply(200, `{"balance":"`+st.balance+`","expiring_balance_details":`+details+`}`)
		}
		t.Errorf("unexpected path %s", r.URL.Path)
		return reply(404, "")
	})}}
}

func codexSession(dir string) Session {
	return Session{Token: "tok", AccountID: "acct_1", CacheDir: dir}
}

func codexCreditsOf(t *testing.T, c *Client, s Session) Data {
	t.Helper()
	d, err := c.Codex(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	return obj(d["credits"])
}

func batchRows(credits Data) []Data {
	var rows []Data
	for _, v := range arr(credits["batches"]) {
		rows = append(rows, obj(v))
	}
	return rows
}

func assertBaseOnly(t *testing.T, credits Data, balance string) {
	t.Helper()
	if credits["balance"] != balance || credits["has_credits"] != true {
		t.Fatalf("base credits lost: %v", credits)
	}
	for _, k := range []string{"batches", "next_expiring_tranche", "batches_source", "batches_observed_at"} {
		if _, ok := credits[k]; ok {
			t.Fatalf("fail-closed credits carry %s: %v", k, credits)
		}
	}
}

// seed writes a live cache at t0 through the real live path.
func seed(t *testing.T, dir string, t0 time.Time) {
	t.Helper()
	now := t0
	st := &codexStub{balance: "26268"}
	credits := codexCreditsOf(t, st.client(t, &now), codexSession(dir))
	if credits["batches_source"] != "live" {
		t.Fatalf("seed not live: %v", credits)
	}
}

func TestCodexBatchesLiveWritesCache(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	st := &codexStub{balance: "26268"}
	credits := codexCreditsOf(t, st.client(t, &now), codexSession(dir))
	obs := now.Format(time.RFC3339Nano)
	if credits["batches_source"] != "live" || credits["batches_observed_at"] != obs || len(batchRows(credits)) != 2 {
		t.Fatalf("live credits: %v", credits)
	}
	info, err := os.Stat(filepath.Join(dir, codexBatchesCacheFile))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("cache file: %v %v", info, err)
	}
	cache, ok := loadCodexBatchesCache(dir)
	if !ok || cache.AccountID != "acct_1" || cache.Observed != obs || cache.Balance != 26268 || len(cache.Batches) != 2 {
		t.Fatalf("cache content: %+v", cache)
	}

	readOnly := t.TempDir()
	s := codexSession(readOnly)
	s.CacheReadOnly = true
	if credits := codexCreditsOf(t, st.client(t, &now), s); credits["batches_source"] != "live" {
		t.Fatalf("read-only live credits: %v", credits)
	}
	if entries, _ := os.ReadDir(readOnly); len(entries) != 0 {
		t.Fatalf("read-only session wrote %v", entries)
	}
}

func TestCodexBatchesCachedOnTransientFailure(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	seed(t, dir, t0)
	now := t0.Add(time.Hour)
	for name, st := range map[string]*codexStub{
		"http500": {balance: "26268", fail: true},
		"timeout": {balance: "26268", block: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := st.client(t, &now)
			if st.block {
				c.Timeout = 50 * time.Millisecond
			}
			s := codexSession(dir)
			s.CacheReadOnly = true
			credits := codexCreditsOf(t, c, s)
			next := obj(credits["next_expiring_tranche"])
			want := 28*24 - 1.0 // 2027-01-20 minus 2026-12-23T01:00Z
			if st.calls != 1 || credits["batches_source"] != "cached" || credits["batches_observed_at"] != t0.Format(time.RFC3339Nano) ||
				len(batchRows(credits)) != 2 || next["expires_at"] != promoExpiry || next["remaining"] != 23643. || next["granted"] != 25000. ||
				next["hours_to_expire"] != want || next["urgency"] != "normal" || next["overlap_count"] != 2 {
				t.Fatalf("cached credits: %v", credits)
			}
		})
	}
	if cache, ok := loadCodexBatchesCache(dir); !ok || cache.Balance != 26268 || cache.Observed != t0.Format(time.RFC3339Nano) {
		t.Fatalf("cached read changed the cache: %+v", cache)
	}
}

func TestCodexBatchesCachedFIFODeduction(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	seed(t, dir, t0)
	now := t0.Add(2 * time.Hour)

	// Partial promo burn: 23643 -> 500, auto-recharge untouched.
	st := &codexStub{balance: "3125", fail: true}
	credits := codexCreditsOf(t, st.client(t, &now), codexSession(dir))
	rows := batchRows(credits)
	next := obj(credits["next_expiring_tranche"])
	if credits["batches_source"] != "cached" || len(rows) != 2 ||
		rows[0]["grant_type"] != "promotional_credit" || rows[0]["remaining"] != 500. || rows[0]["granted"] != 25000. ||
		rows[1]["grant_type"] != "auto_recharge_credit" || rows[1]["remaining"] != 2625. ||
		next["expires_at"] != promoExpiry || next["remaining"] != 500. {
		t.Fatalf("partial burn: %v", credits)
	}

	// Full promo exhaustion: the promo batch is dropped and the next
	// tranche is auto-recharge, so nothing downstream burns it as promo.
	st = &codexStub{balance: "2625", fail: true}
	credits = codexCreditsOf(t, st.client(t, &now), codexSession(dir))
	rows = batchRows(credits)
	next = obj(credits["next_expiring_tranche"])
	if credits["batches_source"] != "cached" || len(rows) != 1 || rows[0]["grant_type"] != "auto_recharge_credit" ||
		next["expires_at"] != autoExpiry || next["remaining"] != 2625. || next["overlap_count"] != 1 {
		t.Fatalf("full exhaustion: %v", credits)
	}

	// The cache itself is never mutated by deduction.
	if cache, ok := loadCodexBatchesCache(dir); !ok || cache.Balance != 26268 || num(cache.Batches[0]["remaining"]) != 23643 {
		t.Fatalf("deduction mutated the cache: %+v", cache)
	}

	// Nothing left at all: no empty cached batches.
	st = &codexStub{balance: "0", fail: true}
	assertBaseOnly(t, codexCreditsOf(t, st.client(t, &now), codexSession(dir)), "0")
}

func cacheExists(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, codexBatchesCacheFile))
	return err == nil
}

func TestCodexBatchesAuthoritativeEmptyClearsCache(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	now := t0.Add(time.Hour)
	cases := []struct {
		name string
		live *codexStub
	}{
		{"empty_then_transient", &codexStub{balance: "26268", details: "[]"}},
		{"zero_then_transient", &codexStub{balance: "0"}},
		{"no_credits_then_transient", &codexStub{balance: "26268", usage: `{"credits":{"balance":"26268","has_credits":false,"unlimited":false}}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			seed(t, dir, t0)
			credits := codexCreditsOf(t, tc.live.client(t, &now), codexSession(dir))
			for _, k := range []string{"batches", "batches_source", "batches_observed_at"} {
				if _, ok := credits[k]; ok {
					t.Fatalf("live empty carries %s: %v", k, credits)
				}
			}
			if cacheExists(dir) {
				t.Fatal("authoritative empty kept the cache")
			}
			st := &codexStub{balance: "26268", fail: true}
			assertBaseOnly(t, codexCreditsOf(t, st.client(t, &now), codexSession(dir)), "26268")
		})
	}

	// A read-only consumer never deletes the producer's cache.
	dir := t.TempDir()
	seed(t, dir, t0)
	s := codexSession(dir)
	s.CacheReadOnly = true
	codexCreditsOf(t, (&codexStub{balance: "0"}).client(t, &now), s)
	if !cacheExists(dir) {
		t.Fatal("read-only session cleared the cache")
	}
}

func TestCodexBatchesDetailFailures(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	now := t0.Add(time.Hour)

	for name, details := range map[string]string{"object": "{}", "missing": "", "unparseable": `[{"amount_remaining":"x"}]`} {
		t.Run("malformed_detail_"+name, func(t *testing.T) {
			dir := t.TempDir()
			seed(t, dir, t0)
			st := &codexStub{balance: "26268", details: details, omitDetails: details == ""}
			credits := codexCreditsOf(t, st.client(t, &now), codexSession(dir))
			if credits["batches_source"] != "cached" || len(batchRows(credits)) != 2 || !cacheExists(dir) {
				t.Fatalf("malformed detail credits: %v", credits)
			}
		})
	}

	for _, code := range []int{401, 403} {
		t.Run("forbidden_detail_"+strconv.Itoa(code), func(t *testing.T) {
			dir := t.TempDir()
			seed(t, dir, t0)
			st := &codexStub{balance: "26268", status: code}
			assertBaseOnly(t, codexCreditsOf(t, st.client(t, &now), codexSession(dir)), "26268")
			if st.calls != 1 {
				t.Fatalf("remaining_balance calls %d", st.calls)
			}
		})
	}

	t.Run("usage_account_differs", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, t0)
		before, _ := os.ReadFile(filepath.Join(dir, codexBatchesCacheFile))
		for _, fail := range []bool{false, true} {
			st := &codexStub{balance: "26268", fail: fail, usage: `{"account_id":"acct_2","credits":{"balance":"26268","has_credits":true,"unlimited":false}}`}
			assertBaseOnly(t, codexCreditsOf(t, st.client(t, &now), codexSession(dir)), "26268")
			if st.calls != 0 {
				t.Fatalf("remaining_balance called on account mismatch (fail=%v)", fail)
			}
		}
		// Zero for the other account must not clear this account's cache either.
		st := &codexStub{usage: `{"account_id":"acct_2","credits":{"balance":"0","has_credits":false}}`}
		codexCreditsOf(t, st.client(t, &now), codexSession(dir))
		after, _ := os.ReadFile(filepath.Join(dir, codexBatchesCacheFile))
		if string(before) != string(after) {
			t.Fatal("account mismatch touched the cache")
		}
		fresh := t.TempDir()
		st = &codexStub{balance: "26268", usage: `{"account_id":"acct_2","credits":{"balance":"26268","has_credits":true,"unlimited":false}}`}
		codexCreditsOf(t, st.client(t, &now), codexSession(fresh))
		if cacheExists(fresh) {
			t.Fatal("account mismatch wrote a cache")
		}
	})
}

func TestCodexBatchesCacheFailsClosed(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	write := func(t *testing.T, cache codexBatchesCache) string {
		dir := t.TempDir()
		saveCodexBatchesCache(dir, cache)
		return dir
	}
	batches := func(promoExp string) []Data {
		return []Data{
			{"remaining": 23643., "granted": 25000., "grant_type": "promotional_credit", "expires_at": promoExp},
			{"remaining": 2625., "granted": 2625., "grant_type": "auto_recharge_credit", "expires_at": autoExpiry},
		}
	}
	good := func() codexBatchesCache {
		return codexBatchesCache{AccountID: "acct_1", Observed: t0.Format(time.RFC3339Nano), Balance: 26268, Batches: batches(promoExpiry)}
	}
	corrupt := t.TempDir()
	if err := os.WriteFile(filepath.Join(corrupt, codexBatchesCacheFile), []byte(`{"account_id":"acct_1",`), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, balance string
		now           time.Time
		dir           func(t *testing.T) string
	}{
		{"balance increased", "26300", t0.Add(time.Hour), func(t *testing.T) string { return write(t, good()) }},
		{"account mismatch", "26268", t0.Add(time.Hour), func(t *testing.T) string {
			c := good()
			c.AccountID = "acct_2"
			return write(t, c)
		}},
		{"older than ttl", "26268", t0.Add(CodexBatchesCacheTTL + time.Second), func(t *testing.T) string { return write(t, good()) }},
		{"future clock skew", "26268", t0.Add(-6 * time.Second), func(t *testing.T) string { return write(t, good()) }},
		{"expired earliest batch", "26268", t0.Add(time.Hour), func(t *testing.T) string {
			c := good()
			c.Batches = batches(t0.Add(30 * time.Minute).Format(time.RFC3339))
			return write(t, c)
		}},
		{"corrupt json", "26268", t0.Add(time.Hour), func(*testing.T) string { return corrupt }},
		{"missing file", "26268", t0.Add(time.Hour), func(t *testing.T) string { return t.TempDir() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := tc.now
			st := &codexStub{balance: tc.balance, fail: true}
			s := codexSession(tc.dir(t))
			s.CacheReadOnly = true
			assertBaseOnly(t, codexCreditsOf(t, st.client(t, &now), s), tc.balance)
		})
	}

	// A symlinked cache is refused even when its target is valid.
	src := write(t, good())
	link := t.TempDir()
	if err := os.Symlink(filepath.Join(src, codexBatchesCacheFile), filepath.Join(link, codexBatchesCacheFile)); err != nil {
		t.Fatal(err)
	}
	if got := (&Client{}).cachedCodexCredits(Data{"balance": "26268", "has_credits": true}, link, "acct_1", t0); got != nil {
		t.Fatalf("symlinked cache accepted: %v", got)
	}
}

// A read-only daemon that saw an authoritative empty or zero state must not
// resurrect the producer's older file, and must not touch it either.
func TestCodexBatchesReadOnlyInvalidation(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		live codexStub
	}{
		{"live_empty", codexStub{balance: "26268", details: "[]"}},
		{"zero_balance", codexStub{balance: "0"}},
		{"no_credits", codexStub{balance: "26268", usage: `{"credits":{"balance":"26268","has_credits":false,"unlimited":false}}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			seed(t, dir, t0)
			path := filepath.Join(dir, codexBatchesCacheFile)
			before, _ := os.ReadFile(path)
			now := t0.Add(time.Hour)
			st := tc.live
			c := st.client(t, &now) // one daemon client across all reads
			s := codexSession(dir)
			s.CacheReadOnly = true
			codexCreditsOf(t, c, s)

			now = now.Add(time.Minute)
			st.usage, st.balance, st.details, st.fail = "", "26268", "", true
			assertBaseOnly(t, codexCreditsOf(t, c, s), "26268")
			if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
				t.Fatalf("read-only daemon touched the cache: %v", err)
			}

			// The producer later writes a newer inventory: it is accepted.
			seed(t, dir, now.Add(time.Minute))
			now = now.Add(2 * time.Minute)
			if credits := codexCreditsOf(t, c, s); credits["batches_source"] != "cached" || len(batchRows(credits)) != 2 {
				t.Fatalf("newer producer cache refused: %v", credits)
			}
		})
	}
}

// A partially malformed live detail array must not replace a complete cache.
func TestCodexBatchesPartialDetailsKeepCache(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	full := `[{"amount_remaining":"2000","amount_granted":"2000","grant_type":"promotional_credit","expiry_date":"` + promoExpiry + `"},` +
		`{"amount_remaining":"1000","amount_granted":"1000","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}]`
	now := t0
	if credits := codexCreditsOf(t, (&codexStub{balance: "3000", details: full}).client(t, &now), codexSession(dir)); credits["batches_source"] != "live" {
		t.Fatalf("seed not live: %v", credits)
	}
	path := filepath.Join(dir, codexBatchesCacheFile)
	before, _ := os.ReadFile(path)

	check := func(credits Data) {
		t.Helper()
		rows := batchRows(credits)
		if credits["batches_source"] != "cached" || len(rows) != 2 ||
			rows[0]["grant_type"] != "promotional_credit" || rows[0]["remaining"] != 2000. ||
			rows[1]["grant_type"] != "auto_recharge_credit" || rows[1]["remaining"] != 1000. {
			t.Fatalf("partial details credits: %v", credits)
		}
	}
	now = t0.Add(time.Hour)
	partial := `[{"amount_remaining":"2000","grant_type":"promotional_credit","expiry_date":"not-a-date"},` +
		`{"amount_remaining":"1000","amount_granted":"1000","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}]`
	st := &codexStub{balance: "3000", details: partial}
	c := st.client(t, &now)
	check(codexCreditsOf(t, c, codexSession(dir)))
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("partial details overwrote the cache")
	}
	st.fail = true
	check(codexCreditsOf(t, c, codexSession(dir)))

	// Batches that cannot cover the live balance are not a complete inventory.
	st = &codexStub{balance: "3000", details: `[{"amount_remaining":"1000","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}]`}
	check(codexCreditsOf(t, st.client(t, &now), codexSession(dir)))
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("uncovered balance overwrote the cache")
	}

	// An unparseable or negative remaining amount, even beside a row that
	// covers the balance, is not a complete inventory.
	promo := `{"amount_remaining":"3000","grant_type":"promotional_credit","expiry_date":"` + promoExpiry + `"}`
	for name, bad := range map[string]string{
		"unparseable": `{"amount_remaining":"bad","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}`,
		"missing":     `{"grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}`,
		"negative":    `{"amount_remaining":"-1","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}`,
		"nan":         `{"amount_remaining":"NaN","grant_type":"auto_recharge_credit","expiry_date":"` + autoExpiry + `"}`,
	} {
		st = &codexStub{balance: "3000", details: "[" + promo + "," + bad + "]"}
		check(codexCreditsOf(t, st.client(t, &now), codexSession(dir)))
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatalf("%s remaining overwrote the cache", name)
		}
	}

	// More than 128 rows cannot all be retained, so the array is rejected
	// even when the first 128 are valid and cover the balance.
	rows := []string{promo}
	for len(rows) < 128 {
		rows = append(rows, `{"amount_remaining":"0","grant_type":"auto_recharge_credit","expiry_date":"`+autoExpiry+`"}`)
	}
	for name, extra := range map[string]string{"non_object": `"junk"`, "extra_row": rows[1]} {
		st = &codexStub{balance: "3000", details: "[" + strings.Join(append(rows[:128:128], extra), ",") + "]"}
		check(codexCreditsOf(t, st.client(t, &now), codexSession(dir)))
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatalf("129-row %s overwrote the cache", name)
		}
	}
	// Exactly 128 valid rows remain a usable live inventory.
	st = &codexStub{balance: "3000", details: "[" + strings.Join(rows, ",") + "]"}
	if credits := codexCreditsOf(t, st.client(t, &now), codexSession(t.TempDir())); credits["batches_source"] != "live" {
		t.Fatalf("128 valid rows not live: %v", credits)
	}
}

func TestCodexBatchInvalidatedWatermark(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	c := &Client{}
	if c.CodexBatchInvalidated(t0) {
		t.Fatal("no watermark yet")
	}
	c.clearCodexBatchesCache(Session{CacheReadOnly: true}, "acct_1", t0)
	if !c.CodexBatchInvalidated(t0) || !c.CodexBatchInvalidated(t0.Add(-time.Second)) || c.CodexBatchInvalidated(t0.Add(time.Nanosecond)) {
		t.Fatal("watermark comparison")
	}
}

// CodexLocalBatchInvalidated scopes an observation this client served for
// one account to that account's watermark; unknown, ambiguous or evicted
// observations stay unscoped. CodexBatchInvalidated never consults the
// provenance map: an external row may share a local row's timestamp.
func TestCodexBatchInvalidatedAccountScoped(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	obsA, obsB, unknown := now.Add(-3*time.Hour), now.Add(-2*time.Hour), now.Add(-90*time.Minute)
	c := &Client{}
	c.noteCodexBatchOrigin(obsA, "acct_A", now)
	c.noteCodexBatchOrigin(obsB, "acct_B", now)
	c.clearCodexBatchesCache(Session{CacheReadOnly: true}, "acct_A", now.Add(-time.Hour))
	if !c.CodexLocalBatchInvalidated(obsA) || !c.CodexBatchInvalidated(obsA) {
		t.Fatal("same-account observation not invalidated")
	}
	if c.CodexLocalBatchInvalidated(obsB) {
		t.Fatal("other account's empty read invalidated acct_B's local batches")
	}
	if !c.CodexBatchInvalidated(obsB) {
		t.Fatal("unscoped check consulted acct_B's local provenance")
	}
	if !c.CodexLocalBatchInvalidated(unknown) || !c.CodexBatchInvalidated(unknown) {
		t.Fatal("unknown observation must use the all-accounts check")
	}
	c.noteCodexBatchOrigin(obsB, "acct_A", now) // same instant, second account
	if !c.CodexLocalBatchInvalidated(obsB) || !c.CodexBatchInvalidated(obsB) {
		t.Fatal("ambiguous observation must use the all-accounts check")
	}
	c.clearCodexBatchesCache(Session{CacheReadOnly: true}, "acct_B", now)
	c.noteCodexBatchOrigin(now.Add(-time.Minute), "acct_B", now)
	if !c.CodexLocalBatchInvalidated(now.Add(-time.Minute)) || !c.CodexBatchInvalidated(now.Add(-time.Minute)) {
		t.Fatal("acct_B watermark ignored")
	}

	// Pruning and the cap keep the map bounded; evicted entries fail closed.
	c = &Client{}
	c.noteCodexBatchOrigin(now.Add(-CodexBatchesCacheTTL-time.Minute), "acct_B", now.Add(-CodexBatchesCacheTTL))
	for i := range codexBatchOriginCap + 5 {
		c.noteCodexBatchOrigin(now.Add(-time.Duration(i)*time.Second), "acct_B", now)
	}
	if n := len(c.codexBatchOrigin); n != codexBatchOriginCap {
		t.Fatalf("origin map size %d, want %d", n, codexBatchOriginCap)
	}
	c.clearCodexBatchesCache(Session{CacheReadOnly: true}, "acct_A", now)
	evicted := now.Add(-time.Duration(codexBatchOriginCap+4) * time.Second)
	if c.CodexLocalBatchInvalidated(now) || !c.CodexLocalBatchInvalidated(evicted) {
		t.Fatal("kept entry should be scoped, evicted entry unscoped")
	}
	if !c.CodexBatchInvalidated(now) || !c.CodexBatchInvalidated(evicted) {
		t.Fatal("unscoped check must ignore provenance")
	}
}

// A writable producer's authoritative empty for one account must not delete
// the batch file that holds another account's inventory; same-account,
// unscoped or corrupt files are removed.
func TestClearCodexBatchesCacheKeepsOtherAccountFile(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	exp := now.Add(30 * 24 * time.Hour).Format(time.RFC3339)
	seed := func(t *testing.T, dir, id string) {
		t.Helper()
		saveCodexBatchesCache(dir, codexBatchesCache{AccountID: id, Observed: now.Add(-time.Hour).Format(time.RFC3339Nano), Balance: 1000,
			Batches: []Data{{"remaining": 1000., "expires_at": exp, "grant_type": "promotional_credit"}}})
		if _, ok := loadCodexBatchesCache(dir); !ok {
			t.Fatal("seed cache unreadable")
		}
	}
	path := func(dir string) string { return filepath.Join(dir, codexBatchesCacheFile) }
	writable := func(dir string) Session { return Session{CacheDir: dir} }

	t.Run("other account preserved", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "acct_B")
		c := &Client{}
		c.clearCodexBatchesCache(writable(dir), "acct_A", now)
		if _, err := os.Stat(path(dir)); err != nil {
			t.Fatalf("acct_A empty deleted acct_B's cache: %v", err)
		}
		if _, ok := c.codexInvalidatedAt("acct_A"); !ok {
			t.Fatal("acct_A watermark not recorded")
		}
		credits := c.cachedCodexCredits(Data{"balance": 1000., "has_credits": true}, dir, "acct_B", now)
		if credits["batches_source"] != "cached" || len(arr(credits["batches"])) != 1 || credits["next_expiring_tranche"] == nil {
			t.Fatalf("acct_B cannot recover its batches: %v", credits)
		}
	})
	t.Run("same account removed", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "acct_B")
		(&Client{}).clearCodexBatchesCache(writable(dir), "acct_B", now)
		if _, err := os.Stat(path(dir)); !os.IsNotExist(err) {
			t.Fatalf("same-account empty kept the cache: %v", err)
		}
	})
	t.Run("unscoped removed", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "")
		(&Client{}).clearCodexBatchesCache(writable(dir), "acct_A", now)
		if _, err := os.Stat(path(dir)); !os.IsNotExist(err) {
			t.Fatalf("unscoped cache kept: %v", err)
		}
	})
	t.Run("corrupt removed", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(path(dir), []byte(`{"account_id":"acct_B",`), 0600); err != nil {
			t.Fatal(err)
		}
		(&Client{}).clearCodexBatchesCache(writable(dir), "acct_A", now)
		if _, err := os.Stat(path(dir)); !os.IsNotExist(err) {
			t.Fatalf("corrupt cache kept: %v", err)
		}
	})
	t.Run("unreadable preserved", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores 0000 permissions")
		}
		dir := t.TempDir()
		seed(t, dir, "acct_B")
		p := path(dir)
		if err := os.Chmod(p, 0000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0600) })
		(&Client{}).clearCodexBatchesCache(writable(dir), "acct_A", now)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("unreadable cache deleted when ownership was unknown: %v", err)
		}
	})
	t.Run("read-only never removes", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "acct_A")
		(&Client{}).clearCodexBatchesCache(Session{CacheDir: dir, CacheReadOnly: true}, "acct_A", now)
		if _, err := os.Stat(path(dir)); err != nil {
			t.Fatalf("read-only consumer removed the cache: %v", err)
		}
	})
}

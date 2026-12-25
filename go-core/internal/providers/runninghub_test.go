package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunningHubPointsAndCache(t *testing.T) {
	points := 23.62
	pages := 0
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Host != "www.runninghub.cn" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatal("bad request")
		}
		var post Data
		if err := json.NewDecoder(r.Body).Decode(&post); err != nil {
			t.Fatal(err)
		}
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			if len(post) != 1 || post["apikey"] != "sentinel" || r.Header.Get("Authorization") != "" {
				t.Fatal("wrong credentials")
			}
			fmt.Fprintf(w, `{"code":"0","data":{"remainMoney":"4.3470","currency":"cny","remainPoint":%v,"remainCoins":"28203","currentTaskCounts":"0"}}`, points)
		case "/uc/bill/v2/pointRecords":
			if r.Header.Get("Authorization") == "Bearer expired" {
				http.Error(w, "sentinel", 403)
				return
			}
			pages++
			if r.Header.Get("Authorization") != "Bearer web" || post["current"] != float64(pages) || post["size"] != 50.0 {
				t.Fatal("bad pagination")
			}
			if pages == 1 {
				io.WriteString(w, `{"code":0,"data":{"pages":"2","records":[
                    {"remainedUnit":"12000","expiredTime":"2026-12-09 22:27:00","gainTime":"2026-11-08 22:27:00","sourceTypeDesc":"bonus","amountUnit":400000},
                    {"remainedUnit":"1000","expiredTime":"2026-11-10 18:00:00"},
                    {"remainedUnit":"1000","expired":true},{"remainedUnit":"0"}]}}`)
			} else {
				io.WriteString(w, `{"code":0,"data":{"pages":2,"records":[
                    {"remainedUnit":"1620","sourceType":"other"},
                    {"remainedUnit":"10000","expiredTime":"2026-12-09 22:27:00"}]}}`)
			}
		default:
			t.Fatal("unexpected endpoint")
		}
	})
	s := Session{Token: "sentinel", SiteToken: "web", CacheDir: t.TempDir(), BaseURL: "https://www.runninghub.cn/"}
	d, err := c.RunningHub(t.Context(), s)
	batches := arr(d["point_batches"])
	if err != nil || d["remain_money"] != 4.347 || d["currency"] != "CNY" || d["legacy_remain_coins"] != 28203.0 || d["current_task_counts"] != 0 ||
		d["points_expiry_source"] != "browser live" || pages != 2 || len(batches) != 3 || d["points_expiring_next"] != 22.0 ||
		d["points_next_expiry"] != "2026-12-09T14:27:00Z" || obj(batches[0])["granted"] != 400.0 ||
		obj(batches[0])["granted_at"] != "2026-11-08T14:27:00Z" || obj(batches[2])["source"] != "other" {
		t.Fatal(d, err)
	}
	path := filepath.Join(s.CacheDir, runningHubPointsCache)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("cache permissions", err)
	}
	if b, err := os.ReadFile(path); err != nil || strings.Contains(string(b), "sentinel") {
		t.Fatal("unsafe cache")
	}
	s.SiteToken = "expired"
	d, err = c.RunningHub(t.Context(), s)
	if err != nil || d["points_expiry_source"] != "cached" || d["points_expiring_next"] != 22.0 {
		t.Fatal(d, err)
	}
	points = 900
	d, err = c.RunningHub(t.Context(), s)
	if err != nil || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil || d["points_next_expiry"] != nil {
		t.Fatal(d, err)
	}
}

func TestRunningHubPaginationLimit(t *testing.T) {
	pages := 0
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		pages++
		io.WriteString(w, `{"code":0,"data":{"pages":6,"records":[{"remainedUnit":1000}]}}`)
	})
	d, err := c.RunningHubPointsExpiry(t.Context(), Session{SiteToken: "token"})
	if err != nil || pages != 5 || len(arr(d["point_batches"])) != 5 {
		t.Fatal(d, err)
	}
}

func TestRunningHubBatchReconciliation(t *testing.T) {
	batches := []Data{{"remaining": 1000.0}}
	if !RunningHubBatchesMatch(batches, nil) || !RunningHubBatchesMatch(batches, 1050) || RunningHubBatchesMatch(batches, 1060) {
		t.Fatal("invalid tolerance")
	}
	for _, v := range []any{true, "1000", math.NaN(), math.Inf(1)} {
		if RunningHubBatchesMatch(batches, v) || RunningHubBatchesMatch([]Data{{"remaining": v}}, nil) {
			t.Fatalf("accepted invalid amount %v", v)
		}
	}
	for _, b := range []any{nil, []Data{}, []any{"bad"}, []Data{{"remaining": -1}}} {
		if RunningHubBatchesMatch(b, nil) {
			t.Fatal("accepted malformed batches")
		}
	}
}

func TestRunningHubClassifiesAndRedacts(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		auth bool
	}{
		{`{"code":412,"msg":"APIKey sentinel invalid"}`, true},
		{`{"code":409,"errorMessages":["token sentinel"]}`, true},
		{`{"code":500,"msg":"busy sentinel"}`, false},
		{`{"code":0,"data":{"remainCoins":200,"remainMoney":false,"remainPoint":"Inf"}}`, false},
		{`{"code":0}`, false},
	} {
		c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.raw) })
		_, err := c.RunningHub(t.Context(), Session{Token: "sentinel"})
		quotaError(t, err, tc.auth)
	}
}

func TestRunningHubRejectsUntrustedOrigin(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("sent key to unexpected origin") })
	for _, base := range []string{"https://example.com", "http://www.runninghub.ai", "https://sentinel@127.0.0.1", "https://www.runninghub.cn/?a=sentinel"} {
		_, err := c.RunningHub(t.Context(), Session{Token: "sentinel", BaseURL: base})
		quotaError(t, err, false)
	}
}

// A hanging optional site lookup must not discard the already-read wallet.
func TestRunningHubHangingExpiryKeepsWallet(t *testing.T) {
	dir := t.TempDir()
	saveRunningHubCache(dir, runningHubCache{Observed: "2026-11-10T09:00:00Z", Batches: []Data{
		{"source": "bonus", "remaining": 20.0, "expires_at": "2026-12-09T14:27:00Z"},
	}})
	var siteDeadline time.Duration
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			io.WriteString(w, `{"code":"0","data":{"remainMoney":"4.3470","currency":"cny","remainPoint":23.62}}`)
		case "/uc/bill/v2/pointRecords":
			d, _ := r.Context().Deadline()
			siteDeadline = time.Until(d)
			<-r.Context().Done()
		default:
			t.Error("unexpected endpoint")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	start := time.Now()
	d, err := c.RunningHubStatus(ctx, Session{Token: "key", SiteToken: "web", CacheDir: dir}, true)
	if err != nil || ctx.Err() != nil {
		t.Fatalf("wallet discarded: %v %v", err, ctx.Err())
	}
	if d["remain_money"] != 4.347 || d["remain_points"] != 23.62 || d["points_expiry_source"] != "cached" ||
		d["points_next_expiry"] != "2026-12-09T14:27:00Z" || d["points_expiring_next"] != 20.0 {
		t.Fatal(d)
	}
	if siteDeadline <= 0 || siteDeadline > 1100*time.Millisecond || time.Since(start) > 1400*time.Millisecond {
		t.Fatalf("site lookup not bounded: deadline %v elapsed %v", siteDeadline, time.Since(start))
	}

	// A mismatched cache is still reported as stale_mismatch, wallet intact.
	saveRunningHubCache(dir, runningHubCache{Observed: "2026-11-10T09:00:00Z", Batches: []Data{{"remaining": 900.0}}})
	ctx2, cancel2 := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel2()
	d, err = c.RunningHubStatus(ctx2, Session{Token: "key", SiteToken: "web", CacheDir: dir}, true)
	if err != nil || d["remain_points"] != 23.62 || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil {
		t.Fatal(d, err)
	}
}

// ai-limitd does not own the points cache: with CacheReadOnly it still falls
// back to the cache when the site lookup hangs, and a successful site read
// never creates or rewrites the cache file.
func TestRunningHubReadOnlyCache(t *testing.T) {
	path := func(dir string) string { return filepath.Join(dir, runningHubPointsCache) }
	hang := true
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			io.WriteString(w, `{"code":"0","data":{"remainMoney":"4.3470","currency":"cny","remainPoint":20}}`)
		case "/uc/bill/v2/pointRecords":
			if hang {
				<-r.Context().Done()
				return
			}
			io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[{"remainedUnit":5000,"amountUnit":5000,"sourceTypeDesc":"bonus","gainTime":"2026-11-01 00:00:00","expiredTime":"2026-12-01 00:00:00"},{"remainedUnit":15000,"amountUnit":15000,"sourceTypeDesc":"monthly","gainTime":"2026-11-01 00:00:00","expiredTime":"2026-12-20 00:00:00"}]}}`)
		default:
			t.Error("unexpected endpoint")
		}
	})
	status := func(s Session) Data {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		d, err := c.RunningHubStatus(ctx, s, true)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	dir := t.TempDir()
	saveRunningHubCache(dir, runningHubCache{Observed: "2026-11-10T09:00:00Z", Batches: []Data{
		{"source": "bonus", "remaining": 20.0, "expires_at": "2026-12-09T14:27:00Z"},
	}})
	before, err := os.ReadFile(path(dir))
	if err != nil {
		t.Fatal(err)
	}
	s := Session{Token: "key", SiteToken: "web", CacheDir: dir, CacheReadOnly: true}
	if d := status(s); d["points_expiry_source"] != "cached" || d["points_expiring_next"] != 20.0 {
		t.Fatalf("read-only cache not read on timeout: %v", d)
	}
	hang = false
	if d := status(s); d["points_expiry_source"] != "browser live" || d["points_expiring_next"] != 5.0 {
		t.Fatalf("live site read: %v", d)
	}
	if after, err := os.ReadFile(path(dir)); err != nil || string(after) != string(before) {
		t.Fatalf("read-only cache rewritten: %v", err)
	}

	empty := filepath.Join(t.TempDir(), "absent")
	if d := status(Session{Token: "key", SiteToken: "web", CacheDir: empty, CacheReadOnly: true}); d["points_expiry_source"] != "browser live" {
		t.Fatal(d)
	}
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Fatalf("read-only cache directory created: %v", err)
	}
	// The default still persists a successful site read.
	status(Session{Token: "key", SiteToken: "web", CacheDir: empty})
	if _, err := os.Stat(path(empty)); err != nil {
		t.Fatalf("writable cache not saved: %v", err)
	}
}

func TestRunningHubFIFOSpendDeduction(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	obs := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)
	jan9 := "2027-01-09T14:28:00Z"
	apr17 := "2027-04-17T14:28:00Z"

	t.Run("spend across multiple dated batches preserves original slice", func(t *testing.T) {
		orig := []Data{
			{"source": "promo", "remaining": 300.0, "expires_at": jan9},
			{"source": "monthly", "remaining": 11176.94, "expires_at": jan9},
			{"source": "bonus", "remaining": 1195.40, "expires_at": apr17},
		}
		got := runningHubFIFOSummary(orig, obs, 11271.37, now)
		if got == nil {
			t.Fatal("expected cached_fifo summary, got nil")
		}
		batches := arr(got["point_batches"])
		if got["points_expiry_source"] != "cached_fifo" ||
			got["points_expiry_observed_at"] != obs ||
			got["points_next_expiry"] != jan9 ||
			got["points_expiring_next"] != 10075.97 ||
			len(batches) != 2 ||
			obj(batches[0])["source"] != "monthly" || obj(batches[0])["remaining"] != 10075.97 ||
			obj(batches[1])["source"] != "bonus" || obj(batches[1])["remaining"] != 1195.4 {
			t.Fatalf("unexpected fifo summary: %#v", got)
		}
		// Original cached slice and its batch maps must remain unmutated.
		if len(orig) != 3 || orig[0]["remaining"] != 300.0 || orig[1]["remaining"] != 11176.94 || orig[2]["remaining"] != 1195.40 {
			t.Fatalf("original batches mutated: %#v", orig)
		}
	})

	t.Run("end-to-end RunningHubStatus uses cached_fifo and advances expiry group", func(t *testing.T) {
		livePoints := 11271.37
		c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/uc/openapi/accountStatus":
				fmt.Fprintf(w, `{"code":"0","data":{"remainMoney":"4.3470","currency":"cny","remainPoint":%v}}`, livePoints)
			case "/uc/bill/v2/pointRecords":
				http.Error(w, "expired", 403)
			default:
				t.Fatalf("unexpected endpoint %s", r.URL.Path)
			}
		})
		c.Now = func() time.Time { return now }
		dir := t.TempDir()
		saveRunningHubCache(dir, runningHubCache{
			Observed: obs,
			Batches: []Data{
				{"source": "bonus", "remaining": 1195.40, "expires_at": apr17},
				{"source": "promo", "remaining": 300.0, "expires_at": jan9},
				{"source": "monthly", "remaining": 11176.94, "expires_at": jan9},
			},
		})
		s := Session{Token: "key", SiteToken: "expired", CacheDir: dir}

		// Partial spend into first expiry group.
		d, err := c.RunningHub(t.Context(), s)
		batches := arr(d["point_batches"])
		if err != nil || d["points_expiry_source"] != "cached_fifo" ||
			d["points_next_expiry"] != jan9 || d["points_expiring_next"] != 10075.97 ||
			len(batches) != 2 || obj(batches[0])["remaining"] != 10075.97 || obj(batches[1])["remaining"] != 1195.4 {
			t.Fatalf("unexpected partial spend result: %#v err=%v", d, err)
		}

		// Spend consuming the entire first expiry group advances next expiry to Apr 17.
		livePoints = 800.0
		d, err = c.RunningHub(t.Context(), s)
		batches = arr(d["point_batches"])
		if err != nil || d["points_expiry_source"] != "cached_fifo" ||
			d["points_next_expiry"] != apr17 || d["points_expiring_next"] != 800.0 ||
			len(batches) != 1 || obj(batches[0])["source"] != "bonus" || obj(batches[0])["remaining"] != 800.0 {
			t.Fatalf("expected expiry advance to Apr 17: %#v err=%v", d, err)
		}

		// Top-up / new grant (live > activeSum) -> stale_mismatch.
		livePoints = 15000.0
		d, err = c.RunningHub(t.Context(), s)
		if err != nil || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil || d["points_next_expiry"] != nil {
			t.Fatalf("expected stale_mismatch on top-up: %#v err=%v", d, err)
		}

		// Zero live balance -> stale_mismatch.
		livePoints = 0
		d, err = c.RunningHub(t.Context(), s)
		if err != nil || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil || d["points_next_expiry"] != nil {
			t.Fatalf("expected stale_mismatch on zero live balance: %#v err=%v", d, err)
		}
	})

	t.Run("fail-closed guards return stale_mismatch", func(t *testing.T) {
		dated := []Data{
			{"source": "monthly", "remaining": 1000.0, "expires_at": jan9},
			{"source": "bonus", "remaining": 500.0, "expires_at": apr17},
		}
		livePoints := 400.0
		c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/uc/openapi/accountStatus":
				fmt.Fprintf(w, `{"code":"0","data":{"remainMoney":"1.0","currency":"cny","remainPoint":%v}}`, livePoints)
			case "/uc/bill/v2/pointRecords":
				http.Error(w, "expired", 403)
			default:
				t.Fatalf("unexpected endpoint %s", r.URL.Path)
			}
		})
		c.Now = func() time.Time { return now }

		cases := []struct {
			name     string
			observed string
			batches  []Data
			live     float64
		}{
			{
				name:     "cache older than 35 days",
				observed: now.Add(-(runningHubCacheMaxAge + time.Second)).Format(time.RFC3339Nano),
				batches:  dated,
				live:     400.0,
			},
			{
				name:     "future observed_at",
				observed: now.Add(6 * time.Second).Format(time.RFC3339Nano),
				batches:  dated,
				live:     400.0,
			},
			{
				name:     "undated-only surviving batch after dated batches consumed",
				observed: obs,
				batches: []Data{
					{"source": "monthly", "remaining": 1000.0, "expires_at": jan9},
					{"source": "permanent", "remaining": 500.0},
				},
				live: 400.0,
			},
			{
				name:     "negative batch remaining",
				observed: obs,
				batches: []Data{
					{"source": "bad", "remaining": -10.0, "expires_at": jan9},
					{"source": "monthly", "remaining": 1000.0, "expires_at": apr17},
				},
				live: 400.0,
			},
			{
				name:     "string batch remaining",
				observed: obs,
				batches: []Data{
					{"source": "bad", "remaining": "1000", "expires_at": jan9},
				},
				live: 400.0,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				saveRunningHubCache(dir, runningHubCache{Observed: tc.observed, Batches: tc.batches})
				livePoints = tc.live
				d, err := c.RunningHub(t.Context(), Session{Token: "key", SiteToken: "expired", CacheDir: dir})
				if err != nil || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil || d["points_next_expiry"] != nil {
					t.Fatalf("%s: expected stale_mismatch, got %#v err=%v", tc.name, d, err)
				}
			})
		}

		// Non-JSON-representable or type-invalid inputs tested directly on helper.
		for _, tc := range []struct {
			name     string
			batches  []Data
			observed string
			live     any
		}{
			{"NaN remaining", []Data{{"remaining": math.NaN(), "expires_at": jan9}}, obs, 100.0},
			{"Inf remaining", []Data{{"remaining": math.Inf(1), "expires_at": jan9}}, obs, 100.0},
			{"bool remaining", []Data{{"remaining": true, "expires_at": jan9}}, obs, 100.0},
			{"nil batch element", []Data{nil, {"remaining": 1000.0, "expires_at": jan9}}, obs, 100.0},
			{"string live", dated, obs, "400"},
			{"bool live", dated, obs, true},
			{"NaN live", dated, obs, math.NaN()},
			{"Inf live", dated, obs, math.Inf(1)},
			{"negative live", dated, obs, -5.0},
			{"equal live not spend", dated, obs, 1500.0},
			{"empty observed", dated, "", 400.0},
			{"invalid observed", dated, "not-a-time", 400.0},
			{"zero observed", dated, (time.Time{}).Format(time.RFC3339Nano), 400.0},
			{"malformed expires_at", []Data{{"remaining": 1000.0, "expires_at": "bad-date"}}, obs, 400.0},
		} {
			if got := runningHubFIFOSummary(tc.batches, tc.observed, tc.live, now); got != nil {
				t.Fatalf("%s: expected nil, got %#v", tc.name, got)
			}
		}

		// Verify []any conversion helper handles both valid and malformed slices safely.
		if got := runningHubDataSlice([]any{Data{"remaining": 1000.0, "expires_at": jan9}}); len(got) != 1 {
			t.Fatalf("expected 1 batch from []any, got %#v", got)
		}
		if got := runningHubDataSlice([]any{"bad"}); got != nil {
			t.Fatalf("expected nil from malformed []any, got %#v", got)
		}
	})
}

func TestRunningHubSiteTokensFallback(t *testing.T) {
	points := 220.0
	var attempts []string
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			fmt.Fprintf(w, `{"code":"0","data":{"remainMoney":"4.3470","currency":"cny","remainPoint":%v}}`, points)
		case "/uc/bill/v2/pointRecords":
			auth := r.Header.Get("Authorization")
			attempts = append(attempts, auth)
			if auth != "Bearer valid-canary" {
				http.Error(w, "expired", 403)
				return
			}
			io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[
				{"remainedUnit":"120000","expiredTime":"2026-12-09 22:27:00","gainTime":"2026-11-08 22:27:00","sourceTypeDesc":"bonus","amountUnit":200000},
				{"remainedUnit":"100000","expiredTime":"2027-01-09 22:27:00","gainTime":"2026-11-09 22:27:00","sourceTypeDesc":"monthly","amountUnit":100000}
			]}}`)
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})

	dir := t.TempDir()

	// (a) Expired first token + valid second token succeeds with "browser live" and writes 0600 cache.
	d, err := c.RunningHub(t.Context(), Session{
		Token:      "sentinel",
		SiteToken:  "expired-chrome",
		SiteTokens: []string{"expired-chrome", " valid-canary "},
		CacheDir:   dir,
	})
	batches := arr(d["point_batches"])
	if err != nil || d["points_expiry_source"] != "browser live" || len(batches) != 2 ||
		d["points_next_expiry"] != "2026-12-09T14:27:00Z" || d["points_expiring_next"] != 120.0 {
		t.Fatalf("expected fallback to valid second token: %#v err=%v", d, err)
	}
	if !slices.Equal(attempts, []string{"Bearer expired-chrome", "Bearer valid-canary"}) {
		t.Fatalf("unexpected token attempt order: %v", attempts)
	}
	cachePath := filepath.Join(dir, runningHubPointsCache)
	info, err := os.Stat(cachePath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 cache file, got info=%v err=%v", info, err)
	}
	if raw, err := os.ReadFile(cachePath); err != nil || strings.Contains(string(raw), "valid-canary") || strings.Contains(string(raw), "sentinel") {
		t.Fatalf("cache file unreadable or leaked credentials: err=%v", err)
	}

	// (b) Duplicate expired tokens (including whitespace padding & empty strings) are only attempted once.
	attempts = nil
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "sentinel",
		SiteToken:  "expired-dup",
		SiteTokens: []string{"", "   ", "expired-dup", " expired-dup ", "expired-second", "expired-second"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "cached" || d["points_expiring_next"] != 120.0 {
		t.Fatalf("expected cached fallback when all tokens expired: %#v err=%v", d, err)
	}
	if !slices.Equal(attempts, []string{"Bearer expired-dup", "Bearer expired-second"}) {
		t.Fatalf("duplicate expired tokens were retried: %v", attempts)
	}

	// (c) All tokens expired falls back to cached_fifo on spend and stale_mismatch on top-up.
	points = 150.0
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "sentinel",
		SiteTokens: []string{"expired-a", "expired-b"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "cached_fifo" ||
		d["points_next_expiry"] != "2026-12-09T14:27:00Z" || d["points_expiring_next"] != 50.0 {
		t.Fatalf("expected cached_fifo fallback: %#v err=%v", d, err)
	}

	points = 900.0
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "sentinel",
		SiteTokens: []string{"expired-a", "expired-b"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil || d["points_next_expiry"] != nil {
		t.Fatalf("expected stale_mismatch fallback: %#v err=%v", d, err)
	}

	// (d) Session with SiteTokens stays redacted across String, GoString, and MarshalJSON.
	redacted := Session{SiteTokens: []string{"secret"}}
	if got := redacted.String(); got != "[redacted session]" {
		t.Fatalf("Session.String() = %q, want [redacted session]", got)
	}
	if got := redacted.GoString(); got != "[redacted session]" {
		t.Fatalf("Session.GoString() = %q, want [redacted session]", got)
	}
	if raw, err := json.Marshal(redacted); err != nil || string(raw) != `"[redacted session]"` || strings.Contains(string(raw), "secret") {
		t.Fatalf("Session.MarshalJSON() = %s err=%v", string(raw), err)
	}
}

func TestRunningHubMultiAccountRejectionAndCacheIsolation(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	obs := now.Add(-2 * time.Hour).Format(time.RFC3339Nano)
	var attempts []string
	livePoints := 1000.0
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			fmt.Fprintf(w, `{"code":"0","data":{"remainMoney":"10.0","currency":"cny","remainPoint":%v}}`, livePoints)
		case "/uc/bill/v2/pointRecords":
			auth := r.Header.Get("Authorization")
			attempts = append(attempts, auth)
			switch auth {
			case "Bearer expired-p1":
				http.Error(w, "expired", 403)
			case "Bearer acct-b-p2":
				// Different RunningHub account (500 pts vs Account A's 1000 pts).
				io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[
					{"remainedUnit":"500000","amountUnit":500000,"sourceTypeDesc":"acct-b","gainTime":"2026-12-01 10:00:00","expiredTime":"2027-02-01 22:00:00"}
				]}}`)
			case "Bearer acct-a-p3":
				io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[
					{"remainedUnit":"600000","amountUnit":600000,"sourceTypeDesc":"acct-a-early","gainTime":"2026-12-01 10:00:00","expiredTime":"2027-01-10 22:00:00"},
					{"remainedUnit":"400000","amountUnit":400000,"sourceTypeDesc":"acct-a-late","gainTime":"2026-12-01 10:00:00","expiredTime":"2027-03-10 22:00:00"}
				]}}`)
			default:
				t.Fatalf("unexpected Authorization %q", auth)
			}
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})
	c.Now = func() time.Time { return now }

	dir := t.TempDir()
	cachePath := filepath.Join(dir, runningHubPointsCache)
	saveRunningHubCache(dir, runningHubCache{
		Observed:    obs,
		AccountHash: runningHubAccountHash("api-key-acct-a"),
		Batches: []Data{
			{"source": "acct-a-cached", "remaining": 1000.0, "expires_at": "2027-01-05T14:00:00Z"},
		},
	})
	beforeCache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}

	// Profile 1 expired, Profile 2 is Account B (500 pts) -> Profile 2 rejected, Account A cache untouched and used.
	d, err := c.RunningHub(t.Context(), Session{
		Token:      "api-key-acct-a",
		SiteTokens: []string{"expired-p1", "acct-b-p2"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "cached" ||
		d["points_next_expiry"] != "2027-01-05T14:00:00Z" || d["points_expiring_next"] != 1000.0 {
		t.Fatalf("expected Account B rejected and Account A cache preserved: %#v err=%v", d, err)
	}
	if !slices.Equal(attempts, []string{"Bearer expired-p1", "Bearer acct-b-p2"}) {
		t.Fatalf("unexpected attempts: %v", attempts)
	}
	if afterCache, err := os.ReadFile(cachePath); err != nil || string(afterCache) != string(beforeCache) {
		t.Fatalf("Account A cache was overwritten by Account B: err=%v", err)
	}

	// Profile 3 has Account A (1000 pts) -> Profile 2 rejected, Profile 3 succeeds and updates cache with account_hash.
	attempts = nil
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "api-key-acct-a",
		SiteTokens: []string{"expired-p1", "acct-b-p2", "acct-a-p3"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "browser live" ||
		d["points_next_expiry"] != "2027-01-10T14:00:00Z" || d["points_expiring_next"] != 600.0 {
		t.Fatalf("expected Profile 3 (Account A) to succeed: %#v err=%v", d, err)
	}
	if !slices.Equal(attempts, []string{"Bearer expired-p1", "Bearer acct-b-p2", "Bearer acct-a-p3"}) {
		t.Fatalf("unexpected attempts: %v", attempts)
	}
	rawCache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawCache), "api-key-acct-a") {
		t.Fatal("raw API key leaked into cache")
	}
	var saved runningHubCache
	if err := json.Unmarshal(rawCache, &saved); err != nil {
		t.Fatal(err)
	}
	wantHash := runningHubAccountHash("api-key-acct-a")
	if len(wantHash) != 16 || saved.AccountHash != wantHash {
		t.Fatalf("saved.AccountHash = %q, want 16-char %q", saved.AccountHash, wantHash)
	}

	// Account hash mismatch refuses cached batches from another API key.
	attempts = nil
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "api-key-acct-other",
		SiteTokens: []string{"expired-p1"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != nil || d["point_batches"] != nil || d["points_next_expiry"] != nil {
		t.Fatalf("expected cache mismatch for different API key to return no expiry data: %#v err=%v", d, err)
	}

	// Legacy pre-0.4.16 cache without account_hash still loads until overwritten.
	legacyDir := t.TempDir()
	saveRunningHubCache(legacyDir, runningHubCache{
		Observed: obs,
		Batches: []Data{
			{"source": "legacy", "remaining": 1000.0, "expires_at": "2027-01-05T14:00:00Z"},
		},
	})
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "api-key-acct-other",
		SiteTokens: []string{"expired-p1"},
		CacheDir:   legacyDir,
	})
	if err != nil || d["points_expiry_source"] != "cached" || d["points_expiring_next"] != 1000.0 {
		t.Fatalf("expected legacy cache without account_hash to remain readable: %#v err=%v", d, err)
	}

	// 0-point account rejects non-empty Account B batches.
	livePoints = 0
	attempts = nil
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "api-key-zero",
		SiteTokens: []string{"acct-b-p2"},
		CacheDir:   t.TempDir(),
	})
	if err != nil || d["points_expiry_source"] != nil || d["point_batches"] != nil {
		t.Fatalf("expected 0-point account to reject non-empty candidate batches: %#v err=%v", d, err)
	}
}

func TestRunningHubMalformedRecordsPayload(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	obs := now.Add(-1 * time.Hour).Format(time.RFC3339Nano)
	livePoints := 50.0
	var attempts []string
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			fmt.Fprintf(w, `{"code":"0","data":{"remainMoney":"1.0","currency":"cny","remainPoint":%v}}`, livePoints)
		case "/uc/bill/v2/pointRecords":
			auth := r.Header.Get("Authorization")
			attempts = append(attempts, auth)
			switch auth {
			case "Bearer missing-records":
				io.WriteString(w, `{"code":0,"data":{}}`)
			case "Bearer null-records":
				io.WriteString(w, `{"code":0,"data":{"records":null}}`)
			case "Bearer missing-data":
				io.WriteString(w, `{"code":0}`)
			case "Bearer valid-p2":
				io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[
					{"remainedUnit":"50000","amountUnit":50000,"sourceTypeDesc":"bonus","gainTime":"2026-12-01 10:00:00","expiredTime":"2027-01-15 22:00:00"}
				]}}`)
			case "Bearer empty-records":
				io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[]}}`)
			default:
				t.Fatalf("unexpected auth %q", auth)
			}
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})
	c.Now = func() time.Time { return now }

	// Malformed payloads fail closed, preserve existing cache when no good profile follows.
	dir := t.TempDir()
	cachePath := filepath.Join(dir, runningHubPointsCache)
	saveRunningHubCache(dir, runningHubCache{
		Observed:    obs,
		AccountHash: runningHubAccountHash("key-a"),
		Batches: []Data{
			{"source": "cached-good", "remaining": 50.0, "expires_at": "2027-01-12T14:00:00Z"},
		},
	})
	before, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.RunningHub(t.Context(), Session{
		Token:      "key-a",
		SiteTokens: []string{"missing-records", "null-records", "missing-data"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "cached" || d["points_next_expiry"] != "2027-01-12T14:00:00Z" {
		t.Fatalf("expected malformed payloads to preserve cache: %#v err=%v", d, err)
	}
	if !slices.Equal(attempts, []string{"Bearer missing-records", "Bearer null-records", "Bearer missing-data"}) {
		t.Fatalf("unexpected attempts: %v", attempts)
	}
	if after, err := os.ReadFile(cachePath); err != nil || string(after) != string(before) {
		t.Fatalf("existing cache was overwritten on malformed payload: err=%v", err)
	}

	// Malformed Profile 1 falls through to valid Profile 2.
	attempts = nil
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "key-a",
		SiteTokens: []string{"missing-records", "valid-p2"},
		CacheDir:   dir,
	})
	if err != nil || d["points_expiry_source"] != "browser live" ||
		d["points_next_expiry"] != "2027-01-15T14:00:00Z" || d["points_expiring_next"] != 50.0 {
		t.Fatalf("expected fallback from malformed Profile 1 to Profile 2: %#v err=%v", d, err)
	}
	if !slices.Equal(attempts, []string{"Bearer missing-records", "Bearer valid-p2"}) {
		t.Fatalf("unexpected attempts: %v", attempts)
	}

	// Explicit empty records array succeeds for a 0-point account.
	livePoints = 0
	attempts = nil
	zeroDir := t.TempDir()
	d, err = c.RunningHub(t.Context(), Session{
		Token:      "key-zero",
		SiteTokens: []string{"empty-records"},
		CacheDir:   zeroDir,
	})
	if err != nil || d["points_expiry_source"] != "browser live" ||
		len(arr(d["point_batches"])) != 0 || d["points_next_expiry"] != nil {
		t.Fatalf("expected explicit empty records array to succeed for 0-point account: %#v err=%v", d, err)
	}
}

func TestRunningHubFIFOExpiryBoundaryFailClosed(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	obs := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	batches := []Data{
		{"source": "expired-since-obs", "remaining": 1000.0, "expires_at": "2026-12-15T14:28:00Z"},
		{"source": "still-valid", "remaining": 500.0, "expires_at": "2027-01-15T14:28:00Z"},
	}

	// Direct helper must fail closed when any cached batch expired at or before now.
	if got := runningHubFIFOSummary(batches, obs, 400.0, now); got != nil {
		t.Fatalf("expected nil on expiry-boundary rollover, got %#v", got)
	}
	// Exact boundary (expires_at == now) also fails closed.
	exactBoundary := []Data{
		{"source": "boundary", "remaining": 1000.0, "expires_at": now.Format(time.RFC3339)},
		{"source": "still-valid", "remaining": 500.0, "expires_at": "2027-01-15T14:28:00Z"},
	}
	if got := runningHubFIFOSummary(exactBoundary, obs, 400.0, now); got != nil {
		t.Fatalf("expected nil at exact expiry boundary, got %#v", got)
	}

	// End-to-end RunningHubStatus must report stale_mismatch (not cached_fifo) when an earlier cached batch expired.
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			io.WriteString(w, `{"code":"0","data":{"remainMoney":"1.0","currency":"cny","remainPoint":400}}`)
		case "/uc/bill/v2/pointRecords":
			http.Error(w, "expired", 403)
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})
	c.Now = func() time.Time { return now }
	dir := t.TempDir()
	saveRunningHubCache(dir, runningHubCache{
		Observed:    obs,
		AccountHash: runningHubAccountHash("key"),
		Batches:     batches,
	})
	d, err := c.RunningHub(t.Context(), Session{Token: "key", SiteToken: "expired", CacheDir: dir})
	if err != nil || d["points_expiry_source"] != "stale_mismatch" || d["point_batches"] != nil || d["points_next_expiry"] != nil {
		t.Fatalf("expected stale_mismatch after expiry boundary passed, got %#v err=%v", d, err)
	}
}

func TestRunningHubTimezoneInstantOrderingAndGrouping(t *testing.T) {
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	obs := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)

	t.Run("FIFO deducts earlier UTC instant before later instant despite lexical order", func(t *testing.T) {
		// 2027-01-01T08:00:00+09:00 == 2026-12-31T23:00:00Z (EARLIER than 2027-01-01T00:30:00Z)
		orig := []Data{
			{"source": "utc-later", "remaining": 100.0, "expires_at": "2027-01-01T00:30:00Z"},
			{"source": "jst-earlier", "remaining": 200.0, "expires_at": "2027-01-01T08:00:00+09:00"},
		}
		got := runningHubFIFOSummary(orig, obs, 150.0, now)
		if got == nil {
			t.Fatal("expected cached_fifo summary, got nil")
		}
		batches := arr(got["point_batches"])
		if got["points_next_expiry"] != "2026-12-31T23:00:00Z" ||
			got["points_expiring_next"] != 50.0 ||
			len(batches) != 2 ||
			obj(batches[0])["source"] != "jst-earlier" || obj(batches[0])["remaining"] != 50.0 ||
			obj(batches[0])["expires_at"] != "2026-12-31T23:00:00Z" ||
			obj(batches[1])["source"] != "utc-later" || obj(batches[1])["remaining"] != 100.0 {
			t.Fatalf("unexpected FIFO timezone ordering: %#v", got)
		}
		// Original slice must not be mutated.
		if orig[1]["expires_at"] != "2027-01-01T08:00:00+09:00" || orig[1]["remaining"] != 200.0 {
			t.Fatalf("original batch mutated: %#v", orig)
		}
	})

	t.Run("summary and FIFO group equivalent instants across timezone offsets", func(t *testing.T) {
		batches := []Data{
			{"source": "later", "remaining": 500.0, "expires_at": "2027-02-01T00:00:00Z"},
			{"source": "cst-same", "remaining": 300.0, "expires_at": "2027-01-09T22:28:00+08:00"},
			{"source": "utc-same", "remaining": 400.0, "expires_at": "2027-01-09T14:28:00Z"},
		}
		sum := runningHubSummary(batches, obs, "cached", now)
		if sum["points_next_expiry"] != "2027-01-09T14:28:00Z" || sum["points_expiring_next"] != 700.0 {
			t.Fatalf("expected summary to group +08:00 and Z instants: %#v", sum)
		}
		fifo := runningHubFIFOSummary(batches, obs, 1000.0, now)
		if fifo == nil || fifo["points_next_expiry"] != "2027-01-09T14:28:00Z" || fifo["points_expiring_next"] != 500.0 {
			t.Fatalf("expected FIFO to group +08:00 and Z instants after spend: %#v", fifo)
		}
		if batches[1]["expires_at"] != "2027-01-09T22:28:00+08:00" {
			t.Fatalf("summary mutated original batch: %#v", batches)
		}
	})
}

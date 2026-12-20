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
			io.WriteString(w, `{"code":0,"data":{"pages":1,"records":[{"remainedUnit":5000,"amountUnit":5000,"sourceTypeDesc":"bonus","gainTime":"2026-11-01 00:00:00","expiredTime":"2026-12-01 00:00:00"}]}}`)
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

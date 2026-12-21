package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// render runs fn against an uncoloured English report pinned to now and
// returns the printed text.
func render(now time.Time, fn func(r report)) string {
	var buf bytes.Buffer
	fn(report{out: &buf, now: now})
	return buf.String()
}

func contains(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in:\n%s", s, out)
		}
	}
}

func absent(t *testing.T, out string, unwanted ...string) {
	t.Helper()
	for _, s := range unwanted {
		if strings.Contains(out, s) {
			t.Errorf("unexpected %q in:\n%s", s, out)
		}
	}
}

var pinned = time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)

func TestPct(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{0, "0%"},
		{0.0, "0%"},
		{100, "100%"},
		{100.0, "100%"},
		{42.4, "42%"},
		{42.6, "43%"},
		{int64(7), "7%"},
		{nil, "?"},
		{"50", "?"}, // strings are not coerced
		{map[string]any{}, "?"},
	} {
		if got := pct(c.in); got != c.want {
			t.Errorf("pct(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCodexGroups(t *testing.T) {
	reset := pinned.Add(3 * time.Hour)
	r := report{now: pinned}
	wantReset := r.reset(reset)
	t.Run("empty", func(t *testing.T) {
		if out := render(pinned, func(r report) { r.codexGroups(row{"groups": []any{row{}}}) }); out != "" {
			t.Fatalf("no buckets must print nothing, got %q", out)
		}
	})
	t.Run("multi-group", func(t *testing.T) {
		p := row{
			"groups": []any{row{"id": "a"}, row{"id": "b"}},
			"buckets": []any{
				row{"group_display_name": "GPT-5", "display_name": "5h", "remaining_percent": 80.0, "used_percent": 20.0, "resets_at": float64(reset.Unix())},
				row{"window": "weekly", "used_percent": 130.0},                       // over-used, no remaining_percent → clamped to 0
				row{"used_percent": -10.0, "reset_time": reset.Format(time.RFC3339)}, // negative used → clamped to 100
				row{"group_display_name": strings.Repeat("G", 40), "display_name": "x", "remaining_percent": 50.0},
			},
		}
		out := render(pinned, func(r report) { r.codexGroups(p) })
		contains(t, out,
			"Codex quota groups  2 groups / 4 windows",
			"GPT-5 / 5h",
			"left 80%  (used 20%)  ↻ "+wantReset,
			"weekly",
			"left 0%  (used 130%)  ↻ ?",
			"limit", // fallback label
			"left 100%  (used -10%)",
			strings.Repeat("G", 34), // label truncated at 34 runes
		)
		absent(t, out, strings.Repeat("G", 35))
		if n := strings.Count(out, "↻ "+wantReset); n != 2 {
			t.Errorf("resets_at (unix) and reset_time (RFC3339) should both render, got %d", n)
		}
	})
}

func TestGoogleAntigravityGroups(t *testing.T) {
	reset := pinned.Add(2 * time.Hour)
	wantReset := report{now: pinned}.reset(reset)
	p := row{
		"summary": row{"remaining_percent": 35.0, "bucket_count": 4, "group_count": 2, "reset_time": reset.Format(time.RFC3339)},
		"primary": row{"display_name": "Gemini 3 Pro"},
		"groups": []any{
			row{"display_name": "Gemini", "buckets": []any{
				row{"display_name": "Weekly", "remaining_percent": 90.0, "reset_time": reset.Format(time.RFC3339)},
				row{"window": "5h", "remaining_percent": 35.0, "reset_text": "in 2h"},
			}},
			row{"display_name": "Claude+GPT", "buckets": []any{
				row{"display_name": "Weekly", "remaining_percent": 0.0, "disabled": true},
				row{"display_name": "5h"}, // unavailable: no percentage
			}},
			row{"buckets": []any{}},
		},
		"buckets": []any{row{"model_id": "ignored-when-groups-present"}},
	}
	out := render(pinned, func(r report) { r.google(p, false) })
	contains(t, out,
		"Conservative summary: 35%  |  quota windows: 4  |  groups: 2",
		"Primary reference model: Gemini 3 Pro",
		"Resets at: "+wantReset,
		"Antigravity quota groups",
		"  Gemini\n",
		"  Claude+GPT\n",
		"  ?\n", // group without display_name
		fmt.Sprintf("    %-17s ", "Weekly"),
		"90%  ↻ "+wantReset,
		"35%  ↻ in 2h",
		"0%  (disabled)",
		fmt.Sprintf("    %-17s ", "5h"),
		"?\n", // bucket with no percentage renders "?"
	)
	absent(t, out, "ignored-when-groups-present", "Antigravity models")
	// Four bucket rows, each indented four spaces.
	if n := strings.Count(out, "\n    "); n != 4 {
		t.Errorf("want 4 group bucket rows, got %d:\n%s", n, out)
	}
}

func TestGoogleFlatBucketsAndLimits(t *testing.T) {
	reset := pinned.Add(26 * time.Hour)
	for _, c := range []struct {
		name  string
		ag    row
		wants []string
	}{
		{"reset_in", row{"limited": true, "model_label": "Claude Opus", "reset_in": "3h12m"}, []string{"Antigravity CLI quota is exhausted: Claude Opus  |  log reset in 3h12m"}},
		{"reset_time", row{"limited": true, "reset_time": reset.Format(time.RFC3339)}, []string{"Antigravity CLI quota is exhausted: Antigravity CLI  |  resets at " + report{now: pinned}.reset(reset)}},
		{"unknown", row{"limited": true}, []string{"|  reset time unknown"}},
		{"not limited", row{"limited": false, "reset_in": "1h"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := row{
				"summary":            row{"reset_text": "next Monday"},
				"primary":            row{},
				"unavailable_reason": "quota panel empty",
				"antigravity":        c.ag,
				"buckets": []any{
					row{"model_id": "gemini-3-pro", "remaining_percent": 55.0, "disabled": true, "reset_text": "soon"},
					row{"display_name": "no model id"},
				},
			}
			out := render(pinned, func(r report) { r.google(p, false) })
			contains(t, out,
				"Conservative summary: ?  |  quota windows: 0\n",
				"Primary reference model: ?",
				"Resets at: next Monday",
				"Usage page did not return quota: quota panel empty",
				"Antigravity models",
				fmt.Sprintf("  %-28s ", "gemini-3-pro"),
				"55%\n",
				fmt.Sprintf("  %-28s ", "?"),
			)
			// Flat Antigravity buckets show the bare percentage only.
			absent(t, out, "(disabled)", "↻ soon", "groups:", "no model id")
			contains(t, out, c.wants...)
			if c.wants == nil {
				absent(t, out, "quota is exhausted")
			}
		})
	}
}

func TestGoogleGeminiApp(t *testing.T) {
	models := []any{}
	for i := range 10 {
		models = append(models, row{"model_id": "m" + string(rune('0'+i)), "description": "desc"})
	}
	models[0] = row{"display_name": "Fast", "label": "fast-label", "description": "quick answers"}
	models[1] = row{"label": "Thinking"}
	p := row{
		"summary": row{"used_percent": 40.0, "remaining_percent": 60.0, "bucket_count": 2, "model_count": 10},
		"buckets": []any{
			row{"display_name": "Deep Research", "used_percent": 40.0, "remaining_percent": 60.0},
			row{"window": "daily", "remaining_percent": 100.0, "disabled": true},
		},
		"models": models,
	}
	out := render(pinned, func(r report) { r.google(p, true) })
	contains(t, out,
		"Conservative summary: used 40% / left 60%  |  quota items: 2  |  models: 10",
		"Gemini App quota",
		"Deep Research",
		"used 40% / left 60%",
		"daily",
		"100%  (disabled)",
		"Gemini App model entries",
		fmt.Sprintf("  %-18s %s", "Fast", "quick answers"),
		"  Thinking",
		"m7",
	)
	absent(t, out, "Primary reference model", "fast-label", "m8", "m9", "Antigravity models")
}

func TestExtra(t *testing.T) {
	expiry := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name, provider string
		p              row
		wants, absent  []string
	}{
		{
			name: "error short-circuits", provider: "venice",
			p:      row{"error": "HTTP 401", "total_usd": 5.0},
			wants:  []string{"Venice API", "Failed to fetch: HTTP 401"},
			absent: []string{"Data time", "Total"},
		},
		{
			name: "deepseek balances", provider: "deepseek",
			p: row{"source": "api", "available": false, "balances": []any{
				row{"currency": "CNY", "total_balance": "1234.5", "granted_balance": 0.0, "topped_up_balance": "1234.5"},
				row{"currency": "USD", "total_balance": 2.0, "granted_balance": nil, "topped_up_balance": 2.0},
			}},
			wants: []string{"DeepSeek API", "(api key live)", "Source: api /user/balance  (API key)", "Availability: insufficient",
				"CNY  Total: CNY 1,234.50  |  Granted: CNY 0.00  |  Topped-up: CNY 1,234.50",
				"USD  Total: $2.00  |  Granted: Unknown  |  Topped-up: $2.00"},
		},
		{
			name: "venice credits and diem", provider: "venice",
			p:      row{"source": "api", "available": true, "total_usd": 12.5, "usd": 10.0, "bundled_credits": 2.5, "earned_credits": 0.0, "diem": 3.25, "diem_remaining_percent": 80},
			wants:  []string{"Availability: available", "USD  Total: $12.50  |  USD $10.00  |  Bundled $2.50", "DIEM Balance: 3.25  (left this epoch 80%)"},
			absent: []string{"Earned"},
		},
		{
			name: "venice no usd, diem without pct", provider: "venice",
			p:      row{"source": "api", "available": true, "diem": 1},
			wants:  []string{"DIEM Balance: 1\n"},
			absent: []string{"USD  Total", "left this epoch"},
		},
		{
			name: "runninghub cached expiry", provider: "runninghub",
			p: row{"source": "api", "remain_points": 123456.7, "points_next_expiry": expiry.Format(time.RFC3339), "points_expiring_next": 500, "points_expiry_source": "cached", "remain_money": "88.8", "currency": "CNY", "current_task_counts": 2},
			wants: []string{"RunningHub", "Points: 123,456.7  (≈¥1,234.57)", "Points expire: " + dt(expiry) + "  expiring 500.0  (cached)",
				"Wallet: CNY 88.80  (enterprise API usage)", "Running tasks 2"},
		},
		{
			name: "runninghub live expiry, default currency", provider: "runninghub",
			p:      row{"source": "api", "remain_points": 0, "points_next_expiry": float64(expiry.Unix()), "points_expiry_source": "live", "remain_money": 1.0},
			wants:  []string{"Points: 0.0  (≈¥0.00)", "expiring 0.0\n", "Wallet: $1.00"},
			absent: []string{"(cached)", "Running tasks"},
		},
		{
			name: "runninghub without points skips expiry", provider: "runninghub",
			p:      row{"source": "api", "points_next_expiry": expiry.Format(time.RFC3339)},
			absent: []string{"Points", "Wallet"},
		},
		{
			name: "cloudflare accounts", provider: "cloudflare",
			p: row{"source": "dash", "accounts": []any{
				row{"account_name": "Main", "balance_usd": 42.0, "spending_limit_enabled": true, "spending_limit_amount": 100, "spending_limit_period": "monthly", "auto_topup_amount_usd": 20.0, "auto_topup_threshold_usd": 5.0},
				row{"account_id": "abc123", "spending_limit_enabled": false, "auto_topup_amount_usd": 0.0},
			}},
			wants:  []string{"Cloudflare AI Gateway", "(browser live)", "Source: dash\n", "  Main\n    Credits: $42.00", "Spending limit: 100 / monthly", "Auto top-up: $20.00 @ $5.00", "  abc123\n    Credits: ?"},
			absent: []string{"(API key)"},
		},
		{
			name: "google quota unavailable", provider: "google",
			p:     row{"source": "agy /usage", "summary": row{"quota_state": "unavailable"}},
			wants: []string{"Google (Antigravity)", "(quota unavailable)", "Source: agy /usage  (Antigravity CLI)"},
		},
		{
			name: "google agy fallback", provider: "google",
			p:     row{"source": "agy /usage pty", "summary": row{}},
			wants: []string{"(agy usage fallback)"},
		},
		{
			name: "google live", provider: "google",
			p:     row{"source": "antigravity", "summary": row{}},
			wants: []string{"(antigravity app live)"},
		},
		{
			name: "gemini app", provider: "gemini",
			p:      row{"source": "web", "summary": row{"remaining_percent": 70.0}},
			wants:  []string{"Gemini App", "(browser cookie live)", "Source: web  (Chrome cookie)", "left 70%"},
			absent: []string{"Availability"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := render(pinned, func(r report) { r.extra(c.provider, c.p) })
			contains(t, out, c.wants...)
			absent(t, out, c.absent...)
		})
	}
}

func TestExtraChinese(t *testing.T) {
	var buf bytes.Buffer
	r := report{out: &buf, zh: true, now: pinned}
	r.extra("runninghub", row{"source": "api", "remain_points": 1000.0, "points_next_expiry": pinned.Add(time.Hour).Format(time.RFC3339), "points_expiring_next": 10.0, "points_expiry_source": "cached"})
	contains(t, buf.String(), "积分: 1,000.0", "积分到期", "到期 10.0  (缓存)")
}

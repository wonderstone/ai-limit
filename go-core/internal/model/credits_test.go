package model

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func at(now time.Time, d time.Duration) string { return ISO(now.Add(d)) }

func TestNextTrancheUrgencyAndFilters(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	for _, tc := range []struct {
		d       time.Duration
		urgency string
	}{{24 * time.Hour, "red"}, {30 * time.Hour, "yellow"}, {48 * time.Hour, "yellow"}, {72 * time.Hour, "normal"}} {
		v := NextTranche([]any{Object{"remaining": 1, "expires_at": at(now, tc.d)}}, now)
		if v == nil || v.Urgency != tc.urgency || v.Hours != Round(tc.d.Hours(), 2) || v.Granted != nil {
			t.Errorf("%v: %+v", tc.d, v)
		}
	}
	skipped := []any{
		Object{"remaining": 5, "expires_at": at(now, time.Hour), "expired": true},
		Object{"remaining": 5, "expires_at": at(now, time.Hour), "spendable": false},
		Object{"remaining": 0, "expires_at": at(now, time.Hour)},
		Object{"remaining": -1, "expires_at": at(now, time.Hour)},
		Object{"remaining": "x", "expires_at": at(now, time.Hour)},
		Object{"remaining": 5, "expires_at": ISO(now)},
		Object{"remaining": 5, "expires_at": "garbage"},
		Object{"remaining": 5},
		"not an object",
		nil,
	}
	if v := NextTranche(skipped, now); v != nil {
		t.Fatalf("inactive grants produced a tranche: %+v", v)
	}
	if NextTranche(nil, now) != nil {
		t.Fatal("empty list")
	}
	// Surrounding whitespace is trimmed both for selection and output.
	padded := "  " + at(now, 2*time.Hour) + "\n"
	v := NextTranche([]any{Object{"remaining": "1.005", "granted": "2", "expires_at": padded}}, now)
	if v == nil || v.ExpiresAt != strings.TrimSpace(padded) || v.Remaining != 1 || *v.Granted != 2 || v.Count != 1 {
		t.Fatalf("trimmed tranche %+v", v)
	}
}

func TestSpendableDebitsPoolsIndependently(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	expiredPromo := Object{"remaining": 3, "expires_at": at(now, -time.Hour)}
	livePromo := Object{"remaining": "5", "expires_at": at(now, 2*time.Hour), "granted": 5}
	expiredBought := Object{"remaining": 2.5, "expires_at": ISO(now)} // expiry at now counts as expired
	liveBought := Object{"remaining": 4, "expires_at": at(now, 30*time.Hour), "granted": 4}
	p := Object{
		"grants":              []any{expiredPromo, livePromo, "junk", nil},
		"purchased_grants":    []Object{expiredBought, liveBought},
		"promotional_balance": 8,
		"purchased_balance":   "6.5",
		"total":               14.5,
	}
	Spendable(p, now)
	if p["promotional_balance"] != 5.0 || p["purchased_balance"] != 4.0 || p["total"] != 9.0 {
		t.Fatalf("balances promo=%v purchased=%v total=%v", p["promotional_balance"], p["purchased_balance"], p["total"])
	}
	for _, g := range []Object{expiredPromo, expiredBought} {
		if g["expired"] != true || g["spendable"] != false || g["remaining"] != 0.0 {
			t.Errorf("expired grant %v", g)
		}
	}
	for _, g := range []Object{livePromo, liveBought} {
		if g["expired"] != false || g["spendable"] != true {
			t.Errorf("live grant %v", g)
		}
	}
	if livePromo["remaining"] != "5" {
		t.Error("live grant remaining rewritten")
	}
	tr, ok := p["next_expiring_tranche"].(*Tranche)
	if !ok || tr.Remaining != 5 || tr.Count != 2 || tr.Urgency != "red" || tr.ExpiresAt != livePromo["expires_at"] || *tr.Granted != 5 {
		t.Fatalf("combined tranche %+v", p["next_expiring_tranche"])
	}
}

func TestSpendablePartialAndClamped(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	// Only promotional credit expired, and it exceeds the reported balance.
	p := Object{
		"grants":              []any{Object{"remaining": 7, "expires_at": at(now, -time.Minute)}},
		"promotional_balance": 2,
		"total":               2,
	}
	Spendable(p, now)
	if p["promotional_balance"] != 0.0 {
		t.Fatalf("balance not clamped at zero: %v", p["promotional_balance"])
	}
	// Purchased balance is unknown, so the total cannot be recomputed.
	if v, ok := p["total"]; !ok || v != nil {
		t.Fatalf("total with unknown purchased balance: %v", v)
	}
	if p["next_expiring_tranche"].(*Tranche) != nil {
		t.Fatal("no spendable grant remains")
	}

	// Purchased-only expiry leaves the promotional balance untouched.
	p = Object{
		"grants":              []any{Object{"remaining": 1, "expires_at": at(now, time.Hour)}},
		"purchased_grants":    []any{Object{"remaining": 1, "expires_at": at(now, -time.Hour)}},
		"promotional_balance": 1,
		"purchased_balance":   3,
	}
	Spendable(p, now)
	if p["promotional_balance"] != 1 || p["purchased_balance"] != 2.0 || p["total"] != 3.0 {
		t.Fatalf("purchased-only expiry %v", p)
	}
}

func TestSpendableWithoutExpiryKeepsTotals(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	zero := Object{"remaining": 0, "expires_at": at(now, -time.Hour)}
	noExpiry := Object{"remaining": 2}
	bad := Object{"remaining": "n/a", "expires_at": at(now, time.Hour)}
	p := Object{
		"grants":              []any{zero, noExpiry, bad},
		"promotional_balance": 5,
		"purchased_balance":   "bad",
		"total":               "kept",
	}
	Spendable(p, now)
	if p["total"] != "kept" || p["promotional_balance"] != 5 || p["purchased_balance"] != "bad" {
		t.Fatalf("totals changed without spendable expiry: %v", p)
	}
	if zero["expired"] != true || zero["remaining"] != 0.0 || zero["spendable"] != false {
		t.Errorf("empty expired grant %v", zero)
	}
	if noExpiry["expired"] != false || noExpiry["spendable"] != true {
		t.Errorf("grant without expiry %v", noExpiry)
	}
	if bad["spendable"] != false || bad["remaining"] != "n/a" {
		t.Errorf("unparseable grant %v", bad)
	}
	if tr := p["next_expiring_tranche"].(*Tranche); tr != nil {
		t.Fatalf("grant without expiry cannot form a tranche: %+v", tr)
	}
	// An empty record still gets an explicit null tranche.
	empty := Object{}
	Spendable(empty, now)
	if v, ok := empty["next_expiring_tranche"]; !ok || v.(*Tranche) != nil || len(empty) != 1 {
		t.Fatalf("empty record %v", empty)
	}
}

func TestSpendableOnCloneLeavesSourceUntouched(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	src := Object{
		"grants":              []any{Object{"remaining": 3, "expires_at": at(now, -time.Hour)}},
		"promotional_balance": 3,
		"purchased_balance":   1,
		"total":               4,
	}
	before, _ := json.Marshal(src)
	view := Clone(src)
	Spendable(view, now)
	after, _ := json.Marshal(src)
	if string(before) != string(after) {
		t.Fatalf("source mutated through clone: %s -> %s", before, after)
	}
	if view["total"] != 1.0 || view["promotional_balance"] != 0.0 {
		t.Fatalf("clone view %v", view)
	}
}

func TestRefreshTrancheCodex(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	// No credits object: an existing tranche is nulled, an absent one stays absent.
	p := Object{"next_expiring_tranche": "old"}
	RefreshTranche("codex", p, now)
	if v, ok := p["next_expiring_tranche"]; !ok || v != nil {
		t.Fatalf("stale tranche kept: %v", p)
	}
	p = Object{}
	RefreshTranche("codex", p, now)
	if _, ok := p["next_expiring_tranche"]; ok {
		t.Fatal("tranche added without credits")
	}

	batches := []any{
		Object{"remaining": 2, "granted": 5, "expires_at": at(now, 10*time.Hour)},
		Object{"remaining": 3, "granted": 5, "expires_at": ISO(now.Add(10*time.Hour + 400*time.Millisecond))},
		Object{"remaining": 9, "granted": 9, "expires_at": at(now, 40*time.Hour)},
	}
	credits := Object{"has_credits": true, "unlimited": false, "batches": batches}
	p = Object{"credits": credits}
	RefreshTranche("codex", p, now)
	tr, ok := p["next_expiring_tranche"].(*Tranche)
	if !ok || tr.Remaining != 5 || *tr.Granted != 10 || tr.Count != 3 || tr.Urgency != "red" {
		t.Fatalf("multi-batch tranche %+v", p["next_expiring_tranche"])
	}
	if credits["next_expiring_tranche"] != tr {
		t.Fatal("credits tranche not mirrored")
	}

	for name, c := range map[string]Object{
		"unlimited":  {"has_credits": true, "unlimited": true, "batches": batches, "next_expiring_tranche": "old"},
		"no credits": {"has_credits": false, "batches": batches, "next_expiring_tranche": "old"},
		"expired":    {"has_credits": true, "batches": []any{Object{"remaining": 1, "expires_at": at(now, -time.Hour)}}, "next_expiring_tranche": "old"},
	} {
		p := Object{"credits": c}
		RefreshTranche("codex", p, now)
		if v, ok := p["next_expiring_tranche"]; !ok || v != nil {
			t.Errorf("%s: top-level tranche %v", name, v)
		}
		if _, ok := c["next_expiring_tranche"]; ok {
			t.Errorf("%s: stale credits tranche kept", name)
		}
	}
}

func TestRefreshTrancheRunningHub(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	p := Object{
		"point_batches":        []any{Object{"remaining": 100, "expires_at": at(now, 36*time.Hour)}},
		"points_expiring_next": 1,
		"points_next_expiry":   at(now, time.Hour),
	}
	RefreshTranche("runninghub", p, now)
	if tr := p["next_expiring_tranche"].(*Tranche); tr == nil || tr.Remaining != 100 || tr.Urgency != "yellow" {
		t.Fatalf("point batches ignored: %+v", tr)
	}

	// Without batches, the single next-expiry field is used.
	p = Object{"point_batches": []any{}, "points_expiring_next": 7, "remain_points": 50, "points_next_expiry": at(now, time.Hour)}
	RefreshTranche("runninghub", p, now)
	if tr := p["next_expiring_tranche"].(*Tranche); tr == nil || tr.Remaining != 7 || tr.Granted != nil {
		t.Fatalf("fallback expiring points: %+v", tr)
	}
	// ...and remain_points when the expiring amount is unknown.
	p = Object{"remain_points": 50, "points_next_expiry": at(now, time.Hour)}
	RefreshTranche("runninghub", p, now)
	if tr := p["next_expiring_tranche"].(*Tranche); tr == nil || tr.Remaining != 50 {
		t.Fatalf("fallback remain points: %+v", tr)
	}
	// No expiry date means no tranche, and a stale one is cleared.
	p = Object{"remain_points": 50, "next_expiring_tranche": "old"}
	RefreshTranche("runninghub", p, now)
	if v, ok := p["next_expiring_tranche"]; !ok || v != nil {
		t.Fatalf("tranche without expiry: %v", v)
	}
}

func TestRefreshTrancheGoogleFlow(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	reset := at(now, 5*24*time.Hour)
	p := Object{"subscription_credits": 400, "monthly_allowance": 1000, "reset_at": reset, "top_up_credits": 50, "balance_total": 450}
	RefreshTranche("google_flow", p, now)
	tr := p["next_expiring_tranche"].(*Tranche)
	if tr == nil || tr.Remaining != 400 || tr.Granted == nil || *tr.Granted != 1000 || tr.ExpiresAt != reset || tr.Urgency != "normal" {
		t.Fatalf("subscription tranche %+v", tr)
	}

	// Empty reset_at falls through to reset_time.
	p = Object{"subscription_credits": 10, "reset_at": "", "reset_time": at(now, time.Hour)}
	RefreshTranche("google_flow", p, now)
	if tr := p["next_expiring_tranche"].(*Tranche); tr == nil || tr.Remaining != 10 || tr.Granted != nil {
		t.Fatalf("reset_time fallback %+v", tr)
	}

	// Without a subscription split and no top-up, the whole balance expires.
	p = Object{"balance_total": 25, "top_up_credits": 0, "reset_at": reset}
	RefreshTranche("google_flow", p, now)
	if tr := p["next_expiring_tranche"].(*Tranche); tr == nil || tr.Remaining != 25 {
		t.Fatalf("balance fallback %+v", tr)
	}

	// Top-up credit does not expire with the subscription, so the total is not used.
	for name, p := range map[string]Object{
		"top-up":      {"balance_total": 25, "top_up_credits": 5, "reset_at": reset},
		"non-numeric": {"subscription_credits": "10", "reset_at": reset},
		"no reset":    {"subscription_credits": 10},
	} {
		RefreshTranche("google_flow", p, now)
		if v, ok := p["next_expiring_tranche"]; !ok || v != nil {
			t.Errorf("%s: %v", name, v)
		}
	}
}

func TestRefreshTrancheUnknownProviderNoop(t *testing.T) {
	now := time.Now()
	p := Object{"credits": Object{"has_credits": true}, "next_expiring_tranche": "keep"}
	want := Clone(p)
	RefreshTranche("claude", p, now)
	if !reflect.DeepEqual(Clone(p), want) {
		t.Fatalf("unknown provider mutated record: %v", p)
	}
}

func TestLegacyCredit(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	if LegacyCredit(Object{"status": "error"}, now) != nil || LegacyCredit(Object{}, now) != nil {
		t.Fatal("non-ok status converted")
	}
	early, late := at(now, 2*time.Hour), at(now, 72*time.Hour)
	p := Object{
		"status": "ok", "currency": "USD", "source": "platform", "observed_at": ISO(now), "secret": "PRIVATE",
		"total":                 "12.5",
		"organization_identity": Object{"id": "org-1", "name": "Org"},
		"grants": []any{
			Object{"granted": 10, "remaining": 5, "expires_at": late},
			Object{"granted": "15", "remaining": 7.5, "expires_at": early},
		},
	}
	v := LegacyCredit(p, now)
	if v["org_id"] != "org-1" || v["org_name"] != "Org" || v["currency"] != "USD" || v["source"] != "platform" || v["status"] != "ok" {
		t.Fatalf("identity fields %v", v)
	}
	if _, leaked := v["secret"]; leaked {
		t.Fatal("unprojected field leaked")
	}
	if v["balance"] != 12.5 || v["granted"] != 25.0 || v["remaining_percent"] != 50.0 || v["expires_at"] != early || v["auto_reload"] != nil {
		t.Fatalf("legacy view %v", v)
	}
	if tr := v["next_expiring_tranche"].(*Tranche); tr == nil || tr.Remaining != 7.5 {
		t.Fatalf("tranche %+v", tr)
	}

	// Balance above the grants clamps at 100 percent, and stale is accepted.
	p["status"], p["total"] = "stale", 100
	if v := LegacyCredit(p, now); v["remaining_percent"] != 100.0 || v["status"] != "stale" {
		t.Fatalf("clamp %v", v)
	}
	// A grant without a known amount hides both granted and percent.
	p["grants"] = []any{Object{"remaining": 1, "expires_at": early}, Object{"granted": 1}}
	if v := LegacyCredit(p, now); v["granted"] != nil || v["remaining_percent"] != nil || v["expires_at"] != early {
		t.Fatalf("unknown grant %v", v)
	}
	// Zero granted gives no percent; unknown total gives no balance.
	p["grants"], p["total"] = []any{Object{"granted": 0}}, nil
	if v := LegacyCredit(p, now); v["granted"] != 0.0 || v["remaining_percent"] != nil || v["balance"] != nil || v["expires_at"] != nil {
		t.Fatalf("zero grant %v", v)
	}
	// No grants: tranches is an empty list, not null; granted stays unknown.
	v = LegacyCredit(Object{"status": "ok", "total": 3}, now)
	if tr, ok := v["tranches"].([]any); !ok || tr == nil || len(tr) != 0 || v["granted"] != nil || v["org_id"] != nil || v["balance"] != 3.0 {
		t.Fatalf("no grants %v", v)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"tranches":[]`) || !strings.Contains(string(b), `"currency":null`) {
		t.Fatalf("wire shape %s", b)
	}
}

func TestAuthCode(t *testing.T) {
	for _, c := range []string{"platform_auth_expired", "auth_unavailable", "google_platform_auth_unavailable", "session_expired", "account_session_invalid", "auth_expired", "token_expired"} {
		if !AuthCode(c) {
			t.Error(c)
		}
	}
	for _, c := range []string{"", "AUTH_EXPIRED", "platform_profile_access_denied", "keychain_locked", "timeout", " auth_expired"} {
		if AuthCode(c) {
			t.Error(c)
		}
	}
}

func TestBillingURLs(t *testing.T) {
	u := BillingURLs()
	if len(u) != 3 {
		t.Fatal(u)
	}
	for _, k := range []string{"openai", "google", "claude"} {
		if !strings.HasPrefix(u[k], "https://") {
			t.Errorf("%s: %q", k, u[k])
		}
	}
	u["openai"] = "https://evil.invalid"
	if BillingURLs()["openai"] == "https://evil.invalid" {
		t.Fatal("callers share the URL map")
	}
}

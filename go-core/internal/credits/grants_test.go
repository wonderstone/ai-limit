package credits

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// unix returns fixtureTime shifted by d as fractional epoch seconds, the
// shape OpenAI's credit_grants endpoint uses.
func unix(d time.Duration) float64 {
	t := fixtureTime.Add(d)
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

func TestSpendableViewNil(t *testing.T) {
	if SpendableView(nil, fixtureTime) != nil {
		t.Fatal("nil input must stay nil")
	}
}

func TestSpendableViewImmutability(t *testing.T) {
	past, future := iso(fixtureTime.Add(-time.Hour)), iso(fixtureTime.Add(30*time.Hour))
	in := Data{
		"promotional_balance": 8.0,
		"purchased_balance":   5.0,
		"total":               13.0,
		"grants": []any{
			Data{"name": "old", "remaining": 3.0, "granted": 3.0, "expires_at": past},
			Data{"name": "new", "remaining": 5.0, "granted": 5.0, "expires_at": future},
		},
		"purchased_grants": []any{Data{"name": "paid", "remaining": 5.0, "granted": 5.0, "expires_at": future}},
	}
	snapshot := copyMap(in)
	out := SpendableView(in, fixtureTime)
	if !reflect.DeepEqual(copyMap(in), snapshot) {
		t.Fatalf("input mutated by SpendableView:\n got %v\nwant %v", in, snapshot)
	}
	if out["promotional_balance"] != 5.0 || out["purchased_balance"] != 5.0 || out["total"] != 10.0 {
		t.Fatalf("expired promo not deducted: %v", out)
	}
	old := obj(list(out["grants"])[0])
	if old["expired"] != true || old["spendable"] != false || old["remaining"] != 0.0 {
		t.Fatalf("expired grant view: %v", old)
	}
	// Mutating the returned view must never reach the cached input.
	obj(list(out["grants"])[1])["remaining"] = 999.0
	out["grants"] = nil
	out["total"] = -1.0
	if !reflect.DeepEqual(copyMap(in), snapshot) {
		t.Fatal("mutating returned copy altered input")
	}
	if _, ok := obj(list(in["grants"])[0])["expired"]; ok {
		t.Fatal("expired flag leaked into input grant")
	}
	// A second evaluation from the untouched input is identical to the first.
	again := SpendableView(in, fixtureTime)
	if again["total"] != 10.0 || obj(list(again["grants"])[1])["remaining"] != 5.0 {
		t.Fatalf("re-evaluation drifted: %v", again)
	}
}

func TestSpendableViewBalances(t *testing.T) {
	past := iso(fixtureTime.Add(-time.Second))
	for _, c := range []struct {
		name               string
		in                 Data
		promo, paid, total any
	}{
		{
			name:  "loss larger than balance clamps to zero",
			in:    Data{"promotional_balance": 2.0, "purchased_balance": 1.0, "total": 3.0, "grants": []any{Data{"remaining": 7.0, "expires_at": past}}},
			promo: 0.0, paid: 1.0, total: 1.0,
		},
		{
			name:  "unknown purchased balance nulls total",
			in:    Data{"promotional_balance": 4.0, "total": 4.0, "grants": []any{Data{"remaining": 1.0, "expires_at": past}}},
			promo: 3.0, paid: nil, total: nil,
		},
		{
			name:  "string balance still deducted",
			in:    Data{"promotional_balance": "4", "purchased_balance": 0.0, "grants": []any{Data{"remaining": 1.5, "expires_at": past}}},
			promo: 2.5, paid: 0.0, total: 2.5,
		},
		{
			name:  "expired purchased grant hits purchased balance only",
			in:    Data{"promotional_balance": 1.0, "purchased_balance": 6.0, "total": 7.0, "purchased_grants": []any{Data{"remaining": 2.0, "expires_at": past}}},
			promo: 1.0, paid: 4.0, total: 5.0,
		},
		{
			name:  "negative remaining on expired grant is not a loss",
			in:    Data{"promotional_balance": 1.0, "purchased_balance": 1.0, "total": 2.0, "grants": []any{Data{"remaining": -4.0, "expires_at": past}}},
			promo: 1.0, paid: 1.0, total: 2.0,
		},
		{
			name:  "zero remaining expired grant leaves total untouched",
			in:    Data{"promotional_balance": 1.0, "purchased_balance": 1.0, "total": 9.0, "grants": []any{Data{"remaining": 0.0, "expires_at": past}}},
			promo: 1.0, paid: 1.0, total: 9.0,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := SpendableView(c.in, fixtureTime)
			if out["promotional_balance"] != c.promo || out["purchased_balance"] != c.paid || out["total"] != c.total {
				t.Fatalf("got promo=%v paid=%v total=%v", out["promotional_balance"], out["purchased_balance"], out["total"])
			}
			if out["next_expiring_tranche"] != nil {
				t.Fatalf("expired-only grants produced a tranche: %v", out["next_expiring_tranche"])
			}
		})
	}
}

func TestSpendableViewFlags(t *testing.T) {
	in := Data{"grants": []any{
		Data{"remaining": 0.0, "expires_at": iso(fixtureTime.Add(time.Hour))},
		Data{"remaining": -1.0},
		Data{"remaining": 2.0},                                 // no expiry: spendable forever, never a tranche
		Data{"remaining": 1.0, "expires_at": iso(fixtureTime)}, // expiring exactly now counts as expired
		"not-an-object",
	}}
	out := SpendableView(in, fixtureTime)
	gs := list(out["grants"])
	for i, want := range []struct{ expired, spendable bool }{{false, false}, {false, false}, {false, true}, {true, false}} {
		g := obj(gs[i])
		if g["expired"] != want.expired || g["spendable"] != want.spendable {
			t.Errorf("grant %d: expired=%v spendable=%v, want %v", i, g["expired"], g["spendable"], want)
		}
	}
	if out["next_expiring_tranche"] != nil {
		t.Fatalf("no future spendable grant, got %v", out["next_expiring_tranche"])
	}
	// The grant expiring now is a loss; with no known balances the total
	// becomes explicitly unknown rather than staying absent.
	if v, ok := out["total"]; !ok || v != nil {
		t.Fatalf("loss with unknown balances must null total, got %v (present=%v)", v, ok)
	}
	if _, ok := out["promotional_balance"]; ok {
		t.Fatal("unknown balance must not be invented")
	}
	if _, ok := SpendableView(Data{"total": 1.0, "grants": []any{Data{"remaining": 1.0}}}, fixtureTime)["total"]; !ok {
		t.Fatal("total dropped without a loss")
	}
}

func TestTrancheUrgencyBoundaries(t *testing.T) {
	for _, c := range []struct {
		in      time.Duration
		urgency string
		hours   float64
	}{
		{time.Second, "red", 0},
		{24 * time.Hour, "red", 24},
		{24*time.Hour + 17*time.Second, "red", 24}, // rounds to 24.00h
		{24*time.Hour + 36*time.Second, "yellow", 24.01},
		{48 * time.Hour, "yellow", 48},
		{48*time.Hour + 36*time.Second, "normal", 48.01},
		{72 * time.Hour, "normal", 72},
	} {
		n := NextExpiringTranche([]any{Data{"remaining": 1.0, "granted": 1.0, "expires_at": fixtureTime.Add(c.in).Format(time.RFC3339Nano)}}, fixtureTime)
		if n["urgency"] != c.urgency || n["hours_to_expire"] != c.hours {
			t.Errorf("%v: urgency=%v hours=%v, want %s %v", c.in, n["urgency"], n["hours_to_expire"], c.urgency, c.hours)
		}
	}
	if NextExpiringTranche([]any{Data{"remaining": 1.0, "expires_at": iso(fixtureTime)}}, fixtureTime) != nil {
		t.Fatal("grant expiring exactly now is not spendable")
	}
}

func TestTrancheSkipsUnspendable(t *testing.T) {
	soon := iso(fixtureTime.Add(time.Hour))
	later := iso(fixtureTime.Add(100 * time.Hour))
	rows := []any{
		Data{"remaining": 9.0, "expires_at": soon, "expired": true},
		Data{"remaining": 9.0, "expires_at": soon, "spendable": false},
		Data{"remaining": 0.0, "expires_at": soon},
		Data{"remaining": -3.0, "expires_at": soon},
		Data{"remaining": 9.0, "expires_at": "not-a-time"},
		Data{"remaining": "4", "granted": "4", "expires_at": later},
	}
	n := NextExpiringTranche(rows, fixtureTime)
	if n["remaining"] != 4.0 || n["granted"] != 4.0 || n["overlap_count"] != 1 || n["urgency"] != "normal" || n["expires_at"] != later {
		t.Fatalf("got %v", n)
	}
	if NextExpiringTranche(nil, fixtureTime) != nil || NextExpiringTranche(rows[:5], fixtureTime) != nil {
		t.Fatal("no spendable rows must yield nil")
	}
}

func TestNormalizeGrantsKeepsPromoAndPurchasedApart(t *testing.T) {
	raw := Data{
		"total_available":      30.0,
		"total_paid_available": 10.0,
		"grants": Data{"data": []any{
			Data{"id": "chatgpt_api_credits_promo_a", "grant_amount": 15.0, "used_amount": 5.0, "effective_at": unix(-time.Hour), "expires_at": unix(24 * time.Hour)},
			Data{"id": "chatgpt_api_credits_promo_b", "grant_amount": 10.0, "used_amount": 0.0, "expires_at": unix(72 * time.Hour)},
			Data{"id": "chatgpt_api_credits_promo_sched", "grant_amount": 50.0, "used_amount": 0.0, "is_scheduled": true},
			Data{"id": "chatgpt_api_credits_promo_future", "grant_amount": 40.0, "used_amount": 0.0, "effective_at": unix(time.Hour)},
			Data{"id": "in_held", "grant_amount": 70.0, "used_amount": 0.0, "is_held_for_prepaid_transition": true},
			Data{"id": "credit_grant_unknown", "grant_amount": 100.0, "used_amount": 0.0},
			Data{"id": "credit_grant_malformed", "grant_amount": 1.0, "used_amount": 9.0}, // unrecognised → never validated
			Data{"id": "in_paid", "grant_amount": 12.0, "used_amount": 2.0, "effective_at": unix(0), "expires_at": unix(24*time.Hour + 500*time.Millisecond)},
			Data{"id": "in_expired", "grant_amount": 8.0, "used_amount": 0.0, "expires_at": unix(0)},
			Data{"id": "in_used_up", "grant_amount": 5.0, "used_amount": 5.0},
		}},
	}
	d := NormalizeCreditGrants(raw, fixtureTime)
	if d["total"] != 30.0 || d["purchased_balance"] != 10.0 || d["promotional_balance"] != 20.0 || d["currency"] != "USD" {
		t.Fatalf("balances: %v", d)
	}
	promo, paid := list(d["grants"]), list(d["purchased_grants"])
	if len(promo) != 2 || len(paid) != 1 {
		t.Fatalf("promo=%v paid=%v", promo, paid)
	}
	for _, g := range promo {
		if g := obj(g); g["program_id"] != "chatgpt_api_credits_promo" || g["name"] != "ChatGPT API credit" {
			t.Fatalf("promo bucket contaminated: %v", g)
		}
	}
	p := obj(paid[0])
	if p["program_id"] != "openai_purchased_credit" || p["name"] != "Purchased API credit" || p["remaining"] != 10.0 || p["granted"] != 12.0 {
		t.Fatalf("purchased bucket: %v", p)
	}
	if obj(promo[1])["granted_at"] != nil || obj(promo[0])["granted_at"] == nil {
		t.Fatalf("granted_at mapping: %v", promo)
	}

	// Promo and purchased tranches expiring within the same second pool.
	view := SpendableView(d, fixtureTime)
	n := obj(view["next_expiring_tranche"])
	if n["remaining"] != 20.0 || n["granted"] != 27.0 || n["overlap_count"] != 3 || n["urgency"] != "red" || n["hours_to_expire"] != 24.0 {
		t.Fatalf("pooled tranche: %v", n)
	}
	// Once the promo grant lapses only its balance is reduced.
	view = SpendableView(d, fixtureTime.Add(24*time.Hour))
	if view["promotional_balance"] != 10.0 || view["purchased_balance"] != 10.0 || view["total"] != 20.0 {
		t.Fatalf("after promo lapse: %v", view)
	}
	n = obj(view["next_expiring_tranche"])
	if n["remaining"] != 10.0 || n["overlap_count"] != 2 || n["urgency"] != "red" || n["hours_to_expire"] != 0.0 {
		t.Fatalf("purchased tranche after promo lapse: %v", n)
	}
}

func TestNormalizeGrantsReconciliation(t *testing.T) {
	rows := func(extra ...any) Data {
		return Data{"data": append([]any{
			Data{"id": "chatgpt_api_credits_promo_a", "grant_amount": 6.0, "used_amount": 1.0},
			Data{"id": "in_a", "grant_amount": 4.0, "used_amount": 0.0},
		}, extra...)}
	}
	for _, c := range []struct {
		name            string
		raw             Data
		promo, paid     int // -1 means nil
		total, promoBal any
	}{
		{"both match", Data{"total_available": 9.0, "total_paid_available": 4.0, "grants": rows()}, 1, 1, 9.0, 5.0},
		{"promo mismatch keeps purchased", Data{"total_available": 10.0, "total_paid_available": 4.0, "grants": rows()}, -1, 1, 10.0, 6.0},
		// 1/128 is exact in binary and below the 0.01 purchased tolerance.
		{"paid within cent tolerance", Data{"total_available": 9.0078125, "total_paid_available": 4.0078125, "grants": rows()}, 1, 1, 9.0078125, 5.0},
		{"paid mismatch keeps promo", Data{"total_available": 10.0, "total_paid_available": 5.0, "grants": rows()}, 1, -1, 10.0, 5.0},
		{"recognised malformed row aborts both", Data{"total_available": 9.0, "total_paid_available": 4.0, "grants": rows(Data{"id": "in_bad", "grant_amount": 1.0, "used_amount": 2.0})}, -1, -1, 9.0, 5.0},
		{"missing amount aborts", Data{"total_available": 9.0, "total_paid_available": 4.0, "grants": rows(Data{"id": "chatgpt_api_credits_promo_x", "used_amount": 0.0})}, -1, -1, 9.0, 5.0},
		{"negative used aborts", Data{"total_available": 9.0, "total_paid_available": 4.0, "grants": rows(Data{"id": "in_neg", "grant_amount": 1.0, "used_amount": -1.0})}, -1, -1, 9.0, 5.0},
		{"total below paid nulls promo", Data{"total_available": 3.0, "total_paid_available": 4.0, "grants": rows()}, -1, 1, 3.0, nil},
		{"negative total nulls total and promo", Data{"total_available": -1.0, "total_paid_available": 4.0, "grants": rows()}, -1, 1, nil, nil},
		{"has_more is incomplete", Data{"total_available": 9.0, "total_paid_available": 4.0, "grants": Data{"data": list(rows()["data"]), "has_more": true}}, -1, -1, 9.0, 5.0},
		{"missing list", Data{"total_available": 9.0, "total_paid_available": 4.0}, -1, -1, 9.0, 5.0},
		{"zero balances, empty list", Data{"total_available": 0.0, "total_paid_available": 0.0, "grants": Data{"data": []any{}}}, 0, 0, 0.0, 0.0},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := NormalizeCreditGrants(c.raw, fixtureTime)
			if d["total"] != c.total || d["promotional_balance"] != c.promoBal {
				t.Fatalf("total=%v promo=%v", d["total"], d["promotional_balance"])
			}
			for _, k := range []struct {
				key  string
				want int
			}{{"grants", c.promo}, {"purchased_grants", c.paid}} {
				got := d[k.key]
				if k.want < 0 {
					if got != nil {
						t.Errorf("%s: want nil, got %v", k.key, got)
					}
				} else if got == nil || len(list(got)) != k.want {
					t.Errorf("%s: want %d rows, got %v", k.key, k.want, got)
				}
			}
		})
	}
}

func TestNormalizeGrantsMaxCap(t *testing.T) {
	build := func(n int) Data {
		rows := make([]any, n)
		for i := range rows {
			rows[i] = Data{"id": fmt.Sprintf("in_%d", i), "grant_amount": 1.0, "used_amount": 0.0}
		}
		return Data{"total_available": float64(n), "total_paid_available": float64(n), "grants": Data{"data": rows}}
	}
	d := NormalizeCreditGrants(build(MaxGrants), fixtureTime)
	if len(list(d["purchased_grants"])) != MaxGrants || d["grants"] == nil || len(list(d["grants"])) != 0 {
		t.Fatalf("at cap: paid=%d promo=%v", len(list(d["purchased_grants"])), d["grants"])
	}
	d = NormalizeCreditGrants(build(MaxGrants+1), fixtureTime)
	if d["purchased_grants"] != nil || d["grants"] != nil || d["total"] != float64(MaxGrants+1) {
		t.Fatalf("over cap must drop grant rows but keep balances: %v", d)
	}
}

func TestNormalizeGrantsBoundaryTimes(t *testing.T) {
	raw := Data{"total_available": 3.0, "total_paid_available": 3.0, "grants": Data{"data": []any{
		Data{"id": "in_starts_now", "grant_amount": 1.0, "used_amount": 0.0, "effective_at": unix(0)},
		Data{"id": "in_expires_now", "grant_amount": 5.0, "used_amount": 0.0, "expires_at": unix(0)},
		Data{"id": "in_starts_soon", "grant_amount": 5.0, "used_amount": 0.0, "effective_at": unix(time.Millisecond)},
		Data{"id": "in_far", "grant_amount": 2.0, "used_amount": 0.0, "expires_at": 253402300800.0}, // beyond year 9999
	}}}
	d := NormalizeCreditGrants(raw, fixtureTime)
	paid := list(d["purchased_grants"])
	if len(paid) != 2 {
		t.Fatalf("want starts_now + far, got %v", paid)
	}
	if obj(paid[0])["granted_at"] != "2025-01-01T00:00:00+00:00" || obj(paid[1])["expires_at"] != nil {
		t.Fatalf("epoch mapping: %v", paid)
	}
}

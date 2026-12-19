package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestNextTranche(t *testing.T) {
	now := time.Now()
	item := func(d time.Duration, amount any) Object {
		return Object{"remaining": amount, "expires_at": ISO(now.Add(d)), "granted": 10}
	}
	a := []any{item(time.Hour, "4.5"), item(time.Hour+500*time.Millisecond, 1), item(2*time.Hour, 9), item(-time.Hour, 10), item(time.Minute, true)}
	v := NextTranche(a, now)
	if v == nil || v.Remaining != 5.5 || v.Count != 3 || v.Granted == nil || *v.Granted != 20 || v.Urgency != "red" {
		t.Fatal(v)
	}
	delete(Obj(a[0]), "granted")
	if NextTranche(a, now).Granted != nil {
		t.Fatal("unknown grant")
	}
}
func TestSpendable(t *testing.T) {
	now := time.Now()
	p := Object{"total": 10, "grants": []any{Object{"expires_at": ISO(now.Add(-time.Second)), "remaining": 1}}}
	Spendable(p, now)
	if p["total"] != nil {
		t.Fatal("expired grant still counted")
	}
}
func TestNullFields(t *testing.T) {
	b, e := json.Marshal(CreditRecord{})
	if e != nil {
		t.Fatal(e)
	}
	var v Object
	if json.Unmarshal(b, &v) != nil || len(v) != 21 {
		t.Fatal("credit shape")
	}
	for _, k := range []string{"observed_at", "grants", "purchased_balance", "total", "refresh_error_code"} {
		if n, ok := v[k]; !ok || n != nil {
			t.Fatal(k)
		}
	}
}
func TestLang(t *testing.T) {
	t.Setenv("AI_LIMIT_LANG", "zh-Hans")
	if Lang() != "zh" {
		t.Fatal()
	}
	t.Setenv("AI_LIMIT_LANG", "fr")
	if Lang() != "en" {
		t.Fatal()
	}
}

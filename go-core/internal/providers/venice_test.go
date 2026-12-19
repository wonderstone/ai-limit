package providers

import (
	"io"
	"net/http"
	"testing"
)

func TestVeniceBillingBalance(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "https://api.venice.ai/api/v1/billing/balance" || r.Header.Get("Authorization") != "Bearer key" {
			t.Fatal("bad request")
		}
		io.WriteString(w, `{"balances":{"usd":"-3","bundledCredits":"2","earnedCredits":6,"diem":3},"canConsume":false,"diemEpochAllocation":8}`)
	})
	d, err := c.Venice(t.Context(), Session{Token: "key"})
	if err != nil || d["total_usd"] != 5.0 || d["diem_remaining_percent"] != 38 || d["available"] != false {
		t.Fatal(d, err)
	}
}

func TestVeniceLegacyFallback(t *testing.T) {
	for _, code := range []int{200, 401, 404, 500} {
		calls := 0
		c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				w.WriteHeader(code)
				io.WriteString(w, `{"balances":{"usd":"NaN","diem":false}}`)
				return
			}
			if r.URL.String() != "https://api.venice.ai/api/v1/api_keys/rate_limits" {
				t.Fatal("bad legacy endpoint")
			}
			io.WriteString(w, `{"data":{"balances":{"USD":25,"BUNDLED_CREDITS":0,"DIEM":0},"apiTier":{"id":"paid"}}}`)
		})
		d, err := c.Venice(t.Context(), Session{Token: "key"})
		if err != nil || calls != 2 || d["total_usd"] != 25.0 || d["api_tier"] != "paid" || d["available"] != true || d["earned_credits"] != nil {
			t.Fatal(d, err)
		}
	}
}

func TestVeniceDiemOnly(t *testing.T) {
	d, err := normalizeVenice(Data{"balances": Data{"diem": 55, "usd": false}, "diemEpochAllocation": 10}, true)
	if err != nil || d["total_usd"] != nil || d["available"] != true || d["diem_remaining_percent"] != 100 {
		t.Fatal(d, err)
	}
}

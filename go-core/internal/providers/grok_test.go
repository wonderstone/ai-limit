package providers

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net/http"
	"testing"
)

func grokVarintTest(field byte, v uint64) []byte {
	return binary.AppendUvarint([]byte{field << 3}, v)
}
func grokFloatTest(field byte, v float32) []byte {
	return binary.LittleEndian.AppendUint32([]byte{field<<3 | 5}, math.Float32bits(v))
}
func grokNestedTest(field byte, parts ...[]byte) []byte {
	data := bytes.Join(parts, nil)
	return append(binary.AppendUvarint([]byte{field<<3 | 2}, uint64(len(data))), data...)
}
func grokFrameTest(flag byte, b []byte) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{flag}, uint32(len(b))), b...)
}

func TestGrokUsage(t *testing.T) {
	msg := grokNestedTest(1,
		grokVarintTest(11, 1), grokFloatTest(1, 42.3),
		grokNestedTest(12, grokVarintTest(1, 1250)), grokNestedTest(2, grokVarintTest(1, 500)), grokNestedTest(3, grokVarintTest(1, math.MaxUint64)),
		grokNestedTest(5, grokVarintTest(1, 1792382800)),
		grokNestedTest(8, grokVarintTest(1, 2), grokNestedTest(2, grokVarintTest(1, 1791777868)), grokNestedTest(3, grokVarintTest(1, 1792382668))),
		grokNestedTest(7, grokVarintTest(1, 4), grokFloatTest(2, 12.5)),
		grokNestedTest(7, grokVarintTest(1, 5), grokFloatTest(2, 17.5)),
		grokNestedTest(7, grokVarintTest(1, 90), grokFloatTest(2, float32(math.NaN()))))
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.URL.String() != "https://grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig" || r.Method != "POST" ||
			r.Header.Get("Cookie") != "sso-rw=key" || r.Header.Get("X-Grpc-Web") != "1" || r.Header.Get("Referer") != GrokUsageURL ||
			r.Header.Get("Content-Type") != "application/grpc-web+proto" || !bytes.Equal(b, make([]byte, 5)) {
			t.Fatal("unexpected request")
		}
		w.Write(grokFrameTest(0, msg))
		w.Write(grokFrameTest(128, []byte("grpc-status: 0\r\n")))
	})
	d, err := c.Grok(t.Context(), Session{Cookie: "sso-rw=key"})
	summary, products := obj(d["summary"]), arr(d["products"])
	if err != nil || d["period_type"] != "weekly" || d["reset_time"] != "2026-10-19T04:04:28Z" || d["period_start"] != "2026-10-12T04:04:28Z" ||
		d["on_demand_used_cents"] != int64(0) || summary["used_percent"] != 43 || summary["remaining_percent"] != 57 || summary["used_percent_exact"] != 42.3 ||
		summary["prepaid_balance_usd"] != 12.5 || summary["on_demand_enabled"] != true || len(products) != 3 ||
		obj(products[0])["product"] != "imagine" || obj(products[2])["product"] != "product_90" || obj(products[2])["used_percent"] != 0.0 {
		t.Fatal(d, err)
	}
}

func TestGrokBillingFallback(t *testing.T) {
	msg := grokNestedTest(1, grokVarintTest(11, 1), grokFloatTest(1, 120), grokNestedTest(5, grokVarintTest(1, 1792382668)))
	d, err := normalizeGrok(msg)
	if err != nil || d["reset_time"] != "2026-10-19T04:04:28Z" || obj(d["primary"])["remaining_percent"] != 0 {
		t.Fatal(d, err)
	}
}

func TestGrokStatuses(t *testing.T) {
	for _, status := range []string{"7", "16", "9", "13", "sentinel"} {
		for _, header := range []bool{true, false} {
			c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
				if header {
					w.Header().Set("Grpc-Status", status)
					return
				}
				w.Write(grokFrameTest(128, []byte(fmt.Sprintf("grpc-status:%s\r\ngrpc-message: sentinel\r\n", status))))
			})
			_, err := c.Grok(t.Context(), Session{Cookie: "sso=key"})
			quotaError(t, err, status == "7" || status == "16")
			if status == "9" && err.Error() != "grok_missing_supergrok_pool" {
				t.Fatal(err)
			}
		}
	}
}

func TestGrokMalformedMessages(t *testing.T) {
	for _, raw := range [][]byte{nil, {0}, {0, 0, 0, 0, 1}, {1, 0, 0, 0, 0}, {128, 0, 0, 0, 0}} {
		_, err := grokFrame(raw)
		quotaError(t, err, false)
	}
	for _, raw := range [][]byte{nil, {10, 0}, {10, 3, 1}, {10, 255}, {128}, {8, 128}, {11}, {13}, {9, 1}, {10, 1, 8}} {
		_, err := normalizeGrok(raw)
		quotaError(t, err, false)
	}
}

func TestGrokSavedPage(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("snapshot must not switch to a live account") })
	s := Session{Cookie: "sso=key", Binding: "Default", Profile: "Default", Snapshot: Data{"format": "ai-limit.page/v1", "provider": "grok", "account": "me", "observed_at": "2026-11-10T09:00:00Z",
		"source": GrokUsageURL, "reset_time": "2026-11-17T09:00:00Z", "used_percent": 40}}
	d, err := c.Grok(t.Context(), s)
	if err != nil || d["page_snapshot"] != true || obj(d["summary"])["remaining_percent"] != 60.0 {
		t.Fatal(d, err)
	}
	s.Profile = "Profile 1"
	_, err = c.Grok(t.Context(), s)
	quotaError(t, err, false)
	s.Profile = s.Binding
	s.Snapshot["reset_time"] = "2026-11-10T10:00:00Z"
	_, err = c.Grok(t.Context(), s)
	quotaError(t, err, false)
}

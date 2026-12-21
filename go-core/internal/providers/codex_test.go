package providers

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// codexWindow reads the Balance-group window from collector output. It is a
// test-only probe of the provider payload shape: the live API path uses
// engine.codexWindow. Legacy primary data alone does not prove a five-hour
// window here.
func codexWindow(d Data, window string) (remaining, reset any) {
	if window != "weekly" && window != "5h" {
		return nil, nil
	}
	var bucket Data
	for _, v := range arr(d["groups"]) {
		g := obj(v)
		if g["default_group"] != true && !strings.EqualFold(strings.TrimSpace(str(g["display_name"])), "balance") {
			continue
		}
		for _, b := range arr(g["buckets"]) {
			if obj(b)["window"] == window {
				bucket = obj(b)
				break
			}
		}
		if bucket != nil {
			break
		}
	}
	if bucket == nil {
		for _, v := range arr(d["buckets"]) {
			b := obj(v)
			if b["window"] == window && strings.EqualFold(strings.TrimSpace(str(b["group_display_name"])), "balance") {
				bucket = b
				break
			}
		}
	}
	remaining = bucket["remaining_percent"]
	if remaining == nil {
		if n, ok := number(bucket["used_percent"]); ok {
			remaining = 100 - n
		}
	}
	if remaining == nil {
		remaining = obj(d["summary"])[window+"_remaining_percent"]
	}
	if window == "weekly" {
		legacy := obj(d["secondary"])
		if remaining == nil {
			if n, ok := number(legacy["used_percent"]); ok {
				remaining = 100 - n
			}
		}
		if bucket == nil {
			bucket = legacy
		}
	}
	reset = bucket["resets_at"]
	if reset == nil || reset == "" || reset == float64(0) {
		reset = bucket["reset_time"]
	}
	return
}

func TestCodexSessionAndExpiries(t *testing.T) {
	now := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "window")
	count := 0
	c := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		count++
		if r.Header.Get("Cookie") == "" || r.Header.Get("Origin") != "https://chatgpt.com" || r.UserAgent() != ChatGPTUA {
			t.Error("missing headers")
		}
		if r.URL.Path != "/api/auth/session" && r.Header.Get("Authorization") != "Bearer valid" {
			t.Error("incorrect bearer")
		}
		switch r.URL.Path {
		case "/api/auth/session":
			if r.Header.Get("Cookie") == "__Secure-next-auth.session-token=old" {
				io.WriteString(w, `{"error":"RefreshAccessTokenError","message":"private"}`)
				return
			}
			io.WriteString(w, `{"accessToken":"valid","account":{"id":"account_1"}}`)
		case "/backend-api/codex/usage":
			io.WriteString(w, `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":9.5,"limit_window_seconds":18000,"reset_at":2000000000},"secondary_window":{"used_percent":102,"limit_window_seconds":604800,"reset_at":2000000030}},"additional_rate_limits":[{"limit_name":"Old SPARK"},{"metered_feature":"new","rate_limit":{"primary_window":{"used_percent":99,"limit_window_seconds":18000}}}],"rateLimits":{"credits":{"hasCredits":"yes","unlimited":"false"},"rateLimitResetCredits":{"availableCount":"2"}}}`)
		case "/backend-api/accounts/account_1/remaining_balance":
			gz := gzip.NewWriter(w)
			io.WriteString(gz, `{"balance":"10.00","expiring_balance_details":[{"amount_remaining":"2","expiry_date":"2026-11-12T12:00:00Z"},{"amount_remaining":3,"expiry_date":"2026-11-11T10:00:00.5Z"},{"amount_remaining":"4.0000001","amount_granted":10,"grant_type":"\u0001promo","expiry_date":"2026-11-11T10:00:00Z"},{"remaining":9,"expires_at":"2026-11-10T10:00:00Z"},{"remaining":-2},{"remaining":"NaN"}]}`)
			gz.Close()
		default:
			t.Error("unexpected path")
		}
	})
	c.Now = func() time.Time { return now }
	fallback := CodexFallback{WindowFile: path}
	d, source, e := c.CurrentCodex(t.Context(), []Session{{Cookie: "_cfuvid=only"}, {Cookie: "__Secure-next-auth.session-token=old"}, {Cookie: "__Secure-next-auth.session-token.0=ok; __Secure-next-auth.session-token.1=ok", Profile: "chosen"}}, fallback)
	if e != nil || source != "web" || count != 4 || !fallback.active(now) || d["cookie_source"] != "chosen" {
		t.Fatal(source, count, e)
	}
	if rem, reset := codexWindow(d, "5h"); rem != 90 || reset != 2000000000. {
		t.Fatal(rem, reset)
	}
	if rem, reset := codexWindow(d, "weekly"); rem != 0 || reset != 2000000030. {
		t.Fatal(rem, reset)
	}
	summary := obj(d["summary"])
	if summary["bucket_count"] != 3 || summary["group_count"] != 2 || summary["5h_remaining_percent"] != 90 {
		t.Fatal(summary)
	}
	credits := obj(d["credits"])
	next := obj(credits["next_expiring_tranche"])
	if credits["balance"] != "10.00" || obj(d["rate_limit_reset_credits"])["available_count"] != 2 || len(arr(credits["batches"])) != 4 || obj(arr(credits["batches"])[1])["grant_type"] != "promo" || next["remaining"] != 7. || next["granted"] != nil || next["urgency"] != "red" || next["overlap_count"] != 3 {
		t.Fatal(d)
	}
}
func TestCodexBalanceIsOptional(t *testing.T) {
	calls := 0
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if strings.HasSuffix(r.URL.Path, "remaining_balance") {
			http.Error(w, "sentinel", 500)
			return
		}
		io.WriteString(w, `{"credits":{"balance":"11","has_credits":true}}`)
	})
	for _, id := range []string{"../evil", "abc"} {
		got, e := c.Codex(t.Context(), Session{Token: "tok", AccountID: id})
		if e != nil || obj(got["credits"])["balance"] != "11" {
			t.Fatal(got, e)
		}
	}
	if calls != 3 {
		t.Fatal(calls)
	}
}
func TestCodexAuthAndFallback(t *testing.T) {
	for _, tc := range []struct {
		status       int
		body, source string
	}{
		{401, "token is expired: sentinel", "session_expired"}, {403, "sentinel", "no_access"}, {503, "sentinel", "snapshot"}, {200, "broken sentinel", "snapshot"},
	} {
		c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); io.WriteString(w, tc.body) })
		got, source, e := c.CurrentCodex(t.Context(), []Session{{Token: "tok"}}, CodexFallback{Snapshot: Data{"saved": true}})
		if source != tc.source || e == nil || strings.Contains(e.Error(), "sentinel") || (source == "snapshot") != (got != nil) {
			t.Error(tc, got, source, e)
		}
	}
}
func TestCodexProfileServerFailureStops(t *testing.T) {
	calls := 0
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) })
	if _, e := c.Profiles(t.Context(), "codex", []Session{{Token: "one"}, {Token: "two"}}); e == nil || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestCodexInventoryAndWindows(t *testing.T) {
	d := NormalizeCodexRemote(Data{"primary": Data{"usedPercent": 15}, "secondary": Data{"usedPercent": 30, "resetsAt": 77}, "credits": Data{"unknown": 1}, "rateLimitResetCredits": Data{"availableCount": -1}}, time.Time{})
	if d["credits"] != nil || obj(d["rate_limit_reset_credits"])["available_count"] != 0 {
		t.Fatal(d)
	}
	if rem, reset := codexWindow(d, "5h"); rem != nil || reset != nil {
		t.Error(rem, reset)
	}
	if rem, reset := codexWindow(d, "weekly"); rem != 70. || reset != 77 {
		t.Error(rem, reset)
	}
	list := make([]any, 129)
	list[128] = Data{"remaining": 1, "expires_at": "2099-11-10T10:00:00Z"}
	if len(codexBatches(list)) != 0 {
		t.Error("batch limit")
	}
}
func TestCodexWebSocket(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		r := bufio.NewReader(server)
		req, e := http.ReadRequest(r)
		if e != nil {
			t.Error(e)
			return
		}
		sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		fmt.Fprintf(server, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
		for _, method := range []string{"initialize", "account/rateLimits/read"} {
			op, raw, e := readFrame(r)
			var msg Data
			if e != nil || op != 1 || json.Unmarshal(raw, &msg) != nil || msg["method"] != method {
				t.Error("invalid request")
				return
			}
			if method == "initialize" && obj(obj(msg["params"])["capabilities"])["experimentalApi"] != true {
				t.Error("experimental API missing")
			}
		}
		for _, payload := range []string{`{"id":1}`, `{"id":2,"result":{"rateLimits":{"planType":"pro","credits":{"hasCredits":true,"balance":"5"}},"rateLimitResetCredits":{"availableCount":3}}}`} {
			h := []byte{129, byte(len(payload))}
			if len(payload) >= 126 {
				h = binary.BigEndian.AppendUint16([]byte{129, 126}, uint16(len(payload)))
			}
			server.Write(append(h, []byte(payload)...))
		}
	}()
	c := Client{}
	got, e := c.codexRPC(client, "127.0.0.1:1234")
	client.Close()
	<-done
	if e != nil || got["plan_type"] != "pro" || obj(got["credits"])["balance"] != "5" || obj(got["rate_limit_reset_credits"])["available_count"] != 3 {
		t.Fatal(got, e)
	}
}
func TestWebSocketBounded(t *testing.T) {
	for _, b := range [][]byte{{1, 0}, {129, 126}, {129, 127, 0, 0, 0, 0, 0, 17, 0, 0}, {129, 128, 0}} {
		if _, _, e := readFrame(bytes.NewReader(b)); e == nil {
			t.Error("accepted malformed frame")
		}
	}
}

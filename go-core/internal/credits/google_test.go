package credits

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const account = "ABCDEF-GHIJKL-MNOPQR"

func grant(id string, balance any, expiry int) []any {
	card := []any{nil, []any{expiry}, 0, 2, "", nil, []any{[]any{"NZD", 17, 800000000}, balance, "billingAccounts/" + account}, id, ""}
	return []any{19, 2, nil, nil, nil, nil, nil, nil, []any{1}, card}
}
func TestGoogleMoney(t *testing.T) {
	now := time.Unix(100, 0)
	unclaimed := grant("other", nil, 300)
	list(unclaimed[9])[3] = 1
	rows := []any{grant("spent", []any{"NZD"}, 300), grant("current", []any{"NZD", nil, 500000000}, 400), grant("whole", []any{"NZD", 10}, 500), grant("trailing", []any{"NZD", 2, nil}, 600), grant("expired", []any{"NZD", 10}, 100), unclaimed}
	d, e := NormalizeDeveloperCredits(rows, strings.ToLower(account), now)
	if e != nil || d["currency"] != "NZD" || d["promotional_balance"] != 12.5 || len(list(d["grants"])) != 4 || obj(at(d["grants"], 0))["expires_at"] != "1970-01-01T00:05:00+00:00" {
		t.Fatal(d, e)
	}
	if _, e = NormalizeDeveloperCredits(rows, "XXXXXX-GHIJKL-MNOPQR", now); e == nil || e.Error() != "google_credit_binding_unverified" {
		t.Fatal(e)
	}
	for _, v := range []any{[]any{}, []any{"USD", 1}, []any{"NZD", -1}, []any{"NZD", true}, []any{"NZD", 18}, []any{"NZD", 0, 1000000000}, []any{"NZD", 2, 0, 1}, []any{"NZD", json.Number("2.0")}} {
		if _, e = NormalizeDeveloperCredits([]any{grant("bad", v, 300)}, account, now); e == nil {
			t.Fatal(v)
		}
	}
	if _, e = NormalizeDeveloperCredits(append(rows, rows[0]), account, now); e == nil {
		t.Fatal("duplicate grant accepted")
	}
}

const googlePage = `{"cfb2h":"build","FdrFJe":"sid","SNlM0e":"synthetic"}`

func batch(w http.ResponseWriter, rpc string, v any) {
	b, _ := json.Marshal(v)
	io.WriteString(w, ")]}'\n123\n")
	json.NewEncoder(w).Encode([]any{[]any{"wrb.fr", rpc, string(b)}})
}
func TestGoogleBillingProtocol(t *testing.T) {
	calls := 0
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Host != "me.developers.google.com" || r.Header.Get("Accept-Language") != "en-US" || r.Header.Get("Cookie") != "SID=synthetic" {
			t.Error("bad billing headers")
		}
		if r.Method == "GET" && r.URL.Path == "/benefits" {
			io.WriteString(w, googlePage)
			return
		}
		if r.Method != "POST" || r.URL.Path != "/_/GoogleDeveloperProfile/data/batchexecute" || r.URL.Query().Get("rpcids") != "Ro0AYc" || r.URL.Query().Get("source-path") != "/benefits" || r.FormValue("at") != "synthetic" || r.Header.Get("X-Same-Domain") != "1" {
			t.Error("wrong read RPC")
		}
		batch(w, "Ro0AYc", []any{[]any{grant("current", []any{"NZD", 5}, 500)}})
	})
	c.Now = func() time.Time { return time.Unix(100, 0) }
	b := Binding{Provider: "google", Profile: "test", OrgID: account}
	s := Session{Cookie: "SID=synthetic"}
	if d := c.Fetch(t.Context(), b, s, false); d["error_code"] != "platform_session_permission_required" || calls != 0 {
		t.Fatal(d)
	}
	b.ReusePlatformSession = true
	d := c.Fetch(t.Context(), b, s, false)
	noSecrets(t, d)
	if calls != 2 || d["promotional_balance"] != 5.0 || d["purchased_balance"] != nil || d["total"] != nil || d["binding_status"] != "bound" {
		t.Fatal(d)
	}
}
func TestFlowProtocolProfilesAndCache(t *testing.T) {
	calls := 0
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Host != "flow.google.com" {
			t.Error("bad Flow host")
		}
		if calls == 1 {
			if r.Header.Get("Cookie") != "SID=first" {
				t.Error("wrong profile ordering")
			}
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			http.SetCookie(w, &http.Cookie{Name: "OSID", Value: "synthetic", Path: "/", Secure: true})
			io.WriteString(w, googlePage)
			return
		}
		if r.URL.Path != "/_/AiSandboxAngularFrontend/data/batchexecute" || r.Header.Get("Origin") != "https://flow.google.com" || r.Header.Get("Referer") != "https://flow.google.com/" || r.URL.Query().Get("rpcids") != "nzlxg" || r.FormValue("at") != "synthetic" || r.FormValue("f.req") != `[[["nzlxg","[]",null,"generic"]]]` {
			t.Error("bad Flow RPC")
		}
		if _, e := r.Cookie("OSID"); e != nil {
			t.Error("lost page cookie")
		}
		batch(w, "nzlxg", []any{200, 2, 3, 1, nil, 200, []any{2000000000}})
	})
	sessions := []Session{{Profile: "other", Cookie: "SID=second"}, {Profile: "preferred", Cookie: "SID=first"}}
	now := fixtureTime
	c.Now = func() time.Time { return now }
	obs, d, e := c.GoogleFlow(t.Context(), sessions, "preferred", false)
	noSecrets(t, d)
	if e != nil || obs != now || d["browser_profile"] != "other" || d["plan"] != "Ultra" || d["balance_total"] != 200.0 || d["top_up_credits"] != 0.0 || d["reset_at"] != "2033-05-18T03:33:20Z" || d["monthly_allowance"] != nil || len(list(d["profile_diagnostics"])) != 2 {
		t.Fatal(d, e)
	}
	now = now.Add(119 * time.Second)
	obs2, _, _ := c.GoogleFlow(t.Context(), sessions, "preferred", false)
	if obs2 != obs || calls != 3 {
		t.Fatal("Flow cache miss")
	}
	now = now.Add(time.Second)
	obs2, _, _ = c.GoogleFlow(t.Context(), sessions, "preferred", false)
	if obs2 != now || calls != 5 {
		t.Fatal("Flow cache expired late")
	}
}
func TestFlowRedirects(t *testing.T) {
	for _, tc := range []struct {
		path          string
		passive, auth bool
	}{
		{"/ServiceLogin?passive=true", true, false}, {"/ServiceLogin?passive=1", true, false}, {"/ServiceLogin?passive=false", false, true}, {"/v3/signin?secret=synthetic", false, true}, {"/SetOSID", true, false}, {"/RotateCookies", false, false}, {"/ServiceLogin/../signin", false, false}, {"/ServiceLogin/%2e%2e/Logout", false, false}, {"/SetOSID%2Fextra", false, false},
	} {
		u, _ := url.Parse("https://accounts.google.com" + tc.path)
		if p, a := googleAccountRedirect(u); p != tc.passive || a != tc.auth {
			t.Fatal(tc, p, a)
		}
	}
	for _, stage := range []string{"page", "rpc"} {
		calls := 0
		c := offline(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if stage == "rpc" && r.Method == "GET" {
				io.WriteString(w, googlePage)
				return
			}
			if calls > 2 {
				t.Error("cross-origin redirect followed")
			}
			w.Header().Set("Location", "https://evil.invalid/signin?auth=synthetic")
			w.WriteHeader(307)
		})
		s := Session{Cookie: "SID=synthetic"}
		_, d, e := c.GoogleFlow(t.Context(), []Session{s, s}, "", false)
		noSecrets(t, d)
		if e == nil || strings.Contains(e.Error(), "synthetic") || obj(at(d["profile_diagnostics"], 0))["reason"] != "unexpected_redirect" || len(list(d["profile_diagnostics"])) != 1 {
			t.Fatal(d, e)
		}
	}
}
func TestFlowMalformed(t *testing.T) {
	cases := []any{nil, []any{}, []any{true, 2, 3, 4, 1, 2}, []any{10, 2, 3, 4, -1, 2}, []any{10, 2, 3, 4, 1, 2, []any{253402300800}}, []any{10, 2, 3, 4, 1, 2, []any{true}}}
	for _, row := range cases {
		if _, e := ParseFlowCredits([]any{row}); e == nil {
			t.Fatal(row)
		}
	}
	d, e := ParseFlowCredits([]any{[]any{30, 8, 8, 1, 10, 20}})
	if e != nil || d["plan"] != "Pro+" || d["credit_mode"] != "daily" || d["daily_remaining"] != nil || d["reset_at"] != nil {
		t.Fatal(d, e)
	}
}

func TestFlowCookieScopeAndPassiveSSO(t *testing.T) {
	calls := 0
	c := offline(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if _, e := r.Cookie("shared"); e != nil {
			t.Error("missing explicitly shared cookie")
		}
		if _, e := r.Cookie("wrong"); e == nil {
			t.Error("cross-origin cookie forwarded")
		}
		if r.URL.Host == "accounts.google.com" {
			if r.Method != "GET" || r.URL.Path != "/ServiceLogin" {
				t.Error("unexpected passive request")
			}
			if _, e := r.Cookie("flow"); e == nil {
				t.Error("host-only Flow cookie forwarded")
			}
			if _, e := r.Cookie("accounts"); e != nil {
				t.Error("missing Accounts cookie")
			}
			w.Header().Set("Location", "https://flow.google.com/after")
			w.WriteHeader(302)
			return
		}
		if r.URL.Host != "flow.google.com" {
			t.Error("unexpected host")
		}
		if _, e := r.Cookie("accounts"); e == nil {
			t.Error("Accounts cookie leaked to Flow")
		}
		if _, e := r.Cookie("flow"); e != nil {
			t.Error("missing Flow cookie")
		}
		if r.URL.Path == "/" {
			w.Header().Set("Location", "https://accounts.google.com/ServiceLogin?passive=true")
			w.WriteHeader(302)
			return
		}
		if r.Method == "GET" {
			io.WriteString(w, googlePage)
			return
		}
		batch(w, "nzlxg", []any{10, 1, 1, 2, 0, 10})
	})
	s := Session{Profile: "test", Cookies: []http.Cookie{
		{Name: "shared", Value: "synthetic", Domain: ".google.com", Secure: true},
		{Name: "flow", Value: "synthetic", Domain: "flow.google.com"},
		{Name: "accounts", Value: "synthetic", Domain: "accounts.google.com"},
		{Name: "wrong", Value: "synthetic", Domain: "other.google.com"},
	}}
	_, d, e := c.GoogleFlow(t.Context(), []Session{s}, "", false)
	if e != nil || calls != 4 {
		t.Fatal(calls, d, e)
	}
	noSecrets(t, d)
	s.Cookies[0].Value = "changed"
	_, _, e = c.GoogleFlow(t.Context(), []Session{s}, "", false)
	if e != nil || calls != 8 {
		t.Fatal("stale session cache", calls, e)
	}
}

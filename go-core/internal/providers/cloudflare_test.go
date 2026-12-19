package providers

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCloudflareProfilesAndPermissions(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "dash.cloudflare.com" || r.Header.Get("X-Cross-Site-Security") != "dash" || r.Method != "GET" {
			t.Fatal("bad request")
		}
		if r.Header.Get("Cookie") == "vses2=old" {
			http.Error(w, "sentinel", 400)
			return
		}
		switch r.URL.RequestURI() {
		case "/api/v4/accounts?per_page=50":
			io.WriteString(w, `{"success":true,"result":[{"id":"a"},{"id":"b"},{"id":"c"},{"id":"../escape"}]}`)
		case "/api/v4/accounts/a/ai-gateway/billing/credit-balance":
			http.Error(w, "sentinel", 403)
		case "/api/v4/accounts/b/ai-gateway/billing/credit-balance":
			io.WriteString(w, `{"success":true,"result":{"balance":2500,"topup_config":{"threshold":99,"amount":501}}}`)
		case "/api/v4/accounts/b/ai-gateway/billing/spending-limit":
			http.Error(w, "sentinel", 500)
		case "/api/v4/accounts/c/ai-gateway/billing/credit-balance":
			io.WriteString(w, `{"success":true,"result":{"balance":115}}`)
		case "/api/v4/accounts/c/ai-gateway/billing/spending-limit":
			io.WriteString(w, `{"success":true,"result":{"enabled":true,"config":{"amount":20,"duration":"monthly"}}}`)
		default:
			t.Fatal("bad account path")
		}
	})
	d, err := c.CloudflareProfiles(t.Context(), []Session{{Profile: "old", Cookie: "vses2=old"}, {Profile: "live", Cookie: "vses2=live"}})
	accounts := arr(d["accounts"])
	if err != nil || d["browser_profile"] != "live" || d["total_usd"] != 26.15 || d["available"] != true || len(accounts) != 2 ||
		obj(accounts[0])["auto_topup_amount_usd"] != 5.01 || obj(accounts[0])["spending_limit_enabled"] != false ||
		obj(accounts[1])["spending_limit_period"] != "monthly" {
		t.Fatal(d, err)
	}
}

func TestCloudflarePinnedAccount(t *testing.T) {
	c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v4/accounts/pinned/") {
			t.Fatal("unexpected discovery")
		}
		if strings.HasSuffix(r.URL.Path, "credit-balance") {
			io.WriteString(w, `{"success":true,"result":{"balance":"2500"}}`)
			return
		}
		io.WriteString(w, `{"success":true,"result":{"enabled":false,"config":{"amount":10}}}`)
	})
	d, err := c.Cloudflare(t.Context(), Session{Cookie: "vses2=x", AccountID: "pinned"})
	if err != nil || d["total_usd"] != nil || obj(arr(d["accounts"])[0])["spending_limit_amount"] != nil {
		t.Fatal(d, err)
	}
}

func TestCloudflareFailures(t *testing.T) {
	for _, code := range []int{200, 400, 401, 403, 500} {
		c := quotaClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			io.WriteString(w, `{"success":false,"errors":["sentinel"]}`)
		})
		_, err := c.Cloudflare(t.Context(), Session{Cookie: "vses2=key"})
		quotaError(t, err, code == 400 || code == 401 || code == 403)
	}
}

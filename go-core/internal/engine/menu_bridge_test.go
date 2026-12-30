package engine

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func TestMenuBridgePublishesBrowserAndBillingSnapshots(t *testing.T) {
	c := liveConfig(t)
	at := time.Now().Add(-time.Minute).Truncate(time.Second)
	observed := model.ISO(at)
	reset := model.ISO(at.Add(2 * time.Hour))
	liveFile(t, filepath.Join(c.ConfigDir, "grok-chrome-profile"), "Default\n")
	liveFile(t, filepath.Join(c.ConfigDir, "api-credit-profiles.json"), `{
		"claude":{"profile":"Chrome/Default","organization_id":"org"},
		"google":{"profile":"Chrome/Default","organization_id":"org","reuse_platform_session":true},
		"openai":{"profile":"Chrome/Default","organization_id":"org","reuse_platform_session":true}
	}`)
	b := NewMenuBridge(c)
	q := model.Records{
		"claude": {"source": "browser", "available": true, "observed_at": observed, "5h_left": 80, "7d_left": 60},
		"codex":  {"source": "web", "available": true, "observed_at": observed, "5h_left": 80, "7d_left": 60},
		"gemini": {"source": "gemini.google.com/usage", "available": true, "subscription_status": "active",
			"observed_at": observed, "summary": row{"remaining_percent": 40, "reset_time": reset}},
		"google_flow": {"source": "flow.google.com RPC nzlxg", "browser_profile": "Chrome/Default",
			"available": true, "observed_at": observed, "balance_total": 0, "reset_at": reset},
		"grok": {"source": "grok.com GrokBuildBilling/GetGrokCreditsConfig", "profile": "Default",
			"available": true, "observed_at": observed, "on_demand_cap_cents": 100,
			"prepaid_balance_cents": 325,
			"window":                "weekly", "summary": row{"remaining_percent": 70, "reset_time": reset}},
	}
	credits := model.Records{}
	for _, name := range []string{"claude", "google", "openai"} {
		credits[name] = row{
			"provider": name, "status": "ok", "observed_at": observed, "checked_at": observed,
			"contract": model.CreditContract, "total": 10, "currency": "USD", "diagnostic": "PRIVATE",
			"account_identity":      row{"profile": "Chrome/Default", "label": "Chrome/Default", "token": "PRIVATE"},
			"organization_identity": row{"id": "org", "name": nil},
			"grants":                []any{row{"remaining": 10, "expires_at": reset, "raw": "PRIVATE"}},
		}
	}
	if err := b.publish(q, credits, time.Now()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(b.path)
	if st, statErr := os.Stat(b.path); err != nil || statErr != nil || st.Mode().Perm() != 0600 ||
		strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("bridge cache was not securely published")
	}
	w := store.ReadWidget(b.path, time.Now(), 300*time.Second)
	if legacy := obj(obj(w.Data["claude"])["api_credit"]); legacy["balance"] != 10.0 || legacy["observed_at"] != observed {
		t.Fatal("legacy Claude cache lost balance or observation time")
	}
	e := menuEngine(t, c, w.Data)
	p := e.Quota(t.Context(), false, true)
	for name := range q {
		if reading := p.Providers[name]; reading["available"] != true || reading["observed_at"] != observed {
			t.Errorf("%s bridge lost or re-dated the reading", name)
		}
	}
	for name := range credits {
		if r := p.APICredits.Providers[name]; r["total"] != 10.0 || r["observed_at"] != observed {
			t.Errorf("%s bridge lost or re-dated the API credit", name)
		}
	}
	if obj(p.Providers["grok"]["summary"])["prepaid_balance_usd"] != 3.25 {
		t.Fatal("Grok prepaid balance lost")
	}
	credits["claude"]["status"] = "stale"
	credits["claude"]["error_code"] = "auth_unavailable"
	b.input = MenuInput{Profiles: []MenuProfile{
		{Profile: "Chrome/Default", Denied: true},
		{Profile: "Chrome/Profile 2", Headers: map[string]string{"grok.com": "sso=fixture", "flow.google.com": "SID=fixture"}},
	}}
	if err := b.publish(model.Records{
		"gemini": missing("gemini"), "grok": missing("grok"), "google_flow": missing("google_flow"),
	}, credits, time.Now()); err != nil {
		t.Fatal(err)
	}
	w = store.ReadWidget(b.path, time.Now(), 300*time.Second)
	if r := obj(obj(w.Data["api_credits_v1"])["claude"]); r["status"] != "stale" || r["checked_at"] != observed {
		t.Fatal("allowlisted authentication error lost its attempt clock")
	}
	if d := obj(w.Data["claude"]); d["api_credit"] != nil || d["observed_at"] != observed {
		t.Fatal("auth failure was republished as a fresh legacy balance")
	}
	e = menuEngine(t, c, w.Data)
	q = e.Quota(t.Context(), false, true).Providers
	for _, name := range []string{"gemini", "grok", "google_flow"} {
		if d := q[name]; d["observed_at"] != observed || d["cache_stale"] != true || d["error_class"] != "permission_denied" {
			t.Errorf("%s reading lost its clock or permission status", name)
		}
	}
}

func TestUnreadableGrokProfileDoesNotUseAmbientSnapshot(t *testing.T) {
	c := liveConfig(t)
	if err := os.MkdirAll(c.ConfigDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(c.ConfigDir, "grok-chrome-profile")); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e := menuEngine(t, c, row{"cached_at": now.Unix(), "grok": row{
		"available": true, "observed_at": model.ISO(now), "profile": "", "unbound": true,
		"source": "grok.com GrokBuildBilling/GetGrokCreditsConfig", "window": "weekly",
		"left": 90, "reset": model.ISO(now.Add(time.Hour)),
	}})
	if p := e.Provider(t.Context(), "grok", false); p["available"] != false || !strings.Contains(model.Text(p["error"]), "unreadable") {
		t.Fatal("unreadable Grok binding switched to an ambient observation")
	}
}

func TestMenuInputDoesNotOverrideExplicitSession(t *testing.T) {
	c := liveConfig(t)
	p := &MenuBridge{input: MenuInput{Profiles: []MenuProfile{{
		Profile: "Chrome/Default", Headers: map[string]string{"grok.com": "sso=fixture"},
	}}}}
	b := browserFiles{home: c.Home, dir: c.ConfigDir, native: p.sessions}
	if s, configured := b.lookup("grok.com"); !configured || len(s) != 1 {
		t.Fatal("expected private app session")
	}
	liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"grok.com":[]}`)
	if s, configured := b.lookup("grok.com"); !configured || len(s) != 0 {
		t.Fatal("explicit session opt-out was ignored")
	}
}

func TestBrowserCookiesWithJSONValuesRemainUsable(t *testing.T) {
	claudeCookie := `g_state={"i_l":0,"i_ll":1}; anthropic-consent-preferences={"analytics":true}; sessionKey=sk-test; lastActiveOrg=org-123`
	if !usable("claude.ai", providers.Session{Cookie: claudeCookie}) {
		t.Fatal("expected claude.ai session with Chrome JSON cookies to be usable")
	}
	chatgptCookie := `g_state={"i_l":0}; __Secure-next-auth.session-token.0=tok-part`
	if !usable("chatgpt.com", providers.Session{Cookie: chatgptCookie}) {
		t.Fatal("expected chatgpt.com session with Chrome JSON cookies to be usable")
	}
	rhCookie := `g_state={"i_l":0}; Rh-Accesstoken=rh-tok`
	mb := &MenuBridge{input: MenuInput{Profiles: []MenuProfile{{
		Profile: "Chrome/Default",
		Headers: map[string]string{"runninghub.ai": rhCookie},
	}}}}
	if got, ok := mb.sessions("runninghub.ai"); !ok || len(got) != 1 || got[0].SiteToken != "rh-tok" {
		t.Fatalf("expected runninghub.ai SiteToken from JSON cookie header, got ok=%v sessions=%+v", ok, got)
	}
	for _, bad := range []string{"sessionKey=a; lastActiveOrg=b\r\n", "sessionKey=a\n; lastActiveOrg=b", "sessionKey=a\x00; lastActiveOrg=b"} {
		if usable("claude.ai", providers.Session{Cookie: bad}) {
			t.Fatalf("expected control char cookie %q to be rejected", bad)
		}
	}
	if _, ok := parseBrowserCookies("sessionKey=a\r\n; lastActiveOrg=b"); ok {
		t.Fatal("expected parseBrowserCookies to reject CRLF")
	}
}

func TestLiveRegistryRunningHubMultiProfileFallback(t *testing.T) {
	c := liveConfig(t)
	liveFile(t, filepath.Join(c.ConfigDir, "runninghub_api_key"), "PRIVATE-rh")

	producer := &MenuBridge{
		path:  filepath.Join(c.Home, ".ai-limit-menubar-cache.json"),
		pages: store.Pages{Dir: c.ConfigDir},
		input: MenuInput{Profiles: []MenuProfile{
			{
				Profile: "Chrome/Default",
				Headers: map[string]string{"www.runninghub.ai": `g_state={"i_l":0}; Rh-Accesstoken=expired-chrome`},
			},
			{
				Profile: "Chrome Canary/Default",
				Headers: map[string]string{"www.runninghub.ai": `Rh-Accesstoken=valid-canary`},
			},
		}},
	}

	var attempts []string
	client := &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		if r.URL.Host != "www.runninghub.ai" {
			t.Fatalf("unexpected host %s", r.URL.Host)
		}
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{},
				Request:    r,
				Body:       io.NopCloser(strings.NewReader(`{"code":"0","data":{"remainMoney":"4.3470","currency":"CNY","remainPoint":22}}`)),
			}, nil
		case "/uc/bill/v2/pointRecords":
			auth := r.Header.Get("Authorization")
			attempts = append(attempts, auth)
			if auth == "Bearer expired-chrome" {
				return &http.Response{
					StatusCode: 403,
					Header:     http.Header{},
					Request:    r,
					Body:       io.NopCloser(strings.NewReader(`{"code":401,"msg":"expired"}`)),
				}, nil
			}
			if auth == "Bearer valid-canary" {
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Request:    r,
					Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"pages":1,"records":[
						{"remainedUnit":"12000","amountUnit":12000,"sourceTypeDesc":"bonus","gainTime":"2026-12-01 10:00:00","expiredTime":"2099-01-15 22:00:00"},
						{"remainedUnit":"10000","amountUnit":10000,"sourceTypeDesc":"monthly","gainTime":"2026-12-01 10:00:00","expiredTime":"2099-02-15 22:00:00"}
					]}}`)),
				}, nil
			}
			t.Fatalf("unexpected Authorization header %q", auth)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		return nil, nil
	})}

	reg := liveRegistry(c, client, producer)
	got, err := reg.Providers["runninghub"].Collect(t.Context(), Options{})
	if err != nil {
		t.Fatalf("runninghub collect failed: %v", err)
	}
	if got["available"] != true || got["points_expiry_source"] != "browser live" ||
		got["points_next_expiry"] != "2099-01-15T14:00:00Z" || got["points_expiring_next"] != 12.0 ||
		len(list(got["point_batches"])) != 2 {
		t.Fatalf("expected browser live batches from Canary fallback, got %#v", got)
	}
	if !slices.Equal(attempts, []string{"Bearer expired-chrome", "Bearer valid-canary"}) {
		t.Fatalf("expected Chrome/Default then Chrome Canary/Default attempts, got %v", attempts)
	}
	info, err := os.Stat(filepath.Join(c.ConfigDir, "runninghub_points_cache.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected producer to persist 0600 points cache, got info=%v err=%v", info, err)
	}
}

func TestLiveRegistryRunningHubSkipsMismatchedAccountProfile(t *testing.T) {
	c := liveConfig(t)
	liveFile(t, filepath.Join(c.ConfigDir, "runninghub_api_key"), "PRIVATE-rh-acct-a")

	producer := &MenuBridge{
		path:  filepath.Join(c.Home, ".ai-limit-menubar-cache.json"),
		pages: store.Pages{Dir: c.ConfigDir},
		input: MenuInput{Profiles: []MenuProfile{
			{
				Profile: "Chrome/Default",
				Headers: map[string]string{"www.runninghub.ai": `Rh-Accesstoken=acct-b-token`},
			},
			{
				Profile: "Chrome Canary/Default",
				Headers: map[string]string{"www.runninghub.ai": `Rh-Accesstoken=acct-a-token`},
			},
		}},
	}

	var attempts []string
	client := &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		switch r.URL.Path {
		case "/uc/openapi/accountStatus":
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{},
				Request:    r,
				Body:       io.NopCloser(strings.NewReader(`{"code":"0","data":{"remainMoney":"4.3470","currency":"CNY","remainPoint":1000}}`)),
			}, nil
		case "/uc/bill/v2/pointRecords":
			auth := r.Header.Get("Authorization")
			attempts = append(attempts, auth)
			switch auth {
			case "Bearer acct-b-token":
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Request:    r,
					Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"pages":1,"records":[
						{"remainedUnit":"500000","amountUnit":500000,"sourceTypeDesc":"other-acct","gainTime":"2026-12-01 10:00:00","expiredTime":"2099-01-10 22:00:00"}
					]}}`)),
				}, nil
			case "Bearer acct-a-token":
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Request:    r,
					Body: io.NopCloser(strings.NewReader(`{"code":0,"data":{"pages":1,"records":[
						{"remainedUnit":"600000","amountUnit":600000,"sourceTypeDesc":"acct-a-early","gainTime":"2026-12-01 10:00:00","expiredTime":"2099-01-15 22:00:00"},
						{"remainedUnit":"400000","amountUnit":400000,"sourceTypeDesc":"acct-a-late","gainTime":"2026-12-01 10:00:00","expiredTime":"2099-02-15 22:00:00"}
					]}}`)),
				}, nil
			default:
				t.Fatalf("unexpected Authorization header %q", auth)
			}
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		return nil, nil
	})}

	reg := liveRegistry(c, client, producer)
	got, err := reg.Providers["runninghub"].Collect(t.Context(), Options{})
	if err != nil {
		t.Fatalf("runninghub collect failed: %v", err)
	}
	if got["available"] != true || got["points_expiry_source"] != "browser live" ||
		got["points_next_expiry"] != "2099-01-15T14:00:00Z" || got["points_expiring_next"] != 600.0 ||
		len(list(got["point_batches"])) != 2 {
		t.Fatalf("expected Account B profile rejected and Account A Canary profile used, got %#v", got)
	}
	if !slices.Equal(attempts, []string{"Bearer acct-b-token", "Bearer acct-a-token"}) {
		t.Fatalf("unexpected attempt order: %v", attempts)
	}
}

func TestMenuBridgeGeminiFallsBackPastRedirectedAndFreeProfiles(t *testing.T) {
	c := liveConfig(t)
	resetUnix := time.Now().Add(48 * time.Hour).Unix()
	geminiHTML := `{"cfb2h":"bl-fixture","FdrFJe":"123456","SNlM0e":"at-fixture"}`
	freeRPC := ")]}'\n\n" + `[["wrb.fr","jSf9Qc","[1,[]]",null,null,null,"generic"]]` + "\n"
	ultraRPC := fmt.Sprintf(")]}'\n\n[[\"wrb.fr\",\"jSf9Qc\",\"[3,[[null,0.28,2,[%d]]]]\",null,null,null,\"generic\"]]\n", resetUnix)

	t.Run("falls back past 302 redirect and free tier to active Canary profile", func(t *testing.T) {
		var attempts []string
		producer := &MenuBridge{
			path: filepath.Join(c.Home, ".ai-limit-menubar-cache.json"),
			input: MenuInput{
				Profiles: []MenuProfile{
					{Profile: "Chrome/Default", Headers: map[string]string{"gemini.google.com": "SID=stale-default"}},
					{Profile: "Chrome/Profile 1", Headers: map[string]string{"gemini.google.com": "SID=free-profile"}},
					{Profile: "Chrome Canary/Default", Headers: map[string]string{"gemini.google.com": "SID=ultra-canary"}},
				},
			},
		}
		client := &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
			cookie := r.Header.Get("Cookie")
			switch r.URL.Path {
			case "/usage":
				attempts = append(attempts, cookie)
				if cookie == "SID=stale-default" {
					return &http.Response{
						StatusCode: 302,
						Header:     http.Header{"Location": {"https://accounts.google.com/ServiceLogin"}},
						Request:    r,
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Request:    r,
					Body:       io.NopCloser(strings.NewReader(geminiHTML)),
				}, nil
			case "/_/BardChatUi/data/batchexecute":
				body := ultraRPC
				if cookie == "SID=free-profile" {
					body = freeRPC
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Request:    r,
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			default:
				t.Fatalf("unexpected path %s", r.URL.Path)
				return nil, nil
			}
		})}

		reg := liveRegistry(c, client, producer)
		got, err := reg.Providers["gemini"].Collect(t.Context(), Options{})
		if err != nil {
			t.Fatalf("gemini collect failed: %v", err)
		}
		rem, ok := model.Number(obj(got["summary"])["remaining_percent"])
		if got["available"] != true || got["plan"] != "Ultra" || !ok || rem != 72 {
			t.Fatalf("expected active Ultra reading from Chrome Canary fallback, got %#v", got)
		}
		if !slices.Equal(attempts, []string{"SID=stale-default", "SID=free-profile", "SID=ultra-canary"}) {
			t.Fatalf("unexpected profile attempt order: %v", attempts)
		}
	})

	t.Run("all redirected returns typed gemini_session_redirected error", func(t *testing.T) {
		producer := &MenuBridge{
			path: filepath.Join(c.Home, ".ai-limit-menubar-cache.json"),
			input: MenuInput{
				Profiles: []MenuProfile{
					{Profile: "Chrome/Default", Headers: map[string]string{"gemini.google.com": "SID=stale-1"}},
					{Profile: "Chrome Canary/Default", Headers: map[string]string{"gemini.google.com": "SID=stale-2"}},
				},
			},
		}
		client := &http.Client{Transport: quotaTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 302,
				Header:     http.Header{"Location": {"https://accounts.google.com/ServiceLogin"}},
				Request:    r,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})}

		reg := liveRegistry(c, client, producer)
		got, err := reg.Providers["gemini"].Collect(t.Context(), Options{})
		if err != nil {
			t.Fatalf("expected typed failure payload, got raw err: %v", err)
		}
		if got["available"] != false || got["error_code"] != "gemini_session_redirected" {
			t.Fatalf("expected gemini_session_redirected failure, got %#v", got)
		}
	})
}

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/credits"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

type liveTransport func(*http.Request) string

func (f liveTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

type quotaTransport func(*http.Request) (*http.Response, error)

func (f quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func liveConfig(t *testing.T) Config {
	t.Helper()
	c := config(t)
	c.ConfigDir = filepath.Join(c.Home, "config", "ai-limit")
	c.ReadOnly = true
	t.Setenv("HOME", c.Home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Dir(c.ConfigDir))
	t.Setenv("AI_LIMIT_LANG", "en")
	for _, key := range strings.Fields("AI_LIMIT_LLM_ENV_FILES INFOWEAVE_LLM_ENV_FILES COPILOT_GITHUB_TOKEN GH_TOKEN GITHUB_TOKEN RUNNINGHUB_API_KEY RUNNINGHUB_BASE_URL VENICE_API_KEY CLOUDFLARE_ACCOUNT_ID") {
		t.Setenv(key, "")
	}
	for key := range credits.LLMEnvironment() {
		t.Setenv(key, "")
	}
	return c
}

func liveFile(t *testing.T, path, data string) {
	t.Helper()
	if err := store.AtomicWrite(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func TestLiveMissing(t *testing.T) {
	c := liveConfig(t)
	r := newLiveRegistry(c, &http.Client{Transport: liveTransport(func(*http.Request) string {
		t.Error("unexpected network access without credentials")
		return "{}"
	})})
	if len(r.Providers) != 12 || r.Credits == nil {
		t.Fatal("incomplete registry")
	}
	e := New(c, r)
	defer e.Close()
	q := e.Quota(t.Context(), false, true)
	if len(q.Providers) != 5 || len(q.APICredits.Providers) != 3 {
		t.Fatal("wrong aggregate membership")
	}
	for _, name := range strings.Fields("openai google claude") {
		rec := q.APICredits.Providers[name]
		if rec["error_code"] != "binding_required" || rec["status"] != "unknown" || rec["binding_status"] != "unbound" {
			t.Error(name, "missing binding")
		}
	}
	for name, want := range map[string]string{
		"claude":      "No Claude browser session found; please sign in at claude.ai",
		"copilot":     "GitHub Copilot sign-in not found. Run copilot login or gh auth login first",
		"codex":       "web: cannot read chatgpt.com cookies, please log in to chatgpt.com in your browser → app-server: monitor_disabled",
		"grok":        "grok.com sign-in cookies not found; sign in to grok.com in your browser",
		"gemini":      "No Google cookies for gemini.google.com in Chrome",
		"google_flow": "No Google cookies for flow.google.com in Chrome",
		"venice":      "Venice API key not found. Set VENICE_API_KEY or ~/.venice_api_key",
		"runninghub":  "RunningHub API key not found. Set RUNNINGHUB_API_KEY or ~/.runninghub_api_key",
		"cloudflare":  "Cloudflare sign-in cookies not found; sign in to dash.cloudflare.com in Chrome",
	} {
		p := e.Provider(t.Context(), name, false)
		if p["available"] != false || p["error"] != want || p["provider"] != name {
			t.Error(name, "missing-auth response")
		}
		class := "not_logged_in"
		if name == "copilot" || name == "venice" || name == "runninghub" {
			class = "unknown_error"
		}
		if p["error_class"] != class || p["needs_human"] != (class == "not_logged_in") {
			t.Error(name, p["error_class"])
		}
	}
	if q.Providers["gemini"]["error_code"] != "gemini_session_missing" {
		t.Error("gemini code")
	}
	t.Setenv("AI_LIMIT_LANG", "zh")
	if e.Provider(t.Context(), "claude", false)["error"] != "未找到有效的 Claude 浏览器登录，请先打开 claude.ai 登录" {
		t.Error("wrong locale")
	}
}

func TestClaudePlanUsesOnlyMatchingOrganizationTier(t *testing.T) {
	for org, want := range map[string]string{"matching-org": "Ultra", "another-org": "Max"} {
		t.Run(org, func(t *testing.T) {
			c := liveConfig(t)
			liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"claude.ai":[{"cookie":"sessionKey=key; lastActiveOrg=`+org+`"}]}`)
			liveFile(t, filepath.Join(c.Home, ".claude.json"), `{"oauthAccount":{"organizationUuid":"matching-org","organizationRateLimitTier":"default_claude_max_20x"}}`)
			transport := liveTransport(func(r *http.Request) string {
				if strings.HasSuffix(r.URL.Path, "/usage") {
					return `{"five_hour":{"utilization":25}}`
				}
				return `{"capabilities":["claude_max"]}`
			})
			e := New(c, newLiveRegistry(c, &http.Client{Transport: transport}))
			defer e.Close()
			if got := e.Provider(t.Context(), "claude", false)["plan"]; got != want {
				t.Fatalf("plan = %v; want %s", got, want)
			}
		})
	}
}

func TestLiveRegistry(t *testing.T) {
	c := liveConfig(t)
	t.Setenv("COPILOT_GITHUB_TOKEN", "gho_PRIVATE")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "test")
	t.Setenv("VENICE_API_KEY", "PRIVATE-venice")
	liveFile(t, filepath.Join(c.ConfigDir, "runninghub_api_key"), "PRIVATE-rh")
	liveFile(t, filepath.Join(c.ConfigDir, "deepseek_api_key"), "PRIVATE-ds")
	liveFile(t, filepath.Join(c.ConfigDir, "llm.env"), "DEEPSEEK_API_KEY=PRIVATE-llm")
	liveFile(t, filepath.Join(c.Home, ".gemini", "oauth_creds.json"), `{"access_token":"PRIVATE-google"}`)
	liveFile(t, filepath.Join(c.ConfigDir, "api-credit-profiles.json"), `{
		"openai":{"profile":"bound","organization_id":"org","reuse_platform_session":true},
		"google":{"profile":"preferred","organization_id":"google"},
		"claude":{"profile":"bound","organization_id":"org"}
	}`)
	sessionFile := filepath.Join(c.ConfigDir, "browser-sessions.json")
	const sessions = `{
		"claude.ai":[{"cookie":"sessionKey=PRIVATE-claude; lastActiveOrg=org"}],
		"chatgpt.com":[{"token":"PRIVATE-codex"}],
		"platform.openai.com":[{"profile":"other","token":"PRIVATE-wrong","organization_id":"org"},{"profile":"bound","token":"PRIVATE-platform","organization_id":"org"}],
		"dash.cloudflare.com":[{"cookie":"vses2=PRIVATE-cf"}],
		"www.runninghub.ai":[{"token":"PRIVATE-site"}],
		"grok.com":[{"cookie":"sso=PRIVATE-grok"}],
		"gemini.google.com":[{"cookie":"SID=PRIVATE-gemini"}],
		"flow.google.com":[{"profile":"other","cookie":"SID=PRIVATE-wrong"},{"profile":"preferred","cookie":"SID=PRIVATE-flow"}]
	}`
	liveFile(t, sessionFile, sessions)
	transport := liveTransport(func(r *http.Request) string {
		host := r.URL.Host
		cookie := r.Header.Get("Cookie")
		auth := r.Header.Get("Authorization")
		expect := func(ok bool) {
			if !ok {
				t.Errorf("incorrect credentials for %s", host)
			}
		}
		switch host {
		case "api.github.com":
			expect(auth == "token gho_PRIVATE")
			return `{"copilot_plan":"free"}`
		case "api.venice.ai":
			expect(auth == "Bearer PRIVATE-venice")
			return `{"balances":{"usd":7}}`
		case "api.deepseek.com":
			expect(auth == "Bearer PRIVATE-ds" || auth == "Bearer PRIVATE-llm")
			return `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"12.50"}]}`
		case "www.runninghub.ai":
			if strings.HasSuffix(r.URL.Path, "/pointRecords") {
				expect(auth == "Bearer PRIVATE-site")
				return `{"code":0,"data":{"records":[]}}`
			}
			body, _ := io.ReadAll(r.Body)
			expect(string(body) == `{"apikey":"PRIVATE-rh"}`)
			return `{"code":0,"data":{"remainPoint":12}}`
		case "cloudcode-pa.googleapis.com":
			expect(auth == "Bearer PRIVATE-google")
			return `{"buckets":[{"modelId":"gemini-2.5-pro","remainingFraction":0.7}]}`
		case "chatgpt.com":
			expect(auth == "Bearer PRIVATE-codex" && cookie == "")
			return `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":18000}}}`
		case "api.openai.com":
			if strings.HasSuffix(r.URL.Path, "/login") {
				expect(auth == "Bearer PRIVATE-platform")
				return `{"user":{"orgs":{"data":[{"id":"org"}]},"session":{"sensitive_id":"sess-PRIVATE"}}}`
			}
			expect(auth == "Bearer sess-PRIVATE")
			return `{"total_available":30,"total_paid_available":10,"grants":{"data":[]}}`
		case "claude.ai":
			expect(cookie == "sessionKey=PRIVATE-claude; lastActiveOrg=org")
			if strings.HasSuffix(r.URL.Path, "/usage") {
				return `{"five_hour":{"utilization":25}}`
			}
			return `{"capabilities":["claude_pro"]}`
		case "dash.cloudflare.com":
			expect(cookie == "vses2=PRIVATE-cf")
			return `{"success":true,"result":{"balance":1234}}`
		case "grok.com":
			expect(cookie == "sso=PRIVATE-grok")
			// One gRPC data frame with a 25% used weekly pool and reset.
			return "\x00\x00\x00\x00\x11\x0a\x0f\x58\x01\x0d\x00\x00\xc8\x41\x2a\x06\x08\x80\xa8\xd6\xb9\x07"
		case "gemini.google.com", "flow.google.com":
			expect(cookie == "SID=PRIVATE-"+strings.Split(host, ".")[0])
			if r.Method == "GET" {
				return `{"cfb2h":"build","FdrFJe":"id","SNlM0e":"PRIVATE"}`
			}
			if host == "flow.google.com" {
				return `[["wrb.fr","nzlxg","[200,2,3,1,null,200,[2000000000]]"]]`
			}
			return `[["wrb.fr","jSf9Qc","[2,[[600,0.25,1,[[1792448010,0]]]]]"]]`
		}
		t.Error("unexpected request", host)
		return "{}"
	})
	e := New(c, newLiveRegistry(c, &http.Client{Transport: transport}))
	defer e.Close()
	q := e.Quota(t.Context(), false, true)
	for _, name := range strings.Fields("deepseek venice runninghub copilot codex google claude grok gemini google_flow cloudflare llm_api") {
		if q.Providers[name]["available"] != true {
			t.Error(name, "unavailable", q.Providers[name]["error"])
		}
	}
	if q.Providers["claude"]["plan"] != "Pro" || q.Providers["codex"]["source"] != "web" || q.Providers["google_flow"]["browser_profile"] != "preferred" || q.Providers["cloudflare"]["total_usd"] != 12.34 {
		t.Error("incorrect provider mapping")
	}
	for name, want := range map[string]any{"openai": nil, "claude": "auth_unavailable", "google": "platform_session_permission_required"} {
		if got := q.APICredits.Providers[name]["error_code"]; got != want {
			t.Error(name, "credit error", got)
		}
	}
	if raw, err := json.Marshal(q); err != nil || strings.Contains(string(raw), "PRIVATE") {
		t.Error("invalid JSON or credential leak")
	}
	if got, err := os.ReadFile(sessionFile); err != nil || string(got) != sessions {
		t.Error("modified session file")
	}
	if _, err := os.Stat(e.cfg.CodexPath); !os.IsNotExist(err) {
		t.Error("shadow wrote a disk cache")
	}
	if _, err := os.Stat(filepath.Join(c.ConfigDir, "runninghub_points_cache.json")); !os.IsNotExist(err) {
		t.Error("live registry updated the shared points cache")
	}
}

func TestLiveExportScopeAndReload(t *testing.T) {
	c := liveConfig(t)
	files := browserFiles{home: c.Home, dir: c.ConfigDir}
	path := filepath.Join(c.Home, "exports", "session.txt")
	liveFile(t, filepath.Join(c.ConfigDir, "cookie-export.json"), `{
		"domains":["claude.ai"],"profiles":["Default"],"output_dirs":["~/exports"],
		"domain_rules":{"claude.ai":{"required_any":[["sessionKey"],["lastActiveOrg"]]}},
		"schedule":{"jobs":[
			{"domain":"claude.ai","profile":"Profile 1","out":"~/exports/session.txt"},
			{"domain":"claude.ai","profile":"Default","out":"~/other/session.txt"},
			{"domain":"claude.ai","profile":"Default","out":"~/exports/session.txt"}
		]}
	}`)
	data := "# Netscape HTTP Cookie File\n" +
		"#HttpOnly_.claude.ai\tTRUE\t/\tTRUE\t0\tsessionKey\tPRIVATE\n" +
		"claude.ai\tFALSE\t/\tTRUE\t0\tlastActiveOrg\torg\n" +
		"else.claude.ai\tFALSE\t/\tTRUE\t0\twrong\tother\n" +
		"claude.ai\tFALSE\t/other\tTRUE\t0\twrong\tpath\n" +
		"claude.ai\tFALSE\t/\tTRUE\t10\twrong\texpired\n"
	liveFile(t, path, data)
	liveFile(t, filepath.Join(c.Home, "other", "session.txt"), data)
	if got := files.sessions("claude.ai"); len(got) != 1 || got[0].Profile != "Chrome/Default" || got[0].Cookie != "sessionKey=PRIVATE; lastActiveOrg=org" {
		t.Fatal("export policy or scope")
	}
	if len(files.sessions("platform.claude.com")) != 0 {
		t.Fatal("subscription credentials reached billing")
	}
	liveFile(t, path, strings.Replace(data, "\tsessionKey\t", "\ttracking\t", 1))
	if len(files.sessions("claude.ai")) != 0 {
		t.Fatal("missing auth or stale session")
	}
}

func TestLiveSessionPrecedence(t *testing.T) {
	c := liveConfig(t)
	files := browserFiles{home: c.Home, dir: c.ConfigDir}
	cache := filepath.Join(c.Home, ".cache", "ai-limit", "browser-sessions.json")
	configFile := filepath.Join(c.ConfigDir, "browser-sessions.json")
	liveFile(t, cache, `{"grok.com":[{"profile":"Default","cookie":"sso=PRIVATE"}]}`)
	if len(files.sessions("grok.com")) != 1 {
		t.Fatal("missing cache session")
	}
	for _, data := range []string{"{", `{"grok.com":[]}`, `{"grok.com":[{"cookie":"sso=bad","expires_at":"2023-01-01T00:00:00Z"}]}`} {
		liveFile(t, configFile, data)
		if len(files.sessions("grok.com")) != 0 {
			t.Fatal("invalid or expired session restored from cache")
		}
	}
	liveFile(t, filepath.Join(c.ConfigDir, "grok-chrome-profile"), "Profile 9")
	liveFile(t, configFile, `{"grok.com":[{"profile":"Default","cookie":"sso=PRIVATE"}]}`)
	e := New(c, newLiveRegistry(c, &http.Client{Transport: liveTransport(func(*http.Request) string {
		t.Error("wrong profile used")
		return ""
	})}))
	defer e.Close()
	if p := e.Provider(t.Context(), "grok", false); p["error_code"] != "grok_profile_unavailable" || p["error_class"] != "permission_denied" {
		t.Fatal("missing pinned profile")
	}
}

func TestLiveCodexSnapshot(t *testing.T) {
	c := liveConfig(t)
	liveFile(t, filepath.Join(c.Home, ".codex", "sessions", "1.jsonl"), `{"type":"event_msg","timestamp":"2026-09-10T00:00:00Z","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":12}}}}`)
	e := New(c, NewLiveRegistry(c))
	defer e.Close()
	p := e.Provider(t.Context(), "codex", false)
	if p["5h_left"] != 88.0 || p["source"] != "snapshot" || p["observed_at"] != "2026-09-10T00:00:00Z" || !strings.HasSuffix(model.Text(p["fallback_reason"]), "monitor_disabled") {
		t.Fatal("lost local observation or unsafe fallback")
	}
}

func TestLiveCodexAggregateFallsBackBeforeDeadline(t *testing.T) {
	c := liveConfig(t)
	c.Deadline, c.ProviderTimeout = 800*time.Millisecond, 4*time.Second
	c.ReadOnly = false // Exercise the shared quota cache on a second engine.
	liveFile(t, filepath.Join(c.ConfigDir, "browser-sessions.json"), `{"chatgpt.com":[{"token":"fixture"}]}`)
	var webCalls atomic.Int32
	r := newLiveRegistry(c, &http.Client{Transport: quotaTransport(func(req *http.Request) (*http.Response, error) {
		webCalls.Add(1)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})})
	e := New(c, r)
	t.Cleanup(e.Close)
	first := e.Quota(t.Context(), false, true).Providers["codex"]
	if first["error_code"] != "timeout" || first["source"] != "snapshot" {
		t.Fatalf("web timeout without a local reading: %v", first)
	}

	base := filepath.Join(c.Home, ".codex", "sessions", "2026", "12", "20")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	observed := time.Now().Add(-time.Second).Truncate(time.Second)
	old := observed.Add(-time.Hour)
	for i := range 1000 {
		path := filepath.Join(base, fmt.Sprintf("a-%04d.jsonl", i))
		if err := os.WriteFile(path, []byte(`{"type":"session_meta"}`+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Create(filepath.Join(base, "z-active.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Place the quota event after a GiB of sparse history so reading from
	// the start would consume the request budget even on a cold cache.
	if _, err := f.Seek(1<<30, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(f, "\n"+`{"type":"event_msg","timestamp":%q,"payload":{"type":"token_count","rate_limits":{"secondary":{"used_percent":80}}}}`+"\n"+`{"type":`, model.ISO(observed)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	p := e.Quota(t.Context(), false, true).Providers["codex"]
	if p["available"] != true || p["7d_left"] != 20.0 || p["source"] != "snapshot" || p["observed_at"] != model.ISO(observed) || p["fallback_reason"] != "timeout" {
		t.Fatalf("aggregate lost the local Codex quota: %v", p)
	}

	other := New(c, r)
	t.Cleanup(other.Close)
	p = other.Quota(t.Context(), false, true).Providers["codex"]
	if p["available"] != true || p["7d_left"] != 20.0 || obj(p["cache"])["status"] != "disk-hit" || webCalls.Load() != 2 {
		t.Fatalf("aggregate did not reuse the cached Codex quota: %v (web calls %d)", p, webCalls.Load())
	}
}

func TestLiveGeminiAggregateBridgesMissingCookies(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unreadable bool
		stale      bool
	}{
		{name: "missing"},
		{name: "unreadable", unreadable: true},
		{name: "stale snapshot", stale: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := liveConfig(t)
			c.WidgetPath = filepath.Join(c.Home, ".ai-limit-menubar-cache.json")
			if tc.unreadable {
				// A directory can't be read as a browser session file. This
				// fixture also works when tests run as root.
				if err := os.MkdirAll(filepath.Join(c.ConfigDir, "browser-sessions.json"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			observed := time.Now().Add(-5 * time.Second)
			if tc.stale {
				observed = observed.Add(-c.BridgeTTL)
			}
			d := row{"gemini": row{"available": true, "subscription_status": "active", "left": 63, "observed_at": model.ISO(observed)}}
			if err := store.WriteJSON(c.WidgetPath, d); err != nil {
				t.Fatal(err)
			}
			r := newLiveRegistry(c, &http.Client{Transport: liveTransport(func(*http.Request) string {
				t.Error("unexpected web request without Gemini cookies")
				return "{}"
			})})
			e := New(c, r)
			t.Cleanup(e.Close)
			q := e.Quota(t.Context(), false, true)
			p := q.Providers["gemini"]
			if tc.stale {
				if p["available"] != false || p["error_code"] != "gemini_session_missing" {
					t.Fatalf("stale snapshot hid the missing session: %v", p)
				}
				return
			}
			if !slices.Contains(q.WidgetBridge.FreshProviders, "gemini") || p["available"] != true || obj(p["summary"])["remaining_percent"] != 63.0 || obj(p["cache"])["status"] != "widget-hit" || p["observed_at"] != model.ISO(observed) {
				t.Fatalf("fresh Gemini snapshot was not served: %v", p)
			}
		})
	}
}

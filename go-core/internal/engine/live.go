package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/credits"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// NewLiveRegistry keeps one pair of clients (and their retry caches) per
// engine. Browser credentials are read again on each uncached probe.
// codexBridgeBudget bounds the menu bar producer's Codex web chain.
const codexBridgeBudget = 10 * time.Second

func NewLiveRegistry(c Config) Registry {
	return newLiveRegistry(c, nil)
}

// The key resolver uses home-relative names. Honor ConfigDir/XDG_CONFIG_HOME
// in place of the default .config/ai-limit, never as a second account.
type keyFiles struct {
	home, config fs.FS
}

func (f keyFiles) Open(name string) (fs.File, error) {
	if key, ok := strings.CutPrefix(name, ".config/ai-limit/"); ok {
		return f.config.Open(key)
	}
	return f.home.Open(name)
}

func newLiveRegistry(c Config, client *http.Client) Registry {
	return liveRegistry(c, client, nil)
}

func liveRegistry(c Config, client *http.Client, producer *MenuBridge) Registry {
	dir := c.ConfigDir
	if dir == "" {
		dir = store.ConfigDir(c.Home)
	}
	pages := &store.Pages{Dir: dir}
	browser := browserFiles{home: c.Home, dir: dir}
	if producer != nil {
		browser.native = producer.sessions
	}
	u := &providers.Client{HTTP: client, Timeout: c.ProviderTimeout}
	b := &credits.Client{HTTP: client, Timeout: c.CreditsTimeout}
	p := map[string]ProviderCollector{}
	home := os.DirFS(c.Home)
	keys := keyFiles{home, os.DirFS(dir)}
	env := map[string]string{}
	for _, k := range strings.Fields("COPILOT_GITHUB_TOKEN GH_TOKEN GITHUB_TOKEN RUNNINGHUB_API_KEY RUNNINGHUB_BASE_URL DEEPSEEK_API_KEY VENICE_API_KEY") {
		env[k] = os.Getenv(k)
	}
	for name, fetch := range map[string]func(context.Context, providers.Session) (row, error){
		"deepseek": u.DeepSeek, "venice": u.Venice, "runninghub": u.RunningHub,
	} {
		p[name] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
			s, err := providers.ResolveAPIKeySession(name, env, keys)
			if err != nil {
				if err.Error() == name+"_missing_api_key" {
					return nil, nil // optional in the aggregate
				}
				return nil, err
			}
			if name == "runninghub" {
				// Only the menu bar producer persists a successful site read;
				// ai-limitd still reads the cache when the site lookup times out.
				s.CacheDir = dir
				s.CacheReadOnly = producer == nil
				host := strings.TrimPrefix(s.BaseURL, "https://")
				seen := map[string]struct{}{}
				for _, site := range browser.sessions(host) {
					token := strings.TrimSpace(site.SiteToken)
					if token == "" {
						continue
					}
					if _, ok := seen[token]; ok {
						continue
					}
					seen[token] = struct{}{}
					s.SiteTokens = append(s.SiteTokens, token)
				}
				if len(s.SiteTokens) > 0 {
					s.SiteToken = s.SiteTokens[0]
				}
			}
			return Bind(name, fetch, s).Collect(ctx, o)
		})
	}
	p["copilot"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		sources := env
		if client == nil && env["COPILOT_GITHUB_TOKEN"] == "" && env["GH_TOKEN"] == "" && env["GITHUB_TOKEN"] == "" {
			sources = copilotCLIAuth(ctx, env)
		}
		s, err := providers.ResolveCopilotSession(sources)
		if err != nil {
			if env["COPILOT_GITHUB_TOKEN"] == "" && env["GH_TOKEN"] == "" && env["GITHUB_TOKEN"] == "" {
				if d := menuQuota(o.widget, "copilot", "", time.Now()); d != nil {
					return d, nil
				}
			}
			return missing("copilot"), nil
		}
		return Bind("copilot", u.Copilot, s).Collect(ctx, o)
	})
	p["google"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		s, err := providers.ResolveGoogleSession(home, os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET"))
		if err != nil && producer == nil {
			if err.Error() == "google_credentials_unreadable" {
				return nil, err
			}
			return widgetSnapshot("google", o.widget.Data, "", time.Now()), nil
		}
		s.LogDir = filepath.Join(c.Home, ".gemini", "antigravity-cli", "log")
		// No CLIPath is supplied, so Antigravity can read but never
		// regenerate the CLI cache or start an interactive process.
		s.CacheDir = filepath.Join(c.Home, ".cache", "ai-limit")
		if producer != nil {
			s.CLIPath, _ = exec.LookPath("agy")
			s.Force = producer.input.Force
		}
		if err != nil {
			p, err := Bind("google", u.Antigravity, s).Collect(ctx, o)
			if err != nil {
				return nil, nil // optional without an OAuth or Antigravity observation
			}
			return p, nil
		}
		return Bind("google", u.Google, s).Collect(ctx, o)
	})
	p["llm_api"] = Adapt("llm_api", func(ctx context.Context, _ Options) (row, error) {
		env := credits.LLMEnvironment(filepath.Join(dir, "llm.env"))
		if !credits.HasLLMConfig(env) {
			return nil, nil
		}
		return b.LLMBalances(ctx, env, credits.CacheTTL), nil
	})
	codexWeb := func(ctx context.Context, sessions []providers.Session, policy providers.CodexFallback) (row, string, error) {
		// Leave time for the local snapshot within both the provider and
		// aggregate deadlines, even when a request uses shorter budgets.
		// The background producer is not bound by the aggregate deadline, so
		// it gets room for the full three-request chain.
		budget := 2 * time.Second
		if producer != nil {
			budget = codexBridgeBudget
		} else if c.Deadline > 0 {
			budget = min(budget, c.Deadline/2)
		}
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(deadline)/2)
		}
		web, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		d, source, err := u.CurrentCodex(web, sessions, policy)
		if source == "" && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, "snapshot", &providers.Error{Code: "timeout"}
		}
		return d, source, err
	}
	p["codex"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		sessions, configured := browser.lookup("chatgpt.com")
		if producer == nil && !configured {
			if d := codexWidget(o.widget, time.Now(), u.CodexBatchInvalidated); d != nil {
				return d, nil
			}
		}
		// Only the menu bar producer writes the batch cache; ai-limitd reads it.
		sessions = slices.Clone(sessions)
		for i := range sessions {
			sessions[i].CacheDir = dir
			sessions[i].CacheReadOnly = producer == nil
		}
		// No app-server or window writes, even for an opt-in HTTP query.
		safe := providers.CodexFallback{}
		result, err := BindCodex(codexWeb, sessions, safe, safe).Collect(ctx, o)
		if err != nil || result["source"] != "snapshot" {
			return result, err
		}
		// Don't scan the history unless the web probe permits fallback.
		ts, d, err := store.LatestCodex(ctx, c.Home)
		if err != nil {
			return nil, err
		}
		reason := result["error"]
		if len(sessions) == 0 {
			skip := "monitor_disabled"
			if o.AllowAppServer {
				skip = "non_tty_skip"
			}
			reason = "web: " + localized("cannot read chatgpt.com cookies, please log in to chatgpt.com in your browser", "无法读取 chatgpt.com cookie，请先在浏览器登录 chatgpt.com") + " → app-server: " + skip
			delete(result, "error_code")
			result["error"] = reason
		}
		if d == nil {
			return result, nil
		}
		d["observed_at"], d["source"], d["fallback_reason"] = model.ISO(ts), "snapshot", reason
		return Normalize("codex", d, o, time.Now()), nil
	})
	p["claude"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		var rejected *providers.Error
		for _, s := range browser.sessions("claude.ai") {
			d, err := u.Claude(ctx, s)
			var pe *providers.Error
			if errors.As(err, &pe) && pe.Auth {
				rejected = pe
				continue
			}
			if err != nil {
				return nil, err
			}
			localTier := store.ClaudeOrganizationTier(c.Home, providers.ClaudeOrganizationID(s))
			planCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			plan, _ := u.ClaudePlan(planCtx, s, d, localTier)
			cancel()
			d["plan"] = model.First(plan, nil)
			return Normalize("claude", d, o, time.Now()), nil
		}
		if rejected != nil {
			return failure("claude", fmt.Sprintf("HTTP %d", rejected.Status)), nil
		}
		return missing("claude"), nil
	})
	p["cloudflare"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		sessions, configured := browser.lookup("dash.cloudflare.com")
		id := strings.TrimSpace(os.Getenv("CLOUDFLARE_ACCOUNT_ID"))
		if !configured {
			return menuQuota(o.widget, "cloudflare", id, time.Now()), nil
		}
		if len(sessions) == 0 {
			return nil, nil
		}
		for i := range sessions {
			if id != "" {
				sessions[i].AccountID = id
			}
		}
		return Bind("cloudflare", u.CloudflareProfiles, sessions).Collect(ctx, o)
	})
	p["grok"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		d, err := pages.GrokSnapshot()
		if err != nil {
			return failure("grok", "Saved Grok reading unavailable; sync the official usage page"), nil
		}
		if d != nil {
			return Normalize("grok", d, o, time.Now()), nil
		}
		profile, err := pages.GrokProfile()
		if err != nil {
			return failure("grok", localized("Bound Grok profile configuration is unreadable", "无法读取 Grok 浏览器配置")), nil
		}
		sessions, configured := browser.lookup("grok.com")
		if producer == nil && !configured && profile == "" {
			if p := widgetSnapshot("grok", o.widget.Data, "", time.Now()); p != nil {
				return p, nil
			}
		}
		for _, s := range sessions {
			if profile == "" || s.Profile == "Chrome/"+profile || s.Profile == profile {
				if producer == nil {
					return Bind("grok", u.Grok, s).Collect(ctx, o)
				}
				d, err := u.Grok(ctx, s)
				if err != nil {
					if p := publicFailure("grok", err, nil); p != nil {
						return p, nil
					}
					return nil, err
				}
				p := Normalize("grok", d, o, time.Now())
				for _, key := range []string{"prepaid_balance_cents", "on_demand_cap_cents", "on_demand_used_cents"} {
					p[key] = d[key]
				}
				p["profile"] = profile
				p["unbound"] = profile == ""
				return p, nil
			}
		}
		if profile != "" {
			d := failure("grok", localized("Bound Grok browser profile unavailable", "无法访问已绑定的 Grok 浏览器配置"))
			d["error_code"] = "grok_profile_unavailable"
			return d, nil
		}
		return missing("grok"), nil
	})
	p["gemini"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		s := browser.sessions("gemini.google.com")
		if len(s) == 0 {
			return missing("gemini"), nil
		}
		var fallback row
		var lastErr error
		for _, session := range s {
			if ctx.Err() != nil {
				break
			}
			p, err := Bind("gemini", u.Gemini, session).Collect(ctx, o)
			if producer == nil {
				return p, err
			}
			if err == nil && p != nil && p["available"] == true {
				return p, nil
			}
			if err != nil {
				lastErr = err
				continue
			}
			if p != nil && (fallback == nil || (fallback["error_code"] != nil && p["error_code"] == nil)) {
				fallback = p
			}
		}
		if fallback != nil {
			return fallback, nil
		}
		if lastErr != nil {
			return nil, lastErr
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return missing("gemini"), nil
	})
	p["google_flow"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		google, err := pages.Binding("google")
		sessions, configured := browser.lookup("flow.google.com")
		if producer != nil && google.Profile != "" && producer.denied(google.Profile) {
			hasBoundSession := slices.ContainsFunc(sessions, func(s providers.Session) bool { return s.Profile == google.Profile })
			if !hasBoundSession {
				p := failure("google_flow", "Bound Google Flow profile unavailable")
				p["error_code"] = "chrome_cookie_permission_denied"
				return p, nil
			}
		}
		if !configured && err == nil {
			return menuQuota(o.widget, "google_flow", google.Profile, time.Now()), nil
		}
		fetch := b.GoogleFlow
		if producer != nil && producer.input.Force {
			fetch = func(ctx context.Context, s []credits.Session, profile string, _ bool) (time.Time, row, error) {
				return b.GoogleFlow(ctx, s, profile, true)
			}
		}
		return BindFlow(fetch, sessions, google.Profile).Collect(ctx, o)
	})
	billing := widgetCreditsFunc(func(ctx context.Context, w store.Widget) (model.Records, error) {
		sessions := map[string]credits.Session{}
		snapshots := model.Records{}
		denied := map[string]credits.Binding{}
		for name, host := range map[string]string{"openai": "platform.openai.com", "claude": "platform.claude.com", "google": "me.developers.google.com"} {
			binding, err := pages.Binding(name)
			if err != nil || binding.Profile == "" || binding.ID == "" || (name != "claude" && !binding.Allowed) {
				continue
			}
			inputs, configured := browser.lookup(host)
			if !configured {
				snapshots[name] = obj(obj(w.Data["api_credits_v1"])[name])
			}
			for _, s := range inputs {
				if s.Profile == binding.Profile {
					sessions[name] = s
					break
				}
			}
			if producer != nil && name == "openai" && !configured {
				if s, ok := readPlatformSession(ctx, c.Home, binding.Profile); ok {
					sessions[name] = s
				}
			}
			if producer != nil && !configured && producer.denied(binding.Profile) {
				denied[name] = credits.Binding{Provider: name, Profile: binding.Profile, Label: binding.Account,
					OrgID: binding.ID, OrgName: binding.Name, ReusePlatformSession: binding.Allowed}
			}
		}
		records := b.APIBalancesWithSnapshots(ctx, dir, sessions, producer != nil && producer.input.Force, snapshots)
		if len(denied) > 0 {
			now := time.Now()
			prior := store.ReadWidget(producer.path, now, 300*time.Second)
			for name, binding := range denied {
				if _, ok := sessions[name]; ok || model.Truth(records[name]["page_snapshot"]) {
					continue
				}
				local := credits.LocalAccessError(binding, "chrome_cookie_permission_denied", now)
				if old := credits.BridgeFallback(local, obj(obj(prior.Data["api_credits_v1"])[name]), now); old != nil {
					records[name] = old
				} else {
					records[name] = local
				}
			}
		}
		return records, nil
	})
	return Registry{Providers: p, Credits: billing, CodexBatchInvalidated: u.CodexBatchInvalidated, CodexLocalBatchInvalidated: u.CodexLocalBatchInvalidated}
}

func copilotCLIAuth(ctx context.Context, env map[string]string) map[string]string {
	out := make(map[string]string, len(env)+2)
	for k, v := range env {
		out[k] = v
	}
	run := func(name string, args ...string) string {
		bin, err := exec.LookPath(name)
		if err != nil {
			return ""
		}
		sub, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		b, err := exec.CommandContext(sub, bin, args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	if v := run("security", "find-generic-password", "-s", "copilot-cli", "-w"); v != "" {
		out["copilot-cli keychain"] = v
	}
	if v := run("gh", "auth", "token"); v != "" {
		out["gh auth token"] = v
	}
	return out
}

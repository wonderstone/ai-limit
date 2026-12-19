package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/credits"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// NewLiveRegistry keeps one pair of clients (and their retry caches) per
// engine. Browser credentials are read again on each uncached probe.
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
	dir := c.ConfigDir
	if dir == "" {
		dir = store.ConfigDir(c.Home)
	}
	pages := &store.Pages{Dir: dir}
	browser := browserFiles{home: c.Home, dir: dir}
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
				// Supplying both fields would persist a successful site read.
				host := strings.TrimPrefix(s.BaseURL, "https://")
				if site := browser.sessions(host); len(site) > 0 && site[0].SiteToken != "" {
					s.SiteToken = site[0].SiteToken
				} else {
					s.CacheDir = dir
				}
			}
			return Bind(name, fetch, s).Collect(ctx, o)
		})
	}
	p["copilot"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		s, err := providers.ResolveCopilotSession(env)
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
		if err != nil {
			if err.Error() == "google_credentials_unreadable" {
				return nil, err
			}
			return nil, nil
		}
		s.LogDir = filepath.Join(c.Home, ".gemini", "antigravity-cli", "log")
		// No CLIPath is supplied, so Antigravity can read but never
		// regenerate the CLI cache or start an interactive process.
		s.CacheDir = filepath.Join(c.Home, ".cache", "ai-limit")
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
		budget := 2 * time.Second
		if c.Deadline > 0 {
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
		sessions := browser.sessions("chatgpt.com")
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
			planCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			plan, _ := u.ClaudePlan(planCtx, s)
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
		profile := pages.GrokProfile()
		for _, s := range browser.sessions("grok.com") {
			if profile == "" || s.Profile == "Chrome/"+profile || s.Profile == profile {
				return Bind("grok", u.Grok, s).Collect(ctx, o)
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
		return Bind("gemini", u.Gemini, s[0]).Collect(ctx, o)
	})
	p["google_flow"] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		google, err := pages.Binding("google")
		sessions, configured := browser.lookup("flow.google.com")
		if !configured && err == nil {
			return menuQuota(o.widget, "google_flow", google.Profile, time.Now()), nil
		}
		return BindFlow(b.GoogleFlow, sessions, google.Profile).Collect(ctx, o)
	})
	billing := widgetCreditsFunc(func(ctx context.Context, w store.Widget) (model.Records, error) {
		sessions := map[string]credits.Session{}
		snapshots := model.Records{}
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
		}
		return b.APIBalancesWithSnapshots(ctx, dir, sessions, false, snapshots), nil
	})
	return Registry{Providers: p, Credits: billing}
}

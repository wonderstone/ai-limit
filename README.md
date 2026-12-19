# ai-limit

English | [中文说明](README.zh-CN.md)

A lightweight tool to monitor real-time **Claude Code**, **Codex**, and **Google Gemini / Antigravity** usage limits, quota consumption, and token statistics — so you can adjust your AI usage before hitting rate limits. Available as a macOS menu bar app or a CLI.

If you find it useful, a Star would be appreciated: [GitHub](https://github.com/zhuchenxi113/ai-limit) · [Gitee](https://gitee.com/zhuchenxi113/ai-limit)

## macOS Menu Bar App

Lives in the menu bar, shows live quota at a glance — no terminal needed. Because it displays text data directly in the menu bar, it takes up more space than a typical icon-only app; a menu bar manager like Bartender is recommended.

![Menu bar screenshot](docs/screenshot-menubar.png)

![Menu bar in context](docs/screenshot-menubar-2.png)

![Menu bar in context](docs/screenshot-menubar-3.png)

<table><tr>
  <td><img src="docs/screenshot-menubar-dropdown-v031-en.png" width="280" /></td>
  <td><img src="docs/screenshot-menubar-dropdown-v031.png" width="280" /></td>
</tr></table>

**One-line install**

```bash
curl -fsSL https://raw.githubusercontent.com/zhuchenxi113/ai-limit/main/install.sh | bash
```

First launch: right-click the app → Open → Open Anyway (bypasses Gatekeeper; the app is not notarized)

**Features**

- Chinese / English UI toggle
- 5-hour / 7-day quota window toggle
- Claude, Codex, Google, GitHub Copilot, and Grok shown simultaneously, each independently configurable
- Manual refresh
- Click to expand details (plan, usage, reset time)

**Build from source**

```bash
cd menubar
/opt/homebrew/bin/python3.13 setup.py py2app
bash make-dmg.sh
```

> Homebrew Python is required. Anaconda Python causes dylib path conflicts that prevent the packaged app from launching.

---

## CLI

Output language is detected automatically from your system locale.

### Preview

![CLI screenshot (English)](docs/screenshot-cli-en.png)

![CLI screenshot (Chinese)](docs/screenshot-cli.png)

### Build and install

From the repository root on macOS, with Go 1.25 or later:

```bash
mkdir -p "$HOME/.local/bin"
(
  cd go-core
  go build -o "$HOME/.local/bin/ai-limit" ./cmd/ai-limit
  go build -o "$HOME/.local/bin/ai-limitd" ./cmd/ai-limitd
)
```

Add `~/.local/bin` to your `PATH` and remove any old `ai-limit` shell alias. See [quota input setup](go-core/internal/engine/README.md) for provider-specific local inputs and menu bar snapshots.

### Usage

```bash
ai-limit              # Last 7 days (default)
ai-limit --days 1     # Today only
ai-limit --all        # Full history
ai-limit --detail     # Show per-model token breakdown
```

Output language is auto-detected from the system locale (Chinese on zh systems, English elsewhere). Override with `AI_LIMIT_LANG`:

```bash
AI_LIMIT_LANG=en ai-limit   # force English
AI_LIMIT_LANG=zh ai-limit   # force Chinese
```

---

### Local JSON API

`~/.local/bin/ai-limitd` serves read-only quota JSON at `http://127.0.0.1:17655/health`, `/v1/quota`, and `/v1/quota/<provider>` (for example, `/v1/quota/google-flow`). The daemon also checks quota periodically and can send macOS notifications. Codex app-server fallback is opt-in per request (`?allow_app_server=1`).

Install the user LaunchAgent `com.zhuchenxi.ai-limit-api` after building the binaries. Logs are in `~/Library/Logs/ai-limit/`.

```bash
./install-api-agent.sh            # install or reinstall
./install-api-agent.sh uninstall  # remove the agent
```

## Data Sources

For the maintenance-level explanation of how ai-limit obtains quota data without background browser automation, see [docs/data-source-architecture.md](docs/data-source-architecture.md).

The compact API-credit display separates promotional and purchased balances, keeps subscription usage separate, and requires explicit local account bindings. See [API credit setup and privacy](docs/API_CREDITS.md). Copilot entitlement SKUs take priority over legacy plan labels; free allowances are labeled **Copilot Free**.

### Claude Code

| Data | Source |
|------|--------|
| Token usage details | `~/.claude/projects/**/*.jsonl` |
| Live quota | Browser cookie → `claude.ai/api/organizations/{orgId}/usage` |
| API credit (platform.claude.com/settings/billing) | Browser cookie for `platform.claude.com` → `/api/organizations` (prepaid API org) → `/api/organizations/{orgId}/prepaid/credits` |

Quota reading requires an active browser session on claude.ai. Falls back gracefully with an error message and a direct link if the cookie is missing or expired.

The API credit row appears only when you are signed in to platform.claude.com and have an API organization — for example the monthly API credit included with Max plans. It is optional: if the console is unreachable, the chat quota still shows.

### Codex

Data sources are tried in priority order:

| Priority | Data | Source | Triggers 5h window? |
|------|------|--------|------|
| 1 | Live quota | Browser cookie → `chatgpt.com/backend-api/codex/usage` | ❌ No |
| 2 | Live quota | `codex app-server` WebSocket → `account/rateLimits/read` | ⚠️ **Yes** |
| 3 | Local fallback | `~/.codex/sessions/**/*.jsonl` | ❌ No |

The browser path (1) reuses the same analytics endpoint that powers the chatgpt.com dashboard. It returns **merged Cloud + CLI usage**, is read-only, and does not trigger a new window. This is the recommended default.

> **⚠️ Side-effect warning (Codex protocol limitation):** When path 1 fails (not signed in to chatgpt.com / cookies expired / network issue), ai-limit falls back to `codex app-server`. That path sends an `initialize` call, which OpenAI counts as a session start — if the current 5-hour window has already expired, **this triggers a new 5-hour rolling window**. This is an inherent consequence of how the Codex CLI exposes its data; no workaround exists at the tool level.

### Google Gemini / Antigravity

| Data | Source |
|------|--------|
| Gemini App live quota | Chrome Google cookies → `gemini.google.com` batchexecute usage RPC |
| Google Code Assist / Gemini CLI quota | `~/.gemini/oauth_creds.json` OAuth token → `cloudcode-pa.googleapis.com/v1internal:retrieveUserQuota` |
| Antigravity live quota | Running Antigravity local sidecar → `RetrieveUserQuotaSummary` |
| Antigravity fallback | `agy /usage` and `~/.gemini/antigravity-cli/log` |

ai-limit reuses local sign-in state already present on your Mac. Gemini App follows the same browser-session request pattern as Claude and ChatGPT. Antigravity is different: it prefers the running local app sidecar and falls back to CLI/log data when that sidecar is unavailable.

### GitHub Copilot

| Data | Source |
|------|--------|
| Monthly AI credits (or legacy premium requests) | GitHub token → `api.github.com/copilot_internal/user` → `quota_snapshots.premium_interactions` |

The token is resolved in the same order Copilot CLI uses: `COPILOT_GITHUB_TOKEN` / `GH_TOKEN` / `GITHUB_TOKEN`, then the `copilot-cli` Keychain entry written by `copilot login`, then `gh auth token`. This is the same internal endpoint the Copilot CLI footer reads; it is not part of the public REST API and may change. Copilot is currently a menu bar app card only.

### Grok

| Data | Source |
|------|--------|
| SuperGrok weekly usage pool, reset time, Extra Usage Credits, per-product share | grok.com browser cookies (any Chrome profile) → `grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig` (gRPC-web, protobuf) |

This is the request grok.com's own Settings → Usage page makes. Since June 2026 paid plans (SuperGrok, X Premium+) share one compute-based weekly pool across Chat, Imagine, Build, Voice, and API; the reset time is account-specific. It is an internal endpoint and may change. Grok is currently a menu bar app card only.

## Notes

- **macOS only**: browser cookie reading relies on the system Keychain to decrypt Chrome cookies
- **Unofficial API**: Claude quota is fetched from an internal claude.ai endpoint, not an official API — it may break with future updates
- **No background browser automation**: usage collection must not copy browser profiles, launch Chrome, or scrape rendered pages in the background
- `<synthetic>` model entries are error placeholders written by Claude Code on API failures; they are excluded from all statistics
- Per-model output share is only available for Claude Code; Codex does not expose per-model breakdown

## Maintenance

This is a personal tool maintained on a best-effort basis. Issues and PRs are welcome but not guaranteed to be addressed promptly. No long-term support is promised.

## Other projects by the author

- [CalcPro — Calculator](https://apps.apple.com/us/app/calcpro-calculator-waitsugar/id6759244291): Available on the App Store. If the link doesn't open on your device, search for "WaitSugar CalcPro" in the App Store.
- [观点会审 (Decide)](https://decide.waitsugar.com/): A web-based decision-making tool.

## License

Project code: [Apache License 2.0](LICENSE)

Third-party dependency: `browser-cookie3` is licensed under LGPL.

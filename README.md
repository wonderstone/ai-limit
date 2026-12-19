# ai-limit

English | [中文说明](README.zh-CN.md)

A lightweight tool to monitor real-time **Claude Code**, **Codex**, and **Google Gemini / Antigravity** usage limits, quota consumption, and token statistics — so you can adjust your AI usage before hitting rate limits. Available as a macOS menu bar app or a CLI.

If you find it useful, a Star would be appreciated: [GitHub](https://github.com/zhuchenxi113/ai-limit) · [Gitee](https://gitee.com/zhuchenxi113/ai-limit)

## macOS Menu Bar App

ai-limit uses Swift 6.2 and AppKit for its Apple silicon menu bar app. The
pure-Go 1.25 backend provides the CLI, quota API, provider collectors and
background notifications. The project build and runtime require zero Python.

The menu bar shows the selected 5-hour or weekly quota. Open it for provider
details, balances, reset times and refresh status. Settings include English
and Chinese, provider visibility and launch at login. The dashboard can
also run in a separate window.

**Install the current release**

```bash
curl -fsSL https://raw.githubusercontent.com/zhuchenxi113/ai-limit/main/install.sh | bash
```

A native release includes the Go daemon and CLI. For a DMG installed by
dragging the app into Applications, use the app's **Install Go Backend…**
action if the daemon is missing.

**Build from source on Apple silicon with Swift 6.2 and Go 1.25**

```bash
./menubar/build_app.sh
./menubar/make-dmg.sh
```

The app is built at `menubar/dist/ai-limit.app` for macOS 13 or newer. Team
signing defaults to `N86HJH9M97`. Set `AI_LIMIT_TEAM_ID` and optionally
`AI_LIMIT_SIGN_IDENTITY` to select an identity. Pass `--allow-adhoc` to
the build and DMG scripts for a development build when the Team identity is
unavailable. Browser collection uses the installed App's Full Disk Access
and Chrome Safe Storage authorization associated with its Team signature.

The app refreshes the read-only Go API every 60 seconds. The installed app
also produces private, redacted browser observations in
`~/.ai-limit-menubar-cache.json`, including Claude, Gemini, Flow, Grok and the
Claude, Google and OpenAI API-credit records. Per-source timestamps preserve
the age of each reading. See [API credit setup](docs/API_CREDITS.md) and
[allowlisted cookie export](docs/COOKIE_EXPORT.md).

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

The native monitor uses browser observations and local CLI history. Starting a Codex app-server separately can start a new rolling window.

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

The token is resolved in the same order Copilot CLI uses: `COPILOT_GITHUB_TOKEN` / `GH_TOKEN` / `GITHUB_TOKEN`, then the `copilot-cli` Keychain entry written by `copilot login`, then `gh auth token`. This is the same internal endpoint the Copilot CLI footer reads; it is not part of the public REST API and may change.

### Grok

| Data | Source |
|------|--------|
| SuperGrok weekly usage pool, reset time, Extra Usage Credits, per-product share | grok.com browser cookies (any Chrome profile) → `grok.com/grok_api_v2.GrokBuildBilling/GetGrokCreditsConfig` (gRPC-web, protobuf) |

This is the request grok.com's own Settings → Usage page makes. Since June 2026 paid plans (SuperGrok, X Premium+) share one compute-based weekly pool across Chat, Imagine, Build, Voice, and API; the reset time is account-specific. It is an internal endpoint and may change.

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

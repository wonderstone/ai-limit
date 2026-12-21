# Slice B integration

Keep one configured `providers.Client` and one `credits.Client` per engine. Both accept an HTTP client, a timeout and a clock. Use a parent context for the entire refresh. Leave `Client.BaseURL` empty outside loopback tests. Use an account-specific private directory when enabling a disk cache.

## Quotas

Call `Client.Collect(ctx, name, session)` for a JSON-compatible payload. Read `*providers.Error` with `errors.As` for the sanitized code, HTTP status and authentication flag. Record observation time in the adapter when the call completes. Preserve any original observation time and staleness fields from cached data.

| Name | Session inputs and behavior |
| --- | --- |
| claude | A claude.ai session with active organization. Use ClaudePlan for the separate billing page. |
| codex, openai | ChatGPT session or an authorized token. Use CurrentCodex with a zero CodexFallback for monitoring. A nonempty CLIPath opts into app-server fallback, subject to the cached window or explicit approval. |
| google, antigravity | Local sidecar origin and CSRF, optional CLIPath, LogDir and CacheDir. The injected transport must trust the sidecar certificate. Google can fall back to Cloud Code using a Gemini CLI OAuth session. ResolveGoogleSession accepts a caller-authorized filesystem. The caller owns refresh persistence. |
| gemini | Gemini App session, optional CacheDir and Force. |
| deepseek, venice, runninghub | API key in Token. ResolveAPIKeySession handles precedence. RunningHub expiry uses a separate SiteToken and optional CacheDir. |
| copilot | GitHub token. ResolveCopilotSession uses explicitly supplied credential sources. |
| grok, cursor | Grok session or a validated, profile-bound Grok observation. Cursor shares the Grok pool in this checkout. Set Source to grok for a live shared-pool read. Never pass Cursor credentials. |
| cloudflare | Dashboard session and optional account ID. |

Use `Client.Profiles` for ordered Claude, Codex or Cloudflare sessions. Each candidate must already be scoped to its origin. Supply credentials through the application’s authorized session owner. Session formatting and JSON serialization redact secrets.

## Billing

- `credits.Client.APIBalancesWithSnapshots` reads account bindings and accepts sessions keyed by openai, claude and google. The OpenAI Platform session must include the active organization. Claude uses a separate platform.claude.com session. Use `Fetch` for a single binding.
- For local access denial, use `credits.LocalAccessError` and `credits.BridgeFallback`. Filter the producer with `credits.BridgeEntry`. A successful reading ages from observed_at for 600 seconds. An allowlisted authentication error ages from checked_at for 1,080 seconds. The maximum retry delay is 900 seconds.
- `credits.Client.GoogleFlow` accepts ordered sessions and a preferred profile. Use scoped Cookies for passive SSO. A raw Cookie header stays on Flow. The result includes redacted profile diagnostics.
- `credits.Client.LLMBalances` accepts an environment map and cache lifetime. Use `credits.LLMEnvironment` with explicitly chosen env files and `credits.CacheTTL` for the five-minute default. OpenAI costs have a separate metric type.

## Storage

`crypto.ReadSnapshot` resolves CURRENT, manifest edits and live data files for specific user keys. Lower-level readers expose damage separately. `crypto.CookiePolicy.Select` checks supplied cookies against profile, domain, expiry and authentication rules. Browser key lookup, encrypted cookie extraction and automatic browser session discovery are outside this implementation.

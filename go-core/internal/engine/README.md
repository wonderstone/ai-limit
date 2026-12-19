# Live quota collection

Both commands use `engine.NewLiveRegistry(cfg)` by default. Use `--local-only`
for local observations without outbound probes. Restart the process when
switching accounts to clear in-memory readings. Each engine owns one pair
of clients and should be closed at shutdown.

The collector boundary uses `model.Object = map[string]any` and
`model.Records = map[string]model.Object`. A provider returns its public
payload before the status annotations. Returning `nil, nil` omits an optional
provider from the aggregate. For a direct route, `Options.Required` requests
a missing-session or missing-key response. Credits return records keyed by
provider. The engine adds the outer contract, applies the widget bridge,
and attaches the legacy Claude view. Do not put credentials in returned data.
Only sanitized public errors belong in payloads. Arbitrary Go errors are
redacted. Honor the context in all collectors.

## Inputs

The config directory is `Config.ConfigDir` or `$XDG_CONFIG_HOME/ai-limit`
(default `~/.config/ai-limit`). The engine reads API key files, supported
environment variables, `llm.env`, Gemini CLI OAuth files, profile bindings,
imported pages, and the existing menu bar bridge. Copilot accepts
`COPILOT_GITHUB_TOKEN`, `GH_TOKEN` or `GITHUB_TOKEN`. The daemon registry reads snapshots and explicit session inputs. The installed AppKit app owns browser permissions and supplies scoped sessions to its bundled Go collector.
Codex can fall back to a local rate-limit observation.

Browser inputs are rechecked on uncached probes. The engine never writes
session files. An authorized session owner can supply the optional Go input
`browser-sessions.json` in the config directory or `~/.cache/ai-limit`.
Keep this file private (0600). Entries are arrays keyed by exact host.
An explicit empty list disables that host. The following data is fictitious.

```json
{
  "claude.ai": [{"profile":"Chrome/Default","cookie":"sessionKey=example; lastActiveOrg=org"}],
  "chatgpt.com": [{"token":"example","account_id":"account"}],
  "platform.openai.com": [{"profile":"Chrome/Default","token":"example","organization_id":"org"}],
  "flow.google.com": [{"profile":"Chrome/Default","cookie":"SID=example","expires_at":"2030-01-01T00:00:00Z"}]
}
```

Other cookie hosts are `dash.cloudflare.com`, `grok.com`, `gemini.google.com`,
`platform.claude.com` and `me.developers.google.com`. ChatGPT also accepts
a cookie. A RunningHub site token is scoped to its configured RunningHub host.
Billing reads require a matching profile in `api-credit-profiles.json` and
respect its platform reuse settings. Subscription credentials stay separate.

For hosts without a JSON entry, the engine can read existing Netscape files
listed in `cookie-export.json` under `schedule.jobs`. The configured domain,
profile, output directory and required authentication cookie rules apply.
Only unexpired cookies valid for the target host and root path are used.
The signed App runs the exporter when its schedule is enabled. The daemon reads exported files.

When no session input is configured for a host, the live registry can read
quota records from the Swift menu bar app’s compatibility cache. An empty, expired
or malformed session entry or a matching export job blocks that fallback.
Copilot uses the cache only when all three token variables are empty.
Cloudflare honors a pinned account, and Flow checks the configured Google
profile. Billing snapshots require the exact account and organization and
the same reuse permissions as live probes. Authentication failures remain
visible. No browser credentials are recovered from these records.

Copilot and Cloudflare use the menu snapshot's explicit `cached_at` time
when a row lacks its own observation time. The snapshot must be healthy
and the reading at most 300 seconds old. A menu refresh can carry over
an older row, so this clock cannot prove when the provider last responded.
Flow retains its individual timestamp. The primary response omits `cache`;
an eligible permission-error fallback reports `widget-hit`.
Billing uses a 600-second limit for balances and 1080 seconds for auth
failures. These clocks and cache metadata may differ from direct probes.

## Shadow comparison

Start a reference ai-limit API on port 17655 and a candidate on port 17665.
Run these commands from `go-core` in separate terminals.

```sh
go run ./cmd/ai-limitd --shadow --host 127.0.0.1 --port 17665
```

```sh
go run ./cmd/ai-limit-parity --python-url http://127.0.0.1:17655 --go-url http://127.0.0.1:17665
```

Shadow mode serves live requests on demand. It skips the daemon refresh
loop, notifications, PID and state files, and Codex disk cache writes.
The comparator accepts the reference URL through the existing `--python-url` flag and checks 11 pairs of HTTP responses and writes one JSON
report. Exit codes are 0 for a match, 1 for mismatch or request failure,
and 2 for invalid arguments. Defaults are `--timeout 15s` per request and
`--tolerance 5s` for designated time fields, including RFC 3339
`observed_at`, `fetched_at`, `updated_at` and numeric cache ages.
`--ignore-cache-age` skips only numeric differences in `age_seconds` and
`cache_age_seconds`. Missing keys, different types, cache status and other
timestamps still undergo comparison. A report can flag differences
in session availability, real usage, or cache state even on the same host.

`parity.Compare(pythonJSON, goJSON, tolerance)` compares two snapshots.
`parity.Check(ctx, server.Handler{Engine: e}, path, status, pythonJSON, tolerance)`
checks a handler directly. Use synthetic sessions or approved local inputs.
The comparator checks exact decimal values, provider names, arrays, nulls
and key sets. A match means JSON parity under the reported settings.
Whitespace and object key order have no effect. Only named observation clocks and measured durations use
the tolerance. Quota resets, grant expiry times and TTLs remain exact.
The aggregate fixture in `internal/server/testdata` was captured from
`_serve_quota_payload(fresh=True)` at `0c26a8b` with all external calls
mocked. The English and Chinese text fixtures use the same sample records.

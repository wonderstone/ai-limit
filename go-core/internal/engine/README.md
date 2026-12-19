# Slice A integration

Both commands build without remote clients. They use `LocalRegistry` for the
validated widget, disk snapshots, imported pages and local session data.
Providers without a live client report unavailability. Supply the same
configured registry to `engine.New` in both commands when enabling live reads.
Create it once per account configuration and close the engine at shutdown.

The collector boundary uses `model.Object = map[string]any` and
`model.Records = map[string]model.Object`. A provider returns its public
payload before the status annotations. Returning `nil, nil` omits an optional
provider from the aggregate. For a direct route, `Options.Required` requests
a missing-session or missing-key response. Credits return records keyed by
provider. The engine adds the outer contract, applies the widget bridge,
and attaches the legacy Claude view. Do not put credentials in returned data.
Only sanitized public errors belong in payloads. Arbitrary Go errors are
redacted. Honor the context in all collectors.

## Connecting Slice B

The following calls use method values from the two clients. The embedding
application owns session lookup and separates each browser origin and billing
account. Only register configured optional services. Replace the registry
when switching accounts to discard its last-good readings.

```go
reg := engine.LocalRegistry(cfg)
reg.Providers["deepseek"] = engine.Bind("deepseek", usage.DeepSeek, deepseekSession)
reg.Providers["codex"] = engine.BindCodex(usage.CurrentCodex, codexSessions,
    providers.CodexFallback{}, authorizedFallback)
reg.Providers["google_flow"] = engine.BindFlow(billing.GoogleFlow, flowSessions, preferredProfile)
reg.Credits = engine.BindCredits(billing.APIBalances, cfg.ConfigDir, billingSessions)
e := engine.New(cfg, reg)
defer e.Close()
```

Leave the safe Codex fallback empty. The second fallback is passed only on
explicit `allow_app_server` requests. Leave that one empty too unless an
approved policy is available. Use `engine.Adapt` for raw live results that
need additional fields, such as the separate Claude plan. Use
`engine.ProviderFunc` for normalized payloads and `engine.CreditsFunc` for
an independent credit source. The HTTP `fresh` flag bypasses the short
aggregate cache only. `CachedProvider` gives local clients an immediate
stale reading while a probe refreshes it. Single-provider routes call
`Provider` to preserve Python's direct-request behavior.

Run `go test -race ./internal/engine/testdata` from the module root after
combining the slices. The explicit test uses the real method signatures
and a fake HTTP transport. The ordinary offline suite runs independently
with `go test -race ./...`.

## Shadow comparison

`parity.Compare(pythonJSON, goJSON, tolerance)` compares two snapshots.
`parity.Check(ctx, server.Handler{Engine: e}, path, status, pythonJSON, tolerance)`
checks a handler directly. Use synthetic sessions or approved local inputs.
The comparator checks exact decimal values, provider names, arrays, nulls
and key sets. Only named observation clocks and measured durations use
the tolerance. Quota resets, grant expiry times and TTLs remain exact.
The aggregate fixture in `internal/server/testdata` was captured from
`_serve_quota_payload(fresh=True)` at `0c26a8b` with all external calls
mocked. The English and Chinese text fixtures use the same sample records.

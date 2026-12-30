package engine

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// Options is scoped to a single probe. Required means a direct endpoint
// should report a missing key/session instead of omitting this provider.
type Options struct {
	AllowAppServer bool
	Required       bool
	widget         store.Widget // immutable snapshot shared by the probes for one request
}

// ProviderCollector returns the public, unannotated provider payload. A nil
// payload with nil error skips an unconfigured optional provider. Report
// expected failures in the payload (safe error and error_code); raw Go
// errors are never exposed to clients. Implementations must honor ctx.
type ProviderCollector interface {
	Collect(ctx context.Context, opts Options) (model.Object, error)
}

// CreditsCollector returns api-credit/v1 records keyed by provider, without
// the outer contract/providers wrapper.
type CreditsCollector interface {
	CollectCredits(ctx context.Context) (model.Records, error)
}
type Registry struct {
	Providers map[string]ProviderCollector
	Credits   CreditsCollector
	// CodexBatchInvalidated optionally reports whether a cached Codex batch
	// observation is at or older than an authoritative empty/zero credit
	// read for any account. It is the check for rows without verified local
	// provenance (widget snapshots, disk payloads). Nil means no watermark
	// is known.
	CodexBatchInvalidated func(obs time.Time) bool
	// CodexLocalBatchInvalidated is the account-scoped variant, used only
	// for rows this process collected itself. Nil falls back to
	// CodexBatchInvalidated.
	CodexLocalBatchInvalidated func(obs time.Time) bool
}
type ProviderFunc func(context.Context, Options) (model.Object, error)

func (f ProviderFunc) Collect(ctx context.Context, o Options) (model.Object, error) { return f(ctx, o) }

type CreditsFunc func(context.Context) (model.Records, error)

func (f CreditsFunc) CollectCredits(ctx context.Context) (model.Records, error) { return f(ctx) }

type widgetCreditsFunc func(context.Context, store.Widget) (model.Records, error)

func (f widgetCreditsFunc) CollectCredits(ctx context.Context) (model.Records, error) {
	return f(ctx, store.Widget{})
}

// A live collector applies the bridge before probing, while it knows which
// hosts have explicit inputs. A second fallback could undo an explicit opt-out.
func collectCredits(ctx context.Context, collector CreditsCollector, w store.Widget) (model.Records, error) {
	if live, ok := collector.(widgetCreditsFunc); ok {
		return live(ctx, w)
	}
	records, err := collector.CollectCredits(ctx)
	if err != nil {
		return nil, err
	}
	records = maps.Clone(records)
	now := time.Now()
	for name, r := range records {
		if b := w.BridgeCredit(name, r, now); b != nil {
			records[name] = b
		}
	}
	return records, nil
}

// Bind adapts a session-based method such as client.DeepSeek without coupling
// this package to the session type. Supply a separate session for each service.
func Bind[S any](name string, fetch func(context.Context, S) (model.Object, error), session S) ProviderCollector {
	return Adapt(name, func(ctx context.Context, _ Options) (model.Object, error) { return fetch(ctx, session) })
}

// BindFlow preserves the collector's original observation clock on cache hits.
func BindFlow[S any](fetch func(context.Context, []S, string, bool) (time.Time, model.Object, error), sessions []S, preferred string) ProviderCollector {
	sessions = slices.Clone(sessions)
	return Adapt("google_flow", func(ctx context.Context, opts Options) (row, error) {
		if len(sessions) == 0 {
			return nil, nil
		}
		observed, data, err := fetch(ctx, sessions, preferred, false)
		if data != nil && !observed.IsZero() {
			data = maps.Clone(data)
			data["observed_at"] = model.ISO(observed)
		}
		return data, err
	})
}

// BindCodex accepts Client.CurrentCodex and two separately configured
// fallback policies. The caller must leave CLIPath empty in the safe policy.
func BindCodex[S, F any](fetch func(context.Context, []S, F) (model.Object, string, error), sessions []S, safe, authorized F) ProviderCollector {
	sessions = slices.Clone(sessions)
	return ProviderFunc(func(ctx context.Context, o Options) (row, error) {
		policy := safe
		if o.AllowAppServer {
			policy = authorized
		}
		d, source, err := fetch(ctx, sessions, policy)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(d) == 0 {
			p := failure("codex", "no Codex data")
			if err != nil {
				if v := publicFailure("codex", err, nil); v != nil {
					p = v
				} else {
					p["error"] = "collector failed"
				}
			}
			p["allow_app_server"] = o.AllowAppServer
			p["source"] = source
			return p, nil
		}
		d = maps.Clone(d)
		d["source"] = source
		if err != nil {
			d["fallback_reason"] = "live fetch failed"
			if v := publicFailure("codex", err, nil); v != nil {
				d["fallback_reason"] = v["error"]
			}
		}
		return Normalize("codex", d, o, time.Now()), nil
	})
}

// Never forward arbitrary transport or platform error text (it can contain
// URLs and credentials). Translate only known public collector codes.
func publicFailure(name string, err error, data row) row {
	code := err.Error()
	msg := code
	switch code {
	case "sign_in_required", "grok_session_unavailable", "cloudflare_session_unavailable", "copilot_missing_credentials", "google_credentials_missing":
		msg = "Sign-in required"
	case "deepseek_missing_api_key", "venice_missing_api_key", "runninghub_missing_api_key":
		return missing(name)
	case "session_expired", "auth_unavailable", "gemini_session_expired", "gemini_session_redirected", "grok_session_expired", "account_mismatch", "gemini_session_missing", "keychain_locked", "browser_key_unavailable", "chrome_cookie_permission_denied", "grok_profile_unavailable", "gemini_cookie_unavailable", "google_flow_tokens_missing", "google_flow_unexpected_redirect", "google_flow_rpc_redirect", "google_flow_timeout", "timeout", "cookie_read_failed":
	default:
		return nil
	}
	p := failure(name, msg)
	p["error_code"] = code
	if name == "google_flow" && data["profile_diagnostics"] != nil {
		p["profile_diagnostics"] = data["profile_diagnostics"]
	}
	return p
}

package engine

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

// LocalRegistry only uses local observations. A missing live collector must
// never be interpreted as a verified login failure or a zero balance.
func LocalRegistry(c Config) Registry {
	dir := c.ConfigDir
	if dir == "" {
		dir = store.ConfigDir(c.Home)
	}
	pages := &store.Pages{Dir: dir}
	r := Registry{Providers: map[string]ProviderCollector{}, Credits: CreditsFunc(func(ctx context.Context) (model.Records, error) {
		result := model.Records{}
		now := time.Now().UTC().Truncate(time.Second)
		for name, url := range model.BillingURLs() {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			b, err := pages.Binding(name)
			rec := baseRecord(name, url, b, now)
			if err != nil {
				rec["status"] = "error"
				rec["binding_status"] = "invalid"
				rec["error_code"] = "profile_config_invalid"
				if err.Error() == "organization_id_invalid" {
					rec["error_code"] = err.Error()
				}
			} else if name == "openai" {
				saved, err := pages.Load(name)
				switch {
				case err != nil:
					rec["error_code"] = "page_reading_invalid"
					rec["status"] = "error"
				case saved == nil:
				case !slices.Equal(saved.Binding, []string{b.Profile, b.ID, b.Name}):
					rec["error_code"] = "account_mismatch"
					rec["status"] = "error"
				default:
					v := saved.Reading
					rec["status"] = "ok"
					if time.Since(model.Time(v.ObservedAt)) >= 300*time.Second {
						rec["status"] = "stale"
					}
					rec["total"] = *v.Total
					rec["currency"] = "USD"
					rec["observed_at"] = v.ObservedAt
					rec["next_expiry"] = model.First(v.NextExpiry, nil)
					rec["source"] = v.Source
					rec["page_snapshot"] = true
					rec["cache_hit"] = true
					rec["binding_status"] = "bound"
					rec["error_code"] = nil
				}
			}
			result[name] = rec
		}
		return result, nil
	})}
	for _, name := range []string{"codex", "claude", "copilot", "gemini", "grok"} {
		r.Providers[name] = ProviderFunc(func(ctx context.Context, o Options) (row, error) {
			switch name {
			case "codex":
				t, d, err := store.LatestCodex(ctx, c.Home)
				if err != nil {
					return nil, err
				}
				reason := "web: collector unavailable → app-server: monitor_disabled"
				if d == nil {
					p := failure(name, reason)
					p["source"] = "snapshot"
					p["allow_app_server"] = o.AllowAppServer
					return p, nil
				}
				d["observed_at"] = model.ISO(t)
				d["source"] = "snapshot"
				d["fallback_reason"] = reason
				return Normalize(name, d, o, time.Now()), nil
			case "grok":
				d, err := pages.GrokSnapshot()
				if err != nil {
					return failure(name, "Saved Grok reading unavailable; sync the official usage page"), nil
				}
				if d != nil {
					return Normalize(name, d, o, time.Now()), nil
				}
			}
			return failure(name, "collector unavailable"), nil
		})
	}
	return r
}
func baseRecord(name, url string, b store.Binding, now time.Time) row {
	rec := model.CreditRecord{Contract: model.CreditContract, Provider: name, BillingURL: url, CheckedAt: model.ISO(now),
		AccountIdentity: row{"profile": model.First(b.Profile, nil), "label": model.First(b.Account, nil)}, OrganizationIdentity: row{"name": model.First(b.Name, nil), "id": model.First(b.ID, nil)},
		BindingStatus: "unbound", Status: "unknown", ErrorCode: "binding_required", Source: "unverified"}
	if name == "claude" {
		rec.Source = "platform.claude.com"
	}
	if b.Profile != "" && b.ID != "" {
		rec.BindingStatus = "configured"
		rec.ErrorCode = "collector_unavailable"
		if name != "claude" && !b.Allowed {
			rec.ErrorCode = "platform_session_permission_required"
			if name == "openai" {
				rec.BindingStatus = "unverified"
			}
		}
	}
	data, _ := json.Marshal(rec)
	var p row
	_ = json.Unmarshal(data, &p)
	return p
}
func timeoutRecords(now time.Time) model.Records {
	out := model.Records{}
	for name, url := range model.BillingURLs() {
		r := baseRecord(name, url, store.Binding{}, now)
		delete(r, "refresh_error_code")
		delete(r, "purchased_grants")
		r["binding_status"] = "unknown"
		r["source"] = "unavailable"
		r["status"] = "error"
		r["error_code"] = "aggregate_timeout"
		out[name] = r
	}
	return out
}

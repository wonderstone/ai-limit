package engine

import (
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/credits"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

func creditOK(observed time.Time) row {
	at := model.ISO(observed)
	return row{
		"contract": model.CreditContract, "provider": "openai", "status": "ok", "binding_status": "bound",
		"observed_at": at, "checked_at": at, "total": 10, "currency": "USD",
		"account_identity":      row{"profile": "Chrome/Default", "label": "Chrome/Default"},
		"organization_identity": row{"id": "org", "name": nil},
	}
}

// creditFailure mirrors credits.base for a failed refresh of the same binding.
func creditFailure(status, code, bound, org string, now time.Time) row {
	return row{
		"contract": model.CreditContract, "provider": "openai", "status": status, "binding_status": bound,
		"observed_at": nil, "checked_at": model.ISO(now), "error_code": code, "total": nil,
		"account_identity":      row{"profile": "Chrome/Default", "label": "Chrome/Default"},
		"organization_identity": row{"id": org, "name": nil},
	}
}

func publishedCredit(t *testing.T, b *MenuBridge, now time.Time) row {
	t.Helper()
	w := store.ReadWidget(b.path, now, 300*time.Second)
	return obj(obj(w.Data["api_credits_v1"])["openai"])
}

func TestMenuBridgeCreditSurvivesTransientFailure(t *testing.T) {
	now := time.Now()
	observed := now.Add(-time.Minute).Truncate(time.Second)
	for _, tc := range []struct {
		name  string
		prior time.Time
		rec   row
		want  string // "kept", "error" (record itself published) or "" (dropped)
	}{
		{"timeout keeps fresh balance", observed, creditFailure("error", "platform_timeout", "configured", "org", now), "kept"},
		{"fetch failure keeps fresh balance", observed, creditFailure("error", "fetch_failed", "configured", "org", now), "kept"},
		{"stale cache view keeps fresh balance", observed, row{
			"contract": model.CreditContract, "provider": "openai", "status": "stale", "binding_status": "bound",
			"observed_at": model.ISO(observed), "error_code": "platform_timeout", "total": 10,
			"account_identity":      row{"profile": "Chrome/Default", "label": "Chrome/Default"},
			"organization_identity": row{"id": "org", "name": nil},
		}, "kept"},
		{"missing record keeps fresh balance", observed, nil, "kept"},
		{"auth failure is never masked", observed, creditFailure("error", "platform_auth_expired", "configured", "org", now), "error"},
		{"binding mismatch drops balance", observed, creditFailure("error", "account_mismatch", "mismatch", "org", now), ""},
		{"unbound drops balance", observed, creditFailure("unknown", "binding_required", "unbound", "", now), ""},
		{"withdrawn consent drops balance", observed, creditFailure("unknown", "platform_session_permission_required", "unverified", "org", now), ""},
		{"other organization drops balance", observed, creditFailure("error", "platform_timeout", "configured", "org-other", now), ""},
		{"expired prior is not kept", now.Add(-credits.BridgeTTL - time.Minute), creditFailure("error", "platform_timeout", "configured", "org", now), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := NewMenuBridge(liveConfig(t))
			if err := b.publish(nil, model.Records{"openai": creditOK(tc.prior)}, now.Add(-30*time.Second)); err != nil {
				t.Fatal(err)
			}
			if publishedCredit(t, b, now)["status"] != "ok" {
				t.Fatal("seed balance was not published")
			}
			records := model.Records{}
			if tc.rec != nil {
				records["openai"] = tc.rec
			}
			if err := b.publish(nil, records, now); err != nil {
				t.Fatal(err)
			}
			got := publishedCredit(t, b, now)
			switch tc.want {
			case "kept":
				if got["status"] != "ok" || got["total"] != 10.0 || got["observed_at"] != model.ISO(tc.prior) {
					t.Fatalf("fresh balance not kept with its original clock: %v", got)
				}
			case "error":
				if got["status"] != "error" || got["error_code"] != "platform_auth_expired" || got["total"] != nil {
					t.Fatalf("auth failure masked by old balance: %v", got)
				}
			default:
				if got != nil {
					t.Fatalf("balance leaked across binding change or expiry: %v", got)
				}
			}
		})
	}
}

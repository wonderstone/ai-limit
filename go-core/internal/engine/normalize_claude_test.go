package engine

import (
	"testing"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

// Covers the live Claude subscription path (weekly model limits and cloud
// session credits). Moved from the retired credits.ClaudeWeeklyModelLimits /
// credits.ClaudeCloudSessionCredits duplicates with the same assertions.
func TestNormalizeClaudeLimitsAndCloudCredits(t *testing.T) {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	data := row{"limits": []row{{"kind": "weekly_scoped", "scope": row{"model": row{"id": "fable"}}, "percent": "20.5", "is_active": true}, {"kind": "other"}}}
	p := Normalize("claude", data, Options{}, now)
	limits := list(p["weekly_models"])
	if len(limits) != 1 || obj(limits[0])["remaining_percent"] != 80.0 || obj(p["7d_left_by_model"])["fable"] != 80.0 {
		t.Fatal(limits)
	}
	promo := row{"limit_dollars": 250, "remaining_dollars": 75, "resets_at": model.ISO(now)}
	data["iguana_necktie"] = promo
	if d := obj(Normalize("claude", data, Options{}, now)["cloud_session_credits"]); d["remaining"] != 0.0 || d["reported_remaining"] != 75.0 || d["expired"] != true {
		t.Fatal(d)
	}
	promo["locked_reason"] = "locked"
	if d := obj(Normalize("claude", data, Options{}, now)["cloud_session_credits"]); d["remaining"] != nil || d["spendable"] != false {
		t.Fatal(d)
	}
}

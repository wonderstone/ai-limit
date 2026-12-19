package credits

import (
	"reflect"
	"time"
)

func authFailure(row Data) bool {
	if row["status"] != "error" && row["status"] != "stale" {
		return false
	}
	switch str(row["error_code"]) {
	case "platform_auth_expired", "auth_unavailable", "google_platform_auth_unavailable", "session_expired", "account_session_invalid", "auth_expired", "token_expired":
		return true
	}
	return false
}

func selectFields(d Data, keys ...string) Data {
	out := Data{}
	for _, k := range keys {
		if x, ok := d[k]; ok {
			out[k] = x
		}
	}
	return out
}

// BridgeEntry filters both producer and consumer snapshots. Never persist
// underlying request details or diagnostic objects.
func BridgeEntry(row Data) Data {
	if row["contract"] != Contract || billingURLs[str(row["provider"])] == "" {
		return nil
	}
	if !(row["status"] == "ok" && str(row["observed_at"]) != "") && !(authFailure(row) && str(row["checked_at"]) != "") {
		return nil
	}
	out := selectFields(row, "contract", "provider", "status", "account_identity",
		"organization_identity", "binding_status", "currency", "promotional_balance",
		"purchased_balance", "total", "grants", "purchased_grants", "observed_at",
		"checked_at", "source_updated_at", "source", "error_code", "refresh_error_code",
		"next_grant_at", "usage_restrictions", "billing_url")
	// Auth error snapshots have no separate refresh cause. Strip injected
	// error strings even when disguised as an allowlisted field.
	out["refresh_error_code"] = nil
	if row["status"] == "ok" {
		out["error_code"] = nil
	}
	for _, k := range []string{"grants", "purchased_grants"} {
		if out[k] == nil {
			continue
		}
		grants := list(out[k])
		if grants == nil || len(grants) > MaxGrants {
			return nil
		}
		safe := []any{}
		for _, g := range grants {
			if obj(g) == nil {
				return nil
			}
			safe = append(safe, selectFields(obj(g), "name", "program_id", "granted", "remaining", "expires_at", "granted_at", "usage_restrictions", "expired", "spendable"))
		}
		out[k] = safe
	}
	if out["account_identity"] != nil {
		out["account_identity"] = selectFields(obj(out["account_identity"]), "profile", "label")
	}
	if out["organization_identity"] != nil {
		out["organization_identity"] = selectFields(obj(out["organization_identity"]), "id", "name")
	}
	return copyMap(out)
}

func localDenial(code string) bool {
	switch code {
	case "platform_profile_access_denied", "google_credit_cookie_unavailable",
		"google_platform_profile_unavailable", "chrome_cookie_permission_denied",
		"keychain_locked", "browser_key_unavailable":
		return true
	}
	return false
}

// LocalAccessError creates a safe snapshot when an external session source
// fails before the collector runs. Unknown error details are never relayed.
func LocalAccessError(b Binding, code string, now time.Time) Data {
	if !b.configured() {
		return base(b, now, "unknown", "binding_required", "unbound")
	}
	if b.Provider != "claude" && !b.ReusePlatformSession {
		return base(b, now, "unknown", "platform_session_permission_required", "unverified")
	}
	if !localDenial(code) {
		code = "fetch_failed"
	}
	return base(b, now, "error", code, "configured")
}

// BridgeFallback is only for local permission failures, never ordinary
// network failures. Auth failures age from checked_at even if a retained
// balance has a much older observed_at.
func BridgeFallback(local, row Data, now time.Time) Data {
	if local["status"] != "error" {
		return nil
	}
	if !localDenial(str(local["error_code"])) {
		return nil
	}
	return boundSnapshot(local, row, now)
}

func boundSnapshot(local, row Data, now time.Time) Data {
	if str(local["provider"]) != str(row["provider"]) {
		return nil
	}
	if str(obj(local["account_identity"])["profile"]) == "" || str(obj(local["organization_identity"])["id"]) == "" {
		return nil
	}
	for _, k := range []string{"account_identity", "organization_identity"} {
		if !reflect.DeepEqual(local[k], row[k]) {
			return nil
		}
	}
	safe := BridgeEntry(row)
	if safe == nil {
		return nil
	}
	ttl, t := BridgeTTL, instant(safe["observed_at"])
	if authFailure(safe) {
		ttl, t = AuthBridgeTTL, instant(safe["checked_at"])
	} else {
		safe["checked_at"] = local["checked_at"]
		if str(safe["checked_at"]) == "" {
			safe["checked_at"] = iso(now)
		}
		safe["error_code"] = nil
	}
	if t.IsZero() || now.Sub(t) < -5*time.Second || now.Sub(t) > ttl {
		return nil
	}
	safe["cache_hit"] = true
	safe["bridge_source"] = "widget-bridge"
	return SpendableView(safe, now)
}

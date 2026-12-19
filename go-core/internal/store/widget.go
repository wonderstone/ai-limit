package store

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

const (
	WidgetLimit    = 1 << 20
	CreditTTL      = 600 * time.Second
	AuthFailureTTL = 1080 * time.Second
)

type Widget struct {
	Data   model.Object
	Status model.WidgetBridge
}

func ReadWidget(path string, now time.Time, ttl time.Duration) Widget {
	status := model.WidgetBridge{CacheFile: filepath.Base(path), TTLSeconds: ttl.Seconds(), FreshProviders: []string{}, Status: "unreadable"}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
		status.Status = "missing"
		return Widget{Status: status}
	}
	var data model.Object
	if err != nil || ReadJSON(path, WidgetLimit, &data) != nil || data == nil {
		return Widget{Status: status}
	}
	at := info.ModTime()
	if n, ok := model.Number(data["cached_at"]); ok {
		if n < -62135596800 || n >= 253402300800 {
			return Widget{Data: data, Status: status}
		}
		sec, frac := math.Modf(n)
		at = time.Unix(int64(sec), int64(math.RoundToEven(frac*1e6))*1000)
	}
	s := model.ISO(at)
	age := model.Round(max(0, now.Sub(at).Seconds()), 3)
	status.AgeSeconds = &age
	status.ObservedAt = &s
	status.Status = "stale"
	if now.Sub(at) >= -5*time.Second && now.Sub(at) <= ttl {
		status.Status = "ok"
		status.Healthy = true
	}
	for name, v := range data {
		r := model.Obj(v)
		if !Bad(r, "error", "stale_reason", "unavailable_reason", "keychain_locked", "browser_key_unavailable", "bridge_error_class") && Fresh(r["observed_at"], now, ttl, 5*time.Second) {
			status.FreshProviders = append(status.FreshProviders, name)
		}
	}
	slices.Sort(status.FreshProviders)
	return Widget{data, status}
}
func Bad(row model.Object, keys ...string) bool {
	for _, k := range keys {
		if model.Truth(row[k]) {
			return true
		}
	}
	return false
}
func Fresh(v any, now time.Time, ttl, skew time.Duration) bool {
	t := model.Time(v)
	return !t.IsZero() && now.Sub(t) >= -skew && now.Sub(t) <= ttl
}

// BridgeCredit is only for local access failures. An authentication failure
// stays visible for the maximum retry interval plus three minutes. File mtime
// and the time of the last successful balance cannot extend that interval.
func (w Widget) BridgeCredit(name string, rec model.Object, now time.Time) model.Object {
	if rec["status"] != "error" {
		return nil
	}
	switch rec["error_code"] {
	case "platform_profile_access_denied", "google_credit_cookie_unavailable", "google_platform_profile_unavailable", "chrome_cookie_permission_denied", "keychain_locked", "browser_key_unavailable":
	default:
		return nil
	}
	row := model.Obj(model.Obj(w.Data["api_credits_v1"])[name])
	if row["contract"] != model.CreditContract || row["provider"] != name {
		return nil
	}
	a, o := model.Obj(rec["account_identity"]), model.Obj(rec["organization_identity"])
	if !model.Truth(a["profile"]) || !model.Truth(o["id"]) || !reflect.DeepEqual(row["account_identity"], a) || !reflect.DeepEqual(row["organization_identity"], o) {
		return nil
	}
	for _, key := range []string{"grants", "purchased_grants"} {
		if row[key] == nil {
			continue
		}
		arr := model.List(row[key])
		if arr == nil {
			return nil
		}
		for _, x := range arr {
			if model.Obj(x) == nil {
				return nil
			}
		}
	}
	result := model.Object{}
	fields := reflect.TypeFor[model.CreditRecord]()
	for i := 0; i < fields.NumField(); i++ {
		k := fields.Field(i).Tag.Get("json")
		if v, ok := row[k]; ok {
			result[k] = v
		}
	}
	switch row["status"] {
	case "ok":
		if !Fresh(row["observed_at"], now, CreditTTL, 5*time.Second) {
			return nil
		}
		result["checked_at"] = model.First(rec["checked_at"], model.ISO(now))
		result["error_code"] = nil
	case "stale", "error":
		if !model.AuthCode(model.Text(row["error_code"])) || !Fresh(row["checked_at"], now, AuthFailureTTL, 5*time.Second) {
			return nil
		}
	default:
		return nil
	}
	result = model.Clone(result)
	model.Spendable(result, now)
	result["bridge_source"] = "widget-bridge"
	result["cache_hit"] = true
	return result
}

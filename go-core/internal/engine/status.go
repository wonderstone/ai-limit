package engine

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/providers"
)

func providerAction(name string) string {
	switch name {
	case "claude":
		return "在 Chrome Default 打开 https://claude.ai/settings/usage 重新登录"
	case "codex":
		return "执行 codex login 或在 Chrome 打开 https://chatgpt.com/codex/settings/usage 重新登录"
	case "google_flow":
		return "在 Chrome 打开 https://flow.google.com/ 重新登录 Google Flow"
	case "gemini":
		return "在 Chrome 打开 https://gemini.google.com/usage 重新登录 Gemini App"
	case "google":
		return "确认本机 agy / Antigravity OAuth 登录状态有效"
	case "grok":
		return "在 Chrome 打开 https://grok.com/ 重新登录 Grok"
	case "copilot":
		return "执行 gh auth login 重新登录 GitHub Copilot"
	case "cloudflare":
		return "在 Chrome 打开 https://dash.cloudflare.com/ 重新登录 Cloudflare"
	case "deepseek":
		return "检查本机 DEEPSEEK_API_KEY 配置"
	case "venice":
		return "检查本机 VENICE_API_KEY 配置"
	case "runninghub":
		return "检查本机 RUNNINGHUB_API_KEY 配置"
	}
	return "检查并重新登录 " + name + " 账户"
}
func creditAction(name string) string {
	switch name {
	case "claude":
		return "在 Chrome 打开 https://platform.claude.com/settings/billing 刷新 Claude API 账单页"
	case "openai":
		return "在 Chrome 打开 https://platform.openai.com/settings/organization/billing/overview 刷新 OpenAI API 账单页"
	case "google":
		return "在 Chrome 打开 https://me.developers.google.com/benefits 刷新 Google API 赠金页"
	}
	return "刷新 " + name + " API 账单页"
}

const permissionAction = "确认 /Applications/ai-limit.app 正在运行且拥有 macOS Full Disk Access 与 Chrome Safe Storage 权限"
const transientMarkers = "timed out|timeout|超时|deadline|connection reset|broken pipe|temporary failure|network unreachable|name or service not known|nodename nor servname"
const authMarkers = "auth|sign-in|sign in|cookie|expired|401|403|mismatch|binding|permission|keychain|登录|失效|过期|权限|钥匙串|鉴权|绑定"

func contains(s, tokens string) bool {
	for token := range strings.SplitSeq(tokens, "|") {
		if strings.Contains(s, token) {
			return true
		}
	}
	return false
}
func transient(p row) bool {
	if p["available"] != false || model.Truth(p["keychain_locked"]) || model.Truth(p["browser_key_unavailable"]) {
		return false
	}
	code := strings.ToLower(model.Text(p["error_code"]))
	s := strings.ToLower(model.Text(p["error"]))
	return !contains(code, "auth|permission|binding|mismatch|session|keychain|cookie") && !contains(s, authMarkers) && contains(s, transientMarkers)
}
func classify(p row) string {
	code := strings.ToLower(strings.TrimSpace(model.Text(p["error_code"])))
	s := strings.ToLower(strings.TrimSpace(model.Text(p["error"])))
	if model.Truth(p["keychain_locked"]) || model.Truth(p["browser_key_unavailable"]) {
		return "permission_denied"
	}
	switch code {
	case "chrome_cookie_permission_denied", "platform_profile_access_denied", "google_credit_cookie_unavailable", "google_platform_profile_unavailable", "keychain_locked", "browser_key_unavailable", "grok_profile_unavailable", "gemini_cookie_unavailable":
		return "permission_denied"
	case "google_flow_tokens_missing", "google_flow_unexpected_redirect", "google_flow_rpc_redirect":
		return "upstream_error"
	}
	if contains(s+"\n"+code, "authorization denied|operation not permitted|permission denied|keychain|safe storage|full disk access") {
		return "permission_denied"
	}
	if strings.Contains(code, "timeout") || contains(s, "timed out|timeout|deadline|超时") {
		return "timeout"
	}
	if model.AuthCode(code) || contains(code, "auth_expired|session_expired|session_redirected|session_invalid") || contains(s, "account_session_invalid|session_invalid|expired|401|403|unauthorized|forbidden|invalid_grant|token revoked|access_denied|失效|过期") {
		return "auth_expired"
	}
	switch code {
	case "gemini_session_missing", "not_logged_in", "no_session", "missing_api_key":
		return "not_logged_in"
	}
	if contains(s, "sign-in required|sign in required|please sign in|please log in|login required|not logged in|no claude browser session|no google cookies|no cookies|cookies not found|missing api key|not configured|登录 cookie|浏览器登录|chrome 登录|未登录|请先登录") {
		return "not_logged_in"
	}
	if contains(s, "http |bad gateway|service unavailable|gateway timeout|rate limit|429|connection reset|broken pipe|network unreachable|name or service not known|nodename nor servname|upstream") {
		return "upstream_error"
	}
	return "unknown_error"
}
func waiting(p row, now time.Time) []string {
	out := []string{}
	if p["available"] != true {
		return out
	}
	add := func(label string, v, reset any) {
		if n, ok := model.Number(v); ok && n <= 0 && model.Time(reset).After(now) && !slices.Contains(out, label) {
			out = append(out, label)
		}
	}
	add(or(p["window"], "primary"), p["remaining_percent"], p["reset_time"])
	add("5h", p["5h_left"], p["5h_reset"])
	add("7d", p["7d_left"], p["7d_reset"])
	for _, k := range []string{"five_hour", "weekly", "summary", "primary"} {
		b := obj(p[k])
		add(k, b["remaining_percent"], b["reset_time"])
	}
	for _, k := range []string{"buckets", "groups", "weekly_models"} {
		for _, v := range list(p[k]) {
			b := obj(v)
			n, ok := model.Number(b["entitlement"])
			if b["has_quota"] == false || b["unlimited"] == true || ok && n <= 0 {
				continue
			}
			label := model.First(b["bucket_id"], b["model"], b["group_id"], b["display_name"], k)
			add(or(label, k), b["remaining_percent"], b["reset_time"])
		}
	}
	return out
}
func annotate(name string, p row, credit bool, now time.Time) {
	if p == nil {
		return
	}
	p["waiting_reset"] = false
	p["needs_human"] = false
	p["human_action"] = nil
	p["error_class"] = nil
	if credit {
		if p["status"] == "ok" || p["status"] == "stale" && !model.Truth(p["error_code"]) && !model.Truth(p["error"]) {
			return
		}
	} else {
		labels := waiting(p, now)
		p["waiting_reset_buckets"] = labels
		if p["available"] == true {
			if p["bridge_error_class"] == "permission_denied" {
				p["error_class"] = "permission_denied"
				p["human_action"] = permissionAction
				p["needs_human"] = true
				return
			}
			if len(labels) > 0 {
				p["waiting_reset"] = true
				p["error_class"] = "waiting_reset"
			}
			return
		}
	}
	class := classify(p)
	p["error_class"] = class
	if class == "permission_denied" && !credit {
		p["human_action"] = permissionAction
		p["needs_human"] = true
	}
	if class != "auth_expired" && class != "not_logged_in" {
		return
	}
	if name == "google_flow" {
		if n, ok := model.Number(p["auth_failure_streak"]); ok && n < 2 {
			return
		}
	}
	p["needs_human"] = true
	if credit {
		p["human_action"] = creditAction(name)
	} else {
		p["human_action"] = providerAction(name)
	}
}

// probeError marks a non-auth Google probe failure, for example a brief
// agy /usage or Antigravity sidecar outage. Raw error text stays private.
const probeError = "probe_error"

func probeFailure(err error) bool {
	var e *providers.Error
	if errors.As(err, &e) {
		return !e.Auth && !contains(strings.ToLower(e.Code), "auth|credential|session|access_missing|refresh|cookie|keychain|permission|sign_in|trust")
	}
	return true
}

// retryable marks failures that must neither erase nor hide a recent good
// reading. Beyond network-level transients, Google also retries probe errors
// and a degraded payload whose live quota sources were all unavailable.
// Auth, sign-in and permission failures never qualify.
func retryable(name string, p row) bool {
	if transient(p) {
		return true
	}
	if name != "google" || p == nil {
		return false
	}
	switch classify(p) {
	case "auth_expired", "not_logged_in", "permission_denied":
		return false
	}
	if p["available"] == false {
		return p["error_code"] == probeError
	}
	return p["available"] == true && obj(p["summary"])["quota_state"] == "unavailable"
}

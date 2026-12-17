import datetime as dt
import json
import pathlib
import tempfile
import unittest
from unittest.mock import patch

from ai_limit import api_server as api


class ProviderContractAndBridgeTests(unittest.TestCase):
    def setUp(self):
        with api._PROBE_LOCK:
            api._PROBE_IN_FLIGHT.clear()
            api._LAST_GOOD_PROVIDERS.clear()
            api._AGGREGATE_RESPONSE_CACHE.clear()

    def tearDown(self):
        with api._PROBE_LOCK:
            api._PROBE_IN_FLIGHT.clear()
            api._LAST_GOOD_PROVIDERS.clear()
            api._AGGREGATE_RESPONSE_CACHE.clear()

    def test_waiting_reset_is_not_error_and_needs_human_false(self):
        future = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=3)).isoformat().replace("+00:00", "Z")
        codex_zero = {
            "provider": "codex",
            "available": True,
            "five_hour": {"remaining_percent": 0, "reset_time": future},
            "weekly": {"remaining_percent": 50, "reset_time": future},
        }
        annotated = api._annotate_provider_status("codex", codex_zero)
        self.assertTrue(annotated["waiting_reset"])
        self.assertEqual(annotated["error_class"], "waiting_reset")
        self.assertFalse(annotated["needs_human"])
        self.assertIsNone(annotated["human_action"])

        grok_ok = {"provider": "grok", "available": True, "remaining_percent": 68, "reset_time": future}
        ann_ok = api._annotate_provider_status("grok", grok_ok)
        self.assertFalse(ann_ok["waiting_reset"])
        self.assertIsNone(ann_ok["error_class"])
        self.assertFalse(ann_ok["needs_human"])

    def test_error_classes_and_human_actions(self):
        cases = [
            ("claude", {"available": False, "error": "HTTP 403 account_session_invalid"}, "auth_expired", True, "claude.ai"),
            ("google_flow", {"available": False, "error": "GoogleFlowAuthError: Google Flow sign-in required"}, "not_logged_in", True, "flow.google.com"),
            ("gemini", {"available": False, "error_code": "chrome_cookie_permission_denied", "error": "authorization denied"}, "permission_denied", True, "ai-limit.app"),
            ("copilot", {"available": False, "error": "GitHub Copilot credential lookup timed out"}, "timeout", False, None),
            ("venice", {"available": False, "error": "HTTP 502 bad gateway"}, "upstream_error", False, None),
        ]
        for name, raw, exp_class, exp_human, action_sub in cases:
            with self.subTest(name=name):
                res = api._annotate_provider_status(name, raw)
                self.assertEqual(res["error_class"], exp_class)
                self.assertEqual(res["needs_human"], exp_human)
                if action_sub:
                    self.assertIn(action_sub, res["human_action"] or "")
                else:
                    self.assertIsNone(res["human_action"])

    def test_widget_bridge_status_ok_stale_and_missing(self):
        with tempfile.TemporaryDirectory() as td:
            cache_path = pathlib.Path(td) / "cache.json"
            with patch.object(api, "_CLAUDE_WIDGET_CACHE_PATH", cache_path):
                missing = api._widget_bridge_status()
                self.assertEqual(missing["status"], "missing")
                self.assertFalse(missing["healthy"])

                now = dt.datetime.now(dt.timezone.utc)
                obs = (now - dt.timedelta(seconds=20)).isoformat().replace("+00:00", "Z")
                cache_path.write_text(json.dumps({
                    "cached_at": now.timestamp() - 10,
                    "claude": {"observed_at": obs, "source": "browser"},
                    "grok": {"observed_at": obs, "left": 70},
                    "google_flow": {"error": "Google Flow sign-in required"},
                }), encoding="utf-8")
                ok = api._widget_bridge_status()
                self.assertEqual(ok["status"], "ok")
                self.assertTrue(ok["healthy"])
                self.assertEqual(set(ok["fresh_providers"]), {"claude", "grok"})

                cache_path.write_text(json.dumps({
                    "cached_at": now.timestamp() - 600,
                    "claude": {"observed_at": obs},
                }), encoding="utf-8")
                stale = api._widget_bridge_status()
                self.assertEqual(stale["status"], "stale")
                self.assertFalse(stale["healthy"])

    def test_google_flow_widget_fallback_only_on_local_permission_error(self):
        now = dt.datetime.now(dt.timezone.utc)
        obs = (now - dt.timedelta(seconds=15)).isoformat().replace("+00:00", "Z")
        row = {"observed_at": obs, "balance_total": 16106, "source": "flow.google.com RPC nzlxg"}

        with (
            patch.object(api, "has_google_flow_cookies", return_value=True),
            patch.object(api, "live_google_flow_credits", side_effect=api.GoogleFlowAuthError("cannot read Chrome cookies: authorization denied")),
            patch.object(api, "_widget_cache_provider", return_value=row),
        ):
            res = api._google_flow_payload()
            self.assertTrue(res["available"])
            self.assertEqual(res["balance_total"], 16106)
            self.assertEqual(res["cache"]["status"], "widget-hit")

        with (
            patch.object(api, "has_google_flow_cookies", return_value=True),
            patch.object(api, "live_google_flow_credits", side_effect=api.GoogleFlowAuthError("Google Flow sign-in required")),
            patch.object(api, "_widget_cache_provider", return_value=row),
        ):
            res = api._google_flow_payload()
            self.assertFalse(res["available"])

    def test_serve_quota_payload_short_cache_and_fresh_bypass(self):
        calls = 0

        def fake_quota(*, allow_app_server=False):
            nonlocal calls
            calls += 1
            return {"module": "ai-limit-local-api", "observed_at": api._utc_now(), "generated_at": api._utc_now(), "cache_age_seconds": 0.0, "providers": {}}

        with patch.object(api, "quota_payload", side_effect=fake_quota), patch.object(api, "AGGREGATE_SHORT_CACHE_SECONDS", 5.0):
            r1 = api._serve_quota_payload()
            r1["providers"]["mutated"] = True
            r2 = api._serve_quota_payload()
            r3 = api._serve_quota_payload(fresh=True)
            r4 = api._serve_quota_payload(allow_app_server=True)
        self.assertEqual(calls, 3)
        self.assertEqual(r1["cache_age_seconds"], 0.0)
        self.assertNotIn("mutated", r2["providers"])
        self.assertGreaterEqual(r2["cache_age_seconds"], 0.0)
        self.assertEqual(r3["cache_age_seconds"], 0.0)
        self.assertEqual(r4["cache_age_seconds"], 0.0)

    def test_real_provider_signout_and_api_credit_error_codes(self):
        provider_cases = [
            ("claude", {"available": False, "error": "No Claude browser session found; please sign in at claude.ai"}, "not_logged_in", True),
            ("claude", {"available": False, "error": "未找到有效的 Claude 浏览器登录，请先打开 claude.ai 登录"}, "not_logged_in", True),
            ("codex", {"available": False, "error": "cannot read chatgpt.com cookies, please log in"}, "not_logged_in", True),
            ("grok", {"available": False, "error": "未找到 grok.com 登录 cookie，请先在浏览器登录 grok.com"}, "not_logged_in", True),
            ("cloudflare", {"available": False, "error": "未找到 Cloudflare 登录 cookie，请先在 Chrome 登录 dash.cloudflare.com"}, "not_logged_in", True),
            ("google", {"available": False, "error": "OAuth error: access_denied"}, "auth_expired", True),
        ]
        for name, raw, exp_class, exp_human in provider_cases:
            with self.subTest(name=name, err=raw["error"]):
                res = api._annotate_provider_status(name, raw)
                self.assertEqual(res["error_class"], exp_class)
                self.assertEqual(res["needs_human"], exp_human)

        credit_cases = [
            ("openai", {"status": "error", "error_code": "platform_auth_expired"}, "auth_expired", True),
            ("claude", {"status": "error", "error_code": "auth_unavailable"}, "auth_expired", True),
            ("google", {"status": "error", "error_code": "google_platform_auth_unavailable"}, "auth_expired", True),
            ("google", {"status": "error", "error_code": "google_credit_timeout"}, "timeout", False),
            ("openai", {"status": "error", "error_code": "singleflight_timeout"}, "timeout", False),
            ("openai", {"status": "stale", "error_code": None}, None, False),
        ]
        for name, raw, exp_class, exp_human in credit_cases:
            with self.subTest(credit=name, code=raw.get("error_code"), status=raw.get("status")):
                res = api._annotate_api_credit_record(name, raw)
                self.assertEqual(res["error_class"], exp_class)
                self.assertEqual(res["needs_human"], exp_human)

    def test_widget_bridge_no_home_path_leak_and_corrupt_timestamp_safe(self):
        with tempfile.TemporaryDirectory() as td:
            cache_path = pathlib.Path(td) / "cache.json"
            cache_path.write_text(json.dumps({"cached_at": 1e20}), encoding="utf-8")
            with patch.object(api, "_CLAUDE_WIDGET_CACHE_PATH", cache_path):
                status = api._widget_bridge_status()
                self.assertEqual(status["status"], "unreadable")
                self.assertFalse(status["healthy"])
                self.assertNotIn("path", status)
                self.assertEqual(status["cache_file"], "cache.json")

    def test_page_readings_load_monkeypatch_seam_preserved(self):
        from ai_limit import api_credits, page_readings

        with tempfile.TemporaryDirectory() as td:
            cfg = pathlib.Path(td) / "api-credit-profiles.json"
            cfg.write_text(json.dumps({"openai": {"profile": "Default", "organization_id": "org-test"}}), encoding="utf-8")
            with (
                patch.object(api_credits, "PROFILE_CONFIG_PATH", cfg),
                patch.object(page_readings, "load", return_value=None) as mock_load,
                patch.object(api_credits, "_fetch_bound_provider", return_value={"status": "ok"}),
            ):
                api_credits.live_api_credit_balances(force=True, timeout=1)
                self.assertEqual(mock_load.call_count, 1)

    def test_copilot_zero_entitlement_bucket_not_waiting_reset_and_api_credit_permission_no_nag(self):
        future = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=3)).isoformat().replace("+00:00", "Z")
        copilot_free = {
            "provider": "copilot",
            "available": True,
            "remaining_percent": 99,
            "reset_time": future,
            "buckets": [
                {"bucket_id": "chat", "has_quota": True, "entitlement": 200, "remaining_percent": 99, "reset_time": future},
                {"bucket_id": "premium_interactions", "has_quota": False, "entitlement": 0, "remaining_percent": 0, "reset_time": future},
            ],
        }
        ann_cp = api._annotate_provider_status("copilot", copilot_free)
        self.assertFalse(ann_cp["waiting_reset"])
        self.assertEqual(ann_cp["waiting_reset_buckets"], [])
        self.assertIsNone(ann_cp["error_class"])

        claude_partial = {
            "provider": "claude",
            "available": True,
            "5h_left": 100,
            "7d_left": 5,
            "weekly_models": [{"model": "sonnet", "remaining_percent": 0, "reset_time": future}],
        }
        ann_cl = api._annotate_provider_status("claude", claude_partial)
        self.assertTrue(ann_cl["waiting_reset"])
        self.assertEqual(ann_cl["waiting_reset_buckets"], ["sonnet"])

        credit_perm = api._annotate_api_credit_record("openai", {"status": "error", "error_code": "platform_profile_access_denied"})
        self.assertEqual(credit_perm["error_class"], "permission_denied")
        self.assertFalse(credit_perm["needs_human"])
        self.assertIsNone(credit_perm["human_action"])

    def test_api_credit_widget_fallback_requires_local_permission_error_and_binding_match(self):
        now = dt.datetime.now(dt.timezone.utc)
        obs = (now - dt.timedelta(seconds=30)).isoformat().replace("+00:00", "Z")
        exp = (now + dt.timedelta(days=18)).isoformat().replace("+00:00", "Z")
        ident = {"profile": "Chrome/Default", "label": "Personal-Main"}
        org = {"id": "org-1", "name": "Personal-Main"}
        bridged = {
            "openai": {
                "contract": api.API_CREDIT_CONTRACT,
                "provider": "openai",
                "status": "ok",
                "account_identity": ident,
                "organization_identity": org,
                "promotional_balance": 183.39,
                "purchased_balance": 13.92,
                "total": 197.31,
                "grants": [{"remaining": 183.39, "granted": 200.0, "expires_at": exp, "expired": False, "spendable": True}],
                "purchased_grants": [],
                "observed_at": obs,
            }
        }
        perm_err = {
            "status": "error",
            "error_code": "platform_profile_access_denied",
            "account_identity": ident,
            "organization_identity": org,
        }
        with patch.object(api, "_widget_cache_provider", return_value=bridged):
            ok = api._api_credit_widget_fallback("openai", perm_err)
            self.assertIsNotNone(ok)
            self.assertEqual(ok["status"], "ok")
            self.assertEqual(ok["bridge_source"], "widget-bridge")
            self.assertEqual(ok["next_expiring_tranche"]["remaining"], 183.39)

            # Never mask genuine auth expiry or org mismatch
            auth_err = {**perm_err, "error_code": "platform_auth_expired"}
            self.assertIsNone(api._api_credit_widget_fallback("openai", auth_err))
            wrong_org = {**perm_err, "organization_identity": {"id": "org-other", "name": "Other"}}
            self.assertIsNone(api._api_credit_widget_fallback("openai", wrong_org))

        # Newly-expired grant within the bridge window must be zeroed and deducted from total
        past_exp = (now - dt.timedelta(seconds=5)).isoformat().replace("+00:00", "Z")
        bridged_expiring = {
            "openai": {
                **bridged["openai"],
                "promotional_balance": 183.39,
                "purchased_balance": 13.92,
                "total": 197.31,
                "grants": [{"remaining": 183.39, "granted": 200.0, "expires_at": past_exp, "expired": False, "spendable": True}],
                "purchased_grants": [{"remaining": 13.92, "granted": 20.0, "expires_at": exp, "expired": False, "spendable": True}],
            }
        }
        with patch.object(api, "_widget_cache_provider", return_value=bridged_expiring):
            recomputed = api._api_credit_widget_fallback("openai", perm_err)
            self.assertIsNotNone(recomputed)
            self.assertTrue(recomputed["grants"][0]["expired"])
            self.assertFalse(recomputed["grants"][0]["spendable"])
            self.assertEqual(recomputed["grants"][0]["remaining"], 0.0)
            self.assertEqual(recomputed["promotional_balance"], 0.0)
            self.assertAlmostEqual(recomputed["total"], 13.92, places=2)
            self.assertEqual(recomputed["next_expiring_tranche"]["remaining"], 13.92)

        # Fresh bridged auth expiry must surface through Mini TCC permission denial (not masked!),
        # and non-allowlisted/tampered keys (raw_cookie, keychain_locked, error) must be stripped on read!
        bridged_auth_err = {
            "openai": {
                "contract": api.API_CREDIT_CONTRACT,
                "provider": "openai",
                "status": "error",
                "error_code": "platform_auth_expired",
                "account_identity": ident,
                "organization_identity": org,
                "observed_at": None,
                "checked_at": obs,
                "raw_cookie": "MUST_NOT_LEAK",
                "keychain_locked": True,
                "error": "permission denied",
            }
        }
        with patch.object(api, "_widget_cache_provider", return_value=bridged_auth_err):
            surfaced = api._api_credit_widget_fallback("openai", perm_err)
            self.assertIsNotNone(surfaced)
            self.assertEqual(surfaced["status"], "error")
            self.assertEqual(surfaced["error_code"], "platform_auth_expired")
            self.assertEqual(surfaced["bridge_source"], "widget-bridge")
            self.assertNotIn("raw_cookie", surfaced)
            self.assertNotIn("keychain_locked", surfaced)
            self.assertNotIn("error", surfaced)
            ann = api._annotate_api_credit_record("openai", surfaced)
            self.assertEqual(ann["error_class"], "auth_expired")
            self.assertTrue(ann["needs_human"])
            self.assertIn("platform.openai.com", ann["human_action"])

        # Non-allowlisted keys are also stripped on ok bridge reads
        with patch.object(api, "_widget_cache_provider", return_value={"openai": {**bridged["openai"], "raw_cookie": "LEAK"}}):
            sanitized_ok = api._api_credit_widget_fallback("openai", perm_err)
            self.assertIsNotNone(sanitized_ok)
            self.assertNotIn("raw_cookie", sanitized_ok)

        # In-backoff auth failure (e.g. 750s old during 900s retry backoff) stays bridged without flapping
        in_backoff = (now - dt.timedelta(seconds=750)).isoformat().replace("+00:00", "Z")
        with patch.object(api, "_widget_cache_provider", return_value={"openai": {**bridged_auth_err["openai"], "checked_at": in_backoff}}):
            backoff_surfaced = api._api_credit_widget_fallback("openai", perm_err)
            self.assertIsNotNone(backoff_surfaced)
            self.assertEqual(backoff_surfaced["error_code"], "platform_auth_expired")

        # Stale auth failure preserves last-good balance while flagging needs_human=True
        old_obs = (now - dt.timedelta(hours=5)).isoformat().replace("+00:00", "Z")
        bridged_stale_auth = {
            "openai": {
                **bridged["openai"],
                "status": "stale",
                "error_code": "auth_unavailable",
                "observed_at": old_obs,
                "checked_at": obs,
            }
        }
        with patch.object(api, "_widget_cache_provider", return_value=bridged_stale_auth):
            stale_surfaced = api._api_credit_widget_fallback("openai", perm_err)
            self.assertIsNotNone(stale_surfaced)
            self.assertEqual(stale_surfaced["status"], "stale")
            self.assertEqual(stale_surfaced["error_code"], "auth_unavailable")
            self.assertEqual(stale_surfaced["total"], 197.31)
            ann_stale = api._annotate_api_credit_record("openai", stale_surfaced)
            self.assertEqual(ann_stale["error_class"], "auth_expired")
            self.assertTrue(ann_stale["needs_human"])

        # Stale checked_at (> auth TTL), future skew (> 5s), malformed grants, or non-auth error_code must NOT be bridged
        expired_check = (now - dt.timedelta(seconds=api._API_CREDIT_AUTH_FAILURE_WIDGET_MAX_AGE_SECONDS + 60)).isoformat().replace("+00:00", "Z")
        future_check = (now + dt.timedelta(seconds=10)).isoformat().replace("+00:00", "Z")
        with patch.object(api, "_widget_cache_provider", return_value={"openai": {**bridged_auth_err["openai"], "checked_at": expired_check}}):
            self.assertIsNone(api._api_credit_widget_fallback("openai", perm_err))
        with patch.object(api, "_widget_cache_provider", return_value={"openai": {**bridged_auth_err["openai"], "checked_at": future_check}}):
            self.assertIsNone(api._api_credit_widget_fallback("openai", perm_err))
        with patch.object(api, "_widget_cache_provider", return_value={"openai": {**bridged_stale_auth["openai"], "grants": ["not-a-dict"]}}):
            self.assertIsNone(api._api_credit_widget_fallback("openai", perm_err))
        with patch.object(api, "_widget_cache_provider", return_value={"openai": {**bridged_auth_err["openai"], "error_code": "fetch_failed"}}):
            self.assertIsNone(api._api_credit_widget_fallback("openai", perm_err))

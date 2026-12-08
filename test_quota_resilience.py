import datetime as dt
import io
import subprocess
import threading
import time
import unittest
from unittest.mock import patch

from ai_limit import api_server as api
from ai_limit import providers


class QuotaResilienceTests(unittest.TestCase):
    def setUp(self):
        with api._PROBE_LOCK:
            api._PROBE_IN_FLIGHT.clear()
            api._LAST_GOOD_PROVIDERS.clear()

    def tearDown(self):
        with api._PROBE_LOCK:
            api._PROBE_IN_FLIGHT.clear()
            api._LAST_GOOD_PROVIDERS.clear()

    def test_timeout_falls_back_to_fresh_last_good_marked_stale(self):
        good_obs = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=30)).isoformat().replace("+00:00", "Z")
        good = {"provider": "venice", "available": True, "observed_at": good_obs, "total_usd": 21.5}
        api._record_last_good("venice", good)

        def slow_venice():
            time.sleep(0.25)
            return good

        with (
            patch.object(api, "AGGREGATE_DEADLINE_SECONDS", 0.03),
            patch.object(api, "_claude_payload", return_value=None),
            patch.object(api, "_codex_probe_safe", return_value=None),
            patch.object(api, "_deepseek_payload", return_value=None),
            patch.object(api, "_venice_payload", side_effect=slow_venice),
            patch.object(api, "_runninghub_payload", return_value=None),
            patch.object(api, "_cloudflare_payload", return_value=None),
            patch.object(api, "_google_payload", return_value=None),
            patch.object(api, "_gemini_payload", return_value=None),
            patch.object(api, "_google_flow_payload", return_value=None),
            patch.object(api, "_llm_api_payload", return_value=None),
            patch.object(api, "_copilot_payload", return_value=None),
            patch.object(api, "_grok_payload", return_value=None),
            patch.object(api, "_api_credits_payload", return_value={"contract": api.API_CREDIT_CONTRACT, "providers": {}}),
        ):
            payload = api.quota_payload()

        venice = payload["providers"]["venice"]
        self.assertTrue(venice["available"])
        self.assertTrue(venice["stale"])
        self.assertEqual(venice["stale_reason"], "aggregate_timeout")
        self.assertEqual(venice["observed_at"], good_obs)
        self.assertEqual(venice["cache"]["status"], "stale-fallback")
        self.assertGreaterEqual(venice["cache"]["age_seconds"], 29.0)
        self.assertEqual(venice["total_usd"], 21.5)

    def test_stale_fallback_enforces_true_observed_at_age_and_rejects_degraded(self):
        old_obs = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=1000)).isoformat().replace("+00:00", "Z")
        api._record_last_good("venice", {"provider": "venice", "available": True, "observed_at": old_obs})
        self.assertIsNone(api._stale_fallback("venice", "aggregate_timeout", "timed out"))

        fresh_obs = dt.datetime.now(dt.timezone.utc).isoformat().replace("+00:00", "Z")
        api._record_last_good("gemini", {"provider": "gemini", "available": True, "cache_stale": True, "observed_at": fresh_obs})
        self.assertIsNone(api._stale_fallback("gemini", "aggregate_timeout", "timed out"))

        api._record_last_good("google", {"provider": "google", "available": True, "observed_at": fresh_obs, "summary": {"quota_state": "unavailable"}})
        self.assertIsNone(api._stale_fallback("google", "aggregate_timeout", "timed out"))

    def test_auth_error_never_uses_stale_fallback_including_zh_locale(self):
        self.assertFalse(api._is_transient_probe_error({"provider": "claude", "available": False, "error": "HTTP 403 auth expired"}))
        self.assertFalse(api._is_transient_probe_error({"provider": "claude", "available": False, "error": "登录已失效", "keychain_locked": True}))
        self.assertFalse(api._is_transient_probe_error({"provider": "gemini", "available": False, "error": "timeout", "error_code": "chrome_cookie_permission_denied"}))
        self.assertTrue(api._is_transient_probe_error({"provider": "copilot", "available": False, "error": "GitHub Copilot credential lookup timed out"}))
        self.assertTrue(api._is_transient_probe_error({"provider": "copilot", "available": False, "error": "读取 GitHub Copilot 凭据超时，请稍后重试"}))
        self.assertTrue(api._is_transient_probe_error({"provider": "venice", "available": False, "error": "nodename nor servname provided"}))

    def test_in_flight_probe_deduplicates_hung_provider_and_recovers_on_thread_error(self):
        gate = threading.Event()
        calls = 0

        def hung():
            nonlocal calls
            calls += 1
            gate.wait(timeout=1.0)
            return {"provider": "runninghub", "available": True, "observed_at": dt.datetime.now(dt.timezone.utc).isoformat().replace("+00:00", "Z")}

        f1, overdue1 = api._submit_probe("runninghub", hung)
        f2, overdue2 = api._submit_probe("runninghub", hung)
        self.assertIs(f1, f2)
        self.assertFalse(overdue1)
        self.assertFalse(overdue2)
        gate.set()
        self.assertTrue(f1.result(timeout=1.0)["available"])
        self.assertEqual(calls, 1)

        with patch.object(threading.Thread, "start", side_effect=RuntimeError("no threads")):
            f3, _ = api._submit_probe("deepseek", lambda: {"available": True})
            res = f3.result(timeout=1.0)
            self.assertFalse(res["available"])
            self.assertNotIn("deepseek", api._PROBE_IN_FLIGHT)

    def test_concurrent_quota_calls_do_not_share_mutable_claude_payload(self):
        shared = {"provider": "claude", "available": True, "observed_at": dt.datetime.now(dt.timezone.utc).isoformat().replace("+00:00", "Z")}
        with (
            patch.object(api, "_claude_payload", return_value=shared),
            patch.object(api, "_codex_probe_safe", return_value=None),
            patch.object(api, "_deepseek_payload", return_value=None),
            patch.object(api, "_venice_payload", return_value=None),
            patch.object(api, "_runninghub_payload", return_value=None),
            patch.object(api, "_cloudflare_payload", return_value=None),
            patch.object(api, "_google_payload", return_value=None),
            patch.object(api, "_gemini_payload", return_value=None),
            patch.object(api, "_google_flow_payload", return_value=None),
            patch.object(api, "_llm_api_payload", return_value=None),
            patch.object(api, "_copilot_payload", return_value=None),
            patch.object(api, "_grok_payload", return_value=None),
            patch.object(api, "_api_credits_payload", return_value={"contract": api.API_CREDIT_CONTRACT, "providers": {"claude": {"status": "ok", "balance": 10.0}}}),
        ):
            payload = api.quota_payload()
        self.assertNotIn("api_credit_v1", shared)
        self.assertIn("api_credit_v1", payload["providers"]["claude"])

    def test_google_and_gemini_widget_snapshots_strict_and_fail_closed(self):
        now = dt.datetime.now(dt.timezone.utc)
        fresh_obs = (now - dt.timedelta(seconds=20)).isoformat().replace("+00:00", "Z")
        stale_obs = (now - dt.timedelta(minutes=10)).isoformat().replace("+00:00", "Z")

        g_row = {
            "observed_at": fresh_obs,
            "quota_state": "live",
            "source": "agy /usage fallback",
            "daily_left": 1,
            "buckets": [{"bucket_id": "gemini-models-weekly", "remaining_percent": 90}],
            "quota_groups": [{"name": "Gemini Models", "remaining_percent": 90}],
        }
        with patch.object(api, "_widget_cache_provider", return_value=g_row):
            snap = api._google_widget_snapshot()
        self.assertIsNotNone(snap)
        self.assertTrue(snap["available"])
        self.assertEqual(snap["cache"]["status"], "widget-hit")

        # GoogleQuotaAuthError must fail closed and never mask with widget snapshot.
        with (
            patch.object(api, "has_google_oauth_creds", return_value=True),
            patch.object(api, "live_google_quota", side_effect=api.GoogleQuotaAuthError("HTTP 403")),
            patch.object(api, "_widget_cache_provider", return_value=g_row),
        ):
            self.assertFalse(api._google_payload()["available"])

        # Non-auth GoogleQuotaError or degraded quota_state can reuse fresh live widget snapshot.
        with (
            patch.object(api, "has_google_oauth_creds", return_value=True),
            patch.object(api, "live_google_quota", side_effect=api.GoogleQuotaError("timed out")),
            patch.object(api, "_widget_cache_provider", return_value=g_row),
        ):
            self.assertTrue(api._google_payload()["available"])

        with patch.object(api, "_widget_cache_provider", return_value={**g_row, "observed_at": stale_obs}):
            self.assertIsNone(api._google_widget_snapshot())

        gem_row = {
            "observed_at": fresh_obs,
            "available": True,
            "subscription_status": "active",
            "left": 99,
            "source": "gemini.google.com/usage RPC jSf9Qc",
            "buckets": [{"remaining_percent": 99}],
        }
        with patch.object(api, "_widget_cache_provider", return_value=gem_row):
            gsnap = api._gemini_widget_snapshot()
        self.assertIsNotNone(gsnap)
        self.assertEqual(gsnap["cache"]["status"], "widget-hit")

        # Unverified / non-active Gemini widget cache must fail closed.
        with patch.object(api, "_widget_cache_provider", return_value={**gem_row, "subscription_status": "free"}):
            self.assertIsNone(api._gemini_widget_snapshot())

        # Genuine sign-out (gemini_session_missing) must NOT mask with widget snapshot.
        with (
            patch.object(api, "gemini_app_cookie_status", return_value=(False, "gemini_session_missing", "No Google cookies")),
            patch.object(api, "_widget_cache_provider", return_value=gem_row),
        ):
            res = api._gemini_payload()
            self.assertFalse(res["available"])
            self.assertEqual(res["error_code"], "gemini_session_missing")

        # Local macOS TCC permission error CAN reuse fresh verified widget snapshot.
        with (
            patch.object(api, "gemini_app_cookie_status", return_value=(False, "chrome_cookie_permission_denied", "authorization denied")),
            patch.object(api, "_widget_cache_provider", return_value=gem_row),
        ):
            res = api._gemini_payload()
            self.assertTrue(res["available"])
            self.assertEqual(res["cache"]["status"], "widget-hit")

    def test_copilot_lookup_timeout_raises_transient_quota_error(self):
        with (
            patch.dict("os.environ", {}, clear=True),
            patch.object(providers, "_copilot_token_from_keychain", side_effect=subprocess.TimeoutExpired("security", 3)),
            patch.object(providers, "_copilot_token_from_gh", return_value=None),
        ):
            with self.assertRaises(providers.CopilotQuotaError) as ctx:
                providers.load_copilot_github_token()
            self.assertNotIsInstance(ctx.exception, providers.CopilotAuthError)
            self.assertIn("timed out", str(ctx.exception).lower())

    def test_live_gemini_app_usage_force_bypasses_cache(self):
        cached = {"available": True, "summary": {"remaining_percent": 50}}
        fresh = {"available": True, "summary": {"remaining_percent": 99}}
        with (
            patch.object(providers, "_load_gemini_app_usage_cache", return_value=(cached, 10)) as load_cache,
            patch.object(providers, "_live_gemini_app_usage", return_value=fresh) as live_fn,
            patch.object(providers, "_guard_gemini_entitlement", side_effect=lambda d: d),
        ):
            _, data = providers.live_gemini_app_usage(force=True)
        load_cache.assert_not_called()
        live_fn.assert_called_once()
        self.assertEqual(data["summary"]["remaining_percent"], 99)

    def test_gemini_cookie_permission_denied_is_typed_not_missing_login(self):
        with (
            patch.object(
                api,
                "gemini_app_cookie_status",
                return_value=(False, "chrome_cookie_permission_denied", "Cannot read Chrome cookies: authorization denied"),
            ),
            patch.object(api, "_gemini_widget_snapshot", return_value=None),
        ):
            payload = api._gemini_payload()
        self.assertFalse(payload["available"])
        self.assertEqual(payload["error_code"], "chrome_cookie_permission_denied")
        self.assertIn("authorization denied", payload["error"])

    def test_write_json_swallows_broken_pipe(self):
        handler = object.__new__(api.Handler)
        handler.send_response = lambda *a, **k: None
        handler.send_header = lambda *a, **k: None
        handler.end_headers = lambda: None
        handler.wfile = io.BytesIO()
        with patch.object(handler.wfile, "write", side_effect=BrokenPipeError("client gone")):
            api.Handler._write_json(handler, {"ok": True})

"""Unit tests for Google Flow real-time credit collector, API endpoint, and widget row."""
from __future__ import annotations

from datetime import datetime, timezone
import unittest
from unittest import mock

from ai_limit import api_server, google_flow
from test_widget_layout import menubar

NOW = datetime(2026, 11, 30, 2, 45, 0, tzinfo=timezone.utc)


class GoogleFlowParserTests(unittest.TestCase):
    def test_parses_ultra_subscription_credits_and_exact_reset(self):
        parsed = [[25026, 2, 3, 3, None, 25026, [1798226963, 271000000]]]
        result = google_flow.parse_flow_credits_rpc(parsed)
        self.assertEqual(result["balance_total"], 25026)
        self.assertEqual(result["subscription_credits"], 25026)
        self.assertEqual(result["top_up_credits"], 0)
        self.assertIsNone(result["monthly_allowance"])
        self.assertIsNone(result["daily_remaining"])
        self.assertEqual(result["plan"], "Ultra")
        self.assertEqual(result["paygate_tier"], "PAYGATE_TIER_TWO")
        self.assertEqual(result["credit_mode"], "subscription")
        self.assertEqual(result["reset_at"], "2026-12-25T19:29:23Z")
        self.assertEqual(result["reset_time"], "2026-12-25T19:29:23Z")

    def test_parses_daily_mode_and_top_up_credits(self):
        parsed = [[150, 5, 8, 1, 100, 50, [1798226963, 0]]]
        result = google_flow.parse_flow_credits_rpc(parsed)
        self.assertEqual(result["balance_total"], 150)
        self.assertEqual(result["subscription_credits"], 50)
        self.assertEqual(result["top_up_credits"], 100)
        self.assertEqual(result["credit_mode"], "daily")
        self.assertEqual(result["plan"], "Free")

    def test_rejects_malformed_or_out_of_range_payloads(self):
        for bad in (
            None,
            [],
            [[100, 2]],
            [[True, 2, 3, 3, None, 100, None]],
            [[-1, 2, 3, 3, None, 100, None]],
            [[100, 2, 3, 3, -5, 100, None]],
            [[100, 2, 3, 3, None, 100, ["bad"]]],
            [[100, 2, 3, 3, None, 100, [0, 0]]],
        ):
            with self.subTest(bad=bad):
                with self.assertRaises(google_flow.GoogleFlowError):
                    google_flow.parse_flow_credits_rpc(bad)


class GoogleFlowApiTests(unittest.TestCase):
    def test_api_payload_success_and_missing_session(self):
        sample = google_flow.parse_flow_credits_rpc([[25026, 2, 3, 3, None, 25026, [1798226963, 271000000]]])
        sample["browser_profile"] = "Chrome/Default"
        with mock.patch.object(api_server, "has_google_flow_cookies", return_value=True), \
                mock.patch.object(api_server, "live_google_flow_credits", return_value=(NOW, sample)):
            payload = api_server._google_flow_payload()
        self.assertTrue(payload["available"])
        self.assertEqual(payload["provider"], "google_flow")
        self.assertEqual(payload["balance_total"], 25026)
        self.assertEqual(payload["reset_at"], "2026-12-25T19:29:23Z")
        self.assertIsNone(payload["monthly_allowance"])

        with mock.patch.object(api_server, "has_google_flow_cookies", return_value=False):
            self.assertIsNone(api_server._google_flow_payload())
            missing = api_server._google_flow_payload(require_session=True)
            self.assertFalse(missing["available"])

        with mock.patch.object(api_server, "has_google_flow_cookies", return_value=True), \
                mock.patch.object(api_server, "live_google_flow_credits", side_effect=google_flow.GoogleFlowAuthError("sign-in required")):
            err = api_server._google_flow_payload()
            self.assertFalse(err["available"])
            self.assertIn("sign-in", err["error"])


class GoogleFlowWidgetTests(unittest.TestCase):
    def test_widget_groups_google_flow_inside_google_card_with_inline_reset(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "services": ["google", "google_flow"]}
        app._claude = app._codex = app._deepseek = app._venice = app._cloudflare = None
        app._runninghub = app._gemini = app._copilot = app._grok = app._api_credits_v1 = None
        app._google = None
        app._google_flow = {
            "balance_total": 25026,
            "subscription_credits": 25026,
            "top_up_credits": 0,
            "reset_at": "2099-12-25T19:29:23Z",
        }
        rows = app._widget_detail_rows()
        grouped, _ = app._widget_detail_columns(rows, 1, 400)
        blocks = [block for col in grouped for block in col]
        self.assertEqual([b[0]["name"] for b in blocks], ["Google"])
        self.assertIn("Google Flow", [r["name"] for r in blocks[0] if r.get("type") == "subsection"])
        flow_row = next(r for r in blocks[0] if str(r.get("name", "")).startswith("Flow 点数 · "))
        self.assertEqual(flow_row["value"], "25,026")
        self.assertIn("2099-12-", flow_row["name"])

    def test_widget_shows_google_flow_error_status_instead_of_hiding(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "services": ["google_flow"]}
        app._claude = app._codex = app._deepseek = app._venice = app._cloudflare = None
        app._runninghub = app._google = app._gemini = app._copilot = app._grok = app._api_credits_v1 = None
        app._google_flow = {"error": "cannot read Chrome cookies: authorization denied"}
        rows = app._widget_detail_rows()
        meta = [r for r in rows if r.get("kind") == "metadata"]
        self.assertEqual(meta[0]["value"], "无法访问浏览器钥匙串")

    def test_widget_ignores_corrupted_or_bool_google_flow_cache(self):
        for bad in ("corrupted-string", ["bad"], {"balance_total": True}, {"balance_total": -5}):
            with self.subTest(bad=bad):
                app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
                app._state = {"lang": "zh", "services": ["google_flow"]}
                app._claude = app._codex = app._deepseek = app._venice = app._cloudflare = None
                app._runninghub = app._google = app._gemini = app._copilot = app._grok = app._api_credits_v1 = None
                app._google_flow = bad
                self.assertEqual(app._widget_detail_rows(), [])

    def test_redirect_guard_and_api_unexpected_error_degrade_cleanly(self):
        handler = google_flow._SameOriginRedirect()
        with self.assertRaises(google_flow.GoogleFlowAuthError):
            handler.redirect_request(None, None, 302, "Found", {}, "https://accounts.google.com/ServiceLogin")

        with mock.patch.object(api_server, "has_google_flow_cookies", return_value=True), \
                mock.patch.object(api_server, "live_google_flow_credits", side_effect=RuntimeError("boom")):
            payload = api_server._google_flow_payload(require_session=True)
        self.assertFalse(payload["available"])
        self.assertIn("boom", payload["error"])

    def test_multi_profile_timeout_uses_shared_deadline(self):
        google_flow.clear_google_flow_cache()
        calls = []

        def fake_fetch(_jar, deadline):
            calls.append(deadline)
            raise google_flow.GoogleFlowAuthError("not signed in")

        # Simulate clock passing deadline after first profile.
        ticks = [100.0, 100.0, 100.1, 106.0]
        with mock.patch.object(google_flow, "_candidate_cookie_files", return_value=[("P1", "/a"), ("P2", "/b")]), \
                mock.patch.object(google_flow.time, "monotonic", side_effect=ticks), \
                mock.patch("browser_cookie3.chrome", return_value=[]), \
                mock.patch.object(google_flow, "_fetch_with_jar", side_effect=fake_fetch):
            with self.assertRaises(google_flow.GoogleFlowError):
                google_flow.live_google_flow_credits(timeout=5, force=True)
        self.assertEqual(len(calls), 1)

    def test_passive_login_redirect_allows_google_sso_get_only_and_blocks_post_and_other_hosts(self):
        import urllib.request
        handler = google_flow._PassiveLoginRedirect()
        get_req = urllib.request.Request("https://flow.google.com/", method="GET")
        r1 = handler.redirect_request(
            get_req, None, 302, "Found", {},
            "https://accounts.google.com/ServiceLogin?passive=true&continue=https%3A%2F%2Fflow.google.com%2F",
        )
        self.assertIn("accounts.google.com/ServiceLogin", r1.full_url)
        r2 = handler.redirect_request(
            get_req, None, 302, "Found", {},
            "https://flow.google.com/accounts/SetOSID?osidt=abc",
        )
        self.assertIn("flow.google.com/accounts/SetOSID", r2.full_url)

        post_req = urllib.request.Request("https://flow.google.com/rpc", data=b"x=1", method="POST")
        with self.assertRaises(google_flow.GoogleFlowAuthError):
            handler.redirect_request(post_req, None, 302, "Found", {}, "https://accounts.google.com/ServiceLogin")
        for blocked in (
            "https://accounts.google.com/v3/signin/identifier",
            "https://accounts.google.com/ServiceLogin/../v3/signin/identifier",
            "https://accounts.google.com/ServiceLogin/%2e%2e/Logout",
            "https://evil.example/ServiceLogin",
            "http://accounts.google.com/ServiceLogin",
        ):
            with self.subTest(blocked=blocked):
                with self.assertRaises(google_flow.GoogleFlowAuthError):
                    handler.redirect_request(get_req, None, 302, "Found", {}, blocked)

    def test_profile_diagnostics_recorded_on_fallback_and_failure(self):
        google_flow.clear_google_flow_cache()
        sample = google_flow.parse_flow_credits_rpc([[11694, 2, 3, 3, None, 11694, [1798226963, 0]]])
        calls = {"n": 0}

        def fake_fetch(_jar, _deadline):
            calls["n"] += 1
            if calls["n"] == 1:
                raise google_flow.GoogleFlowAuthError("Google Flow sign-in required")
            return dict(sample)

        with mock.patch.object(
            google_flow, "_candidate_cookie_files",
            return_value=[("Chrome/Default", "/a"), ("Chrome Canary/Default", "/b")],
        ), mock.patch("browser_cookie3.chrome", return_value=[]), \
                mock.patch.object(google_flow, "_fetch_with_jar", side_effect=fake_fetch):
            _ts, data = google_flow.live_google_flow_credits(timeout=5, force=True)
        self.assertEqual(data["browser_profile"], "Chrome Canary/Default")
        self.assertEqual(
            data["profile_diagnostics"],
            [
                {"profile": "Chrome/Default", "status": "skipped", "reason": "sign_in_required"},
                {"profile": "Chrome Canary/Default", "status": "ok", "reason": "ok"},
            ],
        )

    def test_api_prefers_widget_bridge_when_preferred_profile_denied_by_tcc(self):
        canary_data = {
            **google_flow.parse_flow_credits_rpc([[11694, 2, 3, 3, None, 11694, [1798226963, 0]]]),
            "browser_profile": "Chrome Canary/Default",
            "profile_diagnostics": [
                {"profile": "Chrome/Default", "status": "skipped", "reason": "cookie_access_denied"},
                {"profile": "Chrome Canary/Default", "status": "ok", "reason": "ok"},
            ],
        }
        now_iso = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
        widget_row = {
            **google_flow.parse_flow_credits_rpc([[11694, 2, 3, 3, None, 11694, [1798226963, 0]]]),
            "browser_profile": "Chrome/Default",
            "profile_diagnostics": [{"profile": "Chrome/Default", "status": "ok", "reason": "ok"}],
            "observed_at": now_iso,
        }
        with mock.patch.object(api_server, "has_google_flow_cookies", return_value=True), \
                mock.patch.object(api_server, "live_google_flow_credits", return_value=(NOW, canary_data)), \
                mock.patch.object(api_server, "_widget_cache_provider", return_value=widget_row):
            payload = api_server._google_flow_payload()
        self.assertTrue(payload["available"])
        self.assertEqual(payload["browser_profile"], "Chrome/Default")
        self.assertEqual(payload["cache"]["status"], "widget-hit")


if __name__ == "__main__":
    unittest.main()

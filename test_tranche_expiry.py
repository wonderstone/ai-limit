"""Tests for multi-tranche overlapping expiry summary and UI split display."""

import datetime as dt
import importlib.util
import pathlib
import sys
import types
import unittest

from ai_limit import api_credits, api_server


def _load_menubar():
    path = pathlib.Path(__file__).resolve().parent / "menubar" / "ai-limit-app.py"
    fake_rumps = types.ModuleType("rumps")
    fake_rumps.App = object
    fake_rumps.timer = lambda *a, **k: (lambda fn: fn)
    fake_rumps.MenuItem = object
    fake_appkit = types.ModuleType("AppKit")
    prev_r = sys.modules.get("rumps")
    prev_a = sys.modules.get("AppKit")
    sys.modules["rumps"] = fake_rumps
    sys.modules["AppKit"] = fake_appkit
    try:
        spec = importlib.util.spec_from_file_location("ai_limit_menubar_tranche_test", path)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod
    finally:
        if prev_r is None:
            sys.modules.pop("rumps", None)
        else:
            sys.modules["rumps"] = prev_r
        if prev_a is None:
            sys.modules.pop("AppKit", None)
        else:
            sys.modules["AppKit"] = prev_a


class TrancheExpiryTests(unittest.TestCase):
    def test_overlapping_claude_tranches_fifo_and_urgency(self):
        now = dt.datetime(2026, 12, 10, 2, 30, tzinfo=dt.timezone.utc)
        now_ts = now.timestamp()
        grants = [
            {
                "name": "API credit (Ultra)",
                "granted": 200.0,
                "remaining": 45.46,
                "expires_at": "2026-12-11T00:00:00Z",
                "expired": False,
                "spendable": True,
            },
            {
                "name": "API credit (Ultra)",
                "granted": 200.0,
                "remaining": 200.0,
                "expires_at": "2027-01-11T00:00:00Z",
                "expired": False,
                "spendable": True,
            },
        ]
        summary = api_credits.summarize_next_expiring_tranche(grants, now_epoch=now_ts)
        self.assertIsNotNone(summary)
        self.assertEqual(summary["remaining"], 45.46)
        self.assertEqual(summary["granted"], 200.0)
        self.assertEqual(summary["expires_at"], "2026-12-11T00:00:00Z")
        self.assertEqual(summary["hours_to_expire"], 21.5)
        self.assertEqual(summary["overlap_count"], 2)
        self.assertEqual(summary["urgency"], "red")

        # 36h -> yellow
        yellow = api_credits.summarize_next_expiring_tranche(
            grants, now_epoch=(now - dt.timedelta(hours=14.5)).timestamp()
        )
        self.assertEqual(yellow["urgency"], "yellow")

        # 72h -> normal
        normal = api_credits.summarize_next_expiring_tranche(
            grants, now_epoch=(now - dt.timedelta(hours=50.5)).timestamp()
        )
        self.assertEqual(normal["urgency"], "normal")

    def test_claude_legacy_keeps_balance_and_adds_next_expiring_tranche(self):
        future1 = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=18)).isoformat().replace("+00:00", "Z")
        future2 = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(days=30)).isoformat().replace("+00:00", "Z")
        rec = {
            "status": "ok",
            "currency": "USD",
            "total": 245.47,
            "organization_identity": {"id": "org-1", "name": "Test"},
            "source": "platform.claude.com",
            "observed_at": dt.datetime.now(dt.timezone.utc).isoformat().replace("+00:00", "Z"),
            "grants": [
                {"name": "Ultra", "granted": 200.0, "remaining": 45.46, "expires_at": future1, "expired": False, "spendable": True},
                {"name": "Ultra", "granted": 200.0, "remaining": 200.0, "expires_at": future2, "expired": False, "spendable": True},
            ],
        }
        legacy = api_credits.claude_api_credit_legacy(rec)
        self.assertEqual(legacy["balance"], 245.47)
        self.assertEqual(legacy["granted"], 400.0)
        self.assertEqual(legacy["expires_at"], future1)
        nxt = legacy["next_expiring_tranche"]
        self.assertEqual(nxt["remaining"], 45.46)
        self.assertEqual(nxt["overlap_count"], 2)
        self.assertEqual(nxt["urgency"], "red")

    def test_runninghub_and_google_flow_next_expiring_tranche(self):
        exp1 = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=30)).isoformat().replace("+00:00", "Z")
        exp2 = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(days=20)).isoformat().replace("+00:00", "Z")
        rh = api_server._runninghub_next_expiring_tranche({
            "point_batches": [
                {"remaining": 500, "granted": 1000, "expires_at": exp1},
                {"remaining": 300, "granted": 500, "expires_at": exp1},
                {"remaining": 4000, "granted": 5000, "expires_at": exp2},
            ]
        })
        self.assertEqual(rh["remaining"], 800.0)
        self.assertEqual(rh["granted"], 1500.0)
        self.assertEqual(rh["overlap_count"], 3)
        self.assertEqual(rh["urgency"], "yellow")

        gf = api_server._google_flow_next_expiring_tranche({
            "subscription_credits": 15000,
            "monthly_allowance": 25000,
            "reset_at": exp1,
        })
        self.assertEqual(gf["remaining"], 15000.0)
        self.assertEqual(gf["granted"], 25000.0)
        self.assertEqual(gf["overlap_count"], 1)
        self.assertEqual(gf["urgency"], "yellow")

    def test_menubar_splits_overlapping_tranches_without_mixing_total_and_expiry(self):
        menubar = _load_menubar()
        now = dt.datetime(2026, 12, 10, 2, 30, tzinfo=dt.timezone.utc)
        grants = [
            {"remaining": 45.46, "granted": 200.0, "expires_at": "2026-12-11T00:00:00Z", "expired": False, "spendable": True},
            {"remaining": 200.0, "granted": 200.0, "expires_at": "2027-01-11T00:00:00Z", "expired": False, "spendable": True},
        ]
        rows = menubar._api_credit_balance_rows(
            "赠送余额", "Promotional", 245.46, "USD", grants, "zh", "#c4b5fd",
            now_epoch=now.timestamp(),
        )
        self.assertEqual(len(rows), 2)
        exp_label, exp_val, exp_color, exp_urg = rows[0]
        tot_label, tot_val, tot_color, tot_urg = rows[1]
        self.assertIn("即将到期", exp_label)
        self.assertEqual(exp_val, "$45.46")
        self.assertEqual(exp_color, "#fca5a5")
        self.assertEqual(exp_urg, "red")
        self.assertIn("含 2 批重叠", tot_label)
        self.assertNotIn("2026-12-11", tot_label)
        self.assertEqual(tot_val, "$245.46")
        self.assertEqual(tot_color, "#c4b5fd")
        self.assertIsNone(tot_urg)

    def test_edge_cases_purchased_grants_zero_sub_stale_fallback_and_compact_bar(self):
        # 1. Invalid/expired/zero/NaN/naive excluded cleanly
        now = dt.datetime(2026, 12, 10, 2, 30, tzinfo=dt.timezone.utc)
        now_ts = now.timestamp()
        bad_grants = [
            {"remaining": 0, "expires_at": "2026-12-11T00:00:00Z"},
            {"remaining": True, "expires_at": "2026-12-11T00:00:00Z"},
            {"remaining": float("nan"), "expires_at": "2026-12-11T00:00:00Z"},
            {"remaining": 50.0, "expires_at": "2026-12-11T00:00:00"},  # naive
            {"remaining": 50.0, "expires_at": "2026-12-09T00:00:00Z"},  # expired
            {"remaining": 50.0, "expires_at": "2026-12-11T00:00:00Z", "expired": True},
        ]
        self.assertIsNone(api_credits.summarize_next_expiring_tranche(bad_grants, now_epoch=now_ts))
        self.assertIsNone(api_credits.summarize_next_expiring_tranche(
            [{"remaining": 10, "expires_at": "2026-12-11T00:00:00Z"}], now_epoch=float("nan")
        ))

        # 2. Earlier purchased_grants must NOT be masked by distant promo grants in _spendable_view
        payload = {
            "status": "ok",
            "promotional_balance": 200.0,
            "purchased_balance": 50.0,
            "total": 250.0,
            "grants": [{"remaining": 200.0, "granted": 200.0, "expires_at": "2027-01-10T00:00:00Z"}],
            "purchased_grants": [{"remaining": 50.0, "granted": 50.0, "expires_at": "2026-12-10T12:30:00Z"}],
        }
        view = api_credits._spendable_view(payload, now_epoch=now_ts, status="ok", checked_at="2026-12-10T02:30:00Z", error_code=None)
        nxt = view["next_expiring_tranche"]
        self.assertEqual(nxt["remaining"], 50.0)
        self.assertEqual(nxt["overlap_count"], 2)
        self.assertEqual(nxt["urgency"], "red")

        # 3. Explicit subscription_credits == 0 in Google Flow must return None (not fall back to balance_total)
        self.assertIsNone(api_server._google_flow_next_expiring_tranche({
            "subscription_credits": 0,
            "balance_total": 5000,
            "top_up_credits": None,
            "reset_at": "2099-12-11T00:00:00Z",
        }))

        # 4. _stale_fallback recomputes next_expiring_tranche dynamically for runninghub & google_flow
        import time as _time
        past_exp = (dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=30)).isoformat().replace("+00:00", "Z")
        now_iso = dt.datetime.now(dt.timezone.utc).isoformat().replace("+00:00", "Z")
        with api_server._PROBE_LOCK:
            api_server._LAST_GOOD_PROVIDERS["google_flow"] = (
                _time.monotonic() - 10,
                {
                    "provider": "google_flow",
                    "available": True,
                    "observed_at": now_iso,
                    "subscription_credits": 1000,
                    "reset_at": past_exp,
                    "next_expiring_tranche": {"remaining": 1000.0, "hours_to_expire": 1.0, "urgency": "red"},
                },
            )
        try:
            fb = api_server._stale_fallback("google_flow", "aggregate_timeout", "timeout")
            self.assertIsNotNone(fb)
            self.assertIsNone(fb["next_expiring_tranche"])
        finally:
            with api_server._PROBE_LOCK:
                api_server._LAST_GOOD_PROVIDERS.pop("google_flow", None)

        # 5. _compact_bar_items must not report 0% on credit/expiry rows, while _widget_alert_rows includes red expiry
        menubar = _load_menubar()
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "zh", "services": ["claude"]}
        app._claude = {"7d_left": 90, "7d_reset": "2026-12-16T00:00:00Z", "weekly_models": []}
        app._codex = app._deepseek = app._venice = app._cloudflare = app._runninghub = None
        app._google = app._gemini = app._google_flow = app._copilot = app._grok = None
        future_10h = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(hours=10)).isoformat().replace("+00:00", "Z")
        future_30d = (dt.datetime.now(dt.timezone.utc) + dt.timedelta(days=30)).isoformat().replace("+00:00", "Z")
        app._api_credits_v1 = {
            "claude": {
                "status": "ok",
                "currency": "USD",
                "promotional_balance": 245.46,
                "purchased_balance": 0.0,
                "observed_at": now_iso,
                "grants": [
                    {"remaining": 45.46, "granted": 200.0, "expires_at": future_10h, "expired": False, "spendable": True},
                    {"remaining": 200.0, "granted": 200.0, "expires_at": future_30d, "expired": False, "spendable": True},
                ],
                "purchased_grants": [],
            }
        }
        compact = app._compact_bar_items()
        self.assertEqual(compact, [("AI", "OK", "text", False)])
        alerts = app._widget_alert_rows()
        self.assertTrue(any(a["provider"] == "CL" and a["value"] == "$45.46" for a in alerts), alerts)


if __name__ == "__main__":
    unittest.main()

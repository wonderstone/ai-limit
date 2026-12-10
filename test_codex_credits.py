"""Codex credit contract tests for app-server, web, and menu-bar handoff."""

from __future__ import annotations

import pathlib
import tempfile
import unittest
from unittest import mock

from ai_limit.providers import (
    _normalize_remote_rate_limits,
    _normalize_web_rate_limits,
)

from test_widget_layout import _Panel, menubar


def _remote_rate_limits(credits):
    return {
        "limitId": "codex",
        "primary": {"usedPercent": 10, "windowDurationMins": 300, "resetsAt": 123},
        "secondary": {"usedPercent": 20, "windowDurationMins": 10080, "resetsAt": 456},
        "credits": credits,
        "planType": "pro",
    }


def _web_usage(credits, reset_credits=None):
    return {
        "plan_type": "pro",
        "rate_limit": {
            "primary_window": {"used_percent": 10, "limit_window_seconds": 18_000, "reset_at": 123},
            "secondary_window": {"used_percent": 20, "limit_window_seconds": 604_800, "reset_at": 456},
        },
        "credits": credits,
        "rate_limit_reset_credits": reset_credits,
    }


class TestCodexCreditNormalization(unittest.TestCase):
    def test_app_server_uses_credits_snapshot_and_separates_reset_inventory(self):
        raw = _remote_rate_limits({"hasCredits": True, "unlimited": False, "balance": "2625"})
        raw["rateLimitResetCredits"] = {"availableCount": 0}
        normalized = _normalize_remote_rate_limits(
            raw,
        )

        self.assertEqual(normalized["credits"], {
            "has_credits": True,
            "unlimited": False,
            "balance": "2625",
        })
        self.assertEqual(normalized["rate_limit_reset_credits"], {"available_count": 0})

    def test_web_uses_snake_case_and_accepts_numeric_balance(self):
        normalized = _normalize_web_rate_limits(
            _web_usage(
                {"has_credits": True, "unlimited": False, "balance": 2625},
                {"available_count": 3},
            )
        )

        self.assertEqual(normalized["credits"], {
            "has_credits": True,
            "unlimited": False,
            "balance": 2625,
        })
        self.assertEqual(normalized["rate_limit_reset_credits"], {"available_count": 3})

    def test_web_accepts_nested_app_server_credit_shape(self):
        raw = _web_usage(None)
        raw["rateLimits"] = {
            "credits": {"hasCredits": True, "unlimited": False, "balance": "12.5"},
            "rateLimitResetCredits": {"availableCount": "2"},
        }

        normalized = _normalize_web_rate_limits(raw)

        self.assertEqual(normalized["credits"], {
            "has_credits": True,
            "unlimited": False,
            "balance": "12.5",
        })
        self.assertEqual(normalized["rate_limit_reset_credits"], {"available_count": 2})

    def test_missing_or_non_consumable_credit_snapshots_are_safe(self):
        self.assertIsNone(_normalize_remote_rate_limits(_remote_rate_limits(None))["credits"])
        self.assertIsNone(_normalize_web_rate_limits(_web_usage({}))["credits"])
        self.assertIs(
            _normalize_remote_rate_limits(
                _remote_rate_limits({"hasCredits": False, "unlimited": False, "balance": "0"})
            )["credits"]["has_credits"],
            False,
        )
        self.assertIs(
            _normalize_web_rate_limits(
                _web_usage({"has_credits": True, "unlimited": True, "balance": "999"})
            )["credits"]["unlimited"],
            True,
        )


class TestCodexCreditMenuBar(unittest.TestCase):
    def test_fetch_and_cache_keep_normalized_credits_and_reset_inventory_separate(self):
        rate_limits = _normalize_web_rate_limits(
            _web_usage(
                {"has_credits": True, "unlimited": False, "balance": "2625"},
                {"available_count": 0},
            )
        )
        with mock.patch.object(
            menubar,
            "resolve_codex_rate_limits",
            return_value=(None, rate_limits, "web", None),
        ):
            data = menubar._fetch_codex("en")

        self.assertEqual(data["credits"], rate_limits["credits"])
        self.assertEqual(data["rate_limit_reset_credits"], {"available_count": 0})

        with tempfile.TemporaryDirectory() as tmp_dir:
            cache_path = pathlib.Path(tmp_dir) / "menubar-cache.json"
            with mock.patch.object(menubar, "_CACHE_PATH", cache_path):
                menubar._save_cache(None, {"codex": data})
                _claude, cached = menubar._load_cache()

            self.assertEqual(cached["codex"]["credits"], data["credits"])
            self.assertEqual(cached["codex"]["rate_limit_reset_credits"], {"available_count": 0})

    def test_header_credit_summary_is_a_balance_not_a_quota_percent(self):
        self.assertEqual(menubar._codex_credit_summary(
            {"credits": {"has_credits": True, "unlimited": False, "balance": "2625"}},
            "en",
        ), "Codex credits 2,625")
        self.assertEqual(menubar._codex_credit_summary(
            {"credits": {"has_credits": True, "unlimited": False, "balance": 12.5}},
            "en",
        ), "Codex credits 12.5")
        self.assertEqual(menubar._codex_credit_summary(
            {"credits": {"has_credits": True, "unlimited": True, "balance": "999"}},
            "en",
        ), "Codex credits unlimited")
        self.assertIsNone(menubar._codex_credit_summary(
            {"credits": {"has_credits": False, "unlimited": False, "balance": "0"}},
            "en",
        ))

    def test_codex_section_receives_credit_summary_as_non_percent_row(self):
        app = menubar.AiLimitApp.__new__(menubar.AiLimitApp)
        app._state = {"lang": "en", "global": "7d", "services": list(menubar._SERVICES), "widget": True}
        app._codex = {"credits": {"has_credits": True, "unlimited": False, "balance": "2625"}}
        app._widget_panel = _Panel(width=760, height=900)
        app._widget_content = mock.MagicMock()
        app._claude = app._deepseek = app._google = app._gemini = app._copilot = app._grok = None

        rows = app._widget_detail_rows()

        credit = next(row for row in rows if row.get("kind") == "credit")
        self.assertEqual(credit["name"], "Credits")
        self.assertEqual(credit["value"], "2,625")
        self.assertNotIn("%", credit["value"])

    def test_codex_batches_and_remaining_balance_normalization_and_ui_split(self):
        import datetime as dt
        import gzip
        import http.client
        import json
        from ai_limit import api_server, providers

        now_dt = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
        exp1 = (now_dt + dt.timedelta(days=20)).isoformat().replace("+00:00", "Z")
        exp2 = (now_dt + dt.timedelta(days=40)).isoformat().replace("+00:00", "Z")
        exp3 = (now_dt + dt.timedelta(days=270)).isoformat().replace("+00:00", "Z")

        remaining_balance = {
            "balance": "35305.5262631676",
            "expiring_balance_details": [
                {
                    "amount_granted": "2625",
                    "amount_remaining": "2625.0",
                    "expiry_date": exp3,
                    "grant_type": "auto_recharge_credit",
                },
                {
                    "amount_granted": "62500",
                    "amount_remaining": "7680.5262631676",
                    "expiry_date": exp1,
                    "grant_type": "promotional_credit",
                },
                {
                    "amount_granted": "25000",
                    "amount_remaining": "25000.0",
                    "expiry_date": exp2,
                    "grant_type": "\x01\x02",  # control-char-only becomes omitted/None
                },
            ],
        }
        # 1. Batches sorted earliest-first and enriched onto credits
        norm = providers._normalize_codex_credits(
            {"has_credits": True, "unlimited": False, "balance": "35305.5262631676"},
            remaining_balance=remaining_balance,
        )
        self.assertEqual(len(norm["batches"]), 3)
        self.assertEqual(norm["batches"][0]["expires_at"], exp1)
        self.assertEqual(norm["batches"][0]["remaining"], 7680.526263)
        self.assertEqual(norm["batches"][0]["grant_type"], "promotional_credit")
        self.assertEqual(norm["batches"][1]["expires_at"], exp2)
        self.assertNotIn("grant_type", norm["batches"][1])
        self.assertEqual(norm["batches"][2]["expires_at"], exp3)
        self.assertEqual(norm["next_expiring_tranche"]["remaining"], 7680.53)
        self.assertEqual(norm["next_expiring_tranche"]["overlap_count"], 3)

        # 2. Invalid account_id rejected fail-closed without network call
        with mock.patch("urllib.request.urlopen") as m_open:
            self.assertIsNone(providers._fetch_codex_remaining_balance("c=1", "tok", "../evil", 5))
            m_open.assert_not_called()

        # 3. Gzip response handled cleanly; gzip bomb, truncated/corrupt gzip, and IncompleteRead fail closed
        gz_payload = gzip.compress(json.dumps(remaining_balance).encode("utf-8"))
        fake_resp = mock.MagicMock()
        fake_resp.__enter__.return_value = fake_resp
        fake_resp.read.return_value = gz_payload
        with mock.patch("urllib.request.urlopen", return_value=fake_resp):
            fetched = providers._fetch_codex_remaining_balance("c=1", "tok", "acct-123", 5)
        self.assertEqual(fetched["balance"], "35305.5262631676")

        bomb_gz = gzip.compress(b"A" * (providers._CODEX_REMAINING_BALANCE_MAX_BYTES + 1024))
        self.assertLess(len(bomb_gz), providers._CODEX_REMAINING_BALANCE_MAX_BYTES)
        fake_resp.read.return_value = bomb_gz
        with mock.patch("urllib.request.urlopen", return_value=fake_resp):
            self.assertIsNone(providers._fetch_codex_remaining_balance("c=1", "tok", "acct-123", 5))

        fake_resp.read.return_value = gz_payload[:12]  # truncated gzip -> EOFError
        with mock.patch("urllib.request.urlopen", return_value=fake_resp):
            self.assertIsNone(providers._fetch_codex_remaining_balance("c=1", "tok", "acct-123", 5))

        fake_resp.read.return_value = b"\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\x03\xff\xff\xff\xff"  # corrupt deflate -> zlib.error
        with mock.patch("urllib.request.urlopen", return_value=fake_resp):
            self.assertIsNone(providers._fetch_codex_remaining_balance("c=1", "tok", "acct-123", 5))

        fake_resp.read.side_effect = http.client.IncompleteRead(b"partial")
        with mock.patch("urllib.request.urlopen", return_value=fake_resp):
            self.assertIsNone(providers._fetch_codex_remaining_balance("c=1", "tok", "acct-123", 5))

        # 4. _codex_web_usage_with stays non-fatal when remaining_balance fails
        usage_body = json.dumps(_web_usage({"has_credits": True, "unlimited": False, "balance": "35305.53"})).encode()
        usage_resp = mock.MagicMock()
        usage_resp.__enter__.return_value = usage_resp
        usage_resp.read.return_value = usage_body
        with mock.patch.object(providers, "_get_chatgpt_session", return_value=("tok", "acct-123")), \
             mock.patch("urllib.request.urlopen", return_value=usage_resp), \
             mock.patch.object(providers, "_fetch_codex_remaining_balance", return_value=None):
            _ts, data = providers._codex_web_usage_with([("a", "b")], 5)
        self.assertEqual(data["credits"]["balance"], "35305.53")
        self.assertNotIn("batches", data["credits"])

        # 5. api_server exposes top-level next_expiring_tranche and refreshes dynamically without mutating cached dict
        rl = _normalize_web_rate_limits(_web_usage({"has_credits": True, "unlimited": False, "balance": "35305.53"}))
        rl["credits"] = norm
        payload = api_server._codex_rate_limits_payload(
            observed_at=now_dt,
            rate_limits=rl,
            source="web",
            allow_app_server=False,
            fallback_reason=None,
            cache_status="miss",
        )
        self.assertEqual(payload["next_expiring_tranche"]["remaining"], 7680.53)
        self.assertEqual(payload["next_expiring_tranche"]["overlap_count"], 3)
        orig_credits_id = id(payload["credits"])
        refreshed = api_server._refresh_codex_tranche(payload)
        self.assertNotEqual(id(refreshed["credits"]), orig_credits_id)
        self.assertEqual(refreshed["next_expiring_tranche"]["overlap_count"], 3)

        # 6. Menubar splits overlapping Codex credits cleanly and triggers red urgency <= 24h
        exp1_ts = dt.datetime.fromisoformat(exp1.replace("Z", "+00:00")).timestamp()
        rows_normal = menubar._codex_credit_rows({"credits": norm}, "zh", now_epoch=exp1_ts - 20 * 86400)
        self.assertEqual(len(rows_normal), 2)
        self.assertIn("即将到期积分", rows_normal[0][0])
        self.assertEqual(rows_normal[0][1], "7,680.53")
        self.assertIsNone(rows_normal[0][3])
        self.assertIn("含 3 批重叠", rows_normal[1][0])
        self.assertEqual(rows_normal[1][1], "35,305.53")

        rows_urgent = menubar._codex_credit_rows({"credits": norm}, "zh", now_epoch=exp1_ts - 12 * 3600)
        self.assertEqual(rows_urgent[0][0], "即将到期积分 · 12h内到期")
        self.assertEqual(rows_urgent[0][2], "#fca5a5")
        self.assertEqual(rows_urgent[0][3], "red")

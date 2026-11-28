import json
import os
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import patch
from ai_limit import api_credits, page_readings as pages, providers


class PublicReadings(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        env = patch.dict(os.environ, {"XDG_CONFIG_HOME": tmp.name})
        env.start()
        self.addCleanup(env.stop)
        root = pages.directory()
        root.mkdir()
        (root / "grok-chrome-profile").write_text("Profile 1")
        cfg = root / "api-credit-profiles.json"
        cfg.write_text(json.dumps({"openai": {"profile": "Chrome/Default", "organization_id": "org-test",
                                               "organization_name": "Example"}}))
        path = patch.object(api_credits, "PROFILE_CONFIG_PATH", cfg)
        path.start()
        self.addCleanup(path.stop)
        self.now = datetime.now(timezone.utc)

    def reading(self, provider, **fields):
        return dict(format=pages.FORMAT, provider=provider, account="Example", source=pages.SOURCES[provider],
                    observed_at=(self.now - timedelta(minutes=10)).isoformat(), **fields)

    def test_openai_refresh_preserves_page_time_and_total(self):
        row = self.reading("openai", currency="USD", total=0.0, next_expiry="2027-04-01")
        pages.save(row)
        for force in (True, False):
            record = api_credits.live_api_credit_balances(force=force)["openai"]
            self.assertEqual((record["status"], record["observed_at"], record["total"]), ("stale", row["observed_at"], 0))
            self.assertIsNone(record["purchased_balance"])
            self.assertIsNone(record["promotional_balance"])
            self.assertEqual(record["next_expiry"], "2027-04-01")
        with self.assertRaises(ValueError):
            pages.save(dict(row, account="Other"))

    def test_grok_week_and_profile_must_match(self):
        row = self.reading("grok", used_percent=24, reset_time=(self.now + timedelta(days=2)).isoformat())
        with patch.object(providers, "_load_grok_cookies", side_effect=AssertionError):
            pages.save(row)
            obs, value = providers.live_grok_usage()
            self.assertEqual(obs.isoformat(), row["observed_at"])
            self.assertEqual(value["summary"]["remaining_percent"], 76)
            from test_widget_layout import menubar
            with patch.object(menubar, "live_grok_usage", return_value=(obs, value)):
                widget = menubar._fetch_grok("en")
            self.assertEqual(widget["reset"], row["reset_time"])
            self.assertEqual(widget["page_observed_at"], row["observed_at"])
            (pages.directory() / "grok-chrome-profile").write_text("Default")
            with self.assertRaises(providers.GrokUsageError):
                providers.live_grok_usage()

    def test_expired_or_invalid_does_not_become_live(self):
        row = self.reading("grok", used_percent=24, reset_time=(self.now - timedelta(seconds=1)).isoformat())
        pages.save(row)
        with self.assertRaises(ValueError):
            pages.grok_snapshot()
        with self.assertRaises(ValueError):
            pages.save(dict(row, used_percent=101))
        with self.assertRaises(ValueError):
            pages.save(dict(row, source="https://example.org"))

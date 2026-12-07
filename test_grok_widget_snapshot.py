import datetime as dt
import unittest
from unittest.mock import patch

from ai_limit import api_server as api


class GrokWidgetSnapshotTests(unittest.TestCase):
    def test_api_reader_consumes_only_valid_profile_bound_observation(self):
        now = dt.datetime.now(dt.timezone.utc)
        row = dict(
            profile="Profile 1",
            window="weekly",
            left=70,
            source="grok.com GrokBuildBilling/GetGrokCreditsConfig",
            observed_at=(now - dt.timedelta(seconds=30)).isoformat().replace("+00:00", "Z"),
            reset=(now + dt.timedelta(hours=5)).isoformat().replace("+00:00", "Z"),
            products=[{"product": "product_10", "display_name": "Other", "used_percent": 17.0}],
        )
        for code in ("grok_profile_unavailable", "keychain_locked", "browser_key_unavailable"):
            error = api.GrokAuthError(f"err:{code}")
            error.error_code = code
            with patch.object(api, "live_grok_usage", side_effect=error), patch.object(
                api, "grok_widget_profile", return_value="Profile 1"
            ), patch.object(api, "_widget_cache_provider", return_value=row):
                value = api._grok_payload()
                self.assertTrue(value["available"], code)
                self.assertEqual(value["remaining_percent"], 70)
                self.assertEqual(value["used_percent"], 30)
                self.assertEqual(value["cache"]["status"], "widget-hit")
                self.assertEqual(len(value["products"]), 1)

        error = api.GrokAuthError("profile unavailable")
        error.error_code = "grok_profile_unavailable"
        with patch.object(api, "live_grok_usage", side_effect=error), patch.object(
            api, "grok_widget_profile", return_value="Profile 1"
        ):
            cases = [
                ({}, True),
                ({"left": 0}, True),
                ({"observed_at": None}, False),
                ({"observed_at": (now - dt.timedelta(minutes=6)).isoformat()}, False),
                ({"observed_at": (now + dt.timedelta(minutes=1)).isoformat()}, False),
                ({"profile": "Other"}, False),
                ({"reset": now.isoformat()}, False),
                ({"stale_reason": "keychain_locked"}, False),
                ({"page_observed_at": now.isoformat()}, False),
                ({"left": True}, False),
                ({"source": "other"}, False),
            ]
            for changes, ok in cases:
                with self.subTest(changes=changes), patch.object(
                    api, "_widget_cache_provider", return_value={**row, **changes}
                ):
                    value = api._grok_payload()
                    self.assertEqual(value["available"], ok)
                    if ok:
                        self.assertEqual(value["remaining_percent"], changes.get("left", 70))
                        self.assertEqual(value["observed_at"], row["observed_at"])
                        self.assertEqual(value["reset_time"], row["reset"])

    def test_unpinned_profile_or_unrecognized_error_does_not_use_widget_cache(self):
        now = dt.datetime.now(dt.timezone.utc)
        row = dict(
            profile="Profile 1",
            window="weekly",
            left=70,
            source="grok.com GrokBuildBilling/GetGrokCreditsConfig",
            observed_at=(now - dt.timedelta(seconds=30)).isoformat().replace("+00:00", "Z"),
            reset=(now + dt.timedelta(hours=5)).isoformat().replace("+00:00", "Z"),
        )
        error = api.GrokAuthError("profile unavailable")
        error.error_code = "grok_profile_unavailable"
        with patch.object(api, "live_grok_usage", side_effect=error), patch.object(
            api, "grok_widget_profile", return_value=None
        ), patch.object(api, "_widget_cache_provider", return_value=row):
            self.assertFalse(api._grok_payload()["available"])

        generic = api.GrokAuthError("signed out")
        with patch.object(api, "live_grok_usage", side_effect=generic), patch.object(
            api, "grok_widget_profile", return_value="Profile 1"
        ), patch.object(api, "_widget_cache_provider", return_value=row):
            self.assertFalse(api._grok_payload()["available"])

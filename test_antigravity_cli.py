import datetime
import unittest

from ai_limit.providers import _parse_antigravity_cli_usage_text, _antigravity_cli_usage_complete, _with_antigravity_view


class AntigravityCliUsageCompleteTests(unittest.TestCase):
    def test_accepts_complete_screen_with_quota_available_windows(self):
        transcript = """
        Models & Quota
        GEMINI MODELS
        Weekly Limit Remaining
        78.93%
        79% remaining · Refreshes in 138h 52m
        Five Hour Limit Remaining
        85.36%
        85% remaining · Refreshes in 58m
        CLAUDE AND GPT MODELS
        Weekly Limit Remaining
        100.00%
        Quota available
        Five Hour Limit Remaining
        100.00%
        Quota available
        """

        self.assertTrue(_antigravity_cli_usage_complete(transcript))

    def test_weekly_reset_includes_days_without_inventing_missing_times(self):
        transcript = """Models & Quota
GEMINI MODELS
Weekly Limit Remaining 72% Refreshes in 5d 12h 5m
Five Hour Limit Remaining 98% Refreshes in 3h 44m
CLAUDE AND GPT MODELS
Weekly Limit Remaining 100% Quota available
Five Hour Limit Remaining 100% Quota available"""
        now = datetime.datetime.now().astimezone()
        buckets = _parse_antigravity_cli_usage_text(transcript)["buckets"]
        reset = datetime.datetime.fromisoformat(buckets[0]["reset_time"])
        self.assertAlmostEqual((reset - now).total_seconds(), (5 * 24 + 12) * 3600 + 300, delta=2)
        self.assertIsNone(buckets[2]["reset_time"])

    def test_exhausted_week_with_an_unlabelled_disabled_five_hour_window(self):
        text = """Models & Quota
GEMINI MODELS
Weekly Limit Remaining 62.39% Refreshes in 5d 12h
Five Hour Limit Remaining 99.78% Refreshes in 4h 39m
CLAUDE AND GPT MODELS
Weekly Limit Remaining 0.00% Refreshes in 4d 14h
"""
        self.assertFalse(_antigravity_cli_usage_complete(text))
        text += "Disabled: You have hit your weekly limit, the 5-hour limit does not currently apply."
        self.assertTrue(_antigravity_cli_usage_complete(text))
        data = _parse_antigravity_cli_usage_text(text)
        weekly, five_hour = data["quota_groups"][1]["buckets"]
        self.assertFalse(weekly["disabled"])
        self.assertEqual(weekly["remaining_percent"], 0)
        self.assertTrue(weekly["reset_time"])
        self.assertTrue(five_hour["disabled"])
        self.assertIsNone(five_hour["remaining_percent"])
        self.assertEqual(data["quota_groups"][0]["buckets"][0]["remaining_percent"], 62)

    def test_rejects_partial_screen_missing_a_window(self):
        transcript = """
        Models & Quota
        GEMINI MODELS
        Weekly Limit Remaining
        79% remaining · Refreshes in 138h 52m
        Five Hour Limit Remaining
        85% remaining · Refreshes in 58m
        CLAUDE AND GPT MODELS
        Weekly Limit Remaining
        100.00%
        Quota available
        """

        self.assertFalse(_antigravity_cli_usage_complete(transcript))

    def test_unavailable_view_keeps_normal_quota_group_shape(self):
        data = _with_antigravity_view(
            {"source": "oauth", "summary": {}, "buckets": []},
            None,
            ["app unavailable", "agy /usage timed out"],
        )

        self.assertEqual(
            [group["display_name"] for group in data["quota_groups"]],
            ["Gemini Models", "Claude and GPT models"],
        )
        self.assertEqual(
            [[bucket["window"] for bucket in group["buckets"]] for group in data["quota_groups"]],
            [["weekly", "5h"], ["weekly", "5h"]],
        )
        self.assertTrue(all(bucket["remaining_percent"] is None for bucket in data["buckets"]))
        self.assertEqual(data["summary"]["quota_state"], "unavailable")
        self.assertEqual(data["summary"]["group_count"], 2)
        self.assertEqual(data["summary"]["bucket_count"], 4)


if __name__ == "__main__":
    unittest.main()

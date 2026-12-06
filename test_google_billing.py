import unittest
from unittest import mock

from ai_limit import api_credits, google_billing

ACCOUNT = "ABCDEF-GHIJKL-MNOPQR"


def applied_grant(grant_id, remaining, expiry, *, account=ACCOUNT, card_status=2, tier=2, granted_at=None):
    money = (
        [["NZD", 17, 800000000], remaining, "billingAccounts/" + account]
        if card_status == 2
        else [["USD", 10], None, "", 5, 2]
    )
    card = [None, [expiry], 0, card_status, "", None, money, grant_id, ""]
    if granted_at is not None:
        card.extend([None] * 7 + [[granted_at, 0]])
    return [19, tier, None, None, None, None, None, None, [1], card]


class GoogleBillingTests(unittest.TestCase):
    def test_only_bound_applied_unexpired_grants_contribute(self):
        rows = [
            applied_grant("current", ["NZD", 15, 400000000], 300, granted_at=200),
            applied_grant("partial", ["NZD", 0, 600000000], 400),
            applied_grant("expired", ["NZD", 17, 800000000], 99),
            # Real unclaimed Ro0AYc row: row[1] is still 2 (premium tier), card[3] == 1,
            # money[1] is None and money[2] is "".
            applied_grant("unclaimed", None, 300, card_status=1),
            applied_grant("standard_tier", ["NZD", 17, 800000000], 300, tier=1),
            applied_grant("other", ["NZD", 17, 800000000], 300, account="ZZZZZZ-GHIJKL-MNOPQR"),
        ]
        record = google_billing.normalize_developer_credits(rows, ACCOUNT, now=100)
        self.assertEqual(record["currency"], "NZD")
        self.assertEqual(record["promotional_balance"], 16.0)
        self.assertEqual([credit["expires_at"] for credit in record["grants"]],
                         ["1970-01-01T00:05:00+00:00", "1970-01-01T00:06:40+00:00"])
        self.assertEqual([credit["granted_at"] for credit in record["grants"]],
                         ["1970-01-01T00:03:20+00:00", None])

    def test_wrong_billing_account_and_invalid_money_fail_closed(self):
        with self.assertRaises(api_credits._CollectorError) as mismatch:
            google_billing.normalize_developer_credits(
                [applied_grant("other", ["NZD", 1], 300)], "ZZZZZZ-GHIJKL-MNOPQR", now=100)
        self.assertTrue(mismatch.exception.mismatch)
        with self.assertRaises(api_credits._CollectorError):
            google_billing.normalize_developer_credits(
                [applied_grant("invalid", ["USD", 1], 300)], ACCOUNT, now=100)

    def test_jspb_zero_and_null_money_fields_parse_and_fail_closed(self):
        rows = [
            applied_grant("spent", ["NZD"], 300),
            applied_grant("cents_only", ["NZD", None, 500000000], 400),
            applied_grant("whole_only", ["NZD", 10], 500),
            applied_grant("trailing_null", ["NZD", 2, None], 600),
        ]
        record = google_billing.normalize_developer_credits(rows, ACCOUNT, now=100)
        self.assertEqual(record["currency"], "NZD")
        self.assertAlmostEqual(record["promotional_balance"], 12.5)
        self.assertEqual([g["remaining"] for g in record["grants"]], [0.0, 0.5, 10.0, 2.0])

        all_spent = google_billing.normalize_developer_credits(
            [applied_grant("spent_only", ["NZD"], 300)], ACCOUNT, now=100
        )
        self.assertEqual(all_spent["currency"], "NZD")
        self.assertEqual(all_spent["promotional_balance"], 0.0)

        for bad in ([], ["NZD", True], ["NZD", -1], ["NZD", 0, 1_000_000_000], ["NZD", 1, 2, 3], [None, 1]):
            with self.subTest(bad=bad), self.assertRaises(api_credits._CollectorError):
                google_billing.normalize_developer_credits(
                    [applied_grant("bad", bad, 300)], ACCOUNT, now=100
                )

    def test_google_binding_needs_explicit_consent_and_prepay_is_unknown(self):
        def binding(allowed):
            return api_credits.AccountBinding("google", "Chrome/Default",
                                              organization_id=ACCOUNT, platform_session_allowed=allowed)
        with mock.patch.object(google_billing, "fetch_developer_credits", return_value={
            "promotional_balance": 17.8, "currency": "NZD", "grants": [],
        }) as fetch:
            denied = api_credits._collect_google(binding(False), 3, "now")
            self.assertEqual(denied["error_code"], "platform_session_permission_required")
            fetch.assert_not_called()
            record = api_credits._collect_google(binding(True), 3, "now")
        fetch.assert_called_once_with("Chrome/Default", ACCOUNT, 3)
        self.assertEqual(record["promotional_balance"], 17.8)
        self.assertIsNone(record["purchased_balance"])
        self.assertIsNone(record["total"])

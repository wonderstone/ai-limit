"""Read applied Google Developer Program credits for a bound billing account."""
from __future__ import annotations

import json
import re
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timezone

from ai_limit import providers
from ai_limit._credit_types import API_CREDIT_MAX_GRANTS, _CollectorError

ORIGIN = "https://me.developers.google.com"
BENEFITS_URL = ORIGIN + "/benefits"
RPC = "Ro0AYc"  # Read benefits. Redemption uses a different operation.
MAX_RESPONSE_BYTES = 2 * 1024 * 1024
_BILLING_ID = re.compile(r"(?:billingAccounts/)?([A-Za-z0-9]{6}(?:-[A-Za-z0-9]{6}){2})\Z")


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        raise _CollectorError("google_redirect_refused")


def _billing_id(value):
    match = _BILLING_ID.fullmatch(value) if isinstance(value, str) else None
    return match[1].upper() if match else None


def _money(value):
    if not isinstance(value, list) or not 1 <= len(value) <= 3:
        raise _CollectorError("google_credit_response_invalid")
    currency = value[0]
    units = 0 if len(value) < 2 or value[1] is None else value[1]
    nanos = 0 if len(value) < 3 or value[2] is None else value[2]
    if (not isinstance(currency, str) or not re.fullmatch(r"[A-Z]{3}", currency)
            or type(units) is not int or not 0 <= units <= 1_000_000_000
            or type(nanos) is not int or not 0 <= nanos < 1_000_000_000):
        raise _CollectorError("google_credit_response_invalid")
    return currency, units * 1_000_000_000 + nanos


def normalize_developer_credits(rows, billing_id, *, now):
    account = _billing_id(billing_id)
    if not account:
        raise _CollectorError("google_billing_binding_invalid", mismatch=True)
    if not isinstance(rows, list) or len(rows) > API_CREDIT_MAX_GRANTS:
        raise _CollectorError("google_credit_response_invalid")
    grants, seen = [], set()
    currency = None
    total_nanos = 0
    for row in rows:
        if not isinstance(row, list) or len(row) < 2:
            raise _CollectorError("google_credit_response_invalid")
        if row[0] != 19 or row[1] != 2:  # Only monthly Cloud credit benefits (premium tier).
            continue
        card = row[9] if len(row) > 9 else None
        if not isinstance(card, list) or len(card) <= 8 or type(card[3]) is not int:
            raise _CollectorError("google_credit_response_invalid")
        if card[3] != 2:  # 1 = unclaimed (empty billing account / null remaining), 2 = applied.
            continue
        money = card[6]
        if not isinstance(money, list) or len(money) < 3 or not _billing_id(money[2]):
            raise _CollectorError("google_credit_response_invalid")
        if _billing_id(money[2]) != account:
            continue
        expiry, grant_id = card[1], card[7]
        if (not isinstance(expiry, list) or not expiry or type(expiry[0]) is not int
                or not 0 < expiry[0] < 253402300800 or not isinstance(grant_id, str)
                or not 0 < len(grant_id) <= 128 or grant_id in seen):
            raise _CollectorError("google_credit_response_invalid")
        granted_at_raw = card[16] if len(card) > 16 else None
        granted_at = None
        if (isinstance(granted_at_raw, list) and granted_at_raw
                and type(granted_at_raw[0]) is int and 0 < granted_at_raw[0] < 253402300800):
            granted_at = datetime.fromtimestamp(granted_at_raw[0], timezone.utc).isoformat()
        granted_currency, granted = _money(money[0])
        remaining_currency, remaining = _money(money[1])
        if granted_currency != remaining_currency or (currency and currency != remaining_currency) or remaining > granted:
            raise _CollectorError("google_credit_response_invalid")
        currency = remaining_currency
        seen.add(grant_id)
        if expiry[0] <= now:
            continue
        total_nanos += remaining
        grants.append({
            "name": "Google Developer Program monthly Cloud credit",
            "program_id": "google_developer_program_monthly_cloud_credit",
            "granted": granted / 1_000_000_000,
            "remaining": remaining / 1_000_000_000,
            "expires_at": datetime.fromtimestamp(expiry[0], timezone.utc).isoformat(),
            "granted_at": granted_at,
        })
    if not seen:
        raise _CollectorError("google_credit_binding_unverified", mismatch=True)
    return {"currency": currency, "promotional_balance": total_nanos / 1_000_000_000, "grants": grants}


def fetch_developer_credits(profile, billing_id, timeout):
    import browser_cookie3

    matches = [p for label, p in providers._chromium_profile_cookie_files() if label == profile]
    if len(matches) != 1:
        raise _CollectorError("google_platform_profile_unavailable")
    try:
        jar = browser_cookie3.chrome(cookie_file=str(matches[0]), domain_name=".google.com")
    except Exception as exc:
        if providers._chrome_keychain_locked([exc]):
            raise _CollectorError("google_platform_auth_unavailable") from None
        raise _CollectorError("google_credit_cookie_unavailable") from None
    deadline = time.monotonic() + timeout
    opener = urllib.request.build_opener(_NoRedirect(), urllib.request.HTTPCookieProcessor(jar))
    headers = {"User-Agent": "Mozilla/5.0", "Accept-Language": "en-US"}

    def read(request):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise _CollectorError("google_credit_timeout")
        try:
            with opener.open(request, timeout=remaining) as response:
                raw = response.read(MAX_RESPONSE_BYTES + 1)
        except urllib.error.HTTPError as exc:
            code = "google_platform_auth_unavailable" if exc.code in (401, 403) else "google_credit_fetch_failed"
            raise _CollectorError(code) from None
        except TimeoutError:
            raise _CollectorError("google_credit_timeout") from None
        except urllib.error.URLError as exc:
            code = "google_credit_timeout" if isinstance(exc.reason, TimeoutError) else "google_credit_fetch_failed"
            raise _CollectorError(code) from None
        if len(raw) > MAX_RESPONSE_BYTES:
            raise _CollectorError("google_credit_response_limit")
        return raw.decode("utf-8")

    html = read(urllib.request.Request(BENEFITS_URL, headers=headers))
    bl, sid, at = (providers._gemini_app_page_param(html, key) for key in ("cfb2h", "FdrFJe", "SNlM0e"))
    if not bl or not sid or not at:
        raise _CollectorError("google_platform_auth_unavailable")
    query = urllib.parse.urlencode({"rpcids": RPC, "source-path": "/benefits", "bl": bl,
                                    "f.sid": sid, "hl": "en-US", "rt": "c"})
    data = urllib.parse.urlencode({"f.req": json.dumps([[[RPC, "[]", None, "generic"]]]), "at": at})
    request = urllib.request.Request(
        ORIGIN + "/_/GoogleDeveloperProfile/data/batchexecute?" + query,
        data=data.encode("utf-8"),
        headers={**headers, "Origin": ORIGIN, "Referer": BENEFITS_URL, "X-Same-Domain": "1"},
    )
    result = providers._parse_batchexecute_payload(read(request))
    if len(result) != 1 or not isinstance(result[0], list) or len(result[0]) != 1:
        raise _CollectorError("google_credit_response_invalid")
    return normalize_developer_credits(result[0][0], billing_id, now=time.time())

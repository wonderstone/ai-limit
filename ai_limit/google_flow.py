"""Read-only Google Flow credit balance and exact reset timestamp collector.

Reuses existing Chrome cookies for `.google.com` to call the same read-only
`batchexecute` RPC (`nzlxg`) that `https://flow.google.com/` uses to render the
account credit popover. Never automates browser windows and never fabricates
unreported fields (such as monthly allowance or daily breakdown).
"""
from __future__ import annotations

from datetime import datetime, timezone
import json
import threading
import time
from typing import Any
import urllib.error
import urllib.parse
import urllib.request

from ai_limit import providers

ORIGIN = "https://flow.google.com"
FLOW_URL = ORIGIN + "/"
BATCHEXECUTE_PATH = "/_/AiSandboxAngularFrontend/data/batchexecute"
RPC = "nzlxg"
MAX_RESPONSE_BYTES = 2 * 1024 * 1024
CACHE_TTL_SECONDS = 120.0
DEFAULT_TIMEOUT_SEC = 10

PAYGATE_TIERS = {
    0: "PAYGATE_TIER_UNSPECIFIED",
    1: "PAYGATE_TIER_ONE",
    2: "PAYGATE_TIER_TWO",
    3: "PAYGATE_TIER_NOT_PAID",
    4: "PAYGATE_TIER_UNSUBSCRIBED_WITH_CREDITS",
    5: "PAYGATE_TIER_ZERO",
    6: "PAYGATE_TIER_EXEMPT",
    7: "PAYGATE_TIER_GEMNOVA",
    8: "PAYGATE_TIER_TIER1P5",
}
PLAN_LABELS = {
    1: "Pro",
    2: "Ultra",
    5: "Free",
    8: "Pro+",
}

_CACHE_LOCK = threading.Lock()
_CACHE_ENTRY: tuple[float, datetime, dict[str, Any]] | None = None


class GoogleFlowError(RuntimeError):
    """Raised when Google Flow credits cannot be read or parsed."""


class GoogleFlowAuthError(GoogleFlowError):
    """Raised when Google Flow browser sign-in or cookie access is unavailable."""


_PASSIVE_LOGIN_PATHS = (
    "/ServiceLogin",
    "/CheckCookie",
    "/PassiveLoginProber",
    "/SetOSID",
)


class _SameOriginRedirect(urllib.request.HTTPRedirectHandler):
    max_redirections = 5
    max_repeats = 2

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        parsed = urllib.parse.urlparse(newurl)
        if parsed.scheme == "https" and parsed.netloc == "flow.google.com":
            return super().redirect_request(req, fp, code, msg, headers, newurl)
        raise GoogleFlowAuthError("Google Flow sign-in required")


def _is_safe_passive_login_path(path: str) -> bool:
    if not path or "\\" in path:
        return False
    lowered = path.lower()
    if any(tok in lowered for tok in ("%2e", "%2f", "%5c")):
        return False
    segments = path.split("/")
    if any(seg in (".", "..") for seg in segments):
        return False
    return any(path == prefix or path.startswith(prefix + "/") for prefix in _PASSIVE_LOGIN_PATHS)


class _PassiveLoginRedirect(urllib.request.HTTPRedirectHandler):
    """Allow passive Google Accounts SSO redirects on initial GET only."""

    max_redirections = 8
    max_repeats = 2

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        parsed = urllib.parse.urlparse(newurl)
        if parsed.scheme == "https" and parsed.netloc == "flow.google.com":
            return super().redirect_request(req, fp, code, msg, headers, newurl)
        method = req.get_method().upper() if req is not None else "GET"
        has_body = getattr(req, "data", None) is not None if req is not None else False
        if (
            parsed.scheme == "https"
            and parsed.netloc == "accounts.google.com"
            and method in ("GET", "HEAD")
            and not has_body
            and _is_safe_passive_login_path(parsed.path)
        ):
            return super().redirect_request(req, fp, code, msg, headers, newurl)
        raise GoogleFlowAuthError("Google Flow sign-in required")


def clear_google_flow_cache() -> None:
    global _CACHE_ENTRY
    with _CACHE_LOCK:
        _CACHE_ENTRY = None


def _preferred_google_profile() -> str | None:
    try:
        from ai_limit import api_credits
        raw = api_credits._profile_config().get("google")
        if isinstance(raw, dict):
            profile = raw.get("profile")
            if isinstance(profile, str) and profile.strip():
                return profile.strip()
    except Exception:
        pass
    return None


def _candidate_cookie_files() -> list[tuple[str, Any]]:
    files = list(providers._chromium_profile_cookie_files())
    preferred = _preferred_google_profile()
    if preferred:
        prioritized = [item for item in files if item[0] == preferred]
        others = [item for item in files if item[0] != preferred]
        return prioritized + others
    return files


def has_google_flow_cookies() -> bool:
    return bool(_candidate_cookie_files())


def _nonneg_int(value: Any) -> int | None:
    if isinstance(value, bool) or not isinstance(value, int):
        return None
    return value if value >= 0 else None


def _parse_reset_timestamp(value: Any) -> str | None:
    if value is None:
        return None
    if not isinstance(value, list) or not value:
        raise GoogleFlowError("Invalid Google Flow reset timestamp")
    seconds = value[0]
    if isinstance(seconds, bool) or not isinstance(seconds, int) or not 0 < seconds < 253402300800:
        raise GoogleFlowError("Out-of-range Google Flow reset timestamp")
    return datetime.fromtimestamp(seconds, timezone.utc).isoformat().replace("+00:00", "Z")


def parse_flow_credits_rpc(parsed: Any) -> dict[str, Any]:
    """Normalize the `nzlxg` batchexecute response payload."""
    if not isinstance(parsed, list) or not parsed or not isinstance(parsed[0], list):
        raise GoogleFlowError("Unexpected Google Flow credit payload")
    row = parsed[0]
    if len(row) < 6:
        raise GoogleFlowError("Incomplete Google Flow credit payload")

    balance_total = _nonneg_int(row[0])
    if balance_total is None:
        raise GoogleFlowError("Missing Google Flow total balance")

    paygate_code = row[1] if isinstance(row[1], int) and not isinstance(row[1], bool) else None
    sku_code = row[2] if isinstance(row[2], int) and not isinstance(row[2], bool) else None
    service_tier = row[3] if isinstance(row[3], int) and not isinstance(row[3], bool) else None
    top_up_raw = row[4]
    sub_raw = row[5]
    reset_raw = row[6] if len(row) > 6 else None

    if top_up_raw is not None and _nonneg_int(top_up_raw) is None:
        raise GoogleFlowError("Invalid Google Flow top-up credits")
    if sub_raw is not None and _nonneg_int(sub_raw) is None:
        raise GoogleFlowError("Invalid Google Flow subscription credits")

    subscription_credits = _nonneg_int(sub_raw)
    top_up_credits = _nonneg_int(top_up_raw)
    if top_up_credits is None and subscription_credits is not None and subscription_credits == balance_total:
        top_up_credits = 0

    reset_at = _parse_reset_timestamp(reset_raw)

    if sku_code == 8:
        credit_mode = "daily"
    elif sku_code in (1, 2, 3, 9):
        credit_mode = "subscription"
    else:
        credit_mode = "unknown"

    return {
        "source": f"flow.google.com RPC {RPC}",
        "plan": PLAN_LABELS.get(paygate_code) if paygate_code is not None else None,
        "paygate_tier": PAYGATE_TIERS.get(paygate_code) if paygate_code is not None else None,
        "credit_mode": credit_mode,
        "service_tier": service_tier,
        "balance_total": balance_total,
        "subscription_credits": subscription_credits,
        "top_up_credits": top_up_credits,
        # `nzlxg` returns the combined live subscription balance, not static
        # monthly/daily sub-allowances; keep unreported fields null.
        "monthly_allowance": None,
        "daily_remaining": None,
        "reset_at": reset_at,
        "reset_time": reset_at,
    }


def _fetch_with_jar(jar: Any, deadline: float) -> dict[str, Any]:
    cookie_proc = urllib.request.HTTPCookieProcessor(jar)
    # Initial GET allows passive SSO via accounts.google.com to mint a
    # memory-only flow.google.com OSID from active .google.com cookies.
    page_opener = urllib.request.build_opener(_PassiveLoginRedirect(), cookie_proc)
    # RPC POST stays strictly same-origin flow.google.com so POST bodies and
    # CSRF tokens can never be redirected off-origin.
    rpc_opener = urllib.request.build_opener(_SameOriginRedirect(), cookie_proc)
    headers = {
        "User-Agent": "Mozilla/5.0",
        "Accept-Language": "en-US,en;q=0.9",
    }

    def read(opener: urllib.request.OpenerDirector, request: urllib.request.Request, *, require_flow_url: bool = False) -> str:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise GoogleFlowError("Google Flow request timed out")
        try:
            with opener.open(request, timeout=remaining) as response:
                final_url = getattr(response, "url", None) or (
                    response.geturl() if hasattr(response, "geturl") else ""
                )
                if require_flow_url:
                    final_parsed = urllib.parse.urlparse(str(final_url))
                    if final_parsed.scheme != "https" or final_parsed.netloc != "flow.google.com":
                        raise GoogleFlowAuthError("Google Flow sign-in required")
                raw = response.read(MAX_RESPONSE_BYTES + 1)
        except GoogleFlowError:
            raise
        except urllib.error.HTTPError as exc:
            if exc.code in (401, 403):
                raise GoogleFlowAuthError(f"Google Flow sign-in required (HTTP {exc.code})") from None
            raise GoogleFlowError(f"Google Flow HTTP {exc.code}") from None
        except TimeoutError:
            raise GoogleFlowError("Google Flow request timed out") from None
        except urllib.error.URLError as exc:
            if isinstance(exc.reason, TimeoutError):
                raise GoogleFlowError("Google Flow request timed out") from None
            raise GoogleFlowError(f"Google Flow network error: {exc.reason}") from None
        if len(raw) > MAX_RESPONSE_BYTES:
            raise GoogleFlowError("Google Flow response exceeded size limit")
        return raw.decode("utf-8", errors="replace")

    html = read(page_opener, urllib.request.Request(FLOW_URL, headers=headers), require_flow_url=True)
    bl = providers._gemini_app_page_param(html, "cfb2h")
    sid = providers._gemini_app_page_param(html, "FdrFJe")
    at = providers._gemini_app_page_param(html, "SNlM0e")
    if not bl or not sid or not at:
        raise GoogleFlowAuthError("Google Flow sign-in required")

    query = urllib.parse.urlencode({
        "rpcids": RPC,
        "source-path": "/",
        "bl": bl,
        "f.sid": sid,
        "hl": "en-US",
        "rt": "c",
    })
    body = urllib.parse.urlencode({
        "f.req": json.dumps([[[RPC, "[]", None, "generic"]]]),
        "at": at,
    }).encode("utf-8")
    req = urllib.request.Request(
        f"{ORIGIN}{BATCHEXECUTE_PATH}?{query}",
        data=body,
        headers={
            **headers,
            "Origin": ORIGIN,
            "Referer": FLOW_URL,
            "X-Same-Domain": "1",
        },
    )
    parsed = providers._parse_batchexecute_payload(read(rpc_opener, req, require_flow_url=True))
    return parse_flow_credits_rpc(parsed)


def _cookie_error_reason(exc: Exception) -> str:
    if providers._chrome_keychain_locked([exc]):
        return "cookie_access_denied"
    text = str(exc).lower()
    if any(m in text for m in ("authorization denied", "operation not permitted", "permission denied", "keychain")):
        return "cookie_access_denied"
    return "cookie_read_failed"


def _flow_error_reason(exc: GoogleFlowError) -> str:
    if isinstance(exc, GoogleFlowAuthError):
        return "sign_in_required"
    if "timed out" in str(exc).lower():
        return "timeout"
    return "upstream_error"


def live_google_flow_credits(timeout: int = DEFAULT_TIMEOUT_SEC, *, force: bool = False) -> tuple[datetime, dict[str, Any]]:
    """Return `(observed_at_utc, payload)` for Google Flow credits."""
    global _CACHE_ENTRY
    now_mono = time.monotonic()
    if not force:
        with _CACHE_LOCK:
            if _CACHE_ENTRY is not None:
                cached_at, observed_at, payload = _CACHE_ENTRY
                if now_mono - cached_at < CACHE_TTL_SECONDS:
                    return observed_at, dict(payload)

    try:
        import browser_cookie3
    except ImportError as exc:
        raise GoogleFlowError("browser_cookie3 is not installed") from exc

    candidates = _candidate_cookie_files()
    if not candidates:
        raise GoogleFlowAuthError("No Chrome profiles found for Google Flow")

    deadline = time.monotonic() + max(0.1, float(timeout))
    cookie_errors: list[Exception] = []
    profile_diagnostics: list[dict[str, str]] = []
    last_error: Exception | None = None
    for label, cookie_path in candidates:
        if deadline - time.monotonic() <= 0:
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": "timeout"})
            last_error = GoogleFlowError("Google Flow request timed out")
            break
        try:
            jar = browser_cookie3.chrome(cookie_file=str(cookie_path), domain_name=".google.com")
        except Exception as exc:  # noqa: BLE001
            cookie_errors.append(exc)
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": _cookie_error_reason(exc)})
            last_error = exc
            continue
        try:
            data = _fetch_with_jar(jar, deadline)
            profile_diagnostics.append({"profile": label, "status": "ok", "reason": "ok"})
            data["browser_profile"] = label
            data["profile_diagnostics"] = list(profile_diagnostics)
            observed_at = datetime.now(timezone.utc)
            with _CACHE_LOCK:
                _CACHE_ENTRY = (time.monotonic(), observed_at, dict(data))
            return observed_at, data
        except GoogleFlowAuthError as exc:
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": _flow_error_reason(exc)})
            last_error = exc
            continue
        except GoogleFlowError as exc:
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": _flow_error_reason(exc)})
            last_error = exc
            break

    if cookie_errors and providers._chrome_keychain_locked(cookie_errors):
        err = GoogleFlowAuthError("cannot read Chrome cookies: authorization denied")
        err.browser_key_unavailable = True
        err.error_code = "browser_key_unavailable"
        err.profile_diagnostics = list(profile_diagnostics)
        raise err
    if isinstance(last_error, GoogleFlowError):
        last_error.profile_diagnostics = list(profile_diagnostics)
        raise last_error
    if last_error is not None:
        err = GoogleFlowAuthError(f"cannot read Chrome cookies: {last_error}")
        err.profile_diagnostics = list(profile_diagnostics)
        raise err from None
    err = GoogleFlowAuthError("Google Flow sign-in required")
    err.profile_diagnostics = list(profile_diagnostics)
    raise err

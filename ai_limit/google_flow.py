"""Read-only Google Flow credit balance and exact reset timestamp collector.

Reuses existing Chrome cookies for `.google.com` to call the same read-only
`batchexecute` RPC (`nzlxg`) that `https://flow.google.com/` uses to render the
account credit popover. Never automates browser windows and never fabricates
unreported fields (such as monthly allowance or daily breakdown).
"""
from __future__ import annotations

from datetime import datetime, timezone
import json
import os
from pathlib import Path
import secrets
import stat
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
FAILURE_LOG_PATH = Path.home() / "Library" / "Logs" / "ai-limit" / "google_flow_failures.jsonl"
FAILURE_LOG_MAX_BYTES = 512 * 1024
FAILURE_LOG_KEEP_LINES = 200
_FAILURE_LOG_LOCK = threading.Lock()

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


def _clean_log_text(value: Any, *, limit: int = 160) -> str | None:
    if not isinstance(value, str):
        return None
    cleaned = "".join(ch for ch in value.strip() if ch >= " " and ch != "\x7f")
    return cleaned[:limit] or None


class GoogleFlowError(RuntimeError):
    """Raised when Google Flow credits cannot be read or parsed."""

    def __init__(
        self,
        message: str,
        *,
        stage: str | None = None,
        error_code: str | None = None,
        http_status: int | None = None,
        redirect_host: str | None = None,
        redirect_path: str | None = None,
        redirect_chain: list[dict[str, Any]] | None = None,
        missing_tokens: list[str] | None = None,
    ) -> None:
        super().__init__(message)
        self.stage = stage
        self.error_code = error_code
        self.http_status = http_status
        self.redirect_host = redirect_host
        self.redirect_path = redirect_path
        self.redirect_chain = list(redirect_chain) if redirect_chain else []
        self.missing_tokens = list(missing_tokens) if missing_tokens else []


class GoogleFlowAuthError(GoogleFlowError):
    """Raised when Google Flow browser sign-in or cookie access is unavailable."""


_PASSIVE_LOGIN_PATHS = (
    "/ServiceLogin",
    "/CheckCookie",
    "/PassiveLoginProber",
    "/SetOSID",
)

_INTERACTIVE_SIGNIN_PATHS = (
    "/v3/signin",
    "/signin",
    "/accountchooser",
    "/interactivelogin",
)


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


def _is_interactive_signin_url(url: str) -> bool:
    """Return True only when URL is an interactive Google Accounts login page."""
    parsed = urllib.parse.urlparse(str(url or ""))
    if parsed.scheme != "https" or parsed.netloc != "accounts.google.com":
        return False
    raw_path = parsed.path or ""
    if not raw_path or "\\" in raw_path:
        return False
    path_lower = raw_path.lower()
    if any(tok in path_lower for tok in ("%2e", "%2f", "%5c")):
        return False
    if any(seg in (".", "..") for seg in raw_path.split("/")):
        return False
    if any(path_lower == p or path_lower.startswith(p + "/") for p in _INTERACTIVE_SIGNIN_PATHS):
        return True
    if path_lower == "/servicelogin" or path_lower.startswith("/servicelogin/"):
        qs = urllib.parse.parse_qs(parsed.query, keep_blank_values=True)
        passive_vals = [v.strip().lower() for v in qs.get("passive", [])]
        is_passive = any(v == "true" or (v.isascii() and v.isdigit() and int(v) > 0) for v in passive_vals)
        return not is_passive
    return False


def _safe_host(netloc: str) -> str:
    host = str(netloc or "").rsplit("@", 1)[-1]
    return _clean_log_text(host, limit=120) or ""


def _hop_record(code: int | None, parsed: urllib.parse.ParseResult) -> dict[str, Any]:
    return {
        "code": int(code) if isinstance(code, int) and not isinstance(code, bool) else None,
        "host": _safe_host(parsed.netloc),
        "path": _clean_log_text(parsed.path or "/", limit=160) or "/",
    }


def _redirect_error(
    *,
    stage: str,
    code: int | None,
    newurl: str,
    hops: list[dict[str, Any]],
    error_code: str,
) -> GoogleFlowError:
    parsed = urllib.parse.urlparse(str(newurl or ""))
    host = _safe_host(parsed.netloc)
    path = _clean_log_text(parsed.path or "/", limit=160) or "/"
    target = f"{host}{path}" if host else path
    if _is_interactive_signin_url(newurl):
        return GoogleFlowAuthError(
            f"Google Flow sign-in required ({stage} -> {target})",
            stage=stage,
            http_status=code,
            redirect_host=host,
            redirect_path=path,
            redirect_chain=hops[-16:],
        )
    return GoogleFlowError(
        f"Google Flow upstream redirect blocked ({stage} -> {target})",
        stage=stage,
        error_code=error_code,
        http_status=code,
        redirect_host=host,
        redirect_path=path,
        redirect_chain=hops[-16:],
    )


class _SameOriginRedirect(urllib.request.HTTPRedirectHandler):
    max_redirections = 5
    max_repeats = 2

    def __init__(self, *, stage: str = "rpc", hops: list[dict[str, Any]] | None = None) -> None:
        super().__init__()
        self._stage = stage
        self.hops: list[dict[str, Any]] = hops if hops is not None else []

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        parsed = urllib.parse.urlparse(newurl)
        if len(self.hops) < 16:
            self.hops.append(_hop_record(code, parsed))
        if parsed.scheme == "https" and parsed.netloc == "flow.google.com":
            return super().redirect_request(req, fp, code, msg, headers, newurl)
        raise _redirect_error(
            stage=self._stage,
            code=code,
            newurl=newurl,
            hops=self.hops,
            error_code="google_flow_rpc_redirect",
        )


class _PassiveLoginRedirect(urllib.request.HTTPRedirectHandler):
    """Allow passive Google Accounts SSO redirects on initial GET only."""

    max_redirections = 8
    max_repeats = 2

    def __init__(self, *, stage: str = "page", hops: list[dict[str, Any]] | None = None) -> None:
        super().__init__()
        self._stage = stage
        self.hops: list[dict[str, Any]] = hops if hops is not None else []

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        parsed = urllib.parse.urlparse(newurl)
        if len(self.hops) < 16:
            self.hops.append(_hop_record(code, parsed))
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
            and not _is_interactive_signin_url(newurl)
        ):
            return super().redirect_request(req, fp, code, msg, headers, newurl)
        raise _redirect_error(
            stage=self._stage,
            code=code,
            newurl=newurl,
            hops=self.hops,
            error_code="google_flow_unexpected_redirect",
        )


def _jar_cookie_flags(jar: Any) -> tuple[bool, bool]:
    """Return (has_flow_osid, has_psidts) booleans without reading cookie values."""
    has_flow_osid = False
    has_psidts = False
    try:
        for cookie in jar:
            domain = str(getattr(cookie, "domain", "") or "").lower()
            name = str(getattr(cookie, "name", "") or "").upper()
            if "flow.google.com" in domain and "OSID" in name:
                has_flow_osid = True
            if "PSIDTS" in name:
                has_psidts = True
    except Exception:  # noqa: BLE001
        pass
    return has_flow_osid, has_psidts


def _write_all(fd: int, data: bytes) -> None:
    view = memoryview(data)
    written = 0
    while written < len(view):
        n = os.write(fd, view[written:])
        if n <= 0:
            raise OSError("short write")
        written += n


def _rotate_failure_log_locked(path: Path) -> None:
    """Safely trim oversized FAILURE_LOG_PATH without following symlinks or racing peers."""
    try:
        rfd = os.open(str(path), os.O_RDONLY | os.O_NOFOLLOW)
    except OSError:
        return
    try:
        st = os.fstat(rfd)
        if not stat.S_ISREG(st.st_mode) or st.st_size <= FAILURE_LOG_MAX_BYTES:
            return
        # Read only a bounded tail window (at most FAILURE_LOG_MAX_BYTES).
        read_len = min(st.st_size, FAILURE_LOG_MAX_BYTES)
        if st.st_size > read_len:
            os.lseek(rfd, st.st_size - read_len, os.SEEK_SET)
        chunks: list[bytes] = []
        remaining = read_len
        while remaining > 0:
            chunk = os.read(rfd, min(65536, remaining))
            if not chunk:
                break
            chunks.append(chunk)
            remaining -= len(chunk)
        raw_tail = b"".join(chunks)
    finally:
        os.close(rfd)

    lines = raw_tail.decode("utf-8", errors="replace").splitlines()
    if len(lines) > FAILURE_LOG_KEEP_LINES:
        lines = lines[-FAILURE_LOG_KEEP_LINES:]
    rotated_bytes = ("\n".join(lines) + ("\n" if lines else "")).encode("utf-8")
    tmp = path.parent / f".{path.name}.{os.getpid()}.{threading.get_ident()}.{secrets.token_hex(6)}.tmp"
    try:
        tmp_fd = os.open(str(tmp), os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    except OSError:
        return
    try:
        try:
            _write_all(tmp_fd, rotated_bytes)
        finally:
            os.close(tmp_fd)
        os.replace(str(tmp), str(path))
    except OSError:
        try:
            tmp.unlink(missing_ok=True)
        except OSError:
            pass


def _append_failure_log(entry: dict[str, Any]) -> None:
    """Append one redacted failure record to FAILURE_LOG_PATH (bounded, symlink-safe)."""
    line = json.dumps(entry, ensure_ascii=False, separators=(",", ":")) + "\n"
    encoded = line.encode("utf-8", errors="replace")
    path = FAILURE_LOG_PATH
    with _FAILURE_LOG_LOCK:
        try:
            path.parent.mkdir(parents=True, exist_ok=True)
            if path.parent.is_symlink() or path.is_symlink():
                return
            _rotate_failure_log_locked(path)
            fd = os.open(str(path), os.O_WRONLY | os.O_CREAT | os.O_APPEND | os.O_NOFOLLOW, 0o600)
            try:
                if not stat.S_ISREG(os.fstat(fd).st_mode):
                    return
                _write_all(fd, encoded)
            finally:
                os.close(fd)
        except OSError:
            pass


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
    page_hops: list[dict[str, Any]] = []
    rpc_hops: list[dict[str, Any]] = []
    # Initial GET allows passive SSO via accounts.google.com to mint a
    # memory-only flow.google.com OSID from active .google.com cookies.
    page_opener = urllib.request.build_opener(_PassiveLoginRedirect(stage="page", hops=page_hops), cookie_proc)
    # RPC POST stays strictly same-origin flow.google.com so POST bodies and
    # CSRF tokens can never be redirected off-origin.
    rpc_opener = urllib.request.build_opener(_SameOriginRedirect(stage="rpc", hops=rpc_hops), cookie_proc)
    headers = {
        "User-Agent": "Mozilla/5.0",
        "Accept-Language": "en-US,en;q=0.9",
    }

    def read(
        opener: urllib.request.OpenerDirector,
        request: urllib.request.Request,
        *,
        stage: str,
        hops: list[dict[str, Any]],
        require_flow_url: bool = False,
    ) -> str:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise GoogleFlowError("Google Flow request timed out", stage=stage, redirect_chain=hops)
        try:
            with opener.open(request, timeout=remaining) as response:
                final_url = getattr(response, "url", None) or (
                    response.geturl() if hasattr(response, "geturl") else ""
                )
                status = getattr(response, "status", None)
                if require_flow_url:
                    final_parsed = urllib.parse.urlparse(str(final_url))
                    if final_parsed.scheme != "https" or final_parsed.netloc != "flow.google.com":
                        raise _redirect_error(
                            stage=stage,
                            code=status if isinstance(status, int) else None,
                            newurl=str(final_url),
                            hops=hops,
                            error_code="google_flow_unexpected_redirect" if stage == "page" else "google_flow_rpc_redirect",
                        )
                raw = response.read(MAX_RESPONSE_BYTES + 1)
        except GoogleFlowError:
            raise
        except urllib.error.HTTPError as exc:
            if exc.code in (401, 403):
                raise GoogleFlowAuthError(
                    f"Google Flow sign-in required (HTTP {exc.code})",
                    stage=stage,
                    http_status=exc.code,
                    redirect_chain=hops,
                ) from None
            raise GoogleFlowError(
                f"Google Flow HTTP {exc.code}",
                stage=stage,
                http_status=exc.code,
                redirect_chain=hops,
            ) from None
        except TimeoutError:
            raise GoogleFlowError("Google Flow request timed out", stage=stage, redirect_chain=hops) from None
        except urllib.error.URLError as exc:
            if isinstance(exc.reason, TimeoutError):
                raise GoogleFlowError("Google Flow request timed out", stage=stage, redirect_chain=hops) from None
            raise GoogleFlowError(
                f"Google Flow network error: {exc.reason}",
                stage=stage,
                redirect_chain=hops,
            ) from None
        if len(raw) > MAX_RESPONSE_BYTES:
            raise GoogleFlowError("Google Flow response exceeded size limit", stage=stage, redirect_chain=hops)
        return raw.decode("utf-8", errors="replace")

    html = read(
        page_opener,
        urllib.request.Request(FLOW_URL, headers=headers),
        stage="page",
        hops=page_hops,
        require_flow_url=True,
    )
    bl = providers._gemini_app_page_param(html, "cfb2h")
    sid = providers._gemini_app_page_param(html, "FdrFJe")
    at = providers._gemini_app_page_param(html, "SNlM0e")
    missing_tokens = [name for name, val in (("cfb2h", bl), ("FdrFJe", sid), ("SNlM0e", at)) if not val]
    if missing_tokens:
        raise GoogleFlowError(
            f"Google Flow upstream page missing tokens ({', '.join(missing_tokens)})",
            stage="tokens",
            error_code="google_flow_tokens_missing",
            http_status=200,
            redirect_chain=page_hops,
            missing_tokens=missing_tokens,
        )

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
    parsed = providers._parse_batchexecute_payload(
        read(rpc_opener, req, stage="rpc", hops=rpc_hops, require_flow_url=True)
    )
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
    if exc.error_code == "google_flow_tokens_missing":
        return "tokens_missing"
    if exc.error_code in {"google_flow_unexpected_redirect", "google_flow_rpc_redirect"}:
        return "unexpected_redirect"
    if "timed out" in str(exc).lower():
        return "timeout"
    return "upstream_error"


def _record_flow_failure(
    *,
    profile: str,
    exc: Exception,
    reason: str,
    has_flow_osid: bool | None = None,
    has_psidts: bool | None = None,
) -> None:
    is_flow = isinstance(exc, GoogleFlowError)
    if isinstance(exc, GoogleFlowAuthError):
        error_kind = "auth"
    elif is_flow:
        error_kind = "timeout" if reason == "timeout" else "upstream"
    else:
        error_kind = "cookie"
    entry: dict[str, Any] = {
        "ts": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
        "profile": _clean_log_text(profile, limit=80) or "",
        "stage": (exc.stage if is_flow and exc.stage else ("cookie" if not is_flow else "unknown")),
        "error_kind": error_kind,
        "reason": reason,
        "http_status": exc.http_status if is_flow else None,
        "redirect_host": exc.redirect_host if is_flow else None,
        "redirect_path": exc.redirect_path if is_flow else None,
        "redirect_chain": list(exc.redirect_chain[:16]) if is_flow and exc.redirect_chain else [],
        "missing_tokens": list(exc.missing_tokens) if is_flow and exc.missing_tokens else [],
        "has_flow_osid": has_flow_osid,
        "has_psidts": has_psidts,
        "message": _clean_log_text(str(exc), limit=200) or "",
    }
    _append_failure_log(entry)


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
        raise GoogleFlowAuthError("No Chrome profiles found for Google Flow", stage="cookie")

    deadline = time.monotonic() + max(0.1, float(timeout))
    cookie_errors: list[Exception] = []
    profile_diagnostics: list[dict[str, str]] = []
    last_error: Exception | None = None
    for label, cookie_path in candidates:
        if deadline - time.monotonic() <= 0:
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": "timeout"})
            last_error = GoogleFlowError("Google Flow request timed out", stage="page")
            _record_flow_failure(profile=label, exc=last_error, reason="timeout")
            break
        try:
            jar = browser_cookie3.chrome(cookie_file=str(cookie_path), domain_name=".google.com")
        except Exception as exc:  # noqa: BLE001
            cookie_errors.append(exc)
            reason = _cookie_error_reason(exc)
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": reason})
            _record_flow_failure(profile=label, exc=exc, reason=reason)
            last_error = exc
            continue
        has_flow_osid, has_psidts = _jar_cookie_flags(jar)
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
            reason = _flow_error_reason(exc)
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": reason})
            _record_flow_failure(
                profile=label, exc=exc, reason=reason,
                has_flow_osid=has_flow_osid, has_psidts=has_psidts,
            )
            last_error = exc
            continue
        except GoogleFlowError as exc:
            reason = _flow_error_reason(exc)
            profile_diagnostics.append({"profile": label, "status": "skipped", "reason": reason})
            _record_flow_failure(
                profile=label, exc=exc, reason=reason,
                has_flow_osid=has_flow_osid, has_psidts=has_psidts,
            )
            last_error = exc
            break

    if cookie_errors and providers._chrome_keychain_locked(cookie_errors):
        err = GoogleFlowAuthError("cannot read Chrome cookies: authorization denied", stage="cookie")
        err.browser_key_unavailable = True
        err.error_code = "browser_key_unavailable"
        err.profile_diagnostics = list(profile_diagnostics)
        raise err
    if isinstance(last_error, GoogleFlowError):
        last_error.profile_diagnostics = list(profile_diagnostics)
        raise last_error
    if last_error is not None:
        err = GoogleFlowAuthError(f"cannot read Chrome cookies: {last_error}", stage="cookie")
        err.profile_diagnostics = list(profile_diagnostics)
        raise err from None
    err = GoogleFlowAuthError("Google Flow sign-in required", stage="page")
    err.profile_diagnostics = list(profile_diagnostics)
    raise err

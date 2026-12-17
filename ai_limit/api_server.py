#!/usr/bin/env python3
"""Local read-only JSON API for ai-limit quota state.

The server binds to localhost by default and exposes normalized quota payloads
for local tools such as operator dashboards. It intentionally keeps Codex
app-server fallback opt-in because that path can start a Codex usage window.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import copy
import datetime as dt
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import math
import os
import pathlib
import stat
import sys
import threading
import time
from typing import Any
from urllib.parse import parse_qs, urlparse

_REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from ai_limit.providers import (  # noqa: E402
    ClaudeWebError,
    CodexAuthError,
    CodexWebError,
    CopilotAuthError,
    CopilotQuotaError,
    DeepSeekAuthError,
    DeepSeekError,
    GeminiAppUsageError,
    GoogleQuotaAuthError,
    GoogleQuotaError,
    GrokAuthError,
    GrokUsageError,
    RunningHubAuthError,
    RunningHubError,
    VeniceAuthError,
    CloudflareAuthError,
    CloudflareCreditsError,
    VeniceError,
    codex_5h_remaining_percent,
    codex_window_remaining_percent,
    codex_window_reset_time,
    current_codex_rate_limits,
    has_deepseek_api_key,
    has_runninghub_api_key,
    has_venice_api_key,
    has_cloudflare_cookies,
    gemini_app_cookie_status,
    has_gemini_app_cookies,
    has_google_oauth_creds,
    live_claude_plan,
    live_claude_api_credits,  # legacy import retained for downstream patchers
    live_claude_usage,
    live_deepseek_balance,
    live_runninghub_status,
    live_venice_balance,
    live_cloudflare_credits,
    live_copilot_quota,
    live_gemini_app_usage,
    live_google_quota,
    live_grok_usage,
    grok_widget_profile,
    _runninghub_batches_match_total,
)
from ai_limit.claude_limits import claude_weekly_model_limits, claude_cloud_session_credits  # noqa: E402
from ai_limit._credit_types import (  # noqa: E402
    API_CREDIT_BRIDGE_AUTH_ERROR_CODES,
    API_CREDIT_BRIDGE_FIELDS,
)
from ai_limit.api_credits import (  # noqa: E402
    API_CREDIT_BILLING_URLS,
    API_CREDIT_CONTRACT,
    API_CREDIT_RETRY_MAX_SECONDS,
    _spendable_view,
    claude_api_credit_legacy,
    live_api_credit_balances,
    summarize_next_expiring_tranche,
)
from ai_limit.llm_api import has_llm_api_provider_config, live_llm_api_balances  # noqa: E402
from ai_limit.google_flow import (  # noqa: E402
    GoogleFlowAuthError,
    GoogleFlowError,
    has_google_flow_cookies,
    live_google_flow_credits,
)
from ai_limit.version import __version__, __build_version__  # noqa: E402

try:  # usage.py is the CLI module at repo root.
    from usage import latest_codex_rate_limits
except Exception:  # noqa: BLE001
    latest_codex_rate_limits = lambda: (None, None)  # type: ignore[assignment]


DEFAULT_HOST = "127.0.0.1"
DEFAULT_PORT = 17655
CODEX_CACHE_TTL_SECONDS = int(os.environ.get("AI_LIMIT_API_CODEX_CACHE_TTL_SECONDS", "300") or "300")
CODEX_DISK_STALE_SECONDS = int(os.environ.get("AI_LIMIT_API_CODEX_DISK_STALE_SECONDS", "3600") or "3600")
AGGREGATE_DEADLINE_SECONDS = float(os.environ.get("AI_LIMIT_API_AGGREGATE_DEADLINE_SECONDS", "8") or "8")
AGGREGATE_SHORT_CACHE_SECONDS = float(os.environ.get("AI_LIMIT_API_AGGREGATE_CACHE_SECONDS", "5") or "5")
STALE_FALLBACK_MAX_AGE_SECONDS = float(os.environ.get("AI_LIMIT_API_STALE_FALLBACK_MAX_AGE_SECONDS", "900") or "900")
PROBE_IN_FLIGHT_EVICT_SECONDS = float(os.environ.get("AI_LIMIT_API_PROBE_EVICT_SECONDS", "60") or "60")
HTTP_CLIENT_SOCKET_TIMEOUT_SECONDS = float(os.environ.get("AI_LIMIT_API_SOCKET_TIMEOUT_SECONDS", "15") or "15")
_WIDGET_BRIDGE_TTL_SECONDS = float(os.environ.get("AI_LIMIT_API_WIDGET_BRIDGE_TTL_SECONDS", "300") or "300")
_CODEX_CACHE: dict[str, tuple[float, dict[str, Any]]] = {}
_CODEX_DISK_CACHE_PATH = pathlib.Path.home() / ".cache" / "ai-limit" / "codex-quota-api-cache.json"
_PROBE_LOCK = threading.Lock()
_PROBE_IN_FLIGHT: dict[str, tuple[Any, concurrent.futures.Future, float]] = {}
_LAST_GOOD_PROVIDERS: dict[str, tuple[float, dict[str, Any]]] = {}
_AGGREGATE_RESPONSE_CACHE: dict[bool, tuple[float, dict[str, Any]]] = {}
_TRANSIENT_ERROR_MARKERS = (
    "timed out",
    "timeout",
    "超时",
    "deadline",
    "connection reset",
    "broken pipe",
    "temporary failure",
    "network unreachable",
    "name or service not known",
    "nodename nor servname",
)
_AUTH_ERROR_MARKERS = (
    "auth",
    "sign-in",
    "sign in",
    "cookie",
    "expired",
    "401",
    "403",
    "mismatch",
    "binding",
    "permission",
    "keychain",
    "登录",
    "失效",
    "过期",
    "权限",
    "钥匙串",
    "鉴权",
    "绑定",
)
_GEMINI_LOCAL_ACCESS_ERROR_CODES = {
    "chrome_cookie_permission_denied",
    "keychain_locked",
    "browser_key_unavailable",
    "gemini_cookie_unavailable",
}


def _utc_now() -> str:
    return dt.datetime.now(dt.timezone.utc).isoformat().replace("+00:00", "Z")


_CLAUDE_WIDGET_CACHE_PATH = pathlib.Path.home() / ".ai-limit-menubar-cache.json"
_CLAUDE_WIDGET_MAX_BYTES = 1024 * 1024
_CLAUDE_WIDGET_MAX_AGE_SECONDS = 900
_GROK_WIDGET_MAX_AGE_SECONDS = 300
_WIDGET_FALLBACK_MAX_AGE_SECONDS = 300
_API_CREDIT_WIDGET_MAX_AGE_SECONDS = 600
# Cover menubar exponential auth-failure backoff (900s) + 60s poll + margin so
# Mini /v1/quota does not flap back to permission_denied during minutes 10-15.
_API_CREDIT_AUTH_FAILURE_WIDGET_MAX_AGE_SECONDS = API_CREDIT_RETRY_MAX_SECONDS + 180
_API_CREDIT_LOCAL_ACCESS_ERROR_CODES = {
    "platform_profile_access_denied",
    "google_credit_cookie_unavailable",
    "google_platform_profile_unavailable",
    "chrome_cookie_permission_denied",
    "keychain_locked",
    "browser_key_unavailable",
}


def _as_bool(value: str | None) -> bool:
    return str(value or "").strip().lower() in {"1", "true", "yes", "on"}


def _jsonable_error(exc: Exception) -> dict[str, Any]:
    return {"error": f"{type(exc).__name__}: {str(exc)[:240]}"}


def _window_payload(rate_limits: dict[str, Any], window: str) -> dict[str, Any] | None:
    remaining = codex_window_remaining_percent(rate_limits, window)
    reset_time = codex_window_reset_time(rate_limits, window)
    window_minutes = None
    if remaining is None and reset_time is None:
        for legacy_key in ("primary", "secondary"):
            legacy = rate_limits.get(legacy_key)
            if not isinstance(legacy, dict):
                continue
            minutes = legacy.get("window_minutes")
            legacy_matches = (
                (window == "5h" and isinstance(minutes, (int, float)) and minutes <= 5 * 60)
                or (window == "weekly" and isinstance(minutes, (int, float)) and minutes >= 7 * 24 * 60)
                or (window == "5h" and legacy_key == "primary" and minutes is None)
                or (window == "weekly" and legacy_key == "secondary" and minutes is None)
            )
            if not legacy_matches:
                continue
            if "remaining_percent" in legacy:
                remaining = legacy.get("remaining_percent")
            elif "used_percent" in legacy:
                remaining = 100 - legacy.get("used_percent", 0)
            reset_time = legacy.get("resets_at") or legacy.get("reset_time")
            window_minutes = minutes
            break
    if remaining is None and reset_time is None:
        return None
    return {
        "window": window,
        "remaining_percent": remaining,
        "used_percent": None if remaining is None else max(0, min(100, 100 - remaining)),
        "window_minutes": window_minutes,
        "reset_time": reset_time,
    }


def _codex_next_expiring_tranche(credits: Any) -> dict[str, Any] | None:
    if not isinstance(credits, dict) or credits.get("unlimited") or not credits.get("has_credits"):
        return None
    batches = credits.get("batches")
    if isinstance(batches, list) and batches:
        return summarize_next_expiring_tranche(batches)
    return None


def _refresh_codex_tranche(payload: dict[str, Any]) -> dict[str, Any]:
    result = dict(payload)
    credits = result.get("credits")
    if isinstance(credits, dict):
        credits_copy = dict(credits)
        tranche = _codex_next_expiring_tranche(credits_copy)
        if tranche is not None:
            credits_copy["next_expiring_tranche"] = tranche
        else:
            credits_copy.pop("next_expiring_tranche", None)
        result["credits"] = credits_copy
        result["next_expiring_tranche"] = tranche
    elif "next_expiring_tranche" in result:
        result["next_expiring_tranche"] = None
    return result


def _codex_payload(*, allow_app_server: bool = False) -> dict[str, Any]:
    cache_key = "allow_app_server" if allow_app_server else "safe"
    cached = _CODEX_CACHE.get(cache_key)
    now_ts = dt.datetime.now(dt.timezone.utc).timestamp()
    if cached and now_ts - cached[0] <= CODEX_CACHE_TTL_SECONDS:
        payload = _refresh_codex_tranche(cached[1])
        payload["cache"] = {
            "status": "hit",
            "ttl_seconds": CODEX_CACHE_TTL_SECONDS,
            "age_seconds": round(now_ts - cached[0], 3),
        }
        return payload
    if not allow_app_server:
        disk_cached = _read_codex_disk_cache(now_ts)
        if disk_cached is not None and disk_cached.get("cache", {}).get("status") == "disk-hit":
            _CODEX_CACHE[cache_key] = (now_ts, disk_cached)
            return _refresh_codex_tranche(disk_cached)

    try:
        observed_at, rate_limits, source, fallback_reason = current_codex_rate_limits(
            latest_codex_rate_limits,
            allow_app_server_fallback=allow_app_server,
        )
        if not rate_limits:
            payload = {
                "provider": "codex",
                "available": False,
                "source": source,
                "allow_app_server": allow_app_server,
                "error": fallback_reason or "no Codex data",
                "observed_at": _utc_now(),
            }
            _CODEX_CACHE[cache_key] = (now_ts, payload)
            return payload

        payload = _codex_rate_limits_payload(
            observed_at=observed_at,
            rate_limits=rate_limits,
            source=source,
            allow_app_server=allow_app_server,
            fallback_reason=fallback_reason,
            cache_status="miss",
        )
        _CODEX_CACHE[cache_key] = (now_ts, payload)
        # A user-authorized App Server refresh is also valid safe-read cache
        # evidence. Persist it so later ordinary `/v1/quota` observations do
        # not fall back to an older snapshot and misclassify Codex as stale.
        _write_codex_disk_cache(now_ts, payload)
        return payload
    except CodexAuthError as exc:
        return {"provider": "codex", "available": False, "source": "web", "error": str(exc), "observed_at": _utc_now()}
    except CodexWebError as exc:
        return {"provider": "codex", "available": False, "source": "web", "error": str(exc), "observed_at": _utc_now()}
    except Exception as exc:  # noqa: BLE001
        return {"provider": "codex", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _read_codex_disk_cache(now_ts: float) -> dict[str, Any] | None:
    try:
        raw = json.loads(_CODEX_DISK_CACHE_PATH.read_text(encoding="utf-8"))
    except Exception:  # noqa: BLE001
        return None
    if not isinstance(raw, dict):
        return None
    cached_at = raw.get("cached_at")
    payload = raw.get("payload")
    if not isinstance(cached_at, (int, float)) or not isinstance(payload, dict):
        return None
    age_seconds = now_ts - float(cached_at)
    if age_seconds < 0 or age_seconds > CODEX_DISK_STALE_SECONDS:
        return None
    result = _refresh_codex_tranche(payload)
    result["cache"] = {
        "status": "disk-hit" if age_seconds <= CODEX_CACHE_TTL_SECONDS else "stale-disk-hit",
        "ttl_seconds": CODEX_CACHE_TTL_SECONDS,
        "stale_after_seconds": CODEX_DISK_STALE_SECONDS,
        "age_seconds": round(age_seconds, 3),
    }
    return result


def _write_codex_disk_cache(now_ts: float, payload: dict[str, Any]) -> None:
    try:
        _CODEX_DISK_CACHE_PATH.parent.mkdir(parents=True, exist_ok=True)
        _CODEX_DISK_CACHE_PATH.write_text(
            json.dumps({"cached_at": now_ts, "payload": payload}, ensure_ascii=False),
            encoding="utf-8",
        )
    except Exception:  # noqa: BLE001
        pass


def _codex_rate_limits_payload(
    *,
    observed_at: dt.datetime | None,
    rate_limits: dict[str, Any],
    source: str,
    allow_app_server: bool,
    fallback_reason: str | None,
    cache_status: str,
) -> dict[str, Any]:
    five_hour = _window_payload(rate_limits, "5h")
    weekly = _window_payload(rate_limits, "weekly")
    buckets = rate_limits.get("buckets") if isinstance(rate_limits.get("buckets"), list) else []
    groups = rate_limits.get("groups") if isinstance(rate_limits.get("groups"), list) else []
    credits_raw = rate_limits.get("credits") or None
    payload = {
        "provider": "codex",
        "available": True,
        "source": source,
        "allow_app_server": allow_app_server,
        "observed_at": observed_at.isoformat().replace("+00:00", "Z") if observed_at else _utc_now(),
        "plan": rate_limits.get("plan_type") or "?",
        "limit_id": rate_limits.get("limit_id"),
        "rate_limit_reached_type": rate_limits.get("rate_limit_reached_type"),
        "five_hour": five_hour,
        "weekly": weekly,
        "5h_left": None if five_hour is None else five_hour.get("remaining_percent"),
        "7d_left": None if weekly is None else weekly.get("remaining_percent"),
        "5h_reset": None if five_hour is None else five_hour.get("reset_time"),
        "7d_reset": None if weekly is None else weekly.get("reset_time"),
        "groups": groups,
        "buckets": buckets,
        "primary": rate_limits.get("primary") or None,
        "secondary": rate_limits.get("secondary") or None,
        "credits": credits_raw,
        "next_expiring_tranche": None,
        "rate_limit_reset_credits": rate_limits.get("rate_limit_reset_credits") or None,
        "group_count": len(groups),
        "bucket_count": len(buckets),
        "fallback_reason": fallback_reason,
        "cache": {"status": cache_status, "ttl_seconds": CODEX_CACHE_TTL_SECONDS, "age_seconds": 0},
    }
    return _refresh_codex_tranche(payload)


def _widget_percent(value: Any) -> float | int | None:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return None
    return value if 0 <= value <= 100 and math.isfinite(value) else None


def _widget_time(value: Any) -> dt.datetime | None:
    if not isinstance(value, str):
        return None
    try:
        parsed = dt.datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None
    return parsed if parsed.tzinfo is not None else None


def _widget_reset_ok(value: Any, now: dt.datetime) -> bool:
    """A missing reset is not applicable; a present one must be valid and still ahead."""
    if value is None:
        return True
    parsed = _widget_time(value)
    return parsed is not None and parsed > now


def _widget_cache_provider(provider: str) -> Any:
    try:
        path = _CLAUDE_WIDGET_CACHE_PATH
        info = path.lstat()
        if not stat.S_ISREG(info.st_mode) or info.st_size > _CLAUDE_WIDGET_MAX_BYTES:
            return None
        with path.open("rb") as handle:
            blob = handle.read(_CLAUDE_WIDGET_MAX_BYTES + 1)
        if len(blob) > _CLAUDE_WIDGET_MAX_BYTES:
            return None
        raw = json.loads(blob.decode("utf-8"))
        return raw.get(provider) if isinstance(raw, dict) else None
    except (OSError, ValueError, UnicodeDecodeError):
        return None


def _claude_widget_snapshot() -> dict[str, Any] | None:
    """Return the menu bar widget's Claude numbers when provably fresh, else None.

    Freshness comes only from the provider-specific ``claude.observed_at``; the
    file-level ``cached_at`` moves on every save and proves nothing here.
    """
    try:
        claude = _widget_cache_provider("claude")
        if not isinstance(claude, dict) or claude.get("source") != "browser":
            return None
        if any(claude.get(key) for key in ("error", "stale_reason", "keychain_locked", "browser_key_unavailable")):
            return None
        now = dt.datetime.now(dt.timezone.utc)
        observed = _widget_time(claude.get("observed_at"))
        if observed is None or not 0 <= (now - observed).total_seconds() <= _CLAUDE_WIDGET_MAX_AGE_SECONDS:
            return None
        five_left, seven_left = _widget_percent(claude.get("5h_left")), _widget_percent(claude.get("7d_left"))
        if five_left is None or seven_left is None:
            return None
        if not (_widget_reset_ok(claude.get("5h_reset"), now) and _widget_reset_ok(claude.get("7d_reset"), now)):
            return None
        models = []
        for item in claude.get("weekly_models") or []:
            remaining = _widget_percent(item.get("remaining_percent")) if isinstance(item, dict) else None
            if remaining is None or not isinstance(item.get("model"), str):
                return None
            if not _widget_reset_ok(item.get("reset_time"), now):
                return None
            models.append({key: item.get(key) for key in (
                "model", "window", "used_percent", "remaining_percent", "reset_time", "severity", "is_active")})
        credits = claude.get("cloud_session_credits")
        if credits is not None:
            if not isinstance(credits, dict):
                return None
            credits = {key: credits.get(key) for key in (
                "remaining", "reported_remaining", "limit", "used", "expires_at", "expired",
                "locked_reason", "spendable", "amount_unit", "source_field")}
        plan = claude.get("plan")
        return {
            "provider": "claude",
            "available": True,
            "observed_at": claude["observed_at"],
            "source": "browser",
            "plan": plan if isinstance(plan, str) else None,
            "5h_left": five_left,
            "7d_left": seven_left,
            "5h_reset": claude.get("5h_reset"),
            "7d_reset": claude.get("7d_reset"),
            "weekly_models": models,
            "cloud_session_credits": credits,
            "7d_left_by_model": {item["model"]: item["remaining_percent"] for item in models},
            "api_credit": None,
            "cache": {
                "status": "widget-hit",
                "observed_at": claude["observed_at"],
                "age_seconds": round((now - observed).total_seconds(), 3),
                "ttl_seconds": _CLAUDE_WIDGET_MAX_AGE_SECONDS,
            },
        }
    except (OSError, ValueError, AttributeError, TypeError):
        return None


def _claude_payload() -> dict[str, Any]:
    snapshot = _claude_widget_snapshot()
    if snapshot is not None:
        return snapshot
    try:
        data = live_claude_usage(timeout=5)
        five_h = data.get("five_hour") or {}
        seven_d = data.get("seven_day") or {}
        weekly_models = claude_weekly_model_limits(data)
        try:
            plan = live_claude_plan(timeout=2)
        except Exception:  # noqa: BLE001
            plan = None
        return {
            "provider": "claude",
            "available": True,
            "observed_at": _utc_now(),
            "source": "browser",
            "plan": plan,
            "5h_left": int(round(100 - float(five_h.get("utilization", 0)))),
            "7d_left": int(round(100 - float(seven_d.get("utilization", 0)))),
            "5h_reset": five_h.get("resets_at"),
            "7d_reset": seven_d.get("resets_at"),
            # Model-scoped weekly caps (e.g. Fable) on top of the account-wide 7d window.
            "weekly_models": weekly_models,
            "cloud_session_credits": claude_cloud_session_credits(data),
            "7d_left_by_model": {item["model"]: item["remaining_percent"] for item in weekly_models},
            # Populated from the independent api-credit/v1 probe by
            # quota_payload; kept here for legacy consumers.
            "api_credit": None,
        }
    except ClaudeWebError as exc:
        payload = {"provider": "claude", "available": False, "observed_at": _utc_now(), "error": str(exc)}
        if getattr(exc, "browser_key_unavailable", False):
            payload.update(error_code=exc.error_code, keychain_locked=exc.keychain_locked,
                           browser_key_unavailable=True)
        return payload
    except Exception as exc:  # noqa: BLE001
        return {"provider": "claude", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _deepseek_payload() -> dict[str, Any] | None:
    if not has_deepseek_api_key():
        return None
    try:
        observed_at, data = live_deepseek_balance(timeout=5)
        balances = data.get("balance_infos") or []
        return {
            "provider": "deepseek",
            "available": bool(data.get("is_available")),
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": "api.deepseek.com",
            "balances": balances,
        }
    except (DeepSeekAuthError, DeepSeekError) as exc:
        return {"provider": "deepseek", "available": False, "observed_at": _utc_now(), "error": str(exc)}


def _venice_payload(*, require_key: bool = False) -> dict[str, Any] | None:
    if not has_venice_api_key() and not require_key:
        return None
    try:
        observed_at, data = live_venice_balance(timeout=5)
        return {
            "provider": "venice",
            "available": bool(data.get("available")),
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "api.venice.ai",
            "currency": "USD",
            "total_usd": data.get("total_usd"),
            "usd": data.get("usd"),
            "bundled_credits": data.get("bundled_credits"),
            "earned_credits": data.get("earned_credits"),
            "diem": data.get("diem"),
            "diem_epoch_allocation": data.get("diem_epoch_allocation"),
            "diem_remaining_percent": data.get("diem_remaining_percent"),
            "consumption_currency": data.get("consumption_currency"),
            "api_tier": data.get("api_tier"),
        }
    except (VeniceAuthError, VeniceError) as exc:
        return {"provider": "venice", "available": False, "observed_at": _utc_now(), "error": str(exc)}
    except Exception as exc:  # noqa: BLE001
        return {"provider": "venice", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _runninghub_next_expiring_tranche(data: dict[str, Any]) -> dict[str, Any] | None:
    batches = data.get("point_batches")
    if isinstance(batches, list) and batches:
        return summarize_next_expiring_tranche(batches)
    exp = data.get("points_next_expiry")
    rem = data.get("points_expiring_next")
    if rem is None:
        rem = data.get("remain_points")
    if exp and rem is not None:
        return summarize_next_expiring_tranche([{"remaining": rem, "expires_at": exp}])
    return None


def _runninghub_widget_expiry(live_points: Any) -> dict[str, Any] | None:
    """Use signed menubar Cookie Bridge's fresh browser-live RunningHub batches if they match live points."""
    row = _widget_cache_provider("runninghub")
    if not isinstance(row, dict) or row.get("error"):
        return None
    if row.get("points_expiry_source") != "browser live":
        return None
    batches = row.get("point_batches")
    if not isinstance(batches, list) or not batches:
        return None
    now = dt.datetime.now(dt.timezone.utc)
    observed = _widget_time(row.get("points_expiry_observed_at"))
    if observed is None or not -5 <= (now - observed).total_seconds() <= _WIDGET_FALLBACK_MAX_AGE_SECONDS:
        return None
    if not _runninghub_batches_match_total(batches, live_points):
        return None
    return {
        "point_batches": copy.deepcopy(batches),
        "points_next_expiry": row.get("points_next_expiry"),
        "points_expiring_next": row.get("points_expiring_next"),
        "points_expiry_source": "widget-bridge",
        "points_expiry_observed_at": row.get("points_expiry_observed_at"),
    }


def _runninghub_payload(*, require_key: bool = False) -> dict[str, Any] | None:
    if not has_runninghub_api_key() and not require_key:
        return None
    try:
        observed_at, data = live_runninghub_status(timeout=5)
        if data.get("points_expiry_source") != "browser live":
            bridged = _runninghub_widget_expiry(data.get("remain_points"))
            if bridged is not None:
                data = {**data, **bridged}
        return {
            "provider": "runninghub",
            "available": bool(data.get("available")),
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "runninghub accountStatus",
            "currency": data.get("currency"),
            "remain_money": data.get("remain_money"),
            "legacy_remain_coins": data.get("legacy_remain_coins"),
            "points_next_expiry": data.get("points_next_expiry"),
            "points_expiring_next": data.get("points_expiring_next"),
            "points_expiry_source": data.get("points_expiry_source"),
            "points_expiry_observed_at": data.get("points_expiry_observed_at"),
            "point_batches": data.get("point_batches"),
            "next_expiring_tranche": _runninghub_next_expiring_tranche(data),
            "remain_points": data.get("remain_points"),
            "current_task_counts": data.get("current_task_counts"),
            "api_type": data.get("api_type"),
        }
    except (RunningHubAuthError, RunningHubError) as exc:
        return {"provider": "runninghub", "available": False, "observed_at": _utc_now(), "error": str(exc)}
    except Exception as exc:  # noqa: BLE001
        return {"provider": "runninghub", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _cloudflare_payload(*, require_session: bool = False) -> dict[str, Any] | None:
    if not require_session and not has_cloudflare_cookies():
        return None
    try:
        observed_at, data = live_cloudflare_credits(timeout=5)
        return {
            "provider": "cloudflare",
            "available": bool(data.get("available")),
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "dash.cloudflare.com",
            "currency": "USD",
            "total_usd": data.get("total_usd"),
            "accounts": data.get("accounts") or [],
        }
    except (CloudflareAuthError, CloudflareCreditsError) as exc:
        payload: dict[str, Any] = {"provider": "cloudflare", "available": False, "observed_at": _utc_now(), "error": str(exc)}
        if getattr(exc, "error_code", None):
            payload["error_code"] = getattr(exc, "error_code")
        return payload
    except Exception as exc:  # noqa: BLE001
        return {"provider": "cloudflare", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _google_widget_snapshot() -> dict[str, Any] | None:
    """Return the menu bar widget's Google (Antigravity) quota when fresh."""
    row = _widget_cache_provider("google")
    if not isinstance(row, dict) or row.get("quota_state") != "live":
        return None
    if any(row.get(k) for k in ("error", "stale_reason", "unavailable_reason")):
        return None
    now = dt.datetime.now(dt.timezone.utc)
    observed = _widget_time(row.get("observed_at"))
    if observed is None or not 0 <= (now - observed).total_seconds() <= _WIDGET_FALLBACK_MAX_AGE_SECONDS:
        return None
    buckets = row.get("buckets")
    groups = row.get("quota_groups")
    if not isinstance(buckets, list) or not buckets or not isinstance(groups, list) or not groups:
        return None
    summary = row.get("summary") if isinstance(row.get("summary"), dict) else {
        "remaining_percent": row.get("daily_left"),
        "reset_time": row.get("daily_reset"),
        "bucket_count": row.get("bucket_count", len(buckets)),
        "group_count": row.get("group_count", len(groups)),
        "quota_state": "live",
    }
    primary = row.get("primary") if isinstance(row.get("primary"), dict) else {}
    return {
        "provider": "google",
        "available": True,
        "observed_at": row["observed_at"],
        "source": row.get("source") or "google_quota",
        "summary": summary,
        "primary": primary,
        "groups": groups,
        "buckets": buckets,
        "antigravity": row.get("antigravity") if isinstance(row.get("antigravity"), dict) else {},
        "cache": {
            "status": "widget-hit",
            "observed_at": row["observed_at"],
            "age_seconds": round((now - observed).total_seconds(), 3),
            "ttl_seconds": _WIDGET_FALLBACK_MAX_AGE_SECONDS,
        },
    }


def _google_payload() -> dict[str, Any] | None:
    if not has_google_oauth_creds():
        return None
    try:
        observed_at, data = live_google_quota(timeout=5)
        summary = data.get("summary") or {}
        if summary.get("quota_state") != "live":
            snapshot = _google_widget_snapshot()
            if snapshot is not None:
                return snapshot
        return {
            "provider": "google",
            "available": True,
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "google_quota",
            "summary": summary,
            "primary": data.get("primary") or {},
            "groups": data.get("quota_groups") or [],
            "buckets": data.get("buckets") or [],
            "antigravity": data.get("antigravity") or {},
        }
    except GoogleQuotaAuthError as exc:
        return {"provider": "google", "available": False, "observed_at": _utc_now(), "error": str(exc)}
    except GoogleQuotaError as exc:
        snapshot = _google_widget_snapshot()
        if snapshot is not None:
            return snapshot
        return {"provider": "google", "available": False, "observed_at": _utc_now(), "error": str(exc)}


def _gemini_widget_snapshot() -> dict[str, Any] | None:
    """Return the menu bar widget's Gemini App quota when provably fresh and verified."""
    row = _widget_cache_provider("gemini")
    if not isinstance(row, dict) or row.get("available") is not True or row.get("subscription_status") != "active":
        return None
    if any(row.get(k) for k in ("error", "stale_reason", "unavailable_reason", "keychain_locked", "browser_key_unavailable")):
        return None
    now = dt.datetime.now(dt.timezone.utc)
    observed = _widget_time(row.get("observed_at"))
    if observed is None or not 0 <= (now - observed).total_seconds() <= _WIDGET_FALLBACK_MAX_AGE_SECONDS:
        return None
    left = _widget_percent(row.get("left"))
    buckets = row.get("buckets") if isinstance(row.get("buckets"), list) else []
    if left is None and not buckets:
        return None
    summary = row.get("summary") if isinstance(row.get("summary"), dict) else {
        "remaining_percent": left,
        "used_percent": row.get("used"),
        "reset_time": row.get("reset"),
        "reset_text": row.get("reset_text"),
        "bucket_count": row.get("bucket_count", len(buckets)),
        "model_count": row.get("model_count", 0),
    }
    return {
        "provider": "gemini",
        "available": True,
        "observed_at": row["observed_at"],
        "source": row.get("source") or "gemini.google.com/usage",
        "subscription_status": "active",
        "plan": row.get("plan"),
        "subscription_source": row.get("subscription_source"),
        "cached": True,
        "cache_age_seconds": round((now - observed).total_seconds(), 3),
        "cache_stale": False,
        "summary": summary,
        "buckets": buckets,
        "models": row.get("models") if isinstance(row.get("models"), list) else [],
        "unavailable_reason": None,
        "cache": {
            "status": "widget-hit",
            "observed_at": row["observed_at"],
            "age_seconds": round((now - observed).total_seconds(), 3),
            "ttl_seconds": _WIDGET_FALLBACK_MAX_AGE_SECONDS,
        },
    }


def _gemini_payload() -> dict[str, Any] | None:
    has_cookies, cookie_err_code, cookie_err_msg = gemini_app_cookie_status()
    if not has_cookies:
        if cookie_err_code in _GEMINI_LOCAL_ACCESS_ERROR_CODES:
            snapshot = _gemini_widget_snapshot()
            if snapshot is not None:
                return snapshot
        payload: dict[str, Any] = {
            "provider": "gemini",
            "available": False,
            "observed_at": _utc_now(),
            "error": cookie_err_msg or "No Google cookies for gemini.google.com in Chrome",
        }
        if cookie_err_code:
            payload["error_code"] = cookie_err_code
        return payload
    try:
        observed_at, data = live_gemini_app_usage(timeout=5)
        return {
            "provider": "gemini",
            "available": bool(data.get("available", True)),
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "gemini.google.com/usage",
            "subscription_status": data.get("subscription_status", "unknown"),
            "plan": data.get("plan"),
            "subscription_source": data.get("subscription_source"),
            "cached": bool(data.get("cached")),
            "cache_age_seconds": data.get("cache_age_seconds"),
            "cache_stale": bool(data.get("cache_stale")),
            "summary": data.get("summary") or {},
            "buckets": data.get("buckets") or [],
            "models": data.get("models") or [],
            "unavailable_reason": data.get("unavailable_reason"),
        }
    except GeminiAppUsageError as exc:
        err_text = str(exc).lower()
        local_access_err = bool(getattr(exc, "browser_key_unavailable", False)) or any(
            m in err_text for m in ("authorization denied", "operation not permitted", "permission denied", "keychain")
        )
        if local_access_err:
            snapshot = _gemini_widget_snapshot()
            if snapshot is not None:
                return snapshot
        return {"provider": "gemini", "available": False, "observed_at": _utc_now(), "error": str(exc)}


def _google_flow_next_expiring_tranche(data: dict[str, Any]) -> dict[str, Any] | None:
    sub = data.get("subscription_credits")
    if sub is None:
        bal = data.get("balance_total")
        top_up = data.get("top_up_credits") or 0
        if (
            not isinstance(bal, bool)
            and isinstance(bal, (int, float))
            and math.isfinite(bal)
            and bal > 0
            and not top_up
        ):
            rem: float | int = bal
        else:
            return None
    elif isinstance(sub, bool) or not isinstance(sub, (int, float)) or not math.isfinite(sub) or sub <= 0:
        return None
    else:
        rem = sub
    reset_raw = data.get("reset_at") or data.get("reset_time")
    if not reset_raw:
        return None
    return summarize_next_expiring_tranche([
        {"remaining": rem, "granted": data.get("monthly_allowance"), "expires_at": reset_raw}
    ])


def _google_flow_widget_snapshot() -> dict[str, Any] | None:
    """Return the menu bar widget's Google Flow credits when fresh and error-free."""
    row = _widget_cache_provider("google_flow")
    if not isinstance(row, dict):
        return None
    if any(row.get(k) for k in ("error", "stale_reason", "unavailable_reason", "keychain_locked", "browser_key_unavailable")):
        return None
    now = dt.datetime.now(dt.timezone.utc)
    observed = _widget_time(row.get("observed_at"))
    if observed is None or not 0 <= (now - observed).total_seconds() <= _WIDGET_FALLBACK_MAX_AGE_SECONDS:
        return None
    if row.get("balance_total") is None:
        return None
    raw_diag = row.get("profile_diagnostics")
    safe_diag = [
        {k: str(item.get(k) or "") for k in ("profile", "status", "reason")}
        for item in (raw_diag or [])[:16]
        if isinstance(item, dict)
    ] if isinstance(raw_diag, list) else []
    return {
        "provider": "google_flow",
        "available": True,
        "observed_at": row["observed_at"],
        "source": row.get("source") or "flow.google.com RPC nzlxg",
        "browser_profile": row.get("browser_profile"),
        "profile_diagnostics": safe_diag,
        "plan": row.get("plan"),
        "paygate_tier": row.get("paygate_tier"),
        "credit_mode": row.get("credit_mode"),
        "balance_total": row.get("balance_total"),
        "subscription_credits": row.get("subscription_credits"),
        "top_up_credits": row.get("top_up_credits"),
        "monthly_allowance": row.get("monthly_allowance"),
        "daily_remaining": row.get("daily_remaining"),
        "reset_at": row.get("reset_at"),
        "reset_time": row.get("reset_time"),
        "next_expiring_tranche": _google_flow_next_expiring_tranche(row),
        "cache": {
            "status": "widget-hit",
            "observed_at": row["observed_at"],
            "age_seconds": round((now - observed).total_seconds(), 3),
            "ttl_seconds": _WIDGET_FALLBACK_MAX_AGE_SECONDS,
        },
    }


_GOOGLE_FLOW_AUTH_STREAK_LOCK = threading.Lock()
_GOOGLE_FLOW_AUTH_STREAK = 0
_GOOGLE_FLOW_NEEDS_HUMAN_THRESHOLD = 2


def _set_google_flow_auth_streak(reset: bool = False) -> int:
    global _GOOGLE_FLOW_AUTH_STREAK
    with _GOOGLE_FLOW_AUTH_STREAK_LOCK:
        if reset:
            _GOOGLE_FLOW_AUTH_STREAK = 0
            return 0
        _GOOGLE_FLOW_AUTH_STREAK += 1
        return _GOOGLE_FLOW_AUTH_STREAK


def _google_flow_failure_detail(exc: Exception) -> dict[str, Any]:
    detail: dict[str, Any] = {}
    for key in ("stage", "http_status", "redirect_host", "redirect_path", "redirect_chain", "missing_tokens"):
        val = getattr(exc, key, None)
        if val is not None and val != [] and val != "":
            detail[key] = list(val) if isinstance(val, list) else val
    return detail


def _google_flow_payload(*, require_session: bool = False) -> dict[str, Any] | None:
    if not has_google_flow_cookies():
        if require_session:
            return {
                "provider": "google_flow",
                "available": False,
                "observed_at": _utc_now(),
                "error": "No Google cookies for flow.google.com in Chrome",
            }
        return None
    try:
        observed_at, data = live_google_flow_credits(timeout=5)
        diag = data.get("profile_diagnostics") if isinstance(data.get("profile_diagnostics"), list) else []
        denied_profiles = {
            item.get("profile")
            for item in diag
            if isinstance(item, dict) and item.get("status") == "skipped" and item.get("reason") == "cookie_access_denied"
        }
        if denied_profiles:
            snapshot = _google_flow_widget_snapshot()
            if snapshot is not None and snapshot.get("browser_profile") in denied_profiles:
                _set_google_flow_auth_streak(reset=True)
                return snapshot
        _set_google_flow_auth_streak(reset=True)
        return {
            "provider": "google_flow",
            "available": True,
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "flow.google.com RPC nzlxg",
            "browser_profile": data.get("browser_profile"),
            "profile_diagnostics": diag,
            "plan": data.get("plan"),
            "paygate_tier": data.get("paygate_tier"),
            "credit_mode": data.get("credit_mode"),
            "balance_total": data.get("balance_total"),
            "subscription_credits": data.get("subscription_credits"),
            "top_up_credits": data.get("top_up_credits"),
            "monthly_allowance": data.get("monthly_allowance"),
            "daily_remaining": data.get("daily_remaining"),
            "reset_at": data.get("reset_at"),
            "reset_time": data.get("reset_time"),
            "next_expiring_tranche": _google_flow_next_expiring_tranche(data),
        }
    except (GoogleFlowAuthError, GoogleFlowError) as exc:
        diag = getattr(exc, "profile_diagnostics", None)
        diag_list = diag if isinstance(diag, list) else []
        diag_field = {"profile_diagnostics": diag_list} if isinstance(diag, list) else {}
        detail = _google_flow_failure_detail(exc)
        detail_field = {"failure_detail": detail} if detail else {}
        denied_profiles = {
            item.get("profile")
            for item in diag_list
            if isinstance(item, dict) and item.get("status") == "skipped" and item.get("reason") == "cookie_access_denied"
        }
        err_text = str(exc).lower()
        local_access_err = bool(getattr(exc, "browser_key_unavailable", False)) or bool(denied_profiles) or any(
            m in err_text
            for m in (
                "authorization denied",
                "operation not permitted",
                "permission denied",
                "keychain",
                "safe storage",
                "chrome_cookie_permission_denied",
            )
        )
        if local_access_err:
            snapshot = _google_flow_widget_snapshot()
            if snapshot is not None:
                _set_google_flow_auth_streak(reset=True)
                return snapshot
            return {
                "provider": "google_flow",
                "available": False,
                "observed_at": _utc_now(),
                "error_code": getattr(exc, "error_code", None) or "chrome_cookie_permission_denied",
                **diag_field,
                **detail_field,
                **_jsonable_error(exc),
            }
        err_code = getattr(exc, "error_code", None)
        code_field = {"error_code": err_code} if err_code else {}
        streak_field: dict[str, Any] = {}
        if isinstance(exc, GoogleFlowAuthError):
            streak_field["auth_failure_streak"] = _set_google_flow_auth_streak(reset=False)
        return {
            "provider": "google_flow",
            "available": False,
            "observed_at": _utc_now(),
            **code_field,
            **diag_field,
            **detail_field,
            **streak_field,
            **_jsonable_error(exc),
        }
    except Exception as exc:  # noqa: BLE001
        return {"provider": "google_flow", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _llm_api_payload() -> dict[str, Any] | None:
    if not has_llm_api_provider_config():
        return None
    try:
        # live_llm_api_balances returns a single snapshot dict, not a
        # (timestamp, payload) pair like the other providers.
        snapshot = live_llm_api_balances()
        return {
            "provider": "llm_api",
            "available": True,
            "observed_at": snapshot.get("generated_at") or _utc_now(),
            "source": "configured_api_keys",
            "balances": snapshot,
        }
    except Exception as exc:  # noqa: BLE001
        return {"provider": "llm_api", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _copilot_payload() -> dict[str, Any]:
    try:
        observed_at, data = live_copilot_quota(timeout=5)
        summary = data.get("summary") or {}
        return {
            "provider": "copilot",
            "available": bool(data.get("available")),
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "api.github.com copilot_internal/user",
            "subscription_status": data.get("subscription_status", "unknown"),
            "subscription_source": data.get("subscription_source"),
            "access_type_sku": data.get("access_type_sku"),
            "plan": data.get("plan"),
            "plan_label": data.get("plan_label"),
            "unit": data.get("unit"),
            "window": "monthly",
            "remaining_percent": summary.get("remaining_percent"),
            "remaining": summary.get("remaining"),
            "entitlement": summary.get("entitlement"),
            "used": summary.get("used"),
            "overage_permitted": summary.get("overage_permitted"),
            "overage_count": summary.get("overage_count"),
            "reset_time": data.get("reset_time"),
            "summary": summary,
            "buckets": data.get("buckets") or [],
        }
    except (CopilotAuthError, CopilotQuotaError) as exc:
        return {"provider": "copilot", "available": False, "observed_at": _utc_now(), "error": str(exc)}
    except Exception as exc:  # noqa: BLE001
        return {"provider": "copilot", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _grok_widget_snapshot() -> dict[str, Any] | None:
    """Return the menu bar widget's Grok numbers when profile-pinned and fresh."""
    row = _widget_cache_provider("grok")
    profile = grok_widget_profile()
    if not profile or not isinstance(row, dict) or row.get("profile") != profile:
        return None
    if (
        row.get("source") != "grok.com GrokBuildBilling/GetGrokCreditsConfig"
        or any(
            row.get(k)
            for k in (
                "error",
                "stale_reason",
                "page_observed_at",
                "browser_key_unavailable",
                "keychain_locked",
            )
        )
    ):
        return None
    now = dt.datetime.now(dt.timezone.utc)
    observed = _widget_time(row.get("observed_at"))
    reset = _widget_time(row.get("reset"))
    percent = _widget_percent(row.get("left"))
    if (
        row.get("window") != "weekly"
        or percent is None
        or reset is None
        or reset <= now
        or observed is None
        or not 0 <= (now - observed).total_seconds() <= _GROK_WIDGET_MAX_AGE_SECONDS
    ):
        return None
    products = (
        [
            {key: item.get(key) for key in ("product", "display_name", "used_percent")}
            for item in (row.get("products") or [])[:32]
            if isinstance(item, dict) and _widget_percent(item.get("used_percent")) is not None
        ]
        if isinstance(row.get("products"), list)
        else []
    )
    summary = {
        "remaining_percent": percent,
        "used_percent": 100 - percent,
        "reset_time": row["reset"],
        "window": "weekly",
        "product_count": len(products),
    }
    return {
        "provider": "grok",
        "available": True,
        "source": row["source"],
        "observed_at": row["observed_at"],
        "window": "weekly",
        "remaining_percent": percent,
        "used_percent": 100 - percent,
        "reset_time": row["reset"],
        "summary": summary,
        "products": products,
        "cache": {
            "status": "widget-hit",
            "observed_at": row["observed_at"],
            "age_seconds": round((now - observed).total_seconds(), 3),
            "ttl_seconds": _GROK_WIDGET_MAX_AGE_SECONDS,
        },
    }


def _grok_payload() -> dict[str, Any]:
    try:
        observed_at, data = live_grok_usage(timeout=5)
        summary = data.get("summary") or {}
        return {
            "provider": "grok",
            "available": True,
            "observed_at": observed_at.isoformat().replace("+00:00", "Z"),
            "source": data.get("source") or "grok.com",
            **({"page_snapshot": True} if data.get("page_snapshot") else {}),
            "window": summary.get("window") or data.get("period_type"),
            "remaining_percent": summary.get("remaining_percent"),
            "used_percent": summary.get("used_percent"),
            "reset_time": data.get("reset_time"),
            "summary": summary,
            "products": data.get("products") or [],
        }
    except (GrokAuthError, GrokUsageError) as exc:
        err_code = getattr(exc, "error_code", None)
        if err_code in {
            "grok_profile_unavailable",
            "chrome_cookie_permission_denied",
            "keychain_locked",
            "browser_key_unavailable",
        }:
            snapshot = _grok_widget_snapshot()
            if snapshot is not None:
                return snapshot
        payload: dict[str, Any] = {"provider": "grok", "available": False, "observed_at": _utc_now(), "error": str(exc)}
        if err_code:
            payload["error_code"] = err_code
        return payload
    except Exception as exc:  # noqa: BLE001
        return {"provider": "grok", "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}


def _api_credit_widget_fallback(provider: str, record: dict[str, Any]) -> dict[str, Any] | None:
    """Return signed menubar Cookie Bridge api-credit/v1 snapshot ONLY on local Chrome/Keychain permission denial.

    Supports both fresh ``ok`` balances and fresh allowlisted auth-failure records so
    a LaunchAgent TCC permission error never masks a genuine platform session expiry.
    """
    if not isinstance(record, dict) or record.get("status") != "error":
        return None
    if record.get("error_code") not in _API_CREDIT_LOCAL_ACCESS_ERROR_CODES:
        return None
    bridged_map = _widget_cache_provider("api_credits_v1")
    if not isinstance(bridged_map, dict):
        return None
    row = bridged_map.get(provider)
    if (
        not isinstance(row, dict)
        or row.get("contract") != API_CREDIT_CONTRACT
        or row.get("provider") != provider
    ):
        return None
    row_status = row.get("status")
    row_error_code = row.get("error_code")
    is_ok = row_status == "ok"
    is_auth_failure = row_status in {"error", "stale"} and row_error_code in API_CREDIT_BRIDGE_AUTH_ERROR_CODES
    if not (is_ok or is_auth_failure):
        return None
    rec_acct = record.get("account_identity")
    rec_org = record.get("organization_identity")
    row_acct = row.get("account_identity")
    row_org = row.get("organization_identity")
    if (
        not isinstance(rec_acct, dict)
        or not isinstance(rec_org, dict)
        or not isinstance(row_acct, dict)
        or not isinstance(row_org, dict)
        or not rec_acct.get("profile")
        or not rec_org.get("id")
        or row_acct != rec_acct
        or row_org != rec_org
    ):
        return None
    for grants_key in ("grants", "purchased_grants"):
        bucket = row.get(grants_key)
        if bucket is not None and (not isinstance(bucket, list) or not all(isinstance(g, dict) for g in bucket)):
            return None
    sanitized_row = {k: row[k] for k in API_CREDIT_BRIDGE_FIELDS if k in row}
    now = dt.datetime.now(dt.timezone.utc)
    if is_ok:
        observed = _widget_time(sanitized_row.get("observed_at"))
        if observed is None or not -5 <= (now - observed).total_seconds() <= _API_CREDIT_WIDGET_MAX_AGE_SECONDS:
            return None
        result = _spendable_view(
            sanitized_row,
            now_epoch=now.timestamp(),
            status="ok",
            checked_at=str(record.get("checked_at") or _utc_now()),
            error_code=None,
        )
    else:
        checked = _widget_time(sanitized_row.get("checked_at"))
        if (
            checked is None
            or not -5 <= (now - checked).total_seconds() <= _API_CREDIT_AUTH_FAILURE_WIDGET_MAX_AGE_SECONDS
        ):
            return None
        result = _spendable_view(
            sanitized_row,
            now_epoch=now.timestamp(),
            status=str(row_status),
            checked_at=str(sanitized_row.get("checked_at") or record.get("checked_at") or _utc_now()),
            error_code=str(row_error_code),
        )
    result["cache_hit"] = True
    result["bridge_source"] = "widget-bridge"
    return result


def _api_credits_payload() -> dict[str, Any]:
    raw_providers = live_api_credit_balances(timeout=7)
    resolved: dict[str, Any] = {}
    for name, rec in (raw_providers or {}).items():
        fallback = _api_credit_widget_fallback(name, rec) if isinstance(rec, dict) else None
        resolved[name] = fallback if fallback is not None else rec
    return {
        "contract": API_CREDIT_CONTRACT,
        "providers": resolved,
    }


def _api_credits_timeout_payload() -> dict[str, Any]:
    checked_at = _utc_now()
    providers = {}
    for provider, billing_url in API_CREDIT_BILLING_URLS.items():
        providers[provider] = {
            "contract": API_CREDIT_CONTRACT,
            "provider": provider,
            "status": "error",
            "account_identity": {"profile": None, "label": None},
            "organization_identity": {"id": None, "name": None},
            "binding_status": "unknown",
            "currency": None,
            "promotional_balance": None,
            "purchased_balance": None,
            "total": None,
            "grants": None,
            "observed_at": None,
            "checked_at": checked_at,
            "source_updated_at": None,
            "source": "unavailable",
            "error_code": "aggregate_timeout",
            "next_grant_at": None,
            "usage_restrictions": None,
            "billing_url": billing_url,
        }
    return {"contract": API_CREDIT_CONTRACT, "providers": providers}


def _record_last_good(name: str, payload: Any) -> None:
    if name == "api_credits":
        return
    if not isinstance(payload, dict) or payload.get("available") is not True:
        return
    if payload.get("stale") or payload.get("cache_stale") is True:
        return
    if name == "google" and (payload.get("summary") or {}).get("quota_state") != "live":
        return
    if _widget_time(payload.get("observed_at")) is None:
        return
    with _PROBE_LOCK:
        _LAST_GOOD_PROVIDERS[name] = (time.monotonic(), copy.deepcopy(payload))


def _stale_fallback(name: str, reason: str, error_text: str) -> dict[str, Any] | None:
    if name == "api_credits":
        return None
    with _PROBE_LOCK:
        entry = _LAST_GOOD_PROVIDERS.get(name)
    if entry is None:
        return None
    saved_at, snapshot = entry
    mono_age = time.monotonic() - saved_at
    obs_dt = _widget_time(snapshot.get("observed_at"))
    if obs_dt is None:
        return None
    obs_age = (dt.datetime.now(dt.timezone.utc) - obs_dt).total_seconds()
    if (
        mono_age < 0
        or mono_age > STALE_FALLBACK_MAX_AGE_SECONDS
        or obs_age < -5
        or obs_age > STALE_FALLBACK_MAX_AGE_SECONDS
    ):
        return None
    result = copy.deepcopy(snapshot)
    if name == "runninghub":
        result["next_expiring_tranche"] = _runninghub_next_expiring_tranche(result)
    elif name == "google_flow":
        result["next_expiring_tranche"] = _google_flow_next_expiring_tranche(result)
    elif name == "codex":
        result = _refresh_codex_tranche(result)
    result["stale"] = True
    result["stale_reason"] = reason
    result["stale_error"] = error_text
    result["cache"] = {
        "status": "stale-fallback",
        "observed_at": result.get("observed_at"),
        "age_seconds": round(max(0.0, mono_age, obs_age), 3),
        "ttl_seconds": STALE_FALLBACK_MAX_AGE_SECONDS,
    }
    return result


def _is_transient_probe_error(payload: Any) -> bool:
    if not isinstance(payload, dict) or payload.get("available") is not False:
        return False
    if payload.get("keychain_locked") or payload.get("browser_key_unavailable"):
        return False
    error_code = str(payload.get("error_code") or "").lower()
    if error_code and any(word in error_code for word in ("auth", "permission", "binding", "mismatch", "session", "keychain", "cookie")):
        return False
    text = str(payload.get("error") or "").lower()
    if any(word in text for word in _AUTH_ERROR_MARKERS):
        return False
    return any(marker in text for marker in _TRANSIENT_ERROR_MARKERS)


def _submit_probe(name: str, fn: Any, *, key: str | None = None) -> tuple[concurrent.futures.Future, bool]:
    """Submit or reuse an in-flight probe; returns ``(future, already_overdue)``."""
    slot = key or name
    now_mono = time.monotonic()
    with _PROBE_LOCK:
        existing = _PROBE_IN_FLIGHT.get(slot)
        if existing is not None:
            existing_fn, existing_fut, started_at = existing
            age = now_mono - started_at
            if existing_fn is fn and not existing_fut.done() and age < PROBE_IN_FLIGHT_EVICT_SECONDS:
                return existing_fut, age >= AGGREGATE_DEADLINE_SECONDS
        fut: concurrent.futures.Future = concurrent.futures.Future()
        _PROBE_IN_FLIGHT[slot] = (fn, fut, now_mono)

    def _run() -> None:
        try:
            payload = fn()
        except Exception as exc:  # noqa: BLE001
            payload = {"provider": name, "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}
        _record_last_good(name, payload)
        with _PROBE_LOCK:
            cur = _PROBE_IN_FLIGHT.get(slot)
            if cur is not None and cur[1] is fut:
                _PROBE_IN_FLIGHT.pop(slot, None)
        if not fut.done():
            fut.set_result(payload)

    thread = threading.Thread(target=_run, name=f"ai-limit-probe-{name}", daemon=True)
    try:
        thread.start()
    except Exception as exc:  # noqa: BLE001
        with _PROBE_LOCK:
            cur = _PROBE_IN_FLIGHT.get(slot)
            if cur is not None and cur[1] is fut:
                _PROBE_IN_FLIGHT.pop(slot, None)
        if not fut.done():
            fut.set_result({"provider": name, "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)})
    return fut, False


def _codex_probe_safe() -> dict[str, Any]:
    return _codex_payload(allow_app_server=False)


def _codex_probe_app_server() -> dict[str, Any]:
    return _codex_payload(allow_app_server=True)


_PROVIDER_HUMAN_ACTIONS: dict[str, str] = {
    "claude": "在 Chrome Default 打开 https://claude.ai/settings/usage 重新登录",
    "codex": "执行 codex login 或在 Chrome 打开 https://chatgpt.com/codex/settings/usage 重新登录",
    "google_flow": "在 Chrome 打开 https://flow.google.com/ 重新登录 Google Flow",
    "gemini": "在 Chrome 打开 https://gemini.google.com/usage 重新登录 Gemini App",
    "google": "确认本机 agy / Antigravity OAuth 登录状态有效",
    "grok": "在 Chrome 打开 https://grok.com/ 重新登录 Grok",
    "copilot": "执行 gh auth login 重新登录 GitHub Copilot",
    "cloudflare": "在 Chrome 打开 https://dash.cloudflare.com/ 重新登录 Cloudflare",
    "deepseek": "检查本机 DEEPSEEK_API_KEY 配置",
    "venice": "检查本机 VENICE_API_KEY 配置",
    "runninghub": "检查本机 RUNNINGHUB_API_KEY 配置",
}
_API_CREDIT_HUMAN_ACTIONS: dict[str, str] = {
    "claude": "在 Chrome 打开 https://platform.claude.com/settings/billing 刷新 Claude API 账单页",
    "openai": "在 Chrome 打开 https://platform.openai.com/settings/organization/billing/overview 刷新 OpenAI API 账单页",
    "google": "在 Chrome 打开 https://me.developers.google.com/benefits 刷新 Google API 赠金页",
}
_PERMISSION_DENIED_ACTION = (
    "确认 /Applications/ai-limit.app 正在运行且拥有 macOS Full Disk Access 与 Chrome Safe Storage 权限"
    "（勿向通用 Python 授权）"
)


def _is_zero_percent(value: Any) -> bool:
    return not isinstance(value, bool) and isinstance(value, (int, float)) and math.isfinite(value) and value <= 0


def _has_future_reset(value: Any, now: dt.datetime) -> bool:
    parsed = _widget_time(value)
    return parsed is not None and parsed > now


def _waiting_reset_buckets(name: str, payload: dict[str, Any]) -> list[str]:
    if payload.get("available") is not True:
        return []
    now = dt.datetime.now(dt.timezone.utc)
    found: list[str] = []

    def _add(label: str) -> None:
        if label and label not in found:
            found.append(label)

    if _is_zero_percent(payload.get("remaining_percent")) and _has_future_reset(payload.get("reset_time"), now):
        _add(str(payload.get("window") or "primary"))
    if _is_zero_percent(payload.get("5h_left")) and _has_future_reset(payload.get("5h_reset"), now):
        _add("5h")
    if _is_zero_percent(payload.get("7d_left")) and _has_future_reset(payload.get("7d_reset"), now):
        _add("7d")
    for key in ("five_hour", "weekly", "summary", "primary"):
        block = payload.get(key)
        if isinstance(block, dict) and _is_zero_percent(block.get("remaining_percent")) and _has_future_reset(block.get("reset_time"), now):
            _add(key)
    for list_key in ("buckets", "groups", "weekly_models"):
        items = payload.get(list_key)
        if not isinstance(items, list):
            continue
        for item in items:
            if not isinstance(item, dict):
                continue
            if item.get("has_quota") is False or item.get("unlimited") is True:
                continue
            entitlement = item.get("entitlement")
            if not isinstance(entitlement, bool) and isinstance(entitlement, (int, float)) and entitlement <= 0:
                continue
            if _is_zero_percent(item.get("remaining_percent")) and _has_future_reset(item.get("reset_time"), now):
                label = str(
                    item.get("bucket_id")
                    or item.get("model")
                    or item.get("group_id")
                    or item.get("display_name")
                    or list_key
                )
                _add(label)
    return found


def _provider_is_waiting_reset(name: str, payload: dict[str, Any]) -> bool:
    return bool(_waiting_reset_buckets(name, payload))


def _classify_error_class(payload: dict[str, Any]) -> str:
    if payload.get("keychain_locked") or payload.get("browser_key_unavailable"):
        return "permission_denied"
    error_code = str(payload.get("error_code") or "").strip().lower()
    err = str(payload.get("error") or "").strip().lower()
    if error_code in {
        "chrome_cookie_permission_denied",
        "platform_profile_access_denied",
        "google_credit_cookie_unavailable",
        "google_platform_profile_unavailable",
        "keychain_locked",
        "browser_key_unavailable",
        "grok_profile_unavailable",
        "gemini_cookie_unavailable",
    }:
        return "permission_denied"
    if error_code in {
        "google_flow_tokens_missing",
        "google_flow_unexpected_redirect",
        "google_flow_rpc_redirect",
    }:
        return "upstream_error"
    if any(
        m in err or m in error_code
        for m in (
            "authorization denied",
            "operation not permitted",
            "permission denied",
            "keychain",
            "safe storage",
            "full disk access",
        )
    ):
        return "permission_denied"
    if (
        error_code in {"aggregate_timeout", "timeout", "google_credit_timeout", "singleflight_timeout"}
        or "timeout" in error_code
        or any(m in err for m in ("timed out", "timeout", "deadline", "超时"))
    ):
        return "timeout"
    if (
        error_code in API_CREDIT_BRIDGE_AUTH_ERROR_CODES
        or any(tok in error_code for tok in ("auth_expired", "session_expired", "session_invalid"))
        or any(
            m in err
            for m in (
                "account_session_invalid",
                "session_invalid",
                "expired",
                "401",
                "403",
                "unauthorized",
                "forbidden",
                "invalid_grant",
                "token revoked",
                "access_denied",
                "失效",
                "过期",
            )
        )
    ):
        return "auth_expired"
    if error_code in {"gemini_session_missing", "not_logged_in", "no_session", "missing_api_key"} or any(
        m in err
        for m in (
            "sign-in required",
            "sign in required",
            "please sign in",
            "please log in",
            "login required",
            "not logged in",
            "no claude browser session",
            "no google cookies",
            "no cookies",
            "cookies not found",
            "missing api key",
            "not configured",
            "登录 cookie",
            "浏览器登录",
            "chrome 登录",
            "未登录",
            "请先登录",
        )
    ):
        return "not_logged_in"
    if error_code in {
        "google_flow_tokens_missing",
        "google_flow_unexpected_redirect",
        "google_flow_rpc_redirect",
    } or any(
        m in err
        for m in (
            "http 500",
            "http 502",
            "http 503",
            "http 504",
            "bad gateway",
            "service unavailable",
            "gateway timeout",
            "rate limit",
            "429",
            "connection reset",
            "broken pipe",
            "network unreachable",
            "name or service not known",
            "nodename nor servname",
            "upstream",
        )
    ):
        return "upstream_error"
    return "upstream_error" if "http " in err else "unknown_error"


def _annotate_provider_status(name: str, payload: dict[str, Any] | None) -> dict[str, Any] | None:
    if not isinstance(payload, dict):
        return payload
    out = dict(payload)
    if out.get("available") is True:
        buckets = _waiting_reset_buckets(name, out)
        waiting = bool(buckets)
        out["waiting_reset"] = waiting
        out["waiting_reset_buckets"] = buckets
        out["error_class"] = "waiting_reset" if waiting else None
        out["needs_human"] = False
        out["human_action"] = None
        return out
    err_class = _classify_error_class(out)
    out["waiting_reset"] = False
    out["waiting_reset_buckets"] = []
    out["error_class"] = err_class
    needs_human = err_class in {"auth_expired", "not_logged_in", "permission_denied"}
    if name == "google_flow" and err_class in {"auth_expired", "not_logged_in"}:
        streak = out.get("auth_failure_streak")
        if isinstance(streak, int) and not isinstance(streak, bool) and streak < _GOOGLE_FLOW_NEEDS_HUMAN_THRESHOLD:
            needs_human = False
    out["needs_human"] = needs_human
    if err_class == "permission_denied":
        out["human_action"] = _PERMISSION_DENIED_ACTION
    elif needs_human:
        out["human_action"] = _PROVIDER_HUMAN_ACTIONS.get(name, f"检查并重新登录 {name} 账户")
    else:
        out["human_action"] = None
    return out


def _annotate_api_credit_record(name: str, record: dict[str, Any]) -> dict[str, Any]:
    out = dict(record)
    if out.get("status") == "ok" or (
        out.get("status") == "stale" and not out.get("error_code") and not out.get("error")
    ):
        out["waiting_reset"] = False
        out["error_class"] = None
        out["needs_human"] = False
        out["human_action"] = None
        return out
    err_class = _classify_error_class(out)
    out["waiting_reset"] = False
    out["error_class"] = err_class
    # Local background LaunchAgent Python intentionally lacks macOS FDA/Keychain
    # access for api_credits; keep error_class="permission_denied" visible without
    # flagging needs_human=True so dashboards do not repeatedly nag the user.
    needs_human = err_class in {"auth_expired", "not_logged_in"}
    out["needs_human"] = needs_human
    if needs_human:
        out["human_action"] = _API_CREDIT_HUMAN_ACTIONS.get(name, f"刷新 {name} API 账单页")
    else:
        out["human_action"] = None
    return out


def _widget_bridge_status() -> dict[str, Any]:
    """Report liveness and freshness of the Team-signed menubar Cookie Bridge cache."""
    path = _CLAUDE_WIDGET_CACHE_PATH
    cache_file = path.name
    ttl = _WIDGET_BRIDGE_TTL_SECONDS

    def _fail(status: str) -> dict[str, Any]:
        return {
            "status": status,
            "healthy": False,
            "cache_file": cache_file,
            "observed_at": None,
            "age_seconds": None,
            "ttl_seconds": ttl,
            "fresh_providers": [],
        }

    try:
        info = path.lstat()
        if not stat.S_ISREG(info.st_mode):
            return _fail("missing")
        if info.st_size > _CLAUDE_WIDGET_MAX_BYTES:
            return _fail("unreadable")
        with path.open("rb") as handle:
            blob = handle.read(_CLAUDE_WIDGET_MAX_BYTES + 1)
        if len(blob) > _CLAUDE_WIDGET_MAX_BYTES:
            return _fail("unreadable")
        raw = json.loads(blob.decode("utf-8"))
        if not isinstance(raw, dict):
            return _fail("unreadable")
    except FileNotFoundError:
        return _fail("missing")
    except (OSError, ValueError, UnicodeDecodeError):
        return _fail("unreadable")

    now = dt.datetime.now(dt.timezone.utc)
    now_ts = now.timestamp()
    cached_at = raw.get("cached_at")
    if isinstance(cached_at, bool) or not isinstance(cached_at, (int, float)) or not math.isfinite(cached_at):
        cached_ts = info.st_mtime
    else:
        cached_ts = float(cached_at)
    try:
        observed_at = dt.datetime.fromtimestamp(cached_ts, tz=dt.timezone.utc).isoformat().replace("+00:00", "Z")
    except (OverflowError, OSError, ValueError):
        return _fail("unreadable")
    age_seconds = round(max(0.0, now_ts - cached_ts), 3)
    fresh_providers: list[str] = []
    for key, val in raw.items():
        if not isinstance(val, dict):
            continue
        if any(val.get(e) for e in ("error", "stale_reason", "unavailable_reason", "keychain_locked", "browser_key_unavailable")):
            continue
        obs = _widget_time(val.get("observed_at"))
        if obs is not None and -5 <= (now - obs).total_seconds() <= ttl:
            fresh_providers.append(key)
    fresh_providers.sort()
    status = "ok" if -5 <= (now_ts - cached_ts) <= ttl else "stale"
    return {
        "status": status,
        "healthy": status == "ok",
        "cache_file": cache_file,
        "observed_at": observed_at,
        "age_seconds": age_seconds,
        "ttl_seconds": ttl,
        "fresh_providers": fresh_providers,
    }


def quota_payload(*, allow_app_server: bool = False) -> dict[str, Any]:
    # Provider probes are independent remote operations. Deduplicate in-flight
    # probes per provider (preventing hung sockets from accumulating threads or
    # blocking subsequent requests), isolate them behind one bounded aggregate
    # deadline, and fall back to a fresh-enough last-good reading marked stale
    # on transient timeout.
    probes = [
        ("claude", "claude", _claude_payload),
        ("codex", "codex:app_server" if allow_app_server else "codex",
         _codex_probe_app_server if allow_app_server else _codex_probe_safe),
        ("deepseek", "deepseek", _deepseek_payload),
        ("venice", "venice", _venice_payload),
        ("runninghub", "runninghub", _runninghub_payload),
        ("cloudflare", "cloudflare", _cloudflare_payload),
        ("google", "google", _google_payload),
        ("gemini", "gemini", _gemini_payload),
        ("google_flow", "google_flow", _google_flow_payload),
        ("llm_api", "llm_api", _llm_api_payload),
        ("copilot", "copilot", _copilot_payload),
        ("grok", "grok", _grok_payload),
        ("api_credits", "api_credits", _api_credits_payload),
    ]
    futures: dict[concurrent.futures.Future, str] = {}
    overdue_names: list[str] = []
    for name, slot, probe in probes:
        fut, already_overdue = _submit_probe(name, probe, key=slot)
        if already_overdue:
            overdue_names.append(name)
        else:
            futures[fut] = name
    done, pending = concurrent.futures.wait(futures, timeout=AGGREGATE_DEADLINE_SECONDS) if futures else (set(), set())
    providers: dict[str, Any] = {}
    for future in done:
        name = futures[future]
        try:
            payload = copy.deepcopy(future.result())
        except Exception as exc:  # noqa: BLE001
            payload = {"provider": name, "available": False, "observed_at": _utc_now(), **_jsonable_error(exc)}
        if payload is not None:
            if _is_transient_probe_error(payload):
                fallback = _stale_fallback(name, "probe_error", str(payload.get("error") or ""))
                if fallback is not None:
                    payload = fallback
            providers[name] = payload
    timed_out_names = [futures[future] for future in pending] + overdue_names
    for name in timed_out_names:
        if name == "api_credits":
            providers[name] = _api_credits_timeout_payload()
        else:
            timeout_msg = f"aggregate probe exceeded {AGGREGATE_DEADLINE_SECONDS:g}s deadline"
            fallback = _stale_fallback(name, "aggregate_timeout", timeout_msg)
            providers[name] = fallback if fallback is not None else {
                "provider": name,
                "available": False,
                "observed_at": _utc_now(),
                "error": timeout_msg,
            }
    api_credits = providers.pop("api_credits", None)
    if not isinstance(api_credits, dict) or api_credits.get("contract") != API_CREDIT_CONTRACT:
        api_credits = _api_credits_timeout_payload()
    if isinstance(api_credits.get("providers"), dict):
        api_credits = dict(api_credits)
        api_credits["providers"] = {
            k: _annotate_api_credit_record(k, v) if isinstance(v, dict) else v
            for k, v in api_credits["providers"].items()
        }
    if api_credits.get("contract") == API_CREDIT_CONTRACT:
        claude_credit = (api_credits.get("providers") or {}).get("claude")
        claude_payload = providers.get("claude")
        if isinstance(claude_credit, dict) and isinstance(claude_payload, dict):
            claude_copy = dict(claude_payload)
            claude_copy["api_credit_v1"] = claude_credit
            claude_copy["api_credit"] = claude_api_credit_legacy(claude_credit)
            providers["claude"] = claude_copy
    annotated_providers = {
        name: _annotate_provider_status(name, data)
        for name, data in providers.items()
    }
    now_iso = _utc_now()
    return {
        "module": "ai-limit-local-api",
        "observed_at": now_iso,
        "generated_at": now_iso,
        "cache_age_seconds": 0.0,
        "widget_bridge": _widget_bridge_status(),
        "providers": annotated_providers,
        "api_credits": api_credits,
    }


def _serve_quota_payload(*, allow_app_server: bool = False, fresh: bool = False) -> dict[str, Any]:
    cache_key = bool(allow_app_server)
    ttl = max(0.0, AGGREGATE_SHORT_CACHE_SECONDS)
    now_mono = time.monotonic()
    if not fresh and ttl > 0:
        with _PROBE_LOCK:
            entry = _AGGREGATE_RESPONSE_CACHE.get(cache_key)
        if entry is not None:
            saved_mono, cached_payload = entry
            age = now_mono - saved_mono
            if 0 <= age <= ttl:
                result = copy.deepcopy(cached_payload)
                result["cache_age_seconds"] = round(age, 3)
                result["cache_hit"] = True
                return result
    payload = quota_payload(allow_app_server=cache_key)
    payload.setdefault("generated_at", payload.get("observed_at") or _utc_now())
    payload["cache_age_seconds"] = 0.0
    payload["cache_hit"] = False
    if ttl > 0:
        with _PROBE_LOCK:
            _AGGREGATE_RESPONSE_CACHE[cache_key] = (time.monotonic(), copy.deepcopy(payload))
    return payload


class Handler(BaseHTTPRequestHandler):
    server_version = "ai-limit-local-api/0"

    def setup(self) -> None:
        super().setup()
        try:
            self.request.settimeout(HTTP_CLIENT_SOCKET_TIMEOUT_SECONDS)
        except OSError:
            pass

    def do_GET(self) -> None:  # noqa: N802
        parsed = urlparse(self.path)
        params = parse_qs(parsed.query)
        allow_app_server = _as_bool((params.get("allow_app_server") or [None])[0])
        fresh = _as_bool((params.get("fresh") or [None])[0])

        if parsed.path == "/page-sync":
            from pathlib import Path
            body = Path(__file__).with_name("page_sync.html").read_bytes()
            try:
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Referrer-Policy", "no-referrer")
                self.end_headers()
                self.wfile.write(body)
            except (BrokenPipeError, ConnectionResetError, TimeoutError, OSError):
                return
            return
        if parsed.path == "/health":
            self._write_json({
                "module": "ai-limit-local-api",
                "status": "ready",
                "observed_at": _utc_now(),
                "version": __version__,
                "build": __build_version__,
                "widget_bridge": _widget_bridge_status(),
            })
            return
        if parsed.path in {"/quota", "/v1/quota"}:
            self._write_json(_serve_quota_payload(allow_app_server=allow_app_server, fresh=fresh))
            return
        if parsed.path in {"/quota/codex", "/v1/quota/codex"}:
            self._write_json(_annotate_provider_status("codex", _codex_payload(allow_app_server=allow_app_server)))
            return
        if parsed.path in {"/quota/claude", "/v1/quota/claude"}:
            self._write_json(_annotate_provider_status("claude", _claude_payload()))
            return
        if parsed.path in {"/quota/copilot", "/v1/quota/copilot"}:
            self._write_json(_annotate_provider_status("copilot", _copilot_payload()))
            return
        if parsed.path in {"/quota/grok", "/v1/quota/grok"}:
            self._write_json(_annotate_provider_status("grok", _grok_payload()))
            return
        if parsed.path in {"/quota/venice", "/v1/quota/venice"}:
            self._write_json(_annotate_provider_status("venice", _venice_payload(require_key=True)))
            return
        if parsed.path in {"/quota/runninghub", "/v1/quota/runninghub"}:
            self._write_json(_annotate_provider_status("runninghub", _runninghub_payload(require_key=True)))
            return
        if parsed.path in {"/quota/cloudflare", "/v1/quota/cloudflare"}:
            self._write_json(_annotate_provider_status("cloudflare", _cloudflare_payload(require_session=True)))
            return
        if parsed.path in {"/quota/google-flow", "/v1/quota/google-flow"}:
            self._write_json(_annotate_provider_status("google_flow", _google_flow_payload(require_session=True)))
            return
        self._write_json({"error": "not_found", "path": parsed.path}, status=404)

    def log_message(self, fmt: str, *args: Any) -> None:
        if _as_bool(os.environ.get("AI_LIMIT_API_LOG_REQUESTS")):
            super().log_message(fmt, *args)

    def _write_json(self, payload: dict[str, Any], *, status: int = 200) -> None:
        body = json.dumps(payload, ensure_ascii=False, indent=2).encode("utf-8")
        try:
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        except (BrokenPipeError, ConnectionResetError, TimeoutError, OSError):
            return


class _BoundedHTTPServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True
    request_queue_size = 32


def run(host: str = DEFAULT_HOST, port: int = DEFAULT_PORT) -> None:
    server = _BoundedHTTPServer((host, port), Handler)
    print(f"ai-limit local API listening on http://{host}:{port}", flush=True)
    server.serve_forever()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Run ai-limit local read-only JSON API")
    parser.add_argument("--host", default=os.environ.get("AI_LIMIT_API_HOST", DEFAULT_HOST))
    parser.add_argument("--port", type=int, default=int(os.environ.get("AI_LIMIT_API_PORT", DEFAULT_PORT)))
    args = parser.parse_args(argv)
    run(host=args.host, port=args.port)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

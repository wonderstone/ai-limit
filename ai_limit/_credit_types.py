"""Shared lightweight types and tranche helpers for credit collectors (breaks import cycles)."""
from __future__ import annotations

from datetime import datetime
import math
import time
from typing import Any

API_CREDIT_MAX_GRANTS = 256

API_CREDIT_BRIDGE_AUTH_ERROR_CODES = frozenset({
    "platform_auth_expired",
    "auth_unavailable",
    "google_platform_auth_unavailable",
    "session_expired",
    "account_session_invalid",
    "auth_expired",
    "token_expired",
})

API_CREDIT_BRIDGE_FIELDS = (
    "contract",
    "provider",
    "status",
    "account_identity",
    "organization_identity",
    "binding_status",
    "currency",
    "promotional_balance",
    "purchased_balance",
    "total",
    "grants",
    "purchased_grants",
    "observed_at",
    "checked_at",
    "source_updated_at",
    "source",
    "error_code",
    "refresh_error_code",
    "next_grant_at",
    "usage_restrictions",
    "billing_url",
)


class _CollectorError(Exception):
    def __init__(self, error_code: str, *, mismatch: bool = False):
        super().__init__(error_code)
        self.error_code = error_code
        self.mismatch = mismatch


def _number(value: Any) -> float | None:
    if isinstance(value, bool) or value is None:
        return None
    try:
        number = float(value)
    except (TypeError, ValueError, OverflowError):
        return None
    return number if math.isfinite(number) else None


def _parse_expiry(value: Any) -> float | None:
    if not isinstance(value, str):
        return None
    try:
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None
    if parsed.tzinfo is None:
        return None
    return parsed.timestamp()


def summarize_next_expiring_tranche(
    tranches: Any,
    *,
    now_epoch: float | None = None,
) -> dict[str, Any] | None:
    """Summarize the earliest active spendable tranche (FIFO) for overlap/expiry tracking."""
    if not isinstance(tranches, list) or not tranches:
        return None
    if now_epoch is None:
        now = time.time()
    else:
        if isinstance(now_epoch, bool) or not isinstance(now_epoch, (int, float)) or not math.isfinite(float(now_epoch)):
            return None
        now = float(now_epoch)
    active: list[tuple[float, str, float, float | None]] = []
    for item in tranches:
        if not isinstance(item, dict):
            continue
        if item.get("expired") is True or item.get("spendable") is False:
            continue
        rem = _number(item.get("remaining"))
        if rem is None or rem <= 0:
            continue
        exp_raw = str(item.get("expires_at") or "").strip()
        exp_ts = _parse_expiry(exp_raw)
        if exp_ts is None or exp_ts <= now:
            continue
        granted = _number(item.get("granted"))
        active.append((exp_ts, exp_raw, rem, granted))
    if not active:
        return None
    min_ts = min(row[0] for row in active)
    earliest_rows = [row for row in active if abs(row[0] - min_ts) < 1.0]
    earliest_raw = earliest_rows[0][1]
    rem_sum = sum(row[2] for row in earliest_rows)
    granted_vals = [row[3] for row in earliest_rows]
    granted_sum = sum(v for v in granted_vals if v is not None) if all(v is not None for v in granted_vals) else None
    hours_to_expire = max(0.0, round((min_ts - now) / 3600.0, 2))
    if hours_to_expire <= 24.0:
        urgency = "red"
    elif hours_to_expire <= 48.0:
        urgency = "yellow"
    else:
        urgency = "normal"
    return {
        "remaining": round(rem_sum, 2),
        "granted": round(granted_sum, 2) if granted_sum is not None else None,
        "expires_at": earliest_raw,
        "hours_to_expire": hours_to_expire,
        "overlap_count": len(active),
        "urgency": urgency,
    }

"""Pure storage and validation helpers for user-imported website readings."""
from __future__ import annotations

import json
import math
import os
from datetime import date, datetime, timezone
from pathlib import Path

SOURCES = {
    "grok": "https://grok.com/?_s=usage",
    "openai": "https://platform.openai.com/settings/organization/billing/overview",
}
FORMAT = "ai-limit.page/v1"


def directory():
    return Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config") / "ai-limit"


def instant(text):
    if not isinstance(text, str) or len(text) > 40:
        raise ValueError("Invalid timestamp")
    dt = datetime.fromisoformat(text.replace("Z", "+00:00"))
    if dt.tzinfo is None:
        raise ValueError("Timezone required")
    return dt


def validate(data):
    if not isinstance(data, dict) or data.get("format") != FORMAT:
        raise ValueError("Expected an ai-limit website reading")
    provider = data.get("provider")
    if provider not in SOURCES or data.get("source") != SOURCES[provider]:
        raise ValueError("Unknown page")
    observed = instant(data.get("observed_at"))
    if observed.timestamp() > datetime.now(timezone.utc).timestamp() + 5:
        raise ValueError("Reading is in the future")
    account = data.get("account")
    if not isinstance(account, str) or not 0 < len(account.strip()) <= 160:
        raise ValueError("Missing page account")
    clean = dict(format=FORMAT, source=SOURCES[provider], provider=provider,
                 account=account.strip(), observed_at=observed.isoformat())
    if provider == "openai":
        total = data.get("total")
        if type(total) not in (float, int) or abs(total) > 1e10 or not math.isfinite(total) or data.get("currency") != "USD":
            raise ValueError("Invalid USD balance")
        clean.update(total=total, currency="USD")
        if data.get("next_expiry"):
            clean["next_expiry"] = date.fromisoformat(data["next_expiry"]).isoformat()
    else:
        used = data.get("used_percent")
        reset = instant(data.get("reset_time"))
        if type(used) not in (int, float) or not 0 <= used <= 100 or not 0 < (reset-observed).total_seconds() <= 8*86400:
            raise ValueError("Invalid weekly usage or reset")
        clean.update(used_percent=used, reset_time=reset.isoformat())
    return clean


def load(provider, config_dir=None):
    path = (config_dir or directory()) / ("page-" + provider + ".json")
    try:
        with path.open("rb") as f:
            raw = f.read(4097)
    except FileNotFoundError:
        return None
    if len(raw) > 4096:
        raise ValueError("Oversized reading")
    wrapper = json.loads(raw)
    if not isinstance(wrapper, dict) or not isinstance(wrapper.get("reading"), dict):
        raise ValueError("Invalid saved reading")
    clean = validate(wrapper["reading"])
    if clean["provider"] != provider or not isinstance(wrapper["binding"], list):
        raise ValueError("Invalid saved binding")
    return clean, wrapper["binding"]

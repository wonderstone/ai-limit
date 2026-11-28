"""Small user-imported observations from visible billing and usage pages."""
from __future__ import annotations

import json
import math
import os
import tempfile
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


def grok_binding():
    try:
        return [(directory() / "grok-chrome-profile").read_text().strip()]
    except FileNotFoundError:
        return [""]


def save(data):
    reading = validate(data)
    provider = reading["provider"]
    if provider == "openai":
        from ai_limit.api_credits import configured_api_credit_binding
        cfg = configured_api_credit_binding(provider)
        if not cfg.configured or reading["account"] != cfg.organization_name:
            raise ValueError("Organization differs from the configured OpenAI organization")
        binding = [cfg.profile, cfg.organization_id, cfg.organization_name]
    else:
        binding = grok_binding()
        if not binding[0]:
            raise ValueError("Configure the Grok Chrome profile first")
    prior = load(provider)
    if prior and prior[1] == binding:
        if prior[0]["account"] != reading["account"] or instant(prior[0]["observed_at"]) > instant(reading["observed_at"]):
            raise ValueError("Different account or older reading")
    root = directory()
    root.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(dir=root)
    try:
        with os.fdopen(fd, "w") as f:
            json.dump({"reading": reading, "binding": binding}, f, allow_nan=False)
        os.replace(tmp, root / ("page-" + provider + ".json"))
    finally:
        Path(tmp).unlink(missing_ok=True)
    return reading


def grok_snapshot():
    saved = load("grok")
    if saved is None:
        return None
    r, binding = saved
    if binding != grok_binding():
        raise ValueError("Grok page profile mismatch")
    if instant(r["reset_time"]) <= datetime.now(timezone.utc):
        raise ValueError("Previous Grok week ended; sync the usage page")
    return instant(r["observed_at"]), {
        "source": r["source"], "page_snapshot": True, "reset_time": r["reset_time"],
        "summary": {"window": "weekly", "remaining_percent": 100 - r["used_percent"],
                    "used_percent": r["used_percent"], "reset_time": r["reset_time"]},
    }

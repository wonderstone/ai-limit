"""Small user-imported observations from visible billing and usage pages."""
from __future__ import annotations

import json
import os
import tempfile
from datetime import datetime, timezone
from pathlib import Path

from ai_limit._page_store import FORMAT, SOURCES, directory, instant, load, validate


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

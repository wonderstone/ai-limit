"""Export one domain's cookies from one named Chrome profile to a Netscape
cookies.txt, for tools such as yt-dlp that need a login the browser keeps
renewed.

Red lines (credentials):
- Only domains, profiles and output directories on the allowlist in
  ``~/.config/ai-limit/cookie-export.json`` are served; anything else is
  refused before any cookie is read.
- Cookie names and values are never printed, logged or put in receipts. The
  receipt carries counts and one reason code only.
- The output file is 0600, written atomically (temp file in the same
  directory, fsync, rename); the previous file is kept as ``<name>.prev``.
  An empty or degraded jar (missing the domain's auth cookies) is refused and
  the old file stays in place.

Decryption reuses the same path as the quota readers: ``browser_cookie3`` with
the ``Chrome Safe Storage`` keychain item. Run it through the signed app
(``/Applications/ai-limit.app/Contents/MacOS/ai-limit export-cookies ...``)
so it uses the grants that app already holds.

Usage::

    export-cookies --profile "Profile 3" --domain youtube.com \
        --out ~/.infoweave/secrets/youtube-cookies.txt
    export-cookies --list-profiles
    export-cookies --scheduled          # run the configured jobs if due
"""
from __future__ import annotations

import argparse
import datetime
import json
import os
import pathlib
import sys
import time
from dataclasses import dataclass, field
from typing import Callable, Iterable

CONFIG_PATH = pathlib.Path.home() / ".config" / "ai-limit" / "cookie-export.json"
LOG_PATH = pathlib.Path.home() / "Library" / "Logs" / "ai-limit" / "cookie-export.jsonl"
STATE_PATH = pathlib.Path.home() / ".config" / "ai-limit" / "cookie-export-state.json"
CHROME_ROOTS = {
    "Chrome": pathlib.Path.home() / "Library" / "Application Support" / "Google" / "Chrome",
    "Chrome Canary": pathlib.Path.home() / "Library" / "Application Support" / "Google" / "Chrome Canary",
}

# Built-in per-domain auth rules. Each inner list is a group: at least one
# unexpired cookie from every group must be present, or the jar is degraded.
DEFAULT_DOMAIN_RULES = {
    "youtube.com": {
        "required_any": [
            ["__Secure-3PAPISID", "SAPISID"],
            ["__Secure-3PSID", "SID"],
        ],
        "min_cookies": 5,
    },
}

DEFAULT_CONFIG = {
    "domains": ["youtube.com"],
    "profiles": [],  # e.g. ["Profile 3"] or ["Chrome Canary/Profile 1"]
    "output_dirs": ["~/.infoweave/secrets"],
    "schedule": {"enabled": False, "interval_hours": 6, "jobs": []},
}

# Exit codes
EXIT_OK = 0
EXIT_REFUSED = 2      # allowlist / argument / config refusal
EXIT_DEGRADED = 3     # jar empty or missing auth cookies; old file kept
EXIT_SOURCE = 4       # could not read the browser's cookies
EXIT_WRITE = 5        # could not write the output file


class ExportRefused(Exception):
    def __init__(self, reason: str, exit_code: int = EXIT_REFUSED):
        super().__init__(reason)
        self.reason = reason
        self.exit_code = exit_code


@dataclass
class ExportConfig:
    domains: list[str]
    profiles: list[str]
    output_dirs: list[pathlib.Path]
    domain_rules: dict
    schedule: dict = field(default_factory=dict)


# ── config ───────────────────────────────────────────────────────────────────

def load_config(path: pathlib.Path = CONFIG_PATH) -> ExportConfig:
    raw = dict(DEFAULT_CONFIG)
    if path.exists():
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError) as exc:
            raise ExportRefused("config_unreadable") from exc
        if not isinstance(data, dict):
            raise ExportRefused("config_unreadable")
        raw.update(data)
    rules = dict(DEFAULT_DOMAIN_RULES)
    rules.update(raw.get("domain_rules") or {})
    domains = [_norm_domain(d) for d in raw.get("domains") or []]
    return ExportConfig(
        domains=domains,
        profiles=[str(p) for p in raw.get("profiles") or []],
        output_dirs=[pathlib.Path(os.path.expanduser(str(d))) for d in raw.get("output_dirs") or []],
        domain_rules=rules,
        schedule=dict(raw.get("schedule") or {}),
    )


def _norm_domain(domain: str) -> str:
    return str(domain).strip().lower().lstrip(".")


def _norm_profile(profile: str) -> str:
    """``Profile 3`` → ``Chrome/Profile 3``; ``Chrome Canary/Default`` stays."""
    profile = str(profile).strip()
    if "/" not in profile:
        profile = f"Chrome/{profile}"
    return profile


# ── checks ───────────────────────────────────────────────────────────────────

def check_domain(config: ExportConfig, domain: str) -> str:
    domain = _norm_domain(domain)
    if not domain or domain not in config.domains:
        raise ExportRefused("domain_not_allowlisted")
    if domain not in config.domain_rules:
        raise ExportRefused("domain_has_no_auth_rule")
    return domain


def check_profile(config: ExportConfig, profile: str) -> str:
    label = _norm_profile(profile)
    allowed = {_norm_profile(p) for p in config.profiles}
    if label not in allowed:
        raise ExportRefused("profile_not_allowlisted")
    return label


def resolve_profile_cookie_file(label: str, roots: dict | None = None) -> pathlib.Path:
    roots = roots or CHROME_ROOTS
    browser, _, name = label.partition("/")
    root = roots.get(browser)
    if root is None or not name or name in (".", "..") or "/" in name:
        raise ExportRefused("profile_not_found")
    profile_dir = root / name
    for candidate in (profile_dir / "Network" / "Cookies", profile_dir / "Cookies"):
        if candidate.is_file():
            return candidate
    raise ExportRefused("profile_not_found")


def check_output(config: ExportConfig, out: str | os.PathLike) -> pathlib.Path:
    out_path = pathlib.Path(os.path.expanduser(str(out)))
    if not out_path.is_absolute():
        raise ExportRefused("output_not_absolute")
    if out_path.is_symlink():
        raise ExportRefused("output_is_symlink")
    parent = out_path.parent
    if not parent.is_dir():
        raise ExportRefused("output_dir_missing")
    real_parent = parent.resolve()
    for allowed in config.output_dirs:
        try:
            allowed_real = allowed.resolve()
        except OSError:
            continue
        if real_parent == allowed_real or allowed_real in real_parent.parents:
            break
    else:
        raise ExportRefused("output_dir_not_allowlisted")
    if parent.stat().st_mode & 0o022:
        raise ExportRefused("output_dir_group_or_world_writable")
    if out_path.name.endswith((".prev", ".tmp")) or out_path.name.startswith("."):
        raise ExportRefused("output_name_reserved")
    return real_parent / out_path.name


# ── cookies ──────────────────────────────────────────────────────────────────

def browser_cookie_source(cookie_file: pathlib.Path, domain: str):
    """Default source: the same browser_cookie3 + keychain path as the quota readers."""
    import browser_cookie3

    return list(browser_cookie3.chrome(cookie_file=str(cookie_file), domain_name=domain))


def _matches_domain(cookie_domain: str, domain: str) -> bool:
    host = (cookie_domain or "").lower().lstrip(".")
    return host == domain or host.endswith("." + domain)


def select_cookies(cookies: Iterable, domain: str, now: float | None = None) -> list:
    now = time.time() if now is None else now
    picked = []
    for c in cookies:
        if not _matches_domain(getattr(c, "domain", ""), domain):
            continue
        if not getattr(c, "name", "") or getattr(c, "value", None) is None:
            continue
        expires = getattr(c, "expires", None)
        if expires and expires < now:
            continue
        picked.append(c)
    return picked


def auth_groups_present(cookies: list, rule: dict) -> tuple[int, int]:
    names = {c.name for c in cookies}
    groups = rule.get("required_any") or []
    ok = sum(1 for group in groups if names.intersection(group))
    return ok, len(groups)


def _is_http_only(cookie) -> bool:
    rest = getattr(cookie, "_rest", None) or {}
    return any(k.lower() == "httponly" for k in rest)


def _clean_field(value) -> str:
    text = str(value)
    if any(ch in text for ch in "\t\r\n"):
        raise ExportRefused("cookie_field_has_control_char", EXIT_DEGRADED)
    return text


def to_netscape(cookies: list) -> str:
    lines = [
        "# Netscape HTTP Cookie File",
        "# Generated by ai-limit export-cookies. Do not edit; it is overwritten.",
        "",
    ]
    for c in sorted(cookies, key=lambda c: (c.domain, c.path or "/", c.name)):
        domain = _clean_field(c.domain)
        include_sub = "TRUE" if domain.startswith(".") else "FALSE"
        if _is_http_only(c):
            domain = "#HttpOnly_" + domain
        expires = int(c.expires) if c.expires else 0
        lines.append("\t".join([
            domain,
            include_sub,
            _clean_field(c.path or "/"),
            "TRUE" if c.secure else "FALSE",
            str(expires),
            _clean_field(c.name),
            _clean_field(c.value),
        ]))
    return "\n".join(lines) + "\n"


# ── write ────────────────────────────────────────────────────────────────────

def atomic_write_private(out_path: pathlib.Path, content: str) -> bool:
    """Write ``content`` to ``out_path`` as 0600, atomically; keep ``.prev``.

    Returns True when a previous file was kept as ``<name>.prev``.
    """
    directory = out_path.parent
    tmp = directory / f".{out_path.name}.{os.getpid()}.tmp"
    prev_tmp = directory / f".{out_path.name}.prev.{os.getpid()}.tmp"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0), 0o600)
    try:
        try:
            os.fchmod(fd, 0o600)
            data = content.encode("utf-8")
            view = memoryview(data)
            while view:
                written = os.write(fd, view)
                view = view[written:]
            os.fsync(fd)
        finally:
            os.close(fd)
        kept_prev = False
        if out_path.exists():
            prev = directory / f"{out_path.name}.prev"
            # Hard link keeps the live file in place the whole time.
            os.link(out_path, prev_tmp)
            os.chmod(prev_tmp, 0o600)
            os.replace(prev_tmp, prev)
            kept_prev = True
        os.replace(tmp, out_path)
    except BaseException:
        for leftover in (tmp, prev_tmp):
            try:
                leftover.unlink()
            except FileNotFoundError:
                pass
        raise
    dir_fd = os.open(directory, os.O_RDONLY)
    try:
        os.fsync(dir_fd)
    finally:
        os.close(dir_fd)
    return kept_prev


# ── export ───────────────────────────────────────────────────────────────────

CookieSource = Callable[[pathlib.Path, str], Iterable]


def export_cookies(
    profile: str,
    domain: str,
    out: str | os.PathLike,
    *,
    config: ExportConfig | None = None,
    source: CookieSource | None = None,
    roots: dict | None = None,
    now: float | None = None,
) -> dict:
    """Run one export and return a receipt (counts and a reason code only)."""
    receipt = {
        "at": datetime.datetime.now().astimezone().isoformat(timespec="seconds"),
        "ok": False,
        "reason": "",
        "domain": _norm_domain(domain),
        "profile": _norm_profile(profile),
        "out": str(out),
        "cookie_count": 0,
        "auth_groups": "0/0",
        "wrote": False,
        "kept_prev": False,
        "exit_code": EXIT_REFUSED,
    }
    try:
        config = config or load_config()
        domain = check_domain(config, domain)
        label = check_profile(config, profile)
        out_path = check_output(config, out)
        receipt["out"] = str(out_path)
        cookie_file = resolve_profile_cookie_file(label, roots)
        try:
            raw = list((source or browser_cookie_source)(cookie_file, domain))
        except ExportRefused:
            raise
        except Exception as exc:
            raise ExportRefused(_source_reason(exc), EXIT_SOURCE) from None
        cookies = select_cookies(raw, domain, now=now)
        receipt["cookie_count"] = len(cookies)
        rule = config.domain_rules[domain]
        ok_groups, total_groups = auth_groups_present(cookies, rule)
        receipt["auth_groups"] = f"{ok_groups}/{total_groups}"
        if not cookies:
            raise ExportRefused("jar_empty", EXIT_DEGRADED)
        if ok_groups < total_groups:
            raise ExportRefused("jar_missing_auth_cookies", EXIT_DEGRADED)
        if len(cookies) < int(rule.get("min_cookies", 1)):
            raise ExportRefused("jar_too_small", EXIT_DEGRADED)
        content = to_netscape(cookies)
        try:
            receipt["kept_prev"] = atomic_write_private(out_path, content)
        except OSError as exc:
            raise ExportRefused(f"write_failed_{type(exc).__name__}", EXIT_WRITE) from None
        receipt.update(ok=True, reason="exported", wrote=True, exit_code=EXIT_OK)
    except ExportRefused as exc:
        receipt.update(reason=exc.reason, exit_code=exc.exit_code)
    return receipt


def _source_reason(exc: Exception) -> str:
    text = str(exc).lower()
    if "unable to get key for cookie decryption" in text:
        return "browser_key_unavailable"
    if any(m in text for m in ("authorization denied", "operation not permitted", "permission denied")):
        return "permission_denied"
    if "database is locked" in text:
        return "cookie_db_locked"
    return f"source_error_{type(exc).__name__}"


def append_log(receipt: dict, path: pathlib.Path | None = None) -> None:
    path = path or LOG_PATH
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        with open(path, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(receipt, ensure_ascii=False, sort_keys=True) + "\n")
    except OSError:
        pass


# ── schedule ─────────────────────────────────────────────────────────────────

def run_scheduled(
    *,
    config: ExportConfig | None = None,
    state_path: pathlib.Path = STATE_PATH,
    now: float | None = None,
    source: CookieSource | None = None,
    roots: dict | None = None,
    log_path: pathlib.Path | None = LOG_PATH,
) -> list[dict]:
    """Run each configured job whose last success is older than the interval.

    Does nothing unless ``schedule.enabled`` is true in the config.
    """
    config = config or load_config()
    sched = config.schedule or {}
    if not sched.get("enabled"):
        return []
    now = time.time() if now is None else now
    interval = max(1.0, float(sched.get("interval_hours", 6))) * 3600
    try:
        state = json.loads(state_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        state = {}
    receipts = []
    for job in sched.get("jobs") or []:
        key = f"{job.get('profile')}|{job.get('domain')}|{job.get('out')}"
        last = float((state.get(key) or {}).get("last_success", 0))
        last_try = float((state.get(key) or {}).get("last_attempt", 0))
        # Retry a failed job hourly rather than every tick.
        if now - last < interval or now - last_try < 3600:
            continue
        receipt = export_cookies(
            str(job.get("profile", "")), str(job.get("domain", "")), str(job.get("out", "")),
            config=config, source=source, roots=roots,
        )
        receipt["trigger"] = "schedule"
        entry = state.setdefault(key, {})
        entry["last_attempt"] = now
        if receipt["ok"]:
            entry["last_success"] = now
        entry["last_reason"] = receipt["reason"]
        receipts.append(receipt)
        if log_path is not None:
            append_log(receipt, log_path)
    if receipts:
        try:
            state_path.parent.mkdir(parents=True, exist_ok=True)
            tmp = state_path.with_suffix(".tmp")
            tmp.write_text(json.dumps(state, indent=2, sort_keys=True), encoding="utf-8")
            os.replace(tmp, state_path)
        except OSError:
            pass
    return receipts


# ── CLI ──────────────────────────────────────────────────────────────────────

def list_profiles(roots: dict | None = None) -> list[dict]:
    """Profile directory names and display names only (no account emails)."""
    roots = roots or CHROME_ROOTS
    rows = []
    for browser, root in roots.items():
        names = {}
        try:
            info = json.loads((root / "Local State").read_text(encoding="utf-8"))
            for key, value in (info.get("profile", {}).get("info_cache", {}) or {}).items():
                names[key] = str((value or {}).get("name", ""))
        except (OSError, ValueError, AttributeError):
            pass
        if not root.is_dir():
            continue
        for profile in [root / "Default"] + sorted(root.glob("Profile *")):
            if profile.is_dir():
                rows.append({"profile": f"{browser}/{profile.name}", "display_name": names.get(profile.name, "")})
    return rows


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="export-cookies",
        description="Export one allowlisted domain's cookies from one allowlisted Chrome profile to a Netscape cookies.txt.",
    )
    parser.add_argument("--profile", help='Chrome profile dir name, e.g. "Profile 3" or "Chrome Canary/Default"')
    parser.add_argument("--domain", help="Allowlisted domain, e.g. youtube.com")
    parser.add_argument("--out", help="Output path under an allowlisted directory")
    parser.add_argument("--list-profiles", action="store_true", help="List Chrome profile dir names (no cookies are read)")
    parser.add_argument("--scheduled", action="store_true", help="Run the configured schedule jobs that are due")
    parser.add_argument("--config", default=str(CONFIG_PATH), help=argparse.SUPPRESS)
    args = parser.parse_args(argv)

    if args.list_profiles:
        print(json.dumps(list_profiles(), ensure_ascii=False, indent=2))
        return EXIT_OK

    try:
        config = load_config(pathlib.Path(args.config))
    except ExportRefused as exc:
        print(json.dumps({"ok": False, "reason": exc.reason}))
        return exc.exit_code

    if args.scheduled:
        receipts = run_scheduled(config=config)
        print(json.dumps({"ok": all(r["ok"] for r in receipts), "jobs_run": len(receipts),
                          "reasons": [r["reason"] for r in receipts]}))
        return EXIT_OK if all(r["ok"] for r in receipts) else EXIT_DEGRADED

    if not (args.profile and args.domain and args.out):
        parser.error("--profile, --domain and --out are required")
    receipt = export_cookies(args.profile, args.domain, args.out, config=config)
    receipt["trigger"] = "manual"
    append_log(receipt)
    print(json.dumps(receipt, ensure_ascii=False, sort_keys=True))
    return receipt["exit_code"]


if __name__ == "__main__":
    sys.exit(main())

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
import math
import os
import pathlib
import re
import secrets
import stat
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
_PROFILE_NAME_RE = re.compile(r"^(?:Default|Profile \d+)$")
_O_NOFOLLOW = getattr(os, "O_NOFOLLOW", 0)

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

def _validate_domain_rule(rule: object) -> bool:
    if not isinstance(rule, dict):
        return False
    groups = rule.get("required_any")
    if not isinstance(groups, list) or not groups:
        return False
    for group in groups:
        if not isinstance(group, list) or not group:
            return False
        if not all(isinstance(name, str) and name.strip() for name in group):
            return False
    min_cookies = rule.get("min_cookies", 1)
    if isinstance(min_cookies, bool) or not isinstance(min_cookies, int) or min_cookies < 1:
        return False
    return True


def load_config(path: pathlib.Path | None = None) -> ExportConfig:
    cfg_path = CONFIG_PATH if path is None else path
    raw = dict(DEFAULT_CONFIG)
    try:
        st = os.lstat(cfg_path)
    except FileNotFoundError:
        st = None
    except OSError as exc:
        raise ExportRefused("config_unreadable") from exc
    if st is not None:
        if not stat.S_ISREG(st.st_mode) or st.st_uid != os.geteuid() or (st.st_mode & 0o022):
            raise ExportRefused("config_unreadable")
        try:
            fd = os.open(cfg_path, os.O_RDONLY | _O_NOFOLLOW)
            try:
                f_st = os.fstat(fd)
                if not stat.S_ISREG(f_st.st_mode) or f_st.st_uid != os.geteuid() or (f_st.st_mode & 0o022):
                    raise ExportRefused("config_unreadable")
                with os.fdopen(fd, "r", encoding="utf-8") as fh:
                    fd = -1
                    data = json.load(fh)
            finally:
                if fd >= 0:
                    os.close(fd)
        except ExportRefused:
            raise
        except (OSError, ValueError) as exc:
            raise ExportRefused("config_unreadable") from exc
        if not isinstance(data, dict):
            raise ExportRefused("config_unreadable")
        raw.update(data)

    raw_domains = raw.get("domains")
    raw_profiles = raw.get("profiles")
    raw_output_dirs = raw.get("output_dirs")
    raw_rules = raw.get("domain_rules")
    raw_schedule = raw.get("schedule")
    if (
        not isinstance(raw_domains, list)
        or not all(isinstance(d, str) for d in raw_domains)
        or not isinstance(raw_profiles, list)
        or not all(isinstance(p, str) for p in raw_profiles)
        or not isinstance(raw_output_dirs, list)
        or not all(isinstance(d, str) for d in raw_output_dirs)
        or (raw_rules is not None and not isinstance(raw_rules, dict))
        or (raw_schedule is not None and not isinstance(raw_schedule, dict))
    ):
        raise ExportRefused("config_unreadable")
    if raw_schedule is not None:
        jobs = raw_schedule.get("jobs", [])
        if not isinstance(jobs, list) or not all(isinstance(j, dict) for j in jobs):
            raise ExportRefused("config_unreadable")
        ih = raw_schedule.get("interval_hours", 6)
        if isinstance(ih, bool) or not isinstance(ih, (int, float)) or not math.isfinite(ih):
            raise ExportRefused("config_unreadable")

    rules = dict(DEFAULT_DOMAIN_RULES)
    if raw_rules:
        for k, v in raw_rules.items():
            if not isinstance(k, str) or not isinstance(v, dict):
                raise ExportRefused("config_unreadable")
            rules[_norm_domain(k)] = v
    domains = [_norm_domain(d) for d in raw_domains]
    return ExportConfig(
        domains=domains,
        profiles=list(raw_profiles),
        output_dirs=[pathlib.Path(os.path.expanduser(d)) for d in raw_output_dirs],
        domain_rules=rules,
        schedule=dict(raw_schedule or {}),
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
    rule = config.domain_rules.get(domain)
    if not _validate_domain_rule(rule):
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
    if "\x00" in label:
        raise ExportRefused("profile_not_found")
    browser, _, name = label.partition("/")
    root = roots.get(browser)
    if root is None or not _PROFILE_NAME_RE.fullmatch(name):
        raise ExportRefused("profile_not_found")
    try:
        real_root = root.resolve()
        profile_dir = root / name
        if profile_dir.is_symlink() or not profile_dir.is_dir():
            raise ExportRefused("profile_not_found")
        network_dir = profile_dir / "Network"
        candidates = []
        if not network_dir.is_symlink():
            candidates.append(network_dir / "Cookies")
        candidates.append(profile_dir / "Cookies")
        for candidate in candidates:
            try:
                st = os.lstat(candidate)
            except OSError:
                continue
            if not stat.S_ISREG(st.st_mode):
                continue
            real_candidate = candidate.resolve()
            if real_root not in real_candidate.parents:
                raise ExportRefused("profile_not_found")
            return real_candidate
    except ExportRefused:
        raise
    except (OSError, ValueError):
        raise ExportRefused("profile_not_found") from None
    raise ExportRefused("profile_not_found")


def check_output(config: ExportConfig, out: str | os.PathLike) -> pathlib.Path:
    raw_out = str(out)
    if "\x00" in raw_out:
        raise ExportRefused("output_name_reserved")
    out_path = pathlib.Path(os.path.expanduser(raw_out))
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
    parent_st = real_parent.stat()
    if parent_st.st_uid != os.geteuid() or (parent_st.st_mode & 0o022):
        raise ExportRefused("output_dir_group_or_world_writable")
    name = out_path.name
    if not name or name in (".", "..") or name.endswith((".prev", ".tmp")) or name.startswith("."):
        raise ExportRefused("output_name_reserved")
    target = real_parent / name
    try:
        target_st = os.lstat(target)
    except FileNotFoundError:
        target_st = None
    except OSError:
        raise ExportRefused("output_not_regular_file") from None
    if target_st is not None:
        if stat.S_ISLNK(target_st.st_mode):
            raise ExportRefused("output_is_symlink")
        if not stat.S_ISREG(target_st.st_mode):
            raise ExportRefused("output_not_regular_file")
    return target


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
    names = {c.name for c in cookies if isinstance(getattr(c, "value", None), str) and c.value != ""}
    groups = rule.get("required_any") or []
    ok = sum(1 for group in groups if names.intersection(group))
    return ok, len(groups)


def _is_http_only(cookie) -> bool:
    rest = getattr(cookie, "_rest", None) or {}
    return any(k.lower() == "httponly" for k in rest)


def _clean_field(value) -> str:
    text = str(value)
    if any(ch in text for ch in "\t\r\n\x00"):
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

    Uses a directory fd (O_DIRECTORY | O_NOFOLLOW) and non-following syscalls
    so a symlink swap between validation and write cannot escape the directory.
    Returns True when a previous file was kept as ``<name>.prev``.
    """
    directory = out_path.parent
    out_name = out_path.name
    prev_name = f"{out_name}.prev"
    token = secrets.token_hex(6)
    tmp_name = f".{out_name}.{os.getpid()}.{token}.tmp"
    prev_tmp_name = f".{out_name}.prev.{os.getpid()}.{token}.tmp"

    dir_fd = os.open(directory, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | _O_NOFOLLOW)
    try:
        dir_st = os.fstat(dir_fd)
        if dir_st.st_uid != os.geteuid() or (dir_st.st_mode & 0o022):
            raise PermissionError("output_dir_group_or_world_writable")
        fd = os.open(tmp_name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | _O_NOFOLLOW, 0o600, dir_fd=dir_fd)
        created_prev_tmp = False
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

            try:
                old_fd = os.open(out_name, os.O_RDONLY | _O_NOFOLLOW, dir_fd=dir_fd)
            except FileNotFoundError:
                old_fd = -1
            if old_fd >= 0:
                try:
                    old_st = os.fstat(old_fd)
                    if not stat.S_ISREG(old_st.st_mode):
                        raise IsADirectoryError("output_not_regular_file")
                    os.fchmod(old_fd, 0o600)
                finally:
                    os.close(old_fd)
                os.link(out_name, prev_tmp_name, src_dir_fd=dir_fd, dst_dir_fd=dir_fd, follow_symlinks=False)
                created_prev_tmp = True

            # Replace live target FIRST so a failed replace never destroys an existing .prev.
            os.replace(tmp_name, out_name, src_dir_fd=dir_fd, dst_dir_fd=dir_fd)
            kept_prev = False
            if created_prev_tmp:
                try:
                    prev_st = os.lstat(prev_name, dir_fd=dir_fd)
                    if stat.S_ISLNK(prev_st.st_mode) or not stat.S_ISREG(prev_st.st_mode):
                        raise OSError("prev_not_regular_file")
                except FileNotFoundError:
                    pass
                os.replace(prev_tmp_name, prev_name, src_dir_fd=dir_fd, dst_dir_fd=dir_fd)
                kept_prev = True
        except BaseException:
            for leftover in (tmp_name, prev_tmp_name):
                try:
                    os.unlink(leftover, dir_fd=dir_fd)
                except FileNotFoundError:
                    pass
            raise
        os.fsync(dir_fd)
        return kept_prev
    finally:
        os.close(dir_fd)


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
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_APPEND | _O_NOFOLLOW, 0o600)
        try:
            os.fchmod(fd, 0o600)
            with os.fdopen(fd, "a", encoding="utf-8") as fh:
                fd = -1
                fh.write(json.dumps(receipt, ensure_ascii=False, sort_keys=True) + "\n")
        finally:
            if fd >= 0:
                os.close(fd)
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
    interval_raw = sched.get("interval_hours", 6)
    interval = max(1.0, float(interval_raw if isinstance(interval_raw, (int, float)) and not isinstance(interval_raw, bool) else 6)) * 3600
    try:
        loaded_state = json.loads(state_path.read_text(encoding="utf-8"))
        state = loaded_state if isinstance(loaded_state, dict) else {}
    except (OSError, ValueError):
        state = {}
    receipts = []
    for job in sched.get("jobs") or []:
        if not isinstance(job, dict):
            continue
        key = f"{job.get('profile')}|{job.get('domain')}|{job.get('out')}"
        prev_entry = state.get(key) if isinstance(state.get(key), dict) else {}
        last = float(prev_entry.get("last_success", 0) or 0)
        last_try = float(prev_entry.get("last_attempt", 0) or 0)
        # Retry a failed job hourly rather than every tick.
        if now - last < interval or now - last_try < 3600:
            continue
        receipt = export_cookies(
            str(job.get("profile", "")), str(job.get("domain", "")), str(job.get("out", "")),
            config=config, source=source, roots=roots,
        )
        receipt["trigger"] = "schedule"
        entry = state.setdefault(key, {}) if isinstance(state.get(key), dict) else {}
        state[key] = entry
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
            tmp = state_path.parent / f".{state_path.name}.{os.getpid()}.{secrets.token_hex(6)}.tmp"
            fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | _O_NOFOLLOW, 0o600)
            try:
                os.fchmod(fd, 0o600)
                with os.fdopen(fd, "w", encoding="utf-8") as fh:
                    fd = -1
                    fh.write(json.dumps(state, indent=2, sort_keys=True))
                os.replace(tmp, state_path)
            except BaseException:
                if fd >= 0:
                    os.close(fd)
                try:
                    tmp.unlink()
                except FileNotFoundError:
                    pass
                raise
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
            if _PROFILE_NAME_RE.fullmatch(profile.name) and not profile.is_symlink() and profile.is_dir():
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
    args = parser.parse_args(argv)

    if args.list_profiles:
        print(json.dumps(list_profiles(), ensure_ascii=False, indent=2))
        return EXIT_OK

    try:
        config = load_config()
    except ExportRefused as exc:
        print(json.dumps({"ok": False, "reason": exc.reason}))
        return exc.exit_code

    if args.scheduled:
        receipts = run_scheduled(config=config)
        failed = [r for r in receipts if not r["ok"]]
        print(json.dumps({"ok": not failed, "jobs_run": len(receipts),
                          "reasons": [r["reason"] for r in receipts]}))
        return EXIT_OK if not failed else int(failed[0].get("exit_code", EXIT_DEGRADED))

    if not (args.profile and args.domain and args.out):
        parser.error("--profile, --domain and --out are required")
    receipt = export_cookies(args.profile, args.domain, args.out, config=config)
    receipt["trigger"] = "manual"
    append_log(receipt)
    print(json.dumps(receipt, ensure_ascii=False, sort_keys=True))
    return receipt["exit_code"]


if __name__ == "__main__":
    sys.exit(main())

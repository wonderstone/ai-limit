#!/usr/bin/env python3
"""ai-limit 菜单栏 App（rumps 版）

独立 macOS App，不依赖 SwiftBar，有自己的图标和进程。
py2app 打包：cd menubar && python3 setup.py py2app
"""
import datetime
import json
import math
import os
import pathlib
import stat
import subprocess
import sys
import concurrent.futures
import threading
import time
import webbrowser
import atexit

os.environ.setdefault("LANG", "en_US.UTF-8")
os.environ.setdefault("LC_ALL", "en_US.UTF-8")
os.environ.setdefault("PYTHONUTF8", "1")
_CLI_PATHS = (
    str(pathlib.Path.home() / ".local" / "bin"),
    "/opt/homebrew/bin",
    "/opt/homebrew/sbin",
    "/usr/local/bin",
    "/usr/bin",
    "/bin",
    "/usr/sbin",
    "/sbin",
)
_existing_path = os.environ.get("PATH") or ""
os.environ["PATH"] = os.pathsep.join(
    [path for path in _CLI_PATHS if path]
    + [path for path in _existing_path.split(os.pathsep) if path and path not in _CLI_PATHS]
)

_REPO = pathlib.Path(__file__).resolve().parent.parent
sys.path.insert(0, str(_REPO))

# `ai-limit export-cookies ...`: one-shot cookie export run by the signed app
# binary (it holds the Chrome Safe Storage / FDA grants). Dispatch BEFORE
# importing rumps/AppKit and catch unexpected exceptions so py2app never shows
# a blocking NSRunAlertPanel modal on headless/SSH invocations.
if __name__ == "__main__" and len(sys.argv) > 1 and sys.argv[1] == "export-cookies":
    try:
        from ai_limit.cookie_export import main as _export_cookies_main
        sys.exit(_export_cookies_main(sys.argv[2:]))
    except SystemExit:
        raise
    except Exception as _exc:
        print(json.dumps({"ok": False, "reason": f"unexpected_{type(_exc).__name__}"}))
        sys.exit(1)

import rumps
import AppKit

from usage import (
    __version__,
    fmt_money,
    live_claude_plan,
    live_claude_usage,
    latest_codex_rate_limits,
    epoch_to_local,
)
from ai_limit.version import __build_version__
from ai_limit.claude_limits import claude_weekly_model_limits, claude_cloud_session_credits
from ai_limit.api_credits import (
    API_CREDIT_CACHE_TTL_SECONDS,
    CLAUDE_BILLING_URL,
    OPENAI_BILLING_URL,
    claude_api_credit_legacy,
    live_api_credit_balances,
    summarize_next_expiring_tranche,
)
from ai_limit.providers import (
    live_codex_web_usage,
    ClaudeWebError,
    CodexWebError,
    CodexAuthError,
    CodexSessionExpiredError,
    current_codex_rate_limits as resolve_codex_rate_limits,
    codex_5h_remaining_percent,
    codex_window_remaining_percent,
    codex_window_reset_time,
    clear_provider_caches,
    COPILOT_USAGE_URL,
    CopilotAuthError,
    CopilotQuotaError,
    DeepSeekAuthError,
    DeepSeekError,
    GeminiAppUsageError,
    gemini_has_verified_quota,
    GoogleQuotaAuthError,
    GoogleQuotaError,
    GROK_USAGE_URL,
    grok_widget_profile,
    GrokAuthError,
    GrokUsageError,
    has_copilot_credentials,
    has_deepseek_api_key,
    has_gemini_app_cookies,
    has_google_oauth_creds,
    has_grok_cookies,
    live_copilot_quota,
    live_deepseek_balance,
    live_gemini_app_usage,
    live_google_quota,
    live_grok_usage,
    has_venice_api_key,
    live_venice_balance,
    VeniceAuthError,
    VeniceError,
    CloudflareAuthError,
    CloudflareCreditsError,
    has_cloudflare_cookies,
    live_cloudflare_credits,
    RunningHubAuthError,
    RunningHubError,
    has_runninghub_api_key,
    live_runninghub_status,
)
from ai_limit.google_flow import (
    GoogleFlowAuthError,
    GoogleFlowError,
    clear_google_flow_cache,
    has_google_flow_cookies,
    live_google_flow_credits,
)

# ── 常量 ─────────────────────────────────────────────────────────────────────

_STATE_PATH   = pathlib.Path.home() / ".ai-limit-menubar.json"
_CACHE_PATH   = pathlib.Path.home() / ".ai-limit-menubar-cache.json"
_CACHE_TTL    = 55
_ERROR_CACHE_TTL = 5
_REFRESH_SEC  = 60
_COOKIE_EXPORT_TICK_SEC = 15 * 60  # schedule check; export itself is opt-in
_COOKIE_EXPORT_CONFIG = pathlib.Path.home() / ".config" / "ai-limit" / "cookie-export.json"
# Providers fetched in parallel per refresh; each one updates its card on arrival.
_REFRESH_WORKERS = 6
_STARTUP_CACHE_MAX_AGE = 6 * 3600
_PENDING_ORDER = ("claude", "codex", "deepseek", "google", "gemini", "copilot", "grok",
                  "api_credits_v1", "venice", "cloudflare", "runninghub", "google_flow")
_DISPLAY_MODES = ("5h", "7d")
_LANGS         = ("zh", "en")
_SERVICES      = ("claude", "codex", "deepseek", "venice", "runninghub", "cloudflare", "google", "gemini", "google_flow", "copilot", "grok")
_MENU_MIN_WIDTH = 290
_ZH_WEEKDAYS   = "一二三四五六日"
_EN_WEEKDAYS   = ("Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun")
_EN_RESET_PAD  = 8
_PROJECT_URL   = "https://github.com/wonderstone/ai-limit/tree/main"
_AUTHOR_URL_ZH = "https://gitee.com/zhuchenxi113"
_AUTHOR_URL_EN = "https://github.com/zhuchenxi113"
_DEEPSEEK_USAGE_URL = "https://platform.deepseek.com/usage"
_VENICE_API_URL = "https://venice.ai/settings/api"
_RUNNINGHUB_URL = "https://www.runninghub.ai/"
_CLOUDFLARE_CREDITS_URL = "https://dash.cloudflare.com/?to=/:account/ai/ai-gateway/credits"
_GOOGLE_QUOTA_DOCS_URL = "https://antigravity.google/docs/cli-credits"
_GOOGLE_API_CREDITS_URL = "https://me.developers.google.com/benefits"
_GEMINI_APP_USAGE_URL = "https://gemini.google.com/usage"
_GOOGLE_FLOW_URL = "https://flow.google.com/"
_LAUNCH_AGENT_LABEL = "com.zhuchenxi.ai-limit"
_LAUNCH_AGENT_PLIST = pathlib.Path.home() / "Library/LaunchAgents" / f"{_LAUNCH_AGENT_LABEL}.plist"
_APP_EXECUTABLE     = pathlib.Path("/Applications/ai-limit.app/Contents/MacOS/ai-limit")
_PID_PATH           = pathlib.Path.home() / ".ai-limit-menubar.pid"

# ── 工具函数 ─────────────────────────────────────────────────────────────────

def _login_item_enabled():
    return _LAUNCH_AGENT_PLIST.exists()


def _default_services():
    services = ["claude", "codex"]
    if has_deepseek_api_key():
        services.append("deepseek")
    if has_venice_api_key():
        services.append("venice")
    if has_runninghub_api_key():
        services.append("runninghub")
    if has_cloudflare_cookies():
        services.append("cloudflare")
    if has_google_oauth_creds():
        services.append("google")
    if has_gemini_app_cookies():
        services.append("gemini")
    if has_google_flow_cookies():
        services.append("google_flow")
    if has_copilot_credentials():
        services.append("copilot")
    if has_grok_cookies():
        services.append("grok")
    return services


def _pid_is_running(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def _release_single_instance():
    try:
        if _PID_PATH.exists() and _PID_PATH.read_text().strip() == str(os.getpid()):
            _PID_PATH.unlink()
    except Exception:
        pass


def _acquire_single_instance() -> bool:
    try:
        if _PID_PATH.exists():
            existing = int(_PID_PATH.read_text().strip())
            if existing != os.getpid() and _pid_is_running(existing):
                return False
    except Exception:
        pass

    try:
        _PID_PATH.write_text(f"{os.getpid()}\n", encoding="utf-8")
    except Exception:
        return True

    atexit.register(_release_single_instance)
    return True

def _set_login_item(enabled: bool):
    """通过 launchctl bootstrap / bootout 管理 LaunchAgent。

    只有装到 /Applications 的正式 App 才走 launchctl；源码运行不写自启。
    """
    app_path = pathlib.Path(sys.executable if getattr(sys, 'frozen', False) else __file__)
    if not str(app_path).startswith("/Applications/"):
        return  # 非正式安装路径，不操作 launchctl

    _LAUNCH_AGENT_PLIST.parent.mkdir(parents=True, exist_ok=True)

    if enabled:
        _LAUNCH_AGENT_PLIST.write_text(
            f"""<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>{_LAUNCH_AGENT_LABEL}</string>
    <key>ProgramArguments</key>
    <array>
        <string>{_APP_EXECUTABLE}</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <false/>
    <key>StandardOutPath</key>
    <string>{pathlib.Path.home()}/.ai-limit-launchd.log</string>
    <key>StandardErrorPath</key>
    <string>{pathlib.Path.home()}/.ai-limit-launchd.log</string>
</dict>
</plist>
""",
            encoding="utf-8",
        )
        # bootstrap: 注册并立即启动；已注册则无操作（幂等）
        _run_launchctl("bootstrap", f"gui/{os.getuid()}", str(_LAUNCH_AGENT_PLIST))
    else:
        # bootout: 停止并从 launchd 注销
        _run_launchctl("bootout", f"gui/{os.getuid()}/{_LAUNCH_AGENT_LABEL}")
        try:
            _LAUNCH_AGENT_PLIST.unlink()
        except FileNotFoundError:
            pass


def _run_launchctl(*args):
    """执行 launchctl，静默失败（用户可能没有 launchctl 权限）。"""
    try:
        subprocess.run(
            ["launchctl"] + list(args),
            capture_output=True,
            timeout=5,
        )
    except Exception:
        pass


def _ensure_login_item_on_first_run():
    """首次启动时自动注册开机自启（静默，不弹窗）。"""
    if _STATE_PATH.exists():
        return  # 已有状态文件 = 非首次运行

    # 仅对 /Applications 下的正式安装启用
    app_path = pathlib.Path(sys.executable if getattr(sys, 'frozen', False) else __file__)
    if str(app_path).startswith("/Applications/"):
        try:
            _set_login_item(True)
        except Exception:
            pass

def _tr(lang, zh, en):
    return en if lang == "en" else zh

def _fmt_plan(plan, lang="zh"):
    if not plan or plan == "?":
        return ""
    plan = str(plan).replace("_", " ").title()
    return f" Plan: {plan}" if lang == "en" else f" 方案：{plan}"


def _fmt_balance_short(balance):
    if not balance:
        return "?"
    currency = balance.get("currency", "USD")
    total = balance.get("total_balance", "0")
    return fmt_money(total, currency)


def _fmt_balance_compact(balance):
    if not balance:
        return "?"
    currency = balance.get("currency", "USD")
    total = balance.get("total_balance", "0")
    try:
        amount = float(total)
    except Exception:
        amount = None
    if amount is None:
        return str(total)
    if currency == "USD":
        return f"${amount:.0f}" if amount >= 100 else f"${amount:.2f}"
    if currency == "CNY":
        return f"¥{amount:.0f}" if amount >= 100 else f"¥{amount:.2f}"
    return f"{currency}{amount:.0f}" if amount >= 100 else f"{currency}{amount:.2f}"


def _balance_amount(balance) -> float:
    try:
        return float((balance or {}).get("total_balance", "0"))
    except Exception:
        return 0.0


def _pick_primary_balance(balances):
    if not balances:
        return None
    ranked = sorted(
        balances,
        key=lambda item: (
            _balance_amount(item) <= 0,
            {"CNY": 0, "USD": 1}.get(item.get("currency"), 9),
        ),
    )
    return ranked[0]

def _zh_date(dt, with_year=False):
    """Render a Chinese date without putting CJK inside a strftime format.

    The bundled app runs with ``LC_CTYPE=C``, and under that locale strftime
    silently returns an empty string for a format containing non-ASCII
    characters. ``f"{dt:%m月%d日}"`` therefore renders as nothing inside the
    app while working fine in a UTF-8 terminal, so build the text directly.
    """
    text = f"{dt.month:02d}月{dt.day:02d}日"
    return f"{dt.year}年{text}" if with_year else text


def _fmt_reset_dt(dt, lang):
    today = datetime.datetime.now().astimezone().date()
    target = dt.date()
    days = (target - today).days
    today_monday = today - datetime.timedelta(days=today.weekday())
    target_monday = target - datetime.timedelta(days=target.weekday())
    next_week = target_monday - today_monday == datetime.timedelta(days=7)
    if lang == "en":
        if days == 0:    wd = "today"
        elif days == 1:  wd = "tomorrow"
        elif days == 2:  wd = "2 days"
        elif next_week:  wd = f"next {_EN_WEEKDAYS[dt.weekday()]}"
        elif target_monday > today_monday: wd = f"{dt:%b} {dt.day}"
        else:            wd = _EN_WEEKDAYS[dt.weekday()]
        return f"{dt:%H:%M}  {wd}"
    if days == 0:    wd = "今天"
    elif days == 1:  wd = "明天"
    elif days == 2:  wd = "后天"
    elif next_week:  wd = f"下周{_ZH_WEEKDAYS[dt.weekday()]}"
    elif target_monday > today_monday: wd = _zh_date(dt)
    else:            wd = f"周{_ZH_WEEKDAYS[dt.weekday()]}"
    if len(wd) < 3:
        wd += "　" * (3 - len(wd))
    return f"{wd} {dt:%H:%M}"

def _fmt_reset_epoch(epoch, lang="zh"):
    try:
        return _fmt_reset_dt(epoch_to_local(int(epoch)), lang)
    except Exception:
        return "?"

def _fmt_reset_iso(iso, lang="zh"):
    try:
        return _fmt_reset_dt(datetime.datetime.fromisoformat(iso).astimezone(), lang)
    except Exception:
        return "?"


def _fmt_copilot_reset(value, lang="zh"):
    """Format Copilot's monthly reset as an absolute date plus a countdown.

    Copilot's allowance always rolls over on the first of the next month, so
    the reset date belongs to a different month than the window it ends. Saying
    only "本月" next to an October date reads like a contradiction, so the
    countdown spells out why the date is where it is.
    """
    if not value:
        return "?"
    try:
        if isinstance(value, (int, float)) or str(value).isdigit():
            reset = epoch_to_local(int(value))
        else:
            reset = datetime.datetime.fromisoformat(
                str(value).replace("Z", "+00:00")
            ).astimezone()
        now = datetime.datetime.now().astimezone()
        show_year = reset.year != now.year
        if lang == "en":
            date_text = f"{reset:%b} {reset.day}"
            if show_year:
                date_text += f", {reset.year}"
        else:
            date_text = _zh_date(reset, with_year=show_year)
        date_text = f"{date_text} {reset:%H:%M}"

        days = (reset.date() - now.date()).days
        if days <= 0:
            countdown = _tr(lang, "今天", "today")
        elif days == 1:
            countdown = _tr(lang, "明天", "tomorrow")
        else:
            countdown = _tr(lang, f"{days} 天后", f"in {days} days")
        return f"{date_text} · {countdown}"
    except Exception:
        return str(value)


# ── 状态 / 缓存 ──────────────────────────────────────────────────────────────

def _load_state():
    state = {
        "global": "5h",
        "lang": "zh",
        "services": _default_services(),
        "widget": True,
        "offered": ["grok"],
    }
    try:
        raw = json.loads(_STATE_PATH.read_text(encoding="utf-8"))
        if isinstance(raw, dict):
            if raw.get("global") in _DISPLAY_MODES:
                state["global"] = raw["global"]
            if raw.get("lang") in _LANGS:
                state["lang"] = raw["lang"]
            if isinstance(raw.get("widget"), bool):
                state["widget"] = raw["widget"]
            if isinstance(raw.get("services"), list):
                # "infoweave" / "llm_api" were the balance card this build
                # replaces with Copilot; drop them instead of carrying a
                # service id the UI no longer knows how to draw.
                svc = [s for s in raw["services"] if s in _SERVICES]
                if "gemini" not in svc and has_gemini_app_cookies():
                    svc.append("gemini")
                if "copilot" not in svc and has_copilot_credentials():
                    svc.append("copilot")
                # Services added after a user's state file exists are switched
                # on once when signed in; after that the Services toggle wins.
                offered = [s for s in raw.get("offered") or [] if s in _SERVICES]
                if "grok" not in offered and "grok" not in svc and has_grok_cookies():
                    svc.append("grok")
                if "venice" not in offered and "venice" not in svc and has_venice_api_key():
                    svc.append("venice")
                if "cloudflare" not in offered and "cloudflare" not in svc and has_cloudflare_cookies():
                    svc.append("cloudflare")
                if "runninghub" not in offered and "runninghub" not in svc and has_runninghub_api_key():
                    svc.append("runninghub")
                if "google_flow" not in offered and "google_flow" not in svc and has_google_flow_cookies():
                    svc.append("google_flow")
                state["offered"] = sorted(set(offered) | {"grok", "venice", "cloudflare", "runninghub", "google_flow"})
                if svc:
                    state["services"] = svc
    except Exception:
        pass
    return state

def _save_state(state):
    try:
        _STATE_PATH.write_text(
            json.dumps(state, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )
    except Exception:
        pass

def _load_cache(max_age=None):
    try:
        raw = json.loads(_CACHE_PATH.read_text(encoding="utf-8"))
        age = datetime.datetime.now().timestamp() - float(raw.get("cached_at", 0))
        claude = raw.get("claude")
        codex = raw.get("codex")
        if isinstance(codex, dict) and codex.get("source") != "web":
            codex = None
        ttl = _ERROR_CACHE_TTL if isinstance(claude, dict) and claude.get("error") else _CACHE_TTL
        if max_age is not None:
            ttl = max(ttl, max_age)
        if age <= ttl:
            cached = {
                "codex": codex,
                "deepseek": raw.get("deepseek"),
                "venice": raw.get("venice"),
                "runninghub": raw.get("runninghub"),
                "cloudflare": raw.get("cloudflare"),
                "google": raw.get("google"),
                "gemini": raw.get("gemini"),
                "google_flow": raw.get("google_flow"),
                "copilot": raw.get("copilot"),
                "grok": raw.get("grok"),
            }
            # Do not briefly resurrect an old Pro classification at startup.
            copilot = cached.get("copilot")
            if isinstance(copilot, dict) and "access_type_sku" not in copilot:
                cached["copilot"] = None
            # Older builds stored only claude/codex. Keep accepting that shape
            # so users do not need to delete their cache after upgrading.
            if all(value is None for value in cached.values()):
                return claude, codex
            return claude, cached
    except Exception:
        pass
    return None, None

def _claude_cache_entry(claude, api_credits_v1):
    """Return the Claude cache entry with the legacy ``api_credit`` filled in.

    Other tools (InfoWeave's Anthropic budget) read ``claude.api_credit`` from
    this file. Since API credits moved to their own api-credit/v1 fetch the
    field stayed ``None`` here while the widget kept showing the balance, so
    project the v1 Claude record back with the same adapter the local API
    uses. Only a fresh ``ok`` read is written: consumers date the reading by
    the file's ``cached_at``, so a stale balance would look newly observed.
    """
    if not isinstance(claude, dict):
        return claude
    record = api_credits_v1.get("claude") if isinstance(api_credits_v1, dict) else None
    legacy = None
    if isinstance(record, dict) and record.get("status") == "ok":
        legacy = claude_api_credit_legacy(record)
    return {**claude, "api_credit": legacy}


def _api_credits_cache_entries(api_credits_v1):
    """Persist fresh ``ok`` or redacted auth-failure api-credit/v1 snapshots for the local Cookie Bridge."""
    if not isinstance(api_credits_v1, dict):
        return None
    from ai_limit._credit_types import API_CREDIT_BRIDGE_AUTH_ERROR_CODES, API_CREDIT_BRIDGE_FIELDS

    entries = {}
    for name, record in api_credits_v1.items():
        if not isinstance(record, dict):
            continue
        status = record.get("status")
        if (status == "ok" and record.get("observed_at")) or (
            status in {"error", "stale"}
            and record.get("error_code") in API_CREDIT_BRIDGE_AUTH_ERROR_CODES
            and record.get("checked_at")
        ):
            entries[name] = {k: record[k] for k in API_CREDIT_BRIDGE_FIELDS if k in record}
    return entries or None


def _save_cache(claude, cached):
    try:
        if isinstance(cached, dict) and (
            "codex" in cached or "deepseek" in cached or "google" in cached or "gemini" in cached or "google_flow" in cached
            or "copilot" in cached or "grok" in cached or "venice" in cached or "cloudflare" in cached or "runninghub" in cached
            or "api_credits_v1" in cached
        ):
            codex = cached.get("codex")
            deepseek = cached.get("deepseek")
            venice = cached.get("venice")
            runninghub = cached.get("runninghub")
            cloudflare = cached.get("cloudflare")
            google = cached.get("google")
            gemini = cached.get("gemini")
            google_flow = cached.get("google_flow")
            copilot = cached.get("copilot")
            grok = cached.get("grok")
            api_credits_v1 = cached.get("api_credits_v1")
        else:
            codex = cached
            deepseek = venice = runninghub = cloudflare = google = gemini = google_flow = copilot = grok = api_credits_v1 = None
        import tempfile
        payload = json.dumps({
            "cached_at": datetime.datetime.now().timestamp(),
            "claude": claude,
            "codex": codex,
            "deepseek": deepseek,
            "venice": venice,
            "runninghub": runninghub,
            "cloudflare": cloudflare,
            "google": google,
            "gemini": gemini,
            "google_flow": google_flow,
            "copilot": copilot,
            "grok": grok,
            "api_credits_v1": api_credits_v1,
        }, ensure_ascii=False)
        _CACHE_PATH.parent.mkdir(parents=True, exist_ok=True)
        fd, tmp_path = tempfile.mkstemp(prefix=".ai-limit-menubar-cache.", suffix=".tmp", dir=str(_CACHE_PATH.parent))
        try:
            os.fchmod(fd, 0o600)
            with os.fdopen(fd, "w", encoding="utf-8") as handle:
                fd = -1
                handle.write(payload)
                handle.flush()
            os.replace(tmp_path, _CACHE_PATH)
        finally:
            if fd >= 0:
                os.close(fd)
            try:
                if os.path.exists(tmp_path):
                    os.unlink(tmp_path)
            except OSError:
                pass
    except Exception:
        pass

def _codex_transient_error(codex):
    if not isinstance(codex, dict) or not codex.get("error"):
        return False
    text = str(codex.get("error") or "")
    return any(
        needle in text
        for needle in (
            "实时数据暂不可用",
            "live data temporarily unavailable",
            "额度数据暂不完整",
            "usage data temporarily incomplete",
            "网络超时",
            "Network timeout",
            "网络不可用",
            "Network unavailable",
        )
    )

def _error_result(exc, message=None):
    result = {"error": message or str(exc)}
    if getattr(exc, "keychain_locked", False):
        result["keychain_locked"] = True
    if getattr(exc, "browser_key_unavailable", False):
        result["browser_key_unavailable"] = True
        result["error_code"] = exc.error_code
    return result


def _keep_through_keychain_lock(previous, candidate):
    """Keep explicitly stale values during credential access failures.

    Current quota is unknown and may have changed. These retained numbers
    must never be presented as a fresh observation.
    """
    if not (isinstance(candidate, dict) and
            (candidate.get("keychain_locked") or candidate.get("browser_key_unavailable"))):
        return candidate
    if not isinstance(previous, dict) or not previous or previous.get("error"):
        return candidate
    kept = dict(previous)
    kept["stale_reason"] = "keychain_locked" if candidate.get("keychain_locked") else "browser_key_unavailable"
    kept.setdefault("stale_since", datetime.datetime.now().timestamp())
    return kept


def _stale_note(data, lang):
    if not isinstance(data, dict) or data.get("stale_reason") not in ("keychain_locked", "browser_key_unavailable"):
        return None
    try:
        since = datetime.datetime.fromtimestamp(float(data.get("stale_since"))).strftime("%H:%M")
    except (TypeError, ValueError, OSError):
        since = "?"
    return _tr(lang, f"旧数据({since})", f"stale ({since})")


def _stale_access_reason(data, lang):
    if data.get("stale_reason") == "keychain_locked":
        return _tr(lang, "钥匙串已锁定", "keychain locked")
    return _tr(lang, "浏览器密钥读取失败，锁定状态未确认", "browser key unavailable; lock not confirmed")


def _codex_window_jump(previous, candidate, value_key, reset_key):
    if not isinstance(previous, dict) or not isinstance(candidate, dict):
        return False
    prev_value = previous.get(value_key)
    next_value = candidate.get(value_key)
    if prev_value is None or next_value is None:
        return False
    prev_reset = previous.get(reset_key)
    next_reset = candidate.get(reset_key)
    if not (prev_reset and next_reset):
        return False
    if prev_reset != next_reset:
        return False
    try:
        return float(next_value) - float(prev_value) > 25
    except (TypeError, ValueError):
        return False

def _codex_unstable_sample(previous, candidate):
    if not (
        isinstance(previous, dict)
        and isinstance(candidate, dict)
        and previous.get("source") == "web"
        and candidate.get("source") == "web"
        and not previous.get("error")
        and not candidate.get("error")
    ):
        return False
    return (
        _codex_window_jump(previous, candidate, "5h_left", "5h_reset")
        or _codex_window_jump(previous, candidate, "7d_left", "7d_reset")
    )


def _clear_all_caches():
    for path in (_CACHE_PATH,):
        try:
            path.unlink()
        except FileNotFoundError:
            pass
        except Exception:
            pass
    try:
        clear_provider_caches()
        clear_google_flow_cache()
    except Exception:
        pass


# ── 数据获取 ─────────────────────────────────────────────────────────────────

def _fetch_claude(lang):
    import socket, urllib.error
    try:
        data = live_claude_usage()
        five_h = data.get("five_hour") or {}
        seven_d = data.get("seven_day") or {}
        try:
            plan = live_claude_plan()
        except Exception:
            plan = None
        return {
            "5h_left":  int(round(100 - float(five_h.get("utilization", 0)))),
            "7d_left":  int(round(100 - float(seven_d.get("utilization", 0)))),
            "5h_reset": five_h.get("resets_at"),
            "7d_reset": seven_d.get("resets_at"),
            # Provider-specific observation time of this successful fetch. The
            # file-level cached_at moves on every save, so only this stamp can
            # date the Claude numbers (retained unchanged when they go stale).
            "observed_at": datetime.datetime.now(datetime.timezone.utc).isoformat().replace("+00:00", "Z"),
            # Model-scoped weekly caps (e.g. Fable), separate from the account-wide week.
            "weekly_models": claude_weekly_model_limits(data),
            "cloud_session_credits": claude_cloud_session_credits(data),
            "plan":     plan,
            # API credits are fetched independently (api-credit/v1) and
            # rendered in their own section; _claude_cache_entry projects them
            # back into this legacy field when the cache is written.
            "api_credit": None,
            "source":   "browser",
        }
    except ClaudeWebError as e:
        msg = str(e)
        if "JSON" in msg or "DOCTYPE" in msg or "html" in msg.lower():
            msg = _tr(lang, "网络不可用或需重新登录 claude.ai", "Network error or re-login at claude.ai required")
        return _error_result(e, msg)
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_api_credit_balances(*, force=False):
    """Fetch API balances independently from subscription quota snapshots."""
    try:
        return live_api_credit_balances(force=force)
    except Exception:
        return None

def _fetch_codex(lang):
    import socket, urllib.error
    try:
        _ts, rl, source, fallback_reason = resolve_codex_rate_limits(
            latest_codex_rate_limits, allow_app_server_fallback=False
        )
        if not rl:
            if source == "session_expired":
                return {"error": _tr(
                    lang,
                    "ChatGPT 登录已过期：请在 Chrome 打开 chatgpt.com 重新登录",
                    "ChatGPT sign-in expired: open chatgpt.com in Chrome and sign in again",
                )}
            if source == "no_access":
                return {"error": _tr(
                    lang,
                    "无 Codex 权限（可能未订阅或需重新登录）",
                    "No Codex access (subscription required or re-login needed)",
                )}
            if fallback_reason:
                return {"error": fallback_reason}
            return {"error": _tr(lang, "未找到 Codex 数据", "No Codex data found")}
        # 只信任 web 权威源。live(app-server) 和 snapshot 都只反映本机状态、会
        # 少报云端/其他设备用量（真实 26% 时可能显示 99%/77%），而且 live 每次
        # 还会 spawn codex app-server 并触发 5h 冷却副作用。web 瞬时失败时拒绝
        # 这些回退源，保留上一份缓存好值，等待下一轮 web 自动纠正。
        if source != "web":
            return None
        primary   = rl.get("primary") or {}
        secondary = rl.get("secondary") or {}
        summary = rl.get("summary") or {}
        buckets = rl.get("buckets") or []
        five_hour_left = codex_5h_remaining_percent(rl)
        weekly_left = codex_window_remaining_percent(rl, "weekly")
        if five_hour_left is None and weekly_left is None:
            return None
        return {
            "5h_left":  None if five_hour_left is None else int(round(five_hour_left)),
            "7d_left":  int(round(weekly_left if weekly_left is not None else 100 - secondary.get("used_percent", 0))),
            "5h_reset": codex_window_reset_time(rl, "5h"),
            "7d_reset": codex_window_reset_time(rl, "weekly") or secondary.get("resets_at"),
            "plan":     rl.get("plan_type") or "?",
            "source":   source,
            "credits":  rl.get("credits"),
            "rate_limit_reset_credits": rl.get("rate_limit_reset_credits"),
            "groups":   rl.get("groups") or [],
            "buckets":  buckets,
            "group_count": summary.get("group_count") or len(rl.get("groups") or []),
            "bucket_count": summary.get("bucket_count") or len(buckets),
        }
    except CodexSessionExpiredError:
        return {"error": _tr(lang,
            "ChatGPT 登录已过期：请在 Chrome 打开 chatgpt.com 重新登录",
            "ChatGPT sign-in expired: open chatgpt.com in Chrome and sign in again")}
    except CodexAuthError:
        return {"error": _tr(lang,
            "无 Codex 权限（可能未订阅或需重新登录）",
            "No Codex access (subscription required or re-login needed)")}
    except CodexWebError as e:
        msg = str(e)
        if "timed out" in msg or "urlopen" in msg:
            return None
        return {"error": msg}
    except (socket.timeout, TimeoutError):
        return None
    except urllib.error.URLError:
        return None
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_deepseek(lang):
    import socket, urllib.error
    try:
        _ts, data = live_deepseek_balance()
        balances = data.get("balance_infos") or []
        primary = _pick_primary_balance(balances)
        return {
            "available": bool(data.get("is_available")),
            "balances": balances,
            "primary": primary,
            "source": "api key live",
        }
    except DeepSeekAuthError as e:
        return {"error": str(e)}
    except DeepSeekError as e:
        return {"error": str(e)}
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_venice(lang):
    import socket, urllib.error
    try:
        _ts, data = live_venice_balance()
        return {
            **data,
            "primary": {"currency": "USD", "total_balance": data.get("total_usd") or 0},
            "source": "api key live",
        }
    except (VeniceAuthError, VeniceError) as e:
        return {"error": str(e)}
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _runninghub_expiry_label(data, lang):
    """Next point expiry as local date; adds the amount when only part expires."""
    if (data or {}).get("points_expiry_source") == "stale_mismatch":
        return _tr(lang, "批次待刷新", "batches stale")
    raw = (data or {}).get("points_next_expiry")
    if not raw:
        return None
    try:
        expires = datetime.datetime.fromisoformat(str(raw).replace("Z", "+00:00")).astimezone()
    except ValueError:
        return None
    now = datetime.datetime.now().astimezone()
    label = expires.strftime("%m-%d %H:%M" if expires.year == now.year else "%Y-%m-%d")
    amount = data.get("points_expiring_next")
    total = data.get("remain_points")
    if isinstance(amount, (int, float)) and isinstance(total, (int, float)) and amount < total - 0.5:
        label += f" · {amount:,.0f}"
    if data.get("points_expiry_source") == "cached":
        label += _tr(lang, "（缓存）", " (cached)")
    return label


def _fetch_runninghub(lang):
    import socket, urllib.error
    try:
        _ts, data = live_runninghub_status()
        money = data.get("remain_money")
        return {
            **data,
            "primary": {"currency": data.get("currency") or "USD", "total_balance": money if money is not None else 0},
            "source": "api key live",
        }
    except (RunningHubAuthError, RunningHubError) as e:
        return _error_result(e)
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_cloudflare(lang):
    import socket, urllib.error
    try:
        _ts, data = live_cloudflare_credits()
        return {
            **data,
            "primary": {"currency": "USD", "total_balance": data.get("total_usd") or 0},
            "source": "browser live",
        }
    except (CloudflareAuthError, CloudflareCreditsError) as e:
        return _error_result(e)
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_google(lang):
    import socket, urllib.error
    try:
        _ts, data = live_google_quota()
        summary = data.get("summary") or {}
        primary = data.get("primary") or {}
        primary_model = primary.get("model_id") or " / ".join(
            item for item in (primary.get("group_display_name"), primary.get("display_name")) if item
        )
        return {
            **({"observed_at": _ts.isoformat().replace("+00:00", "Z")} if hasattr(_ts, "isoformat") and summary.get("quota_state") == "live" else {}),
            "daily_left": summary.get("remaining_percent"),
            "daily_reset": summary.get("reset_time"),
            "bucket_count": summary.get("bucket_count", 0),
            "group_count": summary.get("group_count"),
            "primary_model": primary_model,
            "summary": summary,
            "primary": primary,
            "buckets": data.get("buckets") or [],
            "quota_groups": data.get("quota_groups") or [],
            "antigravity": data.get("antigravity"),
            "quota_state": summary.get("quota_state"),
            "unavailable_reason": summary.get("unavailable_reason"),
            "source": data.get("source") or "oauth live",
        }
    except GoogleQuotaAuthError as e:
        return {"error": str(e)}
    except GoogleQuotaError as e:
        return {"error": str(e)}
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_gemini_app(lang, *, force=False):
    import socket, urllib.error
    try:
        _ts, data = live_gemini_app_usage(force=True) if force else live_gemini_app_usage()
        summary = data.get("summary") or {}
        shareable = hasattr(_ts, "isoformat") and not data.get("cache_stale") and not data.get("unavailable_reason")
        return {
            **({"observed_at": _ts.isoformat().replace("+00:00", "Z")} if shareable else {}),
            "left": summary.get("remaining_percent"),
            "used": summary.get("used_percent"),
            "reset": summary.get("reset_time"),
            "reset_text": summary.get("reset_text"),
            "bucket_count": summary.get("bucket_count", 0),
            "model_count": summary.get("model_count", 0),
            "summary": summary,
            "available": data.get("available"),
            "subscription_status": data.get("subscription_status", "unknown"),
            "plan": data.get("plan"),
            "subscription_source": data.get("subscription_source"),
            "unavailable_reason": data.get("unavailable_reason"),
            "buckets": data.get("buckets") or [],
            "models": data.get("models") or [],
            "source": data.get("source") or "gemini.google.com/usage",
            "final_url": data.get("final_url"),
        }
    except GeminiAppUsageError as e:
        return _error_result(e)
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_google_flow(lang, *, force=False):
    import socket, urllib.error
    try:
        _ts, data = live_google_flow_credits(force=True) if force else live_google_flow_credits()
        return {
            **data,
            **({"observed_at": _ts.isoformat().replace("+00:00", "Z")} if hasattr(_ts, "isoformat") else {}),
        }
    except (GoogleFlowAuthError, GoogleFlowError) as e:
        return _error_result(e)
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_copilot(lang):
    import socket, urllib.error
    try:
        _ts, data = live_copilot_quota()
        summary = data.get("summary") or {}
        return {
            "subscription_status": data.get("subscription_status", "unknown"),
            "available": data.get("available", False),
            "subscription_source": data.get("subscription_source"),
            "access_type_sku": data.get("access_type_sku"),
            "reported_plan": data.get("reported_plan"),
            "left": summary.get("remaining_percent"),
            "remaining": summary.get("remaining"),
            "used": summary.get("used"),
            "entitlement": summary.get("entitlement"),
            "overage_permitted": summary.get("overage_permitted"),
            "overage_count": summary.get("overage_count"),
            "reset": summary.get("reset_time"),
            "plan": data.get("plan_label") or data.get("plan"),
            "login": data.get("login"),
            "unit": data.get("unit"),
            "token_based_billing": data.get("token_based_billing"),
            "buckets": data.get("buckets") or [],
            "source": data.get("source") or "api.github.com copilot_internal/user",
            "token_source": data.get("token_source"),
        }
    except CopilotAuthError as e:
        return {"error": str(e)}
    except CopilotQuotaError as e:
        return {"error": str(e)}
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}


def _fetch_grok(lang):
    import socket, urllib.error
    try:
        profile = grok_widget_profile()
        _ts, data = live_grok_usage()
        shareable = bool(profile and profile == grok_widget_profile() and not data.get("page_snapshot"))
        summary = data.get("summary") or {}
        return {
            **({"observed_at": _ts.isoformat().replace("+00:00", "Z"), "profile": profile} if shareable else {}),
            **({"page_observed_at": _ts.isoformat()} if data.get("page_snapshot") else {}),
            "left": summary.get("remaining_percent"),
            "used": summary.get("used_percent"),
            "reset": summary.get("reset_time"),
            "window": summary.get("window"),
            "prepaid_balance_cents": data.get("prepaid_balance_cents") or 0,
            "on_demand_cap_cents": data.get("on_demand_cap_cents") or 0,
            "on_demand_used_cents": data.get("on_demand_used_cents") or 0,
            "products": data.get("products") or [],
            "source": data.get("source") or "grok.com GrokBuildBilling/GetGrokCreditsConfig",
        }
    except GrokAuthError as e:
        result = _error_result(e)
        result.setdefault("error_code", getattr(e, "error_code", None) or "grok_session_unavailable")
        return result
    except GrokUsageError as e:
        return _error_result(e)
    except (socket.timeout, TimeoutError):
        return {"error": _tr(lang, "网络超时，请稍后重试", "Network timeout, please retry later")}
    except urllib.error.URLError:
        return {"error": _tr(lang, "网络不可用", "Network unavailable")}
    except Exception as e:
        return {"error": f"{type(e).__name__}: {e}"}

# ── AppKit 辅助 ───────────────────────────────────────────────────────────────

def _status_button(app):
    """返回 NSStatusItem.button()；rumps 在不同版本里把它存在不同属性下。"""
    # 已知 rumps 0.4 在 _nsapp.nsstatusitem，但版本间不一致；做一次探测
    candidates = ("_status_item", "_status_bar_item", "_nsstatusitem")
    for attr in candidates:
        item = getattr(app, attr, None)
        if item and hasattr(item, "button"):
            return item.button()
    # rumps 0.4.x 路径：app._nsapp.nsstatusitem
    nsapp = getattr(app, "_nsapp", None)
    if nsapp is not None:
        item = getattr(nsapp, "nsstatusitem", None)
        if item and hasattr(item, "button"):
            return item.button()
    # 兜底：扫一遍 app 所有属性，找一个 .button() 看起来对的
    for name in dir(app):
        if name.startswith("__"):
            continue
        try:
            item = getattr(app, name)
        except Exception:
            continue
        if item is not None and hasattr(item, "button") and callable(getattr(item, "button", None)):
            try:
                btn = item.button()
                if hasattr(btn, "setTitle_") and hasattr(btn, "setImage_"):
                    return btn
            except Exception:
                continue
    return None


def _set_bar_icon(app):
    """系统栏只放一个 template icon；额度细节交给浮窗。"""
    btn = _status_button(app)
    if btn is None:
        app.title = "AI"
        return
    img = AppKit.NSImage.imageWithSystemSymbolName_accessibilityDescription_("gauge.with.dots.needle.67percent", "AI Limit")
    if img is None:
        img = AppKit.NSImage.imageWithSystemSymbolName_accessibilityDescription_("gauge", "AI Limit")
    if img is None:
        btn.setImage_(None)
        btn.setAttributedTitle_(AppKit.NSAttributedString.alloc().initWithString_(""))
        btn.setTitle_("AI")
        return
    cfg = AppKit.NSImageSymbolConfiguration.configurationWithPointSize_weight_(
        14, AppKit.NSFontWeightSemibold
    )
    img = img.imageWithSymbolConfiguration_(cfg) or img
    img.setTemplate_(True)
    btn.setTitle_("")
    btn.setAttributedTitle_(AppKit.NSAttributedString.alloc().initWithString_(""))
    btn.setImage_(img)
    btn.setImagePosition_(getattr(AppKit, "NSImageOnly", 1))

def _noop(_):
    """无副作用 callback，仅用于让 macOS 把无动作菜单项也按常规文字色渲染。
    AppKit 会把 NSMenuItem.target=nil 的项自动灰化，setEnabled_(True) 也救不了；
    挂一个真实 callback（哪怕什么都不做）才会让 macOS 视为正常项。"""
    pass


def _disable(menu_item):
    """让菜单项显式灰色（仅用于'上次刷新'这种刻意的次要信息）。"""
    menu_item._menuitem.setEnabled_(False)
    return menu_item


def _inert(menu_item):
    """挂 no-op callback，让 macOS 按常规文字色渲染（不灰），点击无效果。"""
    menu_item.set_callback(_noop)
    return menu_item

def _detail_text(mode, pct, reset, lang):
    if lang == "en":
        return f"  {mode}\t{pct:>3}% left   \t↻ {reset}"
    return f"  {mode}\t{pct:>3}% 剩余\t↻ {reset}"


def _appkit_color(hex_color, alpha=1.0):
    hex_color = hex_color.lstrip("#")
    red = int(hex_color[0:2], 16) / 255
    green = int(hex_color[2:4], 16) / 255
    blue = int(hex_color[4:6], 16) / 255
    return AppKit.NSColor.colorWithCalibratedRed_green_blue_alpha_(red, green, blue, alpha)


def _window_style_mask(*names):
    style = 0
    for name in names:
        style |= getattr(AppKit, f"NSWindowStyleMask{name}", getattr(AppKit, f"NS{name}WindowMask", 0))
    return style


def _fmt_widget_pct(value, lang="zh", remaining=True):
    if value is None:
        return "?"
    label = _tr(lang, "剩余", "left") if remaining else _tr(lang, "已用", "used")
    try:
        value = int(round(float(value)))
    except Exception:
        return f"{label} {value}%"
    return f"{label} {value}%"


def _fmt_widget_reset_epoch_or_iso(value, lang="zh"):
    if not value:
        return "?"
    if isinstance(value, (int, float)) or str(value).isdigit():
        return _fmt_reset_epoch(value, lang)
    formatted = _fmt_reset_iso(value, lang)
    return str(value) if formatted == "?" else formatted


def _short_widget_error(value):
    text = str(value or "")
    return text if len(text) <= 86 else text[:83] + "..."


def _widget_pct_value(value, default=0):
    try:
        return max(0, min(100, int(round(float(value)))))
    except Exception:
        return default


def _has_windowed_quota(data):
    for bucket in data.get("buckets") or []:
        if bucket.get("disabled"):
            continue
        window = str(bucket.get("window") or "").lower()
        name = " ".join(str(bucket.get(key) or "") for key in ("display_name", "bucket_name", "group_display_name", "model_id")).lower()
        if window or "5h" in name or "5 hour" in name or "weekly" in name or "week" in name:
            return True
    return False


# Values kept from an earlier read because the latest refresh failed or timed
# out. Fuchsia stays apart from the red/amber/orange quota warnings, so an old
# number never reads as a fresh, healthy one.
_STALE_VALUE_COLOR = "#f0abfc"


def _widget_risk_color(pct):
    pct = _widget_pct_value(pct)
    if pct <= 5:
        return "#fb7185"
    if pct <= 20:
        return "#fbbf24"
    return "#4ade80"


def _widget_risk_tone(pct):
    pct = _widget_pct_value(pct)
    if pct <= 5:
        return "#3f1d25", "#7f1d1d", "#fecdd3", "exclamationmark.triangle.fill"
    if pct <= 20:
        return "#3a2c16", "#854d0e", "#fde68a", "exclamationmark.circle.fill"
    return "#143320", "#166534", "#bbf7d0", "checkmark.circle.fill"


def _short_widget_name(value, limit=38):
    text = str(value or "?")
    return text if len(text) <= limit else text[: limit - 1] + "…"


def _credit_bool(value):
    if isinstance(value, bool):
        return value
    if isinstance(value, str):
        return value.strip().lower() in {"true", "1", "yes"}
    return bool(value)


def _format_codex_credit_balance(value):
    if isinstance(value, bool) or value is None:
        return None
    text = str(value).strip().replace(",", "")
    if not text:
        return None
    try:
        number = float(text)
    except (TypeError, ValueError):
        return None
    if number != number or number in (float("inf"), float("-inf")):
        return None
    if number.is_integer():
        return f"{int(number):,}"
    return f"{number:,.2f}".rstrip("0").rstrip(".")


def _api_credit_money(value, currency, lang="en"):
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return _tr(lang, "未知", "Unknown")
    code = str(currency or "").upper()
    amount = f"{float(value):,.2f}"
    if code == "USD":
        return f"${amount}"
    if code:
        return f"{amount} {code}"
    return _tr(lang, f"{amount}（币种未知）", f"{amount} (currency unknown)")


def _api_credit_observation_age(record, now):
    # The provider can update checked_at after a failed read while retaining
    # the original observation. Only observed_at dates the displayed data.
    stamp = record.get("observed_at")
    if not isinstance(stamp, str):
        return None
    try:
        observed = datetime.datetime.fromisoformat(stamp.replace("Z", "+00:00"))
        seconds = (now - observed).total_seconds()
    except (TypeError, ValueError, OverflowError):
        return None
    return seconds if seconds >= 0 else None


def _app_version_badge():
    return f"v{__version__} ({__build_version__})"


def _api_credit_failure_label(record, lang):
    codes = {record.get("error_code"), record.get("refresh_error_code")}
    if "platform_profile_access_denied" in codes:
        return _tr(lang, "浏览器数据访问被拒绝", "Browser data access denied")
    if "platform_profile_file_missing" in codes:
        return _tr(lang, "浏览器配置数据缺失", "Browser profile data missing")
    if "page_reading_invalid" in codes:
        return _tr(lang, "官网读数无效", "Saved website reading invalid")
    if "account_mismatch" in codes:
        return _tr(lang, "账号与绑定不一致", "Account differs from binding")
    if "google_credit_cookie_unavailable" in codes:
        return _tr(lang, "无法读取 Google 浏览器 Cookie", "Google browser cookies unavailable")
    if "google_platform_auth_unavailable" in codes:
        return _tr(lang, "无法读取 Google 登录或钥匙串", "Google sign-in or keychain unavailable")
    if "google_platform_profile_unavailable" in codes:
        return _tr(lang, "无法访问绑定的 Chrome 配置", "Bound Chrome profile unavailable")
    if "google_credit_timeout" in codes:
        return _tr(lang, "读取超时", "Read timed out")
    if "platform_session_unavailable" in codes:
        return _tr(lang, "无法读取官网登录状态", "Website sign-in unavailable")
    return _tr(lang, "刷新失败", "Refresh failed")


def _gemini_error_label(data, lang):
    err = str((data or {}).get("error") or "").lower()
    if (data or {}).get("browser_key_unavailable") or (data or {}).get("keychain_locked") or "authorization denied" in err:
        return _tr(lang, "无法访问浏览器钥匙串", "Browser keychain unavailable")
    if any(token in err for token in ("no google cookies", "cookie", "sign in", "401", "403", "登录")):
        return _tr(lang, "无法读取 Gemini 登录状态", "Gemini sign-in unavailable")
    return _tr(lang, "额度暂时不可用", "Quota temporarily unavailable")


def _cloudflare_error_label(data, lang):
    err = str((data or {}).get("error") or "").lower()
    if (data or {}).get("browser_key_unavailable") or (data or {}).get("keychain_locked") or "authorization denied" in err:
        return _tr(lang, "无法访问浏览器钥匙串", "Browser keychain unavailable")
    if any(token in err for token in ("session expired", "403", "401", "sign in", "cookie", "登录")):
        return _tr(lang, "Cloudflare 登录已过期", "Cloudflare sign-in expired")
    return _tr(lang, "额度暂时不可用", "Quota temporarily unavailable")


def _google_flow_error_label(data, lang):
    info = data if isinstance(data, dict) else {}
    err = str(info.get("error") or "").lower()
    if info.get("browser_key_unavailable") or info.get("keychain_locked") or "authorization denied" in err:
        return _tr(lang, "无法访问浏览器钥匙串", "Browser keychain unavailable")
    if any(token in err for token in ("sign-in", "sign in", "cookie", "401", "403", "no chrome profiles", "登录")):
        return _tr(lang, "无法读取 Google Flow 登录状态", "Google Flow sign-in unavailable")
    return _tr(lang, "额度暂时不可用", "Quota temporarily unavailable")


def _google_flow_reset_label(data, lang):
    info = data if isinstance(data, dict) else {}
    raw = info.get("reset_at") or info.get("reset_time")
    if not isinstance(raw, str) or not raw.strip():
        return None
    try:
        dt = datetime.datetime.fromisoformat(raw.strip().replace("Z", "+00:00"))
        if dt.tzinfo is None:
            return None
        local_dt = dt.astimezone()
        now = datetime.datetime.now().astimezone()
        return local_dt.strftime("%m-%d %H:%M" if local_dt.year == now.year else "%Y-%m-%d")
    except (ValueError, TypeError, OverflowError, OSError):
        return None


def _page_read_local_time(stamp):
    if not isinstance(stamp, str) or not stamp.strip():
        return None
    try:
        dt = datetime.datetime.fromisoformat(stamp.strip().replace("Z", "+00:00"))
        if dt.tzinfo is None:
            return None
        return dt.astimezone().strftime("%Y-%m-%d %H:%M %Z")
    except (ValueError, TypeError, OSError):
        return None


def _earliest_grant_expiry(grants):
    """Earliest local YYYY-MM-DD expiry among active positive grants, or None."""
    if not isinstance(grants, list) or not grants:
        return None
    dates = []
    for grant in grants:
        if not isinstance(grant, dict) or grant.get("expired"):
            continue
        remaining = grant.get("remaining")
        if isinstance(remaining, (int, float)) and remaining <= 0:
            continue
        try:
            dt = datetime.datetime.fromisoformat(str(grant.get("expires_at") or "").replace("Z", "+00:00"))
            if dt.tzinfo is None:
                return None
            local_dt = dt.astimezone()
            dates.append(local_dt)
        except (ValueError, TypeError, OverflowError, OSError):
            return None
    if not dates:
        return None
    try:
        return min(dates).strftime("%Y-%m-%d")
    except (ValueError, OverflowError, OSError):
        return None


def _inline_credit_label(base, amount, grants, lang, *, page_expiry=None, is_page_snapshot=False):
    if is_page_snapshot:
        return f"{base} · {page_expiry}" if page_expiry else base
    if not isinstance(amount, bool) and isinstance(amount, (int, float)) and math.isfinite(amount) and amount > 0:
        expiry = _earliest_grant_expiry(grants)
        if expiry:
            return f"{base} · {expiry}"
        return f"{base} · {_tr(lang, '到期未知', 'expiry unknown')}"
    return base


def _tranche_urgency_color(urgency, default_color):
    if urgency == "red":
        return "#fca5a5"
    if urgency == "yellow":
        return "#fbbf24"
    return default_color


def _tranche_countdown_label(tranche, lang):
    raw_hours = tranche.get("hours_to_expire")
    if isinstance(raw_hours, bool) or not isinstance(raw_hours, (int, float)) or not math.isfinite(float(raw_hours)):
        hours = None
    else:
        hours = max(0.0, float(raw_hours))
    if hours is not None and hours <= 24.0:
        h = max(1, int(round(hours)))
        return _tr(lang, f"{h}h内到期", f"{h}h left")
    if hours is not None and hours <= 48.0:
        return _tr(lang, "明天到期", "tomorrow")
    raw = str(tranche.get("expires_at") or "").strip()
    try:
        local_dt = datetime.datetime.fromisoformat(raw.replace("Z", "+00:00")).astimezone()
        now_local = datetime.datetime.now().astimezone()
        return local_dt.strftime("%m-%d" if local_dt.year == now_local.year else "%Y-%m-%d")
    except (ValueError, TypeError, OverflowError, OSError):
        return _tr(lang, "即将到期", "expiring")


def _api_credit_balance_rows(
    base_zh,
    base_en,
    amount,
    currency,
    grants,
    lang,
    default_color,
    *,
    page_expiry=None,
    is_page_snapshot=False,
    now_epoch=None,
):
    """Build 1 or 2 widget rows for a credit bucket, splitting overlapping tranches cleanly."""
    base = _tr(lang, base_zh, base_en)
    tranche = None if is_page_snapshot else summarize_next_expiring_tranche(grants, now_epoch=now_epoch)
    if tranche is None:
        return [(
            _inline_credit_label(
                base, amount, grants, lang,
                page_expiry=page_expiry, is_page_snapshot=is_page_snapshot,
            ),
            _api_credit_money(amount, currency, lang),
            default_color,
            None,
        )]
    urgency = tranche.get("urgency")
    tranche_rem = float(tranche.get("remaining") or 0)
    alert_urgency = urgency if urgency in {"red", "yellow"} and tranche_rem >= 1.0 else None
    urgent_color = _tranche_urgency_color(urgency, default_color)
    overlap_n = int(tranche.get("overlap_count") or 1)
    partial = (
        not isinstance(amount, bool)
        and isinstance(amount, (int, float))
        and math.isfinite(amount)
        and tranche_rem < float(amount) - 0.01
    )
    if overlap_n > 1 or (partial and urgency in {"red", "yellow"}):
        countdown = _tranche_countdown_label(tranche, lang)
        expiring_label = f"{_tr(lang, '即将到期', 'Expiring soon')} · {countdown}"
        total_label = (
            f"{base} · {_tr(lang, f'含 {overlap_n} 批重叠', f'{overlap_n} overlapping')}"
            if overlap_n > 1
            else base
        )
        return [
            (expiring_label, _api_credit_money(tranche_rem, currency, lang), urgent_color, alert_urgency),
            (total_label, _api_credit_money(amount, currency, lang), default_color, None),
        ]
    if urgency in {"red", "yellow"}:
        label = f"{base} · {_tranche_countdown_label(tranche, lang)}"
        return [(label, _api_credit_money(tranche_rem, currency, lang), urgent_color, alert_urgency)]
    return [(
        _inline_credit_label(base, amount, grants, lang),
        _api_credit_money(amount, currency, lang),
        default_color,
        None,
    )]


def _api_credit_relative_age(seconds, lang):
    if seconds is None:
        return _tr(lang, "无记录", "None recorded")
    if seconds < 60:
        return _tr(lang, "刚刚", "Just now")
    if seconds < 3600:
        minutes = int(seconds // 60)
        return _tr(lang, f"{minutes} 分钟前", f"{minutes}m ago")
    if seconds < 86400:
        hours = int(seconds // 3600)
        return _tr(lang, f"{hours} 小时前", f"{hours}h ago")
    days = int(seconds // 86400)
    return _tr(lang, f"{days} 天前", f"{days}d ago")


def _api_credit_status_text(record, lang="en"):
    status = str((record or {}).get("status") or "unknown")
    code = str((record or {}).get("error_code") or "")
    if status == "stale":
        stale_reason = {
            "auth_unavailable": ("最近读取失败 · Claude Platform 登录不可用", "Stale · Claude Platform sign-in unavailable"),
            "fetch_failed": ("最近读取失败", "Stale · latest read failed"),
            "singleflight_timeout": ("等待读取超时", "Stale · waiting for read timed out"),
        }.get(code)
        if stale_reason:
            return stale_reason[0 if lang == "zh" else 1]
        return _tr(lang, "过期数据", "Stale data")
    labels = {
        "binding_required": ("未知 · 需要账号绑定", "Unknown · account binding required"),
        "source_unverified": ("未知 · 账单数据源未验证", "Unknown · billing source unverified"),
        "balance_unreported": ("未知 · 来源未报告余额", "Unknown · source reported no balance"),
        "account_mismatch": ("错误 · 账号不匹配", "Error · account mismatch"),
        "auth_unavailable": ("错误 · Claude Platform 登录不可用", "Error · Claude Platform sign-in unavailable"),
    }
    if code in labels:
        label = labels[code][0 if lang == "zh" else 1]
        refresh_error = str((record or {}).get("refresh_error_code") or "")
        if status == "unknown" and refresh_error:
            refresh_labels = {
                "fetch_failed": ("最近刷新失败", "latest refresh failed"),
                "auth_unavailable": ("最近刷新时登录不可用", "sign-in unavailable on latest refresh"),
                "singleflight_timeout": ("最近刷新等待超时", "latest refresh wait timed out"),
                "singleflight_capacity": ("最近刷新繁忙", "latest refresh was busy"),
            }
            refresh_label = refresh_labels.get(refresh_error, ("最近刷新失败", "latest refresh failed"))
            label += " · " + refresh_label[0 if lang == "zh" else 1]
        return label
    if status == "ok":
        return _tr(lang, "正常", "OK")
    if status == "error":
        return _tr(lang, "读取失败", "Read failed")
    return _tr(lang, "未知", "Unknown")


def _codex_credit_summary(data, lang="zh"):
    credits = data.get("credits") if isinstance(data, dict) else None
    if not isinstance(credits, dict):
        return None
    has_credits = credits.get("has_credits", credits.get("hasCredits"))
    unlimited = credits.get("unlimited")
    if _credit_bool(unlimited):
        return _tr(lang, "Codex 积分不限量", "Codex credits unlimited")
    if not _credit_bool(has_credits):
        return None
    balance = _format_codex_credit_balance(credits.get("balance"))
    if balance is None:
        balance = _tr(lang, "可用", "available")
    return _tr(lang, f"Codex 积分 {balance}", f"Codex credits {balance}")


def _codex_credit_rows(data, lang="zh", *, now_epoch=None):
    """Build 1 or 2 widget rows for Codex credits with FIFO tranche expiry split."""
    credits = data.get("credits") if isinstance(data, dict) else None
    if not isinstance(credits, dict):
        return []
    default_color = "#93c5fd"
    if _credit_bool(credits.get("unlimited")):
        return [(_tr(lang, "积分", "Credits"), _tr(lang, "不限量", "unlimited"), default_color, None)]
    has_credits = credits.get("has_credits", credits.get("hasCredits"))
    if not _credit_bool(has_credits):
        return []
    raw_balance = credits.get("balance")
    total_str = _format_codex_credit_balance(raw_balance) or _tr(lang, "可用", "available")
    batches = credits.get("batches")
    tranche = summarize_next_expiring_tranche(batches, now_epoch=now_epoch) if isinstance(batches, list) else None
    if tranche is None and isinstance(credits.get("next_expiring_tranche"), dict):
        raw_t = credits["next_expiring_tranche"]
        tranche = summarize_next_expiring_tranche(
            [{"remaining": raw_t.get("remaining"), "granted": raw_t.get("granted"), "expires_at": raw_t.get("expires_at")}],
            now_epoch=now_epoch,
        )
        if tranche is not None:
            raw_ov = raw_t.get("overlap_count")
            if isinstance(raw_ov, int) and not isinstance(raw_ov, bool) and raw_ov > 1:
                tranche["overlap_count"] = raw_ov
    if tranche is None:
        return [(_tr(lang, "积分", "Credits"), total_str, default_color, None)]
    urgency = tranche.get("urgency")
    rem_val = float(tranche.get("remaining") or 0)
    alert_urgency = urgency if urgency in {"red", "yellow"} and rem_val >= 100.0 else None
    urgent_color = _tranche_urgency_color(urgency, default_color)
    overlap_n = int(tranche.get("overlap_count") or 1)
    total_num = None
    if raw_balance is not None and not isinstance(raw_balance, bool):
        try:
            parsed_total = float(str(raw_balance).strip().replace(",", ""))
            if math.isfinite(parsed_total):
                total_num = parsed_total
        except (TypeError, ValueError):
            pass
    partial = total_num is not None and rem_val < total_num - 0.01
    countdown = _tranche_countdown_label(tranche, lang)
    if overlap_n > 1 or (partial and urgency in {"red", "yellow"}):
        exp_val = _format_codex_credit_balance(rem_val) or total_str
        exp_label = f"{_tr(lang, '即将到期积分', 'Expiring credits')} · {countdown}"
        tot_label = (
            f"{_tr(lang, '总积分', 'Total credits')} · {_tr(lang, f'含 {overlap_n} 批重叠', f'{overlap_n} overlapping')}"
            if overlap_n > 1
            else _tr(lang, "总积分", "Total credits")
        )
        return [
            (exp_label, exp_val, urgent_color, alert_urgency),
            (tot_label, total_str, default_color, None),
        ]
    label = f"{_tr(lang, '积分', 'Credits')} · {countdown}"
    return [(label, total_str, urgent_color, alert_urgency)]


def _grok_credit_text(data):
    """Prepaid Extra Usage Credits; hidden at $0 like the empty Grok page row."""
    cents = (data or {}).get("prepaid_balance_cents") or 0
    try:
        cents = int(cents)
    except (TypeError, ValueError):
        return None
    if cents <= 0:
        return None
    return f"${cents / 100:,.2f}"


_GJ_OPS_STATE_PATH = pathlib.Path.home() / ".global-jade" / "ops-console" / "state.json"
_GJ_OPS_STATE_MAX_BYTES = 512 * 1024
_GJ_PROVIDER_DISPLAY_NAMES = {
    "google": "Google",
    "gemini": "Gemini",
    "claude": "Claude",
    "codex": "Codex",
    "grok": "Grok",
    "copilot": "Copilot",
    "runninghub": "RunningHub",
    "google_flow": "Flow",
}


def _gj_finite_float(value):
    if isinstance(value, bool) or value is None:
        return None
    try:
        num = float(value)
    except (TypeError, ValueError, OverflowError):
        return None
    return num if math.isfinite(num) else None


def _gj_routing_is_fresh(routing, now_ts=None):
    if not isinstance(routing, dict):
        return False
    gen_ts = _gj_finite_float(routing.get("generated_ts"))
    stale_after = _gj_finite_float(routing.get("stale_after_sec"))
    if gen_ts is None or stale_after is None:
        return False
    now = time.time() if now_ts is None else _gj_finite_float(now_ts)
    if now is None:
        return False
    age = now - gen_ts
    return -60.0 <= age <= stale_after


def _load_gj_routing_state(path=None, *, now_ts=None):
    """Read-only, freshness-gated single-source loader for Global Jade ops-console routing.

    Presentation layer only (never called by ai_limit/api_server.py to avoid circular
    dependency). Returns None cleanly when missing, symlinked, oversized, invalid, or stale.
    """
    target = pathlib.Path(path) if path is not None else _GJ_OPS_STATE_PATH
    try:
        if target.parent.is_symlink() or target.is_symlink():
            return None
        fd = os.open(str(target), os.O_RDONLY | os.O_NOFOLLOW)
    except OSError:
        return None
    try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode) or st.st_size > _GJ_OPS_STATE_MAX_BYTES:
            return None
        chunks = []
        remaining = _GJ_OPS_STATE_MAX_BYTES + 1
        while remaining > 0:
            chunk = os.read(fd, min(65536, remaining))
            if not chunk:
                break
            chunks.append(chunk)
            remaining -= len(chunk)
        raw = b"".join(chunks)
    except OSError:
        return None
    finally:
        os.close(fd)
    if len(raw) > _GJ_OPS_STATE_MAX_BYTES:
        return None
    try:
        payload = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        return None
    if not isinstance(payload, dict):
        return None
    gen_ts = _gj_finite_float(payload.get("generated_ts"))
    if gen_ts is None and isinstance(payload.get("generated_at"), str):
        try:
            dt_obj = datetime.datetime.fromisoformat(payload["generated_at"].replace("Z", "+00:00"))
            if dt_obj.tzinfo is not None:
                gen_ts = dt_obj.timestamp()
        except ValueError:
            gen_ts = None
    stale_after = _gj_finite_float(payload.get("stale_after_sec"))
    stale_after = 900.0 if stale_after is None else max(60.0, min(7200.0, stale_after))
    resources = payload.get("resources")
    if not isinstance(resources, dict):
        return None
    raw_providers = resources.get("providers")
    if not isinstance(raw_providers, list):
        return None
    providers_map = {}
    for row in raw_providers[:64]:
        if not isinstance(row, dict):
            continue
        key = row.get("provider")
        if not isinstance(key, str) or not key.strip():
            continue
        key = key.strip().lower()
        providers_map[key] = {
            "remaining_percent": _gj_finite_float(row.get("remaining_percent")),
            "hours_to_reset": _gj_finite_float(row.get("hours_to_reset")),
            "surplus_percent": _gj_finite_float(row.get("surplus_percent")),
            "pace_advice": str(row.get("pace_advice") or "").strip().lower() or None,
            "tier_label": str(row.get("tier_label") or "").strip().lower() or None,
        }
    raw_sb = resources.get("self_budget")
    self_budget = {}
    if isinstance(raw_sb, dict):
        for key, item in raw_sb.items():
            if not isinstance(key, str) or not isinstance(item, dict):
                continue
            mode = str(item.get("mode") or "").strip().lower() or None
            self_budget[key.strip().lower()] = {
                "mode": mode,
                "burn_rate_pct_per_h": _gj_finite_float(item.get("burn_rate_pct_per_h")),
                "projected_exhaust_h": _gj_finite_float(item.get("projected_exhaust_h")),
            }
    raw_primary = resources.get("primary_dev")
    primary_dev = raw_primary.strip().lower() if isinstance(raw_primary, str) and raw_primary.strip() else None
    raw_delegates = resources.get("delegate_ranking")
    delegate_ranking = [
        item.strip().lower()
        for item in (raw_delegates if isinstance(raw_delegates, list) else [])[:16]
        if isinstance(item, str) and item.strip()
    ]
    raw_primary_mode = resources.get("primary_dev_mode")
    primary_dev_mode = (
        raw_primary_mode.strip().lower()
        if isinstance(raw_primary_mode, str) and raw_primary_mode.strip()
        else "pinned"
    )
    routing = {
        "generated_ts": gen_ts,
        "stale_after_sec": stale_after,
        "primary_dev": primary_dev,
        "primary_dev_mode": primary_dev_mode,
        "primary_dev_available": bool(resources.get("primary_dev_available", True)),
        "delegate_ranking": delegate_ranking,
        "self_budget": self_budget,
        "providers": providers_map,
    }
    return routing if _gj_routing_is_fresh(routing, now_ts=now_ts) else None


def _gj_fmt_reset_hours(hours):
    val = _gj_finite_float(hours)
    if val is None or val < 0:
        return None
    if val < 10.0:
        return f"{val:.1f}h"
    return f"{int(round(val))}h"


def _gj_provider_role(provider, routing, lang="zh"):
    if not isinstance(routing, dict):
        return None, None
    key = str(provider or "").strip().lower()
    mode = ((routing.get("self_budget") or {}).get(key) or {}).get("mode")
    if mode == "dispatch_only":
        return _tr(lang, "禁派", "Blocked"), "red"
    if key == routing.get("primary_dev") and routing.get("primary_dev_available", True):
        is_auto = str(routing.get("primary_dev_mode") or "pinned").strip().lower() == "auto"
        if mode == "lean":
            return (
                _tr(lang, "自动主力·省用", "Auto·Lean") if is_auto else _tr(lang, "主力·省用", "Primary·Lean")
            ), "yellow"
        return (
            _tr(lang, "自动主力", "Auto Primary") if is_auto else _tr(lang, "主力", "Primary")
        ), "green"
    delegates = routing.get("delegate_ranking") or []
    if key in delegates:
        rank = delegates.index(key) + 1
        if mode == "lean":
            return _tr(lang, f"委派#{rank}·省用", f"Del#{rank}·Lean"), "yellow"
        return _tr(lang, f"委派#{rank}", f"Del#{rank}"), ("green" if rank <= 2 else "neutral")
    if mode == "lean":
        return _tr(lang, "省着用", "Lean"), "yellow"
    return None, None


def _gj_provider_badge(provider, routing, lang="zh"):
    """Return `(badge_text, hex_color)` from Global Jade single-source state, or None."""
    if not isinstance(routing, dict):
        return None
    key = str(provider or "").strip().lower()
    prov = (routing.get("providers") or {}).get(key)
    if not isinstance(prov, dict):
        return None
    surplus = _gj_finite_float(prov.get("surplus_percent"))
    tier_label = prov.get("tier_label")
    if tier_label == "metered_credits" or (key in {"runninghub", "google_flow"} and surplus is None):
        return _tr(lang, "按量积分", "Metered"), "#a1a1aa"
    if surplus is None:
        return None
    role_text, role_tone = _gj_provider_role(key, routing, lang)
    reset_text = _gj_fmt_reset_hours(prov.get("hours_to_reset"))
    parts = [p for p in (role_text, f"{surplus:+.1f}%", reset_text) if p]
    text = " · ".join(parts)
    advice = prov.get("pace_advice")
    if role_tone == "red" or surplus <= -15.0:
        color = "#fca5a5"
    elif role_tone == "yellow" or surplus < 0.0:
        color = "#fbbf24"
    elif role_tone == "green" or surplus >= 5.0 or advice == "burn_first":
        color = "#86efac"
    else:
        color = "#a1a1aa"
    return text, color


def _gj_routing_summary_strip(routing, lang="zh"):
    """Build one compact top routing strip mirroring 18790, or None when unavailable."""
    if not isinstance(routing, dict):
        return None
    providers_map = routing.get("providers") or {}
    self_budget = routing.get("self_budget") or {}

    def _entry(key):
        label = _GJ_PROVIDER_DISPLAY_NAMES.get(key, key.capitalize())
        prov = providers_map.get(key) or {}
        surplus = _gj_finite_float(prov.get("surplus_percent"))
        rem = _gj_finite_float(prov.get("remaining_percent"))
        if surplus is not None:
            return f"{label} ({surplus:+.1f}%)"
        if rem is not None:
            return f"{label} ({rem:.0f}%)"
        return label

    segments = []
    primary = routing.get("primary_dev")
    if primary and routing.get("primary_dev_available", True):
        is_auto = str(routing.get("primary_dev_mode") or "pinned").strip().lower() == "auto"
        prefix = "auto→" if is_auto else ""
        segments.append(f"{_tr(lang, '主力', 'Primary')} {prefix}{_entry(primary)}")
    delegates = [k for k in (routing.get("delegate_ranking") or []) if k != primary][:3]
    if delegates:
        segments.append(f"{_tr(lang, '委派', 'Delegate')} {' > '.join(_entry(k) for k in delegates)}")
    blocked = [
        k for k, info in self_budget.items()
        if isinstance(info, dict) and info.get("mode") == "dispatch_only" and k in providers_map
    ]
    if blocked:
        segments.append(f"{_tr(lang, '禁派', 'Blocked')} {', '.join(_entry(k) for k in blocked[:2])}")
    if not segments:
        return None
    return "⚡ " + "  ·  ".join(segments)


def _compact_widget_quota_name(value):
    """Shorten provider-owned quota labels without losing their window."""
    text = str(value or "limit").strip()
    lower = text.lower()
    window = "5h" if any(token in lower for token in ("five hour", "5 hour", "5h")) else None
    if any(token in lower for token in ("weekly", "week", "1周", "每周")):
        window = "Weekly"
    if "claude and gpt" in lower or "claude + gpt" in lower:
        return f"Claude + GPT · {window}" if window else "Claude + GPT"
    if "gemini models" in lower:
        return f"Gemini · {window}" if window else "Gemini"
    if lower.startswith("balance /"):
        return window or text.split("/", 1)[-1].strip()
    if "weekly usage limit" in lower:
        return "Weekly"
    if "five hour" in lower or "5 hour" in lower:
        return "5h"
    if "copilot / ai credits" in lower:
        return text.replace("Copilot / ", "", 1)
    return _short_widget_name(text, 30)

# ── 主 App ────────────────────────────────────────────────────────────────────

class AiLimitApp(rumps.App):
    # Venice joined after the other services; a class default keeps instances
    # built without __init__ (tests, partial setups) from tripping on it.
    _venice = None
    _cloudflare = None
    _runninghub = None
    _google_flow = None

    def __init__(self):
        super().__init__("…", quit_button=None)
        self._state = _load_state()
        self._claude = None
        self._codex  = None
        self._deepseek = None
        self._venice = None
        self._cloudflare = None
        self._runninghub = None
        self._google = None
        self._gemini = None
        self._google_flow = None
        self._copilot = None
        self._grok = None
        self._gj_routing = _load_gj_routing_state()
        self._widget_panel = None
        self._widget_content = None
        self._widget_last_layout_size = None
        # 后台线程把抓取结果放这里，由主线程的 _apply_pending 定时器接力
        self._pending = None
        self._pending_lock = threading.Lock()
        self._api_credits_v1 = None
        self._background_refresh_state_lock = threading.Lock()
        self._background_refresh_inflight = False
        self._background_refresh_force_pending = False
        self._build_menu()

    # ── 菜单构建 ──────────────────────────────────────────────────────────────

    def _build_menu(self):
        lang = self._state["lang"]

        # Claude 区块（段头 + 详情都挂 no-op callback 避免 macOS 自动灰化）
        self._claude_header = _inert(rumps.MenuItem("Claude Code"))
        self._claude_source = _inert(rumps.MenuItem("  source  …"))
        self._claude_5h     = _inert(rumps.MenuItem("  5h  …"))
        self._claude_7d     = _inert(rumps.MenuItem("  7d  …"))

        # CodeX 区块
        self._codex_header = _inert(rumps.MenuItem("CodeX"))
        self._codex_source = _inert(rumps.MenuItem("  source  …"))
        self._codex_5h     = _inert(rumps.MenuItem("  5h  …"))
        self._codex_7d     = _inert(rumps.MenuItem("  7d  …"))
        self._codex_bucket_items = [
            _inert(rumps.MenuItem("  bucket  …")) for _ in range(8)
        ]

        self._deepseek_header  = _inert(rumps.MenuItem("DeepSeek"))
        self._deepseek_source  = _inert(rumps.MenuItem("  source  …"))
        self._deepseek_main    = _inert(rumps.MenuItem("  balance  …"))
        self._deepseek_detail  = _inert(rumps.MenuItem("  detail  …"))

        self._google_header    = _inert(rumps.MenuItem("Google"))
        self._google_source    = _inert(rumps.MenuItem("  source  …"))
        self._google_main      = _inert(rumps.MenuItem("  quota  …"))
        self._google_detail    = _inert(rumps.MenuItem("  detail  …"))
        self._google_bucket_items = [
            _inert(rumps.MenuItem("  bucket  …")) for _ in range(8)
        ]

        self._gemini_header    = _inert(rumps.MenuItem("Gemini App"))
        self._gemini_source    = _inert(rumps.MenuItem("  source  …"))
        self._gemini_main      = _inert(rumps.MenuItem("  quota  …"))
        self._gemini_detail    = _inert(rumps.MenuItem("  detail  …"))
        self._gemini_items = [
            _inert(rumps.MenuItem("  item  …")) for _ in range(8)
        ]

        # 上次刷新（次要信息，刻意灰色）
        self._last_refresh = _disable(rumps.MenuItem("…"))

        # 默认窗口子菜单
        self._mode_5h = rumps.MenuItem("5 小时" if lang == "zh" else "5 hours",
                                       callback=self._set_mode_5h)
        self._mode_7d = rumps.MenuItem("7 天" if lang == "zh" else "7 days",
                                       callback=self._set_mode_7d)
        mode_label = "默认窗口" if lang == "zh" else "Default window"
        self._mode_menu = rumps.MenuItem(mode_label)
        self._mode_menu.add(self._mode_5h)
        self._mode_menu.add(self._mode_7d)

        # 语言子菜单
        self._lang_zh = rumps.MenuItem("中文", callback=self._set_lang_zh)
        self._lang_en = rumps.MenuItem("English", callback=self._set_lang_en)
        lang_label = "语言" if lang == "zh" else "Language"
        self._lang_menu = rumps.MenuItem(lang_label)
        self._lang_menu.add(self._lang_zh)
        self._lang_menu.add(self._lang_en)

        # 监控服务子菜单
        self._svc_claude = rumps.MenuItem("Claude Code", callback=self._toggle_claude)
        self._svc_codex  = rumps.MenuItem("CodeX",       callback=self._toggle_codex)
        self._svc_deepseek = rumps.MenuItem("DeepSeek",  callback=self._toggle_deepseek)
        self._svc_venice = rumps.MenuItem("Venice", callback=self._toggle_venice)
        self._svc_cloudflare = rumps.MenuItem("Cloudflare", callback=self._toggle_cloudflare)
        self._svc_runninghub = rumps.MenuItem("RunningHub", callback=self._toggle_runninghub)
        self._svc_google = rumps.MenuItem("Google", callback=self._toggle_google)
        self._svc_gemini = rumps.MenuItem("Gemini App", callback=self._toggle_gemini)
        self._svc_google_flow = rumps.MenuItem("Google Flow", callback=self._toggle_google_flow)
        self._svc_copilot = rumps.MenuItem("Copilot", callback=self._toggle_copilot)
        self._svc_grok = rumps.MenuItem("Grok", callback=self._toggle_grok)
        svc_label = "监控服务" if lang == "zh" else "Services"
        self._svc_menu = rumps.MenuItem(svc_label)
        self._svc_menu.add(self._svc_claude)
        self._svc_menu.add(self._svc_codex)
        self._svc_menu.add(self._svc_deepseek)
        self._svc_menu.add(self._svc_venice)
        self._svc_menu.add(self._svc_runninghub)
        self._svc_menu.add(self._svc_cloudflare)
        self._svc_menu.add(self._svc_google)
        self._svc_menu.add(self._svc_gemini)
        self._svc_menu.add(self._svc_google_flow)
        self._svc_menu.add(self._svc_copilot)
        self._svc_menu.add(self._svc_grok)

        # 开机自启
        self._login_item = rumps.MenuItem(
            "开机自启" if lang == "zh" else "Launch at Login",
            callback=self._toggle_login_item,
        )
        self._update_login_item_check()

        # 操作项
        self._refresh_item = rumps.MenuItem(
            "立即刷新" if lang == "zh" else "Refresh now",
            callback=self._force_refresh,
        )
        self._widget_item = rumps.MenuItem(
            "打开独立额度浮窗" if lang == "zh" else "Open quota widget",
            callback=self._toggle_widget,
        )
        self._codex_dash = rumps.MenuItem(
            "打开 CodeX 分析页" if lang == "zh" else "Open CodeX analytics",
            callback=lambda _: webbrowser.open("https://chatgpt.com/codex/cloud/settings/analytics"),
        )
        self._claude_dash = rumps.MenuItem(
            "打开 Claude 用量页" if lang == "zh" else "Open Claude usage",
            callback=lambda _: webbrowser.open("https://claude.ai/settings/usage"),
        )
        self._claude_billing_dash = rumps.MenuItem(
            "打开 Claude API 账单页" if lang == "zh" else "Open Claude API billing",
            callback=lambda _: webbrowser.open(CLAUDE_BILLING_URL),
        )
        self._openai_billing_dash = rumps.MenuItem(
            "打开 OpenAI API 账单页" if lang == "zh" else "Open OpenAI API billing",
            callback=lambda _: webbrowser.open(OPENAI_BILLING_URL),
        )
        self._deepseek_dash = rumps.MenuItem(
            "打开 DeepSeek 用量页" if lang == "zh" else "Open DeepSeek usage",
            callback=lambda _: webbrowser.open(_DEEPSEEK_USAGE_URL),
        )
        self._venice_dash = rumps.MenuItem(
            "打开 Venice API 页" if lang == "zh" else "Open Venice API dashboard",
            callback=lambda _: webbrowser.open(_VENICE_API_URL),
        )
        self._runninghub_dash = rumps.MenuItem(
            "打开 RunningHub" if lang == "zh" else "Open RunningHub",
            callback=lambda _: webbrowser.open(_RUNNINGHUB_URL),
        )
        self._cloudflare_dash = rumps.MenuItem(
            "打开 Cloudflare 额度页" if lang == "zh" else "Open Cloudflare credits",
            callback=lambda _: webbrowser.open(_CLOUDFLARE_CREDITS_URL),
        )
        self._google_dash = rumps.MenuItem(
            "打开 Google 配额说明页" if lang == "zh" else "Open Google quota docs",
            callback=lambda _: webbrowser.open(_GOOGLE_QUOTA_DOCS_URL),
        )
        self._google_credits_dash = rumps.MenuItem(
            "打开 Google API 赠金页" if lang == "zh" else "Open Google API credits",
            callback=lambda _: webbrowser.open(_GOOGLE_API_CREDITS_URL),
        )
        self._gemini_dash = rumps.MenuItem(
            "打开 Gemini App 用量页" if lang == "zh" else "Open Gemini App usage",
            callback=lambda _: webbrowser.open(_GEMINI_APP_USAGE_URL),
        )
        self._google_flow_dash = rumps.MenuItem(
            "打开 Google Flow" if lang == "zh" else "Open Google Flow",
            callback=lambda _: webbrowser.open(_GOOGLE_FLOW_URL),
        )
        self._copilot_dash = rumps.MenuItem(
            "打开 Copilot 用量页" if lang == "zh" else "Open Copilot usage",
            callback=lambda _: webbrowser.open(COPILOT_USAGE_URL),
        )
        self._grok_dash = rumps.MenuItem(
            "打开 Grok 用量页" if lang == "zh" else "Open Grok usage",
            callback=lambda _: webbrowser.open(GROK_USAGE_URL),
        )

        # 项目信息子菜单
        about_label = f"项目信息（ai-limit {__version__}）" if lang == "zh" else f"Project (ai-limit {__version__})"
        self._about_menu   = rumps.MenuItem(about_label)
        self._about_repo   = rumps.MenuItem(
            "打开项目仓库" if lang == "zh" else "Open project repository",
            callback=lambda _: webbrowser.open(_PROJECT_URL),
        )
        self._about_ver    = _disable(rumps.MenuItem(
            f"版本：ai-limit {__version__} ({__build_version__})" if lang == "zh" else f"Version: ai-limit {__version__} ({__build_version__})"
        ))
        self._about_scope  = _disable(rumps.MenuItem(
            "监控：Claude / CodeX / DeepSeek / Venice / RunningHub / Cloudflare / Google / Gemini App / Copilot / Grok" if lang == "zh" else "Monitors: Claude / CodeX / DeepSeek / Venice / RunningHub / Cloudflare / Google / Gemini App / Copilot / Grok"
        ))
        self._about_surfaces = _disable(rumps.MenuItem(
            "界面：菜单栏 / CLI / daemon" if lang == "zh" else "Surfaces: menu bar / CLI / daemon"
        ))
        self._about_status = _disable(rumps.MenuItem(
            "状态：当前版本已接入 Google、Gemini App、GitHub Copilot 与 Grok 配额" if lang == "zh" else "Status: current build includes Google, Gemini App, GitHub Copilot, and Grok quota"
        ))
        self._about_menu.add(self._about_repo)
        self._about_menu.add(self._about_ver)
        self._about_menu.add(self._about_scope)
        self._about_menu.add(self._about_surfaces)
        self._about_menu.add(self._about_status)

        # 退出
        self._quit_item = rumps.MenuItem(
            "退出" if lang == "zh" else "Quit",
            callback=rumps.quit_application,
        )

        self._page_sync_item = rumps.MenuItem(
            _tr(lang, "同步官网读数…", "Sync website readings…"),
            callback=self._page_sync_help,
        )
        self._import_page_item = rumps.MenuItem(
            _tr(lang, "导入已复制的官网读数", "Import copied website reading"),
            callback=self._import_page_reading,
        )

        self.menu = [
            self._widget_item,
            self._refresh_item,
            self._page_sync_item,
            self._import_page_item,
            None,
            self._mode_menu,
            self._lang_menu,
            self._svc_menu,
            self._login_item,
            None,
            self._codex_dash,
            self._claude_dash,
            self._claude_billing_dash,
            self._openai_billing_dash,
            self._deepseek_dash,
            self._venice_dash,
            self._runninghub_dash,
            self._cloudflare_dash,
            self._google_dash,
            self._google_credits_dash,
            self._gemini_dash,
            self._google_flow_dash,
            self._copilot_dash,
            self._grok_dash,
            None,
            self._about_menu,
            None,
            self._quit_item,
        ]
        # NSMenu otherwise shrinks to the longest localized label, so the
        # Chinese and English panels visibly jump between different widths.
        self.menu._menu.setMinimumWidth_(_MENU_MIN_WIDTH)
        self._update_mode_checks()
        self._update_lang_checks()
        self._update_service_checks()

    # ── 数据更新 ──────────────────────────────────────────────────────────────
    #
    # 原则：网络抓取一律在后台线程跑，绝对不阻塞主 UI 线程，否则切换菜单时
    # macOS 会显示转圈光标。
    # 流程：
    #   主线程触发    → 立即用 _load_cache() 重画一次（瞬时响应）
    #                → 启动后台线程 _async_refresh()
    #   后台线程     → 调 _fetch_claude / _fetch_codex（耗时几秒）
    #                → 把结果塞进 self._pending（加锁）
    #   主线程定时器 → _apply_pending 每 0.4s 检查 _pending，有就 apply + 重画

    @rumps.timer(0.3)
    def _init_render(self, sender):
        """启动后立即用缓存重画 + 后台拉一次最新数据。"""
        # At launch an older cache beats a blank window; each card is replaced
        # as soon as its own fresh read arrives.
        self._refresh_from_cache(max_age=_STARTUP_CACHE_MAX_AGE)
        self._show_widget_if_enabled()
        self._kick_background_fetch()
        sender.stop()

    @rumps.timer(_REFRESH_SEC)
    def _auto_refresh(self, _):
        """每 60s 后台拉一次。"""
        self._kick_background_fetch()

    @rumps.timer(_COOKIE_EXPORT_TICK_SEC)
    def _cookie_export_tick(self, _):
        """Optional scheduled cookie export; off unless the config enables it."""
        if getattr(self, "_cookie_export_running", False) or not _COOKIE_EXPORT_CONFIG.exists():
            return

        def run():
            try:
                from ai_limit.cookie_export import run_scheduled
                run_scheduled()
            except Exception:
                pass
            finally:
                self._cookie_export_running = False

        self._cookie_export_running = True
        threading.Thread(target=run, daemon=True).start()

    @rumps.timer(0.35)
    def _widget_resize_tick(self, _):
        """浮窗尺寸变化时重排 dashboard；不触发任何网络刷新。"""
        if not self._widget_is_visible() or self._widget_panel is None:
            return
        size = self._widget_panel.contentView().bounds().size
        current = (int(size.width), int(size.height))
        if self._widget_last_layout_size != current:
            self._render_widget()

    @rumps.timer(0.4)
    def _apply_pending(self, _):
        """主线程接力点：把后台线程取到的数据 apply 到 UI。

        重点：服务被禁用时不要清空内存里的旧数据。后台线程对禁用服务返回
        None 表示"没拉新的"，不是"清空"——保留上次的值，重新启用时菜单栏
        瞬间显示该服务的最近一次缓存，避免 1-2s 网络抓取的等待感。
        """
        with self._pending_lock:
            pending = self._pending
            self._pending = None
        if not pending:
            return
        if not isinstance(pending, dict):
            pending = dict(zip(_PENDING_ORDER, pending))
        claude, codex, deepseek, google, gemini, copilot, grok, api_credits_v1, venice, cloudflare, runninghub, google_flow = (
            pending.get(name) for name in _PENDING_ORDER)
        if claude is not None:
            self._claude = _keep_through_keychain_lock(self._claude, claude)
        if codex is not None:
            if _codex_transient_error(codex) and isinstance(self._codex, dict) and not self._codex.get("error"):
                codex = None
            elif _codex_unstable_sample(self._codex, codex):
                codex = None
            else:
                self._codex = codex
        if deepseek is not None:
            self._deepseek = deepseek
        if venice is not None:
            self._venice = venice
        if cloudflare is not None:
            self._cloudflare = _keep_through_keychain_lock(self._cloudflare, cloudflare)
        if runninghub is not None:
            self._runninghub = runninghub
        if google is not None:
            self._google = google
        if gemini is not None:
            self._gemini = _keep_through_keychain_lock(self._gemini, gemini)
        if google_flow is not None:
            self._google_flow = _keep_through_keychain_lock(self._google_flow, google_flow)
        if copilot is not None:
            self._copilot = copilot
        if grok is not None:
            self._grok = _keep_through_keychain_lock(self._grok, grok)
        if api_credits_v1 is not None:
            self._api_credits_v1 = api_credits_v1
        _save_cache(
            _claude_cache_entry(self._claude, self._api_credits_v1),
            {
                "codex": self._codex,
                "deepseek": self._deepseek,
                "venice": self._venice,
                "runninghub": self._runninghub,
                "cloudflare": self._cloudflare,
                "google": self._google,
                "gemini": self._gemini,
                "google_flow": self._google_flow,
                "copilot": self._copilot,
                "grok": self._grok,
                "api_credits_v1": _api_credits_cache_entries(self._api_credits_v1),
            },
        )
        self._render()

    def _refresh_from_cache(self, max_age=None):
        """主线程瞬时操作：读短缓存重画，不碰网络。"""
        claude, cached = _load_cache(max_age)
        codex = None
        deepseek = None
        venice = None
        cloudflare = None
        runninghub = None
        google = None
        gemini = None
        google_flow = None
        copilot = None
        grok = None
        if isinstance(cached, dict) and (
            "codex" in cached or "deepseek" in cached or "google" in cached or "gemini" in cached or "google_flow" in cached
            or "copilot" in cached or "grok" in cached or "venice" in cached or "cloudflare" in cached or "runninghub" in cached
        ):
            codex = cached.get("codex")
            deepseek = cached.get("deepseek")
            venice = cached.get("venice")
            runninghub = cached.get("runninghub")
            cloudflare = cached.get("cloudflare")
            google = cached.get("google")
            gemini = cached.get("gemini")
            google_flow = cached.get("google_flow")
            copilot = cached.get("copilot")
            grok = cached.get("grok")
        else:
            codex = cached
        # 不按 services 过滤——内存里保留两份数据，UI 显示由 _render 控
        if claude is not None:
            self._claude = claude
        if codex is not None:
            self._codex = codex
        if deepseek is not None:
            self._deepseek = deepseek
        if venice is not None:
            self._venice = venice
        if cloudflare is not None:
            self._cloudflare = cloudflare
        if runninghub is not None:
            self._runninghub = runninghub
        if google is not None:
            self._google = google
        if gemini is not None:
            self._gemini = gemini
        if google_flow is not None:
            self._google_flow = google_flow
        if copilot is not None:
            self._copilot = copilot
        if grok is not None:
            self._grok = grok
        self._render()

    def _kick_background_fetch(self):
        """启动后台线程抓数据；线程内不要碰任何 UI 对象。"""
        self._start_background_refresh(force_api_refresh=False)

    def _start_background_refresh(self, *, force_api_refresh: bool):
        """Admit one refresh worker and retain at most one pending manual refresh."""
        with self._background_refresh_state_lock:
            if self._background_refresh_inflight:
                self._background_refresh_force_pending |= force_api_refresh
                return
            self._background_refresh_inflight = True

        def run():
            force = force_api_refresh
            while True:
                try:
                    self._async_refresh(force_api_refresh=force)
                finally:
                    with self._background_refresh_state_lock:
                        rerun = self._background_refresh_force_pending
                        self._background_refresh_force_pending = False
                        if not rerun:
                            self._background_refresh_inflight = False
                if not rerun:
                    return
                force = True

        worker = threading.Thread(target=run, daemon=True)
        try:
            worker.start()
        except Exception:
            with self._background_refresh_state_lock:
                self._background_refresh_inflight = False
            raise

    def _async_refresh(self, *, force_api_refresh=False):
        """后台线程：并行抓各服务，谁先到谁先进 _pending。不能调任何 rumps/AppKit UI。

        Each result is merged into the pending dict as soon as it arrives, so
        _apply_pending draws that card right away instead of waiting for the
        slowest provider.
        """
        lang = self._state["lang"]
        services = self._state.get("services") or list(_SERVICES)
        site_results = {}
        if force_api_refresh:
            from ai_limit.page_refresh import refresh
            site_results = refresh(["openai"] + (["grok"] if "grok" in services else []))
        self._gj_routing = _load_gj_routing_state()
        jobs = {"api_credits_v1": lambda: _fetch_api_credit_balances(force=force_api_refresh)}
        for name, fetch in (
            ("claude", _fetch_claude), ("codex", _fetch_codex), ("deepseek", _fetch_deepseek),
            ("google", _fetch_google), ("gemini", _fetch_gemini_app), ("google_flow", _fetch_google_flow),
            ("copilot", _fetch_copilot), ("grok", _fetch_grok), ("venice", _fetch_venice),
            ("cloudflare", _fetch_cloudflare), ("runninghub", _fetch_runninghub),
        ):
            if name in services:
                if name in ("gemini", "google_flow"):
                    jobs[name] = (lambda fetch=fetch, f=force_api_refresh: fetch(lang, force=f))
                else:
                    jobs[name] = (lambda fetch=fetch: fetch(lang))
        with concurrent.futures.ThreadPoolExecutor(max_workers=_REFRESH_WORKERS) as pool:
            futures = {pool.submit(job): name for name, job in jobs.items()}
            for future in concurrent.futures.as_completed(futures):
                try:
                    value = future.result()
                except Exception:
                    continue  # keep the last good value for this provider
                if futures[future] == "grok" and site_results.get("grok") is False and value:
                    value["page_sync_failed"] = True
                if futures[future] == "api_credits_v1" and site_results.get("openai") is False and value and "openai" in value:
                    value["openai"]["page_sync_failed"] = True
                self._queue_pending(futures[future], value)

    def _queue_pending(self, name, value):
        if value is None:
            return
        with self._pending_lock:
            pending = self._pending if isinstance(self._pending, dict) else {}
            pending[name] = value
            self._pending = pending

    def _render(self):
        lang     = self._state["lang"]
        mode     = self._state["global"]
        services = self._state.get("services") or list(_SERVICES)
        show_claude = "claude" in services
        show_codex  = "codex"  in services
        show_deepseek = "deepseek" in services
        show_google = "google" in services
        show_gemini = "gemini" in services and gemini_has_verified_quota(self._gemini or {})
        claude = self._claude or {}
        codex  = self._codex  or {}
        deepseek = self._deepseek or {}
        google = self._google or {}
        gemini = self._gemini or {}

        # 系统栏只显示入口图标；额度细节交给独立浮窗。
        _set_bar_icon(self)

        # Claude 区块 —— 服务被关时整段隐藏
        self._claude_header._menuitem.setHidden_(not show_claude)
        self._claude_source._menuitem.setHidden_(not show_claude)
        self._claude_5h._menuitem.setHidden_(not show_claude)
        self._claude_7d._menuitem.setHidden_(not show_claude)
        if show_claude:
            if "error" in claude:
                self._claude_header.title = "Claude Code ⚠️"
                self._claude_source.title = _tr(lang, "  来源：browser error", "  Source: browser error")
                self._claude_5h.title = f"  {claude['error'][:60]}"
                self._claude_7d._menuitem.setHidden_(True)
            elif claude:
                plan = _fmt_plan(claude.get("plan"), lang)
                self._claude_header.title = f"Claude Code{plan}"
                note = _stale_note(claude, lang)
                if note:
                    reason = _stale_access_reason(claude, lang)
                    self._claude_source.title = _tr(lang, f"  来源：{note}，{reason}", f"  Source: {note}, {reason}")
                else:
                    self._claude_source.title = _tr(lang, "  来源：browser live", "  Source: browser live")
                c5_reset = _fmt_reset_iso(claude["5h_reset"], lang)
                c7_reset = _fmt_reset_iso(claude["7d_reset"], lang)
                self._claude_5h.title = _detail_text("5h", claude["5h_left"], c5_reset, lang)
                self._claude_7d.title = _detail_text("7d", claude["7d_left"], c7_reset, lang)

        # CodeX 区块
        self._codex_header._menuitem.setHidden_(not show_codex)
        self._codex_source._menuitem.setHidden_(not show_codex)
        self._codex_5h._menuitem.setHidden_(not show_codex)
        self._codex_7d._menuitem.setHidden_(not show_codex)
        for item in self._codex_bucket_items:
            item._menuitem.setHidden_(not show_codex)
        if show_codex:
            if "error" in codex:
                self._codex_header.title = "CodeX ⚠️"
                self._codex_source.title = _tr(lang, "  来源：browser error", "  Source: browser error")
                self._codex_5h.title = f"  {codex['error'][:60]}"
                self._codex_7d._menuitem.setHidden_(True)
                for item in self._codex_bucket_items:
                    item._menuitem.setHidden_(True)
            elif codex:
                plan = _fmt_plan(codex.get("plan"), lang)
                self._codex_header.title = f"CodeX{plan}"
                source = codex.get("source") or "unknown"
                source_label = {
                    "web": _tr(lang, "browser live", "browser live"),
                    "snapshot": _tr(lang, "local snapshot", "local snapshot"),
                    "live": _tr(lang, "codex app-server", "codex app-server"),
                }.get(source, source)
                self._codex_source.title = _tr(lang, f"  来源：{source_label}", f"  Source: {source_label}")
                x7_reset = _fmt_reset_epoch(codex["7d_reset"], lang)
                if codex.get("5h_left") is None:
                    self._codex_5h._menuitem.setHidden_(True)
                else:
                    x5_reset = _fmt_reset_epoch(codex.get("5h_reset"), lang)
                    self._codex_5h.title = _detail_text("5h", codex["5h_left"], x5_reset, lang)
                    self._codex_5h._menuitem.setHidden_(False)
                self._codex_7d.title = _detail_text("7d", codex["7d_left"], x7_reset, lang)
                buckets = codex.get("buckets") or []
                for index, item in enumerate(self._codex_bucket_items):
                    if index >= len(buckets):
                        item._menuitem.setHidden_(True)
                        continue
                    bucket = buckets[index]
                    group_name = bucket.get("group_display_name") or ""
                    bucket_name = bucket.get("display_name") or bucket.get("window") or "limit"
                    pct = bucket.get("remaining_percent")
                    if pct is None and bucket.get("used_percent") is not None:
                        pct = max(0, min(100, int(round(100 - bucket.get("used_percent")))))
                    pct_text = "?" if pct is None else f"{pct}%"
                    reset = bucket.get("resets_at") or bucket.get("reset_time")
                    reset_text = _fmt_reset_epoch(reset, lang) if reset else "?"
                    label = f"{group_name} / {bucket_name}" if group_name else bucket_name
                    item.title = _tr(
                        lang,
                        f"  {index + 1}. {label}\t{pct_text} 剩余\t↻ {reset_text}",
                        f"  {index + 1}. {label}\t{pct_text} left\t↻ {reset_text}",
                    )
                    item._menuitem.setHidden_(False)

        self._deepseek_header._menuitem.setHidden_(not show_deepseek)
        self._deepseek_source._menuitem.setHidden_(not show_deepseek)
        self._deepseek_main._menuitem.setHidden_(not show_deepseek)
        self._deepseek_detail._menuitem.setHidden_(not show_deepseek)
        if show_deepseek:
            if "error" in deepseek:
                self._deepseek_header.title = "DeepSeek ⚠️"
                self._deepseek_source.title = _tr(lang, "  来源：api key error", "  Source: api key error")
                self._deepseek_main.title = f"  {deepseek['error'][:60]}"
                self._deepseek_detail._menuitem.setHidden_(True)
            elif deepseek:
                primary = deepseek.get("primary") or {}
                currency = primary.get("currency", "USD")
                total = _fmt_balance_short(primary)
                granted = fmt_money(primary.get("granted_balance", "0"), currency)
                topped = fmt_money(primary.get("topped_up_balance", "0"), currency)
                available = _tr(lang, "可用", "available") if deepseek.get("available") else _tr(lang, "余额不足", "insufficient")
                self._deepseek_header.title = "DeepSeek"
                self._deepseek_source.title = _tr(lang, "  来源：api key live", "  Source: api key live")
                self._deepseek_main.title = _tr(lang, f"  余额\t{total}\t{available}", f"  Balance\t{total}\t{available}")
                self._deepseek_detail.title = _tr(lang, f"  赠送 {granted}  |  充值 {topped}", f"  Granted {granted}  |  Topped-up {topped}")

        self._google_header._menuitem.setHidden_(not show_google)
        self._google_source._menuitem.setHidden_(not show_google)
        self._google_main._menuitem.setHidden_(not show_google)
        self._google_detail._menuitem.setHidden_(not show_google)
        for item in self._google_bucket_items:
            item._menuitem.setHidden_(not show_google)
        if show_google:
            if "error" in google:
                self._google_header.title = "Google ⚠️"
                self._google_source.title = _tr(lang, "  来源：oauth error", "  Source: oauth error")
                self._google_main.title = f"  {google['error'][:60]}"
                self._google_detail._menuitem.setHidden_(True)
                for item in self._google_bucket_items:
                    item._menuitem.setHidden_(True)
            elif google:
                daily = google.get("daily_left")
                daily_text = "?" if daily is None else f"{daily}%"
                primary_model = google.get("primary_model") or "?"
                bucket_count = google.get("bucket_count", 0)
                quota_groups = google.get("quota_groups") or []
                any_empty = any(
                    bucket.get("remaining_percent") == 0 and not bucket.get("disabled")
                    for bucket in (google.get("buckets") or [])
                )
                self._google_header.title = "Google ⚠️" if any_empty else "Google"
                source = google.get("source") or ""
                source_label = (
                    "antigravity unavailable"
                    if google.get("quota_state") == "unavailable"
                    else ("agy usage fallback" if "agy /usage" in source else "antigravity app live")
                )
                self._google_source.title = _tr(lang, f"  来源：{source_label}", f"  Source: {source_label}")
                if quota_groups:
                    group_count = google.get("group_count") or len(quota_groups)
                    self._google_main.title = _tr(
                        lang,
                        f"  Model Quota\t{daily_text}\t{primary_model}",
                        f"  Model Quota\t{daily_text}\t{primary_model}",
                    )
                    self._google_detail.title = _tr(
                        lang,
                        f"  {group_count} 个额度组  |  {bucket_count} 个窗口",
                        f"  {group_count} groups  |  {bucket_count} windows",
                    )
                else:
                    self._google_main.title = _tr(lang, f"  日额度\t{daily_text}\t{primary_model}", f"  Daily\t{daily_text}\t{primary_model}")
                    self._google_detail.title = _tr(lang, f"  fallback  |  {bucket_count} 项", f"  fallback  |  {bucket_count} items")
                buckets = google.get("buckets") or []
                for index, item in enumerate(self._google_bucket_items):
                    if index >= len(buckets):
                        item._menuitem.setHidden_(True)
                        continue
                    bucket = buckets[index]
                    model_id = " / ".join(
                        value for value in (
                            bucket.get("group_display_name"),
                            bucket.get("display_name") or bucket.get("model_id"),
                        )
                        if value
                    ) or "?"
                    pct = bucket.get("remaining_percent")
                    pct_text = "?" if pct is None else f"{pct}%"
                    if bucket.get("disabled"):
                        pct_text += _tr(lang, " 不适用", " disabled")
                    reset = bucket.get("reset_time")
                    reset_bucket_text = _fmt_reset_iso(reset, lang) if reset else "?"
                    item.title = _tr(
                        lang,
                        f"  {index + 1}. {model_id}\t{pct_text}\t↻ {reset_bucket_text}",
                        f"  {index + 1}. {model_id}\t{pct_text}\t↻ {reset_bucket_text}",
                    )
                    item._menuitem.setHidden_(False)

        self._gemini_header._menuitem.setHidden_(not show_gemini)
        self._gemini_source._menuitem.setHidden_(not show_gemini)
        self._gemini_main._menuitem.setHidden_(not show_gemini)
        self._gemini_detail._menuitem.setHidden_(not show_gemini)
        for item in self._gemini_items:
            item._menuitem.setHidden_(not show_gemini)
        if show_gemini:
            if "error" in gemini:
                self._gemini_header.title = "Gemini App ⚠️"
                self._gemini_source.title = _tr(lang, "  来源：browser cookie error", "  Source: browser cookie error")
                self._gemini_main.title = f"  {gemini['error'][:60]}"
                self._gemini_detail._menuitem.setHidden_(True)
                for item in self._gemini_items:
                    item._menuitem.setHidden_(True)
            elif gemini:
                left = gemini.get("left")
                used = gemini.get("used")
                left_text = "?" if left is None else f"{left}%"
                used_text = "?" if used is None else f"{used}%"
                unavailable = gemini.get("unavailable_reason")
                self._gemini_header.title = "Gemini App ⚠️" if unavailable else "Gemini App"
                self._gemini_source.title = _tr(lang, "  来源：gemini app live", "  Source: gemini app live")
                self._gemini_main.title = _tr(
                    lang,
                    f"  Usage\t已用 {used_text}\t剩余 {left_text}",
                    f"  Usage\tused {used_text}\tleft {left_text}",
                )
                self._gemini_detail.title = _tr(
                    lang,
                    f"  {gemini.get('bucket_count', 0)} 个额度项  |  {gemini.get('model_count', 0)} 个模型入口",
                    f"  {gemini.get('bucket_count', 0)} quota items  |  {gemini.get('model_count', 0)} model entries",
                )
                rows = []
                if unavailable:
                    rows.append({"text": _tr(lang, f"页面未返回额度：{unavailable}", f"Usage page did not return quota: {unavailable}")})
                for bucket in gemini.get("buckets") or []:
                    pct = bucket.get("remaining_percent")
                    used_pct = bucket.get("used_percent")
                    pct_text = "?" if pct is None else f"剩余 {pct}%"
                    if used_pct is not None:
                        pct_text = _tr(lang, f"已用 {used_pct}% / {pct_text}", f"used {used_pct}% / left {pct}%")
                    reset = bucket.get("reset_time")
                    reset_text = _fmt_reset_iso(reset, lang) if reset else (bucket.get("reset_text") or "?")
                    rows.append({"text": f"{bucket.get('display_name') or 'Gemini App quota'}\t{pct_text}\t↻ {reset_text}"})
                if not rows:
                    for model in (gemini.get("models") or [])[:8]:
                        name = model.get("display_name") or model.get("label") or model.get("model_id") or "?"
                        desc = model.get("description") or ""
                        rows.append({"text": f"{name}\t{desc}"})
                for index, item in enumerate(self._gemini_items):
                    if index >= len(rows):
                        item._menuitem.setHidden_(True)
                        continue
                    item.title = f"  {index + 1}. {rows[index]['text']}"
                    item._menuitem.setHidden_(False)

        # 刷新时间
        self._apply_compact_menu(
            show_claude,
            show_codex,
            show_deepseek,
            show_google,
            show_gemini,
            claude,
            codex,
            deepseek,
            google,
            gemini,
        )
        now = datetime.datetime.now().astimezone().strftime("%H:%M:%S")
        self._last_refresh.title = _tr(lang, f"上次刷新: {now}", f"Last refresh: {now}")
        self._render_widget()

    def _apply_compact_menu(self, show_claude, show_codex, show_deepseek, show_google, show_gemini, claude, codex, deepseek, google, gemini):
        # The floating widget is now the quota surface. Keep the menu as an
        # action panel only, so it does not repeat incomplete group summaries.
        self._last_refresh._menuitem.setHidden_(True)
        self._claude_header._menuitem.setHidden_(True)
        self._claude_source._menuitem.setHidden_(True)
        self._claude_5h._menuitem.setHidden_(True)
        self._claude_7d._menuitem.setHidden_(True)

        self._codex_header._menuitem.setHidden_(True)
        self._codex_source._menuitem.setHidden_(True)
        self._codex_5h._menuitem.setHidden_(True)
        self._codex_7d._menuitem.setHidden_(True)
        for item in self._codex_bucket_items:
            item._menuitem.setHidden_(True)

        self._deepseek_header._menuitem.setHidden_(True)
        self._deepseek_source._menuitem.setHidden_(True)
        self._deepseek_main._menuitem.setHidden_(True)
        self._deepseek_detail._menuitem.setHidden_(True)

        self._google_header._menuitem.setHidden_(True)
        self._google_source._menuitem.setHidden_(True)
        self._google_main._menuitem.setHidden_(True)
        self._google_detail._menuitem.setHidden_(True)
        for item in self._google_bucket_items:
            item._menuitem.setHidden_(True)

        self._gemini_header._menuitem.setHidden_(True)
        self._gemini_source._menuitem.setHidden_(True)
        self._gemini_main._menuitem.setHidden_(True)
        self._gemini_detail._menuitem.setHidden_(True)
        for item in self._gemini_items:
            item._menuitem.setHidden_(True)

    def _worst_menu_entry(self, entries):
        entries = entries or []
        return min(entries, key=lambda item: item.get("pct", 100)) if entries else None

    def _compact_menu_summary(self, entry, count=None):
        lang = self._state["lang"]
        if not entry:
            return _tr(lang, "  等待数据", "  Waiting")
        count_text = ""
        if count:
            count_text = _tr(lang, f"  ·  {count} 项", f"  ·  {count} items")
        name = _short_widget_name(entry.get("name"), 34)
        return _tr(lang, f"  最低 {entry.get('pct', '?')}%  ·  {name}{count_text}", f"  lowest {entry.get('pct', '?')}%  ·  {name}{count_text}")

    # ── 桌面浮窗 ────────────────────────────────────────────────────────────

    def _toggle_widget(self, _):
        self._ensure_widget()
        if self._widget_panel.isVisible():
            self._widget_panel.orderOut_(None)
            self._state["widget"] = False
        else:
            self._render_widget()
            AppKit.NSApp.activateIgnoringOtherApps_(True)
            self._widget_panel.makeKeyAndOrderFront_(None)
            self._state["widget"] = True
        _save_state(self._state)
        self._update_widget_item()

    def _show_widget_if_enabled(self):
        if not self._state.get("widget", True):
            self._update_widget_item()
            return
        self._ensure_widget()
        self._render_widget()
        self._widget_panel.makeKeyAndOrderFront_(None)
        self._update_widget_item()

    def _ensure_widget(self):
        if self._widget_panel is not None:
            return

        width, height = self._WIDGET_DEFAULT_WIDTH, self._WIDGET_MIN_HEIGHT
        screen = AppKit.NSScreen.mainScreen()
        visible = screen.visibleFrame() if screen is not None else AppKit.NSMakeRect(80, 80, width, height)
        origin_x = visible.origin.x + max(24, visible.size.width - width - 28)
        origin_y = visible.origin.y + max(24, visible.size.height - height - 36)
        frame = AppKit.NSMakeRect(origin_x, origin_y, width, height)
        style = _window_style_mask("Titled", "Closable", "Resizable", "Miniaturizable")
        panel = AppKit.NSPanel.alloc().initWithContentRect_styleMask_backing_defer_(
            frame,
            style,
            AppKit.NSBackingStoreBuffered,
            False,
        )
        panel.setTitle_(f"AI Limit v{__version__}")
        # Remember where the user put the window across launches.
        if hasattr(panel, "setFrameAutosaveName_"):
            panel.setFrameAutosaveName_("AiLimitWidget")
        panel.setReleasedWhenClosed_(False)
        panel.setHidesOnDeactivate_(False)
        panel.setLevel_(getattr(AppKit, "NSFloatingWindowLevel", 3))
        panel.setMinSize_(AppKit.NSMakeSize(self._WIDGET_MIN_WIDTH, self._WIDGET_MIN_HEIGHT))
        panel.setBackgroundColor_(_appkit_color("#171717", 0.96))
        panel.setOpaque_(False)

        scroll = AppKit.NSScrollView.alloc().initWithFrame_(AppKit.NSMakeRect(0, 0, width, height))
        scroll.setAutoresizingMask_(getattr(AppKit, "NSViewWidthSizable", 2) | getattr(AppKit, "NSViewHeightSizable", 16))
        scroll.setHasVerticalScroller_(False)
        # The dashboard is laid out to the clip width, so a horizontal scroller
        # would only ever appear because of a layout bug. Keep it off.
        scroll.setHasHorizontalScroller_(False)
        scroll.setBorderType_(getattr(AppKit, "NSNoBorder", 0))
        scroll.setDrawsBackground_(False)

        content = AppKit.NSView.alloc().initWithFrame_(AppKit.NSMakeRect(0, 0, width, height))
        content.setWantsLayer_(True)
        content.layer().setBackgroundColor_(_appkit_color("#171717", 0.96).CGColor())

        scroll.setDocumentView_(content)
        panel.setContentView_(scroll)
        self._widget_panel = panel
        self._widget_content = content
        self._render_widget()
        self._update_widget_item()

    def _widget_is_visible(self):
        return bool(self._widget_panel is not None and self._widget_panel.isVisible())

    def _update_widget_item(self):
        if not hasattr(self, "_widget_item"):
            return
        lang = self._state["lang"]
        self._widget_item.title = _tr(
            lang,
            "隐藏独立额度浮窗" if self._widget_is_visible() else "打开独立额度浮窗",
            "Hide quota widget" if self._widget_is_visible() else "Open quota widget",
        )

    def _render_widget(self):
        self._sync_codex_from_web_cache()
        if self._widget_content is not None:
            self._render_widget_dashboard()
        self._update_widget_item()

    def _sync_codex_from_web_cache(self):
        try:
            _claude, cached = _load_cache()
            codex = cached.get("codex") if isinstance(cached, dict) else cached
            if isinstance(codex, dict) and codex.get("source") == "web":
                self._codex = codex
        except Exception:
            pass

    def _clear_widget_content(self):
        for view in list(self._widget_content.subviews()):
            view.removeFromSuperview()

    def _widget_add_box(self, x, y, w, h, color, radius=10, border=None):
        view = AppKit.NSView.alloc().initWithFrame_(AppKit.NSMakeRect(x, y, w, h))
        view.setWantsLayer_(True)
        layer = view.layer()
        layer.setBackgroundColor_(_appkit_color(color).CGColor())
        layer.setCornerRadius_(radius)
        if border:
            layer.setBorderColor_(_appkit_color(border).CGColor())
            layer.setBorderWidth_(1)
        self._widget_content.addSubview_(view)
        return view

    def _widget_add_label(self, text, x, y, w, h, size=12, weight="regular", color="#f4f4f5", align="left", wrap=False):
        label = AppKit.NSTextField.labelWithString_(str(text))
        label.setFrame_(AppKit.NSMakeRect(x, y, w, h))
        label.setTextColor_(_appkit_color(color))
        font_weight = AppKit.NSFontWeightRegular
        if weight == "bold":
            font_weight = AppKit.NSFontWeightBold
        elif weight == "medium":
            font_weight = AppKit.NSFontWeightMedium
        label.setFont_(AppKit.NSFont.systemFontOfSize_weight_(size, font_weight))
        if wrap:
            self._widget_configure_wrapping(label)
        else:
            label.setLineBreakMode_(getattr(AppKit, "NSLineBreakByTruncatingTail", 4))
        if align == "right":
            label.setAlignment_(getattr(AppKit, "NSTextAlignmentRight", 2))
        elif align == "center":
            label.setAlignment_(getattr(AppKit, "NSTextAlignmentCenter", 1))
        self._widget_content.addSubview_(label)
        return label

    @staticmethod
    def _widget_configure_wrapping(label):
        line_break = getattr(AppKit, "NSLineBreakByWordWrapping", 0)
        label.setUsesSingleLineMode_(False)
        label.setLineBreakMode_(line_break)
        if hasattr(label, "setMaximumNumberOfLines_"):
            label.setMaximumNumberOfLines_(0)
        cell = label.cell() if hasattr(label, "cell") else None
        if cell is not None:
            cell.setWraps_(True)
            cell.setScrollable_(False)
            cell.setLineBreakMode_(line_break)

    def _widget_add_symbol(self, name, x, y, size=18, color="#ffffff"):
        image = AppKit.NSImage.imageWithSystemSymbolName_accessibilityDescription_(name, None)
        if image is None:
            return None
        image.setTemplate_(True)
        cfg = AppKit.NSImageSymbolConfiguration.configurationWithPointSize_weight_(size, AppKit.NSFontWeightSemibold)
        image = image.imageWithSymbolConfiguration_(cfg) or image
        image_view = AppKit.NSImageView.alloc().initWithFrame_(AppKit.NSMakeRect(x, y, size + 4, size + 4))
        image_view.setImage_(image)
        if hasattr(image_view, "setContentTintColor_"):
            image_view.setContentTintColor_(_appkit_color(color))
        self._widget_content.addSubview_(image_view)
        return image_view

    def _widget_add_progress(self, x, y, w, h, pct):
        pct = _widget_pct_value(pct)
        color = _widget_risk_color(pct)
        self._widget_add_box(x, y, w, h, "#2b2b2f", radius=h / 2)
        self._widget_add_box(x, y, max(h, w * pct / 100), h, color, radius=h / 2)

    def _widget_add_ring(self, x, y, size, pct):
        pct = _widget_pct_value(pct)
        view = AppKit.NSView.alloc().initWithFrame_(AppKit.NSMakeRect(x, y, size, size))
        view.setWantsLayer_(True)
        layer = view.layer()

        center = AppKit.NSMakePoint(size / 2, size / 2)
        radius = max(2, size / 2 - 3)
        track_path = AppKit.NSBezierPath.bezierPathWithOvalInRect_(AppKit.NSMakeRect(3, 3, size - 6, size - 6))
        arc_path = AppKit.NSBezierPath.bezierPath()
        arc_path.appendBezierPathWithArcWithCenter_radius_startAngle_endAngle_clockwise_(
            center, radius, 90, 90 - 360 * pct / 100, True
        )

        track = AppKit.CAShapeLayer.layer()
        track.setPath_(track_path.CGPath())
        track.setFillColor_(None)
        track.setStrokeColor_(_appkit_color("#3a3a40").CGColor())
        track.setLineWidth_(3)

        arc = AppKit.CAShapeLayer.layer()
        arc.setPath_(arc_path.CGPath())
        arc.setFillColor_(None)
        arc.setStrokeColor_(_appkit_color(_widget_risk_color(pct)).CGColor())
        arc.setLineWidth_(3)
        if hasattr(arc, "setLineCap_"):
            arc.setLineCap_("round")

        layer.addSublayer_(track)
        layer.addSublayer_(arc)
        self._widget_content.addSubview_(view)
        return view

    # The dashboard is drawn into a document view whose natural height is
    # computed before drawing. These advances are the single source of truth
    # for both passes, so the last quota row cannot be clipped by an estimate
    # that is shorter than the content.
    _WIDGET_DEFAULT_WIDTH = 640
    _WIDGET_MIN_WIDTH = 420
    # The empty dashboard itself exceeds this floor (header + margins + chrome).
    # A taller minimum leaves a short, non-flipped document bottom-aligned.
    _WIDGET_MIN_HEIGHT = 120
    _WIDGET_MAX_HEIGHT = 760
    _WIDGET_TOP_MARGIN = 18
    _WIDGET_BOTTOM_MARGIN = 18
    _WIDGET_HEADER_ADVANCE = 46
    _WIDGET_CARD_BLOCK_EXTRA = 6
    _WIDGET_CARD_HEIGHT = 62
    _WIDGET_CARD_GAP = 10
    _WIDGET_ALERT_HEADING_ADVANCE = 30
    _WIDGET_ALERT_ROW_ADVANCE = 34
    _WIDGET_ALERT_BLOCK_EXTRA = 10
    _WIDGET_MAX_ALERTS = 5
    _WIDGET_DETAIL_HEADING_ADVANCE = 0
    _WIDGET_SECTION_ADVANCE = 22
    _WIDGET_QUOTA_ROW_ADVANCE = 26
    _WIDGET_BLOCK_GAP = 14
    _WIDGET_WIDE_VALUE_WIDTH = 110

    _WIDGET_ROUTING_STRIP_ADVANCE = 28

    def _active_gj_routing(self):
        routing = getattr(self, "_gj_routing", None)
        return routing if _gj_routing_is_fresh(routing) else None

    def _widget_header_height(self, content_w, credit_summary, routing_strip=None):
        if content_w < 470:
            base = 66 if credit_summary else 48
        else:
            base = 58 if credit_summary else self._WIDGET_HEADER_ADVANCE
        return base + (self._WIDGET_ROUTING_STRIP_ADVANCE if routing_strip else 0)

    @staticmethod
    def _widget_metadata_text_height(value, detail_width):
        text = str(value or "?")
        width = max(1, int(detail_width))
        try:
            label = AppKit.NSTextField.labelWithString_(text)
            label.setFont_(AppKit.NSFont.systemFontOfSize_weight_(10, AppKit.NSFontWeightMedium))
            AiLimitApp._widget_configure_wrapping(label)
            cell = label.cell()
            size = cell.cellSizeForBounds_(AppKit.NSMakeRect(0, 0, width, 10000))
            measured = float(size.height)
            if math.isfinite(measured) and measured >= 10:
                # Keep a small guard for fractional native line metrics. The
                # same resulting height sizes the label during the draw pass.
                return max(14, int(math.ceil(measured)) + 2)
        except Exception:
            pass

        # Headless tests have no AppKit text metrics. Treat every code point as
        # up to two em wide so the portable estimate safely over-reserves for
        # wide glyphs and unbroken UUID-like tokens.
        chars_per_line = max(1, int(max(1, width - 4) / 20))
        lines = text.split("\n")
        return max(14, sum(max(1, (len(line) + chars_per_line - 1) // chars_per_line) for line in lines) * 14)

    def _widget_detail_row_height(self, row, detail_width=None):
        if row.get("kind") == "freshness":
            width = detail_width or self._WIDGET_DEFAULT_WIDTH
            text = f"{row['name']} · {row['value']}"
            return 4 + self._widget_metadata_text_height(text, width - 8)
        if row.get("kind") == "metadata":
            width = detail_width or self._WIDGET_DEFAULT_WIDTH
            value_height = self._widget_metadata_text_height(row.get("value"), width - 8)
            return 16 + value_height
        return self._WIDGET_QUOTA_ROW_ADVANCE

    def _widget_detail_row_advance(self, row, detail_width=None):
        if row.get("type") == "provider":
            return 28
        if row.get("type") in {"section", "subsection"}:
            return self._WIDGET_SECTION_ADVANCE
        return self._widget_detail_row_height(row, detail_width)

    @staticmethod
    def _widget_detail_blocks(details):
        blocks = []
        current = None
        for row in details:
            if row.get("type") == "section":
                current = [row]
                blocks.append(current)
            elif current is None:
                current = []
                blocks.append(current)
                current.append(row)
            else:
                current.append(row)
        # A provider is one indivisible layout block, even if its sections
        # arrived far apart in the source rows. Preserve source rows unchanged.
        result, families = [], {}
        for block in blocks:
            family = block[0].get("family") if block else None
            if not family:
                result.append(block)
                continue
            if family not in families:
                header = block[0]
                grouped = [{
                    "type": "provider",
                    "name": header["family_label"],
                    "family": family,
                    "color": header["color"],
                    **({"badge": header["family_badge"], "badge_color": header["family_badge_color"]}
                       if header.get("family_badge") else {}),
                }]
                families[family] = {"block": grouped, "parts": []}
                result.append(grouped)
            elif block[0].get("family_badge") and not families[family]["block"][0].get("badge"):
                families[family]["block"][0]["badge"] = block[0]["family_badge"]
                families[family]["block"][0]["badge_color"] = block[0]["family_badge_color"]
            families[family]["parts"].append(block)
        for family in families.values():
            for part in sorted(family["parts"], key=lambda rows: rows[0].get("subsection_order", 0)):
                header = {**part[0], "type": "subsection", "name": part[0]["subsection_label"]}
                family["block"].extend([header, *part[1:]])
        return result

    def _widget_detail_block_height(self, block, detail_width=None):
        framed = bool(block and block[0].get("type") == "provider")
        inner_width = max(1, detail_width - 20) if framed and detail_width is not None else detail_width
        return (16 if framed else 0) + sum(self._widget_detail_row_advance(row, inner_width) for row in block)

    def _widget_detail_columns(self, details, columns, detail_width=None):
        blocks = self._widget_detail_blocks(details)
        columns = max(1, min(columns, len(blocks) or 1))
        grouped = [[] for _ in range(columns)]
        heights = [0] * columns

        def _place(col_idx, blk):
            if grouped[col_idx]:
                heights[col_idx] += self._WIDGET_BLOCK_GAP
            grouped[col_idx].append(blk)
            heights[col_idx] += self._widget_detail_block_height(blk, detail_width)

        def _family_of(blk):
            return blk[0].get("family") if blk and blk[0].get("type") == "provider" else None

        google_blocks = [b for b in blocks if _family_of(b) == "google"]
        if google_blocks:
            claude_blocks = [b for b in blocks if _family_of(b) == "claude"]
            openai_blocks = [b for b in blocks if _family_of(b) == "openai"]
            pinned = set(id(b) for b in (*google_blocks, *claude_blocks, *openai_blocks))
            rest = [b for b in blocks if id(b) not in pinned]
            for blk in google_blocks:
                _place(0, blk)
            right_col = 1 if columns >= 2 else 0
            for blk in (*claude_blocks, *openai_blocks):
                _place(right_col, blk)
            for blk in rest:
                index = min(range(columns), key=heights.__getitem__)
                _place(index, blk)
            return grouped, heights

        for block in blocks:
            index = min(range(columns), key=heights.__getitem__)
            _place(index, block)
        return grouped, heights

    def _widget_grid_height(self, items, columns, item_height):
        if not items:
            return 0
        rows = (len(items) + columns - 1) // columns
        return rows * item_height + (rows - 1) * self._WIDGET_BLOCK_GAP

    def _widget_layout_height(
        self,
        card_rows,
        card_h,
        alerts,
        details,
        *,
        alert_columns=1,
        detail_columns=1,
        detail_width=None,
        header_height=None,
    ):
        height = self._WIDGET_TOP_MARGIN + (
            self._WIDGET_HEADER_ADVANCE if header_height is None else header_height
        )
        if card_rows:
            height += card_rows * (card_h + self._WIDGET_CARD_GAP) + self._WIDGET_CARD_BLOCK_EXTRA
        if alerts:
            alert_rows = (min(len(alerts), self._WIDGET_MAX_ALERTS) + alert_columns - 1) // alert_columns
            height += (
                self._WIDGET_ALERT_HEADING_ADVANCE
                + alert_rows * self._WIDGET_ALERT_ROW_ADVANCE
                + max(0, alert_rows - 1) * self._WIDGET_BLOCK_GAP
                + self._WIDGET_ALERT_BLOCK_EXTRA
            )
        height += self._WIDGET_DETAIL_HEADING_ADVANCE
        _, column_heights = self._widget_detail_columns(details, detail_columns, detail_width)
        height += max(column_heights, default=0)
        return height + self._WIDGET_BOTTOM_MARGIN

    def _widget_resize_panel(self, desired_height):
        panel = self._widget_panel
        if panel is None or not hasattr(panel, "frame"):
            return
        frame = panel.frame()
        current_width = int(frame.size.width)
        current_height = int(frame.size.height)
        # desired_height is the dashboard's content height, but frame() is the
        # whole window including the title bar. Sizing the frame to the
        # content left the clip view one title bar short, and because the
        # document view grows upward that clipped the header off the top.
        chrome = self._widget_frame_chrome_height(panel)
        height = max(self._WIDGET_MIN_HEIGHT, min(self._widget_height_limit(), int(desired_height) + chrome))
        if current_height == height:
            return

        right = frame.origin.x + frame.size.width
        top = frame.origin.y + frame.size.height
        origin_x = right - current_width
        origin_y = top - height
        # Clamp to the screen the window is on. mainScreen() is the screen
        # with keyboard focus, so clamping to it dragged the window back to
        # the external display on every refresh.
        screen = self._widget_screen(panel)
        visible = screen.visibleFrame() if screen is not None else None
        if visible is not None:
            inset = 16
            left = visible.origin.x + inset
            right_edge = visible.origin.x + visible.size.width - inset
            bottom = visible.origin.y + inset
            top_edge = visible.origin.y + visible.size.height - inset
            origin_x = min(max(origin_x, left), max(left, right_edge - current_width))
            origin_y = min(max(origin_y, bottom), max(bottom, top_edge - height))

        new_frame = AppKit.NSMakeRect(origin_x, origin_y, current_width, height)
        if hasattr(panel, "setFrame_display_animate_"):
            # Layout reads the clip bounds immediately after this call.
            panel.setFrame_display_animate_(new_frame, True, False)
        else:
            panel.setFrame_display_(new_frame, True)

    @staticmethod
    def _widget_frame_chrome_height(panel):
        if not hasattr(panel, "frameRectForContentRect_"):
            return 0
        try:
            probe = panel.frameRectForContentRect_(AppKit.NSMakeRect(0, 0, 100, 100))
            return max(0, int(round(probe.size.height - 100)))
        except Exception:
            return 0

    def _widget_keep_top_visible(self, previous_height, natural_height):
        """Pin the scroll position to the top edge across re-layouts.

        AppKit document views are not flipped, so a document taller than its
        clip view opens scrolled to the bottom. Keep the distance from the top
        that the user had (zero on first show) instead.
        """
        scroll = self._widget_panel.contentView() if self._widget_panel is not None else None
        if scroll is None or not hasattr(scroll, "contentView"):
            return
        clip = scroll.contentView()
        if not hasattr(clip, "scrollToPoint_"):
            return
        clip_bounds = clip.bounds()
        clip_h = clip_bounds.size.height
        from_top = 0
        if previous_height:
            from_top = max(0, previous_height - (clip_bounds.origin.y + clip_h))
        origin_y = max(0, natural_height - clip_h - from_top)
        clip.scrollToPoint_(AppKit.NSMakePoint(0, origin_y))
        if hasattr(scroll, "reflectScrolledClipView_"):
            scroll.reflectScrolledClipView_(clip)

    @staticmethod
    def _widget_screen(panel):
        screen = None
        if panel is not None and hasattr(panel, "screen"):
            try:
                screen = panel.screen()
            except Exception:
                screen = None
        return screen if screen is not None else AppKit.NSScreen.mainScreen()

    def _widget_height_limit(self):
        screen = self._widget_screen(getattr(self, "_widget_panel", None))
        visible = screen.visibleFrame() if screen is not None else None
        if visible is not None:
            return max(self._WIDGET_MIN_HEIGHT, int(visible.size.height) - 32)
        return self._WIDGET_MAX_HEIGHT

    def _render_widget_dashboard(self):
        lang = self._state["lang"]
        alerts = self._widget_alert_rows()
        details = self._widget_detail_rows()
        bounds = (
            self._widget_panel.contentView().bounds()
            if self._widget_panel is not None
            else AppKit.NSMakeRect(0, 0, 480, 560)
        )
        content_w = max(1, int(bounds.size.width))
        margin = 18
        credit_summary = None
        columns = 2 if content_w >= 470 else 1
        detail_gap = self._WIDGET_BLOCK_GAP
        detail_w = max(1, int((content_w - margin * 2 - detail_gap * (columns - 1)) / columns))
        card_h = self._WIDGET_CARD_HEIGHT
        card_rows = 0
        routing_strip = _gj_routing_summary_strip(self._active_gj_routing(), lang)
        header_height = self._widget_header_height(content_w, credit_summary, routing_strip)
        natural_height = self._widget_layout_height(
            card_rows,
            card_h,
            alerts,
            details,
            alert_columns=columns,
            detail_columns=columns,
            detail_width=detail_w,
            header_height=header_height,
        )
        self._widget_resize_panel(natural_height)
        scroll = self._widget_panel.contentView() if self._widget_panel is not None else None
        if scroll is not None and hasattr(scroll, "setHasVerticalScroller_"):
            visible_h = scroll.bounds().size.height if hasattr(scroll, "bounds") else self._widget_height_limit()
            scroll.setHasVerticalScroller_(natural_height > visible_h)
        previous_height = None
        if hasattr(self._widget_content, "frame"):
            try:
                previous_height = float(self._widget_content.frame().size.height)
            except Exception:
                previous_height = None
        self._widget_content.setFrame_(AppKit.NSMakeRect(0, 0, content_w, natural_height))
        self._widget_keep_top_visible(previous_height, natural_height)
        viewport = self._widget_panel.contentView().bounds() if self._widget_panel is not None else bounds
        self._widget_last_layout_size = (int(viewport.size.width), int(viewport.size.height))
        self._clear_widget_content()

        def y(top, h):
            return natural_height - top - h

        top = self._WIDGET_TOP_MARGIN
        inner_w = max(1, content_w - margin * 2)
        version_badge = _app_version_badge()
        if content_w < 470:
            self._widget_add_label("AI Limit", margin, y(top, 24), 130, 24, size=21, weight="bold")
            self._widget_add_label(
                version_badge,
                margin + 136,
                y(top + 5, 16),
                max(80, inner_w - 136),
                16,
                size=11,
                weight="medium",
                color="#8e8e93",
                align="right",
            )
            if credit_summary:
                self._widget_add_label(
                    credit_summary,
                    margin,
                    y(top + 46, 18),
                    inner_w,
                    18,
                    size=11,
                    weight="medium",
                    color="#c4c4ca",
                )
        else:
            self._widget_add_label("AI Limit", margin, y(top, 26), 170, 26, size=22, weight="bold")
            right_x = max(margin + 180, content_w - margin - 220)
            right_w = max(120, content_w - margin - right_x)
            self._widget_add_label(
                version_badge,
                right_x,
                y(top + 6, 16),
                right_w,
                16,
                size=11,
                weight="medium",
                color="#8e8e93",
                align="right",
            )
            if credit_summary:
                self._widget_add_label(
                    credit_summary,
                    right_x,
                    y(top + 22, 18),
                    right_w,
                    18,
                    size=11,
                    weight="medium",
                    color="#c4c4ca",
                    align="right",
                )
        if routing_strip:
            strip_top = top + header_height - self._WIDGET_ROUTING_STRIP_ADVANCE
            strip_y = y(strip_top, 22)
            self._widget_add_box(margin, strip_y, inner_w, 22, "#1c2430", radius=7, border="#2e3b4e")
            self._widget_add_label(
                routing_strip,
                margin + 9,
                strip_y + 3,
                max(60, inner_w - 18),
                16,
                size=10,
                weight="medium",
                color="#cbd5e1",
            )
        top += header_height

        top += self._WIDGET_DETAIL_HEADING_ADVANCE
        detail_groups, detail_heights = self._widget_detail_columns(details, columns, detail_w)
        for col, blocks in enumerate(detail_groups):
            bx = margin + col * (detail_w + detail_gap)
            block_top = top
            for block in blocks:
                framed = bool(block and block[0].get("type") == "provider")
                inset = 10 if framed else 0
                row_x = bx + inset
                row_width = detail_w - inset * 2
                if framed:
                    block_h = self._widget_detail_block_height(block, detail_w)
                    border = {"claude": "#44384f", "google": "#2f4538"}.get(block[0]["family"], "#344352")
                    self._widget_add_box(bx, y(block_top, block_h), detail_w, block_h,
                                         "#242426", radius=10, border=border)
                    block_top += 8
                value_w = 58
                ring_size = 16
                name_x = row_x + 4
                value_x = row_x + row_width - value_w
                ring_x = max(name_x + 24, value_x - ring_size - 10)
                name_w = max(40, ring_x - name_x - 12)
                for item in block:
                    if item.get("type") == "provider":
                        cy = y(block_top, 24)
                        if item.get("badge"):
                            title_w = min(92, max(60, int(row_width * 0.34)))
                            badge_x = name_x + title_w + 4
                            badge_w = max(60, row_x + row_width - badge_x - 2)
                            self._widget_add_label(item["name"], name_x, cy + 3, title_w, 20,
                                                   size=14, weight="bold", color=item["color"])
                            self._widget_add_label(item["badge"], badge_x, cy + 5, badge_w, 16,
                                                   size=10, weight="medium", color=item.get("badge_color") or "#a1a1aa", align="right")
                        else:
                            self._widget_add_label(item["name"], name_x, cy + 3, row_width - 8, 20,
                                                   size=14, weight="bold", color=item["color"])
                    elif item.get("type") == "subsection":
                        cy = y(block_top, 20)
                        if item.get("subsection_order", 0) > 0:
                            self._widget_add_box(name_x, cy + 20, row_width - 8, 1, "#3a3a40", radius=0)
                        label = f"{item['name']} · {item['note']}" if item.get("note") else item["name"]
                        if item.get("badge"):
                            sub_w = min(116, max(68, int(row_width * 0.42)))
                            badge_x = name_x + sub_w + 4
                            badge_w = max(60, row_x + row_width - badge_x - 2)
                            self._widget_add_label(label, name_x, cy + 2, sub_w, 16,
                                                   size=10, weight="medium", color="#a1a1aa")
                            self._widget_add_label(item["badge"], badge_x, cy + 2, badge_w, 16,
                                                   size=10, weight="medium", color=item.get("badge_color") or "#a1a1aa", align="right")
                        else:
                            self._widget_add_label(label, name_x, cy + 2, row_width - 8, 16,
                                                   size=10, weight="medium", color="#a1a1aa")
                    elif item.get("type") == "section":
                        cy = y(block_top, 20)
                        label = f"{item['name']} · {item['note']}" if item.get("note") else item["name"]
                        if item.get("badge"):
                            sec_w = min(124, max(72, int(row_width * 0.44)))
                            badge_x = name_x + sec_w + 4
                            badge_w = max(60, row_x + row_width - badge_x - 2)
                            self._widget_add_label(label, name_x, cy + 2, sec_w, 16, size=12, weight="bold", color=item["color"])
                            self._widget_add_label(item["badge"], badge_x, cy + 2, badge_w, 16,
                                                   size=10, weight="medium", color=item.get("badge_color") or "#a1a1aa", align="right")
                        else:
                            label_w = max(150, row_x + row_width - name_x - 8) if str(item.get("name", "")).startswith("API credits") else 150
                            self._widget_add_label(label, name_x, cy + 2, label_w, 16, size=12, weight="bold", color=item["color"])
                            self._widget_add_box(ring_x, cy + 8, max(30, row_x + row_width - ring_x), 1, "#323238", radius=0)
                    elif item.get("kind") == "freshness":
                        row_h = self._widget_detail_row_height(item, row_width)
                        cy = y(block_top, row_h)
                        self._widget_add_label(
                            f"{item['name']} · {item['value']}", name_x, cy + 2, max(1, row_width - 8), row_h - 4,
                            size=10, weight="medium", color=item["color"], wrap=True,
                        )
                    elif item.get("kind") == "metadata":
                        row_h = self._widget_detail_row_height(item, row_width)
                        cy = y(block_top, row_h)
                        metadata_w = max(1, row_x + row_width - name_x - 4)
                        self._widget_add_label(
                            item["name"], name_x, cy + row_h - 13, metadata_w, 12,
                            size=9, color="#a1a1aa",
                        )
                        self._widget_add_label(
                            item["value"], name_x, cy + 1, metadata_w, max(14, row_h - 16),
                            size=10, weight="medium", color=item["color"], wrap=True,
                        )
                    else:
                        row_h = self._widget_detail_row_height(item, row_width)
                        cy = y(block_top, row_h)
                        name = item["name"]
                        if item.get("reset"):
                            name = f"{name}  ↻ {item['reset']}"
                        # Balance and credit rows draw no ring, so their value
                        # can use the ring's space; 58px only fits "100%" and
                        # cut "$200.00 / $200" or "45,244.69" to an ellipsis.
                        is_percent = item.get("kind") == "percent"
                        row_value_w = value_w if is_percent else self._WIDGET_WIDE_VALUE_WIDTH
                        row_value_x = row_x + row_width - row_value_w
                        row_name_w = name_w if is_percent else max(40, row_value_x - name_x - 8)
                        self._widget_add_label(name, name_x, cy + 5, row_name_w, 16, size=10, color="#d4d4d8")
                        if is_percent:
                            self._widget_add_ring(ring_x, cy + 5, ring_size, item["pct"])
                        self._widget_add_label(item["value"], row_value_x, cy + 4, row_value_w, 18, size=11, weight="bold", color=item["color"], align="right")
                    block_top += self._widget_detail_row_advance(item, row_width)
                if framed:
                    block_top += 8
                block_top += detail_gap
        top += max(detail_heights, default=0)

        if alerts:
            alert_columns = columns
            self._widget_add_label(_tr(lang, "需要注意", "Needs attention"), margin, y(top, 22), 180, 22, size=15, weight="bold")
            top += self._WIDGET_ALERT_HEADING_ADVANCE
            alert_items = alerts[: self._WIDGET_MAX_ALERTS]
            alert_gap = self._WIDGET_BLOCK_GAP
            alert_w = int((content_w - margin * 2 - alert_gap * (alert_columns - 1)) / alert_columns)
            alert_rows = (len(alert_items) + alert_columns - 1) // alert_columns
            for index, alert in enumerate(alert_items):
                col = index % alert_columns
                row = index // alert_columns
                ax = margin + col * (alert_w + alert_gap)
                cy = y(top + row * (self._WIDGET_ALERT_ROW_ADVANCE + alert_gap), 28)
                self._widget_add_box(ax, cy, alert_w, 28, alert["bg"], radius=8, border=alert["border"])
                self._widget_add_symbol(alert["symbol"], ax + 10, cy + 5, size=14, color=alert["fg"])
                self._widget_add_label(alert["text"], ax + 34, cy + 5, max(80, alert_w - 120), 18, size=11, weight="medium", color=alert["fg"])
                self._widget_add_label(alert["value"], ax + alert_w - 86, cy + 5, 72, 18, size=12, weight="bold", color=alert["fg"], align="right")

    def _draw_widget_card(self, card, x, y, w, h):
        self._widget_add_box(x, y, w, h, card["bg"], radius=12, border=card["border"])
        # Reserve a full two-row column for the service name. Single-metric
        # cards use the same column but center their detail vertically.
        title_w = min(82, max(66, int(w * 0.23)))
        detail_x = x + 14 + title_w
        value_w = 64
        value_x = x + w - 14 - value_w
        detail_w = max(70, value_x - detail_x - 8)
        note = card.get("note")
        if note:
            # Stale readings keep their numbers; the title column says so.
            self._widget_add_label(card["title"], x + 14, y + h / 2 - 1, title_w, 17, size=12, weight="bold")
            self._widget_add_label(note, x + 14, y + h / 2 - 16, title_w, 14, size=9, color=_STALE_VALUE_COLOR)
        else:
            self._widget_add_label(card["title"], x + 14, y + (h - 17) / 2, title_w, 17, size=12, weight="bold")

        metrics = card.get("metrics") or []
        if metrics:
            for index, metric in enumerate(metrics[:2]):
                row_y = y + (h - 17) / 2 if len(metrics) == 1 else y + h - 31 - index * 19
                self._widget_add_label(
                    metric["label"],
                    detail_x,
                    row_y,
                    min(28, detail_w),
                    17,
                    size=11,
                    color="#a1a1aa",
                )
                reset = metric.get("reset")
                reset_text = ""
                if reset is not None:
                    formatted = _fmt_widget_reset_epoch_or_iso(reset, self._state["lang"])
                    if not formatted or formatted == "?":
                        formatted = str(reset)
                    reset_text = f"↻ {formatted}"
                elif len(metrics) == 1 and card.get("reset_text"):
                    reset_text = card["reset_text"]
                self._widget_add_label(
                    reset_text,
                    detail_x + min(28, detail_w),
                    row_y,
                    max(32, detail_w - min(28, detail_w)),
                    17,
                    size=11,
                    color="#c4c4ca",
                )
                self._widget_add_label(
                    metric["value"],
                    value_x,
                    row_y,
                    value_w,
                    17,
                    size=13,
                    weight="bold",
                    color=metric["color"],
                    align="right",
                )
        else:
            detail = card.get("subtitle") or card.get("value") or ""
            if card.get("value") and card.get("subtitle"):
                self._widget_add_label(card["subtitle"], detail_x, y + (h - 17) / 2, detail_w, 17, size=11, color="#a1a1aa")
                self._widget_add_label(
                    card["value"],
                    value_x,
                    y + (h - 17) / 2,
                    value_w,
                    17,
                    size=13,
                    weight="bold",
                    color=card.get("value_color") or "#d4d4d8",
                    align="right",
                )
            else:
                self._widget_add_label(
                    detail,
                    detail_x,
                    y + (h - 17) / 2,
                    detail_w,
                    17,
                    size=11,
                    weight="bold" if card.get("value") else "regular",
                    color=card.get("value_color") or "#d4d4d8",
                )

    def _widget_summary_cards(self):
        services = self._state.get("services") or list(_SERVICES)
        cards = []
        specs = [
            ("claude", "Claude", "sparkles", "#7c3aed", self._claude or {}),
            ("codex", "CodeX", "terminal.fill", "#2563eb", self._codex or {}),
            ("google", "Antigravity", "globe", "#dc2626", self._google or {}),
            ("gemini", "Gemini", "sparkles", "#9333ea", self._gemini or {}),
            ("copilot", "Copilot", "chevron.left.forwardslash.chevron.right", "#0f766e", self._copilot or {}),
            ("grok", "Grok", "bolt.fill", "#52525b", self._grok or {}),
            ("deepseek", "DeepSeek", "dollarsign.circle.fill", "#0891b2", self._deepseek or {}),
            ("venice", "Venice", "dollarsign.circle.fill", "#c2410c", self._venice or {}),
            ("cloudflare", "Cloudflare", "cloud.fill", "#ea580c", self._cloudflare or {}),
            ("runninghub", "RunningHub", "dollarsign.circle.fill", "#7c3aed", self._runninghub or {}),
        ]
        for service, title, symbol, accent, data in specs:
            if service not in services:
                continue
            if service == "gemini" and not gemini_has_verified_quota(data):
                continue
            if service == "copilot" and data.get("subscription_status") not in {"active", "free"}:
                continue
            if service == "copilot" and data.get("subscription_status") == "free":
                title = "Copilot Free"
            card = self._widget_card_for_service(service, title, symbol, accent, data)
            cards.append(card)
        return cards

    def _widget_card_for_service(self, service, title, symbol, accent, data):
        lang = self._state["lang"]
        if data.get("error"):
            return {
                "title": title,
                "symbol": "xmark.octagon.fill",
                "accent": "#ef4444",
                "pct": 0,
                "value": "!",
                "value_color": "#fecdd3",
                "subtitle": _short_widget_error(data.get("error")),
                "bg": "#2a171a",
                "border": "#7f1d1d",
            }
        pct, subtitle, value, metrics, reset_text = None, _tr(lang, "等待数据", "Waiting"), "…", [], None
        if service == "claude" and data:
            metrics = self._quota_card_metrics([
                ("5h", data.get("5h_left"), data.get("5h_reset")),
                (_tr(lang, "1周", "1w"), data.get("7d_left"), data.get("7d_reset")),
            ])
            pct = self._metric_floor(metrics)
        elif service == "codex" and data:
            five_h, five_h_reset, weekly, weekly_reset = self._codex_balance_summary(data)
            if five_h is None and weekly is None:
                five_h, five_h_reset, weekly, weekly_reset = self._window_summary_from_buckets(
                    data.get("buckets") or [],
                    data.get("5h_left"),
                    data.get("5h_reset"),
                    data.get("7d_left"),
                    data.get("7d_reset"),
                )
            metrics = self._quota_card_metrics([
                ("5h", five_h, five_h_reset),
                (_tr(lang, "1周", "1w"), weekly, weekly_reset),
            ])
            pct = self._metric_floor(metrics)
        elif service == "deepseek" and data:
            primary = data.get("primary") or {}
            pct = 100 if data.get("available") and _balance_amount(primary) > 0 else 0
            value = _fmt_balance_compact(primary)
            subtitle = _tr(lang, "API balance", "API balance")
        elif service == "runninghub" and data and data.get("remain_points") is not None:
            points = data.get("remain_points") or 0
            pct = 100 if points > 0 else 0
            value = _tr(lang, f"{points:,.0f} 积分", f"{points:,.0f} pts")
            subtitle = _tr(lang, "积分", "Points")
        elif service in ("venice", "cloudflare", "runninghub") and data:
            primary = data.get("primary") or {}
            pct = 100 if data.get("available") and _balance_amount(primary) > 0 else 0
            value = _fmt_balance_compact(primary)
            subtitle = _tr(lang, "API balance", "API balance")
        elif service == "google" and data:
            if _has_windowed_quota(data):
                five_h, five_h_reset, weekly, weekly_reset = self._google_gemini_models_summary(data)
                if five_h is None and weekly is None:
                    five_h, five_h_reset, weekly, weekly_reset = self._window_summary_from_buckets(
                        data.get("buckets") or [],
                        None,
                        None,
                        None,
                        None,
                    )
                metrics = self._quota_card_metrics([
                    ("5h", five_h, five_h_reset),
                    (_tr(lang, "1周", "1w"), weekly, weekly_reset),
                ])
                pct = self._metric_floor(metrics)
            else:
                antigravity = data.get("antigravity") or {}
                limited = bool(antigravity.get("limited"))
                pct = 0 if limited else 70
                model = antigravity.get("model_label") or data.get("primary_model") or "Antigravity"
                reset = self._format_detail_reset(antigravity.get("reset_time") or data.get("daily_reset"))
                if limited:
                    value = _tr(lang, "受限", "Limited")
                    subtitle = _short_widget_name(f"{model} ↻ {reset}" if reset else model, 38)
                elif data.get("quota_state") == "unavailable":
                    # No live source answered, so there are no numbers at all.
                    # Naming the failure beats implying the quota is unknown.
                    value = _tr(lang, "取数失败", "No data")
                    subtitle = _short_widget_name(
                        data.get("unavailable_reason") or _tr(lang, "无可用额度数据源", "no live quota source"), 38
                    )
                else:
                    value = _tr(lang, "未知", "Unknown")
                    subtitle = _short_widget_name(f"{model} ↻ {reset}" if reset else model, 38)
                metrics = []
        elif service == "gemini" and data:
            current, current_reset, weekly, weekly_reset = self._gemini_card_windows(data)
            metrics = self._quota_card_metrics([
                (_tr(lang, "当前", "Now"), current, current_reset),
                (_tr(lang, "1周", "1w"), weekly, weekly_reset),
            ])
            pct = self._metric_floor(metrics)
        elif service == "copilot" and data:
            # One monthly bucket of AI credits (or legacy premium requests);
            # chat/completions are unlimited on paid plans and stay off the card.
            copilot_reset = _fmt_copilot_reset(data.get("reset"), lang)
            metrics = self._quota_card_metrics([
                (
                    _tr(lang, "本月", "Mo"),
                    data.get("left"),
                    None,
                ),
            ])
            if copilot_reset != "?":
                # "本月" labels the allowance window; the date is when the next
                # one starts. Prefixing it with the window name again would read
                # as "this month, on October 1".
                reset_text = _tr(
                    lang,
                    f"重置 {copilot_reset}",
                    f"Resets {copilot_reset}",
                )
            pct = self._metric_floor(metrics)
            if not metrics:
                value = _tr(lang, "未知", "Unknown")
                subtitle = _short_widget_name(data.get("unit") or "Copilot", 38)
        elif service == "grok" and data:
            # One shared SuperGrok pool across Chat / Imagine / Build / Voice /
            # API, on an account-specific weekly schedule.
            weekly = data.get("window") != "monthly"
            metrics = self._quota_card_metrics([
                (_tr(lang, "1周", "1w") if weekly else _tr(lang, "本月", "Mo"), data.get("left"), None),
            ])
            grok_reset = _fmt_copilot_reset(data.get("reset"), lang)
            if grok_reset != "?":
                reset_text = _tr(lang, f"重置 {grok_reset}", f"Resets {grok_reset}")
            pct = self._metric_floor(metrics)
            if not metrics:
                value = _tr(lang, "未知", "Unknown")
                subtitle = "SuperGrok"

        pct = _widget_pct_value(pct)
        value_color = _widget_risk_color(pct)
        bg, border, _, _ = _widget_risk_tone(pct)
        if pct > 20:
            bg, border = "#202124", "#34343a"
        return {
            "title": title,
            "symbol": symbol,
            "accent": accent,
            "pct": pct,
            "value": value,
            "value_color": value_color,
            "subtitle": subtitle,
            "metrics": metrics,
            "reset_text": reset_text,
            "note": _stale_note(data, lang),
            "bg": bg,
            "border": border,
        }

    def _quota_card_metrics(self, pairs):
        metrics = []
        for item in pairs:
            label = item[0]
            pct = item[1] if len(item) > 1 else None
            reset = item[2] if len(item) > 2 else None
            if pct is None:
                continue
            pct = _widget_pct_value(pct)
            metrics.append({
                "label": label,
                "value": f"{pct}%",
                "pct": pct,
                "color": _widget_risk_color(pct),
                "reset": reset,
            })
        return metrics

    def _metric_floor(self, metrics):
        values = [item["pct"] for item in (metrics or [])]
        return min(values) if values else None

    def _bucket_remaining(self, bucket):
        remaining = bucket.get("remaining_percent")
        if remaining is None and bucket.get("used_percent") is not None:
            remaining = 100 - float(bucket.get("used_percent"))
        return _widget_pct_value(remaining)

    def _bucket_reset(self, bucket):
        return bucket.get("resets_at") or bucket.get("reset_time") or bucket.get("reset_text")

    def _codex_balance_summary(self, data):
        balance_buckets = [
            bucket for bucket in data.get("buckets") or []
            if str(bucket.get("group_display_name") or "").strip().lower() == "balance"
        ]
        return self._window_summary_from_buckets(
            balance_buckets,
            data.get("5h_left"),
            data.get("5h_reset"),
            data.get("7d_left"),
            data.get("7d_reset"),
        )

    def _google_gemini_models_summary(self, data):
        gemini_buckets = [
            bucket for bucket in data.get("buckets") or []
            if str(bucket.get("group_display_name") or "").strip().lower() == "gemini models"
        ]
        return self._window_summary_from_buckets(
            gemini_buckets,
            data.get("daily_left"),
            data.get("daily_reset"),
            data.get("daily_left"),
            data.get("daily_reset"),
        )

    def _window_summary_from_buckets(self, buckets, fallback_5h=None, fallback_5h_reset=None, fallback_weekly=None, fallback_weekly_reset=None):
        windows = {"5h": [], "weekly": []}
        for bucket in buckets or []:
            if bucket.get("disabled"):
                continue
            window = (bucket.get("window") or "").lower()
            name = " ".join(str(bucket.get(key) or "") for key in ("display_name", "bucket_name", "group_display_name")).lower()
            entry = (self._bucket_remaining(bucket), self._bucket_reset(bucket))
            if window == "5h" or "five hour" in name or "5 hour" in name or "5h" in name:
                windows["5h"].append(entry)
            elif window == "weekly" or "weekly" in name or "week" in name:
                windows["weekly"].append(entry)
        five_h, five_h_reset = min(windows["5h"], key=lambda item: item[0]) if windows["5h"] else (fallback_5h, fallback_5h_reset)
        weekly, weekly_reset = min(windows["weekly"], key=lambda item: item[0]) if windows["weekly"] else (fallback_weekly, fallback_weekly_reset)
        return five_h, five_h_reset, weekly, weekly_reset

    def _window_floor_from_buckets(self, buckets, fallback_5h=None, fallback_weekly=None):
        windows = {"5h": [], "weekly": []}
        for bucket in buckets or []:
            if bucket.get("disabled"):
                continue
            window = (bucket.get("window") or "").lower()
            name = " ".join(str(bucket.get(key) or "") for key in ("display_name", "bucket_name", "group_display_name")).lower()
            if window == "5h" or "five hour" in name or "5 hour" in name or "5h" in name:
                windows["5h"].append(self._bucket_remaining(bucket))
            elif window == "weekly" or "weekly" in name or "week" in name:
                windows["weekly"].append(self._bucket_remaining(bucket))
        five_h = min(windows["5h"]) if windows["5h"] else fallback_5h
        weekly = min(windows["weekly"]) if windows["weekly"] else fallback_weekly
        return five_h, weekly

    def _gemini_card_windows(self, data):
        current = data.get("left")
        current_reset = data.get("reset") or data.get("reset_text")
        weekly = None
        weekly_reset = None
        for bucket in data.get("buckets") or []:
            window = (bucket.get("window") or "").lower()
            name = (bucket.get("display_name") or "").lower()
            pct = bucket.get("remaining_percent")
            reset = bucket.get("reset_time") or bucket.get("reset_text")
            if window == "current" or "当前" in name or "current" in name:
                current = pct
                current_reset = reset
            elif window == "weekly" or "每周" in name or "weekly" in name:
                weekly = pct
                weekly_reset = reset
        return current, current_reset, weekly, weekly_reset

    def _card_reset_text(self, metrics):
        parts = []
        for metric in (metrics or [])[:2]:
            reset = metric.get("reset")
            if reset is None:
                continue
            formatted = _fmt_widget_reset_epoch_or_iso(reset, self._state["lang"])
            if not formatted or formatted == "?":
                formatted = str(reset)
            parts.append(f"{metric.get('label')} ↻ {formatted}")
        return " · ".join(parts)

    def _format_detail_reset(self, reset):
        if reset is None:
            return None
        formatted = _fmt_widget_reset_epoch_or_iso(reset, self._state["lang"])
        if not formatted or formatted == "?":
            formatted = str(reset)
        return formatted

    def _copilot_credits_text(self, data):
        remaining = data.get("remaining")
        entitlement = data.get("entitlement")
        if isinstance(remaining, (int, float)) and isinstance(entitlement, (int, float)) and entitlement > 0:
            return f"{int(remaining):,} / {int(entitlement):,}"
        if isinstance(remaining, (int, float)):
            return f"{int(remaining):,}"
        return None

    def _widget_alert_rows(self):
        rows = []
        provider = "AI"
        provider_codes = {
            "Claude": "CL",
            "Claude API": "CL",
            "CodeX": "CX",
            "OpenAI API": "OA",
            "Antigravity": "AG",
            "Gemini App": "GM",
            "Google AI Studio": "GG",
            "Google Flow": "GF",
            "Copilot": "CP",
            "Copilot Free": "CP",
            "Grok": "GK",
            "DeepSeek": "DS",
            "Venice": "VN",
            "Cloudflare": "CF",
            "RunningHub": "RH",
        }
        for item in self._widget_detail_rows(include_disabled=False):
            if item.get("type") == "section":
                sec_name = str(item.get("name") or "").split(" · ")[0]
                provider = provider_codes.get(sec_name, "AI")
                continue
            exp_urgency = item.get("expiry_urgency")
            if exp_urgency in {"red", "yellow"}:
                tone_pct = 0 if exp_urgency == "red" else 15
                bg, border, fg, symbol = _widget_risk_tone(tone_pct)
                rows.append({
                    "text": _short_widget_name(f"{provider} · {item['name']}", 42),
                    "provider": provider,
                    "value": item["value"],
                    "bg": bg,
                    "border": border,
                    "fg": fg,
                    "symbol": symbol,
                    "pct": -1 if exp_urgency == "red" else 15,
                })
                continue
            if item.get("kind") != "percent":
                continue
            pct = item["pct"]
            if pct > 20:
                continue
            bg, border, fg, symbol = _widget_risk_tone(pct)
            rows.append({
                "text": _short_widget_name(f"{provider} · {item['name']}", 42),
                "provider": provider,
                "value": item["value"],
                "bg": bg,
                "border": border,
                "fg": fg,
                "symbol": symbol,
                "pct": pct,
            })
        rows.sort(key=lambda item: item["pct"])
        return rows

    def _compact_bar_items(self):
        error_services = []
        for service, data in (
            ("claude", self._claude or {}),
            ("codex", self._codex or {}),
            ("deepseek", self._deepseek or {}),
            ("venice", self._venice or {}),
            ("cloudflare", self._cloudflare or {}),
            ("runninghub", self._runninghub or {}),
            ("google", self._google or {}),
            ("gemini", self._gemini or {}),
            ("copilot", self._copilot or {}),
            ("grok", self._grok or {}),
        ):
            if service in (self._state.get("services") or list(_SERVICES)) and data.get("error"):
                error_services.append(service)
        if error_services:
            return [("AI", 0, "percent", True)]

        rows = [
            row for row in self._widget_detail_rows(include_disabled=False)
            if row.get("type") != "section" and not row.get("disabled")
            and row.get("kind") == "percent"
        ]
        if not rows:
            return [("AI", "OK", "text", False)]
        worst = min(rows, key=lambda row: row["pct"])
        if worst["pct"] <= 20:
            label = self._compact_bar_label(worst["name"])
            return [(label, worst["pct"], "percent", False)]
        return [("AI", "OK", "text", False)]

    def _compact_bar_label(self, name):
        text = str(name or "").lower()
        if text.startswith("grok"):
            return "GK"
        if text.startswith("5h") or text.startswith("weekly"):
            return "C"
        if "balance" in text or "spark" in text or "codex" in text:
            return "X"
        if "gemini models" in text or "claude and gpt" in text:
            return "AG"
        if "current" in text or "usage" in text or "每周" in text or "当前" in text:
            return "M"
        if "copilot" in text or "ai credits" in text or "premium request" in text:
            return "CP"
        if "deepseek" in text:
            return "D"
        if "venice" in text:
            return "V"
        if "cloudflare" in text:
            return "CF"
        if "runninghub" in text:
            return "RH"
        return "AI"

    def _widget_detail_rows(self, include_disabled=True):
        rows = []
        lang = self._state["lang"]
        services = self._state.get("services") or list(_SERVICES)

        stale_section = [False]

        gj_routing = self._active_gj_routing()

        def section(name, color, data=None, *, family=None, subsection=None, order=0, stale=False,
                    badge_provider=None, family_badge_provider=None):
            row = {"type": "section", "name": name, "color": color}
            if family:
                row.update(family=family, family_label={"claude": "Claude", "openai": "OpenAI", "google": "Google"}[family],
                           subsection_label=subsection, subsection_order=order)
            if badge_provider and gj_routing:
                badge = _gj_provider_badge(badge_provider, gj_routing, lang)
                if badge:
                    row["badge"], row["badge_color"] = badge
            if family_badge_provider and gj_routing:
                fbadge = _gj_provider_badge(family_badge_provider, gj_routing, lang)
                if fbadge:
                    row["family_badge"], row["family_badge_color"] = fbadge
            note = _stale_note(data, lang)
            if note:
                row["note"] = _tr(lang, "旧数据", "Stale")
            stale_section[0] = bool(note or stale)
            if stale_section[0]:
                row["stale"] = True
            rows.append(row)

        def append(name, pct=None, disabled=False, value=None, reset=None, unknown=False, kind="percent", color=None, expiry_urgency=None):
            if disabled and not include_disabled:
                return
            if unknown and not include_disabled:
                return
            pct = _widget_pct_value(pct)
            suffix = " off" if disabled and self._state["lang"] == "en" else (" 不适用" if disabled else "")
            if value is not None:
                display_value = f"{value}{suffix}"
            elif disabled and unknown:
                display_value = _tr(lang, "不适用", "N/A")
            elif unknown:
                display_value = _tr(self._state["lang"], "未知", "unknown")
            else:
                display_value = f"{pct}%{suffix}"
            rows.append({
                "name": _compact_widget_quota_name(name),
                "pct": pct,
                "value": display_value,
                "reset": self._format_detail_reset(reset),
                "color": "#71717a" if (disabled or unknown) else (
                    _STALE_VALUE_COLOR if stale_section[0] else (color or _widget_risk_color(pct))),
                "disabled": disabled or unknown,
                "kind": kind,
                **({"expiry_urgency": expiry_urgency} if expiry_urgency in {"red", "yellow"} else {}),
                **({"stale": True} if stale_section[0] and not (disabled or unknown) else {}),
            })

        def append_metadata(name, value, color="#a1a1aa"):
            if value is None:
                value = _tr(lang, "未知", "Unknown")
            rows.append({
                "name": str(name),
                "value": str(value),
                "reset": None,
                "color": color,
                "disabled": False,
                "kind": "metadata",
            })

        if "claude" in services and self._claude and not self._claude.get("error"):
            section("Claude", "#c4b5fd", self._claude, family="claude",
                    subsection=_tr(lang, "订阅与云端额度", "Subscription & cloud"),
                    family_badge_provider="claude")
            append("weekly", self._claude.get("7d_left"), reset=self._claude.get("7d_reset"))
            for item in self._claude.get("weekly_models") or []:
                append(f"{item['model']} weekly", item.get("remaining_percent"), reset=item.get("reset_time"))
            cloud = self._claude.get("cloud_session_credits")
            if isinstance(cloud, dict):
                expires = None
                try:
                    expires = datetime.datetime.fromisoformat(str(cloud.get("expires_at") or "").replace("Z", "+00:00"))
                    if expires.tzinfo is None:
                        expires = None
                except (ValueError, TypeError):
                    pass
                now = datetime.datetime.now().astimezone()
                expired = expires is not None and expires <= now
                remaining, limit = cloud.get("remaining"), cloud.get("limit")
                value = _tr(lang, "未知", "Unknown")
                if expired:
                    value = _tr(lang, "已到期", "Expired")
                elif cloud.get("locked_reason"):
                    value = _tr(lang, "不可用", "Unavailable")
                elif isinstance(remaining, (int, float)) and isinstance(limit, (int, float)):
                    cap = f"{limit:,.0f}" if float(limit).is_integer() else f"{limit:,.2f}"
                    value = f"${remaining:,.2f} / ${cap}"
                cloud_label = _tr(lang, "云端会话额度", "Cloud credits")
                if not expired and not cloud.get("locked_reason"):
                    expiry_label = None
                    if expires is not None:
                        try:
                            local_expiry = expires.astimezone()
                            expiry_label = local_expiry.strftime("%m-%d %H:%M" if local_expiry.year == now.year else "%Y-%m-%d")
                        except (ValueError, TypeError, OverflowError, OSError):
                            expiry_label = None
                    if expiry_label:
                        cloud_label = f"{cloud_label} · {expiry_label}"
                    else:
                        cloud_label = f"{cloud_label} · {_tr(lang, '到期未知', 'expiry unknown')}"
                append(cloud_label, value=value, kind="credit", color="#c4b5fd")
        api_credits = getattr(self, "_api_credits_v1", None)
        if isinstance(api_credits, dict):
            now = datetime.datetime.now(datetime.timezone.utc)
            preview_label = getattr(self, "_api_credit_preview_label", None)
            if preview_label:
                marker = "SYNTHETIC" if "SYNTHETIC" in str(preview_label).upper() else "PREVIEW"
                section(_tr(lang, "API 额度", "API credits") + " · " + marker, "#93c5fd")
            for provider, label, color in (
                ("openai", "OpenAI API", "#93c5fd"),
                ("claude", "Claude API", "#c4b5fd"),
                ("google", "Google AI Studio", "#86efac"),
            ):
                record = api_credits.get(provider)
                if not isinstance(record, dict):
                    continue
                if provider == "google" and record.get("error_code") == "binding_required":
                    continue
                # Account bindings and collection diagnostics remain in the
                # snapshot/API, not the compact main window.
                status = record.get("status")
                age = _api_credit_observation_age(record, now)
                overdue = age is not None and age >= API_CREDIT_CACHE_TTL_SECONDS
                refresh_failed = (status == "error" or bool(record.get("refresh_error_code"))
                                  or (status == "stale" and bool(record.get("error_code"))))
                stale = status == "stale" or overdue or (age is not None and refresh_failed)
                cached = stale or record.get("cache_hit") is True
                cache_suffix = _tr(lang, " · 缓存", " · cached") if cached else ""
                subsection = (_tr(lang, "AI Studio · API 赠金", "AI Studio · API credits") if provider == "google"
                              else _tr(lang, "API 额度", "API credits"))
                section(label + cache_suffix, color, family=provider,
                        subsection=subsection + cache_suffix, order=2 if provider == "google" else 1, stale=stale)
                is_page = bool(record.get("page_snapshot"))
                balance_rows = (
                    ("promotional_balance", "赠送余额", "Promotional", record.get("grants")),
                    ("purchased_balance", "购买余额", "Purchased", record.get("purchased_grants")),
                )
                if is_page:
                    balance_rows = (("total", "官网总余额", "Website balance", None),)
                for key, zh_name, en_name, bucket_grants in balance_rows:
                    for row_label, row_value, row_color, row_urgency in _api_credit_balance_rows(
                        zh_name,
                        en_name,
                        record.get(key),
                        record.get("currency"),
                        bucket_grants,
                        lang,
                        color,
                        page_expiry=record.get("next_expiry") if is_page else None,
                        is_page_snapshot=is_page,
                    ):
                        append(
                            row_label,
                            value=row_value,
                            kind="credit",
                            color=row_color,
                            expiry_urgency=row_urgency,
                        )
                freshness = _api_credit_relative_age(age, lang)
                freshness_color = "#a1a1aa"
                if refresh_failed:
                    freshness += " · " + _api_credit_failure_label(record, lang)
                    freshness_color = "#fca5a5"
                elif record.get("page_snapshot"):
                    observed_text = _page_read_local_time(record.get("observed_at"))
                    if observed_text:
                        freshness = f"{observed_text} · {freshness}"
                elif overdue:
                    freshness += _tr(lang, " · 刷新逾期", " · Refresh overdue")
                    freshness_color = "#fbbf24"
                elif stale:
                    freshness_color = _STALE_VALUE_COLOR
                if record.get("page_sync_failed"):
                    freshness += _tr(lang, " · 官网同步失败", " · Website sync failed")
                    freshness_color = "#fca5a5"
                rows.append({
                    "name": (_tr(lang, "官网最近读取", "Website last read") if record.get("page_snapshot")
                             else _tr(lang, "最近成功读取", "Last successful read")),
                    "value": freshness,
                    "color": freshness_color,
                    "kind": "freshness",
                })
        if "codex" in services:
            entries = self._widget_codex_entries()
            if entries:
                section("CodeX", "#93c5fd", family="openai",
                        subsection=_tr(lang, "Codex 用量与积分", "Codex usage & credits"),
                        family_badge_provider="codex")
                for item in entries:
                    append(item["name"], item["pct"], item.get("disabled", False), reset=item.get("reset"), unknown=item.get("unknown", False))
                for row_name, row_val, row_color, row_urgency in _codex_credit_rows(self._codex or {}, lang):
                    append(row_name, value=row_val, kind="credit", color=row_color, expiry_urgency=row_urgency)
        if "deepseek" in services and self._deepseek and not self._deepseek.get("error"):
            primary = self._deepseek.get("primary") or {}
            section("DeepSeek", "#67e8f9")
            append(
                _tr(lang, "API 余额", "API balance"),
                value=_fmt_balance_compact(primary),
                kind="balance",
                color="#67e8f9",
            )
        if "venice" in services and self._venice and not self._venice.get("error"):
            section("Venice", "#fdba74")
            append(
                _tr(lang, "API 余额", "API balance"),
                value=_fmt_balance_compact(self._venice.get("primary") or {}),
                kind="balance",
                color="#fdba74",
            )
            if self._venice.get("diem_remaining_percent") is not None:
                append("DIEM", self._venice.get("diem_remaining_percent"))
        if "cloudflare" in services and self._cloudflare and not self._cloudflare.get("error"):
            section("Cloudflare", "#fb923c", self._cloudflare)
            append(
                _tr(lang, "AI 额度", "AI credits"),
                value=_fmt_balance_compact(self._cloudflare.get("primary") or {}),
                kind="balance",
                color="#fb923c",
            )
        elif "cloudflare" in services and (self._cloudflare or {}).get("error"):
            section("Cloudflare", "#fb923c")
            append_metadata(
                _tr(lang, "读取状态", "Read status"),
                _cloudflare_error_label(self._cloudflare, lang),
                "#fbbf24",
            )
        if "runninghub" in services and self._runninghub and not self._runninghub.get("error"):
            section("RunningHub", "#c4b5fd", self._runninghub, badge_provider="runninghub")
            # Since the 2026-11 membership upgrade, points pay for platform
            # tasks and the wallet pays for enterprise API calls. The legacy
            # remainCoins number is not shown on the account pages, so not here.
            if self._runninghub.get("remain_points") is not None:
                rh_batches = self._runninghub.get("point_batches")
                rh_tranche = summarize_next_expiring_tranche(rh_batches) if isinstance(rh_batches, list) else None
                if rh_tranche is None and self._runninghub.get("points_next_expiry"):
                    rh_rem = self._runninghub.get("points_expiring_next")
                    if rh_rem is None:
                        rh_rem = self._runninghub.get("remain_points")
                    rh_tranche = summarize_next_expiring_tranche([
                        {"remaining": rh_rem, "expires_at": self._runninghub["points_next_expiry"]}
                    ])
                rh_urgency = rh_tranche.get("urgency") if rh_tranche else None
                rh_rem_val = float((rh_tranche or {}).get("remaining") or 0)
                rh_alert = rh_urgency if rh_urgency in {"red", "yellow"} and rh_rem_val >= 100.0 else None
                rh_total = float(self._runninghub["remain_points"])
                rh_partial = bool(rh_tranche and rh_rem_val < rh_total - 0.5)
                if rh_tranche and (int(rh_tranche.get("overlap_count") or 1) > 1 or (rh_partial and rh_urgency in {"red", "yellow"})):
                    append(
                        f"{_tr(lang, '即将到期积分', 'Expiring points')} · {_tranche_countdown_label(rh_tranche, lang)}",
                        value=f"{rh_rem_val:,.0f}",
                        kind="balance",
                        color=_tranche_urgency_color(rh_urgency, "#c4b5fd"),
                        expiry_urgency=rh_alert,
                    )
                    ov = int(rh_tranche["overlap_count"])
                    tot_label = (
                        f"{_tr(lang, '总积分', 'Total points')} · {_tr(lang, f'含 {ov} 批重叠', f'{ov} overlapping')}"
                        if ov > 1
                        else _tr(lang, "总积分", "Total points")
                    )
                    append(
                        tot_label,
                        value=f"{self._runninghub['remain_points']:,.0f}",
                        kind="balance",
                        color="#c4b5fd",
                    )
                else:
                    expiry_label = _runninghub_expiry_label(self._runninghub, lang)
                    points_label = _tr(lang, "积分", "Points")
                    if rh_urgency in {"red", "yellow"} and rh_tranche:
                        points_label = f"{points_label} · {_tranche_countdown_label(rh_tranche, lang)}"
                    elif expiry_label:
                        points_label = f"{points_label} · {expiry_label}"
                    append(
                        points_label,
                        value=f"{self._runninghub['remain_points']:,.0f}",
                        kind="balance",
                        color=_tranche_urgency_color(rh_urgency, "#c4b5fd"),
                        expiry_urgency=rh_alert,
                    )
            append(
                _tr(lang, "钱包", "Wallet"),
                value=_fmt_balance_compact(self._runninghub.get("primary") or {}),
                kind="balance",
                color="#c4b5fd",
            )
        if "google" in services:
            entries = self._widget_google_entries()
            if entries:
                section("Antigravity", "#86efac", family="google", subsection="Antigravity", family_badge_provider="google")
                for item in entries:
                    append(item["name"], item["pct"], item.get("disabled", False), reset=item.get("reset"), unknown=item.get("unknown", False))
            elif (self._google or {}).get("error"):
                section("Antigravity", "#86efac", family="google", subsection="Antigravity", family_badge_provider="google")
                append_metadata(_tr(lang, "读取状态", "Read status"), _tr(lang, "额度暂时不可用", "Quota unavailable"), "#fbbf24")
        if "gemini" in services:
            entries = self._widget_gemini_entries()
            if entries:
                section("Gemini App", "#86efac", self._gemini, family="google", subsection="Gemini App", order=1, badge_provider="gemini")
                for item in entries:
                    append(item["name"], item["pct"], item.get("disabled", False), reset=item.get("reset"))
            elif (self._gemini or {}).get("error"):
                section("Gemini App", "#86efac", self._gemini, family="google", subsection="Gemini App", order=1, badge_provider="gemini")
                append_metadata(
                    _tr(lang, "读取状态", "Read status"),
                    _gemini_error_label(self._gemini, lang),
                    "#fbbf24",
                )
        if "google_flow" in services:
            flow = self._google_flow if isinstance(self._google_flow, dict) else {}
            balance_total = flow.get("balance_total")
            valid_balance = isinstance(balance_total, int) and not isinstance(balance_total, bool) and balance_total >= 0
            if flow and not flow.get("error") and valid_balance:
                section("Google Flow", "#86efac", flow, family="google", subsection="Google Flow", order=3, badge_provider="google_flow")
                sub_credits = flow.get("subscription_credits")
                flow_exp = flow.get("reset_at") or flow.get("reset_time")
                if sub_credits is None:
                    flow_rem = balance_total if (balance_total > 0 and not flow.get("top_up_credits")) else None
                elif not isinstance(sub_credits, bool) and isinstance(sub_credits, (int, float)) and math.isfinite(sub_credits) and sub_credits > 0:
                    flow_rem = sub_credits
                else:
                    flow_rem = None
                flow_tranche = summarize_next_expiring_tranche([{"remaining": flow_rem, "expires_at": flow_exp}]) if (flow_rem and flow_exp) else None
                flow_urgency = flow_tranche.get("urgency") if flow_tranche else None
                flow_rem_val = float((flow_tranche or {}).get("remaining") or 0)
                flow_alert = flow_urgency if flow_urgency in {"red", "yellow"} and flow_rem_val >= 100.0 else None
                reset_label = _google_flow_reset_label(flow, lang)
                flow_partial = bool(flow_tranche and flow_rem_val < float(balance_total) - 0.5)
                if flow_tranche and flow_partial and flow_urgency in {"red", "yellow"}:
                    append(
                        f"{_tr(lang, '月度点数', 'Monthly credits')} · {_tranche_countdown_label(flow_tranche, lang)}",
                        value=f"{flow_rem_val:,.0f}",
                        kind="balance",
                        color=_tranche_urgency_color(flow_urgency, "#86efac"),
                        expiry_urgency=flow_alert,
                    )
                    append(
                        _tr(lang, "Flow 总点数", "Flow total"),
                        value=f"{balance_total:,}",
                        kind="balance",
                        color="#86efac",
                    )
                else:
                    flow_name = _tr(lang, "Flow 点数", "Flow credits")
                    if flow_urgency in {"red", "yellow"} and flow_tranche:
                        flow_name = f"{flow_name} · {_tranche_countdown_label(flow_tranche, lang)}"
                    elif reset_label:
                        flow_name = f"{flow_name} · {reset_label}"
                    append(
                        flow_name,
                        value=f"{balance_total:,}",
                        kind="balance",
                        color=_tranche_urgency_color(flow_urgency, "#86efac"),
                        expiry_urgency=flow_alert,
                    )
                top_up = flow.get("top_up_credits")
                if isinstance(top_up, int) and not isinstance(top_up, bool) and top_up > 0:
                    append(
                        _tr(lang, "增购 AI 点数", "Top-up AI credits"),
                        value=f"{top_up:,}",
                        kind="balance",
                        color="#86efac",
                    )
            elif flow.get("error"):
                section("Google Flow", "#86efac", flow, family="google", subsection="Google Flow", order=3)
                append_metadata(
                    _tr(lang, "读取状态", "Read status"),
                    _google_flow_error_label(flow, lang),
                    "#fbbf24",
                )
        if "copilot" in services:
            entries = self._widget_copilot_entries()
            if entries:
                section("Copilot Free" if (self._copilot or {}).get("subscription_status") == "free" else "Copilot", "#5eead4", badge_provider="copilot")
                for item in entries:
                    append(item["name"], item["pct"], item.get("disabled", False), reset=item.get("reset"), unknown=item.get("unknown", False))
        if "grok" in services and self._grok and not self._grok.get("error"):
            data = self._grok
            section("Grok", "#d4d4d8", data, badge_provider="grok")
            append(
                "Grok / Monthly" if data.get("window") == "monthly" else "Grok / Weekly",
                data.get("left"),
                reset=None if data.get("page_observed_at") else _fmt_copilot_reset(data.get("reset"), lang),
                unknown=data.get("left") is None,
            )
            if data.get("page_observed_at"):
                reset_text = _page_read_local_time(data.get("reset"))
                if reset_text:
                    append_metadata(_tr(lang, "周额度重置", "Weekly reset"), reset_text, "#d4d4d8")
                age = _api_credit_observation_age({"observed_at": data["page_observed_at"]}, datetime.datetime.now(datetime.timezone.utc))
                observed_text = _page_read_local_time(data.get("page_observed_at"))
                rel_age = _api_credit_relative_age(age, lang)
                rows.append({"kind": "freshness", "name": _tr(lang, "官网最近读取", "Website last read"),
                             "value": f"{observed_text} · {rel_age}" if observed_text else rel_age, "color": "#a1a1aa"})
            if data.get("page_sync_failed"):
                append_metadata(_tr(lang, "读取状态", "Read status"), _tr(lang, "官网同步失败", "Website sync failed"), "#fca5a5")
            credits = _grok_credit_text(data)
            if credits:
                append(_tr(lang, "额外积分", "Extra credits"), value=credits, kind="credit", color="#d4d4d8")
        elif "grok" in services and (self._grok or {}).get("error"):
            section("Grok", "#d4d4d8")
            code = self._grok.get("error_code")
            if code == "grok_session_unavailable":
                message = _tr(lang, "无法读取 Grok 登录状态", "Grok sign-in unavailable")
            elif code == "grok_profile_unavailable":
                message = _tr(lang, "无法访问绑定的 Chrome 配置", "Bound Chrome profile unavailable")
            elif self._grok.get("browser_key_unavailable"):
                message = _tr(lang, "无法访问浏览器钥匙串", "Browser keychain unavailable")
            else:
                message = _tr(lang, "额度暂时不可用", "Quota temporarily unavailable")
            append_metadata(_tr(lang, "读取状态", "Read status"), message, "#fbbf24")
        return rows

    def _widget_codex_entries(self):
        data = self._codex or {}
        if data.get("error"):
            return []
        entries = []
        buckets = data.get("buckets") or []
        if buckets:
            for bucket in buckets:
                remaining = bucket.get("remaining_percent")
                if remaining is None and bucket.get("used_percent") is not None:
                    remaining = 100 - float(bucket.get("used_percent"))
                name = " / ".join(
                    value for value in (
                        bucket.get("group_display_name"),
                        bucket.get("display_name") or bucket.get("window"),
                    )
                    if value
                )
                entries.append({
                    "name": name or "limit",
                    "pct": _widget_pct_value(remaining),
                    "reset": self._bucket_reset(bucket),
                })
        elif data:
            if data.get("5h_left") is not None:
                entries.append({"name": "Balance / 5h", "pct": _widget_pct_value(data.get("5h_left")), "reset": data.get("5h_reset")})
            entries.append({"name": "Balance / weekly", "pct": _widget_pct_value(data.get("7d_left")), "reset": data.get("7d_reset")})
        return entries

    def _widget_google_entries(self):
        data = self._google or {}
        if data.get("error"):
            return []
        entries = []
        buckets = data.get("buckets") or []
        for bucket in buckets:
            name = " / ".join(
                value for value in (
                    bucket.get("group_display_name"),
                    bucket.get("display_name") or bucket.get("model_id"),
                )
                if value
            )
            remaining = bucket.get("remaining_percent")
            unknown = remaining is None
            entries.append({
                "name": name or "limit",
                "pct": _widget_pct_value(remaining),
                "reset": self._bucket_reset(bucket),
                "disabled": bool(bucket.get("disabled")),
                "unknown": unknown,
            })
        if not entries and data:
            daily = data.get("daily_left")
            entries.append({"name": data.get("primary_model") or "Antigravity", "pct": _widget_pct_value(daily), "reset": data.get("daily_reset"), "unknown": daily is None})
        return entries

    def _widget_gemini_entries(self):
        data = self._gemini or {}
        if data.get("error") or not gemini_has_verified_quota(data):
            return []
        entries = []
        buckets = data.get("buckets") or []
        for bucket in buckets:
            entries.append({
                "name": bucket.get("display_name") or "Gemini App quota",
                "pct": _widget_pct_value(bucket.get("remaining_percent")),
                "reset": self._bucket_reset(bucket),
                "disabled": bool(bucket.get("disabled")),
            })
        if not entries and data:
            entries.append({"name": "Usage", "pct": _widget_pct_value(data.get("left")), "reset": data.get("reset") or data.get("reset_text")})
        return entries

    def _widget_copilot_entries(self):
        data = self._copilot or {}
        if data.get("error") or data.get("subscription_status") not in {"active", "free"}:
            return []
        entries = []
        metered = [
            bucket for bucket in data.get("buckets") or []
            if isinstance(bucket, dict) and not bucket.get("unlimited") and bucket.get("has_quota", True)
        ]
        for bucket in metered:
            pct = bucket.get("remaining_percent")
            remaining = bucket.get("remaining")
            entitlement = bucket.get("entitlement")
            name = f"Copilot / {bucket.get('display_name') or bucket.get('bucket_id') or 'quota'}"
            # The value column is narrow (percent only); the absolute count
            # rides along in the wide name column instead.
            if isinstance(remaining, (int, float)) and isinstance(entitlement, (int, float)) and entitlement > 0:
                name += f"  {int(remaining):,} / {int(entitlement):,}"
            entries.append({
                "name": name,
                "pct": _widget_pct_value(pct),
                "reset": _fmt_copilot_reset(bucket.get("reset_time"), self._state["lang"]),
                "unknown": pct is None,
            })
        if not entries and data:
            name = f"Copilot / {data.get('unit') or 'quota'}"
            credits = self._copilot_credits_text(data)
            if credits:
                name += f"  {credits}"
            entries.append({
                "name": name,
                "pct": _widget_pct_value(data.get("left")),
                "reset": _fmt_copilot_reset(data.get("reset"), self._state["lang"]),
                "unknown": data.get("left") is None,
            })
        return entries

    def _widget_text_body(self):
        lang = self._state["lang"]
        services = self._state.get("services") or list(_SERVICES)
        lines = [
            "AI Limit",
            _tr(
                lang,
                f"更新 {datetime.datetime.now().astimezone():%H:%M:%S}    菜单栏模式 {self._state['global']}",
                f"Updated {datetime.datetime.now().astimezone():%H:%M:%S}    Menu mode {self._state['global']}",
            ),
            "",
        ]
        if "claude" in services:
            lines.extend(self._widget_claude_lines())
        if "codex" in services:
            lines.extend(self._widget_codex_lines())
        if "deepseek" in services:
            lines.extend(self._widget_deepseek_lines())
        if "venice" in services:
            lines.extend(self._widget_venice_lines())
        if "cloudflare" in services:
            lines.extend(self._widget_cloudflare_lines())
        if "runninghub" in services:
            lines.extend(self._widget_runninghub_lines())
        if "google" in services:
            lines.extend(self._widget_google_lines())
        if "gemini" in services:
            lines.extend(self._widget_gemini_lines())
        if "copilot" in services:
            lines.extend(self._widget_copilot_lines())
        if "grok" in services:
            lines.extend(self._widget_grok_lines())
        return "\n".join(lines).rstrip() + "\n"

    def _widget_section(self, title, data, source=None):
        lines = [title]
        note = _stale_note(data, self._state["lang"])
        if note:
            reason = _stale_access_reason(data, self._state["lang"])
            lines.append(f"  ! {note}: {reason}")
        if data.get("error"):
            lines.append(f"  ! {_short_widget_error(data.get('error'))}")
        elif source:
            lines.append(_tr(self._state["lang"], f"  来源: {source}", f"  Source: {source}"))
        return lines

    def _widget_quota_row(self, name, remaining=None, used=None, reset=None, disabled=False):
        lang = self._state["lang"]
        parts = [f"  {name}"]
        if remaining is not None:
            parts.append(_fmt_widget_pct(remaining, lang, True))
        elif used is not None:
            parts.append(_fmt_widget_pct(used, lang, False))
        else:
            parts.append("?")
        if used is not None and remaining is not None:
            parts.append(_fmt_widget_pct(used, lang, False))
        if disabled:
            parts.append(_tr(lang, "不适用", "disabled"))
        if reset:
            parts.append(f"↻ {_fmt_widget_reset_epoch_or_iso(reset, lang)}")
        return "    ".join(parts)

    def _widget_claude_lines(self):
        lang = self._state["lang"]
        data = self._claude or {}
        lines = self._widget_section("Claude Code", data, data.get("source") or "browser live")
        if data and not data.get("error"):
            plan = data.get("plan")
            if plan:
                lines.append(f"  Plan: {plan}")
            lines.append(self._widget_quota_row("5h", data.get("5h_left"), reset=data.get("5h_reset")))
            lines.append(self._widget_quota_row(_tr(lang, "weekly", "weekly"), data.get("7d_left"), reset=data.get("7d_reset")))
            for item in data.get("weekly_models") or []:
                lines.append(self._widget_quota_row(f"{item['model']} weekly", item.get("remaining_percent"), reset=item.get("reset_time")))
        lines.append("")
        return lines

    def _widget_codex_lines(self):
        lang = self._state["lang"]
        data = self._codex or {}
        lines = self._widget_section("CodeX", data, data.get("source") or "")
        if data and not data.get("error"):
            buckets = data.get("buckets") or []
            if buckets:
                current_group = None
                for bucket in buckets:
                    group = bucket.get("group_display_name") or _tr(lang, "未分组", "Ungrouped")
                    if group != current_group:
                        lines.append(f"  {group}")
                        current_group = group
                    name = bucket.get("display_name") or bucket.get("window") or "limit"
                    remaining = bucket.get("remaining_percent")
                    if remaining is None and bucket.get("used_percent") is not None:
                        remaining = max(0, min(100, int(round(100 - bucket.get("used_percent")))))
                    lines.append(self._widget_quota_row(name, remaining, bucket.get("used_percent"), bucket.get("resets_at") or bucket.get("reset_time")))
            else:
                if data.get("5h_left") is not None:
                    lines.append(self._widget_quota_row("5h", data.get("5h_left"), reset=data.get("5h_reset")))
                lines.append(self._widget_quota_row(_tr(lang, "weekly", "weekly"), data.get("7d_left"), reset=data.get("7d_reset")))
        lines.append("")
        return lines

    def _widget_deepseek_lines(self):
        lang = self._state["lang"]
        data = self._deepseek or {}
        lines = self._widget_section("DeepSeek", data, data.get("source") or "api key live")
        if data and not data.get("error"):
            balances = data.get("balances") or []
            if not balances and data.get("primary"):
                balances = [data.get("primary")]
            for balance in balances:
                currency = balance.get("currency", "USD")
                total = _fmt_balance_short(balance)
                granted = fmt_money(balance.get("granted_balance", "0"), currency)
                topped = fmt_money(balance.get("topped_up_balance", "0"), currency)
                lines.append(_tr(lang, f"  {currency}: {total}    赠送 {granted} / 充值 {topped}", f"  {currency}: {total}    granted {granted} / topped {topped}"))
        lines.append("")
        return lines

    def _widget_venice_lines(self):
        lang = self._state["lang"]
        data = self._venice or {}
        lines = self._widget_section("Venice", data, data.get("source") or "api key live")
        if data and not data.get("error"):
            total = _fmt_balance_short(data.get("primary") or {})
            extras = []
            if data.get("bundled_credits"):
                extras.append(_tr(lang, f"套餐赠送 {fmt_money(data['bundled_credits'], 'USD')}", f"bundled {fmt_money(data['bundled_credits'], 'USD')}"))
            if data.get("earned_credits"):
                extras.append(_tr(lang, f"奖励 {fmt_money(data['earned_credits'], 'USD')}", f"earned {fmt_money(data['earned_credits'], 'USD')}"))
            suffix = f"    {' / '.join(extras)}" if extras else ""
            lines.append(f"  USD: {total}{suffix}")
            if data.get("diem") is not None:
                lines.append(f"  DIEM: {data['diem']:g}")
        lines.append("")
        return lines

    def _widget_cloudflare_lines(self):
        lang = self._state["lang"]
        data = self._cloudflare or {}
        lines = self._widget_section("Cloudflare AI Gateway", data, data.get("source") or "browser live")
        if data and not data.get("error"):
            for account in data.get("accounts") or []:
                balance = account.get("balance_usd")
                shown = fmt_money(balance, "USD") if balance is not None else "?"
                limit = ""
                if account.get("spending_limit_enabled"):
                    limit = _tr(lang, f"    上限 ${account.get('spending_limit_amount')}/{account.get('spending_limit_period')}",
                                f"    limit ${account.get('spending_limit_amount')}/{account.get('spending_limit_period')}")
                lines.append(_tr(lang, f"  额度: {shown}{limit}", f"  Credits: {shown}{limit}"))
        lines.append("")
        return lines

    def _widget_runninghub_lines(self):
        lang = self._state["lang"]
        data = self._runninghub or {}
        lines = self._widget_section("RunningHub", data, data.get("source") or "api key live")
        if data and not data.get("error"):
            currency = data.get("currency") or "USD"
            money = data.get("remain_money")
            shown = fmt_money(money, currency) if money is not None else "?"
            if data.get("remain_points") is not None:
                points = data["remain_points"]
                lines.append(_tr(lang, f"  积分: {points:,.1f}  (≈¥{points / 100:,.2f})", f"  Points: {points:,.1f}  (≈¥{points / 100:,.2f})"))
                expiry_label = _runninghub_expiry_label(data, lang)
                if expiry_label:
                    lines.append(_tr(lang, f"  积分到期: {expiry_label}", f"  Points expire: {expiry_label}"))
            lines.append(_tr(lang, f"  钱包: {shown}", f"  Wallet: {shown}"))
            extra = []
            if data.get("current_task_counts"):
                extra.append(_tr(lang, f"运行中 {data['current_task_counts']}", f"running {data['current_task_counts']}"))
            if extra:
                lines.append("  " + "    ".join(extra))
        lines.append("")
        return lines

    def _widget_google_lines(self):
        lang = self._state["lang"]
        data = self._google or {}
        lines = self._widget_section("Google / Antigravity", data, data.get("source") or "")
        if data and not data.get("error"):
            buckets = data.get("buckets") or []
            current_group = None
            if buckets:
                for bucket in buckets:
                    group = bucket.get("group_display_name") or _tr(lang, "未分组", "Ungrouped")
                    if group != current_group:
                        lines.append(f"  {group}")
                        current_group = group
                    name = bucket.get("display_name") or bucket.get("model_id") or "limit"
                    lines.append(self._widget_quota_row(name, bucket.get("remaining_percent"), bucket.get("used_percent"), bucket.get("reset_time"), bucket.get("disabled")))
            else:
                lines.append(self._widget_quota_row(data.get("primary_model") or "daily", data.get("daily_left"), reset=data.get("daily_reset")))
        lines.append("")
        return lines

    def _widget_gemini_lines(self):
        lang = self._state["lang"]
        data = self._gemini or {}
        if not gemini_has_verified_quota(data):
            return []
        lines = self._widget_section("Gemini App", data, data.get("source") or "gemini.google.com/usage")
        if data and not data.get("error"):
            if data.get("unavailable_reason"):
                lines.append(f"  ! {_short_widget_error(data.get('unavailable_reason'))}")
            buckets = data.get("buckets") or []
            if buckets:
                for bucket in buckets:
                    name = bucket.get("display_name") or "Gemini App quota"
                    reset = bucket.get("reset_time") or bucket.get("reset_text")
                    lines.append(self._widget_quota_row(name, bucket.get("remaining_percent"), bucket.get("used_percent"), reset))
            else:
                lines.append(self._widget_quota_row("Usage", data.get("left"), data.get("used"), data.get("reset") or data.get("reset_text")))
        lines.append("")
        return lines

    def _widget_copilot_lines(self):
        lang = self._state["lang"]
        data = self._copilot or {}
        if data.get("subscription_status") not in {"active", "free"}:
            return []
        lines = self._widget_section("Copilot Free" if data.get("subscription_status") == "free" else "GitHub Copilot", data, data.get("source") or "api.github.com copilot_internal/user")
        if data and not data.get("error"):
            plan = data.get("plan")
            if plan:
                lines.append(f"  Plan: {plan}")
            credits = self._copilot_credits_text(data)
            if credits:
                lines.append(_tr(lang, f"  剩余 {credits} {data.get('unit') or ''}".rstrip(), f"  Remaining {credits} {data.get('unit') or ''}".rstrip()))
            for bucket in data.get("buckets") or []:
                if bucket.get("unlimited"):
                    lines.append(_tr(lang, f"  {bucket.get('display_name')}    不限量", f"  {bucket.get('display_name')}    unlimited"))
                    continue
                lines.append(
                    self._widget_quota_row(
                        bucket.get("display_name") or "quota",
                        bucket.get("remaining_percent"),
                        reset=_fmt_copilot_reset(bucket.get("reset_time"), lang),
                    )
                )
        lines.append("")
        return lines

    def _widget_grok_lines(self):
        lang = self._state["lang"]
        data = self._grok or {}
        lines = self._widget_section("Grok", data, data.get("source") or "grok.com GrokBuildBilling/GetGrokCreditsConfig")
        if data and not data.get("error"):
            lines.append(
                self._widget_quota_row(
                    _tr(lang, "SuperGrok 每周额度", "SuperGrok weekly pool")
                    if data.get("window") != "monthly"
                    else _tr(lang, "SuperGrok 每月额度", "SuperGrok monthly pool"),
                    data.get("left"),
                    data.get("used"),
                    reset=_fmt_copilot_reset(data.get("reset"), lang),
                )
            )
            credits = _grok_credit_text(data)
            if credits:
                lines.append(_tr(lang, f"  额外积分 {credits}", f"  Extra credits {credits}"))
            products = [item for item in data.get("products") or [] if item.get("used_percent")]
            if products:
                breakdown = ", ".join(
                    f"{item.get('display_name')} {item.get('used_percent'):g}%" for item in products
                )
                lines.append(_tr(lang, f"  用量构成：{breakdown}", f"  Used by: {breakdown}"))
        lines.append("")
        return lines

    # ── 模式 / 语言切换 ──────────────────────────────────────────────────────

    def _set_mode_5h(self, _):
        self._state["global"] = "5h"
        _save_state(self._state)
        self._update_mode_checks()
        self._render()  # 只换显示窗口，数据没变，直接重画

    def _set_mode_7d(self, _):
        self._state["global"] = "7d"
        _save_state(self._state)
        self._update_mode_checks()
        self._render()

    def _update_mode_checks(self):
        lang = self._state["lang"]
        mode = self._state["global"]
        self._mode_5h.title = ("✓ " if mode == "5h" else "  ") + _tr(lang, "5 小时", "5 hours")
        self._mode_7d.title = ("✓ " if mode == "7d" else "  ") + _tr(lang, "7 天", "7 days")
        self._mode_menu.title = _tr(lang,
            f"默认窗口（{_tr(lang, '5 小时', '5 hours') if mode == '5h' else _tr(lang, '7 天', '7 days')}）",
            f"Default window ({_tr(lang, '5 hours', '5 hours') if mode == '5h' else '7 days'})",
        )

    def _set_lang_zh(self, _):
        self._state["lang"] = "zh"
        _save_state(self._state)
        self._update_lang_checks()
        # 重画所有 i18n 文本（详情行 / 段头 / "上次刷新" 等）
        self._update_mode_checks()
        self._update_service_checks()
        self._refresh_static_labels()
        self._render()

    def _set_lang_en(self, _):
        self._state["lang"] = "en"
        _save_state(self._state)
        self._update_lang_checks()
        self._update_mode_checks()
        self._update_service_checks()
        self._refresh_static_labels()
        self._render()

    def _refresh_static_labels(self):
        """语言切换后，更新所有不依赖数据的菜单文字。"""
        lang = self._state["lang"]
        self._refresh_item.title = _tr(lang, "立即刷新", "Refresh now")
        if hasattr(self, "_page_sync_item"):
            self._page_sync_item.title = _tr(lang, "同步官网读数…", "Sync website readings…")
        if hasattr(self, "_import_page_item"):
            self._import_page_item.title = _tr(lang, "导入已复制的官网读数", "Import copied website reading")
        self._codex_dash.title  = _tr(lang, "打开 CodeX 分析页", "Open CodeX analytics")
        self._claude_dash.title = _tr(lang, "打开 Claude 用量页", "Open Claude usage")
        self._claude_billing_dash.title = _tr(lang, "打开 Claude API 账单页", "Open Claude API billing")
        self._openai_billing_dash.title = _tr(lang, "打开 OpenAI API 账单页", "Open OpenAI API billing")
        self._deepseek_dash.title = _tr(lang, "打开 DeepSeek 用量页", "Open DeepSeek usage")
        self._venice_dash.title = _tr(lang, "打开 Venice API 页", "Open Venice API dashboard")
        self._runninghub_dash.title = _tr(lang, "打开 RunningHub", "Open RunningHub")
        self._cloudflare_dash.title = _tr(lang, "打开 Cloudflare 额度页", "Open Cloudflare credits")
        self._google_dash.title = _tr(lang, "打开 Google 配额说明页", "Open Google quota docs")
        if hasattr(self, "_google_credits_dash"):
            self._google_credits_dash.title = _tr(lang, "打开 Google API 赠金页", "Open Google API credits")
        self._gemini_dash.title = _tr(lang, "打开 Gemini App 用量页", "Open Gemini App usage")
        if hasattr(self, "_google_flow_dash"):
            self._google_flow_dash.title = _tr(lang, "打开 Google Flow", "Open Google Flow")
        self._copilot_dash.title = _tr(lang, "打开 Copilot 用量页", "Open Copilot usage")
        self._grok_dash.title = _tr(lang, "打开 Grok 用量页", "Open Grok usage")
        self._about_repo.title = _tr(lang, "打开项目仓库", "Open project repository")
        self._about_menu.title  = _tr(lang,
            f"项目信息（ai-limit {__version__}）",
            f"Project (ai-limit {__version__})",
        )
        self._about_ver.title = _tr(lang,
            f"版本：ai-limit {__version__} ({__build_version__})",
            f"Version: ai-limit {__version__} ({__build_version__})",
        )
        self._about_scope.title = _tr(lang,
            "监控：Claude / CodeX / DeepSeek / Venice / RunningHub / Cloudflare / Google / Gemini App / Copilot / Grok",
            "Monitors: Claude / CodeX / DeepSeek / Venice / RunningHub / Cloudflare / Google / Gemini App / Copilot / Grok",
        )
        self._about_surfaces.title = _tr(lang,
            "界面：菜单栏 / CLI / daemon",
            "Surfaces: menu bar / CLI / daemon",
        )
        self._about_status.title = _tr(lang,
            "状态：当前版本已接入 Google、Gemini App、GitHub Copilot 与 Grok 配额",
            "Status: current build includes Google, Gemini App, GitHub Copilot, and Grok quota",
        )
        self._update_login_item_check()
        self._update_widget_item()
        self._quit_item.title    = _tr(lang, "退出", "Quit")

    def _update_lang_checks(self):
        lang = self._state["lang"]
        self._lang_zh.title = ("✓ " if lang == "zh" else "  ") + "中文"
        self._lang_en.title = ("✓ " if lang == "en" else "  ") + "English"
        self._lang_menu.title = _tr(lang,
            f"语言（{'中文' if lang == 'zh' else 'English'}）",
            f"Language ({'中文' if lang == 'zh' else 'English'})",
        )

    # ── 监控服务切换 ────────────────────────────────────────────────────────

    def _toggle_claude(self, _):
        self._toggle_service("claude")

    def _toggle_codex(self, _):
        self._toggle_service("codex")

    def _toggle_deepseek(self, _):
        self._toggle_service("deepseek")

    def _toggle_venice(self, _):
        self._toggle_service("venice")

    def _toggle_cloudflare(self, _):
        self._toggle_service("cloudflare")

    def _toggle_runninghub(self, _):
        self._toggle_service("runninghub")

    def _toggle_google(self, _):
        self._toggle_service("google")

    def _toggle_gemini(self, _):
        self._toggle_service("gemini")

    def _toggle_google_flow(self, _):
        self._toggle_service("google_flow")

    def _toggle_copilot(self, _):
        self._toggle_service("copilot")

    def _toggle_grok(self, _):
        self._toggle_service("grok")

    def _toggle_service(self, service):
        svc = list(self._state.get("services") or list(_SERVICES))
        if service in svc:
            svc.remove(service)
        else:
            svc.append(service)
        if not svc:
            # 不允许两个都关掉，回退保留刚才被关的
            svc = [service]
        self._state["services"] = svc
        _save_state(self._state)
        self._update_service_checks()
        # 立即用现有数据重画（隐藏/显示对应区块），不卡 UI；
        # 新启用的服务若有 ≤55s 的缓存就用，否则等下面后台拉
        self._render()
        # 后台异步刷新（如果新启用的服务无缓存，几秒后自动出现）
        self._kick_background_fetch()

    def _toggle_login_item(self, _):
        _set_login_item(not _login_item_enabled())
        self._update_login_item_check()

    def _update_login_item_check(self):
        lang = self._state["lang"]
        enabled = _login_item_enabled()
        suffix = " ✓" if enabled else ""
        self._login_item.title = _tr(lang, "开机自启", "Launch at Login") + suffix

    def _update_service_checks(self):
        lang = self._state["lang"]
        svc = self._state.get("services") or list(_SERVICES)
        self._svc_claude.title = ("✓ " if "claude" in svc else "  ") + "Claude Code"
        self._svc_codex.title  = ("✓ " if "codex"  in svc else "  ") + "CodeX"
        self._svc_deepseek.title = ("✓ " if "deepseek" in svc else "  ") + "DeepSeek"
        self._svc_venice.title = ("✓ " if "venice" in svc else "  ") + "Venice"
        self._svc_cloudflare.title = ("✓ " if "cloudflare" in svc else "  ") + "Cloudflare"
        self._svc_runninghub.title = ("✓ " if "runninghub" in svc else "  ") + "RunningHub"
        self._svc_google.title = ("✓ " if "google" in svc else "  ") + "Google"
        self._svc_gemini.title = ("✓ " if "gemini" in svc else "  ") + "Gemini App"
        if hasattr(self, "_svc_google_flow"):
            self._svc_google_flow.title = ("✓ " if "google_flow" in svc else "  ") + "Google Flow"
        self._svc_copilot.title = ("✓ " if "copilot" in svc else "  ") + "Copilot"
        self._svc_grok.title = ("✓ " if "grok" in svc else "  ") + "Grok"
        enabled = []
        if "claude" in svc:
            enabled.append("Claude Code")
        if "codex" in svc:
            enabled.append("CodeX")
        if "deepseek" in svc:
            enabled.append("DeepSeek")
        if "venice" in svc:
            enabled.append("Venice")
        if "cloudflare" in svc:
            enabled.append("Cloudflare")
        if "runninghub" in svc:
            enabled.append("RunningHub")
        if "google" in svc:
            enabled.append("Google")
        if "gemini" in svc:
            enabled.append("Gemini App")
        if "google_flow" in svc:
            enabled.append("Google Flow")
        if "copilot" in svc:
            enabled.append("Copilot")
        if "grok" in svc:
            enabled.append("Grok")
        summary = _tr(lang, "全部", "All") if len(svc) == len(_SERVICES) else ", ".join(enabled)
        self._svc_menu.title = _tr(lang, f"监控服务（{summary}）", f"Services ({summary})")

    # ── 立即刷新 ──────────────────────────────────────────────────────────────

    def _page_sync_help(self, _):
        webbrowser.open("http://127.0.0.1:17655/page-sync")

    def _import_page_reading(self, _):
        from ai_limit.page_readings import save
        raw = AppKit.NSPasteboard.generalPasteboard().stringForType_(AppKit.NSPasteboardTypeString)
        try:
            if not raw or len(raw) > 4096:
                raise ValueError("Expected a copied website reading")
            save(json.loads(str(raw)))
        except (ValueError, TypeError, KeyError, OSError):
            rumps.alert(_tr(self._state["lang"], "无法导入：请核对官网读数和账号", "Check the copied website reading and account"))
            return
        self._start_background_refresh(force_api_refresh=False)

    def _force_refresh(self, _):
        _clear_all_caches()
        # 后台拉，不卡 UI；新数据 ≤几秒内通过 _apply_pending 落到菜单上
        self._start_background_refresh(force_api_refresh=True)


if __name__ == "__main__":
    if not _acquire_single_instance():
        sys.exit(0)
    _ensure_login_item_on_first_run()
    AiLimitApp().run()

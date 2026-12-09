"""export-cookies: allowlists, atomic 0600 write, degraded-jar refusal, no secrets out."""

import http.cookiejar
import io
import json
import os
import pathlib
import stat
import tempfile
import time
import unittest
from contextlib import redirect_stdout
from unittest import mock

from ai_limit import cookie_export as ce

SECRET = "s3cr3t-VALUE-must-not-leak"
FUTURE = int(time.time()) + 86400 * 30


def _cookie(name, value=SECRET, domain=".youtube.com", http_only=False, expires=FUTURE, secure=True):
    return http.cookiejar.Cookie(
        0, name, value, None, False, domain, domain.startswith("."), domain.startswith("."),
        "/", True, secure, expires, False, None, None, {"HTTPOnly": ""} if http_only else {},
    )


GOOD_JAR = [
    _cookie("SID"), _cookie("__Secure-3PSID", http_only=True), _cookie("SAPISID"),
    _cookie("__Secure-3PAPISID"), _cookie("LOGIN_INFO", http_only=True), _cookie("PREF", expires=0),
    _cookie("NID", domain=".google.com"),            # other domain: dropped
    _cookie("evil", domain=".notyoutube.com"),       # LIKE match only: dropped
]


class CookieExportTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        base = pathlib.Path(self.tmp.name)
        self.secrets = base / "secrets"
        self.secrets.mkdir(mode=0o700)
        self.out = self.secrets / "youtube-cookies.txt"
        chrome = base / "Chrome"
        (chrome / "Profile 3" / "Network").mkdir(parents=True)
        (chrome / "Profile 3" / "Network" / "Cookies").write_bytes(b"")
        (chrome / "Profile 9" / "Network").mkdir(parents=True)
        (chrome / "Profile 9" / "Network" / "Cookies").write_bytes(b"")
        self.roots = {"Chrome": chrome}
        self.config = ce.ExportConfig(
            domains=["youtube.com"], profiles=["Profile 3"], output_dirs=[self.secrets],
            domain_rules=dict(ce.DEFAULT_DOMAIN_RULES),
            schedule={"enabled": False, "interval_hours": 6,
                      "jobs": [{"profile": "Profile 3", "domain": "youtube.com", "out": str(self.out)}]},
        )
        self.calls = []

    def tearDown(self):
        self.tmp.cleanup()

    def source(self, jar):
        def read(cookie_file, domain):
            self.calls.append((cookie_file, domain))
            return list(jar)
        return read

    def export(self, jar=GOOD_JAR, profile="Profile 3", domain="youtube.com", out=None):
        return ce.export_cookies(profile, domain, out or self.out, config=self.config,
                                 source=self.source(jar), roots=self.roots)

    # allowlists
    def test_refuses_domain_not_allowlisted_without_reading(self):
        r = self.export(domain="google.com")
        self.assertEqual((r["ok"], r["reason"], r["exit_code"]), (False, "domain_not_allowlisted", ce.EXIT_REFUSED))
        self.assertEqual(self.calls, [])

    def test_refuses_profile_not_allowlisted_without_reading(self):
        r = self.export(profile="Profile 9")
        self.assertEqual(r["reason"], "profile_not_allowlisted")
        self.assertEqual(self.calls, [])

    def test_refuses_output_outside_allowlisted_dir(self):
        other = pathlib.Path(self.tmp.name) / "elsewhere"
        other.mkdir(mode=0o700)
        r = self.export(out=other / "c.txt")
        self.assertEqual(r["reason"], "output_dir_not_allowlisted")
        traversal = self.secrets / ".." / "elsewhere" / "c.txt"
        self.assertEqual(self.export(out=traversal)["reason"], "output_dir_not_allowlisted")
        self.assertEqual(self.calls, [])

    def test_refuses_symlink_output_and_loose_dir(self):
        target = pathlib.Path(self.tmp.name) / "target.txt"
        target.write_text("x")
        link = self.secrets / "link.txt"
        link.symlink_to(target)
        self.assertEqual(self.export(out=link)["reason"], "output_is_symlink")
        os.chmod(self.secrets, 0o777)
        try:
            self.assertEqual(self.export()["reason"], "output_dir_group_or_world_writable")
        finally:
            os.chmod(self.secrets, 0o700)

    def test_default_config_has_no_profiles(self):
        cfg = ce.load_config(pathlib.Path(self.tmp.name) / "missing.json")
        self.assertEqual(cfg.domains, ["youtube.com"])
        self.assertEqual(cfg.profiles, [])
        self.assertFalse(cfg.schedule["enabled"])

    # write
    def test_writes_netscape_0600_atomically(self):
        r = self.export()
        self.assertTrue(r["ok"], r)
        self.assertEqual(r["cookie_count"], 6)
        self.assertEqual(stat.S_IMODE(self.out.stat().st_mode), 0o600)
        lines = self.out.read_text().splitlines()
        self.assertEqual(lines[0], "# Netscape HTTP Cookie File")
        rows = [l for l in lines if l and (not l.startswith("#") or l.startswith("#HttpOnly_"))]
        self.assertEqual(len(rows), 6)
        for row in rows:
            self.assertEqual(len(row.split("\t")), 7)
        self.assertTrue(any(l.startswith("#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t") for l in rows))
        self.assertFalse(any("google.com" in l for l in rows))
        self.assertEqual(sorted(p.name for p in self.secrets.iterdir()), ["youtube-cookies.txt"])

    def test_keeps_prev_and_leaves_no_temp(self):
        self.out.write_text("old jar\n")
        os.chmod(self.out, 0o644)
        r = self.export()
        self.assertTrue(r["ok"] and r["kept_prev"])
        prev = self.secrets / "youtube-cookies.txt.prev"
        self.assertEqual(prev.read_text(), "old jar\n")
        self.assertEqual(stat.S_IMODE(prev.stat().st_mode), 0o600)
        self.assertEqual(stat.S_IMODE(self.out.stat().st_mode), 0o600)
        self.assertEqual(sorted(p.name for p in self.secrets.iterdir()),
                         ["youtube-cookies.txt", "youtube-cookies.txt.prev"])

    def test_failed_rename_keeps_old_file_and_cleans_temp(self):
        self.out.write_text("old jar\n")
        with mock.patch.object(ce.os, "replace", side_effect=OSError("boom")):
            r = self.export()
        self.assertEqual((r["ok"], r["reason"]), (False, "write_failed_OSError"))
        self.assertEqual(self.out.read_text(), "old jar\n")
        self.assertFalse(any(p.name.endswith(".tmp") for p in self.secrets.iterdir()))

    # degraded jars
    def test_refuses_empty_jar_and_keeps_old_file(self):
        self.out.write_text("old jar\n")
        r = self.export(jar=[])
        self.assertEqual((r["reason"], r["exit_code"]), ("jar_empty", ce.EXIT_DEGRADED))
        self.assertEqual(self.out.read_text(), "old jar\n")

    def test_refuses_jar_without_auth_cookies(self):
        self.out.write_text("old jar\n")
        jar = [_cookie(n) for n in ("PREF", "VISITOR_INFO1_LIVE", "YSC", "GPS", "SAPISID")]
        r = self.export(jar=jar)
        self.assertEqual((r["reason"], r["auth_groups"]), ("jar_missing_auth_cookies", "1/2"))
        self.assertEqual(self.out.read_text(), "old jar\n")

    def test_expired_auth_cookies_count_as_missing(self):
        jar = [_cookie(c.name, expires=int(time.time()) - 10) if "SID" in c.name else c for c in GOOD_JAR]
        self.assertEqual(self.export(jar=jar)["reason"], "jar_missing_auth_cookies")
        self.assertFalse(self.out.exists())

    def test_source_error_maps_to_reason_code(self):
        def broken(_f, _d):
            raise Exception(f"Unable to get key for cookie decryption {SECRET}")
        r = ce.export_cookies("Profile 3", "youtube.com", self.out, config=self.config,
                              source=broken, roots=self.roots)
        self.assertEqual((r["reason"], r["exit_code"]), ("browser_key_unavailable", ce.EXIT_SOURCE))
        self.assertNotIn(SECRET, json.dumps(r))

    # no secrets
    def test_cli_output_and_log_carry_no_cookie_names_or_values(self):
        cfg_path = pathlib.Path(self.tmp.name) / "cfg.json"
        cfg_path.write_text(json.dumps({"profiles": ["Profile 3"], "output_dirs": [str(self.secrets)]}))
        log = pathlib.Path(self.tmp.name) / "log.jsonl"
        buf = io.StringIO()
        with mock.patch.object(ce, "browser_cookie_source", self.source(GOOD_JAR)), \
             mock.patch.object(ce, "CHROME_ROOTS", self.roots), \
             mock.patch.object(ce, "LOG_PATH", log), \
             redirect_stdout(buf):
            code = ce.main(["--config", str(cfg_path), "--profile", "Profile 3",
                            "--domain", "youtube.com", "--out", str(self.out)])
        self.assertEqual(code, 0)
        emitted = buf.getvalue() + log.read_text()
        self.assertTrue(json.loads(buf.getvalue())["ok"])
        for leak in (SECRET, "SAPISID", "LOGIN_INFO", "__Secure-3PSID"):
            self.assertNotIn(leak, emitted)

    # schedule
    def test_schedule_off_by_default_does_nothing(self):
        self.assertEqual(ce.run_scheduled(config=self.config, state_path=pathlib.Path(self.tmp.name) / "s.json",
                                          source=self.source(GOOD_JAR), roots=self.roots, log_path=None), [])
        self.assertEqual(self.calls, [])

    def test_schedule_runs_when_due_then_waits_interval(self):
        self.config.schedule["enabled"] = True
        state = pathlib.Path(self.tmp.name) / "s.json"
        kw = dict(config=self.config, state_path=state, source=self.source(GOOD_JAR), roots=self.roots, log_path=None)
        first = ce.run_scheduled(now=1_000_000.0, **kw)
        self.assertEqual([r["ok"] for r in first], [True])
        self.assertEqual(ce.run_scheduled(now=1_000_000.0 + 3600 * 5, **kw), [])
        self.assertEqual(len(ce.run_scheduled(now=1_000_000.0 + 3600 * 6 + 1, **kw)), 1)
        self.assertNotIn(SECRET, state.read_text())


if __name__ == "__main__":
    unittest.main()

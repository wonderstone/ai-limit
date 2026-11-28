"""Unit tests for fail-closed Apple Team code signing of ai-limit.app."""

from __future__ import annotations

import importlib.util
import pathlib
import plistlib
import tempfile
import types
import unittest


def _load_sign_app():
    path = pathlib.Path(__file__).resolve().parent / "menubar" / "sign_app.py"
    spec = importlib.util.spec_from_file_location("ai_limit_sign_app", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


sign_app = _load_sign_app()


class SignAppTests(unittest.TestCase):
    def test_designated_requirement_pins_bundle_id_and_team_ou(self):
        req = sign_app.designated_requirement("TEAM123456", "com.zhuchenxi.ai-limit")
        self.assertIn('identifier "com.zhuchenxi.ai-limit"', req)
        self.assertIn("anchor apple generic", req)
        self.assertIn('certificate leaf[subject.OU] = "TEAM123456"', req)
        with self.assertRaises(ValueError):
            sign_app.designated_requirement("bad-team")

    def test_detect_team_signing_identity_matches_subject_ou(self):
        sha1 = "A" * 40

        def runner(cmd, **_kw):
            if cmd[:2] == ["security", "find-identity"]:
                return types.SimpleNamespace(
                    returncode=0,
                    stdout=f'  1) {sha1} "Apple Development: dev@example.com (EXAMPLETEA)"\n',
                    stderr="",
                )
            if cmd[:2] == ["security", "find-certificate"]:
                return types.SimpleNamespace(
                    returncode=0,
                    stdout=f"SHA-1 hash: {sha1}\n-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----\n",
                    stderr="",
                )
            if cmd[:2] == ["openssl", "x509"]:
                return types.SimpleNamespace(
                    returncode=0,
                    stdout="subject=CN=Apple Development: dev@example.com (EXAMPLETEA), OU=TEAM123456\n",
                    stderr="",
                )
            raise AssertionError(f"unexpected cmd: {cmd}")

        found = sign_app.detect_team_signing_identity("TEAM123456", runner=runner)
        self.assertEqual(found["sha1"], sha1)
        self.assertEqual(found["team_id"], "TEAM123456")

    def test_sign_bundle_fails_closed_when_no_team_identity(self):
        with tempfile.TemporaryDirectory() as tmp:
            app = pathlib.Path(tmp) / "ai-limit.app"
            (app / "Contents").mkdir(parents=True)
            with (app / "Contents" / "Info.plist").open("wb") as fh:
                plistlib.dump({"CFBundleIdentifier": "com.zhuchenxi.ai-limit", "CFBundleExecutable": "ai-limit"}, fh)
            runner = lambda cmd, **_kw: types.SimpleNamespace(returncode=0, stdout="", stderr="")
            with self.assertRaises(sign_app.SigningError):
                sign_app.sign_bundle(app, team_id="TEAM123456", runner=runner)

    def test_sign_bundle_signs_inside_out_and_verifies_pinned_requirement(self):
        sha1 = "B" * 40
        calls = []

        with tempfile.TemporaryDirectory() as tmp:
            app = pathlib.Path(tmp) / "ai-limit.app"
            (app / "Contents" / "MacOS").mkdir(parents=True)
            (app / "Contents" / "Frameworks" / "Python.framework").mkdir(parents=True)
            with (app / "Contents" / "Info.plist").open("wb") as fh:
                plistlib.dump({"CFBundleIdentifier": "com.zhuchenxi.ai-limit", "CFBundleExecutable": "ai-limit"}, fh)
            (app / "Contents" / "MacOS" / "ai-limit").write_bytes(b"\xcf\xfa\xed\xfemain")
            nested_so = app / "Contents" / "Frameworks" / "Python.framework" / "libfoo.dylib"
            nested_so.write_bytes(b"\xcf\xfa\xed\xfeinner")
            (app / "Contents" / "Frameworks" / "notes.txt").write_text("not mach-o", encoding="utf-8")

            def runner(cmd, **_kw):
                calls.append(cmd)
                if cmd[:2] == ["security", "find-identity"]:
                    return types.SimpleNamespace(
                        returncode=0,
                        stdout=f'  1) {sha1} "Apple Development: dev@example.com (EXAMPLETEA)"\n',
                        stderr="",
                    )
                if cmd[:2] == ["security", "find-certificate"]:
                    return types.SimpleNamespace(
                        returncode=0,
                        stdout=f"SHA-1 hash: {sha1}\n-----BEGIN CERTIFICATE-----\nFAKE\n-----END CERTIFICATE-----\n",
                        stderr="",
                    )
                if cmd[:2] == ["openssl", "x509"]:
                    return types.SimpleNamespace(returncode=0, stdout="subject=OU=TEAM123456\n", stderr="")
                if cmd[:3] == ["codesign", "-d", "-r-"]:
                    return types.SimpleNamespace(
                        returncode=0,
                        stdout='designated => identifier "com.zhuchenxi.ai-limit" and anchor apple generic and certificate leaf[subject.OU] = TEAM123456\n',
                        stderr="",
                    )
                return types.SimpleNamespace(returncode=0, stdout="", stderr="")

            result = sign_app.sign_bundle(app, team_id="TEAM123456", runner=runner)
            self.assertEqual(result["nested_mach_o_count"], 1)
            self.assertEqual(result["nested_bundle_count"], 1)

            codesign_calls = [c for c in calls if c[0] == "codesign" and "--force" in c]
            self.assertEqual(len(codesign_calls), 3)
            self.assertTrue(codesign_calls[0][-1].endswith("libfoo.dylib"))
            self.assertNotIn("--requirements", codesign_calls[0])
            self.assertTrue(codesign_calls[1][-1].endswith("Python.framework"))
            self.assertNotIn("--requirements", codesign_calls[1])
            self.assertTrue(codesign_calls[2][-1].endswith("ai-limit.app"))
            self.assertIn("--requirements", codesign_calls[2])

    def test_verify_rejects_cdhash_requirement(self):
        def runner(cmd, **_kw):
            if cmd[:3] == ["codesign", "-d", "-r-"]:
                return types.SimpleNamespace(
                    returncode=0,
                    stdout='designated => cdhash H"deadbeef" and identifier "com.zhuchenxi.ai-limit"\n',
                    stderr="",
                )
            return types.SimpleNamespace(returncode=0, stdout="", stderr="")

        with self.assertRaises(sign_app.SigningError):
            sign_app.verify_signed_bundle(pathlib.Path("/tmp/ai-limit.app"), team_id="TEAM123456", runner=runner)


if __name__ == "__main__":
    unittest.main()

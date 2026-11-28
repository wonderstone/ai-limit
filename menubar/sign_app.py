#!/usr/bin/env python3
"""Fail-closed Apple Team code signing for menubar/dist/ai-limit.app.

Pins the Designated Requirement to Bundle ID + Apple WWDR anchor + Team OU so
macOS Keychain ACLs (such as Chrome Safe Storage granted to ai-limit.app) survive
future rebuilds and certificate renewals under the same Apple Team.
"""

from __future__ import annotations

import argparse
import os
import plistlib
import re
import subprocess
import sys
from pathlib import Path

BUNDLE_ID = "com.zhuchenxi.ai-limit"
DEFAULT_TEAM_ID = os.environ.get("AI_LIMIT_TEAM_ID", "N86HJH9M97")
SAFE_TEAM_ID_RE = re.compile(r"^[A-Z0-9]{10}$")
SAFE_BUNDLE_ID_RE = re.compile(r"^[A-Za-z0-9.-]+$")
MACH_O_MAGICS = {
    b"\xfe\xed\xfa\xce",
    b"\xfe\xed\xfa\xcf",
    b"\xce\xfa\xed\xfe",
    b"\xcf\xfa\xed\xfe",
    b"\xca\xfe\xba\xbe",
    b"\xbe\xba\xfe\xca",
}


class SigningError(RuntimeError):
    """Raised when required Apple Team signing or verification fails."""


def designated_requirement(team_id: str = DEFAULT_TEAM_ID, bundle_id: str = BUNDLE_ID) -> str:
    if not SAFE_TEAM_ID_RE.match(team_id):
        raise ValueError(f"Invalid Apple Team ID: {team_id!r}")
    if not SAFE_BUNDLE_ID_RE.match(bundle_id):
        raise ValueError(f"Invalid Bundle ID: {bundle_id!r}")
    return (
        f'designated => identifier "{bundle_id}" '
        f'and anchor apple generic '
        f'and certificate leaf[subject.OU] = "{team_id}"'
    )


def parse_find_identity_output(stdout: str) -> list[tuple[str, str]]:
    identities: list[tuple[str, str]] = []
    for line in stdout.splitlines():
        if "Apple Development:" not in line and "Developer ID Application:" not in line:
            continue
        match = re.search(r'\b([0-9A-Fa-f]{40})\b\s+"([^"]+)"', line)
        if match:
            identities.append((match.group(1).upper(), match.group(2)))
    return identities


def parse_certificates_by_sha1(stdout: str) -> dict[str, str]:
    certs: dict[str, str] = {}
    current_sha1: str | None = None
    in_pem = False
    pem_lines: list[str] = []
    for line in stdout.splitlines():
        sha_match = re.match(r"^SHA-1 hash:\s*([0-9A-Fa-f]{40})\s*$", line.strip())
        if sha_match:
            current_sha1 = sha_match.group(1).upper()
            in_pem = False
            pem_lines = []
            continue
        if line.strip() == "-----BEGIN CERTIFICATE-----":
            in_pem = True
            pem_lines = [line]
            continue
        if in_pem:
            pem_lines.append(line)
            if line.strip() == "-----END CERTIFICATE-----":
                if current_sha1:
                    certs[current_sha1] = "\n".join(pem_lines) + "\n"
                in_pem = False
                pem_lines = []
    return certs


def cert_subject_ou(pem: str, *, runner=subprocess.run) -> str | None:
    proc = runner(
        ["openssl", "x509", "-noout", "-subject"],
        input=pem,
        text=True,
        capture_output=True,
    )
    if proc.returncode != 0:
        return None
    match = re.search(r"\bOU\s*=\s*([A-Za-z0-9]+)\b", proc.stdout)
    return match.group(1) if match else None


def detect_team_signing_identity(team_id: str = DEFAULT_TEAM_ID, *, runner=subprocess.run) -> dict | None:
    if not SAFE_TEAM_ID_RE.match(team_id):
        raise ValueError(f"Invalid Apple Team ID: {team_id!r}")
    ident_proc = runner(
        ["security", "find-identity", "-v", "-p", "codesigning"],
        text=True,
        capture_output=True,
    )
    if ident_proc.returncode != 0:
        return None
    identities = parse_find_identity_output(ident_proc.stdout)
    if not identities:
        return None
    certs: dict[str, str] = {}
    for prefix in ("Apple Development", "Developer ID Application"):
        cert_proc = runner(
            ["security", "find-certificate", "-a", "-Z", "-c", prefix, "-p"],
            text=True,
            capture_output=True,
        )
        if cert_proc.returncode == 0 and cert_proc.stdout:
            certs.update(parse_certificates_by_sha1(cert_proc.stdout))
    for sha1, label in identities:
        pem = certs.get(sha1)
        if not pem:
            continue
        if cert_subject_ou(pem, runner=runner) == team_id:
            return {"sha1": sha1, "label": label, "team_id": team_id}
    return None


def is_mach_o(path: Path) -> bool:
    if path.is_symlink() or not path.is_file():
        return False
    try:
        with path.open("rb") as fh:
            return fh.read(4) in MACH_O_MAGICS
    except OSError:
        return False


def _bundle_metadata(app_path: Path) -> tuple[str, str]:
    info_path = app_path / "Contents" / "Info.plist"
    if not info_path.is_file():
        raise SigningError(f"Missing Info.plist: {info_path}")
    with info_path.open("rb") as fh:
        info = plistlib.load(fh)
    bundle_id = info.get("CFBundleIdentifier") or BUNDLE_ID
    executable = info.get("CFBundleExecutable") or "ai-limit"
    return str(bundle_id), str(executable)


def collect_nested_sign_targets(app_path: Path) -> tuple[list[Path], list[Path]]:
    """Return (mach_o_files, nested_bundles) in inside-out signing order."""
    _bundle_id, executable = _bundle_metadata(app_path)
    main_exec = (app_path / "Contents" / "MacOS" / executable).resolve()
    contents = app_path / "Contents"
    mach_o_files: list[Path] = []
    nested_bundles: list[Path] = []
    for root, dirs, files in os.walk(contents, followlinks=False):
        root_path = Path(root)
        for dname in dirs:
            dpath = root_path / dname
            if not dpath.is_symlink() and dname.endswith((".framework", ".app", ".xpc")):
                nested_bundles.append(dpath)
        for fname in files:
            fpath = root_path / fname
            if fpath.is_symlink():
                continue
            try:
                if fpath.resolve() == main_exec:
                    continue
            except OSError:
                continue
            if is_mach_o(fpath):
                mach_o_files.append(fpath)
    mach_o_files.sort(key=lambda p: (-len(p.parts), str(p)))
    nested_bundles.sort(key=lambda p: (-len(p.parts), str(p)))
    return mach_o_files, nested_bundles


def verify_signed_bundle(app_path: Path, *, team_id: str | None, bundle_id: str = BUNDLE_ID, runner=subprocess.run) -> str:
    ver = runner(
        ["codesign", "--verify", "--deep", "--strict", "--verbose=2", str(app_path)],
        text=True,
        capture_output=True,
    )
    if ver.returncode != 0:
        raise SigningError(f"codesign --verify failed:\n{ver.stderr or ver.stdout}")
    req = runner(
        ["codesign", "-d", "-r-", str(app_path)],
        text=True,
        capture_output=True,
    )
    if req.returncode != 0:
        raise SigningError(f"codesign -d -r- failed:\n{req.stderr or req.stdout}")
    combined = (req.stdout or "") + "\n" + (req.stderr or "")
    if team_id is not None:
        expected_tokens = (
            f'identifier "{bundle_id}"',
            "anchor apple generic",
        )
        missing = [tok for tok in expected_tokens if tok not in combined]
        ou_match = re.search(
            rf'certificate leaf\[subject\.OU\]\s*=\s*"?{re.escape(team_id)}"?(?:\s|$)',
            combined,
        )
        if not ou_match:
            missing.append(f"certificate leaf[subject.OU] = {team_id}")
        if missing or "cdhash" in combined:
            raise SigningError(
                f"Designated Requirement verification failed (missing={missing}, output={combined.strip()!r})"
            )
    return combined.strip()


def sign_bundle(
    app_path: Path,
    *,
    team_id: str = DEFAULT_TEAM_ID,
    allow_adhoc: bool = False,
    runner=subprocess.run,
) -> dict:
    app_path = app_path.resolve()
    if not app_path.is_dir() or app_path.suffix != ".app":
        raise SigningError(f"Expected a .app bundle directory: {app_path}")
    bundle_id, _executable = _bundle_metadata(app_path)

    if allow_adhoc:
        identity = "-"
        label = "adhoc"
        req_str = None
    else:
        detected = detect_team_signing_identity(team_id, runner=runner)
        if not detected:
            raise SigningError(
                f"No unlocked Apple signing identity found for Team OU {team_id}. "
                "Unlock the login keychain or pass --allow-adhoc explicitly."
            )
        identity = detected["sha1"]
        label = detected["label"]
        req_str = designated_requirement(team_id, bundle_id)

    mach_o_files, nested_bundles = collect_nested_sign_targets(app_path)
    for target in (*mach_o_files, *nested_bundles):
        proc = runner(
            ["codesign", "--force", "--sign", identity, "--timestamp=none", str(target)],
            text=True,
            capture_output=True,
        )
        if proc.returncode != 0:
            raise SigningError(f"codesign failed on {target}:\n{proc.stderr or proc.stdout}")

    cmd = ["codesign", "--force", "--sign", identity, "--timestamp=none"]
    if req_str is not None:
        cmd.extend(["--requirements", "=" + req_str])
    cmd.append(str(app_path))
    outer = runner(cmd, text=True, capture_output=True)
    if outer.returncode != 0:
        raise SigningError(f"codesign failed on {app_path}:\n{outer.stderr or outer.stdout}")

    requirement_output = verify_signed_bundle(
        app_path,
        team_id=None if allow_adhoc else team_id,
        bundle_id=bundle_id,
        runner=runner,
    )
    return {
        "app": str(app_path),
        "bundle_id": bundle_id,
        "identity": identity,
        "label": label,
        "team_id": None if allow_adhoc else team_id,
        "nested_mach_o_count": len(mach_o_files),
        "nested_bundle_count": len(nested_bundles),
        "requirement": requirement_output,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Sign ai-limit.app with pinned Apple Team Designated Requirement.")
    parser.add_argument("app", nargs="?", default=str(Path(__file__).resolve().parent / "dist" / "ai-limit.app"))
    parser.add_argument("--team-id", default=DEFAULT_TEAM_ID)
    parser.add_argument("--allow-adhoc", action="store_true", help="Explicitly allow ad-hoc signing (invalidates Keychain ACLs)")
    args = parser.parse_args(argv)
    try:
        result = sign_bundle(Path(args.app), team_id=args.team_id, allow_adhoc=args.allow_adhoc)
    except (SigningError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    print(
        f"signed {result['app']} ({result['label']}, nested_mach_o={result['nested_mach_o_count']}, "
        f"nested_bundles={result['nested_bundle_count']})"
    )
    print(result["requirement"])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

"""One short-lived loopback receiver per user-initiated Chrome refresh."""
from __future__ import annotations

import json
import re
import secrets
import subprocess
import time
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

from ai_limit import page_readings as pages

ORIGIN = "chrome-extension://hmhnhjcnnfnomamchipnpjlljiiekkkl"
CHROME = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"


def refresh(enabled):
    wanted = {}
    for provider in enabled:
        try:
            saved = pages.load(provider)
            if not saved:
                continue
            prior, binding = saved
            profile = binding[0]
            if provider == "openai":
                if not profile.startswith("Chrome/"):
                    continue
                profile = profile.removeprefix("Chrome/")
            if not re.fullmatch(r"Default|Profile [0-9]+", profile):
                continue
            wanted[provider] = (secrets.token_hex(16), profile, prior["account"])
        except (IndexError, KeyError, OSError, TypeError, ValueError):
            continue
    if not wanted:
        return {}
    outcome = dict.fromkeys(wanted, False)
    started = datetime.now(timezone.utc)

    class Receiver(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_POST(self):
            valid = (self.path == "/website-reading" and self.headers.get("Origin") == ORIGIN
                     and self.headers.get("Host") == "127.0.0.1:17656"
                     and self.headers.get_content_type() == "application/json")
            if not valid:
                self.send_error(403)
                return
            try:
                size = int(self.headers["Content-Length"])
                if not 0 < size <= 4096:
                    raise ValueError()
                msg = json.loads(self.rfile.read(size))
                row = pages.validate(msg["reading"])
                name = row["provider"]
                nonce, _, account = wanted[name]
                if (not secrets.compare_digest(nonce, msg["ticket"]) or row["account"] != account
                        or pages.instant(row["observed_at"]) < started):
                    raise ValueError()
                pages.save(row)
                del wanted[name]
                outcome[name] = True
            except (TypeError, ValueError, KeyError, OSError):
                self.send_error(400)
                return
            self.send_response(204)
            self.end_headers()

    try:
        with HTTPServer(("127.0.0.1", 17656), Receiver) as server:
            server.timeout = .5
            Receiver.timeout = 1
            deadline = time.monotonic() + 30
            procs = []
            for provider, (ticket, profile, _) in wanted.items():
                procs.append(subprocess.Popen([CHROME, "--profile-directory=" + profile,
                             pages.SOURCES[provider] + "#ai-limit-refresh=" + ticket],
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
            while wanted and time.monotonic() < deadline:
                server.handle_request()
            for proc in procs:
                proc.poll()
    except OSError:
        pass
    return outcome

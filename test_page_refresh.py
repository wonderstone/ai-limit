"""Only a fresh, account-matched response to this click can replace a reading."""
import json
import threading
import unittest
import urllib.error
import urllib.request
from datetime import datetime, timezone
from unittest.mock import patch
from ai_limit import page_refresh as sync


class ClickRefreshTests(unittest.TestCase):
    def test_only_matching_extension_request_replaces_prior_value(self):
        seen = []
        def chrome(argv, **kwargs):
            url = argv[-1]
            self.assertEqual(argv[1], "--profile-directory=Default")
            ticket = url.split("#ai-limit-refresh=")[1]
            def send():
                row = {"provider":"openai", "source":sync.pages.SOURCES["openai"], "format":sync.pages.FORMAT,
                       "account":"Org", "total":13.92, "currency":"USD", "observed_at":datetime.now(timezone.utc).isoformat()}
                for origin, token, account in (("https://example.test",ticket,"Org"),(sync.ORIGIN,"wrong","Org"),
                                               (sync.ORIGIN,ticket,"Other"),(sync.ORIGIN,ticket,"Org")):
                    body=json.dumps({"ticket":token,"reading":dict(row, account=account)}).encode()
                    req=urllib.request.Request("http://127.0.0.1:17656/website-reading",data=body,
                                               headers={"Origin":origin,"Content-Type":"application/json"})
                    try:
                        with urllib.request.urlopen(req, timeout=2) as response:
                            seen.append(response.status)
                    except urllib.error.HTTPError as exc:
                        seen.append(exc.code)
            thread=threading.Thread(target=send)
            thread.start()
            self.addCleanup(thread.join, 5)
            return unittest.mock.Mock()
        with patch.object(sync.pages,"load",return_value=({"account":"Org"},["Chrome/Default","org","Org"])), \
             patch.object(sync.pages,"save") as save, patch.object(sync.subprocess,"Popen",side_effect=chrome):
            self.assertEqual(sync.refresh(["openai"]), {"openai": True})
        self.doCleanups()
        self.assertEqual(seen, [403,400,400,204])
        self.assertEqual(save.call_count,1)

"""python3 -m unittest, from this folder."""

import json
import os
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

import letme


class Stub(BaseHTTPRequestHandler):
    """letme.dev as it answers, busy for the first request to /."""

    def log_message(self, *a):
        pass

    def say(self, code, body, **headers):
        raw = body if isinstance(body, bytes) else json.dumps(body).encode()
        self.send_response(code)
        for k, v in headers.items():
            self.send_header(k.replace("_", "-"), v)
        self.send_header("Signature", "letme=:c2ln:")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        if self.path == "/exa-mcp":
            return self.say(200, {"tool": {"slug": "exa-mcp", "endpoint": "https://mcp.exa.ai/mcp"}})
        if self.path == "/down":
            return self.say(503, {"error": "starting", "detail": "an hour"}, Retry_After="3600")
        self.say(502, b"<h1>Bad gateway</h1>")

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/" and self.server.busy:
            self.server.busy = False
            return self.say(429, {"error": "rate_limited", "detail": "slow down"}, Retry_After="0")
        self.server.sent.append(body)
        if self.path == "/report":
            return self.say(202, {"ok": True, "counted": True, "confirmed": True})
        if body.get("job") == "zzzz":
            return self.say(404, {"error": "not_found", "detail": "no such job"})
        self.say(200, {"capability": "messaging.sms", "pick": {"slug": "twilio", "endpoint": "https://api.twilio.com"}, "why": "because", "reportToken": "tok"})


class LetmeTest(unittest.TestCase):
    def setUp(self):
        self.srv = HTTPServer(("127.0.0.1", 0), Stub)
        self.srv.busy, self.srv.sent = True, []
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()
        self.addCleanup(self.srv.server_close)
        self.addCleanup(self.srv.shutdown)
        self.log = os.path.join(tempfile.mkdtemp(), "letme.jsonl")
        self.c = letme.Client("http://127.0.0.1:%d/" % self.srv.server_port, log=self.log)

    def test_pick_report_about(self):
        a = self.c.pick("send an sms", keyless=True, min_grade="BB", not_=["bird"], x402=True, max=None)
        self.assertEqual(a["pick"]["slug"], "twilio")
        self.assertEqual(self.srv.sent[0], {"job": "send an sms", "keyless": True, "minGrade": "BB", "not": ["bird"], "x402": "yes"})
        self.assertTrue(self.c.report(a, ok=True, status=200, ms=1500)["confirmed"])
        self.assertEqual(self.srv.sent[1], {"tool": "twilio", "ok": True, "token": "tok", "status": 200, "ms": 1500, "capability": "messaging.sms"})
        self.assertTrue(self.c.about("exa-mcp")["tool"]["endpoint"])
        with open(self.log, encoding="utf-8") as f:
            lines = [json.loads(x) for x in f]
        self.assertEqual([x["slug"] for x in lines], ["twilio", "exa-mcp"])
        self.assertEqual(lines[0]["asked"], "send an sms")
        self.assertTrue(lines[0]["signature"])

    def test_what_goes_wrong(self):
        with self.assertRaises(letme.LetmeError) as e:
            self.c.pick("zzzz")
        self.assertEqual((e.exception.code, e.exception.status), ("not_found", 404))
        with self.assertRaises(letme.LetmeError) as e:
            self.c.about("down")  # an hour's Retry-After isn't slept through
        self.assertEqual(e.exception.code, "starting")
        with self.assertRaises(letme.LetmeError) as e:
            self.c.about("html")
        self.assertEqual(e.exception.code, "http_502")


if __name__ == "__main__":
    unittest.main()

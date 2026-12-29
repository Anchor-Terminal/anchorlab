"""letme picks the best tool for a job by Anchor Terminal's published grades, and says how to call it.

One file, Python 3.9 or newer, nothing to install. No key and no account.

    import letme

    a = letme.pick("send an sms", keyless=True)
    print(a["pick"]["slug"], a["pick"].get("endpoint"), a["why"])
    letme.report(a, ok=True, status=200)      # after you've called it

Keep a record of every pick on your side, with letme's signature on each, by naming a file:

    lm = letme.Client(log="letme.jsonl")
    lm.pick("transcribe a phone call")

What an answer holds: https://letme.dev/llms.txt. Newest version: https://letme.dev/sdk/letme.py
Tests: https://github.com/Anchor-Terminal/anchorlab/tree/main/clients/letme

SPDX-License-Identifier: MIT
Copyright 2026 Long Lunch Labs Limited
"""

import json
import time
import urllib.error
import urllib.parse
import urllib.request

__version__ = "1.0.0"
__all__ = ["Client", "LetmeError", "pick", "about", "report"]

LONGEST_WAIT = 60  # seconds: a longer Retry-After is raised, not slept through


class LetmeError(Exception):
    """An answer that isn't a pick. code is letme's (https://letme.dev/errors.json)."""

    def __init__(self, status, code, detail, answer=None):
        super().__init__("%s (%s): %s" % (code, status, detail))
        self.status, self.code, self.detail, self.answer = status, code, detail, answer or {}


class Client:
    def __init__(self, base="https://letme.dev", log=None, timeout=20, agent=None):
        self.base = base.rstrip("/")
        self.log = log
        self.timeout = timeout
        self.agent = ((agent + " ") if agent else "") + "letme-python/" + __version__

    def pick(self, job, **filters):
        """The best tool for a job in words ("send an sms") or a capability id ("web.search").

        Filters, all optional: where, kind, auth, pricing, not_ (lists), keyless, x402, account
        (True), max (dollars), min_grade ("BB"), n (alternatives), weights ({"security": 2}),
        fields (["pick.slug", "why"]). pick is None when nothing fits them.
        """
        names = {"min_grade": "minGrade", "not_": "not"}
        body = {"job": job}
        for k, v in filters.items():
            if v is None:
                continue
            if k == "x402":
                v = "yes" if v else "no"
            body[names.get(k, k)] = v
        return self._ask("POST", "/", body, job)

    def about(self, slug):
        """One listing and how to call it, by its slug ("exa-mcp")."""
        return self._ask("GET", "/" + urllib.parse.quote(slug, safe=""), None, slug)

    def report(self, answer, ok, status=None, ms=None):
        """Say how a call to a pick went. answer is what pick gave back."""
        body = {"tool": answer["pick"]["slug"], "ok": bool(ok), "token": answer.get("reportToken", "")}
        for k, v in (("status", status), ("ms", ms), ("capability", answer.get("capability"))):
            if v is not None:
                body[k] = v
        return self._ask("POST", "/report", body, None)

    def _ask(self, method, path, body, asked):
        data = None if body is None else json.dumps(body).encode()
        for attempt in (0, 1):
            req = urllib.request.Request(self.base + path, data=data, method=method)
            req.add_header("Accept", "application/json")
            req.add_header("User-Agent", self.agent)
            if data is not None:
                req.add_header("Content-Type", "application/json")
            began = time.time()
            try:
                with urllib.request.urlopen(req, timeout=self.timeout) as r:
                    status, headers, raw = r.status, r.headers, r.read()
            except urllib.error.HTTPError as e:
                status, headers, raw = e.code, e.headers, e.read()
            wait = _wait(headers)
            if status in (429, 503) and attempt == 0 and wait <= LONGEST_WAIT:
                time.sleep(wait)
                continue
            break
        try:
            answer = json.loads(raw)
        except ValueError:
            answer = None
        if not isinstance(answer, dict):
            answer = {"error": "http_%d" % status, "detail": raw[:200].decode("utf-8", "replace")}
        if asked is not None:
            self._keep(asked, body, status, answer, headers, began)
        if status >= 400:
            raise LetmeError(status, answer.get("error", "http_%d" % status), answer.get("detail", ""), answer)
        return answer

    def _keep(self, asked, body, status, answer, headers, began):
        if not self.log:
            return
        tool = answer.get("pick") or answer.get("tool") or {}
        line = {
            "at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(began)),
            "asked": asked,
            "status": status,
            "ms": int((time.time() - began) * 1000),
            "slug": tool.get("slug"),
            "endpoint": tool.get("endpoint"),
            "why": answer.get("why"),
            "error": answer.get("error"),
            "filters": {k: v for k, v in (body or {}).items() if k != "job"},
            "digest": headers.get("Content-Digest"),
            "signatureInput": headers.get("Signature-Input"),
            "signature": headers.get("Signature"),
        }
        with open(self.log, "a", encoding="utf-8") as f:
            f.write(json.dumps({k: v for k, v in line.items() if v not in (None, {})}, ensure_ascii=False) + "\n")


def _wait(headers):
    try:
        return max(0, int(headers.get("Retry-After") or 1))
    except ValueError:
        return 1


_default = Client()
pick, about, report = _default.pick, _default.about, _default.report

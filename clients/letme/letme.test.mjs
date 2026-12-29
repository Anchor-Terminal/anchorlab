// node --test, from this folder.
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { test } from "node:test";
import { Letme, LetmeError } from "./letme.mjs";

/** letme.dev as it answers, busy for the first request to /. */
async function stub(t) {
  const sent = [];
  let busy = true;
  const srv = createServer(async (req, res) => {
    let raw = "";
    for await (const c of req) raw += c;
    const body = raw ? JSON.parse(raw) : undefined;
    const say = (code, v, headers = {}) => { res.writeHead(code, { Signature: "letme=:c2ln:", ...headers }); res.end(typeof v === "string" ? v : JSON.stringify(v)); };
    if (req.url === "/" && busy) { busy = false; return say(429, { error: "rate_limited", detail: "slow down" }, { "Retry-After": "0" }); }
    if (body) sent.push(body);
    if (req.url === "/report") return say(202, { ok: true, counted: true, confirmed: true });
    if (req.url === "/exa-mcp") return say(200, { tool: { slug: "exa-mcp", endpoint: "https://mcp.exa.ai/mcp" } });
    if (req.url === "/down") return say(503, { error: "starting", detail: "an hour" }, { "Retry-After": "3600" });
    if (req.url === "/html") return say(502, "<h1>Bad gateway</h1>");
    if (body.job === "zzzz") return say(404, { error: "not_found", detail: "no such job" });
    say(200, { capability: "messaging.sms", pick: { slug: "twilio", endpoint: "https://api.twilio.com" }, why: "because", reportToken: "tok" });
  });
  await new Promise((up) => srv.listen(0, "127.0.0.1", up));
  t.after(() => { srv.closeAllConnections(); srv.close(); });
  return { base: "http://127.0.0.1:" + srv.address().port + "/", sent };
}

test("pick, report and about, after a busy answer", async (t) => {
  const { base, sent } = await stub(t), log = [];
  const lm = new Letme({ base, log: (l) => log.push(l) });
  const a = await lm.pick("send an sms", { keyless: true, minGrade: "BB", x402: true });
  assert.equal(a.pick.slug, "twilio");
  assert.deepEqual(sent[0], { job: "send an sms", keyless: true, minGrade: "BB", x402: "yes" });
  assert.equal((await lm.report(a, { ok: true, status: 200, ms: 1500 })).confirmed, true);
  assert.deepEqual(sent[1], { tool: "twilio", token: "tok", capability: "messaging.sms", ok: true, status: 200, ms: 1500 });
  assert.ok((await lm.about("exa-mcp")).tool.endpoint);
  assert.deepEqual(log.map((l) => l.slug), ["twilio", "exa-mcp"]);
  assert.ok(log[0].signature && log[0].asked === "send an sms");
});

test("what goes wrong", async (t) => {
  const { base } = await stub(t), lm = new Letme({ base });
  const fails = (p, code) => assert.rejects(p, (e) => e instanceof LetmeError && e.code === code);
  await fails(lm.pick("zzzz"), "not_found");
  await fails(lm.about("down"), "starting"); // an hour's Retry-After isn't waited through
  await fails(lm.about("html"), "http_502");
});

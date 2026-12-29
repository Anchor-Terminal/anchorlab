/**
 * letme picks the best tool for a job by Anchor Terminal's published grades, and says how to call it.
 *
 * One file, nothing to install: Node 18 or newer, Deno, Bun or a browser. No key and no account.
 *
 *   import { Letme } from "./letme.mjs";
 *   const lm = new Letme();
 *   const a = await lm.pick("send an sms", { keyless: true });
 *   console.log(a.pick.slug, a.pick.endpoint, a.why);
 *   await lm.report(a, { ok: true, status: 200 }); // after you've called it
 *
 * Keep a record of every pick on your side, with letme's signature on each, by passing a log:
 *
 *   import { appendFile } from "node:fs/promises";
 *   const lm = new Letme({ log: (line) => appendFile("letme.jsonl", JSON.stringify(line) + "\n") });
 *
 * What an answer holds: https://letme.dev/llms.txt. Newest version: https://letme.dev/sdk/letme.mjs
 * Tests: https://github.com/Anchor-Terminal/anchorlab/tree/main/clients/letme
 *
 * SPDX-License-Identifier: MIT
 * Copyright 2026 Long Lunch Labs Limited
 */

export const version = "1.0.0";

const longestWait = 60; // seconds: a longer Retry-After is thrown, not waited through

/** An answer that isn't a pick. code is letme's (https://letme.dev/errors.json). */
export class LetmeError extends Error {
  constructor(status, code, detail, answer) {
    super(code + " (" + status + "): " + detail);
    this.name = "LetmeError";
    this.status = status;
    this.code = code;
    this.detail = detail;
    this.answer = answer;
  }
}

/**
 * @typedef {object} Filters
 * @property {string[]} [where] hosted, local, both, library, spec
 * @property {string[]} [kind]
 * @property {string[]} [auth]
 * @property {string[]} [pricing]
 * @property {string[]} [not] slugs to leave out, to fall back after a failure
 * @property {boolean} [keyless] usable with no key of your own
 * @property {boolean} [x402]
 * @property {boolean} [account] you already have an account or a contract
 * @property {number} [max] the lead unit price in dollars, at most
 * @property {string} [minGrade] this grade or better
 * @property {number} [n] how many alternatives
 * @property {Record<string, number>} [weights] your priorities by benchmark category
 * @property {string[]} [fields] only these parts of the answer
 */

export class Letme {
  /** @param {{ base?: string, log?: (line: object) => unknown, timeout?: number, fetch?: typeof fetch }} [o] */
  constructor(o = {}) {
    this.base = (o.base || "https://letme.dev").replace(/\/+$/, "");
    this.log = o.log;
    this.timeout = o.timeout || 20000;
    this.fetch = o.fetch || ((...a) => globalThis.fetch(...a));
  }

  /**
   * The best tool for a job in words ("send an sms") or a capability id ("web.search"). pick is null
   * when nothing fits the filters.
   * @param {string} job
   * @param {Filters} [filters]
   */
  pick(job, filters = {}) {
    const body = { job, ...filters };
    if (typeof body.x402 === "boolean") body.x402 = body.x402 ? "yes" : "no";
    return this.#ask("POST", "/", body, job);
  }

  /** One listing and how to call it, by its slug ("exa-mcp"). @param {string} slug */
  about(slug) {
    return this.#ask("GET", "/" + encodeURIComponent(slug), undefined, slug);
  }

  /**
   * Say how a call to a pick went. answer is what pick gave back.
   * @param {any} answer
   * @param {{ ok: boolean, status?: number, ms?: number }} how
   */
  report(answer, how) {
    return this.#ask("POST", "/report", { tool: answer.pick.slug, token: answer.reportToken || "", capability: answer.capability, ...how });
  }

  async #ask(method, path, body, asked) {
    let r, text, began;
    for (let attempt = 0; ; attempt++) {
      began = Date.now();
      const headers = { Accept: "application/json" };
      if (body) headers["Content-Type"] = "application/json";
      if (typeof window === "undefined") headers["User-Agent"] = "letme-js/" + version;
      r = await this.fetch(this.base + path, { method, headers, body: body && JSON.stringify(body), signal: AbortSignal.timeout(this.timeout) });
      text = await r.text();
      const wait = Math.max(0, parseInt(r.headers.get("Retry-After") || "1", 10) || 0);
      if ((r.status !== 429 && r.status !== 503) || attempt > 0 || wait > longestWait) break;
      await new Promise((done) => setTimeout(done, wait * 1000));
    }
    let answer = null;
    try { answer = JSON.parse(text); } catch { /* not letme's own answer: said below */ }
    if (answer === null || typeof answer !== "object") answer = { error: "http_" + r.status, detail: text.slice(0, 200) };
    if (this.log && asked !== undefined) {
      const tool = answer.pick || answer.tool || {}, { job, ...filters } = body || {};
      await this.log({
        at: new Date(began).toISOString(), asked, status: r.status, ms: Date.now() - began, slug: tool.slug, endpoint: tool.endpoint, why: answer.why, error: answer.error, filters,
        digest: r.headers.get("Content-Digest") || undefined, signatureInput: r.headers.get("Signature-Input") || undefined, signature: r.headers.get("Signature") || undefined,
      });
    }
    if (!r.ok) throw new LetmeError(r.status, answer.error || "http_" + r.status, answer.detail || "", answer);
    return answer;
  }
}

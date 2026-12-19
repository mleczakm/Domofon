// node --test cloudflare/email-worker/index.test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import { sign, deliver } from "./src/index.js";

test("signature matches the Go side (HMAC-SHA256 of ts.body)", async () => {
  const body = new TextEncoder().encode("From: a@b.c\r\n\r\nzażółć");
  const want = createHmac("sha256", "secret").update("123.").update(body).digest("hex");
  assert.equal(await sign("secret", "123", body), want);
});

test("deliver stops retrying on a permanent 4xx", async () => {
  let calls = 0;
  const res = await deliver({ WEBHOOK_URL: "https://x/hooks/email", WEBHOOK_SECRET: "s" }, "a@b", "c@d", new Uint8Array([1]),
    async () => { calls++; return new Response("bad", { status: 401 }); });
  assert.equal(res.ok, false);
  assert.equal(calls, 1);
});

test("deliver succeeds after a transient error", async () => {
  let calls = 0;
  const res = await deliver({ WEBHOOK_URL: "https://x/hooks/email", WEBHOOK_SECRET: "s" }, "a@b", "c@d", new Uint8Array([1]),
    async () => { calls++; return calls === 1 ? new Response("down", { status: 502 }) : new Response("{}", { status: 200 }); });
  assert.equal(res.ok, true);
  assert.equal(calls, 2);
});

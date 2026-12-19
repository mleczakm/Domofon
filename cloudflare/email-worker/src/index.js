// Domofon Email Worker: Cloudflare Email Routing hands e-mail sent to
// sprawy@domofon.mleczki.pl to this Worker, which posts the raw message to
// the app's webhook, signed with HMAC-SHA256 over "<unix time>.<raw body>".
// When the app cannot take it, the e-mail is forwarded to FALLBACK_ADDRESS so it is never lost.
// Deployed with its settings and secrets by ansible/tasks/email_worker.yml.

const encoder = new TextEncoder();

function hex(buf) {
  return [...new Uint8Array(buf)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

export async function sign(secret, ts, body) {
  const key = await crypto.subtle.importKey("raw", encoder.encode(secret), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  const prefix = encoder.encode(ts + ".");
  const data = new Uint8Array(prefix.length + body.length);
  data.set(prefix, 0);
  data.set(body, prefix.length);
  return hex(await crypto.subtle.sign("HMAC", key, data));
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

export async function deliver(env, from, to, raw, fetchImpl = fetch) {
  let lastError = "";
  for (let attempt = 0; attempt < 3; attempt++) {
    const ts = Math.floor(Date.now() / 1000).toString();
    try {
      const res = await fetchImpl(env.WEBHOOK_URL, {
        method: "POST",
        headers: {
          "Content-Type": "message/rfc822",
          "X-Domofon-Timestamp": ts,
          "X-Domofon-Signature": await sign(env.WEBHOOK_SECRET, ts, raw),
          "X-Envelope-From": from,
          "X-Envelope-To": to,
        },
        body: raw,
      });
      if (res.ok) return { ok: true };
      lastError = `HTTP ${res.status}`;
      // 4xx other than 408/429 will not get better on retry
      if (res.status >= 400 && res.status < 500 && res.status !== 408 && res.status !== 429) break;
    } catch (e) {
      lastError = String(e);
    }
    await sleep(500 * (attempt + 1));
  }
  return { ok: false, error: lastError };
}

export default {
  async email(message, env) {
    const raw = new Uint8Array(await new Response(message.raw).arrayBuffer());
    const result = await deliver(env, message.from, message.to, raw);
    if (result.ok) return;
    console.error("webhook failed", message.to, result.error);
    if (env.FALLBACK_ADDRESS) {
      await message.forward(env.FALLBACK_ADDRESS);
    } else {
      message.setReject("Temporary problem, please try again later");
    }
  },
};

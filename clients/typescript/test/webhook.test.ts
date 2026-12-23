// SPDX-License-Identifier: Apache-2.0

import { spawnSync } from "node:child_process";
import { createHmac, randomBytes } from "node:crypto";
import { describe, expect, it } from "vitest";

import { verifyWebhook, WebhookVerificationError } from "../src/node.js";

// The example of the Standard Webhooks reference libraries' own tests, which the
// server's signing code is also held to: a secret, an id, a timestamp, a body
// and the signature every implementation computes for them.
const SECRET = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw";
const ID = "msg_p5jXN8AQM9LWM0D4loKWxJek";
const TIMESTAMP = 1614265330;
const BODY = '{"test": 2432232314}';
const SIGNATURE = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=";

const headers = (signature = SIGNATURE, id = ID, timestamp: number | string = TIMESTAMP) => ({
  "webhook-id": id,
  "webhook-timestamp": String(timestamp),
  "webhook-signature": signature,
});

describe("verifyWebhook", () => {
  it("accepts the scheme's example, as text or bytes", () => {
    verifyWebhook(SECRET, headers(), BODY, { now: TIMESTAMP });
    verifyWebhook(SECRET, headers(), Buffer.from(BODY), { now: TIMESTAMP });
  });

  it("matches header names without regard to case, in an object or a Headers", () => {
    const titled = Object.fromEntries(Object.entries(headers()).map(([k, v]) => [k.toUpperCase(), v]));
    verifyWebhook(SECRET, titled, BODY, { now: TIMESTAMP });
    verifyWebhook(SECRET, new Headers(headers()), BODY, { now: TIMESTAMP });
  });

  it("accepts either signature of a rotation", () => {
    const other = `v1,${Buffer.alloc(32, "x").toString("base64")}`;
    verifyWebhook(SECRET, headers(`${other} ${SIGNATURE}`), BODY, { now: TIMESTAMP });
    verifyWebhook(SECRET, headers(`${SIGNATURE} ${other}`), BODY, { now: TIMESTAMP });
  });

  it("takes a secret without its prefix", () => {
    verifyWebhook(SECRET.slice("whsec_".length), headers(), BODY, { now: TIMESTAMP });
  });

  const changed: [string, () => void][] = [
    ["a body that differs by a byte", () => verifyWebhook(SECRET, headers(), `${BODY} `, { now: TIMESTAMP })],
    ["another id", () => verifyWebhook(SECRET, headers(SIGNATURE, "msg_other"), BODY, { now: TIMESTAMP })],
    ["another timestamp", () => verifyWebhook(SECRET, headers(SIGNATURE, ID, TIMESTAMP + 1), BODY, { now: TIMESTAMP })],
    ["a short signature", () => verifyWebhook(SECRET, headers("v1,AAAA"), BODY, { now: TIMESTAMP })],
    ["another version", () => verifyWebhook(SECRET, headers(`v2,${SIGNATURE.split(",")[1]}`), BODY, { now: TIMESTAMP })],
    ["no signature value", () => verifyWebhook(SECRET, headers(""), BODY, { now: TIMESTAMP })],
    ["a signature without its version", () => verifyWebhook(SECRET, headers(SIGNATURE.split(",")[1]), BODY, { now: TIMESTAMP })],
    ["a signature with stray characters", () => verifyWebhook(SECRET, headers(`${SIGNATURE}!!`), BODY, { now: TIMESTAMP })],
    [
      "another secret",
      () => verifyWebhook(`whsec_${randomBytes(32).toString("base64")}`, headers(), BODY, { now: TIMESTAMP }),
    ],
  ];
  for (const [name, call] of changed) {
    it(`refuses ${name}`, () => {
      expect(call).toThrow(WebhookVerificationError);
    });
  }

  for (const missing of ["webhook-id", "webhook-timestamp", "webhook-signature"]) {
    it(`refuses a delivery without ${missing}`, () => {
      const h: Record<string, string> = headers();
      delete h[missing];
      expect(() => verifyWebhook(SECRET, h, BODY, { now: TIMESTAMP })).toThrow(missing);
    });
  }

  for (const stamp of ["", "abc", "-1", "1.5", "1e9", "9".repeat(40)]) {
    it(`refuses the timestamp ${JSON.stringify(stamp)}`, () => {
      expect(() => verifyWebhook(SECRET, headers(SIGNATURE, ID, stamp), BODY, { now: TIMESTAMP })).toThrow(WebhookVerificationError);
    });
  }

  it("requires the timestamp to be near the clock", () => {
    verifyWebhook(SECRET, headers(), BODY, { now: TIMESTAMP + 300 });
    verifyWebhook(SECRET, headers(), BODY, { now: TIMESTAMP - 300 });
    expect(() => verifyWebhook(SECRET, headers(), BODY, { now: TIMESTAMP + 301 })).toThrow("timestamp");
    expect(() => verifyWebhook(SECRET, headers(), BODY, { now: TIMESTAMP - 301 })).toThrow("timestamp");
    verifyWebhook(SECRET, headers(), BODY, { now: TIMESTAMP + 3600, toleranceSeconds: 7200 });
  });

  for (const secret of ["", "whsec_", "whsec_not base64!", "plain"]) {
    it(`calls the secret ${JSON.stringify(secret)} the caller's mistake, not a failed delivery`, () => {
      let thrown: unknown;
      try {
        verifyWebhook(secret, headers(), BODY, { now: TIMESTAMP });
      } catch (err) {
        thrown = err;
      }
      expect(thrown).toBeInstanceOf(TypeError);
      expect(thrown).not.toBeInstanceOf(WebhookVerificationError);
      expect(String((thrown as Error).message)).not.toContain("not base64");
    });
  }

  // The reference library for Python signs what this must verify; it is the
  // outside check and runs only when an interpreter that has it is named.
  const python = process.env.NOPACS_CHECK_WEBHOOK_PYTHON;
  it.skipIf(!python)("verifies what the reference library signs", () => {
    const now = 1_800_000_000;
    for (const size of [24, 32, 64]) {
      const key = randomBytes(size);
      const secret = `whsec_${key.toString("base64")}`;
      const body = randomBytes(40).toString("hex");
      const done = spawnSync(
        python!,
        [
          "-c",
          "import sys,datetime;from standardwebhooks.webhooks import Webhook;" +
            "print(Webhook(sys.argv[1]).sign('msg_x',datetime.datetime.fromtimestamp(int(sys.argv[3]),datetime.timezone.utc),sys.argv[2]))",
          secret,
          body,
          String(now),
        ],
        { encoding: "utf8" },
      );
      expect(done.status, done.stderr).toBe(0);
      const theirs = done.stdout.trim();
      verifyWebhook(secret, headers(theirs, "msg_x", now), body, { now });
      const mine = createHmac("sha256", key).update(`msg_x.${now}.${body}`).digest("base64");
      expect(theirs).toBe(`v1,${mine}`);
    }
  });
});

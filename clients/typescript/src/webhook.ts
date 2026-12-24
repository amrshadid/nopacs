// SPDX-License-Identifier: Apache-2.0

import { createHmac, timingSafeEqual } from "node:crypto";

/** The seconds a delivery's timestamp may differ from the clock, either way, unless the caller says otherwise. */
export const DEFAULT_WEBHOOK_TOLERANCE_SECONDS = 300;

/**
 * A delivery that cannot be trusted: answer it with a 4xx and do not act on
 * it. The message says which check failed and never repeats the secret or the
 * signatures.
 */
export class WebhookVerificationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "WebhookVerificationError";
  }
}

/** The request headers of a delivery: a `Headers`, or the plain object Node's `http` gives. */
export type WebhookHeaders = Headers | Record<string, string | string[] | undefined>;

/** Options of {@link verifyWebhook}. */
export interface VerifyWebhookOptions {
  /** Seconds the timestamp may differ from the clock, either way; 300 when absent. */
  toleranceSeconds?: number;
  /** The time to compare with, in Unix seconds; the clock when absent. */
  now?: number;
}

function header(headers: WebhookHeaders, name: string): string | undefined {
  if (headers instanceof Headers) return headers.get(name) ?? undefined;
  for (const [k, v] of Object.entries(headers)) {
    if (k.toLowerCase() === name) return Array.isArray(v) ? v.join(" ") : v;
  }
  return undefined;
}

/**
 * Checks one webhook delivery's signature and age (Standard Webhooks) and
 * returns when it is good.
 *
 * The signature is `v1,` and the base64 of HMAC-SHA256, keyed with the
 * secret's bytes, over `<webhook-id>.<webhook-timestamp>.<body>`, with the
 * body exactly as received: do not parse and re-encode it first. During a
 * secret's rotation a delivery carries two signatures separated by a space,
 * and either one verifies.
 *
 * @param secret The webhook's secret as the server showed it, `whsec_` and
 *   standard base64 (the prefix may be left off).
 * @param headers The request's headers; names are matched without regard to case.
 * @param body The request body's exact bytes (a string is taken as UTF-8).
 * @throws {@link WebhookVerificationError} a header is missing or malformed,
 *   the timestamp is outside the tolerance, or no signature matches.
 * @throws `TypeError` the secret is not `whsec_` and base64: a mistake of the
 *   caller's, not of the delivery.
 */
export function verifyWebhook(
  secret: string,
  headers: WebhookHeaders,
  body: Uint8Array | string,
  options: VerifyWebhookOptions = {},
): void {
  const text = secret.startsWith("whsec_") ? secret.slice("whsec_".length) : secret;
  const key = Buffer.from(text, "base64");
  // Buffer's decoder skips what is not base64, so the text is checked by its round trip.
  if (key.length === 0 || key.toString("base64") !== text) {
    throw new TypeError("a webhook secret is whsec_ and standard base64");
  }
  const id = header(headers, "webhook-id");
  const timestamp = header(headers, "webhook-timestamp");
  const signatures = header(headers, "webhook-signature");
  for (const [name, value] of [["webhook-id", id], ["webhook-timestamp", timestamp], ["webhook-signature", signatures]] as const) {
    if (value === undefined) throw new WebhookVerificationError(`the delivery has no ${name} header`);
  }
  if (!id) throw new WebhookVerificationError("the delivery's webhook-id is empty");
  if (!/^[0-9]{1,15}$/.test(timestamp!)) {
    throw new WebhookVerificationError("the delivery's webhook-timestamp is not Unix seconds");
  }
  const now = options.now ?? Date.now() / 1000;
  if (Math.abs(now - Number(timestamp)) > (options.toleranceSeconds ?? DEFAULT_WEBHOOK_TOLERANCE_SECONDS)) {
    throw new WebhookVerificationError("the delivery's timestamp is too far from the clock");
  }
  const mac = createHmac("sha256", key)
    .update(`${id}.${timestamp}.`)
    .update(typeof body === "string" ? Buffer.from(body, "utf8") : body)
    .digest();
  for (const candidate of signatures!.split(" ")) {
    const comma = candidate.indexOf(",");
    if (comma < 0 || candidate.slice(0, comma) !== "v1") continue;
    const value = candidate.slice(comma + 1);
    const given = Buffer.from(value, "base64");
    // The same round trip: a signature with stray characters is not the MAC.
    if (given.length === mac.length && given.toString("base64") === value && timingSafeEqual(given, mac)) return;
  }
  throw new WebhookVerificationError("no signature of the delivery matches");
}

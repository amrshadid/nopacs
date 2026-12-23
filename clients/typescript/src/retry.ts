// SPDX-License-Identifier: Apache-2.0

import { MethodOptions_IdempotencyLevel } from "@bufbuild/protobuf/wkt";
import type { DescMethod } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";

import { NopacsError } from "./errors.js";

/**
 * How a client sends an ordinary call again after the server could not
 * answer it. Pass it as `createNopacsClient({ ..., retry: { attempts: 3,
 * maxWait: 30 } })`. Without it, no call is sent twice.
 *
 * A unary call is sent again only when sending it twice is safe: its method
 * carries `idempotency_level` NO_SIDE_EFFECTS or IDEMPOTENT in the contract
 * (every read, and every delete or set that a repeat leaves as it was), or its
 * request carries a non-empty `idempotencyKey` (a Create the server then
 * answers once however often it is sent). A call that makes something with no
 * key is never repeated: the first attempt may have been made when its answer
 * was lost.
 *
 * The call is sent again only after `Code.Unavailable`, or after any error
 * that carries a `RetryInfo` delay (a server that is busy or being rebuilt).
 * That delay is waited out; an error without one waits 0.2 seconds, doubling
 * at each retry. A server stream is never repeated by this:
 * `client.followEvents` resumes the one stream that matters, from its last
 * cursor.
 */
export interface Retry {
  /** The most times one call is made, the first included; 1 is no retry. 3 when absent. */
  attempts?: number;
  /**
   * The most seconds all the waits of one call may add up to; 30 when absent.
   * A wait that would pass it throws the error that asked for it instead.
   */
  maxWait?: number;
}

/** The attempts of a retry that names none. */
export const DEFAULT_RETRY_ATTEMPTS = 3;
/** The most seconds of waiting of a retry that names none. */
export const DEFAULT_RETRY_MAX_WAIT = 30;

/** The wait, in seconds, before the next call of an error that names no delay; doubled at each retry. */
const FIRST_WAIT = 0.2;

/** Throws a `TypeError` for a retry that cannot be followed. */
export function checkRetry(retry: Retry): void {
  const attempts = retry.attempts ?? DEFAULT_RETRY_ATTEMPTS;
  const maxWait = retry.maxWait ?? DEFAULT_RETRY_MAX_WAIT;
  if (!Number.isSafeInteger(attempts) || attempts < 1) throw new TypeError("retry.attempts is a whole number of at least 1");
  if (!(maxWait >= 0) || !Number.isFinite(maxWait)) throw new TypeError("retry.maxWait is a number of seconds, not negative");
}

/**
 * Says whether the contract allows a call to be sent twice: its method's
 * `idempotency_level` is NO_SIDE_EFFECTS or IDEMPOTENT (read from the
 * generated descriptor, not from a list of names), or its request carries a
 * non-empty `idempotencyKey`.
 */
export function mayRepeat(method: DescMethod, input: unknown): boolean {
  if (method.methodKind !== "unary") return false;
  if (
    method.idempotency === MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS ||
    method.idempotency === MethodOptions_IdempotencyLevel.IDEMPOTENT
  ) {
    return true;
  }
  const key = (input as { idempotencyKey?: unknown } | undefined)?.idempotencyKey;
  return typeof key === "string" && key !== "";
}

/**
 * The seconds to wait before call number `made + 1`, or `undefined` when the
 * error ends the call. `made` calls were made and `waited` seconds spent
 * waiting so far.
 */
export function waitFor(retry: Retry, err: NopacsError, made: number, waited: number): number | undefined {
  if (made >= (retry.attempts ?? DEFAULT_RETRY_ATTEMPTS)) return undefined;
  let wait: number;
  if (err.retryDelayMs !== undefined) wait = err.retryDelayMs / 1000;
  else if (err.code === Code.Unavailable) wait = FIRST_WAIT * 2 ** (made - 1);
  else return undefined;
  return waited + wait > (retry.maxWait ?? DEFAULT_RETRY_MAX_WAIT) ? undefined : wait;
}

/** Waits `seconds`, or ends at once with a {@link NopacsError} for the signal's reason when it aborts. */
export function sleep(seconds: number, signal?: AbortSignal): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    const onAbort = () => {
      clearTimeout(timer);
      reject(NopacsError.wrap(signal!.reason));
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, seconds * 1000);
    if (signal?.aborted) return onAbort();
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}

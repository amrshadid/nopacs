// SPDX-License-Identifier: Apache-2.0

import { Code, type Client } from "@connectrpc/connect";

import { NopacsError } from "./errors.js";
import { EventType, type Event, type MonitorService } from "./gen/nopacs/v1/monitor_pb.js";
import { Reason } from "./reasons.js";
import { sleep } from "./retry.js";

/**
 * The feed cannot be followed on from the position held: events may have been
 * lost. The server answered `CURSOR_EXPIRED` (the cursor is older than the
 * events it keeps) or `EVENT_HISTORY_CHANGED` (the feed began a new history,
 * as after a restore). Read the catalog again, then follow from the position a
 * status gives (`monitor.getStatus`, taken before the catalog is read).
 *
 * It is a {@link NopacsError}: `reason` is `Reason.CURSOR_EXPIRED` or
 * `Reason.EVENT_HISTORY_CHANGED`, and `code` and `rawMessage` are the
 * server's.
 */
export class EventsLostError extends NopacsError {
  /** Makes the error from the server's answer. */
  constructor(cause: NopacsError) {
    super(cause.code, cause.rawMessage, cause.requestId, { cause, metadata: cause.metadata, details: cause.details });
  }

  /** `instanceof EventsLostError` follows the prototype chain, as `NopacsError`'s does. */
  static override [Symbol.hasInstance](value: unknown): boolean {
    return Function.prototype[Symbol.hasInstance].call(this, value);
  }
}

/** One event of the feed, with the position to resume from once it is handled. */
export interface FollowedEvent {
  /** The event. */
  event: Event;
  /** For one tenant, the cursor to resume from; empty for several. */
  cursor: string;
  /** For several tenants, every tenant's cursor to resume from, by tenant name; empty for one. */
  cursors: Record<string, string>;
}

/** Options of {@link followEvents}: the same names and meanings as the Python client's `follow_events`. */
export interface FollowEventsOptions {
  /** The tenant to follow (reader role on it), or `tenants` instead. */
  tenant?: string;
  /**
   * Tenant names to follow instead of one: the installation's feed of every
   * tenant is watched (operator role on the installation) and only these
   * tenants' events are yielded.
   */
  tenants?: string[];
  /** Only events of these types; empty or absent for every type. */
  types?: EventType[];
  /**
   * With one tenant, where to start: the `cursor` of an event yielded
   * earlier, or a status's `eventCursor`. Empty or absent starts from now.
   */
  cursor?: string;
  /**
   * With `tenants`, where to start in each, by tenant name, as
   * `FollowedEvent.cursors` gave them. A tenant not listed starts from its
   * first event kept when any are given, else from now.
   */
  cursors?: Record<string, string>;
  /**
   * Seconds each stream may stay open before it is ended by a deadline and
   * followed on; absent for no deadline (the feed's normal state).
   */
  streamTimeout?: number;
  /** Return once this many streams have ended, however they ended; absent to follow for ever. */
  maxStreams?: number;
  /** Seconds waited before opening a stream again when the last one ended without an event; doubled each time. 1 when absent. */
  backoff?: number;
  /** The longest such wait, in seconds. 30 when absent. */
  maxBackoff?: number;
  /** Stops the following; the generator then throws the abort as a `NopacsError`. */
  signal?: AbortSignal;
  /** How the waits are made, in seconds; a test passes its own. */
  sleep?: (seconds: number, signal?: AbortSignal) => Promise<void>;
}

const LOST: ReadonlySet<string> = new Set([Reason.CURSOR_EXPIRED, Reason.EVENT_HISTORY_CHANGED]);

/**
 * Yields the events of a tenant's feed as they are committed, following on by
 * itself. This is `client.followEvents`. It opens `monitor.watch` and, when
 * the stream ends without the feed ending, opens it again from the last cursor
 * it saw, an event's or a keep-alive's (a keep-alive's is the position past the
 * events `types` left out, so they are not read again). A stream ends as
 * `Code.Unavailable` when the server stops or the connection drops, and as
 * `Code.DeadlineExceeded` when a deadline of the call runs out; both are
 * resumed, after a wait that doubles from `backoff` to `maxBackoff` seconds
 * while streams end without carrying an event. Any other failure is thrown.
 *
 * When the server answers `CURSOR_EXPIRED` or `EVENT_HISTORY_CHANGED` the
 * generator throws an {@link EventsLostError}: read the catalog again and
 * start a new feed from a fresh status.
 *
 * Store the yielded `cursor` (one tenant) or `cursors` (several) in the same
 * transaction as what the event changed: a restart that resumes from it is
 * delivered the next event, and no event twice.
 *
 * @example
 * for await (const { event, cursor } of client.followEvents({ tenant: "lab1", types: [EventType.STUDY_SETTLED] })) {
 *   handle(event);
 *   save(cursor);
 * }
 */
export async function* followEvents(
  monitor: Client<typeof MonitorService>,
  options: FollowEventsOptions,
): AsyncGenerator<FollowedEvent> {
  const { tenant, tenants } = options;
  if ((tenant === undefined) === (tenants === undefined)) throw new TypeError("give a tenant, or tenants, and not both");
  if (tenants !== undefined && tenants.length === 0) throw new TypeError("tenants is empty");
  if (tenants !== undefined && options.cursor) throw new TypeError("cursor is for one tenant; cursors is for tenants");
  if (tenant !== undefined && options.cursors && Object.keys(options.cursors).length > 0) {
    throw new TypeError("cursors is for tenants; cursor is for one tenant");
  }
  const backoff = options.backoff ?? 1;
  const maxBackoff = options.maxBackoff ?? 30;
  const wait = options.sleep ?? sleep;
  const wanted = tenants === undefined ? undefined : new Set(tenants);
  const scope =
    tenant !== undefined
      ? ({ kind: { case: "tenant", value: tenant } } as const)
      : ({ kind: { case: "installation", value: {} } } as const);
  let cursor = options.cursor ?? "";
  let held: Record<string, string> = { ...options.cursors };
  // Whether the map was given by the caller, or learned from a keep-alive: a
  // stream resumes the tenants it names, and new ones from their first event.
  let resume = Object.keys(held).length > 0;
  let ended = 0;
  let failures = 0;
  while (options.maxStreams === undefined || ended < options.maxStreams) {
    const request =
      tenant !== undefined
        ? { scope, cursor, types: options.types ?? [] }
        : { scope, types: options.types ?? [], tenantCursors: { ...held }, resume };
    const opened = Date.now();
    let carried = false;
    try {
      const stream = monitor.watch(request, {
        timeoutMs: options.streamTimeout === undefined ? undefined : options.streamTimeout * 1000,
        signal: options.signal,
      });
      for await (const message of stream) {
        if (message.kind.case === "keepAlive") {
          const alive = message.kind.value;
          if (tenant !== undefined) {
            // The position past the events the filter left out.
            cursor = alive.cursor || cursor;
          } else {
            held = alive.full ? { ...alive.tenantCursors } : { ...held, ...alive.tenantCursors };
            resume = true;
          }
          continue;
        }
        if (message.kind.case !== "event") continue;
        const event = message.kind.value;
        carried = true;
        if (tenant !== undefined) {
          cursor = event.cursor;
          yield { event, cursor, cursors: {} };
        } else {
          held[event.tenant] = event.cursor;
          if (wanted!.has(event.tenant)) yield { event, cursor: "", cursors: { ...held } };
        }
      }
    } catch (err) {
      if (options.signal?.aborted) throw NopacsError.wrap(err);
      if (!(err instanceof NopacsError)) throw err;
      if (LOST.has(err.reason)) throw new EventsLostError(err);
      if (err.code !== Code.Unavailable && err.code !== Code.DeadlineExceeded) throw err;
    }
    ended++;
    if (options.maxStreams !== undefined && ended >= options.maxStreams) return;
    // A stream that carried an event, or lived as long as the longest wait,
    // was a healthy one: the next failure starts the waits again.
    if (carried || Date.now() - opened >= maxBackoff * 1000) {
      failures = 0;
      continue;
    }
    await wait(Math.min(maxBackoff, backoff * 2 ** failures), options.signal);
    failures++;
  }
}

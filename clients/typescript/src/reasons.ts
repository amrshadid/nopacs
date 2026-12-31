// SPDX-License-Identifier: Apache-2.0

/**
 * The words of `NopacsError.reason` the server names, one for each case it
 * distinguishes beyond its code.
 *
 * A failure that is none of these carries its code's general reason
 * (`NOT_FOUND`, `UNAVAILABLE`, ...), and a word this object lacks is one the
 * server added later: treat it as its code alone. The client's tests compare
 * this list with the server's own table, so a reason added there fails them
 * until it is added here.
 *
 * @example
 * if (err instanceof NopacsError && err.reason === Reason.NOT_ONLINE) retryLater();
 */
export const Reason = {
  /** A change to a tenant an export handed to another installation. */
  TENANT_MOVED: "TENANT_MOVED",
  /** A change to, or a read of the data of, a tenant whose storages name another installation or a later generation. */
  TENANT_FENCED: "TENANT_FENCED",
  /** A delete of data a hold covers; metadata `hold`. */
  HELD: "HELD",
  /** A delete of data a retention rule keeps until a time to come; metadata `keep_until`. */
  RETENTION_MINIMUM: "RETENTION_MINIMUM",
  /** A retention disposal that chooses a study not due under its rule now. */
  NOT_DUE: "NOT_DUE",
  /** A label a relabel moved; metadata `correction` and `to_label`. */
  RELABELED: "RELABELED",
  /** The stable id of a patient a merge absorbed; metadata `into_id` (the surviving patient's id) and `correction`. */
  MERGED: "MERGED",
  /** The stable id of a patient or a study prepared before its files arrive, none of which is archived yet. */
  PREPARED: "PREPARED",
  /** The storage holds the object in a tier it cannot read at once; metadata `recall_state`. */
  NOT_ONLINE: "NOT_ONLINE",
  /** A write waits for a storage to be switched to its replica; a retry delay comes with it. */
  STORAGE_SWITCHING: "STORAGE_SWITCHING",
  /** An event cursor before the oldest event kept; start over from a status. */
  CURSOR_EXPIRED: "CURSOR_EXPIRED",
  /** An event cursor of another history of the feed, or past its newest event; start over from a status. */
  EVENT_HISTORY_CHANGED: "EVENT_HISTORY_CHANGED",
  /** An update named an etag the resource no longer has; read it again and make the change on what it holds now. */
  STALE_ETAG: "STALE_ETAG",
  /** A create's idempotency key was given with another request within a day; send it with a key of its own. */
  IDEMPOTENCY_KEY_REUSED: "IDEMPOTENCY_KEY_REUSED",
  /** A tenant's creation or import over data already there (its database location, incoming area or TLS directory); the message names the place. */
  TENANT_DATA_LEFT: "TENANT_DATA_LEFT",
} as const;

/** One of the {@link Reason} words. */
export type Reason = (typeof Reason)[keyof typeof Reason];

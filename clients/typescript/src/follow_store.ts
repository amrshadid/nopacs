// SPDX-License-Identifier: Apache-2.0

import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";

import type { NopacsClients } from "./core.js";
import { NopacsError } from "./errors.js";
import { QuarantineReason } from "./gen/nopacs/v1/quarantine_pb.js";
import { ReceptionStep, type Reception } from "./gen/nopacs/v1/reception_pb.js";
import { sleep } from "./retry.js";
import type { StoreResult } from "./store.js";

/** How long {@link followStore} follows when the call does not say: 15 minutes. */
export const DEFAULT_FOLLOW_TIMEOUT_MS = 15 * 60_000;

// The wait before the first reading again, doubled up to the longest: a
// reception ends only after its receiver's quiet period, which is usually many
// seconds, so reading often early and seldom later costs the server little.
const FIRST_WAIT_S = 0.5;
const LONGEST_WAIT_S = 5;
// The most receptions one page holds, and the pages read of one list: a key
// that stored into thousands of studies is followed, a list without end is not.
const PAGE_SIZE = 1000;
const MAX_PAGES = 20;

const ENDED: ReadonlySet<ReceptionStep> = new Set([ReceptionStep.DONE, ReceptionStep.QUARANTINED, ReceptionStep.FAILED]);

/**
 * A {@link StoreResult} as it reads back from `JSON.parse(JSON.stringify(result))`:
 * the same, but `since` is the ISO 8601 string a `Date` is written as. The
 * Python client's `StoreResult.to_dict()` writes the same names.
 */
export type SavedStoreResult = Omit<StoreResult, "since"> & { since?: Date | string };

/** How many of a reception's files are held in quarantine for one reason. */
export interface FollowedQuarantineReason {
  /** Why they are held. */
  reason: QuarantineReason;
  /** How many of the files still held give this reason. */
  files: number;
}

/** What became of one reception of the files a store sent. */
export interface FollowedReception {
  /** The reception's id. */
  id: string;
  /** The receiver it arrived at. */
  receiver: string;
  /** Its Study Instance UID as received; empty for a masked key. */
  studyInstanceUid: string;
  /** Where it is: `DONE` (archived), `QUARANTINED` or `FAILED` once it has ended. */
  step: ReceptionStep;
  /** The files that arrived in it. */
  received: number;
  /** The files written to the archive. */
  archived: number;
  /** The files ignored because the archive already held them. */
  duplicate: number;
  /** The files held in quarantine, not archived. */
  quarantined: number;
  /**
   * Why, in one line: the server's words for a failed reception; else, for one
   * that ended with files held, a summary of `quarantineReasons`, such as
   * `2 files held: DIFFERENT_FILE 1, PROFILE_REFUSED 1`; else empty.
   */
  reason: string;
  /**
   * Why its files are held, a count for each reason, once it has ended; empty
   * when none is held. Branch on this, not on the words of `reason`.
   */
  quarantineReasons: FollowedQuarantineReason[];
}

/**
 * {@link followStore} reached its time limit before every reception ended. The
 * code is `Code.DeadlineExceeded`; the message names the receptions still open.
 * The files stay stored and the server goes on handling them, so call
 * `followStore` again with the same result to keep following.
 */
export class FollowTimeoutError extends NopacsError {
  /** Every reception as last read, those still in progress among them; empty when none was found. */
  readonly receptions: FollowedReception[];

  /** Makes the error from the receptions as last read, with the last failure to read them, if that is why. */
  constructor(message: string, receptions: FollowedReception[], cause?: unknown) {
    super(Code.DeadlineExceeded, message, "", { cause });
    this.receptions = receptions;
  }
}

/** Options of {@link followStore}. */
export interface FollowStoreOptions {
  /** The client that reads the receptions; it holds the key that stored, or one that may read its receptions. */
  client: NopacsClients;
  /** Milliseconds to follow before giving up; 15 minutes when absent, 0 for no limit. */
  timeoutMs?: number;
  /** Stops the following; the call then throws the abort as a `NopacsError`. */
  signal?: AbortSignal;
  /** Only receptions of this receiver; every receiver the key stored into when absent. */
  receiver?: string;
  /**
   * The Study Instance UIDs of the files sent, as the files hold them, instead
   * of those the server's answer named. A receiver that de-identifies names
   * none, so without them every reception the key's files arrived in since the
   * store began is followed, those of another store made at the same time with
   * the same key among them.
   */
  studyInstanceUids?: string[];
}

// A line for a person; a reason a newer server adds is written as its number.
function heldSummary(reasons: FollowedQuarantineReason[]): string {
  const total = reasons.reduce((n, q) => n + q.files, 0);
  if (total === 0) return "";
  const each = reasons.map((q) => `${QuarantineReason[q.reason] ?? q.reason} ${q.files}`);
  return `${total} ${total === 1 ? "file" : "files"} held: ${each.join(", ")}`;
}

function followed(r: Reception, held: FollowedQuarantineReason[]): FollowedReception {
  const c = r.counts;
  return {
    id: r.id,
    receiver: r.receiver,
    studyInstanceUid: r.studyInstanceUid,
    step: r.step,
    received: Number(c?.filesReceived ?? 0n),
    archived: Number(c?.filesArchived ?? 0n),
    duplicate: Number(c?.filesDuplicate ?? 0n),
    quarantined: Number(c?.filesQuarantined ?? 0n),
    reason: r.failure || heldSummary(held),
    quarantineReasons: held,
  };
}

/**
 * Follows the receptions of the files a {@link store} call sent until each has
 * ended: `DONE` (archived), `QUARANTINED` or `FAILED`. The store's answer says
 * only that the files were taken; this says what became of them.
 *
 * It reads only the receptions of the key that stored (`ListReceptions` by key
 * id and start time, and those in progress; `GetReception` for one that left
 * both lists or that ended with files held), so a key that may only store and
 * read its own receptions can call it. A reception is taken when its study is one the answer named (see
 * `studyInstanceUids` for a receiver that de-identifies), and the call returns
 * once each study has a reception, the receptions have received at least as
 * many files as there are instances the server said it stored (a file sent
 * twice is received once), and every one has ended. They are
 * answered oldest first. A result that stored nothing answers an empty list.
 *
 * The result may be one saved as JSON and read back, in this process or
 * another. A follow needs its `tenant`, `keyId`, `since`, `studyInstanceUids`,
 * `unlisted` and each stored instance's `sopInstanceUid`.
 *
 * A study that was still arriving from an earlier call is one reception with
 * this one's, so its counts include the earlier files.
 *
 * Throws a {@link FollowTimeoutError} when the time limit passes first, and a
 * {@link NopacsError} for any other refusal; a server that cannot answer for a
 * while is asked again until the limit.
 *
 * @example
 * const result = await store({ client, tenant: "lab1", files: ["a.dcm"] });
 * for (const r of await followStore(result, { client })) {
 *   console.log(r.id, ReceptionStep[r.step], r.archived, "archived", r.reason);
 *   for (const q of r.quarantineReasons) console.log(QuarantineReason[q.reason], q.files);
 * }
 */
export async function followStore(result: SavedStoreResult, options: FollowStoreOptions): Promise<FollowedReception[]> {
  const { client, signal, receiver = "" } = options;
  const { tenant, keyId } = result;
  const since = typeof result.since === "string" ? new Date(result.since) : result.since;
  const timeoutMs = options.timeoutMs ?? DEFAULT_FOLLOW_TIMEOUT_MS;
  if (!(timeoutMs >= 0)) throw new TypeError("timeoutMs is 0 (no limit) or more");
  if (result.stored.length === 0 && result.unlisted === 0) return [];
  if (!tenant || !keyId || !since || Number.isNaN(since.getTime())) throw new TypeError("the result is not one store() answered: it names no tenant, key or start time");
  const wanted = new Set(options.studyInstanceUids ?? result.studyInstanceUids ?? []);
  const deadline = timeoutMs === 0 ? Infinity : Date.now() + timeoutMs;
  const known = new Map<string, FollowedReception>();
  // Why an ended reception holds files, read once: an ended reception takes no more.
  const held = new Map<string, FollowedQuarantineReason[]>();
  // Instances, not files sent: a reception counts an identical file sent twice once.
  const instances = new Set(result.stored.map((s) => s.sopInstanceUid)).size;
  // Studies are matched here, not by the server's filter, which needs a role that may search by identifier.
  const takes = (r: Reception) => wanted.size === 0 || r.studyInstanceUid === "" || wanted.has(r.studyInstanceUid);

  const list = async (filter: { startTime?: Date; inProgress?: boolean }): Promise<Reception[]> => {
    const out: Reception[] = [];
    let pageToken = "";
    for (let page = 0; page < MAX_PAGES; page++) {
      const answer = await client.receptions.listReceptions(
        {
          tenant,
          receiver,
          keyId,
          startTime: filter.startTime && timestampFromDate(filter.startTime),
          inProgress: filter.inProgress ?? false,
          pageSize: PAGE_SIZE,
          pageToken,
        },
        { signal },
      );
      out.push(...answer.receptions);
      pageToken = answer.nextPageToken;
      if (!pageToken) break;
    }
    return out;
  };

  const read = async (): Promise<FollowedReception[]> => {
    const found = new Map<string, Reception>();
    // A reception still open from before the store (the same study sent again
    // within the quiet period) is only in the list of those in progress.
    for (const r of [...(await list({ startTime: since })), ...(await list({ inProgress: true }))]) {
      if (takes(r)) found.set(r.id, r);
    }
    for (const id of known.keys()) {
      if (found.has(id)) continue;
      // It started before the store and has ended since: neither list holds it.
      const answer = await client.receptions.getReception({ tenant, id }, { signal });
      found.set(id, answer.reception!);
    }
    const sorted = [...found.values()].sort((a, b) => Number((a.startTime?.seconds ?? 0n) - (b.startTime?.seconds ?? 0n)) || (a.startTime?.nanos ?? 0) - (b.startTime?.nanos ?? 0));
    const out: FollowedReception[] = [];
    for (const r of sorted) {
      let why = held.get(r.id);
      if (!why && ENDED.has(r.step) && (r.counts?.filesQuarantined ?? 0n) > 0n) {
        // Only GetReception names the reasons, and a key that may only store may call it.
        const answer = await client.receptions.getReception({ tenant, id: r.id }, { signal });
        why = answer.quarantineReasons.map((q) => ({ reason: q.reason, files: Number(q.files) }));
        held.set(r.id, why);
      }
      out.push(followed(r, why ?? []));
    }
    return out;
  };

  let receptions: FollowedReception[] = [];
  let failure: NopacsError | undefined;
  let wait = FIRST_WAIT_S;
  for (;;) {
    if (signal?.aborted) throw NopacsError.wrap(signal.reason);
    try {
      receptions = await read();
      failure = undefined;
      for (const r of receptions) known.set(r.id, r);
      // The server writes a reception a moment after it answers the store, so
      // one that is not there yet must not pass for one that is not coming.
      const studies = new Set(receptions.map((r) => r.studyInstanceUid));
      const complete =
        receptions.length > 0 &&
        (studies.has("") || [...wanted].every((uid) => studies.has(uid))) &&
        receptions.reduce((n, r) => n + r.received, 0) >= instances;
      if (complete && receptions.every((r) => ENDED.has(r.step))) return receptions;
    } catch (err) {
      if (signal?.aborted) throw NopacsError.wrap(signal.reason);
      if (!(err instanceof NopacsError) || (err.code !== Code.Unavailable && err.code !== Code.DeadlineExceeded)) throw err;
      failure = err;
    }
    const left = deadline - Date.now();
    if (left <= 0) break;
    await sleep(Math.min(wait, left / 1000), signal);
    wait = Math.min(wait * 2, LONGEST_WAIT_S);
  }
  const open = receptions.filter((r) => !ENDED.has(r.step)).map((r) => r.id);
  const what = open.length > 0 ? `receptions still in progress: ${open.join(", ")}` : "not every file sent has a reception yet";
  throw new FollowTimeoutError(`the time limit passed with ${what}${failure ? `; the last reading failed: ${failure.rawMessage}` : ""}`, receptions, failure);
}

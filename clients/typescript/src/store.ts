// SPDX-License-Identifier: Apache-2.0

import { Code } from "@connectrpc/connect";
import { randomBytes } from "node:crypto";
import { createReadStream } from "node:fs";
import { stat } from "node:fs/promises";
import { request as httpRequest, type IncomingHttpHeaders } from "node:http";
import { request as httpsRequest, type RequestOptions } from "node:https";
import { Readable } from "node:stream";
import { pipeline } from "node:stream/promises";

import { assertSecure, resolveConnection, type NopacsClients } from "./core.js";
import { NopacsError, REQUEST_ID_HEADER } from "./errors.js";
import { connectError } from "./export.js";

/** Most files in one request, unless the call says otherwise. */
export const DEFAULT_MAX_PARTS = 500;
/** Most bytes of files in one request, unless the call says otherwise (a file larger than this is sent alone). */
export const DEFAULT_MAX_BYTES = 256 * 1024 * 1024;
/** How many times one request waits for a server that asked it to (429 or 503) before it gives up. */
export const DEFAULT_MAX_WAITS = 30;

// The wait of a 429 or 503 that names none, and the longest wait believed, so
// a hostile answer cannot park a client for days.
const DEFAULT_WAIT_MS = 5_000;
const MAX_WAIT_MS = 120_000;
// The account of up to 500 instances is a few hundred KiB; a longer answer is not read further.
const MAX_ANSWER = 4 * 1024 * 1024;
const BLOCK = 1024 * 1024;
// The Date header counts whole seconds, so the server's clock read from it may be this much early or late.
const DATE_PRECISION_MS = 2_000;
// Taken off this machine's clock when no answer said the server's, for a clock that runs fast.
const CLOCK_MARGIN_MS = 60_000;

// The request headers that give the labels the files of one study are archived under, each percent-encoded UTF-8.
const PATIENT_LABEL_HEADER = "nopacs-patient-label";
const STUDY_LABEL_HEADER = "nopacs-study-label";
// The response header of a server that took the labels, always "accepted". One that does not know them, or a proxy that drops them, leaves it out.
const LABELS_HEADER = "nopacs-labels";
const LABELS_IGNORED =
  "the server did not say that it took the labels (its answer has no Nopacs-Labels header): it is older than given labels, " +
  "or a proxy dropped the headers. The files of this request may be archived under the naming rule's labels; no further request was sent";

/** A file to store: the path of a Part 10 file, or its bytes held in memory. */
export type StoreFile = string | Uint8Array;

/** An instance the server kept. */
export interface StoredInstance {
  sopClassUid: string;
  sopInstanceUid: string;
  /** A nonzero Warning Reason (PS3.18 Table I.2-3) when the server kept the instance but changed it; 0 for none. */
  warningReason: number;
  /** The warning in words, or an empty string. */
  warning: string;
}

/** An instance the server did not keep, with its Failure Reason. */
export interface RefusedInstance {
  sopClassUid: string;
  sopInstanceUid: string;
  /** The Failure Reason (PS3.18 Table I.2-2), for example 0x0110 or 0xA700. */
  reason: number;
  /** The reason in words, with its number. */
  reasonText: string;
}

/** An instance a rule of the receiver drops: not stored, by the choice of the receiver's admin, so it is not a failure to send again. */
export interface DroppedInstance {
  sopClassUid: string;
  sopInstanceUid: string;
  /** The Failure Reason the server gave, 0xD001 ({@link DROPPED_REASON}). */
  reason: number;
  /** The reason in words, with its number. */
  reasonText: string;
}

/** What the server said became of each file, from every request a call made. */
export interface StoreResult {
  stored: StoredInstance[];
  refused: RefusedInstance[];
  /** How many requests the files went in. */
  requests: number;
  /**
   * Files sent that the server's account does not list, neither stored,
   * refused nor dropped (an answer with no account lists none); check them before sending
   * them again.
   */
  unlisted: number;
  /** The tenant stored into; set by {@link store}. */
  tenant?: string;
  /** The id (not the secret) of the key that stored, by which {@link followStore} finds its receptions. */
  keyId?: string;
  /** A moment, on the server's clock, no later than the first file's arrival. */
  since?: Date;
  /**
   * The Study Instance UIDs of the stored instances, as the answer's Retrieve
   * URLs name them; none from a receiver that de-identifies, which gives no URL.
   */
  studyInstanceUids?: string[];
  /** The instances a rule of the receiver drops: not stored, and not among `refused`; always set by {@link store}. */
  dropped?: DroppedInstance[];
}

/**
 * Options of {@link store}. Name the server either by `client`, the one made
 * with `createNopacsClient` (its address, key and connection options are
 * reused), or by `baseUrl` and `key`; what is named here wins over what the
 * client holds.
 */
export interface StoreOptions {
  /** The client whose address, key and connection options are used; absent when `baseUrl` and `key` are given. */
  client?: NopacsClients;
  /** The server's address, such as `https://nopacs.example.org:8443`; absent when `client` holds it. */
  baseUrl?: string;
  /** The API key, `nopacs_<id>_<secret>`, with the writer role on the tenant or more, listed by one of the tenant's STOW-RS receivers; absent when `client` holds it. */
  key?: string;
  /** The tenant's name. */
  tenant: string;
  /**
   * The files: paths of Part 10 files, or the bytes of one held in memory, in
   * any iterable or async iterable. A file is read from disk only as its
   * request is sent, so a folder of any size never sits in memory.
   */
  files: Iterable<StoreFile> | AsyncIterable<StoreFile>;
  /** Most files in one request; 500 when absent. */
  maxParts?: number;
  /** Most bytes of files in one request, 256 MiB when absent; a file larger than this goes alone. */
  maxBytes?: number;
  /** How many times one request waits and tries again when the server answers 429 or 503; 30 when absent. */
  maxWaits?: number;
  /**
   * Called before each wait with the server's reason (`rebuilding`,
   * `switching`, `busy` when it named none, ...) and the seconds about to be
   * waited. When absent, one warning per call goes to `console.warn`. A disk
   * below its reserve is not waited out: it throws a {@link StorageFullError}.
   * An exception thrown here ends the call: earlier requests stay stored and
   * the one waited for is not sent again.
   */
  onWait?: (reason: string, seconds: number) => void;
  /** The Study Instance UID every file has, to store into that one study; the server refuses a file of another. */
  studyInstanceUid?: string;
  /**
   * The patient label the study is archived under, instead of the one the
   * receiver's naming rule makes. It needs `studyInstanceUid` and a receiver
   * that accepts given labels. Never a name, an id or a date of the patient.
   */
  patientLabel?: string;
  /** The study's label, with `patientLabel`; when absent the naming rule makes it. */
  studyLabel?: string;
  /** Node's own options for the connection, such as `{ ca }` for a private certificate authority, and `{ cert, key }` to present a TLS client certificate to a key bound to one. */
  nodeOptions?: RequestOptions;
  /** Send the key over plain `http:` to a host that is not this machine; off by default. */
  allowInsecure?: boolean;
  /** Milliseconds the connection may be silent before the call fails; 60000 when absent, 0 for no limit. */
  timeoutMs?: number;
  /** Cancels the call. */
  signal?: AbortSignal;
}

/** The Failure Reason of an instance a rule of the receiver drops, which the server's Conformance Statement defines (PS3.18 I.2.2). */
export const DROPPED_REASON = 0xd001;

/** Says a Failure Reason of a refused instance (PS3.18 Table I.2-2, PS3.4 Annex B) in words, with its number. */
export function failureWords(code: number): string {
  let words: string;
  if (code === 0x0110) words = "processing failure";
  else if (code === 0x0111) words = "duplicate SOP instance: the archive holds this instance as another file, or under another study or series";
  else if (code === 0x0112) words = "no such object instance";
  else if (code === 0x0117) words = "invalid object instance";
  else if (code === 0x0122) words = "SOP class not supported";
  else if (code === 0x0124) words = "not authorized";
  else if (code === 0xc122) words = "transfer syntax not supported";
  else if (code === DROPPED_REASON) words = "dropped by a rule of the receiver: not stored, and sending it again changes nothing";
  else if ((code & 0xff00) === 0xa700) words = "refused, out of resources: the archive cannot take it now, or it is larger than the receiver takes; send it again later";
  else if ((code & 0xff00) === 0xa900) words = "the file is not of the study the request named";
  else if ((code & 0xf000) === 0xc000) words = "the server cannot understand it as a DICOM file";
  else words = "refused";
  return `${words} (${hex(code)}H)`;
}

/** Says a Warning Reason of a stored instance (PS3.18 Table I.2-3) in words, with its number. */
export function warningWords(code: number): string {
  const known: Record<number, string> = {
    0xb000: "stored with attributes coerced",
    0xb006: "stored with elements discarded",
    0xb007: "stored, though it does not match its SOP class",
  };
  return `${known[code] ?? "stored with a warning"} (${hex(code)}H)`;
}

const hex = (n: number) => n.toString(16).toUpperCase().padStart(4, "0");

const CODES: Record<number, Code> = {
  400: Code.InvalidArgument,
  401: Code.Unauthenticated,
  403: Code.PermissionDenied,
  404: Code.NotFound,
  409: Code.Aborted,
  413: Code.ResourceExhausted,
  415: Code.InvalidArgument,
  429: Code.ResourceExhausted,
  501: Code.Unimplemented,
  503: Code.Unavailable,
};

/** The response header in which the server names why it answered 503. */
export const REFUSAL_REASON_HEADER = "nopacs-refusal-reason";

const FULL_REASONS = {
  storage_nearly_full: "the archive's storage is below its free-space reserve; free space or raise the reserve, then retry",
  incoming_nearly_full: "the archive's incoming area is below its free-space reserve; free space or raise the reserve, then retry",
} as const;

/** Why a disk is below its free-space reserve: the storage or the incoming area. */
export type StorageFullReason = keyof typeof FULL_REASONS;

/**
 * The archive refused the files because a disk is below its free-space
 * reserve. The refusal does not clear by itself, so the call stopped instead
 * of waiting. The code is `Code.ResourceExhausted`. Free space or raise the
 * reserve, then call again.
 */
export class StorageFullError extends NopacsError {
  /** `storage_nearly_full` or `incoming_nearly_full`. */
  readonly refusalReason: StorageFullReason;

  /** Makes the error for a refusal reason and the call's request id. */
  constructor(refusalReason: StorageFullReason, requestId = "") {
    super(Code.ResourceExhausted, FULL_REASONS[refusalReason], requestId);
    this.refusalReason = refusalReason;
  }
}

/** The nearly-full reason of a 503, from the server's header, or from its words when an older server sent none. */
function fullReason(header: string | string[] | undefined, body: Buffer): StorageFullReason | undefined {
  const value = Array.isArray(header) ? header[0] : header;
  if (value !== undefined && value.trim() !== "") {
    const token = value.trim().toLowerCase();
    return Object.hasOwn(FULL_REASONS, token) ? (token as StorageFullReason) : undefined;
  }
  const words = body.toString("utf8").toLowerCase();
  if (!words.includes("below its free-space reserve")) return undefined;
  return words.includes("incoming area") ? "incoming_nearly_full" : "storage_nearly_full";
}

type Sized = { file: StoreFile; size: number };

async function sizeOf(file: StoreFile): Promise<number> {
  if (typeof file !== "string") return file.byteLength;
  try {
    return (await stat(file)).size;
  } catch (err) {
    throw new NopacsError(Code.NotFound, `a file to store cannot be read: ${(err as NodeJS.ErrnoException).code ?? "error"}`);
  }
}

/** Groups files, in order, into requests of at most `maxParts` files and `maxBytes` bytes (a larger file alone). */
async function* batches(files: Iterable<StoreFile> | AsyncIterable<StoreFile>, maxParts: number, maxBytes: number): AsyncGenerator<Sized[]> {
  let batch: Sized[] = [];
  let total = 0;
  for await (const file of files) {
    const size = await sizeOf(file);
    if (size === 0) throw new NopacsError(Code.InvalidArgument, "a file to store is empty");
    if (batch.length > 0 && (batch.length >= maxParts || total + size > maxBytes)) {
      yield batch;
      batch = [];
      total = 0;
    }
    batch.push({ file, size });
    total += size;
  }
  if (batch.length > 0) yield batch;
}

/** The exact length of one request's body and the generator that streams it, one file at a time. */
function parts(batch: Sized[], boundary: string): { length: number; body: AsyncGenerator<Uint8Array> } {
  const head = Buffer.from(`--${boundary}\r\nContent-Type: application/dicom\r\n\r\n`, "ascii");
  const tail = Buffer.from(`\r\n--${boundary}--\r\n`, "ascii");
  const separator = Buffer.from("\r\n", "ascii");
  const length = batch.reduce((n, p) => n + head.length + p.size, 0) + (batch.length - 1) * separator.length + tail.length;
  async function* body(): AsyncGenerator<Uint8Array> {
    for (const [index, { file, size }] of batch.entries()) {
      if (index > 0) yield separator;
      yield head;
      let sent = 0;
      if (typeof file === "string") {
        for await (const block of createReadStream(file, { highWaterMark: BLOCK })) {
          sent += (block as Buffer).length;
          if (sent > size) break;
          yield block as Buffer;
        }
      } else {
        sent = file.byteLength;
        yield file;
      }
      // The request promised its length; a file that changed cannot keep it.
      if (sent !== size) throw new NopacsError(Code.Aborted, "a file changed on this machine while it was sent");
    }
    yield tail;
  }
  return { length, body: body() };
}

interface Answer {
  status: number;
  headers: IncomingHttpHeaders;
  body: Buffer;
}

/** What one request needs of the options, once the server is named. */
interface Sending {
  key: string;
  nodeOptions: RequestOptions | undefined;
  timeoutMs: number | undefined;
  signal: AbortSignal | undefined;
  /** The headers that give the labels of the study stored into; none without labels. */
  given: Record<string, string>;
}

/** The path after `/studies` and the headers of a store into one study under given labels. */
function into(options: StoreOptions): { path: string; given: Record<string, string> } {
  const { studyInstanceUid, patientLabel, studyLabel } = options;
  if (studyInstanceUid !== undefined && !/^[0-9.]{1,64}$/.test(studyInstanceUid)) {
    throw new TypeError("studyInstanceUid is a UID: 1 to 64 of digits and dots");
  }
  const path = studyInstanceUid === undefined ? "" : `/${studyInstanceUid}`;
  if (patientLabel === undefined && studyLabel === undefined) return { path, given: {} };
  if (patientLabel === undefined) throw new TypeError("studyLabel is given with patientLabel: a study's label is one of its patient's");
  if (studyInstanceUid === undefined) throw new TypeError("labels are given to the files of one study: name it with studyInstanceUid");
  if (patientLabel === "" || studyLabel === "") throw new TypeError("a label is not empty; leave it out for the receiver's naming rule to make it");
  const given: Record<string, string> = { [PATIENT_LABEL_HEADER]: encodeURIComponent(patientLabel) };
  if (studyLabel !== undefined) given[STUDY_LABEL_HEADER] = encodeURIComponent(studyLabel);
  return { path, given };
}

/** Sends one request and answers its status, headers and body (at most 4 MiB). */
function post(url: URL, options: Sending, boundary: string, batch: Sized[]): Promise<Answer> {
  const { length, body } = parts(batch, boundary);
  return new Promise<Answer>((resolve, reject) => {
    let bodyError: unknown;
    const make = url.protocol === "https:" ? httpsRequest : httpRequest;
    const req = make(
      url,
      {
        ...options.nodeOptions,
        method: "POST",
        headers: {
          authorization: `Bearer ${options.key}`,
          "content-type": `multipart/related; type="application/dicom"; boundary=${boundary}`,
          "content-length": String(length),
          accept: "application/dicom+json",
          "accept-encoding": "identity",
          connection: "close",
          // The body goes once the server says to continue (RFC 9110 10.1.1): a server that
          // refuses the request from its headers (a key it does not list) answers without
          // reading it, and a body written to a connection it has closed would reset the
          // connection and lose that answer.
          expect: "100-continue",
          ...options.given,
        },
        signal: options.signal,
      },
      (res) => {
        const chunks: Buffer[] = [];
        let size = 0;
        res.on("data", (chunk: Buffer) => {
          size += chunk.length;
          if (size <= MAX_ANSWER) chunks.push(chunk);
        });
        res.on("end", () => {
          clearTimeout(fallback);
          resolve({ status: res.statusCode ?? 0, headers: res.headers, body: Buffer.concat(chunks) });
          // An answer that came before the body was sent ends the request: nothing more is written.
          req.destroy();
        });
        res.on("error", reject);
      },
    );
    let started = false;
    const send = () => {
      if (started) return;
      started = true;
      clearTimeout(fallback);
      // A server that answered before it read the body settles the call; a later write failure is then not heard.
      const source = Readable.from(
        (async function* () {
          try {
            yield* body;
          } catch (err) {
            bodyError = err;
            throw err;
          }
        })(),
      );
      pipeline(source, req).catch((err) => reject(bodyError ?? err));
    };
    // A server or proxy that ignores Expect gets the body after a second.
    const fallback = setTimeout(send, 1000);
    req.on("continue", send);
    req.on("close", () => clearTimeout(fallback));
    const timeoutMs = options.timeoutMs ?? 60_000;
    if (timeoutMs > 0) req.setTimeout(timeoutMs, () => req.destroy(new Error("the connection was silent too long")));
    req.on("error", (err) => reject(bodyError ?? err));
  });
}

/** Reads a Retry-After value (RFC 9110 10.2.3): seconds or an HTTP date, in milliseconds; undefined when it is neither. */
function retryAfterMs(value: string | undefined): number | undefined {
  if (value === undefined) return undefined;
  const v = value.trim();
  if (/^\d+$/.test(v)) return Number(v) * 1000;
  const when = Date.parse(v);
  return Number.isNaN(when) ? undefined : Math.max(0, when - Date.now());
}

function refusal(status: number, requestId: string, body: Buffer): NopacsError {
  try {
    const answer = JSON.parse(body.toString("utf8")) as unknown;
    if (answer !== null && typeof answer === "object" && "code" in answer) return connectError(status, requestId, body);
  } catch {
    // Plain text: the server's own words follow.
  }
  const words = body.toString("utf8").split(/\s+/).filter(Boolean).join(" ").slice(0, 200);
  const code = CODES[status] ?? (status < 500 ? Code.Unknown : Code.Unavailable);
  return new NopacsError(code, `the server refused the request (HTTP ${status})${words ? `: ${words}` : ""}`, requestId);
}

type Item = Record<string, { Value?: unknown[] } | undefined>;

const text = (item: Item, tag: string): string => String(item[tag]?.Value?.[0] ?? "");
const number = (item: Item, tag: string): number => {
  const v = item[tag]?.Value?.[0];
  return typeof v === "number" ? v : 0;
};

/** Reads the server's application/dicom+json account; undefined when the body is not one. */
function account(body: Buffer): { stored: StoredInstance[]; refused: RefusedInstance[]; dropped: DroppedInstance[]; studies: string[] } | undefined {
  let answer: Record<string, { Value?: Item[] } | undefined>;
  try {
    answer = JSON.parse(body.toString("utf8")) as typeof answer;
  } catch {
    return undefined;
  }
  if (answer === null || typeof answer !== "object" || !("00081199" in answer || "00081198" in answer)) return undefined;
  const studies: string[] = [];
  const stored = (answer["00081199"]?.Value ?? []).map((item): StoredInstance => {
    // The instance's Retrieve URL (PS3.18 10.5.3) is where the answer names its study.
    const study = /\/studies\/([0-9.]{1,64})\/series\//.exec(text(item, "00081190"))?.[1];
    if (study) studies.push(study);
    const warningReason = number(item, "00081196");
    return {
      sopClassUid: text(item, "00081150"),
      sopInstanceUid: text(item, "00081155"),
      warningReason,
      warning: warningReason ? warningWords(warningReason) : "",
    };
  });
  const failed = (answer["00081198"]?.Value ?? []).map((item): RefusedInstance => {
    const reason = number(item, "00081197");
    return { sopClassUid: text(item, "00081150"), sopInstanceUid: text(item, "00081155"), reason, reasonText: failureWords(reason) };
  });
  return { stored, refused: failed.filter((f) => f.reason !== DROPPED_REASON), dropped: failed.filter((f) => f.reason === DROPPED_REASON), studies };
}

/**
 * Stores DICOM Part 10 files through a tenant's STOW-RS service (PS3.18 10.5),
 * `POST /tenants/<tenant>/dicom-web/studies`, a bounded request at a time.
 *
 * The tenant needs a STOW-RS receiver that lists the key, and the key needs the
 * writer role on the tenant or more; the receiver decides what happens to the
 * files (de-identified by its profile, or archived as received). Each request
 * holds at most `maxParts` files and `maxBytes` bytes (a file larger than that
 * goes alone), and a file is read from disk only as its request is sent. A 429
 * or 503 is waited out for the `Retry-After` it names (at most two minutes a
 * wait, `maxWaits` waits), and the same request is sent again, except a 503
 * whose `Nopacs-Refusal-Reason` is `storage_nearly_full` or
 * `incoming_nearly_full` (a disk below its free-space reserve, which does not
 * clear by itself): that throws a {@link StorageFullError} at once.
 *
 * The result lists, for each instance the server answered, its SOP Instance
 * UID and whether it was kept (`stored`), refused (`refused`, with the
 * Failure Reason and its words) or dropped by a rule of the receiver
 * (`dropped`: not stored, and not to be sent again). A refused instance is an answer, not an
 * exception. A request that failed whole throws a {@link NopacsError} with the
 * server's code (`Code.PermissionDenied` for a key the receiver does not list
 * or a tenant with no STOW-RS service, `Code.Unauthenticated` for a key the
 * server does not know, `Code.Aborted` or `Code.AlreadyExists` for labels the
 * receiver does not take or that the study does not have, with no file of the
 * request kept, `Code.FailedPrecondition` when the server did not say it took
 * the labels, whose files may then be under the naming rule's) and its words, or `Code.Unavailable` when the
 * connection broke or the server stayed busy past `maxWaits`. A request that
 * was answered is not sent again, so a call that throws may have stored the
 * files of its earlier requests; calling again with the same files is safe, and
 * the archive answers a copy it holds as a duplicate.
 *
 * This uses `node:http` and `node:fs`, so it is on `nopacs/node` only: the
 * browser entry has no `store`.
 *
 * @example
 * const result = await store({ client, tenant: "lab1", files: ["a.dcm", "b.dcm"] });
 * // or, naming the server again: store({ baseUrl, key, tenant: "lab1", files: [...] })
 * console.log(result.stored.length, "stored,", result.refused.length, "refused");
 */
export async function store(options: StoreOptions): Promise<StoreResult> {
  const maxParts = options.maxParts ?? DEFAULT_MAX_PARTS;
  const maxBytes = options.maxBytes ?? DEFAULT_MAX_BYTES;
  const maxWaits = options.maxWaits ?? DEFAULT_MAX_WAITS;
  if (!Number.isSafeInteger(maxParts) || maxParts < 1 || !Number.isSafeInteger(maxBytes) || maxBytes < 1 || !Number.isSafeInteger(maxWaits) || maxWaits < 0) {
    throw new TypeError("maxParts and maxBytes are at least 1, maxWaits at least 0");
  }
  const { path, given } = into(options);
  const conn = resolveConnection<RequestOptions>(options);
  assertSecure(conn.baseUrl, conn.allowInsecure);
  const sending: Sending = {
    key: conn.key,
    nodeOptions: conn.nodeOptions,
    timeoutMs: options.timeoutMs ?? conn.timeoutMs,
    signal: options.signal,
    given,
  };
  const url = new URL(`/tenants/${encodeURIComponent(options.tenant)}/dicom-web/studies${path}`, conn.baseUrl);
  const result: StoreResult = {
    stored: [],
    refused: [],
    requests: 0,
    unlisted: 0,
    tenant: options.tenant,
    keyId: /^nopacs_([^_]+)_/.exec(conn.key)?.[1],
  };
  const dropped: DroppedInstance[] = [];
  result.dropped = dropped;
  const studies = new Set<string>();
  const began = Date.now();
  // How far the server's clock is ahead of this one, from the first answer that carried a Date.
  let ahead: number | undefined;
  let warned = false;
  for await (const batch of batches(options.files, maxParts, maxBytes)) {
    let waits = 0;
    let answer: Answer;
    for (;;) {
      const boundary = `nopacs-${randomBytes(16).toString("hex")}`;
      try {
        answer = await post(url, sending, boundary, batch);
      } catch (err) {
        if (err instanceof NopacsError) throw err;
        if (options.signal?.aborted) throw NopacsError.wrap(err);
        throw new NopacsError(Code.Unavailable, `the files could not be stored: ${err instanceof Error ? err.name : "error"}`, "", { cause: err });
      }
      const date = Date.parse(answer.headers.date ?? "");
      if (ahead === undefined && !Number.isNaN(date)) ahead = date - Date.now();
      result.since = new Date(began + (ahead === undefined ? -CLOCK_MARGIN_MS : ahead - DATE_PRECISION_MS));
      if (answer.status !== 429 && answer.status !== 503) break;
      const requestId = String(answer.headers[REQUEST_ID_HEADER] ?? "");
      if (answer.status === 503) {
        // A disk below its reserve stays so until someone frees space: waiting only hides the reason.
        const full = fullReason(answer.headers[REFUSAL_REASON_HEADER], answer.body);
        if (full !== undefined) throw new StorageFullError(full, requestId);
      }
      waits++;
      if (waits > maxWaits) {
        throw new NopacsError(CODES[answer.status]!, `the server was still busy (HTTP ${answer.status}) after ${maxWaits} waits`, requestId);
      }
      const wait = Math.min(retryAfterMs(answer.headers["retry-after"]) ?? DEFAULT_WAIT_MS, MAX_WAIT_MS);
      const header = answer.headers[REFUSAL_REASON_HEADER];
      const named = (Array.isArray(header) ? header[0] : header)?.trim().toLowerCase().slice(0, 64);
      const reason = named ? named : "busy";
      if (options.onWait) options.onWait(reason, wait / 1000);
      else if (!warned) {
        // One line for the whole call, so a long wait is not silent and a long upload is not flooded.
        warned = true;
        console.warn(`nopacs: the server asked the store to wait (${reason}); waiting ${wait / 1000}s and sending again`);
      }
      await new Promise<void>((resolve, reject) => {
        const signal = options.signal;
        const timer = setTimeout(() => {
          signal?.removeEventListener("abort", onAbort);
          resolve();
        }, wait);
        const onAbort = () => {
          clearTimeout(timer);
          reject(NopacsError.wrap(signal!.reason));
        };
        if (signal?.aborted) return onAbort();
        signal?.addEventListener("abort", onAbort, { once: true });
      });
    }
    result.requests++;
    const requestId = String(answer.headers[REQUEST_ID_HEADER] ?? "");
    const read = account(answer.body);
    const ok = answer.status >= 200 && answer.status < 300;
    if (ok && options.patientLabel !== undefined && String(answer.headers[LABELS_HEADER] ?? "").trim().toLowerCase() !== "accepted") {
      throw new NopacsError(Code.FailedPrecondition, LABELS_IGNORED, requestId);
    }
    if (read === undefined || read.stored.length + read.refused.length + read.dropped.length === 0) {
      if (ok) {
        // Stored, and the server said no more: there is no per-instance account to read.
        if (read === undefined && answer.body.toString("utf8").trim() !== "") {
          throw new NopacsError(Code.DataLoss, "the server's answer is not DICOM JSON", requestId);
        }
        result.unlisted += batch.length;
        continue;
      }
      throw refusal(answer.status, requestId, answer.body);
    }
    result.stored.push(...read.stored);
    for (const uid of read.studies) studies.add(uid);
    result.studyInstanceUids = [...studies];
    result.refused.push(...read.refused);
    dropped.push(...read.dropped);
    result.unlisted += Math.max(0, batch.length - read.stored.length - read.refused.length - read.dropped.length);
  }
  return result;
}

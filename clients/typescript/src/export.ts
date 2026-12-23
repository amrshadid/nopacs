// SPDX-License-Identifier: Apache-2.0

import { Code } from "@connectrpc/connect";
import { codeFromString } from "@connectrpc/connect/protocol-connect";
import { request as httpRequest, type IncomingMessage } from "node:http";
import { request as httpsRequest, type RequestOptions } from "node:https";
import { StringDecoder } from "node:string_decoder";

import { assertSecure, resolveConnection, type NopacsClients } from "./core.js";
import { NopacsError, REQUEST_ID_HEADER } from "./errors.js";

/**
 * Options of {@link exportRows}. Name the server either by `client`, the one
 * made with `createNopacsClient` (its address, key and connection options are
 * reused), or by `baseUrl` and `key`; what is named here wins over what the
 * client holds.
 */
export interface ExportOptions {
  /** The client whose address, key and connection options are used; absent when `baseUrl` and `key` are given. */
  client?: NopacsClients;
  /** The server's address, such as `https://nopacs.example.org:8443`; absent when `client` holds it. */
  baseUrl?: string;
  /** The API key, `nopacs_<id>_<secret>`, with the reader role on the tenant; absent when `client` holds it. */
  key?: string;
  /** The tenant's name. */
  tenant: string;
  /** The search condition, such as `Modality == "MR"`; empty or absent for every row. */
  query?: string;
  /** What a row is: `"series"` (the default), `"study"` or `"patient"`. */
  level?: "series" | "study" | "patient";
  /** The search fields written after the level's fixed columns; absent for every indexed attribute of the level. */
  fields?: string[];
  /** `"csv"` (the default) or `"jsonl"`. */
  format?: "csv" | "jsonl";
  /**
   * CSV only: write a cell that starts like a formula (`=`, `+`, `-`, `@`)
   * with a leading apostrophe, for a file a person opens in a spreadsheet. It
   * changes those cells, a negative number among them, so leave it off for a
   * program.
   */
  spreadsheetSafe?: boolean;
  /**
   * The most rows to answer; the server stops there and the export is still
   * proved whole. Absent for every row that matches.
   */
  limit?: number;
  /** Node's own options for the connection, such as `{ ca }` for a private certificate authority, and `{ cert, key }` to present a TLS client certificate to a key bound to one. */
  nodeOptions?: RequestOptions;
  /** Send the key over plain `http:` to a host that is not this machine; off by default. */
  allowInsecure?: boolean;
  /** Milliseconds the connection may be silent before the export fails; 60000 when absent, 0 for no limit. */
  timeoutMs?: number;
  /** Cancels the export. */
  signal?: AbortSignal;
}

const ROWS_TRAILER = "nopacs-rows";
const COMPLETE_TRAILER = "nopacs-complete";
// An error answer is a short JSON object; a longer body is not one.
const MAX_ERROR_BODY = 64 * 1024;

const incomplete = (why: string, cause?: unknown) =>
  new NopacsError(Code.DataLoss, `the export is not whole: ${why}`, "", { cause });

/** What the request needs of the options, once the server is named. */
interface Opening {
  key: string;
  nodeOptions: RequestOptions | undefined;
  timeoutMs: number | undefined;
  signal: AbortSignal | undefined;
}

/** Makes the request and answers the response once its headers are in. */
function open(url: URL, options: Opening): Promise<IncomingMessage> {
  return new Promise((resolve, reject) => {
    const make = url.protocol === "https:" ? httpsRequest : httpRequest;
    const req = make(
      url,
      {
        ...options.nodeOptions,
        method: "GET",
        headers: { authorization: `Bearer ${options.key}`, "accept-encoding": "identity" },
        signal: options.signal,
      },
      resolve,
    );
    const timeoutMs = options.timeoutMs ?? 60_000;
    if (timeoutMs > 0) req.setTimeout(timeoutMs, () => req.destroy(new Error("the connection was silent too long")));
    req.on("error", reject);
    req.end();
  });
}

/** Reads a failed answer's JSON error into the client's error. */
async function refusal(res: IncomingMessage): Promise<NopacsError> {
  const requestId = String(res.headers[REQUEST_ID_HEADER] ?? "");
  const parts: Buffer[] = [];
  let size = 0;
  try {
    for await (const chunk of res) {
      size += (chunk as Buffer).length;
      if (size > MAX_ERROR_BODY) break;
      parts.push(chunk as Buffer);
    }
  } catch {
    // What was read is what there is.
  }
  res.destroy();
  return connectError(res.statusCode, requestId, Buffer.concat(parts));
}

/**
 * Reads the Connect protocol's JSON error (`{code, message, details}`) a plain
 * HTTP route answers into the client's error. A body that is not that (a
 * proxy's page) becomes `Code.Unknown` with the HTTP status as its message,
 * and the body is never repeated in it.
 */
export function connectError(status: number | undefined, requestId: string, body: Buffer): NopacsError {
  let code = Code.Unknown;
  let message = `HTTP status ${status}`;
  const details: { type: string; value: Uint8Array }[] = [];
  try {
    const answer = JSON.parse(body.toString("utf8")) as {
      code?: unknown;
      message?: unknown;
      details?: { type?: unknown; value?: unknown }[];
    };
    code = codeFromString(String(answer.code)) ?? Code.Unknown;
    if (typeof answer.message === "string") message = answer.message;
    for (const d of answer.details ?? []) {
      if (typeof d.type === "string" && typeof d.value === "string") {
        details.push({ type: d.type, value: new Uint8Array(Buffer.from(d.value, "base64")) });
      }
    }
  } catch {
    // A body that is not the server's error (a proxy's page) is not repeated.
  }
  return new NopacsError(code, message, requestId, { details });
}

/** The body's lines, each without its "\n", split on that character alone. */
async function* lines(res: IncomingMessage): AsyncGenerator<string> {
  const decoder = new StringDecoder("utf8");
  let pending = "";
  for await (const chunk of res) {
    pending += decoder.write(chunk as Buffer);
    const parts = pending.split("\n");
    pending = parts.pop()!;
    yield* parts;
  }
  pending += decoder.end();
  if (pending) yield pending;
}

/**
 * Reads CSV (RFC 4180) a piece of text at a time: a quoted cell may hold
 * commas, doubled quotes and line breaks; records end at a line break outside
 * quotes.
 */
class CsvReader {
  private cell = "";
  private row: string[] = [];
  private quoted = false;
  private afterQuote = false;
  private started = false;

  push(text: string): string[][] {
    const out: string[][] = [];
    for (const ch of text) {
      if (this.quoted) {
        if (this.afterQuote) {
          this.afterQuote = false;
          if (ch === '"') {
            this.cell += '"';
            continue;
          }
          this.quoted = false;
        } else if (ch === '"') {
          this.afterQuote = true;
          continue;
        } else {
          this.cell += ch;
          continue;
        }
      }
      if (ch === '"' && !this.started) {
        this.quoted = true;
        this.started = true;
      } else if (ch === ",") {
        this.row.push(this.cell);
        this.cell = "";
        this.started = false;
      } else if (ch === "\n") {
        if (this.cell.endsWith("\r")) this.cell = this.cell.slice(0, -1);
        this.row.push(this.cell);
        out.push(this.row);
        this.row = [];
        this.cell = "";
        this.started = false;
      } else {
        this.cell += ch;
        this.started = true;
      }
    }
    return out;
  }

  /** Answers the last record when the text ended without a line break; throws when it ended inside quotes. */
  end(): string[][] {
    if (this.quoted && !this.afterQuote) throw incomplete("the CSV ends inside a quoted cell");
    if (!this.started && this.row.length === 0) return [];
    this.row.push(this.cell);
    return [this.row];
  }
}

function checkEnd(res: IncomingMessage, format: string, rows: number): void {
  if (!res.complete) throw incomplete("the connection ended before the body did");
  const complete = res.trailers[COMPLETE_TRAILER];
  const counted = res.trailers[ROWS_TRAILER];
  if (complete === undefined && counted === undefined) {
    // JSON Lines proves its own end by its last line; CSV has only the trailers.
    if (format === "csv") throw incomplete("the answer ended without its trailers");
    return;
  }
  if (complete !== "true") throw incomplete("the answer's Nopacs-Complete trailer is not true");
  if (counted !== String(rows)) throw incomplete("the answer's Nopacs-Rows trailer counts a different number of rows than were read");
}

/**
 * Streams the rows of a search over a tenant, from the bulk route
 * `GET /tenants/<tenant>/export`, one object for each patient, study or series.
 *
 * With CSV each row is an object of strings keyed by the header, a field with
 * several values one string joined by a backslash. With JSON Lines it is the
 * parsed object: a field with several values is an array, a number a number,
 * a missing value `null`. The rows come as they are read; nothing is kept.
 *
 * The server proves the end of an export with the trailers `Nopacs-Rows` and
 * `Nopacs-Complete` (and, in JSON Lines, a last line). They are checked after
 * the last row, and the generator throws a {@link NopacsError} with
 * `Code.DataLoss` when they are missing or disagree with what was read, so a
 * server that stopped mid-answer cannot pass for a short result; the rows
 * already yielded then are not whole and should not be kept. A proxy that
 * drops trailers makes a CSV export fail for that reason.
 *
 * A refused request (a condition that does not parse, no grant) throws before
 * the first row with the same `code` and `reason` a call has. This uses
 * `node:http`, because `fetch` does not expose trailers, so it is on
 * `nopacs/node` only: the browser entry has no `exportRows`.
 *
 * @example
 * for await (const row of exportRows({ client, tenant: "lab1", query: 'Modality == "MR"', format: "jsonl" })) {
 *   console.log(row.patient, row.instances);
 * }
 */
export async function* exportRows(options: ExportOptions): AsyncGenerator<Record<string, unknown>> {
  const format = options.format ?? "csv";
  if (format !== "csv" && format !== "jsonl") throw new TypeError("format is 'csv' or 'jsonl'");
  const conn = resolveConnection<RequestOptions>(options);
  if (options.limit !== undefined && (!Number.isSafeInteger(options.limit) || options.limit < 1)) {
    throw new TypeError("limit is a whole number of at least 1, or absent for every row");
  }
  assertSecure(conn.baseUrl, conn.allowInsecure);
  const opening: Opening = {
    key: conn.key,
    nodeOptions: conn.nodeOptions,
    timeoutMs: options.timeoutMs ?? conn.timeoutMs,
    signal: options.signal,
  };
  const params = new URLSearchParams({ format, level: options.level ?? "series" });
  if (options.query) params.set("q", options.query);
  if (options.fields?.length) params.set("fields", options.fields.join(","));
  if (options.spreadsheetSafe) params.set("spreadsheet_safe", "true");
  if (options.limit !== undefined) params.set("limit", String(options.limit));
  const url = new URL(`/tenants/${encodeURIComponent(options.tenant)}/export?${params}`, conn.baseUrl);

  let res: IncomingMessage;
  try {
    res = await open(url, opening);
  } catch (err) {
    throw NopacsError.wrap(err);
  }
  if (res.statusCode !== 200) throw await refusal(res);
  let rows = 0;
  try {
    if (format === "csv") {
      const reader = new CsvReader();
      const decoder = new StringDecoder("utf8");
      let header: string[] | undefined;
      const records = function* (list: string[][]) {
        for (const record of list) {
          if (header === undefined) {
            header = record;
            continue;
          }
          if (record.length !== header.length) throw incomplete("a row has a different number of cells than the header");
          rows++;
          yield Object.fromEntries(header.map((name, i) => [name, record[i]!]));
        }
      };
      for await (const chunk of res) yield* records(reader.push(decoder.write(chunk as Buffer)));
      yield* records(reader.push(decoder.end()));
      yield* records(reader.end());
      if (header === undefined) throw incomplete("the answer has no header line");
    } else {
      let end: { rows?: unknown } | undefined;
      for await (const line of lines(res)) {
        if (end !== undefined) throw incomplete("data follows the end line");
        const row = JSON.parse(line) as Record<string, unknown>;
        if (row._end === true) {
          end = row;
          continue;
        }
        rows++;
        yield row;
      }
      if (end === undefined) throw incomplete("the JSON Lines answer has no end line");
      if (end.rows !== rows) throw incomplete("the end line counts a different number of rows than were read");
    }
  } catch (err) {
    if (err instanceof NopacsError) throw err;
    throw incomplete(`the connection broke or the data is malformed (${err instanceof Error ? err.name : "error"})`, err);
  } finally {
    // A reader that stops early, or a failure, must not leave the connection open.
    res.destroy();
  }
  checkEnd(res, format, rows);
}

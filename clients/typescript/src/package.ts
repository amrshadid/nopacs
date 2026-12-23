// SPDX-License-Identifier: Apache-2.0

import { Code } from "@connectrpc/connect";
import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { mkdir, open, readdir, readFile, rm, stat, writeFile, type FileHandle } from "node:fs/promises";
import { request as httpRequest, type IncomingHttpHeaders } from "node:http";
import { request as httpsRequest, type RequestOptions } from "node:https";
import { dirname, join, posix, resolve, sep } from "node:path";

import { MANIFEST_NAME } from "./download.js";
import { NopacsError } from "./errors.js";
import { connectError } from "./export.js";

/** How much one request asks for, in bytes: a smaller piece loses less to a break, a larger one costs fewer requests. */
export const PACKAGE_PIECE_BYTES = 4 * 1024 * 1024;

/** How many times a piece is asked again after the connection broke, before the error is the caller's. */
const ATTEMPTS = 5;

const BLOCK = 512;
const COPY = 1024 * 1024;

/** Options of {@link fetchPackage}. */
export interface FetchPackageOptions {
  /** Node's own options for the connection, such as `{ ca }` to trust a private certificate authority for an `https` link. */
  nodeOptions?: RequestOptions;
  /** Milliseconds one request may be silent before it fails; 60000 when absent. */
  timeoutMs?: number;
  /** Cancels the fetch. */
  signal?: AbortSignal;
  /** The most bytes the archive may have, checked before any is fetched; 64 GiB when absent. */
  maxBytes?: number;
  /** How many bytes one request asks for; 4 MiB when absent. A smaller piece loses less to a break. */
  pieceBytes?: number;
}

/** The default of `maxBytes`: a link is input, and a server that announces more must not fill the disk. */
export const PACKAGE_MAX_BYTES = 64 * 1024 ** 3;

/** What ties a partial archive to the link that made it, so a cut run of one package is never continued with the bytes of another. */
const LINK_MARK = "package.tar.link";

/** A failure that asking again may cure: the connection broke, the piece was short, or the server answered 5xx. */
class Broken extends Error {}

interface Answer {
  status: number;
  headers: IncomingHttpHeaders;
  body: Buffer;
}

/** Sends one request and answers it whole; a 4xx is the server's answer and throws a NopacsError, a break throws `Broken`. */
function send(url: URL, method: "HEAD" | "GET", headers: Record<string, string>, options: FetchPackageOptions): Promise<Answer> {
  return new Promise<Answer>((resolveAnswer, reject) => {
    const make = url.protocol === "https:" ? httpsRequest : httpRequest;
    const req = make(
      url,
      { ...options.nodeOptions, method, headers: { ...headers, "accept-encoding": "identity" }, signal: options.signal },
      (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (chunk: Buffer) => chunks.push(chunk));
        res.on("error", (err) => reject(new Broken(err.message)));
        res.on("end", () => {
          const status = res.statusCode ?? 0;
          const body = Buffer.concat(chunks);
          if (status >= 500) reject(new Broken(`the server answered ${status}`));
          else if (status >= 400) reject(connectError(status, String(res.headers["nopacs-request-id"] ?? ""), body));
          else resolveAnswer({ status, headers: res.headers, body });
        });
      },
    );
    const timeoutMs = options.timeoutMs ?? 60_000;
    if (timeoutMs > 0) req.setTimeout(timeoutMs, () => req.destroy(new Error("the connection was silent too long")));
    req.on("error", (err) => reject(options.signal?.aborted ? NopacsError.wrap(err) : new Broken(err.message)));
    req.end();
  });
}

/** The archive's length, by HEAD: what the ranges are cut from. */
async function sizeOf(url: URL, options: FetchPackageOptions): Promise<number> {
  const answer = await send(url, "HEAD", {}, options);
  if (answer.headers["accept-ranges"] !== "bytes") throw new NopacsError(Code.Unimplemented, "the server does not serve ranges");
  const total = Number(answer.headers["content-length"]);
  if (!Number.isSafeInteger(total) || total < 0) throw new NopacsError(Code.DataLoss, "the server did not say how long the package is");
  const most = options.maxBytes ?? PACKAGE_MAX_BYTES;
  if (total > most) throw new NopacsError(Code.ResourceExhausted, `the package is ${total} bytes, more than the ${most} allowed`);
  return total;
}

/**
 * Fetches the archive into `path` in ranges, resuming what a file already
 * holds: a file left by an earlier, cut run is continued from its end (the
 * bytes of a package never change, so a resumed range joins the same archive);
 * a file longer than the archive is started again. A broken connection asks
 * the piece again, up to five times; a 4xx (a revoked or ended link answers
 * 410) is an answer and is thrown at once. No redirect is followed, each
 * answer's `Content-Range` must be the range asked, and an archive longer than
 * `maxBytes` is refused before a byte is fetched. Answers the archive's length.
 */
export async function fetchArchive(
  link: string,
  path: string,
  options: FetchPackageOptions & { onRetry?: (offset: number) => void } = {},
): Promise<number> {
  const url = new URL(link);
  const piece = options.pieceBytes ?? PACKAGE_PIECE_BYTES;
  const total = await sizeOf(url, options).catch((err) => {
    throw err instanceof Broken ? new NopacsError(Code.Unavailable, `the package could not be fetched: ${err.message}`) : err;
  });
  let have = await stat(path).then((s) => s.size, () => 0);
  if (have > total) have = 0;
  const out = await open(path, have ? "r+" : "w");
  try {
    while (have < total) {
      const end = Math.min(have + piece, total) - 1;
      let body: Buffer | undefined;
      for (let attempt = 0; body === undefined; attempt++) {
        try {
          const answer = await send(url, "GET", { range: `bytes=${have}-${end}` }, options);
          if (answer.status !== 206) throw new NopacsError(Code.Unknown, `a range was answered ${answer.status}`);
          if (answer.headers["content-range"] !== `bytes ${have}-${end}/${total}`) {
            throw new NopacsError(Code.DataLoss, "a range answer is not the range asked");
          }
          if (answer.body.length !== end - have + 1) throw new Broken("the piece is short");
          body = answer.body;
        } catch (err) {
          if (!(err instanceof Broken)) throw err;
          if (attempt === ATTEMPTS - 1) throw new NopacsError(Code.Unavailable, `the package could not be fetched: ${err.message}`, "", { cause: err });
          options.onRetry?.(have);
        }
      }
      await out.write(body, 0, body.length, have);
      have += body.length;
    }
  } finally {
    await out.close();
  }
  return total;
}

interface Member {
  name: string;
  directory: boolean;
  size: number;
  /** Where its content starts in the archive. */
  offset: number;
}

const text = (block: Buffer, from: number, length: number): string => {
  const field = block.subarray(from, from + length);
  const nul = field.indexOf(0);
  return field.subarray(0, nul < 0 ? length : nul).toString("utf8");
};

/** A tar number: octal digits, or base 256 when the field's first byte has its high bit (a size past 8 GiB). */
function number(block: Buffer, from: number, length: number): number {
  const field = block.subarray(from, from + length);
  if (field[0]! & 0x80) {
    let n = field[0]! & 0x7f;
    for (const byte of field.subarray(1)) n = n * 256 + byte;
    return n;
  }
  const digits = text(block, from, length).trim();
  if (!/^[0-7]*$/.test(digits)) throw new Error("a header holds a number that is not octal");
  return digits === "" ? 0 : parseInt(digits, 8);
}

/** The `path` and `size` of a pax extended header's records, each `<length> <key>=<value>\n`. */
function paxRecords(data: Buffer): Record<string, string> {
  const out: Record<string, string> = {};
  let at = 0;
  while (at < data.length) {
    const space = data.indexOf(0x20, at);
    const length = Number(data.subarray(at, space).toString("ascii"));
    if (space < 0 || !Number.isSafeInteger(length) || length < 1 || at + length > data.length) throw new Error("a pax header is not well formed");
    const record = data.subarray(space + 1, at + length - 1).toString("utf8");
    const eq = record.indexOf("=");
    if (eq > 0) out[record.slice(0, eq)] = record.slice(eq + 1);
    at += length;
  }
  return out;
}

async function readAt(file: FileHandle, offset: number, length: number): Promise<Buffer> {
  const buffer = Buffer.alloc(length);
  const { bytesRead } = await file.read(buffer, 0, length, offset);
  if (bytesRead !== length) throw new Error("the archive ends inside a member");
  return buffer;
}

/** Reads every header of the archive, refusing what is not a plain file or folder, without reading any content. */
async function scan(file: FileHandle, length: number): Promise<Member[]> {
  const members: Member[] = [];
  let at = 0;
  let pax: Record<string, string> = {};
  let longName: string | undefined;
  while (at + BLOCK <= length) {
    const block = await readAt(file, at, BLOCK);
    at += BLOCK;
    if (block.every((b) => b === 0)) break;
    let sum = 0;
    for (let i = 0; i < BLOCK; i++) sum += i >= 148 && i < 156 ? 0x20 : block[i]!;
    if (sum !== number(block, 148, 8)) throw new Error("a header's checksum is wrong");
    const type = String.fromCharCode(block[156]! || 0x30);
    let size = number(block, 124, 12);
    if (type === "x" || type === "g" || type === "L") {
      if (size > 1024 * 1024) throw new Error("an extended header is too long");
      const data = await readAt(file, at, size);
      at += Math.ceil(size / BLOCK) * BLOCK;
      if (type === "x") pax = paxRecords(data);
      else if (type === "L") longName = text(data, 0, data.length);
      continue;
    }
    if (type !== "0" && type !== "5") throw new Error(`refusing archive member of type ${JSON.stringify(type)}`);
    if (pax.size !== undefined) size = Number(pax.size);
    const ustar = text(block, 257, 5) === "ustar";
    const prefix = ustar ? text(block, 345, 155) : "";
    const name = pax.path ?? longName ?? (prefix ? `${prefix}/${text(block, 0, 100)}` : text(block, 0, 100));
    pax = {};
    longName = undefined;
    if (!Number.isSafeInteger(size) || size < 0 || (type === "5" && size !== 0)) throw new Error("a member's size is not valid");
    members.push({ name, directory: type === "5", size, offset: at });
    at += Math.ceil(size / BLOCK) * BLOCK;
  }
  return members;
}

/**
 * Extracts a tar into `into` and answers the folder it made. A member whose
 * path leaves `into`, or that is not a plain file or folder, stops the
 * extraction before any file is written: an archive is input, however it was
 * made.
 */
export async function extractTar(archive: string, into: string): Promise<string> {
  await mkdir(into, { recursive: true });
  const root = resolve(into);
  const file = await open(archive, "r");
  try {
    const members = await scan(file, (await file.stat()).size);
    const tops = new Set<string>();
    const clean = members.map((m) => {
      const name = posix.normalize(m.name.replace(/\/+$/, ""));
      const target = resolve(root, name);
      if (m.name.includes("\0") || m.name.includes("\\") || name.startsWith("/") || name === ".." || name.startsWith("../") || !target.startsWith(root + sep)) {
        throw new Error(`refusing archive member ${JSON.stringify(m.name)}`);
      }
      tops.add(name.split("/")[0]!);
      return { ...m, target };
    });
    if (tops.size !== 1) throw new Error("the archive holds more than the package's one folder");
    for (const m of clean) {
      if (m.directory) {
        await mkdir(m.target, { recursive: true });
        continue;
      }
      await mkdir(dirname(m.target), { recursive: true });
      const out = await open(m.target, "w");
      try {
        for (let done = 0; done < m.size; ) {
          const piece = await readAt(file, m.offset + done, Math.min(COPY, m.size - done));
          await out.write(piece);
          done += piece.length;
        }
      } finally {
        await out.close();
      }
    }
    return join(root, [...tops][0]!);
  } finally {
    await file.close();
  }
}

async function sha256Of(path: string): Promise<string> {
  const hash = createHash("sha256");
  for await (const chunk of createReadStream(path)) hash.update(chunk as Buffer);
  return hash.digest("hex");
}

/**
 * Checks every file the manifest names against its SHA-256 and answers how
 * many. The manifest is `manifest-sha256.txt` in the folder: a line of the
 * hash, two spaces and a path, as `sha256sum -c` reads it. A file the
 * manifest does not name, a missing file or a different hash throws.
 */
export async function verifyFolder(folder: string): Promise<number> {
  const manifest = await readFile(join(folder, MANIFEST_NAME), "utf8");
  const listed = new Set<string>();
  for (const line of manifest.split("\n").filter((l) => l !== "")) {
    const at = line.indexOf("  ");
    const want = line.slice(0, at);
    const name = line.slice(at + 2);
    if (at !== 64 || !name || posix.normalize(name) !== name || name.startsWith("/") || name.startsWith("..")) {
      throw new Error(`cannot read the manifest line ${JSON.stringify(line)}`);
    }
    if ((await sha256Of(join(folder, name))) !== want) throw new Error(`${name} does not match its SHA-256`);
    listed.add(name);
  }
  const found = new Set(
    (await readdir(folder, { recursive: true, withFileTypes: true }))
      .filter((e) => e.isFile())
      .map((e) => join(e.parentPath, e.name).slice(folder.length + 1).split(sep).join("/")),
  );
  found.delete(MANIFEST_NAME);
  const differ = [...found].filter((n) => !listed.has(n)).concat([...listed].filter((n) => !found.has(n)));
  if (differ.length > 0) throw new Error(`the manifest and the files differ: ${differ.slice(0, 5).join(", ")}`);
  return listed.size;
}

/**
 * Fetches a package by its link alone, extracts it into `dest` and checks it.
 *
 * The link is one a platform got from `client.downloads.createPackage` (its
 * part's `url` joined to the server's address). It is the credential: nothing
 * here holds a key. The archive is fetched in ranges and kept as `package.tar`
 * in `dest` until the check passes, so a call made again after a cut run
 * resumes it. The files are extracted into `dest/files` and each is checked
 * against the SHA-256 in the package's manifest (`manifest-sha256.txt`, as
 * `sha256sum -c` reads it); a member that leaves the folder, a file the
 * manifest does not list and a file that does not match are refused. Only the
 * plain layout is read. Answers the number of files checked.
 *
 * Throws a `TypeError` for a link that is not an `http` or `https` URL, and a
 * {@link NopacsError} when the server refused the link (a revoked or ended
 * link, 410, is not asked again), the connection broke more often than a piece
 * is asked again (`Code.Unavailable`), the archive is longer than `maxBytes`
 * (`Code.ResourceExhausted`), or the archive or its manifest is not as
 * described (`Code.DataLoss`); the Python client raises the same codes. When
 * the extraction or the check fails the archive is deleted, so the next call
 * fetches afresh; after a broken connection it is kept with a note of its link
 * and resumed by a call with the same link (another link starts again).
 *
 * This uses `node:http` and `node:fs`, so it is on `nopacs/node` only: the
 * browser entry has no `fetchPackage`.
 */
export async function fetchPackage(link: string, dest: string, options: FetchPackageOptions = {}): Promise<number> {
  let url: URL;
  try {
    url = new URL(link);
  } catch {
    throw new TypeError("the link is a URL");
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") throw new TypeError("the link is a URL");
  await mkdir(dest, { recursive: true });
  const archive = join(dest, "package.tar");
  const mark = join(dest, LINK_MARK);
  const digest = createHash("sha256").update(link).digest("hex");
  const marked = await readFile(mark, "utf8").catch(() => undefined);
  if (marked !== digest) await rm(archive, { force: true });
  await writeFile(mark, digest);
  await fetchArchive(link, archive, options);
  const files = join(dest, "files");
  try {
    await rm(files, { recursive: true, force: true });
    const folder = await extractTar(archive, files);
    const count = await verifyFolder(folder);
    await rm(archive);
    await rm(mark, { force: true });
    return count;
  } catch (err) {
    // A whole archive that fails is not resumed: the next call would find it
    // complete and fail the same way, so it is fetched afresh.
    await rm(archive, { force: true });
    await rm(mark, { force: true });
    if (err instanceof NopacsError) throw err;
    throw new NopacsError(Code.DataLoss, `the package is not whole: ${err instanceof Error ? err.message : "error"}`, "", { cause: err });
  }
}

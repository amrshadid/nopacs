// SPDX-License-Identifier: Apache-2.0

import { Code } from "@connectrpc/connect";
import { createHash, type Hash } from "node:crypto";
import { createReadStream } from "node:fs";
import { mkdir, open, rename, rm, stat, writeFile, type FileHandle } from "node:fs/promises";
import { basename, join } from "node:path";

import type { NopacsClients } from "./core.js";
import { NopacsError } from "./errors.js";

/** The file, beside the instances, that lists them in the format `sha256sum -c` reads. */
export const MANIFEST_NAME = "manifest-sha256.txt";

// An instance id is at most 64 bytes of these characters (data.proto), which is
// also what makes it safe as a file name; "." and ".." are the two such names
// that are not.
const INSTANCE_ID = /^[A-Za-z0-9._-]{1,64}$/;

/** One instance written and checked. */
export interface DownloadedFile {
  instanceId: string;
  /** Where it was written. */
  path: string;
  length: number;
  /** Its SHA-256, lowercase hexadecimal. */
  sha256: string;
  revision: number;
}

/** What a call wrote and checked: `files` holds every instance of what was asked for. */
export interface Download {
  /** The SHA-256 of the manifest the server read the series from, lowercase hexadecimal (of the last series when more than one was asked for). */
  manifestSha256: string;
  files: DownloadedFile[];
  /** How many of `files` were already on disk, whole and checked, and were not fetched again. */
  resumed: number;
}

/** What {@link downloadSeries} takes. */
export interface DownloadSeriesOptions {
  tenant: string;
  patientLabel: string;
  studyLabel: string;
  seriesLabel: string;
  /** The directory the files are written into; made when absent. */
  directory: string;
  /** Cancels the download. */
  signal?: AbortSignal;
}

/** What {@link download} takes. */
export interface DownloadOptions {
  tenant: string;
  patientLabel: string;
  /** Empty for every study of the patient. */
  studyLabel?: string;
  /** Empty for every series of the study; needs `studyLabel`. */
  seriesLabel?: string;
  /** The directory the series' folders are made in; made when absent. */
  directory: string;
  /** Continue a cut download: fetch only what is not yet whole under `directory`. True when absent. */
  resume?: boolean;
  /** Cancels the download. */
  signal?: AbortSignal;
}

const bad = (message: string) => new NopacsError(Code.DataLoss, message);

interface Open {
  id: string;
  length: number;
  sha256: string;
  revision: number;
  handle: FileHandle;
  hash: Hash;
  size: number;
  part: string;
  key: string;
}

interface Info {
  study: string;
  series: string;
  dir: string;
  count: bigint;
  manifest: string;
}

// A label as one safe directory name: characters outside A-Za-z0-9._- are
// percent-encoded, and a leading dot too.
function folder(label: string): string {
  const name = [...new TextEncoder().encode(label)]
    .map((b) => {
      const c = String.fromCharCode(b);
      return /[A-Za-z0-9._-]/.test(c) ? c : `%${b.toString(16).toUpperCase().padStart(2, "0")}`;
    })
    .join("");
  return name.startsWith(".") ? `%2E${name.slice(1)}` : name;
}

async function sha256OfFile(path: string): Promise<string> {
  const hash = createHash("sha256");
  for await (const block of createReadStream(path)) hash.update(block as Buffer);
  return hash.digest("hex");
}

/**
 * Writes the instances of one series into a directory, each checked as it
 * arrives.
 *
 * The files come from `data.readFiles`, which announces each with its length
 * and SHA-256 before its bytes. Each is written beside its final name
 * (`<instance id>.dcm.part`) while its bytes are hashed, and renamed only when
 * its length and SHA-256 are the announced ones; one that differs is deleted
 * and the call throws a {@link NopacsError} with `Code.DataLoss`, as does a
 * stream that ends inside an instance or short of the series' instance count.
 * Nothing is left under a name that looks whole unless it was checked; a file
 * already checked stays when a later one fails, and with no
 * `manifest-sha256.txt` beside it the series is known to be incomplete. After
 * every file is in, the manifest lists them in the format `sha256sum -c` (or
 * `shasum -a 256 -c`) reads, which checks them again with a tool that is not
 * this client.
 *
 * A series is downloaded whole each time: a call that failed is made again.
 * {@link download} takes a study or a patient and resumes.
 */
export async function downloadSeries(clients: NopacsClients, options: DownloadSeriesOptions): Promise<Download> {
  return run(clients, options, true, false);
}

/**
 * Writes a patient's, a study's or a series' instances under a directory, each
 * checked, resuming where an earlier call stopped.
 *
 * The deepest label given is what is downloaded. Each series goes into
 * `<directory>/<study label>/<series label>/`, the labels' unsafe characters
 * percent-encoded, and gets its own `manifest-sha256.txt` once all its
 * instances are in, as {@link downloadSeries} writes it.
 *
 * With `resume` (the default) the call first reads what the server would send
 * (the announcements alone, no bytes), checks the files already under the
 * directory against them by length and SHA-256, and asks the stream to continue
 * after the last instance of the unbroken run of files that are whole, which is
 * how a cut download stops: a call that failed, a process that was killed, is
 * made again with the same arguments. A file under its name that is not the
 * announced one is fetched again. With `resume: false` every instance is
 * fetched.
 */
export async function download(clients: NopacsClients, options: DownloadOptions): Promise<Download> {
  if (options.seriesLabel && !options.studyLabel) throw new TypeError("a series needs its studyLabel");
  return run(
    clients,
    { ...options, studyLabel: options.studyLabel ?? "", seriesLabel: options.seriesLabel ?? "" },
    false,
    options.resume ?? true,
  );
}

async function run(
  clients: NopacsClients,
  options: DownloadSeriesOptions & { signal?: AbortSignal },
  flat: boolean,
  resume: boolean,
): Promise<Download> {
  await mkdir(options.directory, { recursive: true });
  const base = {
    tenant: options.tenant,
    patientLabel: options.patientLabel,
    studyLabel: options.studyLabel,
    seriesLabel: options.seriesLabel,
  };
  const seriesDir = (study: string, series: string) =>
    flat ? options.directory : join(options.directory, folder(study), folder(series));
  const keyOf = (study: string, series: string) => JSON.stringify([study, series]);

  const info = new Map<string, Info>();
  const kept: { key: string; file: DownloadedFile }[] = [];
  const fetched: { key: string; file: DownloadedFile }[] = [];
  let startAfter: { studyLabel: string; seriesLabel: string; instanceId: string } | undefined;

  const setSeries = (m: { studyLabel: string; seriesLabel: string; instanceCount: bigint; manifestSha256: string }) => {
    const key = keyOf(m.studyLabel, m.seriesLabel);
    info.set(key, {
      study: m.studyLabel,
      series: m.seriesLabel,
      dir: seriesDir(m.studyLabel, m.seriesLabel),
      count: m.instanceCount,
      manifest: m.manifestSha256,
    });
    return key;
  };

  if (resume) {
    const items: { key: string; study: string; series: string; ann: ArchivedFileLike }[] = [];
    let key: string | undefined;
    let study = "";
    let series = "";
    for await (const message of clients.data.readFiles({ ...base, announceOnly: true }, { signal: options.signal })) {
      const part = message.part;
      if (part.case === "series") {
        key = setSeries(part.value);
        study = part.value.studyLabel;
        series = part.value.seriesLabel;
      } else if (part.case === "file" && key !== undefined) {
        items.push({ key, study, series, ann: part.value });
      }
    }
    for (const it of items) {
      const ann = it.ann;
      if (!INSTANCE_ID.test(ann.instanceId) || ann.instanceId === "." || ann.instanceId === "..") break;
      const path = join(info.get(it.key)!.dir, `${ann.instanceId}.dcm`);
      try {
        if (BigInt((await stat(path)).size) !== ann.length || (await sha256OfFile(path)) !== ann.sha256) break;
      } catch {
        break;
      }
      kept.push({
        key: it.key,
        file: { instanceId: ann.instanceId, path, length: Number(ann.length), sha256: ann.sha256, revision: ann.revision },
      });
    }
    if (kept.length > 0) {
      const last = items[kept.length - 1]!;
      startAfter = { studyLabel: last.study, seriesLabel: last.series, instanceId: last.ann.instanceId };
    }
    if (items.length > 0 && kept.length === items.length) return finish(info, kept, fetched, flat);
  }

  const stream = clients.data.readFiles({ ...base, startAfter }, { signal: options.signal });
  let key: string | undefined;
  let current: Open | undefined;

  const finishFile = async () => {
    const c = current;
    if (!c) return;
    current = undefined;
    await c.handle.close();
    if (c.size !== c.length) {
      await rm(c.part, { force: true });
      throw bad(`an instance ended after ${c.size} of its ${c.length} bytes`);
    }
    if (c.hash.digest("hex") !== c.sha256) {
      await rm(c.part, { force: true });
      throw bad("an instance's bytes do not match the SHA-256 the server announced for it");
    }
    const path = c.part.slice(0, -".part".length);
    await rename(c.part, path);
    fetched.push({ key: c.key, file: { instanceId: c.id, path, length: c.length, sha256: c.sha256, revision: c.revision } });
  };

  try {
    for await (const message of stream) {
      const part = message.part;
      if (part.case === "series") {
        await finishFile();
        key = setSeries(part.value);
        await mkdir(info.get(key)!.dir, { recursive: true });
      } else if (part.case === "file") {
        await finishFile();
        const ann = part.value;
        if (key === undefined) throw bad("an instance was announced before its series' marker");
        if (!INSTANCE_ID.test(ann.instanceId) || ann.instanceId === "." || ann.instanceId === "..") {
          throw bad("the server announced an instance id that is not a safe file name");
        }
        if (!/^[0-9a-f]{64}$/.test(ann.sha256) || ann.length < 0n || ann.length > BigInt(Number.MAX_SAFE_INTEGER)) {
          throw bad("the server announced an instance without a valid length and SHA-256");
        }
        const path = join(info.get(key)!.dir, `${ann.instanceId}.dcm.part`);
        current = {
          id: ann.instanceId,
          length: Number(ann.length),
          sha256: ann.sha256,
          revision: ann.revision,
          handle: await open(path, "w"),
          hash: createHash("sha256"),
          size: 0,
          part: path,
          key,
        };
      } else if (part.case === "chunk") {
        const c = current;
        if (!c) throw bad("bytes arrived before any instance was announced");
        const { offset, data } = part.value;
        if (offset !== BigInt(c.size)) throw bad("a chunk does not follow the bytes before it");
        if (c.size + data.length > c.length) throw bad("an instance sent more bytes than it announced");
        await c.handle.write(data);
        c.hash.update(data);
        c.size += data.length;
      }
    }
    await finishFile();
  } catch (err) {
    if (current) {
      await current.handle.close().catch(() => {});
      await rm(current.part, { force: true });
    }
    throw err;
  }
  return finish(info, kept, fetched, flat);
}

type ArchivedFileLike = { instanceId: string; length: bigint; sha256: string; revision: number };

// Checks each series is whole, writes its manifest, and answers.
async function finish(
  info: Map<string, Info>,
  kept: { key: string; file: DownloadedFile }[],
  fetched: { key: string; file: DownloadedFile }[],
  flat: boolean,
): Promise<Download> {
  if (flat && info.size === 0) throw bad("the series' marker never arrived");
  const bySeries = new Map<string, Map<string, DownloadedFile>>();
  for (const { key, file } of [...kept, ...fetched]) {
    if (!bySeries.has(key)) bySeries.set(key, new Map());
    bySeries.get(key)!.set(file.instanceId, file);
  }
  let last = "";
  for (const [key, series] of info) {
    const files = bySeries.get(key) ?? new Map<string, DownloadedFile>();
    if (BigInt(files.size) !== series.count) throw bad(`the series has ${series.count} instances and ${files.size} arrived`);
    const sorted = [...files.values()].sort((a, b) => (a.instanceId < b.instanceId ? -1 : a.instanceId > b.instanceId ? 1 : 0));
    const listing = sorted.map((f) => `${f.sha256}  ${basename(f.path)}\n`).join("");
    await mkdir(series.dir, { recursive: true });
    const tmp = join(series.dir, `${MANIFEST_NAME}.part`);
    await writeFile(tmp, listing, "utf8");
    await rename(tmp, join(series.dir, MANIFEST_NAME));
    last = series.manifest;
  }
  return { manifestSha256: last, files: [...kept, ...fetched].map((e) => e.file), resumed: kept.length };
}

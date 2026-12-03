import { Code } from "@connectrpc/connect";
import { createHash, type Hash } from "node:crypto";
import { mkdir, open, rename, rm, writeFile, type FileHandle } from "node:fs/promises";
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

/** A series written and checked. */
export interface Download {
  /** The SHA-256 of the manifest the server read the series from, lowercase hexadecimal. */
  manifestSha256: string;
  files: DownloadedFile[];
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
 * Whole studies and patients, resuming and a BagIt bag are the `nopacs
 * download` command's.
 */
export async function downloadSeries(clients: NopacsClients, options: DownloadSeriesOptions): Promise<Download> {
  await mkdir(options.directory, { recursive: true });
  const stream = clients.data.readFiles(
    {
      tenant: options.tenant,
      patientLabel: options.patientLabel,
      studyLabel: options.studyLabel,
      seriesLabel: options.seriesLabel,
    },
    { signal: options.signal },
  );
  const done: DownloadedFile[] = [];
  let manifestSha256 = "";
  let expected = -1n;
  let current: Open | undefined;

  const finish = async () => {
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
    done.push({ instanceId: c.id, path, length: c.length, sha256: c.sha256, revision: c.revision });
  };

  try {
    for await (const message of stream) {
      const part = message.part;
      if (part.case === "series") {
        await finish();
        manifestSha256 = part.value.manifestSha256;
        expected = part.value.instanceCount;
      } else if (part.case === "file") {
        await finish();
        const ann = part.value;
        if (expected < 0n) throw bad("an instance was announced before its series' marker");
        if (!INSTANCE_ID.test(ann.instanceId) || ann.instanceId === "." || ann.instanceId === "..") {
          throw bad("the server announced an instance id that is not a safe file name");
        }
        if (!/^[0-9a-f]{64}$/.test(ann.sha256) || ann.length < 0n || ann.length > BigInt(Number.MAX_SAFE_INTEGER)) {
          throw bad("the server announced an instance without a valid length and SHA-256");
        }
        const path = join(options.directory, `${ann.instanceId}.dcm.part`);
        current = {
          id: ann.instanceId,
          length: Number(ann.length),
          sha256: ann.sha256,
          revision: ann.revision,
          handle: await open(path, "w"),
          hash: createHash("sha256"),
          size: 0,
          part: path,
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
    await finish();
  } catch (err) {
    if (current) {
      await current.handle.close().catch(() => {});
      await rm(current.part, { force: true });
    }
    throw err;
  }
  if (expected < 0n) throw bad("the series' marker never arrived");
  if (BigInt(done.length) !== expected) throw bad(`the series has ${expected} instances and ${done.length} arrived`);
  const sorted = [...done].sort((a, b) => (a.instanceId < b.instanceId ? -1 : a.instanceId > b.instanceId ? 1 : 0));
  const listing = sorted.map((f) => `${f.sha256}  ${basename(f.path)}\n`).join("");
  const tmp = join(options.directory, `${MANIFEST_NAME}.part`);
  await writeFile(tmp, listing, "utf8");
  await rename(tmp, join(options.directory, MANIFEST_NAME));
  return { manifestSha256, files: done };
}

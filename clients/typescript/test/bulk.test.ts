// SPDX-License-Identifier: Apache-2.0

import { createHash } from "node:crypto";
import { mkdtempSync, readdirSync, readFileSync, rmSync, statSync, unlinkSync, writeFileSync } from "node:fs";
import { createServer, type Server as HttpServer, type ServerResponse } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, afterEach, beforeAll, describe, expect, inject, it } from "vitest";

import { Code, download, downloadSeries, exportRows, MANIFEST_NAME, NopacsError, pages, createNopacsClient, type NopacsClients } from "../src/node.js";
import { findStorescu, sha256, startArchive, TENANT } from "./archive.js";
import type { Server } from "./server.js";

const storescu = findStorescu();
const sha = (b: string) => createHash("sha256").update(b).digest("hex");

/** Every .dcm file under a directory. */
function dcmFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((n) => {
    const p = join(dir, n);
    return statSync(p).isDirectory() ? dcmFiles(p) : p.endsWith(".dcm") ? [p] : [];
  });
}

async function collect<T>(it: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = [];
  for await (const row of it) out.push(row);
  return out;
}

async function failure(fn: () => Promise<unknown>): Promise<NopacsError> {
  try {
    await fn();
  } catch (err) {
    expect(err).toBeInstanceOf(NopacsError);
    return err as NopacsError;
  }
  throw new Error("the call did not fail");
}

describe.skipIf(!storescu)("export and download against an archived study", () => {
  let server: Server;
  let baseUrl: string;
  let reader: NopacsClients;
  let work: string;

  beforeAll(async () => {
    server = await startArchive(inject("binary"), inject("repo"), storescu!);
    baseUrl = `http://${server.address}`;
    reader = createNopacsClient({ baseUrl, key: server.key });
    work = mkdtempSync(join(tmpdir(), "nopacs-ts-bulk."));
    for (let i = 0; i < 300; i++) {
      let n = 0n;
      for await (const s of pages(reader.catalog.listPatients, { tenant: TENANT }, "patients")) n += s.instanceCount;
      if (n === 3n) return;
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error("the study was not archived in 30 seconds");
  });

  afterAll(async () => {
    rmSync(work, { recursive: true, force: true });
    await server?.close();
  });

  const base = () => ({ baseUrl, key: server.key, tenant: TENANT });

  it("takes the server, the key and the connection from the client it is given, with the same rows as naming them again", async () => {
    const named = await collect(exportRows({ ...base(), format: "jsonl", fields: ["Modality"] }));
    const viaClient = await collect(exportRows({ client: reader, tenant: TENANT, format: "jsonl", fields: ["Modality"] }));
    expect(viaClient).toEqual(named);
    expect(viaClient).toHaveLength(2);
    // What the call names wins over what the client holds: a key the server does not know is refused.
    const wrong = await failure(() => collect(exportRows({ client: reader, tenant: TENANT, key: `nopacs_${"1".repeat(12)}_${"2".repeat(40)}` })));
    expect(wrong.code).toBe(Code.Unauthenticated);
    // A client with neither an address nor a call that names one cannot be reached.
    await expect(collect(exportRows({ tenant: TENANT }))).rejects.toThrow(TypeError);
  });

  it("streams the rows of a search as JSON Lines", async () => {
    const rows = await collect(exportRows({ ...base(), query: 'Modality == "CT"', format: "jsonl", fields: ["Modality"] }));
    expect(rows).toHaveLength(2);
    expect(rows.map((r) => Number(r.instances)).sort()).toEqual([1, 2]);
    expect(new Set(rows.map((r) => r.Modality))).toEqual(new Set(["CT"]));
    expect(await collect(exportRows({ ...base(), query: 'Modality == "MR"', format: "jsonl" }))).toEqual([]);
  });

  it("streams the same rows as CSV, with its trailers checked", async () => {
    const csv = await collect(exportRows({ ...base(), level: "study", fields: ["study.date"] }));
    const jsonl = await collect(exportRows({ ...base(), level: "study", format: "jsonl", fields: ["study.date"] }));
    expect(csv).toHaveLength(1);
    expect(jsonl).toHaveLength(1);
    expect(csv[0]!.patient).toBe(jsonl[0]!.patient);
    expect(csv[0]!.series).toBe(String(jsonl[0]!.series));
    expect(csv[0]!["study.date"]).toBe(jsonl[0]!["study.date"]);
    expect((await collect(exportRows({ ...base(), level: "patient" }))).map((r) => r.instances)).toEqual(["3"]);
    expect(await collect(exportRows({ ...base(), fields: ["Modality"], spreadsheetSafe: true }))).toHaveLength(2);
  });

  it("stops at the limit, still proved whole, and refuses a limit below one", async () => {
    expect(await collect(exportRows({ ...base(), format: "jsonl", limit: 1 }))).toHaveLength(1);
    expect(await collect(exportRows({ ...base(), limit: 1 }))).toHaveLength(1);
    expect(await collect(exportRows({ ...base(), format: "jsonl", limit: 10 }))).toHaveLength(2);
    for (const bad of [0, -1, 1.5]) {
      await expect(collect(exportRows({ ...base(), limit: bad }))).rejects.toThrow(TypeError);
    }
  });

  it("throws the client's error for a refused request, before any row", async () => {
    const bad = await failure(() => collect(exportRows({ ...base(), query: "Modality ===" })));
    expect(bad.code).toBe(Code.InvalidArgument);
    expect(bad.requestId).not.toBe("");
    expect(bad.reason).toBe("INVALID_ARGUMENT");
    const missing = await failure(() => collect(exportRows({ ...base(), tenant: "no-such-tenant" })));
    expect([Code.NotFound, Code.PermissionDenied]).toContain(missing.code);
    const wrongKey = await failure(() => collect(exportRows({ ...base(), key: `nopacs_${"1".repeat(12)}_${"2".repeat(40)}` })));
    expect(wrongKey.code).toBe(Code.Unauthenticated);
    const unsafeJsonl = await failure(() => collect(exportRows({ ...base(), format: "jsonl", spreadsheetSafe: true })));
    expect(unsafeJsonl.code).toBe(Code.InvalidArgument);
  });

  /** The series with two instances, named by its labels. */
  async function twoInstanceSeries() {
    for await (const sub of pages(reader.catalog.listPatients, { tenant: TENANT }, "patients")) {
      for await (const ses of pages(reader.catalog.listStudies, { tenant: TENANT, patientLabel: sub.label }, "studies")) {
        for await (const series of pages(reader.catalog.listSeries, { tenant: TENANT, patientLabel: sub.label, studyLabel: ses.label }, "series")) {
          if (series.instanceCount === 2n) return { patientLabel: sub.label, studyLabel: ses.label, seriesLabel: series.label, series };
        }
      }
    }
    throw new Error("no series with two instances");
  }

  it("downloads a series checked, and the files are what lies on the storage", async () => {
    const { series, ...labels } = await twoInstanceSeries();
    const directory = join(work, "series");
    const result = await downloadSeries(reader, { tenant: TENANT, ...labels, directory });
    expect(result.manifestSha256).toBe(series.manifestSha256);
    expect(result.files).toHaveLength(2);
    const onDisk = new Set(dcmFiles(join(server.work, "roots", TENANT, "data")).map((f) => sha256(readFileSync(f))));
    expect(readdirSync(directory).sort()).toEqual([MANIFEST_NAME, ...result.files.map((f) => f.path.slice(directory.length + 1))].sort());
    for (const f of result.files) {
      const data = readFileSync(f.path);
      expect(data.length).toBe(f.length);
      expect(sha256(data)).toBe(f.sha256);
      expect(onDisk.has(f.sha256)).toBe(true);
    }
    const listed = readFileSync(join(directory, MANIFEST_NAME), "utf8").trim().split("\n").map((l) => l.split("  ") as [string, string]);
    expect(Object.fromEntries(listed.map(([h, n]) => [n, h]))).toEqual(Object.fromEntries(result.files.map((f) => [f.path.slice(directory.length + 1), f.sha256])));
  });

  it("downloads a study and a patient into one folder per series, each with its manifest", async () => {
    const { series, ...labels } = await twoInstanceSeries();
    const onDisk = new Set(dcmFiles(join(server.work, "roots", TENANT, "data")).map((f) => sha256(readFileSync(f))));
    for (const [name, extra] of [["study", { studyLabel: labels.studyLabel }], ["patient", {}]] as const) {
      const directory = join(work, name);
      const result = await download(reader, { tenant: TENANT, patientLabel: labels.patientLabel, ...extra, directory });
      expect(result.files).toHaveLength(3);
      expect(result.resumed).toBe(0);
      expect(new Set(result.files.map((f) => f.sha256))).toEqual(onDisk);
      const dirs = readdirSync(join(directory, labels.studyLabel));
      expect(dirs).toHaveLength(2);
      for (const d of dirs) {
        const dir = join(directory, labels.studyLabel, d);
        const listed = readFileSync(join(dir, MANIFEST_NAME), "utf8").trim().split("\n").map((l) => l.split("  ") as [string, string]);
        expect(listed.length).toBeGreaterThan(0);
        for (const [h, n] of listed) expect(sha256(readFileSync(join(dir, n)))).toBe(h);
      }
    }
    await expect(download(reader, { tenant: TENANT, patientLabel: labels.patientLabel, seriesLabel: "s", directory: join(work, "bad") })).rejects.toThrow(TypeError);
  });

  it("resumes a cut download with only what is missing", async () => {
    const { patientLabel } = await twoInstanceSeries();
    const directory = join(work, "resume");
    await download(reader, { tenant: TENANT, patientLabel, directory });
    const files = dcmFiles(directory).sort();
    expect(files).toHaveLength(3);
    const before = files.map((f) => statSync(f).mtimeMs);

    let again = await download(reader, { tenant: TENANT, patientLabel, directory });
    expect(again.resumed).toBe(3);
    expect(files.map((f) => statSync(f).mtimeMs)).toEqual(before);

    const last = files[2]!;
    unlinkSync(last);
    unlinkSync(join(last, "..", MANIFEST_NAME));
    again = await download(reader, { tenant: TENANT, patientLabel, directory });
    expect(again.resumed).toBe(2);
    expect(again.files).toHaveLength(3);
    expect(statSync(join(last, "..", MANIFEST_NAME)).isFile()).toBe(true);

    const original = readFileSync(files[1]!);
    const damaged = Buffer.from(original);
    damaged[damaged.length - 1] = damaged[damaged.length - 1]! ^ 1;
    writeFileSync(files[1]!, damaged);
    again = await download(reader, { tenant: TENANT, patientLabel, directory });
    expect(again.resumed).toBe(1);
    expect(readFileSync(files[1]!).equals(original)).toBe(true);

    expect((await download(reader, { tenant: TENANT, patientLabel, directory, resume: false })).resumed).toBe(0);
  });

  it("reports a series that does not exist as not found, and writes nothing", async () => {
    const directory = join(work, "none");
    const err = await failure(() => downloadSeries(reader, { tenant: TENANT, patientLabel: "nope", studyLabel: "nope", seriesLabel: "nope", directory }));
    expect(err.code).toBe(Code.NotFound);
    expect(readdirSync(directory)).toEqual([]);
  });
});

describe("an export that is not whole", () => {
  let http: HttpServer | undefined;
  afterEach(() => new Promise<void>((resolve) => (http ? http.close(() => resolve()) : resolve())));

  /** A server that answers one export with whatever `answer` writes: a stand-in that cheats. */
  async function canned(answer: (res: ServerResponse) => void): Promise<string> {
    http = createServer((_, res) => answer(res));
    await new Promise<void>((resolve) => http!.listen(0, "127.0.0.1", resolve));
    const { port } = http.address() as { port: number };
    return `http://127.0.0.1:${port}`;
  }
  const options = (baseUrl: string, format: "csv" | "jsonl" = "csv") => ({ baseUrl, key: `nopacs_${"1".repeat(12)}_${"2".repeat(40)}`, tenant: "t", format });
  const chunked = (res: ServerResponse, type: string, chunks: string[], trailers?: Record<string, string>) => {
    res.writeHead(200, { "Content-Type": type, "Transfer-Encoding": "chunked", ...(trailers ? { Trailer: Object.keys(trailers).join(", ") } : {}) });
    for (const c of chunks) res.write(c);
    if (trailers) res.addTrailers(trailers);
    res.end();
  };
  const GOOD = { "Nopacs-Rows": "2", "Nopacs-Complete": "true" };

  it("reads awkward CSV cells exactly: quotes, commas, line breaks and U+2028", async () => {
    const table = 'patient,note\r\ns1,"a ""quoted"", cell"\r\ns2,"two\r\nlines here"\r\n';
    const cut = Math.floor(table.length / 2);
    const url = await canned((res) => chunked(res, "text/csv", [table.slice(0, cut), table.slice(cut)], GOOD));
    expect(await collect(exportRows(options(url)))).toEqual([
      { patient: "s1", note: 'a "quoted", cell' },
      { patient: "s2", note: "two\r\nlines here" },
    ]);
  });

  const withoutProof: [string, Record<string, string> | undefined][] = [
    ["no trailers", undefined],
    ["no complete flag", { "Nopacs-Rows": "2" }],
    ["a complete flag that is false", { "Nopacs-Rows": "2", "Nopacs-Complete": "false" }],
    ["a wrong count", { "Nopacs-Rows": "3", "Nopacs-Complete": "true" }],
  ];
  for (const [name, trailers] of withoutProof) {
    it(`refuses a CSV with ${name}`, async () => {
      const url = await canned((res) => chunked(res, "text/csv", ["a,b\r\n1,2\r\n3,4\r\n"], trailers));
      const err = await failure(() => collect(exportRows(options(url))));
      expect(err.code).toBe(Code.DataLoss);
      expect(err.rawMessage).toContain("not whole");
    });
  }

  it("refuses a CSV cut inside the body", async () => {
    const url = await canned((res) => {
      res.writeHead(200, { "Transfer-Encoding": "chunked" });
      res.write("a,b\r\n1,2\r\n");
      setTimeout(() => res.destroy(), 20);
    });
    const err = await failure(() => collect(exportRows(options(url))));
    expect(err.code).toBe(Code.DataLoss);
  });

  it("proves JSON Lines by its end line, and refuses one without it or with another count", async () => {
    const body = '{"patient":"a"}\n{"patient":"b"}\n';
    const ok = await canned((res) => chunked(res, "application/jsonl", [body, '{"_end": true, "rows": 2}\n'], GOOD));
    expect((await collect(exportRows(options(ok, "jsonl")))).map((r) => r.patient)).toEqual(["a", "b"]);
    await new Promise<void>((resolve) => http!.close(() => resolve()));
    for (const chunks of [[body], [body, '{"_end": true, "rows": 3}\n']]) {
      const url = await canned((res) => chunked(res, "application/jsonl", chunks, GOOD));
      expect((await failure(() => collect(exportRows(options(url, "jsonl"))))).code).toBe(Code.DataLoss);
      await new Promise<void>((resolve) => http!.close(() => resolve()));
    }
  });

  it("refuses an address that would send the key in clear, and a format it does not know", async () => {
    await expect(collect(exportRows({ ...options("http://nopacs.example.org"), tenant: "t" }))).rejects.toThrow(TypeError);
    await expect(collect(exportRows({ ...options("http://127.0.0.1:1"), format: "xml" as "csv" }))).rejects.toThrow(TypeError);
  });
});

describe("a download that cheats", () => {
  let dir: string;
  beforeAll(() => {
    dir = mkdtempSync(join(tmpdir(), "nopacs-ts-dl."));
  });
  afterAll(() => rmSync(dir, { recursive: true, force: true }));

  type Message = { part: { case: "series" | "file" | "chunk"; value: Record<string, unknown> } };
  const marker = (count: bigint): Message => ({ part: { case: "series", value: { manifestSha256: "a".repeat(64), instanceCount: count } } });
  const file = (body: string, o: { sha256?: string; instanceId?: string } = {}): Message => ({
    part: { case: "file", value: { instanceId: o.instanceId ?? "1.2.3", length: BigInt(Buffer.byteLength(body)), sha256: o.sha256 ?? sha(body), revision: 1 } },
  });
  const chunk = (data: string, offset = 0n): Message => ({ part: { case: "chunk", value: { offset, data: Buffer.from(data) } } });
  const run = (messages: Message[], directory: string) =>
    downloadSeries(
      { data: { readFiles: async function* () { yield* messages; } } } as unknown as NopacsClients,
      { tenant: "t", patientLabel: "s", studyLabel: "s", seriesLabel: "s", directory },
    );

  it("accepts what matches", async () => {
    const d = join(dir, "ok");
    const result = await run([marker(1n), file("hello"), chunk("he"), chunk("llo", 2n)], d);
    expect(readFileSync(join(d, "1.2.3.dcm"), "utf8")).toBe("hello");
    expect(result.files[0]!.sha256).toBe(sha("hello"));
  });

  const cases: [string, Message[]][] = [
    ["a wrong checksum", [marker(1n), file("hello", { sha256: "0".repeat(64) }), chunk("hello")]],
    ["different bytes", [marker(1n), file("hello"), chunk("hellp")]],
    ["a short instance", [marker(1n), file("hello"), chunk("hel")]],
    ["a long instance", [marker(1n), file("hello"), chunk("hello"), chunk("!", 5n)]],
    ["a gap", [marker(1n), file("hello"), chunk("llo", 2n)]],
    ["an instance before its marker", [file("hello"), chunk("hello")]],
    ["bytes before an announcement", [marker(1n), chunk("hello")]],
    ["the name ..", [marker(1n), file("hi", { instanceId: ".." })]],
    ["a path as a name", [marker(1n), file("hi", { instanceId: "../x" })]],
  ];
  for (const [name, messages] of cases) {
    it(`refuses ${name} and keeps nothing`, async () => {
      const d = join(dir, `bad-${name.replace(/\W+/g, "-")}`);
      const err = await failure(() => run(messages, d));
      expect(err.code).toBe(Code.DataLoss);
      expect(readdirSync(d)).toEqual([]);
    });
  }

  it("refuses a series short of its instances without a manifest", async () => {
    const d = join(dir, "short");
    const err = await failure(() => run([marker(2n), file("hello"), chunk("hello")], d));
    expect(err.code).toBe(Code.DataLoss);
    expect(readdirSync(d)).toEqual(["1.2.3.dcm"]);
  });
});

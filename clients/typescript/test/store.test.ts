// SPDX-License-Identifier: Apache-2.0

import { createConnectTransport } from "@connectrpc/connect-node";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, existsSync } from "node:fs";
import { createServer, type Server as HttpServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, inject, it, vi } from "vitest";

import { Code, createNopacsClient, download, failureWords, followStore, NopacsError, pages, StorageFullError, store } from "../src/node.js";
import type { StoreResult } from "../src/node.js";
import { sha256 } from "./archive.js";
import { Server } from "./server.js";

const CORPUS = "/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files";
const FILES = ["CT_small.dcm", "MR_small.dcm", "rtplan.dcm"].map((f) => join(CORPUS, f));
const TENANT = "stowing";
const present = FILES.every((f) => existsSync(f));

async function failure(fn: () => Promise<unknown>): Promise<NopacsError> {
  try {
    await fn();
  } catch (err) {
    expect(err).toBeInstanceOf(NopacsError);
    return err as NopacsError;
  }
  throw new Error("the call did not fail");
}

describe.skipIf(!present)("store against a STOW-RS receiver", () => {
  let server: Server;
  let baseUrl: string;
  let writer: string;
  let reader: string;

  beforeAll(async () => {
    server = await Server.start(inject("binary"));
    const roots = join(server.work, "roots");
    mkdirSync(roots);
    server.cli("setting", "set", "storage.directory-roots", `fast=${roots}`);
    server.cli("setting", "set", "receiver.allow-as-received", "true");
    // The default reserve (10% free) would turn every store away as "nearly full" on a disk that is 90% used, and the client would wait out the 503s.
    server.cli("setting", "set", "storage.reserve", "1%");
    server.cli("tenant", "create", TENANT);
    server.cli("tenant", "create", "bare");
    server.cli("storage", "add", TENANT, "main", "--type", "dir", "--root", "fast");
    writer = server.makeKey("uploader");
    reader = server.makeKey("viewer");
    const id = (k: string) => k.split("_")[1]!;
    server.cli("grant", "set", id(writer), "--role", "writer", "--tenant", TENANT);
    server.cli("grant", "set", id(writer), "--role", "writer", "--tenant", "bare");
    server.cli("grant", "set", id(reader), "--role", "reader", "--tenant", TENANT);
    server.cli("receiver", "create", TENANT, "web", "--type", "stow", "--storage", "main", "--as-received",
      "--allow-key", id(writer), "--quiet-period", "5s", "--enabled");
    baseUrl = `http://${server.address}`;
    // The server picks up a new receiver a moment after it is created: a body that is not DICOM stores nothing and shows when the receiver takes the key.
    for (let i = 0; i < 100; i++) {
      try {
        await store({ baseUrl, key: writer, tenant: TENANT, files: [Buffer.from("ready?")] });
        return;
      } catch (err) {
        if (!(err instanceof NopacsError) || err.code !== Code.PermissionDenied) throw err;
        await new Promise((r) => setTimeout(r, 100));
      }
    }
    throw new Error("the receiver did not take the key in 10 seconds");
  });

  afterAll(async () => {
    await server?.close();
  });

  it("stores files by path and from memory, and the archive returns the same bytes", async () => {
    const result = await store({ baseUrl, key: writer, tenant: TENANT, files: [FILES[0]!, FILES[1]!, readFileSync(FILES[2]!)] });
    expect(result.stored).toHaveLength(3);
    expect(result.refused).toHaveLength(0);
    expect(result.requests).toBe(1);
    expect(result.unlisted).toBe(0);
    for (const s of result.stored) {
      expect(s.sopClassUid).not.toBe("");
      expect(s.warningReason).toBe(0);
      expect(s.warning).toBe("");
    }

    // The reception archives after its quiet period; then every file is in the catalog.
    const viewer = createNopacsClient({ baseUrl, key: reader });
    let labels: string[] = [];
    for (let i = 0; i < 300; i++) {
      let n = 0n;
      labels = [];
      for await (const p of pages(viewer.catalog.listPatients, { tenant: TENANT }, "patients")) {
        n += p.instanceCount;
        labels.push(p.label);
      }
      if (n === 3n) break;
      await new Promise((r) => setTimeout(r, 100));
    }
    expect(labels.length).toBeGreaterThan(0);
    // The archive's own account of what it holds names the SOP Instance UIDs the result named.
    const held: string[] = [];
    const got: string[] = [];
    const out = mkdtempSync(join(tmpdir(), "nopacs-ts-store."));
    try {
      for (const patientLabel of labels) {
        for await (const st of pages(viewer.catalog.listStudies, { tenant: TENANT, patientLabel }, "studies")) {
          for await (const se of pages(viewer.catalog.listSeries, { tenant: TENANT, patientLabel, studyLabel: st.label }, "series")) {
            const meta = await viewer.metadata.getSeriesMetadata({ tenant: TENANT, patientLabel, studyLabel: st.label, seriesLabel: se.label });
            held.push(...meta.instances.map((i) => i.sopInstanceUid));
          }
        }
        const done = await download(viewer, { tenant: TENANT, patientLabel, directory: join(out, patientLabel) });
        got.push(...done.files.map((f) => f.sha256));
      }
    } finally {
      rmSync(out, { recursive: true, force: true });
    }
    expect(held.sort()).toEqual(result.stored.map((s) => s.sopInstanceUid).sort());
    expect(got.sort()).toEqual(FILES.map((f) => sha256(readFileSync(f))).sort());
  });

  it("refuses a file that is not DICOM, with Failure Reason C000H in words", async () => {
    const result = await store({ baseUrl, key: writer, tenant: TENANT, files: [Buffer.from("this is not a dicom file".repeat(40))] });
    expect(result.stored).toHaveLength(0);
    expect(result.refused).toHaveLength(1);
    expect(result.unlisted).toBe(0);
    expect(result.refused[0]!.reason).toBe(0xc000);
    expect(result.refused[0]!.reasonText).toBe("the server cannot understand it as a DICOM file (C000H)");
  });

  it("refuses a key the receiver does not list, with PermissionDenied and no key in the message", async () => {
    const err = await failure(() => store({ baseUrl, key: reader, tenant: TENANT, files: [FILES[0]!] }));
    expect(err.code).toBe(Code.PermissionDenied);
    expect(err.rawMessage).not.toBe("");
    expect(String(err)).not.toContain(reader.split("_")[2]!);
  });

  it("refuses a tenant with no STOW-RS receiver", async () => {
    const err = await failure(() => store({ baseUrl, key: writer, tenant: "bare", files: [FILES[0]!] }));
    expect(err.code).toBe(Code.PermissionDenied);
    expect(err.rawMessage).toContain("no stow receiver of the tenant takes requests from this key");
  });

  it("splits requests by the part bound", async () => {
    const result = await store({ baseUrl, key: writer, tenant: TENANT, files: FILES, maxParts: 1 });
    expect(result.requests).toBe(3);
    expect(result.stored.length + result.refused.length).toBe(3);
    expect(result.unlisted).toBe(0);
  });

  it("sends a file over the byte bound alone", async () => {
    const result = await store({ baseUrl, key: writer, tenant: TENANT, files: FILES.slice(0, 2), maxBytes: 10 });
    expect(result.requests).toBe(2);
  });

  it("stores a study under the labels given, and never relabels it", async () => {
    const tenant = "labeled";
    const file = FILES[0]!;
    const studyInstanceUid = "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322";
    const id = writer.split("_")[1]!;
    server.cli("tenant", "create", tenant);
    server.cli("storage", "add", tenant, "main", "--type", "dir", "--root", "fast");
    server.cli("grant", "set", id, "--role", "writer", "--tenant", tenant);
    server.cli("receiver", "create", tenant, "web", "--type", "stow", "--storage", "main", "--as-received", "--allow-key", id, "--quiet-period", "5s", "--enabled");
    const client = createNopacsClient({ baseUrl, key: writer });
    const send = (labels: { patientLabel: string; studyLabel?: string }) => store({ client, tenant, files: [file], studyInstanceUid, ...labels });
    // A receiver made or changed takes requests a moment later: until then the key is refused, or the receiver is as it was.
    const settled = async <T>(attempt: () => Promise<T>): Promise<T> => {
      for (let i = 0; ; i++) {
        try {
          return await attempt();
        } catch (err) {
          if (i === 100) throw err;
          await new Promise((r) => setTimeout(r, 100));
        }
      }
    };

    // A receiver that takes no labels keeps no file.
    await settled(async () => {
      const err = await failure(() => send({ patientLabel: "P-001", studyLabel: "V1" }));
      expect(err.code).toBe(Code.Aborted);
      expect(err.rawMessage).toContain("accept_given_labels");
    });
    server.cli("receiver", "update", tenant, "web", "--accept-given-labels");
    const result = await settled(() => send({ patientLabel: "P-001", studyLabel: "V1" }));
    expect(result.stored).toHaveLength(1);
    const filed = await followStore(result, { client, timeoutMs: 60_000 });
    expect(filed.map((r) => r.archived)).toEqual([1]);
    const { studies } = await client.catalog.listStudies({ tenant, patientLabel: "P-001" });
    expect(studies.map((s) => s.label)).toEqual(["V1"]);
    const err = await failure(() => send({ patientLabel: "P-001", studyLabel: "V2" }));
    expect(err.code).toBe(Code.AlreadyExists);
    expect(err.rawMessage).toContain("other labels");
    expect(err.rawMessage).not.toMatch(/V1|V2/);
    expect((await send({ patientLabel: "P-001" })).stored).toHaveLength(1);
  });

  it("refuses an empty or missing file before anything is sent, and a bound below its minimum", async () => {
    expect((await failure(() => store({ baseUrl, key: writer, tenant: TENANT, files: [new Uint8Array()] }))).code).toBe(Code.InvalidArgument);
    expect((await failure(() => store({ baseUrl, key: writer, tenant: TENANT, files: ["/nonexistent/nope.dcm"] }))).code).toBe(Code.NotFound);
    await expect(store({ baseUrl, key: writer, tenant: TENANT, files: [], maxParts: 0 })).rejects.toThrow(TypeError);
  });
});

// The answer a STOW-RS service gives (PS3.18 10.5.3): Referenced SOP Sequence for the kept instances and Failed SOP Sequence for the others.
function account(stored: string[], failed: [string, number][]): string {
  const cls = { "00081150": { vr: "UI", Value: ["1.2.840.10008.5.1.4.1.1.2"] } };
  return JSON.stringify({
    "00081199": { vr: "SQ", Value: stored.map((u) => ({ ...cls, "00081155": { vr: "UI", Value: [u] } })) },
    "00081198": { vr: "SQ", Value: failed.map(([u, r]) => ({ ...cls, "00081155": { vr: "UI", Value: [u] }, "00081197": { vr: "US", Value: [r] } })) },
  });
}

interface Seen {
  path: string;
  type: string;
  auth: string;
  labels: [unknown, unknown];
  body: Buffer;
}

describe("store against a stand-in service", () => {
  let http: HttpServer;
  let base: string;
  let seen: Seen[];
  let script: { status: number; headers: Record<string, string>; body: string }[];

  beforeAll(async () => {
    http = createServer((req, res) => {
      const chunks: Buffer[] = [];
      req.on("data", (c: Buffer) => chunks.push(c));
      req.on("end", () => {
        seen.push({ path: req.url ?? "", type: String(req.headers["content-type"]), auth: String(req.headers.authorization), labels: [req.headers["nopacs-patient-label"], req.headers["nopacs-study-label"]], body: Buffer.concat(chunks) });
        const step = script.shift()!;
        res.writeHead(step.status, { ...step.headers, "content-length": Buffer.byteLength(step.body) });
        res.end(step.body);
      });
    });
    await new Promise<void>((resolve) => http.listen(0, "127.0.0.1", resolve));
    base = `http://127.0.0.1:${(http.address() as { port: number }).port}`;
  });

  afterAll(async () => {
    await new Promise<void>((resolve) => http.close(() => resolve()));
  });

  it("waits out a 429 and a 503 by their Retry-After, sends the request again and reads the account", async () => {
    seen = [];
    script = [
      { status: 429, headers: { "retry-after": "1" }, body: "slow down" },
      { status: 503, headers: { "retry-after": "0" }, body: "" },
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], [["1.2.4", 0xa700], ["1.2.5", 0x0111]]) },
    ];
    const started = Date.now();
    const result: StoreResult = await store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA"), Buffer.from("BBBB"), Buffer.from("CCCC")] });
    expect(Date.now() - started).toBeGreaterThanOrEqual(900);
    expect(seen).toHaveLength(3);
    const last = seen[2]!;
    expect(last.path).toBe("/tenants/t1/dicom-web/studies");
    expect(last.type.startsWith('multipart/related; type="application/dicom"; boundary=')).toBe(true);
    expect(last.auth).toBe("Bearer nopacs_a_b");
    const boundary = last.type.split("boundary=")[1]!;
    const body = last.body.toString("latin1");
    expect(body.startsWith(`--${boundary}\r\n`)).toBe(true);
    expect(body.endsWith(`\r\n--${boundary}--\r\n`)).toBe(true);
    expect(body.split("Content-Type: application/dicom").length - 1).toBe(3);
    expect(body).toContain("AAAA\r\n--" + boundary);
    expect(result.stored.map((s) => s.sopInstanceUid)).toEqual(["1.2.3"]);
    expect(result.refused.map((r) => [r.sopInstanceUid, r.reason])).toEqual([["1.2.4", 0xa700], ["1.2.5", 0x0111]]);
    expect(result.refused[0]!.reasonText).toContain("(A700H)");
    expect(result.refused[1]!.reasonText).toContain("duplicate");
    expect(result.unlisted).toBe(0);
  });

  it("lists an instance a rule drops apart, also when every file of the request is, and sends the request once", async () => {
    // D001H is neither stored, refused nor unlisted.
    for (const [status, stored, failed] of [[202, ["1.2.3"], [["1.2.4", 0xd001], ["1.2.5", 0xc000]]], [409, [], [["1.2.4", 0xd001]]]] as [number, string[], [string, number][]][]) {
      seen = [];
      script = [{ status, headers: { "content-type": "application/dicom+json" }, body: account(stored, failed) }];
      const files = Array.from({ length: stored.length + failed.length }, () => Buffer.from("AAAA"));
      const result = await store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files });
      expect(result.dropped!.map((d) => [d.sopInstanceUid, d.reason])).toEqual([["1.2.4", 0xd001]]);
      expect(result.dropped![0]!.reasonText).toMatch(/^dropped by a rule of the receiver.*\(D001H\)$/);
      expect([result.stored.length, result.refused.length, result.unlisted]).toEqual([stored.length, failed.length - 1, 0]);
      expect(seen).toHaveLength(1);
    }
  });

  it("gives labels, percent-encoded, on every request into one study, and refuses them before sending without what they need", async () => {
    seen = [];
    const call = { baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA"), Buffer.from("BBBB")] };
    for (const bad of [
      { patientLabel: "P" },
      { studyInstanceUid: "1.2", studyLabel: "V" },
      { studyInstanceUid: "1.2", patientLabel: "" },
      { studyInstanceUid: "1.2", patientLabel: "P", studyLabel: "" },
      { studyInstanceUid: "1.2/../3" },
    ]) {
      await expect(store({ ...call, ...bad })).rejects.toThrow(TypeError);
    }
    expect(seen).toHaveLength(0);
    script = ["1.2.3", "1.2.4"].map((u) => ({ status: 200, headers: { "content-type": "application/dicom+json", "nopacs-labels": "accepted" }, body: account([u], []) }));
    await store({ ...call, maxParts: 1, studyInstanceUid: "1.2", patientLabel: "P 1/\u00e9", studyLabel: "V1" });
    expect(seen.map((s) => s.path)).toEqual(["/tenants/t1/dicom-web/studies/1.2", "/tenants/t1/dicom-web/studies/1.2"]);
    expect(seen.map((s) => s.labels)).toEqual([["P%201%2F%C3%A9", "V1"], ["P%201%2F%C3%A9", "V1"]]);
  });

  it("ends at the first request whose answer stored files and does not say the labels were taken", async () => {
    // As an older server's answer, or one behind a proxy that drops the headers.
    const call = { baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA"), Buffer.from("BBBB")], maxParts: 1 };
    const given = { studyInstanceUid: "1.2", patientLabel: "P-001" };
    for (const [status, body] of [[200, account(["1.2.3"], [])], [202, account(["1.2.3"], [["1.2.4", 0xa700]])], [200, ""]] as const) {
      seen = [];
      script = [{ status, headers: {}, body }, { status, headers: {}, body }];
      const err = await failure(() => store({ ...call, ...given }));
      expect(err.code).toBe(Code.FailedPrecondition);
      expect(err.rawMessage).toContain("naming rule's labels");
      expect(err.rawMessage).not.toContain("P-001");
      expect(seen).toHaveLength(1);
    }
    // Without labels the same answer is a result, and so is a refusal of every file with them.
    script = [{ status: 200, headers: {}, body: account(["1.2.3"], []) }, { status: 409, headers: {}, body: account([], [["1.2.4", 0xa900]]) }];
    const files = [Buffer.from("AAAA")];
    expect((await store({ ...call, files })).stored).toHaveLength(1);
    expect((await store({ ...call, ...given, files })).refused).toHaveLength(1);
  });

  it("takes the server and the key from the client it is given; what the call names wins", async () => {
    seen = [];
    script = [
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], []) },
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.4"], []) },
    ];
    const client = createNopacsClient({ baseUrl: base, key: "nopacs_a_b" });
    const first = await store({ client, tenant: "t1", files: [Buffer.from("AAAA")] });
    expect(first.stored.map((s) => s.sopInstanceUid)).toEqual(["1.2.3"]);
    expect(seen[0]!.auth).toBe("Bearer nopacs_a_b");
    await store({ client, key: "nopacs_c_d", tenant: "t1", files: [Buffer.from("AAAA")] });
    expect(seen[1]!.auth).toBe("Bearer nopacs_c_d");
  });

  it("needs baseUrl and key when the client was made from a transport that names no address", async () => {
    const client = createNopacsClient({ transport: createConnectTransport({ baseUrl: base, httpVersion: "1.1" }) });
    await expect(store({ client, tenant: "t1", files: [Buffer.from("AAAA")] })).rejects.toThrow(TypeError);
    script = [{ status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], []) }];
    const result = await store({ client, baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")] });
    expect(result.stored).toHaveLength(1);
  });

  it("ends the call with ResourceExhausted when the server stays busy past maxWaits", async () => {
    seen = [];
    script = [1, 2, 3].map(() => ({ status: 429, headers: { "retry-after": "0" }, body: "" }));
    const err = await failure(() => store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")], maxWaits: 2 }));
    expect(err.code).toBe(Code.ResourceExhausted);
    expect(seen).toHaveLength(3);
  });

  it.each([
    ["header", { "nopacs-refusal-reason": "storage_nearly_full" }, "the archive's storage is below its free-space reserve; free space or raise the reserve, then send again\n", "storage_nearly_full"],
    ["header", { "nopacs-refusal-reason": "incoming_nearly_full" }, "the incoming area is below its free-space reserve; free space or raise the reserve, then send again\n", "incoming_nearly_full"],
    ["words of an older server", {}, "the archive's storage is below its free-space reserve; free space or raise the reserve, then send again\n", "storage_nearly_full"],
  ])("stops at once with a StorageFullError for a disk below its reserve (%s)", async (_name, headers, body, token) => {
    seen = [];
    script = [1, 2, 3].map(() => ({ status: 503, headers: { "retry-after": "60", ...headers }, body }));
    const started = Date.now();
    const err = await failure(() => store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")] }));
    expect(err).toBeInstanceOf(StorageFullError);
    expect((err as StorageFullError).refusalReason).toBe(token);
    expect(err.code).toBe(Code.ResourceExhausted);
    expect(err.rawMessage).toContain("below its free-space reserve; free space or raise the reserve, then retry");
    expect(seen).toHaveLength(1);
    expect(Date.now() - started).toBeLessThan(1000);
  });

  it.each(["constructor", "__proto__", "toString"])("waits out a 503 whose reason token (%s) is no reason it knows", async (token) => {
    seen = [];
    script = [
      { status: 503, headers: { "retry-after": "0", "nopacs-refusal-reason": token }, body: "x\n" },
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], []) },
    ];
    const result = await store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")] });
    expect(seen).toHaveLength(2);
    expect(result.stored).toHaveLength(1);
  });

  it("still waits out a 503 for a rebuild or a switch", async () => {
    seen = [];
    script = [
      { status: 503, headers: { "retry-after": "0", "nopacs-refusal-reason": "rebuilding" }, body: "the catalog is being rebuilt; send again later\n" },
      { status: 503, headers: { "retry-after": "0", "nopacs-refusal-reason": "switching" }, body: "the storage is switching to its replica; send again later\n" },
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], []) },
    ];
    const result = await store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")] });
    expect(seen).toHaveLength(3);
    expect(result.stored).toHaveLength(1);
  });

  it("tells onWait the reason and the seconds of each wait, and warns once without it", async () => {
    seen = [];
    script = [
      { status: 503, headers: { "retry-after": "0", "nopacs-refusal-reason": "rebuilding" }, body: "x\n" },
      { status: 429, headers: { "retry-after": "0" }, body: "" },
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], []) },
    ];
    const told: Array<[string, number]> = [];
    await store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")], onWait: (r, s) => told.push([r, s]) });
    expect(told).toEqual([["rebuilding", 0], ["busy", 0]]);

    script = [
      { status: 503, headers: { "retry-after": "0", "nopacs-refusal-reason": "switching" }, body: "x\n" },
      { status: 503, headers: { "retry-after": "0", "nopacs-refusal-reason": "switching" }, body: "x\n" },
      { status: 202, headers: { "content-type": "application/dicom+json" }, body: account(["1.2.3"], []) },
    ];
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      await store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")] });
      expect(warn).toHaveBeenCalledTimes(1);
      expect(String(warn.mock.calls[0]![0])).toContain("switching");
    } finally {
      warn.mockRestore();
    }
  });

  it("never calls onWait for a disk below its reserve", async () => {
    seen = [];
    script = [{ status: 503, headers: { "nopacs-refusal-reason": "storage_nearly_full" }, body: "x\n" }];
    const told: string[] = [];
    await failure(() => store({ baseUrl: base, key: "nopacs_a_b", tenant: "t1", files: [Buffer.from("AAAA")], onWait: (r) => told.push(r) }));
    expect(told).toEqual([]);
  });

  it("carries the server's words of a refusal, on one line, and never the key", async () => {
    seen = [];
    script = [{ status: 403, headers: {}, body: "the key is not\nlisted by a receiver" }];
    const err = await failure(() => store({ baseUrl: base, key: "nopacs_secretid_secretvalue", tenant: "t1", files: [Buffer.from("AAAA")] }));
    expect(err.code).toBe(Code.PermissionDenied);
    expect(err.rawMessage).toContain("the key is not listed by a receiver");
    expect(String(err)).not.toContain("secretvalue");
  });

  it("names the standard failure reasons in words", () => {
    expect(failureWords(0x0110)).toBe("processing failure (0110H)");
    expect(failureWords(0xc122)).toMatch(/^transfer syntax not supported/);
    expect(failureWords(0xa701)).toMatch(/out of resources.*\(A701H\)$/);
    expect(failureWords(0xc001)).toMatch(/^the server cannot understand/);
  });
});

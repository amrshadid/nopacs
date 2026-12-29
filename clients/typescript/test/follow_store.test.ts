// SPDX-License-Identifier: Apache-2.0

import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { Code, createNopacsClient, followStore, FollowTimeoutError, NopacsError, QuarantineReason, ReceptionStep, store, type NopacsClients, type SavedStoreResult } from "../src/node.js";
import { Server } from "./server.js";

const CORPUS = "/Users/amrshadid/Downloads/go-dicom/.vscode/refrance/pydicom-main/src/pydicom/data/test_files";
const FILES = ["CT_small.dcm", "MR_small.dcm", "rtplan.dcm"].map((f) => join(CORPUS, f));
// An ultrasound image, whose pixels may carry text: a receiver that de-identifies holds it.
const HELD = join(CORPUS, "examples_rgb_color.dcm");
const RAW = "following";
const HIDDEN = "hidden";
const present = [...FILES, HELD].every((f) => existsSync(f));

describe.skipIf(!present)("followStore against STOW-RS receivers", () => {
  let server: Server;
  let baseUrl: string;
  let writer: NopacsClients;
  let other: NopacsClients;
  let writerId: string;
  let writerKey: string;
  let uploader: NopacsClients;

  beforeAll(async () => {
    server = await Server.start(inject("binary"));
    const roots = join(server.work, "roots");
    mkdirSync(roots);
    server.cli("setting", "set", "storage.directory-roots", `fast=${roots}`);
    server.cli("setting", "set", "receiver.allow-as-received", "true");
    // The default reserve (10% free) would turn every store away as "nearly full" on a disk that is 90% used.
    server.cli("setting", "set", "storage.reserve", "1%");
    const keys = [server.makeKey("uploader"), server.makeKey("uploader2")];
    const ids = keys.map((k) => k.split("_")[1]!);
    const uploaderKey = server.makeKey("uploader3");
    const uploaderId = uploaderKey.split("_")[1]!;
    writerId = ids[0]!;
    writerKey = keys[0]!;
    for (const tenant of [RAW, HIDDEN]) {
      server.cli("tenant", "create", tenant);
      server.cli("storage", "add", tenant, "main", "--type", "dir", "--root", "fast", "--path", tenant);
      for (const id of ids) server.cli("grant", "set", id, "--role", "writer", "--tenant", tenant);
    }
    const doc = join(server.work, "basic.json");
    writeFileSync(doc, JSON.stringify({ bases: ["annex-e/basic:2026d"] }));
    server.cli("grant", "set", server.key.split("_")[1]!, "--role", "admin", "--tenant", HIDDEN);
    server.cli("profile", "create", HIDDEN, "basic", "--document", doc, "--note", "the basic profile");
    server.cli("grant", "set", uploaderId, "--role", "uploader", "--tenant", HIDDEN);
    baseUrl = `http://${server.address}`;
    uploader = createNopacsClient({ baseUrl, key: uploaderKey });
    writer = createNopacsClient({ baseUrl, key: keys[0]! });
    other = createNopacsClient({ baseUrl, key: keys[1]! });
    for (const [tenant, how] of [[RAW, ["--as-received"]], [HIDDEN, ["--profile", "basic@1", "--allow-key", uploaderId]]] as const) {
      server.cli("receiver", "create", tenant, "web", "--type", "stow", "--storage", "main", ...how,
        "--allow-key", ids[0]!, "--allow-key", ids[1]!, "--quiet-period", "5s", "--enabled");
      // The server picks up a new receiver a moment after it is created: a body that is not DICOM stores nothing and shows when the receiver takes the key.
      for (let i = 0; ; i++) {
        try {
          await store({ client: writer, tenant, files: [Buffer.from("ready?")] });
          break;
        } catch (err) {
          if (i === 100 || !(err instanceof NopacsError) || err.code !== Code.PermissionDenied) throw err;
          await new Promise((r) => setTimeout(r, 100));
        }
      }
    }
  });

  afterAll(async () => {
    await server?.close();
  });

  // Guards that each reception is followed to its end and that a copy already archived is counted a duplicate.
  it("follows each reception until it is archived, and a second store counts duplicates", async () => {
    const first = await store({ client: writer, tenant: RAW, files: FILES });
    expect(first.tenant).toBe(RAW);
    expect(first.keyId).toBe(writerId);
    expect(first.studyInstanceUids).toHaveLength(3);
    const done = await followStore(first, { client: writer, timeoutMs: 60_000 });
    expect(done.map((r) => r.studyInstanceUid).sort()).toEqual([...first.studyInstanceUids!].sort());
    expect(done.map((r) => [r.step, r.receiver, r.received, r.archived, r.duplicate, r.quarantined, r.reason])).toEqual(
      Array(3).fill([ReceptionStep.DONE, "web", 1, 1, 0, 0, ""]),
    );
    const { receptions } = await writer.receptions.listReceptions({ tenant: RAW, keyId: writerId });
    expect(done.map((r) => r.id).sort()).toEqual(receptions.map((r) => r.id).sort());

    const again = await store({ client: writer, tenant: RAW, files: [FILES[0]!] });
    const [dup, ...rest] = await followStore(again, { client: writer, timeoutMs: 60_000 });
    expect(rest).toEqual([]);
    expect(done.map((r) => r.id)).not.toContain(dup!.id);
    expect([dup!.step, dup!.received, dup!.archived, dup!.duplicate]).toEqual([ReceptionStep.DONE, 1, 0, 1]);
  }, 90_000);

  // The answer of a receiver that de-identifies names no study, so only the key's id keeps another key's reception out.
  it("follows only the key's own receptions at a receiver that de-identifies", async () => {
    const theirs = await store({ client: other, tenant: HIDDEN, files: [FILES[1]!] });
    const mine = await store({ client: writer, tenant: HIDDEN, files: [FILES[0]!] });
    expect(mine.studyInstanceUids ?? []).toEqual([]);
    const got = await followStore(mine, { client: writer, timeoutMs: 60_000 });
    expect(got.map((r) => [r.step, r.archived])).toEqual([[ReceptionStep.DONE, 1]]);
    const their = await followStore(theirs, { client: other, timeoutMs: 60_000 });
    expect(their.map((r) => r.id)).not.toContain(got[0]!.id);
  }, 90_000);

  // Guards the quarantined count and reason of a file taken and then held, told to a key that may only store.
  it("reports a reception whose file was held as quarantined", async () => {
    const sent = await store({ client: uploader, tenant: HIDDEN, files: [HELD] });
    expect(sent.stored).toHaveLength(1);
    const got = await followStore(sent, { client: uploader, timeoutMs: 60_000 });
    expect(got.map((r) => [r.step, r.received, r.archived, r.quarantined])).toEqual([[ReceptionStep.QUARANTINED, 1, 0, 1]]);
    const [why, ...rest] = got[0]!.quarantineReasons;
    expect(rest).toEqual([]);
    expect(why!.files).toBe(1);
    expect(why!.reason).not.toBe(QuarantineReason.UNSPECIFIED);
    expect(got[0]!.reason).toBe(`1 file held: ${QuarantineReason[why!.reason]} 1`);
  }, 90_000);

  // The server lists both as stored and the reception receives the file once: the follow still ends.
  it("is not held open by a file sent twice in one store", async () => {
    const sent = await store({ client: writer, tenant: RAW, files: [FILES[2]!, FILES[2]!] });
    expect(sent.stored).toHaveLength(2);
    const got = await followStore(sent, { client: writer, timeoutMs: 40_000 });
    expect(got.length).toBeGreaterThan(0);
    expect(got.every((r) => r.step === ReceptionStep.DONE)).toBe(true);
  }, 90_000);

  // Guards the time limit, the abort signal, and that the same result can be followed on.
  it("names the receptions still open at the time limit, and stops at an abort", async () => {
    const sent = await store({ client: writer, tenant: RAW, files: [FILES[1]!] });
    const err = await followStore(sent, { client: writer, timeoutMs: 1500 }).then(
      () => undefined,
      (e: unknown) => e as FollowTimeoutError,
    );
    expect(err).toBeInstanceOf(FollowTimeoutError);
    expect(err!.code).toBe(Code.DeadlineExceeded);
    expect(err!.receptions.map((r) => r.step)).toEqual([ReceptionStep.RECEIVING]);
    expect(err!.rawMessage).toContain(err!.receptions[0]!.id);

    const abort = new AbortController();
    setTimeout(() => abort.abort(), 300);
    const started = Date.now();
    await expect(followStore(sent, { client: writer, signal: abort.signal })).rejects.toMatchObject({ code: Code.Canceled });
    expect(Date.now() - started).toBeLessThan(3000);

    const done = await followStore(sent, { client: writer, timeoutMs: 60_000 });
    expect(done.map((r) => r.id)).toEqual(err!.receptions.map((r) => r.id));
  }, 90_000);

  // What store() answered, written as JSON and read back, names the same receptions to a client made afterwards.
  it("follows a result saved as JSON with a new client", async () => {
    const sent = await store({ client: writer, tenant: RAW, files: [FILES[0]!] });
    const saved = JSON.stringify(sent);
    const later = createNopacsClient({ baseUrl, key: writerKey });
    const got = await followStore(JSON.parse(saved) as SavedStoreResult, { client: later, timeoutMs: 60_000 });
    expect(got.map((r) => [r.step, r.received])).toEqual([[ReceptionStep.DONE, 1]]);
    // The Python client writes and reads the same names, held to one fixture by both clients' tests.
    const fixture = JSON.parse(readFileSync(join(inject("repo"), "clients/python/tests/saved_store_result.json"), "utf8")) as Record<string, unknown>;
    expect(Object.keys(JSON.parse(saved) as object).sort()).toEqual(Object.keys(fixture).sort());
    expect(Object.keys((JSON.parse(saved) as { stored: object[] }).stored[0]!).sort()).toEqual(Object.keys((fixture.stored as object[])[0]!).sort());
    await expect(followStore({ ...sent, since: "not a time" }, { client: later })).rejects.toThrow(TypeError);
  }, 90_000);

  // A store that stored nothing has no reception to wait for; a result not made by store is refused.
  it("answers nothing for nothing stored", async () => {
    const none = await store({ client: writer, tenant: RAW, files: [Buffer.from("not dicom".repeat(40))] });
    expect(await followStore(none, { client: writer })).toEqual([]);
    await expect(followStore({ stored: [], refused: [], requests: 1, unlisted: 1 }, { client: writer })).rejects.toThrow(TypeError);
  });
});

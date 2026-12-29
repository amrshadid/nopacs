// SPDX-License-Identifier: Apache-2.0

import { readdirSync, statSync } from "node:fs";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { Code, makeLinks, NopacsError, pages } from "../src/browser.js";
import { createNopacsClient, thumbnail } from "../src/node.js";
import type { ArchivedFile, ReadFilesResponse, SeriesMarker } from "../src/gen/nopacs/v1/data_pb.js";
import { findStorescu, read, sha256, startArchive, STUDY, TENANT } from "./archive.js";
import type { Server } from "./server.js";

// Needs dcmtk's storescu to send the study; without it the file is skipped.
const storescu = findStorescu();

/** Every .dcm file under a directory. */
function dcmFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((n) => {
    const p = join(dir, n);
    return statSync(p).isDirectory() ? dcmFiles(p) : p.endsWith(".dcm") ? [p] : [];
  });
}

describe.skipIf(!storescu)("reading an archived study", () => {
  let server: Server;
  let reader: ReturnType<typeof createNopacsClient>;

  beforeAll(async () => {
    server = await startArchive(inject("binary"), inject("repo"), storescu!);
    reader = createNopacsClient({ baseUrl: `http://${server.address}`, key: server.key });
    // The reception ends after its quiet period; wait until the catalog holds every instance.
    for (let i = 0; i < 300; i++) {
      let n = 0n;
      for await (const s of pages(reader.catalog.listPatients, { tenant: TENANT }, "patients")) n += s.instanceCount;
      if (n === BigInt(STUDY.length)) return;
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error("the study was not archived in 30 seconds");
  });

  afterAll(async () => {
    await server?.close();
  });

  /** The patient, study and series of the catalog. */
  async function walk() {
    const out = [];
    for await (const sub of pages(reader.catalog.listPatients, { tenant: TENANT }, "patients")) {
      for await (const ses of pages(reader.catalog.listStudies, { tenant: TENANT, patientLabel: sub.label }, "studies")) {
        for await (const series of pages(reader.catalog.listSeries, { tenant: TENANT, patientLabel: sub.label, studyLabel: ses.label }, "series")) {
          out.push({ sub, ses, series });
        }
      }
    }
    return out;
  }

  /** Reads a ReadFiles stream into announcements with their bytes, and the series markers. */
  async function collect(stream: AsyncIterable<ReadFilesResponse>) {
    const files: { file: ArchivedFile; body: Uint8Array }[] = [];
    const markers: SeriesMarker[] = [];
    let cur: ArchivedFile | undefined;
    let chunks: Uint8Array[] = [];
    const finish = () => {
      if (cur) files.push({ file: cur, body: Buffer.concat(chunks) });
    };
    for await (const m of stream) {
      if (m.part.case === "series") markers.push(m.part.value);
      else if (m.part.case === "file") {
        finish();
        cur = m.part.value;
        chunks = [];
      } else if (m.part.case === "chunk") {
        expect(m.part.value.offset).toBe(BigInt(chunks.reduce((n, c) => n + c.length, 0)));
        chunks.push(m.part.value.data);
      }
    }
    finish();
    return { files, markers };
  }

  it("lists the study as one patient with one study and two series", async () => {
    const walked = await walk();
    expect(walked.map((w) => Number(w.series.instanceCount)).sort()).toEqual([1, 2]);
    expect(walked[0]!.sub.studyCount).toBe(1n);
    expect(walked[0]!.sub.instanceCount).toBe(3n);
    expect(walked[0]!.ses.modalities).toContain("CT");
    for (const w of walked) expect(w.series.manifestSha256).toHaveLength(64);
  });

  it("answers each series' headers as DICOM JSON that names the instances it holds", async () => {
    const seen = new Set<string>();
    for (const { sub, ses, series } of await walk()) {
      const res = await reader.metadata.getSeriesMetadata({ tenant: TENANT, patientLabel: sub.label, studyLabel: ses.label, seriesLabel: series.label });
      expect(res.manifestSha256).toBe(series.manifestSha256);
      expect(res.instances).toHaveLength(Number(series.instanceCount));
      for (const inst of res.instances) {
        const header = JSON.parse(inst.dicomJson) as Record<string, { Value: string[] }>;
        expect(header["00080060"]!.Value).toEqual(["CT"]);
        expect(header["00080018"]!.Value[0]).toBe(inst.sopInstanceUid);
        seen.add(inst.sopInstanceUid);
      }
    }
    expect(seen.size).toBe(STUDY.length);
  });

  it("streams the archived bytes with the checksums the server announced, and they are what lies on the storage", async () => {
    const { sub } = (await walk())[0]!;
    const { files, markers } = await collect(reader.data.readFiles({ tenant: TENANT, patientLabel: sub.label }));
    expect(files).toHaveLength(STUDY.length);
    expect(markers).toHaveLength(2);
    for (const { file, body } of files) {
      expect(BigInt(body.length)).toBe(file.length);
      expect(sha256(body)).toBe(file.sha256);
    }
    const onDisk = dcmFiles(join(server.work, "roots", TENANT, "data")).map((f) => sha256(read(f))).sort();
    expect(files.map((f) => f.file.sha256).sort()).toEqual(onDisk);
  });

  it("resumes a stream after the last whole instance, and announces without bytes", async () => {
    const { sub } = (await walk())[0]!;
    const all = (await collect(reader.data.readFiles({ tenant: TENANT, patientLabel: sub.label }))).files;
    const first = all[0]!.file;
    const rest = await collect(reader.data.readFiles({
      tenant: TENANT, patientLabel: sub.label,
      startAfter: { studyLabel: first.studyLabel, seriesLabel: first.seriesLabel, instanceId: first.instanceId },
    }));
    expect(rest.files.map((f) => f.file.instanceId)).toEqual(all.slice(1).map((f) => f.file.instanceId));
    let announced = 0;
    for await (const m of reader.data.readFiles({ tenant: TENANT, patientLabel: sub.label, announceOnly: true })) {
      expect(m.part.case).not.toBe("chunk");
      if (m.part.case === "file") announced++;
    }
    expect(announced).toBe(STUDY.length);
  });

  it("makes download links that fetch each instance with no key, and refuses one past its end", async () => {
    let made = 0;
    for (const { sub, ses, series } of await walk()) {
      const links = await makeLinks(reader, {
        baseUrl: `http://${server.address}`, tenant: TENANT, patientLabel: sub.label, studyLabel: ses.label, seriesLabel: series.label,
      });
      expect(links).toHaveLength(Number(series.instanceCount));
      for (const l of links) {
        expect(l.url.startsWith(`http://${server.address}/tenants/${TENANT}/instances/`)).toBe(true);
        expect(l.expires.getTime()).toBeGreaterThan(Date.now() + 14 * 60_000);
        const res = await fetch(l.url);
        expect(res.status).toBe(200);
        expect(res.headers.get("content-disposition")).toBe(`attachment; filename="${l.instanceId}.dcm"`);
        const body = new Uint8Array(await res.arrayBuffer());
        expect(sha256(body)).toBe(l.sha256);
        expect(BigInt(body.length)).toBe(l.length);
        made++;
      }
    }
    expect(made).toBe(STUDY.length);
    const { sub, ses, series } = (await walk())[0]!;
    const [short] = await makeLinks(reader, {
      baseUrl: `http://${server.address}`, tenant: TENANT, patientLabel: sub.label, studyLabel: ses.label, seriesLabel: series.label, lifetimeSeconds: 1,
    });
    await new Promise((r) => setTimeout(r, 2000));
    expect((await fetch(short!.url)).status).toBe(401);
  });

  it("answers a series that does not exist as not found", async () => {
    try {
      await reader.catalog.getSeries({ tenant: TENANT, patientLabel: "nope", studyLabel: "nope", seriesLabel: "nope" });
    } catch (err) {
      expect(err).toBeInstanceOf(NopacsError);
      expect((err as NopacsError).code).toBe(Code.NotFound);
      return;
    }
    throw new Error("the call did not fail");
  });

  it("fetches a study's and a series' thumbnail by stable id, and refuses an id of another level", async () => {
    const { ses, series } = (await walk())[0]!;
    expect(ses.id).toMatch(/^stu_/);
    const jpeg = await thumbnail(reader, { tenant: TENANT, id: ses.id });
    expect(jpeg.type).toBe("image/jpeg");
    expect([...jpeg.bytes.subarray(0, 3)]).toEqual([0xff, 0xd8, 0xff]);
    const png = await thumbnail(reader, { tenant: TENANT, id: series.id, type: "image/png", viewport: { width: 4, height: 4 } });
    expect(png.type).toBe("image/png");
    expect(png.bytes.subarray(1, 4).toString("latin1")).toBe("PNG");
    // The PNG header's width and height (big endian, after the IHDR tag): fitted within 4, which the stored images are larger than.
    expect(Math.max(png.bytes.readUInt32BE(16), png.bytes.readUInt32BE(20))).toBeLessThanOrEqual(4);
    await expect(thumbnail(reader, { tenant: TENANT, id: "pat_AAAAAAAAAAAAAAAA" })).rejects.toThrow(TypeError);
    // A series id no series has: a study's id under the series prefix.
    await expect(thumbnail(reader, { tenant: TENANT, id: ses.id.replace(/^stu_/, "ser_") })).rejects.toMatchObject({ code: Code.NotFound });
  });
});

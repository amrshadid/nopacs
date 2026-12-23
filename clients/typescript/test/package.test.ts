// SPDX-License-Identifier: Apache-2.0

import { createHash } from "node:crypto";
import { existsSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { fetchPackage, createNopacsClient, NopacsError, pages, Code } from "../src/node.js";
import { extractTar, fetchArchive, verifyFolder } from "../src/package.js";
import { findStorescu, startArchive, STUDY, TENANT } from "./archive.js";
import type { Server } from "./server.js";

const storescu = findStorescu();
const sha = (b: Buffer | string) => createHash("sha256").update(b).digest("hex");

interface Entry {
  name: string;
  data?: string;
  /** A tar type flag: "0" a file, "5" a folder, "2" a symbolic link. */
  type?: string;
}

/** One ustar header block (POSIX.1-1988), with a valid checksum unless `breakSum` says otherwise. */
function header(name: string, size: number, type: string, breakSum = false): Buffer {
  const b = Buffer.alloc(512);
  b.write(name, 0, 100, "utf8");
  b.write("0000644\0", 100);
  b.write("0000000\0", 108);
  b.write("0000000\0", 116);
  b.write(`${size.toString(8).padStart(11, "0")}\0`, 124);
  b.write("00000000000\0", 136);
  b.write("        ", 148);
  b.write(type, 156);
  b.write("ustar\0", 257);
  b.write("00", 263);
  let sum = 0;
  for (const byte of b) sum += byte;
  b.write(`${(breakSum ? sum + 1 : sum).toString(8).padStart(6, "0")}\0 `, 148);
  return b;
}

/** A tar of the entries, closed with the two zero blocks. */
function tar(entries: Entry[], breakSum = false): Buffer {
  const parts: Buffer[] = [];
  for (const e of entries) {
    const data = Buffer.from(e.data ?? "");
    parts.push(header(e.name, data.length, e.type ?? "0", breakSum));
    parts.push(data, Buffer.alloc((512 - (data.length % 512)) % 512));
  }
  parts.push(Buffer.alloc(1024));
  return Buffer.concat(parts);
}

/** A well-formed package: one folder, two files and the manifest `sha256sum -c` reads. */
function goodPackage(): Entry[] {
  const files = { "a/one.dcm": "first", "a/two.dcm": "second" };
  const manifest = Object.entries(files).map(([n, d]) => `${sha(d)}  ${n}`).join("\n") + "\n";
  return [
    { name: "pkg/", type: "5" },
    { name: "pkg/a/", type: "5" },
    ...Object.entries(files).map(([n, d]) => ({ name: `pkg/${n}`, data: d })),
    { name: "pkg/manifest-sha256.txt", data: manifest },
  ];
}

describe("extracting and checking a package", () => {
  let dir: string;
  beforeAll(() => {
    dir = mkdtempSync(join(tmpdir(), "nopacs-ts-pkg."));
  });
  afterAll(() => rmSync(dir, { recursive: true, force: true }));

  /** Writes a tar into its own folder and extracts it there. */
  const extract = async (name: string, entries: Entry[], breakSum = false) => {
    const folder = join(dir, name);
    const file = join(dir, `${name}.tar`);
    writeFileSync(file, tar(entries, breakSum));
    return { folder, run: () => extractTar(file, join(folder, "files")) };
  };

  it("extracts the folder and checks every file against its manifest line", async () => {
    const { run } = await extract("good", goodPackage());
    const folder = await run();
    expect(await verifyFolder(folder)).toBe(2);
    expect(readFileSync(join(folder, "a", "one.dcm"), "utf8")).toBe("first");
  });

  it("reads a long name from a pax header", async () => {
    // A name past ustar's 100 bytes goes in a pax extended header, as the server writes it.
    const name = `pkg/${"d".repeat(120)}/f.dcm`;
    const record = ` path=${name}\n`;
    const length = record.length + String(record.length + 2).length;
    const pax = `${length}${record}`;
    const entries = [{ name: "PaxHeader", type: "x", data: pax }, { name: "ignored", data: "x" }];
    const { run } = await extract("pax", entries);
    const folder = await run();
    expect(readFileSync(join(folder, "d".repeat(120), "f.dcm"), "utf8")).toBe("x");
  });

  it.each([
    ["a member that leaves the folder", [{ name: "pkg/../../evil", data: "x" }]],
    ["an absolute path", [{ name: "/etc/evil", data: "x" }]],
    ["a symbolic link", [{ name: "pkg/link", type: "2" }]],
    ["two folders at the top", [{ name: "one/f", data: "x" }, { name: "two/f", data: "y" }]],
  ] as [string, Entry[]][])("refuses %s before it writes any file", async (name, entries) => {
    const { folder, run } = await extract(`bad-${name.replaceAll(" ", "-")}`, entries);
    await expect(run()).rejects.toThrow();
    expect(existsSync(join(folder, "files")) ? readdirSync(join(folder, "files")) : []).toEqual([]);
    expect(existsSync(join(dir, "evil"))).toBe(false);
  });

  it("refuses a header whose checksum is wrong", async () => {
    const { run } = await extract("sum", goodPackage(), true);
    await expect(run()).rejects.toThrow(/checksum/);
  });

  it("fails the check for a file changed after the extraction, and for a file the manifest does not name", async () => {
    const { run } = await extract("tamper", goodPackage());
    const folder = await run();
    writeFileSync(join(folder, "a", "one.dcm"), "firstx");
    await expect(verifyFolder(folder)).rejects.toThrow(/SHA-256/);
    writeFileSync(join(folder, "a", "one.dcm"), "first");
    expect(await verifyFolder(folder)).toBe(2);
    writeFileSync(join(folder, "stray.dcm"), "x");
    await expect(verifyFolder(folder)).rejects.toThrow(/manifest and the files differ/);
  });

  it("refuses a link that is not an http or https URL before anything is read", async () => {
    for (const link of ["file:///etc/hosts", "ftp://host/p.tar", "p.tar"]) {
      await expect(fetchPackage(link, join(dir, "never"))).rejects.toThrow(TypeError);
    }
    expect(existsSync(join(dir, "never"))).toBe(false);
  });
});

interface Seen {
  method: string;
  url: string;
  range: string;
}

/** A server of tars by path that answers HEAD and ranges, with a hook to misbehave per request. */
async function serveTars(
  routes: Record<string, Buffer>,
  hook: (req: IncomingMessage, res: ServerResponse, seen: Seen[]) => boolean = () => false,
) {
  const seen: Seen[] = [];
  const server = createServer((req, res) => {
    seen.push({ method: req.method ?? "", url: req.url ?? "", range: String(req.headers.range ?? "") });
    if (hook(req, res, seen)) return;
    const body = routes[req.url ?? ""];
    if (!body) {
      res.writeHead(404, { "content-type": "application/json" }).end(JSON.stringify({ code: "not_found", message: "no such package" }));
      return;
    }
    if (req.method === "HEAD") {
      res.writeHead(200, { "accept-ranges": "bytes", "content-length": String(body.length) }).end();
      return;
    }
    const m = /^bytes=(\d+)-(\d+)$/.exec(String(req.headers.range));
    const [from, to] = [Number(m![1]), Number(m![2])];
    res.writeHead(206, { "content-range": `bytes ${from}-${to}/${body.length}`, "content-length": String(to - from + 1) });
    res.end(body.subarray(from, to + 1));
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  const base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  return { base, seen, close: () => new Promise<void>((r) => server.close(() => r())) };
}

describe("fetching a package from a server of tars", () => {
  let dir: string;
  beforeAll(() => {
    dir = mkdtempSync(join(tmpdir(), "nopacs-ts-pkgs."));
  });
  afterAll(() => rmSync(dir, { recursive: true, force: true }));

  const bad = tar([{ name: "pkg/", type: "5" }, { name: "pkg/f.dcm", data: "x" }, { name: "pkg/manifest-sha256.txt", data: `${sha("y")}  f.dcm\n` }]);
  const good = tar(goodPackage());

  it("deletes the archive when the check fails, so the next call fetches afresh and can succeed", async () => {
    const files: Record<string, Buffer> = { "/p": bad };
    const srv = await serveTars(files);
    const dest = join(dir, "again");
    try {
      const err = await fetchPackage(srv.base + "/p", dest).catch((e) => e);
      expect(err).toBeInstanceOf(NopacsError);
      expect(err.code).toBe(Code.DataLoss);
      expect(existsSync(join(dest, "package.tar"))).toBe(false);
      files["/p"] = good;
      const gets = srv.seen.filter((s) => s.method === "GET").length;
      expect(await fetchPackage(srv.base + "/p", dest)).toBe(2);
      expect(srv.seen.filter((s) => s.method === "GET").length).toBeGreaterThan(gets);
    } finally {
      await srv.close();
    }
  });

  it("does not join a cut run of one package to the bytes of another", async () => {
    const other = tar(goodPackage().map((e) => (e.name === "pkg/a/one.dcm" ? e : e)));
    let cutting = true;
    const srv = await serveTars({ "/a": good, "/b": other }, (req, res) => {
      if (cutting && req.url === "/a" && req.method === "GET" && /bytes=(?!0-)/.test(String(req.headers.range))) {
        res.writeHead(503).end();
        return true;
      }
      return false;
    });
    const dest = join(dir, "mixed");
    try {
      const first = await fetchPackage(srv.base + "/a", dest, { pieceBytes: 1024 }).catch((e) => e);
      expect(first.code).toBe(Code.Unavailable);
      expect(statSync(join(dest, "package.tar")).size).toBe(1024);
      cutting = false;
      srv.seen.length = 0;
      expect(await fetchPackage(srv.base + "/b", dest, { pieceBytes: 1024 })).toBe(2);
      expect(srv.seen.find((s) => s.method === "GET")!.range).toBe("bytes=0-1023");
    } finally {
      await srv.close();
    }
  });

  it("resumes a cut run of the same link from its end", async () => {
    let cutting = true;
    const srv = await serveTars({ "/a": good }, (req, res) => {
      if (cutting && req.method === "GET" && /bytes=(?!0-)/.test(String(req.headers.range))) {
        res.writeHead(503).end();
        return true;
      }
      return false;
    });
    const dest = join(dir, "resume");
    try {
      await fetchPackage(srv.base + "/a", dest, { pieceBytes: 1024 }).catch(() => undefined);
      cutting = false;
      srv.seen.length = 0;
      expect(await fetchPackage(srv.base + "/a", dest, { pieceBytes: 1024 })).toBe(2);
      expect(srv.seen.find((s) => s.method === "GET")!.range).toBe("bytes=1024-2047");
    } finally {
      await srv.close();
    }
  });

  it("refuses a range answer that is not the range asked", async () => {
    const srv = await serveTars({ "/a": good }, (req, res) => {
      if (req.method !== "GET") return false;
      res.writeHead(206, { "content-range": `bytes 0-${good.length - 1}/${good.length + 1}`, "content-length": String(good.length) }).end(good);
      return true;
    });
    try {
      const err = await fetchPackage(srv.base + "/a", join(dir, "range")).catch((e) => e);
      expect(err.code).toBe(Code.DataLoss);
    } finally {
      await srv.close();
    }
  });

  it("refuses an archive past maxBytes before it fetches a byte", async () => {
    const srv = await serveTars({ "/a": good });
    try {
      const err = await fetchPackage(srv.base + "/a", join(dir, "big"), { maxBytes: 1000 }).catch((e) => e);
      expect(err.code).toBe(Code.ResourceExhausted);
      expect(srv.seen.filter((s) => s.method === "GET")).toEqual([]);
    } finally {
      await srv.close();
    }
  });

  it("follows no redirect", async () => {
    const target = await serveTars({ "/a": good });
    const srv = await serveTars({}, (req, res) => {
      res.writeHead(302, { location: `${target.base}/a` }).end();
      return true;
    });
    try {
      const err = await fetchPackage(srv.base + "/a", join(dir, "redirect")).catch((e) => e);
      expect(err).toBeInstanceOf(NopacsError);
      expect(target.seen).toEqual([]);
    } finally {
      await srv.close();
      await target.close();
    }
  });

  it("answers Unavailable when the connection keeps breaking, and the server's own code for a refusal", async () => {
    const down = await serveTars({ "/a": good }, (req, res) => {
      if (req.method === "HEAD") return false;
      res.writeHead(503).end();
      return true;
    });
    // A refusal of the ranges, with the server's JSON error: its code is the error's.
    const up = await serveTars({ "/a": good }, (req, res) => {
      if (req.method === "HEAD") return false;
      res.writeHead(404, { "content-type": "application/json" }).end(JSON.stringify({ code: "not_found", message: "ended" }));
      return true;
    });
    try {
      expect((await fetchPackage(down.base + "/a", join(dir, "down")).catch((e) => e)).code).toBe(Code.Unavailable);
      expect((await fetchPackage(up.base + "/a", join(dir, "gone")).catch((e) => e)).code).toBe(Code.NotFound);
    } finally {
      await down.close();
      await up.close();
    }
  });
});

describe.skipIf(!storescu)("fetching a package from a real server", () => {
  let server: Server;
  let base: string;
  let platform: ReturnType<typeof createNopacsClient>;
  let patient: string;
  let dir: string;

  beforeAll(async () => {
    server = await startArchive(inject("binary"), inject("repo"), storescu!);
    base = `http://${server.address}`;
    platform = createNopacsClient({ baseUrl: base, key: server.key });
    for (let i = 0; i < 300 && !patient; i++) {
      let n = 0n;
      let first = "";
      for await (const p of pages(platform.catalog.listPatients, { tenant: TENANT }, "patients")) {
        n += p.instanceCount;
        first ||= p.label;
      }
      if (n === BigInt(STUDY.length)) patient = first;
      else await new Promise((r) => setTimeout(r, 100));
    }
    if (!patient) throw new Error("the study was not archived in 30 seconds");
    dir = mkdtempSync(join(tmpdir(), "nopacs-ts-pkg."));
  });

  afterAll(async () => {
    await server?.close();
    if (dir) rmSync(dir, { recursive: true, force: true });
  });

  const link = async () => base + (await platform.downloads.createPackage({ tenant: TENANT, references: [patient] })).parts[0]!.url;

  it("fetches the whole set with the link alone, continues a cut file from its end, and checks every file", async () => {
    const url = await link();
    const whole = join(dir, "whole.tar");
    const total = await fetchArchive(url, whole);
    expect(statSync(whole).size).toBe(total);

    // A run cut half-way leaves half the bytes; the next run continues them.
    const cut = join(dir, "cut.tar");
    writeFileSync(cut, readFileSync(whole).subarray(0, Math.floor(total / 2)));
    expect(await fetchArchive(url, cut, { pieceBytes: 64 * 1024 })).toBe(total);
    expect(readFileSync(cut).equals(readFileSync(whole))).toBe(true);

    // The count checked is the instances of the study, and the archive is gone once checked.
    expect(await fetchPackage(url, join(dir, "fetched"))).toBe(STUDY.length);
    expect(existsSync(join(dir, "fetched", "package.tar"))).toBe(false);
  });

  it("raises a revoked link at once instead of asking again", async () => {
    const made = await platform.downloads.createPackage({ tenant: TENANT, references: [patient] });
    await platform.downloads.revokePackage({ tenant: TENANT, id: made.package!.id });
    const err = await fetchArchive(base + made.parts[0]!.url, join(dir, "revoked.tar")).catch((e) => e);
    expect(err).toBeInstanceOf(NopacsError);
    expect(err.rawMessage).toContain("410");
    expect(err.code).not.toBe(Code.Unavailable);
  });

  it("is on the node entry only: the browser entry has no store, export or fetch", async () => {
    const browser = await import("../src/browser.js");
    for (const name of ["store", "exportRows", "fetchPackage", "download", "downloadSeries"]) {
      expect(Object.keys(browser), name).not.toContain(name);
    }
  });
});

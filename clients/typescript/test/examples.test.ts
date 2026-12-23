// SPDX-License-Identifier: Apache-2.0

import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { createNopacsClient, pages, type NopacsClients } from "../src/node.js";
import { findStorescu, send, startArchive, STUDY, TENANT } from "./archive.js";
import { runExample, serverEnv, startExample } from "./examples.js";
import { freePort, Server } from "./server.js";

/**
 * Every example, run as a program against a real server, and the examples'
 * names against the other client's. The examples are what a developer copies,
 * so each is run the way a developer runs it: compiled, as a process, with the
 * variables the command line reads, and its lines are read. The follow-a-job
 * example, which needs a peer, is run in its own test file. Everything is a
 * public corpus file: no patient data.
 */

const here = dirname(fileURLToPath(import.meta.url));
const EXAMPLES = join(here, "..", "examples");
const PYTHON_EXAMPLES = join(here, "..", "..", "python", "examples");
const storescu = findStorescu();

/** The example names in a folder, with `_` written as `-`. */
const names = (dir: string, suffix: string): string[] =>
  readdirSync(dir)
    .filter((f) => f.endsWith(suffix))
    .map((f) => f.slice(0, -suffix.length).replaceAll("_", "-"))
    .sort();

describe("the examples as files", () => {
  it("are the same as the Python client's: a name in one folder and not in the other fails", () => {
    const typescript = names(EXAMPLES, ".ts");
    const python = names(PYTHON_EXAMPLES, ".py");
    expect(typescript).toEqual(python);
    expect(typescript).toEqual(["download-package", "follow-job", "follow-studies", "health", "label-new-studies"]);
  });

  it("each starts with the SPDX line and a header comment, and reads only the command line's variables", () => {
    for (const file of readdirSync(EXAMPLES).filter((f) => f.endsWith(".ts"))) {
      const text = readFileSync(join(EXAMPLES, file), "utf8");
      expect(text.startsWith("// SPDX-License-Identifier: Apache-2.0\n\n/**\n"), file).toBe(true);
      for (const old of ["NOPACS_ADDRESS", "NOPACS_URL", "NOPACS_INSECURE"]) expect(text, `${file} ${old}`).not.toContain(old);
    }
  });

  it("have the same first line of their header as the Python example's", () => {
    for (const name of names(EXAMPLES, ".ts")) {
      const ts = readFileSync(join(EXAMPLES, `${name}.ts`), "utf8").split("/**\n")[1]!.split("\n")[0]!.replace(/^ \* ?/, "");
      const py = readFileSync(join(PYTHON_EXAMPLES, `${name.replaceAll("-", "_")}.py`), "utf8").split('"""')[1]!.split("\n")[0]!;
      expect(ts, name).toBe(py);
    }
  });
});

describe.skipIf(!storescu)("the examples as programs", () => {
  let dir: string;
  let server: Server;
  let reader: NopacsClients;

  beforeAll(async () => {
    dir = inject("examples");
    server = await startArchive(inject("binary"), inject("repo"), storescu!);
    reader = createNopacsClient({ baseUrl: `http://${server.address}`, key: server.key });
    for (let i = 0; i < 300; i++) {
      let n = 0n;
      for await (const p of pages(reader.catalog.listPatients, { tenant: TENANT }, "patients")) n += p.instanceCount;
      if (n === BigInt(STUDY.length)) return;
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error("the study was not archived in 30 seconds");
  });

  afterAll(async () => {
    await server?.close();
  });

  it("health prints serving and exits zero, with no key", async () => {
    const ran = await runExample(dir, "health", [], serverEnv(server.address));
    expect(ran.code, ran.stderr).toBe(0);
    expect(ran.stdout).toBe("serving\n");
  });

  it("health exits two for a server that does not answer, and says which variable is missing", async () => {
    const refused = await runExample(dir, "health", [], serverEnv(`127.0.0.1:${await freePort()}`));
    expect(refused.code).toBe(2);
    expect(refused.stdout).toBe("");
    expect(refused.stderr).toContain("no answer from the server");
    const none = await runExample(dir, "health", [], {});
    expect(none.code).toBe(2);
    expect(none.stderr).toContain("NOPACS_SERVER");
  });

  it("follow-studies reads the catalog and follows for the seconds it is given", async () => {
    const ran = await runExample(dir, "follow-studies", [TENANT, "2"], serverEnv(server.address, server.key));
    expect(ran.code, ran.stderr).toBe(0);
    expect(ran.stdout.split("\n")[0]).toMatch(/^read the catalog: \d+ studies$/);
    expect(ran.stdout + ran.stderr).not.toContain(server.key);
  });

  it("the examples refuse wrong arguments", async () => {
    const env = serverEnv(server.address, server.key);
    expect((await runExample(dir, "follow-studies", [], env)).code).toBe(2);
    expect((await runExample(dir, "follow-studies", [TENANT, "soon"], env)).code).toBe(2);
    expect((await runExample(dir, "label-new-studies", [TENANT], env)).code).toBe(2);
    expect((await runExample(dir, "download-package", [], env)).code).toBe(2);
    const link = await runExample(dir, "download-package", ["fetch", "not-a-url", "out"], env);
    expect(link.code).toBe(2);
    expect(link.stderr).toContain("the link is a URL");
  });

  it("download-package makes a link with the key and fetches it with the link alone", async () => {
    const env = serverEnv(server.address, server.key);
    const patient = (await pages(reader.catalog.listPatients, { tenant: TENANT }, "patients")[Symbol.asyncIterator]().next()).value!.label;
    const made = await runExample(dir, "download-package", ["make", TENANT, patient], env);
    expect(made.code, made.stderr).toBe(0);
    const [link, ...rest] = made.stdout.trim().split("\n");
    expect(rest).toEqual([]);
    expect(link!.startsWith(`http://${server.address}/`)).toBe(true);
    const out = mkdtempSync(join(tmpdir(), "nopacs-ex."));
    try {
      // The fetch is given no key and no server: the link is the credential.
      const fetched = await runExample(dir, "download-package", ["fetch", link!, out], {});
      expect(fetched.code, fetched.stderr).toBe(0);
      expect(fetched.stdout).toBe(`${STUDY.length} files checked\n`);
      expect(existsSync(join(out, "files"))).toBe(true);
    } finally {
      rmSync(out, { recursive: true, force: true });
    }
  });

  it("label-new-studies marks a new study and skips the one that came through its own receiver", async () => {
    // The application adds a topic, which needs the writer role; its own receiver is a second one.
    server.cli("grant", "set", server.key.split("_")[1]!, "--role", "writer", "--tenant", TENANT);
    const port = await freePort();
    server.cli("setting", "set", "receiver.ports", `${server.receiverPort},${port}`, "--tenant", TENANT);
    server.cli("receiver", "add", TENANT, "results", "--storage", "main", "--port", String(port), "--aet", "RESULTS",
      "--allow-aet", "STORESCU", "--quiet-period", "5s", "--enabled");

    const app = startExample(dir, "label-new-studies", [TENANT, "results", "30"], serverEnv(server.address, server.key));
    // Its first line says it follows; only then do the files arrive, so the events are its to read.
    expect(await app.waitLine("following ")).toBe(`following ${TENANT}, skipping what arrives through results`);
    const corpus = join(inject("repo"), "internal", "receive", "testdata");
    await send(storescu!, server.receiverPort, "ARCHIVE", [join(corpus, "MR_small.dcm")]);
    await send(storescu!, port, "RESULTS", [join(corpus, "CT_small.dcm")]);
    const ran = await app.done;
    expect(ran.code, ran.stderr).toBe(0);
    const lines = ran.stdout.trim().split("\n");

    const skipped = lines.filter((l) => l.startsWith("skipped "));
    expect(skipped).toHaveLength(1);
    expect(skipped[0]).toMatch(/arrived through results$/);
    const labeled = lines.filter((l) => l.startsWith("labeled "));
    expect(labeled).toHaveLength(1);
    expect(labeled[0]).toMatch(/: looked-at$/);
    // The steps, in order, for the study that was looked at.
    expect(lines.filter((l) => !l.startsWith("skipped ")).map((l) => l.split(" ")[0])).toEqual(["following", "study", "series", "rendered", "labeled"]);
    expect(lines.some((l) => l.startsWith("series 1: first is MR with 1 instances"))).toBe(true);
    expect(lines.some((l) => /^rendered image\/jpeg, \d+ bytes$/.test(l))).toBe(true);

    // The topic is on the study that was looked at and not on the skipped one.
    const topics = async (line: string) => {
      const [patientLabel, studyLabel] = line.split(" ")[1]!.replace(/:$/, "").split("/");
      const { row } = await reader.topics.getTopics({ tenant: TENANT, target: { patientLabel, studyLabel } });
      return row!.topics.map((t) => t.topic);
    };
    expect(await topics(labeled[0]!)).toContain("looked-at");
    expect(await topics(skipped[0]!)).not.toContain("looked-at");
  }, 120_000);
});

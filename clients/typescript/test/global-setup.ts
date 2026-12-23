// SPDX-License-Identifier: Apache-2.0

import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import type { TestProject } from "vitest/node";

declare module "vitest" {
  export interface ProvidedContext {
    /** Path of the nopacs binary; nopacs-server is built beside it. */
    binary: string;
    /** Path of the repository, where api/not-served.txt is. */
    repo: string;
    /** Where the examples are compiled to: `examples/*.js` beside the `src` they import. */
    examples: string;
  }
}

/** Builds the nopacs and nopacs-server binaries once, static as the release is, for every test file. */
export default function setup(project: TestProject): () => void {
  const repo = resolve(dirname(fileURLToPath(import.meta.url)), "..", "..", "..");
  // A short directory: the local socket's path must fit a Unix socket address.
  const base = existsSync("/tmp") ? "/tmp" : tmpdir();
  const work = mkdtempSync(join(base, "nopacs-ts."));
  const binary = join(work, "nopacs");
  // The server is built beside the command line: the tests find it by that name.
  for (const name of ["nopacs", "nopacs-server"]) {
    execFileSync("go", ["build", "-o", join(work, name), `./cmd/${name}`], {
      cwd: repo,
      env: { ...process.env, CGO_ENABLED: "0" },
      stdio: "inherit",
      timeout: 600_000,
    });
  }
  // The examples, compiled with the package's own compiler beside the source
  // they import, so each runs as `node examples/<name>.js` the way a reader
  // runs it; the dependencies are the package's installed ones.
  const clientDir = join(repo, "clients", "typescript");
  const examples = join(work, "examples-js");
  mkdirSync(examples);
  execFileSync(join(clientDir, "node_modules", ".bin", "tsc"), ["-p", "tsconfig.examples.json", "--outDir", examples], {
    cwd: clientDir,
    stdio: "inherit",
    timeout: 600_000,
  });
  writeFileSync(join(examples, "package.json"), '{"type":"module"}\n');
  symlinkSync(join(clientDir, "node_modules"), join(examples, "node_modules"), "dir");
  project.provide("binary", binary);
  project.provide("repo", repo);
  project.provide("examples", examples);
  return () => rmSync(work, { recursive: true, force: true });
}

// SPDX-License-Identifier: Apache-2.0

import { spawn, type ChildProcess } from "node:child_process";
import { join } from "node:path";

/** What an example printed and how it ended. */
export interface Ran {
  code: number | null;
  stdout: string;
  stderr: string;
}

/** An example started as a process: its child, its lines so far, and its end. */
export interface Running {
  child: ChildProcess;
  /** Resolves with the first line of standard output that starts with `prefix`, as soon as it is printed. */
  waitLine(prefix: string, timeoutMs?: number): Promise<string>;
  /** Resolves when the process has ended. */
  done: Promise<Ran>;
}

/**
 * Starts the compiled example `<name>.js` the way a reader runs it, as
 * `node examples/<name>.js args...`, with the given variables on top of the
 * path only, so a variable of this machine cannot change what it does.
 */
export function startExample(dir: string, name: string, args: string[], env: Record<string, string> = {}): Running {
  const child = spawn(process.execPath, [join(dir, "examples", `${name}.js`), ...args], {
    env: { PATH: process.env.PATH ?? "", ...env },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let stdout = "";
  let stderr = "";
  const waiting: { prefix: string; resolve: (line: string) => void }[] = [];
  child.stdout!.setEncoding("utf8").on("data", (chunk: string) => {
    stdout += chunk;
    for (const w of [...waiting]) {
      const line = stdout.split("\n").find((l) => l.startsWith(w.prefix));
      if (line !== undefined) {
        waiting.splice(waiting.indexOf(w), 1);
        w.resolve(line);
      }
    }
  });
  child.stderr!.setEncoding("utf8").on("data", (chunk: string) => (stderr += chunk));
  const done = new Promise<Ran>((resolve) => child.on("close", (code) => resolve({ code, stdout, stderr })));
  return {
    child,
    done,
    waitLine: (prefix, timeoutMs = 60_000) =>
      new Promise((resolve, reject) => {
        const line = stdout.split("\n").find((l) => l.startsWith(prefix));
        if (line !== undefined) return resolve(line);
        const timer = setTimeout(() => reject(new Error(`no line starting ${JSON.stringify(prefix)} in ${timeoutMs} ms: ${stdout}${stderr}`)), timeoutMs);
        waiting.push({ prefix, resolve: (l) => (clearTimeout(timer), resolve(l)) });
      }),
  };
}

/** Runs an example to its end. */
export async function runExample(dir: string, name: string, args: string[], env: Record<string, string> = {}): Promise<Ran> {
  return startExample(dir, name, args, env).done;
}

/** The variables of the command line that name a server and a key. */
export const serverEnv = (address: string, key?: string): Record<string, string> => ({
  NOPACS_SERVER: `http://${address}`,
  ...(key ? { NOPACS_KEY: key } : {}),
});

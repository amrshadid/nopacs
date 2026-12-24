// SPDX-License-Identifier: Apache-2.0

/**
 * Say whether a server is up, before anything that needs a key.
 *
 * Asks the server's health service, which needs no key and is sent none, and
 * prints "serving" or "not serving". Exit status 0 when it serves, 1 when it
 * does not, 2 when it could not be reached.
 *
 *     NOPACS_SERVER=https://nopacs.example.org:8443 node health.js
 *
 * The server and the authorities come from the variables the command line
 * reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS, which
 * is accepted only for an address on this machine) and NOPACS_CA_FILE names a
 * PEM file of authorities to trust, for a server with a private certificate. No
 * key is needed: a client made without one can ask the health service and
 * nothing else. In your own project import the client from "nopacs/node".
 */
import { realpathSync } from "node:fs";
import { pathToFileURL } from "node:url";

import { NopacsError, clientFromEnv } from "../src/node.js";

/** Runs the example from the command line: no arguments. */
export async function main(
  argv: string[],
  env: NodeJS.ProcessEnv,
  out: (line: string) => void,
  err: (line: string) => void = console.error,
): Promise<number> {
  if (argv.length !== 0) {
    err("usage: health");
    return 2;
  }
  let client;
  try {
    client = clientFromEnv(env, { keyRequired: false, timeoutMs: 5000 });
  } catch (e) {
    if (!(e instanceof TypeError)) throw e;
    err(e.message);
    return 2;
  }
  try {
    const serving = await client.health();
    out(serving ? "serving" : "not serving");
    return serving ? 0 : 1;
  } catch (e) {
    if (!(e instanceof NopacsError)) throw e;
    err(`no answer from the server: ${e.rawMessage}`);
    return 2;
  }
}

// Run when this file is the program, not when a test or an application imports it.
if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  process.exitCode = await main(process.argv.slice(2), process.env, console.log);
}

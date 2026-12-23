// SPDX-License-Identifier: Apache-2.0

/**
 * A platform hands its user one link; the user's tool fetches a study with it.
 *
 * Two halves that never meet but through a URL:
 *
 * - `make` runs on the platform's server, with the platform's own key, after
 *   the platform checked what its user may see. It asks nopacs for a package (a
 *   frozen set of instances as one tar) and prints the link to hand on. The key
 *   stays on the server: nobody downstream needs it.
 * - `fetch` runs on the user's side with the link alone. It fetches the
 *   archive in ranges and resumes after a break, extracts it, checks every file
 *   against the SHA-256 in the archive's manifest and prints how many it
 *   checked.
 *
 *     NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \
 *         node download-package.js make lab1 pat-0017/stu-0001 > link.txt
 *     node download-package.js fetch "$(cat link.txt)" ./out
 *
 * A reference is `patient`, `patient/study`, `patient/study/series` or
 * `patient/study/series/instance`, by the labels the archive shows. `make`
 * prints the link once; it is a credential until the package ends, so keep it
 * out of logs.
 *
 * `make` reads the server, the key and the authorities from the variables the
 * command line reads: NOPACS_SERVER is the server's URL (an http:// URL means no
 * TLS, which is accepted only for an address on this machine), NOPACS_KEY the
 * API key and NOPACS_CA_FILE a PEM file of authorities to trust, for a server
 * with a private certificate. The key needs the reader role on the tenant.
 * `fetch` reads only NOPACS_CA_FILE: the link is the credential. Only the
 * plain layout is read here: its `manifest-sha256.txt` is what `sha256sum -c`
 * reads. In your own project import the client from "nopacs/node".
 */
import { readFileSync, realpathSync } from "node:fs";
import { pathToFileURL } from "node:url";

import { PackageFormat, PackageLayout } from "../src/gen/nopacs/v1/download_pb.js";
import { clientFromEnv, fetchPackage, NopacsError, type NopacsClients } from "../src/node.js";

const USAGE = "usage: download-package make <tenant> <reference>... | fetch <link> <directory>";

/**
 * Makes a package of the referenced instances and returns one link for each
 * part. `base` is the server's address as the user reaches it
 * (`https://host`); the archive answers a path, and the platform decides what
 * is put before it. The set is frozen now: the same link always serves the same
 * files. The links are shown only by this call; the archive keeps a hash of the
 * token.
 */
export async function makePackage(
  client: NopacsClients,
  base: string,
  tenant: string,
  references: string[],
  options: { lifetimeSeconds?: number; description?: string } = {},
): Promise<string[]> {
  const made = await client.downloads.createPackage({
    tenant,
    references,
    format: PackageFormat.TAR,
    layout: PackageLayout.PLAIN,
    lifetime: { seconds: BigInt(options.lifetimeSeconds ?? 24 * 60 * 60), nanos: 0 },
    description: options.description ?? "",
  });
  return made.parts.map((part) => base.replace(/\/+$/, "") + part.url);
}

/** Runs the example from the command line: `make TENANT REFERENCE...` or `fetch LINK DIRECTORY`. */
export async function main(
  argv: string[],
  env: NodeJS.ProcessEnv,
  out: (line: string) => void,
  err: (line: string) => void = console.error,
): Promise<number> {
  if (argv.length >= 3 && argv[0] === "make") {
    let client;
    try {
      client = clientFromEnv(env);
    } catch (e) {
      if (!(e instanceof TypeError)) throw e;
      err(e.message);
      return 2;
    }
    for (const link of await makePackage(client, env.NOPACS_SERVER!, argv[1]!, argv.slice(2))) out(link);
    return 0;
  }
  if (argv.length === 3 && argv[0] === "fetch") {
    if (!/^https?:\/\//i.test(argv[1]!)) {
      err("the link is a URL");
      return 2;
    }
    try {
      const ca = env.NOPACS_CA_FILE ? { ca: readFileSync(env.NOPACS_CA_FILE) } : undefined;
      out(`${await fetchPackage(argv[1]!, argv[2]!, { nodeOptions: ca })} files checked`);
    } catch (e) {
      err(`the package was not fetched whole: ${e instanceof NopacsError ? e.rawMessage : e instanceof Error ? e.message : "error"}`);
      return 1;
    }
    return 0;
  }
  err(USAGE);
  return 2;
}

// Run when this file is the program, not when a test or an application imports it.
if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  process.exitCode = await main(process.argv.slice(2), process.env, console.log);
}

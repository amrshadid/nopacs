// SPDX-License-Identifier: Apache-2.0

import { execFileSync, spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { Code, NopacsError } from "../src/browser.js";
import { exportRows } from "../src/node.js";
import { createNopacsClient } from "../src/node.js";
import { Server } from "./server.js";

const haveOpenssl = spawnSync("openssl", ["version"]).status === 0;

let server: Server;
let cert: string;

beforeAll(async () => {
  if (!haveOpenssl) return;
  // The server needs a certificate before it starts, and the installation's
  // directory is where one can be made.
  server = await Server.start(inject("binary"));
  cert = join(server.work, "cert.pem");
  const key = join(server.work, "key.pem");
  execFileSync("openssl", [
    "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
    "-days", "1", "-subj", "/CN=nopacs-test", "-addext", "subjectAltName=IP:127.0.0.1",
    "-keyout", key, "-out", cert,
  ], { stdio: "ignore" });
  await server.stop();
  await server.listen("--tls-cert", cert, "--tls-key", key);
});

afterAll(async () => {
  await server?.close();
});

const protocols = (): [string, object][] => [
  ["connect over HTTP/1.1", {}],
  ["connect over HTTP/2", { httpVersion: "2" as const }],
  ["grpc", { protocol: "grpc" as const }],
  ["grpc-web", { protocol: "grpc-web" as const }],
];

describe.skipIf(!haveOpenssl)("TLS with a private certificate authority", () => {
  for (const [name, extra] of protocols()) {
    it(`is trusted when the certificate is given, and refused without it: ${name}`, async () => {
      const baseUrl = `https://${server.address}`;
      const trusting = createNopacsClient({
        baseUrl, key: server.key, ...extra, nodeOptions: { ca: readFileSync(cert) },
      });
      const me = (await trusting.access.whoAmI({})).principal!;
      expect(me.caller.case === "key" && me.caller.value.holder).toBe("admin");

      const untrusting = createNopacsClient({ baseUrl, key: server.key, ...extra, timeoutMs: 10_000 });
      const err = await untrusting.access.whoAmI({}).then(
        () => { throw new Error("an untrusted certificate was accepted"); },
        (e: unknown) => e,
      );
      expect(err).toBeInstanceOf(NopacsError);
      // Connect's Node transport reports a failed handshake as Internal, with
      // the TLS library's message.
      expect((err as NopacsError).code).toBe(Code.Internal);
      expect((err as NopacsError).rawMessage).toMatch(/self-signed|certificate/);
    });
  }
});

describe.skipIf(!haveOpenssl)("a key bound to a TLS client certificate", () => {
  it("works only when the client presents the certificate, over every protocol and the export route", async () => {
    const ccert = join(server.work, "ccert.pem");
    const ckey = join(server.work, "ckey.pem");
    execFileSync("openssl", [
      "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes",
      "-days", "1", "-subj", "/CN=nopacs-client", "-keyout", ckey, "-out", ccert,
    ], { stdio: "ignore" });
    // The installation's own socket makes the key and binds it; the tenant is
    // made before the network listener is asked.
    const bound = server.cli("key", "create", "--holder", "bound", "--no-expiry").split("\n")[0]!.trim();
    const id = bound.split("_")[1]!;
    server.cli("grant", "set", id, "--role", "admin", "--installation");
    server.cli("key", "set", id, "--client-cert", ccert);
    server.cli("tenant", "create", "mtls");
    server.cli("grant", "set", id, "--role", "reader", "--tenant", "mtls");

    const baseUrl = `https://${server.address}`;
    const ca = readFileSync(cert);
    const identity = { ca, cert: readFileSync(ccert), key: readFileSync(ckey) };
    for (const [name, extra] of protocols()) {
      const presenting = createNopacsClient({ baseUrl, key: bound, ...extra, nodeOptions: identity });
      const me = (await presenting.access.whoAmI({})).principal!;
      expect(me.caller.case === "key" && me.caller.value.holder, name).toBe("bound");

      const bare = createNopacsClient({ baseUrl, key: bound, ...extra, nodeOptions: { ca } });
      const err = await bare.access.whoAmI({}).then(
        () => { throw new Error("a key bound to a certificate worked without it"); },
        (e: unknown) => e,
      );
      expect((err as NopacsError).code, `${name}: ${(err as NopacsError).message}`).toBe(Code.Unauthenticated);
    }
    const rows = [];
    for await (const r of exportRows({ baseUrl, key: bound, tenant: "mtls", format: "jsonl", nodeOptions: identity })) rows.push(r);
    expect(rows).toEqual([]);
    const refused = (async () => {
      for await (const _ of exportRows({ baseUrl, key: bound, tenant: "mtls", format: "jsonl", nodeOptions: { ca } })) void _;
    })();
    await expect(refused).rejects.toMatchObject({ code: Code.Unauthenticated });
  });
});

// SPDX-License-Identifier: Apache-2.0

import { createServer, type IncomingHttpHeaders, type Server as HttpServer } from "node:http";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { Code, NopacsError, createNopacsClient as createBrowserClient } from "../src/browser.js";
import { createNopacsClient as createNodeClient } from "../src/node.js";
import { freePort, Server } from "./server.js";

let server: Server;
let baseUrl: string;

beforeAll(async () => {
  server = await Server.start(inject("binary"));
  baseUrl = `http://${server.address}`;
});

afterAll(async () => {
  await server?.close();
});

/** Calls fn and answers the NopacsError it throws; fails when it does not throw. */
async function failure(fn: () => Promise<unknown>): Promise<NopacsError> {
  try {
    await fn();
  } catch (err) {
    expect(err).toBeInstanceOf(NopacsError);
    return err as NopacsError;
  }
  throw new Error("the call did not fail");
}

describe("health", () => {
  it("a running server is serving over every way the client can speak to it", async () => {
    const ways = [
      ["connect over HTTP/1.1 (node)", () => createNodeClient({ baseUrl, key: server.key })],
      ["connect over h2c (node)", () => createNodeClient({ baseUrl, key: server.key, httpVersion: "2" })],
      ["grpc (node)", () => createNodeClient({ baseUrl, key: server.key, protocol: "grpc" })],
      ["grpc-web (node)", () => createNodeClient({ baseUrl, key: server.key, protocol: "grpc-web" })],
      ["connect over fetch (browser entry)", () => createBrowserClient({ baseUrl, key: server.key })],
    ] as const;
    for (const [name, make] of ways) {
      expect(await make().health(), name).toBe(true);
    }
  });

  it("a service the health service does not know is NotFound", async () => {
    const err = await failure(() => createNodeClient({ baseUrl, key: server.key }).health("nopacs.v1.NoSuchService"));
    expect(err.code).toBe(Code.NotFound);
  });

  it("needs no key: one the server does not know changes nothing", async () => {
    const bad = `nopacs_${"1".repeat(12)}_${"2".repeat(40)}`;
    expect(await createNodeClient({ baseUrl, key: bad }).health()).toBe(true);
  });

  it("the browser entry too: a client made without a key asks health and refuses every other call", async () => {
    const nokey = createBrowserClient({ baseUrl });
    expect(await nokey.health()).toBe(true);
    expect((await failure(() => nokey.access.whoAmI({}))).code).toBe(Code.Unauthenticated);
  });

  it("an unreachable server is a NopacsError, not false", async () => {
    const port = await freePort();
    const err = await failure(() => createNodeClient({ baseUrl: `http://127.0.0.1:${port}`, key: server.key, timeoutMs: 5000 }).health());
    expect(err.code).toBe(Code.Unavailable);
  });
});

describe("health against a server that records what it receives", () => {
  let fake: HttpServer;
  let status = 1;
  let seen: IncomingHttpHeaders[] = [];
  let url = "";

  beforeAll(async () => {
    // Answers the Connect unary form of Check: HealthCheckResponse{status}, binary.
    fake = createServer((req, res) => {
      seen.push(req.headers);
      req.resume();
      req.on("end", () => {
        res.writeHead(200, { "content-type": "application/proto" });
        res.end(Buffer.from(status === 0 ? [] : [0x08, status]));
      });
    });
    await new Promise<void>((resolve) => fake.listen(0, "127.0.0.1", resolve));
    const address = fake.address();
    if (!address || typeof address === "string") throw new Error("no address");
    url = `http://127.0.0.1:${address.port}`;
  });

  afterAll(async () => {
    await new Promise<void>((resolve) => fake.close(() => resolve()));
  });

  it("sends no key, and only SERVING is true", async () => {
    const key = `nopacs_${"1".repeat(12)}_${"2".repeat(40)}`;
    for (const [code, want] of [[1, true], [2, false], [3, false], [0, false]] as const) {
      status = code;
      seen = [];
      expect(await createNodeClient({ baseUrl: url, key }).health(), `status ${code}`).toBe(want);
      expect(seen).toHaveLength(1);
      expect(seen[0]).not.toHaveProperty("authorization");
    }
  });

  it("a client made without a key asks health, and any other call fails before it is sent", async () => {
    status = 1;
    seen = [];
    const nokey = createNodeClient({ baseUrl: url });
    expect(await nokey.health()).toBe(true);
    const err = await failure(() => nokey.access.whoAmI({}));
    expect(err.code).toBe(Code.Unauthenticated);
    expect(err.rawMessage).toContain("without a key");
    // Only the health call reached the server, and it carried no key.
    expect(seen).toHaveLength(1);
    expect(seen[0]).not.toHaveProperty("authorization");
  });
});

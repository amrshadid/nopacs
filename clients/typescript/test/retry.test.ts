// SPDX-License-Identifier: Apache-2.0

import { readdirSync } from "node:fs";
import { createServer, type Server as HttpServer } from "node:http";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Code, createNopacsClient, NopacsError } from "../src/node.js";
import type { NopacsClients } from "../src/node.js";
import { mayRepeat } from "../src/retry.js";

/**
 * The opt-in retry: which calls are sent again, after which answers, and how
 * often. A stand-in server answers the tenant service's methods with a failure
 * a set number of times, so each rule is read from the number of calls it
 * received. The set of methods the contract allows is read from the generated
 * descriptors, not from a list of names.
 */

const KEY = `nopacs_${"1".repeat(12)}_${"2".repeat(40)}`;

const varint = (n: number): number[] => {
  const out: number[] = [];
  while (n >= 0x80) {
    out.push((n & 0x7f) | 0x80);
    n = Math.floor(n / 128);
  }
  return [...out, n];
};

/** A google.rpc.RetryInfo naming a delay, base64 as the Connect protocol's JSON carries a detail. */
const retryInfo = (nanos: number): string => {
  const duration = [0x10, ...varint(nanos)];
  return Buffer.from([0x0a, duration.length, ...duration]).toString("base64").replace(/=+$/, "");
};

describe("the retry of ordinary calls", () => {
  let http: HttpServer;
  let base: string;
  let calls: Record<string, number>;
  let failures: number;
  let status: { http: number; code: string };
  let delayNanos: number;

  beforeAll(async () => {
    http = createServer((req, res) => {
      req.resume();
      req.on("end", () => {
        const name = (req.url ?? "").split("/").pop()!;
        calls[name] = (calls[name] ?? 0) + 1;
        if (name === "Watch") {
          // A server stream answers 200 and ends with an error in its last envelope.
          const end = Buffer.from(JSON.stringify({ error: { code: "unavailable", message: "the stream ended" } }));
          const head = Buffer.alloc(5);
          head[0] = 0x02;
          head.writeUInt32BE(end.length, 1);
          res.writeHead(200, { "content-type": "application/connect+proto" });
          res.end(Buffer.concat([head, end]));
          return;
        }
        if (calls[name]! <= failures) {
          const details = delayNanos ? [{ type: "google.rpc.RetryInfo", value: retryInfo(delayNanos) }] : [];
          res.writeHead(status.http, { "content-type": "application/json" });
          res.end(JSON.stringify({ code: status.code, message: "the server is away", details }));
          return;
        }
        // The empty message, in the protocol's binary form.
        res.writeHead(200, { "content-type": "application/proto" });
        res.end();
      });
    });
    await new Promise<void>((resolve) => http.listen(0, "127.0.0.1", resolve));
    base = `http://127.0.0.1:${(http.address() as { port: number }).port}`;
  });

  afterAll(async () => {
    await new Promise<void>((resolve) => http.close(() => resolve()));
  });

  beforeEach(() => {
    calls = {};
    failures = 1;
    status = { http: 503, code: "unavailable" };
    delayNanos = 0;
  });

  const client = (retry?: { attempts?: number; maxWait?: number }): NopacsClients => createNopacsClient({ baseUrl: base, key: KEY, retry });

  it("repeats nothing unless a retry is given", async () => {
    const err = await client().tenants.listTenants({}).catch((e) => e);
    expect(err).toBeInstanceOf(NopacsError);
    expect(err.code).toBe(Code.Unavailable);
    expect(calls).toEqual({ ListTenants: 1 });
  });

  it("sends a read again after unavailable, with a wait that doubles from 0.2 seconds", async () => {
    failures = 2;
    const started = Date.now();
    await client({ attempts: 3, maxWait: 10 }).tenants.listTenants({});
    const elapsed = Date.now() - started;
    expect(calls).toEqual({ ListTenants: 3 });
    expect(elapsed).toBeGreaterThanOrEqual(580);
    expect(elapsed).toBeLessThan(5000);
  });

  it("caps the attempts: a server that stays away is asked `attempts` times, then its error is thrown", async () => {
    failures = 99;
    const err = await client({ attempts: 2, maxWait: 10 }).tenants.listTenants({}).catch((e) => e);
    expect(err.code).toBe(Code.Unavailable);
    expect(calls).toEqual({ ListTenants: 2 });
  });

  it("sends an idempotent method again: DeleteTenant leaves the same state when repeated", async () => {
    await client({}).tenants.deleteTenant({ name: "t" });
    expect(calls).toEqual({ DeleteTenant: 2 });
  });

  it("never sends a create without a key again: the first attempt may have made the tenant", async () => {
    const err = await client({}).tenants.createTenant({ name: "t" }).catch((e) => e);
    expect(err.code).toBe(Code.Unavailable);
    expect(calls).toEqual({ CreateTenant: 1 });
  });

  it("sends a create with an idempotency key again: the server answers a repeated key once", async () => {
    await client({}).tenants.createTenant({ name: "t", idempotencyKey: "k1" });
    expect(calls).toEqual({ CreateTenant: 2 });
  });

  it("waits the delay an error names, whatever its code", async () => {
    status = { http: 429, code: "resource_exhausted" };
    delayNanos = 300_000_000;
    const started = Date.now();
    await client({}).tenants.listTenants({});
    expect(Date.now() - started).toBeGreaterThanOrEqual(280);
    expect(calls).toEqual({ ListTenants: 2 });
  });

  it("does not wait a delay that passes the total wait: it throws the error that asked", async () => {
    status = { http: 429, code: "resource_exhausted" };
    delayNanos = 900_000_000;
    const err = await client({ attempts: 3, maxWait: 0.5 }).tenants.listTenants({}).catch((e) => e);
    expect(err.code).toBe(Code.ResourceExhausted);
    expect(err.retryDelayMs).toBe(900);
    expect(calls).toEqual({ ListTenants: 1 });
  });

  it("does not repeat another failure that names no delay", async () => {
    status = { http: 403, code: "permission_denied" };
    const err = await client({}).tenants.listTenants({}).catch((e) => e);
    expect(err.code).toBe(Code.PermissionDenied);
    expect(calls).toEqual({ ListTenants: 1 });
  });

  it("never repeats a stream: followEvents resumes it from a cursor instead", async () => {
    const stream = client({}).monitor.watch({ scope: { kind: { case: "tenant", value: "t" } } });
    await expect((async () => { for await (const _ of stream) void _; })()).rejects.toMatchObject({ code: Code.Unavailable });
    expect(calls).toEqual({ Watch: 1 });
  });

  it("refuses a retry that cannot be followed", () => {
    expect(() => client({ attempts: 0 })).toThrow(TypeError);
    expect(() => client({ maxWait: -1 })).toThrow(TypeError);
  });

  it("reads the methods it may repeat from the contract's descriptors: every NO_SIDE_EFFECTS or IDEMPOTENT one, and no other", async () => {
    const dir = join(dirname(fileURLToPath(import.meta.url)), "..", "src", "gen", "nopacs", "v1");
    let repeatable = 0;
    let other = 0;
    for (const file of readdirSync(dir).filter((f) => f.endsWith("_pb.ts"))) {
      const module = (await import(`../src/gen/nopacs/v1/${file.replace(/\.ts$/, ".js")}`)) as Record<string, unknown>;
      for (const value of Object.values(module)) {
        const service = value as { kind?: string; methods?: Parameters<typeof mayRepeat>[0][] };
        if (service?.kind !== "service") continue;
        for (const method of service.methods!) {
          const want = method.methodKind === "unary" && (method.idempotency === 1 || method.idempotency === 2);
          expect(mayRepeat(method, undefined), `${method.parent.name}.${method.name}`).toBe(want);
          if (method.methodKind === "unary") want ? repeatable++ : other++;
        }
      }
    }
    // The contract marks most reads, and the deletes and sets that a repeat leaves as they were.
    expect(repeatable).toBeGreaterThan(100);
    expect(other).toBeGreaterThan(20);
  });
});

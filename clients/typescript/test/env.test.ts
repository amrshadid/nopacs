// SPDX-License-Identifier: Apache-2.0

import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { clientFromEnv, createNopacsClient } from "../src/node.js";
import { Server } from "./server.js";

/** A client made from the variables the command line reads, against a real server. */
describe("clientFromEnv", () => {
  let server: Server;

  beforeAll(async () => {
    server = await Server.start(inject("binary"));
  });

  afterAll(async () => {
    await server?.close();
  });

  it("makes a client of NOPACS_SERVER and NOPACS_KEY, and an http URL means no TLS", async () => {
    const client = clientFromEnv({ NOPACS_SERVER: `http://${server.address}`, NOPACS_KEY: server.key });
    expect(await client.health()).toBe(true);
    const me = await client.access.whoAmI({});
    expect(me.principal?.caller.case).toBe("key");
  });

  it("makes a client that only asks health when the key is not required and not set", async () => {
    const client = clientFromEnv({ NOPACS_SERVER: `http://${server.address}` }, { keyRequired: false });
    expect(await client.health()).toBe(true);
    await expect(client.access.whoAmI({})).rejects.toMatchObject({ code: 16 });
  });

  it("names the variable that is needed and not set", () => {
    expect(() => clientFromEnv({})).toThrow(/NOPACS_SERVER/);
    expect(() => clientFromEnv({ NOPACS_SERVER: `http://${server.address}` })).toThrow(/NOPACS_KEY/);
  });

  it("refuses a NOPACS_SERVER that is not an http or https URL, naming the variable, as the command line does", () => {
    for (const bad of ["nopacs.example.org:8443", "ftp://x", "127.0.0.1:1", "not a url"]) {
      expect(() => clientFromEnv({ NOPACS_SERVER: bad, NOPACS_KEY: server.key }), bad).toThrow(/NOPACS_SERVER is not an http/);
    }
  });

  it("makes createNopacsClient refuse any scheme but http and https, even with allowInsecure", () => {
    for (const bad of ["nopacs.example.org:8443", "ftp://x", "ws://127.0.0.1:1"]) {
      expect(() => createNopacsClient({ baseUrl: bad, key: server.key }), bad).toThrow(TypeError);
      expect(() => createNopacsClient({ baseUrl: bad, key: server.key, allowInsecure: true }), bad).toThrow(/https:\/\/ or http:\/\//);
    }
  });

  it("reads the authorities file, so a file that is not there is the caller's error", () => {
    expect(() => clientFromEnv({ NOPACS_SERVER: `http://${server.address}`, NOPACS_KEY: server.key, NOPACS_CA_FILE: "/nonexistent/ca.pem" })).toThrow(/ENOENT/);
  });

  it("lets the options win over the variables: a retry is passed through", async () => {
    const client = clientFromEnv({ NOPACS_SERVER: `http://${server.address}`, NOPACS_KEY: server.key }, { retry: { attempts: 2 } });
    expect(await client.health()).toBe(true);
    expect(() => clientFromEnv({ NOPACS_SERVER: `http://${server.address}`, NOPACS_KEY: server.key }, { retry: { attempts: 0 } })).toThrow(TypeError);
  });
});

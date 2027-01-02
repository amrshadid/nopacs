// SPDX-License-Identifier: Apache-2.0

import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";

import { clone, create, equals } from "@bufbuild/protobuf";

import { Code, NopacsError } from "../src/browser.js";
import { createNopacsClient } from "../src/node.js";
import { QueryRetrieveSchema } from "../src/gen/nopacs/v1/receiver_pb.js";
import { Transcode } from "../src/gen/nopacs/v1/sender_pb.js";
import { freePort, Server } from "./server.js";

const TENANT = "ts-qr";

describe("what one caller of a receiver's Query/Retrieve has of its own", () => {
  let server: Server;
  let port: number;

  beforeAll(async () => {
    server = await Server.start(inject("binary"));
    port = await freePort();
    const roots = join(server.work, "roots");
    mkdirSync(roots);
    server.cli("setting", "set", "storage.directory-roots", `fast=${roots}`);
    server.cli("setting", "set", "receiver.allow-as-received", "true");
    server.cli("tenant", "create", TENANT);
    server.cli("grant", "set", server.key.split("_")[1]!, "--role", "admin", "--tenant", TENANT);
    server.cli("setting", "set", "receiver.ports", String(port), "--tenant", TENANT);
    server.cli("storage", "add", TENANT, "main", "--type", "dir", "--root", "fast");
    server.cli("setting", "set", "sender.destinations", "192.0.2.9");
    server.cli("sender", "add", TENANT, "viewer", "--host", "192.0.2.9", "--port", "104", "--called-aet", "VIEWER", "--calling-aet", "ARCHIVE");
  }, 120_000);

  afterAll(async () => {
    await server?.close();
  });

  // An empty list of destinations, which is none at all, is told from no list,
  // which is all of the block's; a limit left out is told from one given, and a
  // limit of zero is refused with the path of its field.
  it("comes back as it was sent", async () => {
    const client = createNopacsClient({ baseUrl: `http://127.0.0.1:${server.port}`, key: server.key });
    const from = { addressRange: "127.0.0.1/32" };
    const block = create(QueryRetrieveSchema, {
      move: true,
      studyRoot: true,
      destinations: ["viewer"],
      moveAsCalled: true,
      transcode: Transcode.LOSSLESS,
      callers: [
        { ...from, callingAeTitle: "ONE", moveDestinations: { senders: ["viewer"] }, maxAssociations: 2 },
        { ...from, callingAeTitle: "NONE", moveDestinations: {} },
        { ...from, callingAeTitle: "ALL" },
      ],
    });
    const add = (name: string, queryRetrieve: typeof block) =>
      client.receivers.createReceiver({
        tenant: TENANT,
        receiver: { name, storage: "main", enabled: false, type: { case: "dimse", value: { port, aeTitle: "TSTEST", queryRetrieve } } },
      });
    await add("scanner", block);
    const got = (await client.receivers.getReceiver({ tenant: TENANT, name: "scanner" })).receiver!;
    if (got.type.case !== "dimse") throw new Error("not a DIMSE receiver");
    const answered = got.type.value.queryRetrieve!;
    expect(equals(QueryRetrieveSchema, answered, block)).toBe(true);
    const [one, none, every] = answered.callers;
    expect([one!.moveDestinations?.senders, one!.maxAssociations]).toEqual([["viewer"], 2]);
    expect(none!.moveDestinations?.senders).toEqual([]);
    expect([every!.moveDestinations, every!.maxAssociations]).toEqual([undefined, undefined]);

    const zero = clone(QueryRetrieveSchema, block);
    zero.callers[2]!.maxAssociations = 0;
    const err = await add("other", zero).then(
      () => undefined,
      (e: unknown) => e,
    );
    expect(err).toBeInstanceOf(NopacsError);
    expect((err as NopacsError).code).toBe(Code.InvalidArgument);
    expect((err as NopacsError).message).toContain("callers[2].max_associations");
  });
});

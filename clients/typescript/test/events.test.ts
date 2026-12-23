// SPDX-License-Identifier: Apache-2.0

import { Code, type Client } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { EventType, type MonitorService } from "../src/gen/nopacs/v1/monitor_pb.js";
import { EventsLostError, NopacsError, Reason, followEvents, type FollowEventsOptions } from "../src/node.js";

type Item = Record<string, unknown> | Error;
type Request = { scope: { kind: { case: string } }; cursor?: string; types: EventType[]; tenantCursors?: Record<string, string>; resume?: boolean };

const event = (cursor: string, tenant = "") => ({ kind: { case: "event", value: { cursor, tenant } } });
const alive = (cursor = "", tenantCursors: Record<string, string> = {}, full = false) => ({
  kind: { case: "keepAlive", value: { cursor, tenantCursors, full } },
});
const fail = (code: Code) => new NopacsError(code, "no");

const text = new TextEncoder();
const field = (number: number, value: string) => {
  const bytes = text.encode(value);
  return [(number << 3) | 2, bytes.length, ...bytes];
};

/** An error that carries the reason the way an answer does: as the ErrorInfo detail of the server's domain. */
const lost = (reason: string) =>
  new NopacsError(Code.OutOfRange, "gone", "", {
    details: [{ type: "google.rpc.ErrorInfo", value: Uint8Array.from([...field(1, reason), ...field(2, "nopacs")]) }],
  });

/** A monitor whose `watch` plays one scripted stream for each call; an Error in a script is thrown there. */
function feed(...streams: Item[][]) {
  const requests: { request: Request; timeoutMs: number | undefined }[] = [];
  const monitor = {
    watch(request: Request, options?: { timeoutMs?: number }) {
      requests.push({ request: structuredClone(request), timeoutMs: options?.timeoutMs });
      const script = streams.shift() ?? [];
      return (async function* () {
        for (const item of script) {
          if (item instanceof Error) throw item;
          yield item;
        }
      })();
    },
  } as unknown as Client<typeof MonitorService>;
  const waits: number[] = [];
  const follow = (options: FollowEventsOptions) => followEvents(monitor, { sleep: async (s) => void waits.push(s), ...options });
  return { follow, requests, waits };
}

async function collect<T>(it: AsyncIterable<T>): Promise<T[]> {
  const out: T[] = [];
  for await (const x of it) out.push(x);
  return out;
}

describe("followEvents", () => {
  it("yields each event with the cursor to resume from", async () => {
    const f = feed([alive("k0"), event("c1"), event("c2")]);
    const got = await collect(f.follow({ tenant: "lab", types: [EventType.STUDY_SETTLED], cursor: "c0", maxStreams: 1 }));
    expect(got.map((g) => [g.event.cursor, g.cursor])).toEqual([["c1", "c1"], ["c2", "c2"]]);
    const { request } = f.requests[0]!;
    expect(request.scope.kind).toEqual({ case: "tenant", value: "lab" });
    expect(request.cursor).toBe("c0");
    expect(request.types).toEqual([EventType.STUDY_SETTLED]);
  });

  it("opens a stream that ended again from the last cursor of an event or a keep-alive", async () => {
    const f = feed([alive("k0"), event("c1"), alive("k1")], [alive("k1"), event("c2")], []);
    const got = await collect(f.follow({ tenant: "lab", maxStreams: 3 }));
    expect(got.map((g) => g.cursor)).toEqual(["c1", "c2"]);
    // The second stream starts from the keep-alive after the event; the third from the last event.
    expect(f.requests.map((r) => r.request.cursor)).toEqual(["", "k1", "c2"]);
  });

  it.each([Code.Unavailable, Code.DeadlineExceeded])("resumes after code %s alike", async (code) => {
    const f = feed([event("c1"), fail(code)], [event("c2")]);
    const got = await collect(f.follow({ tenant: "lab", maxStreams: 2 }));
    expect(got.map((g) => g.cursor)).toEqual(["c1", "c2"]);
    expect(f.requests.map((r) => r.request.cursor)).toEqual(["", "c1"]);
  });

  it("doubles the wait between streams to its cap and starts again after an event", async () => {
    const away = () => fail(Code.Unavailable);
    const f = feed([away()], [away()], [away()], [away()], [event("c1")], [away()], []);
    await collect(f.follow({ tenant: "lab", backoff: 1, maxBackoff: 3, maxStreams: 7 }));
    // 1, 2, 3 (capped), 3; the stream with an event waits nothing; the next failure starts at 1.
    expect(f.waits).toEqual([1, 2, 3, 3, 1]);
  });

  it("gives each stream the deadline it was asked for, in seconds", async () => {
    const f = feed([], []);
    await collect(f.follow({ tenant: "lab", streamTimeout: 7, maxStreams: 2 }));
    expect(f.requests.map((r) => r.timeoutMs)).toEqual([7000, 7000]);
  });

  it.each([Reason.CURSOR_EXPIRED, Reason.EVENT_HISTORY_CHANGED])("throws one error that carries the reason %s", async (reason) => {
    const f = feed([event("c1")], [lost(reason)]);
    const seen: string[] = [];
    const err = await (async () => {
      try {
        for await (const g of f.follow({ tenant: "lab", cursor: "old" })) seen.push(g.cursor);
      } catch (e) {
        return e;
      }
    })();
    expect(seen).toEqual(["c1"]);
    expect(err).toBeInstanceOf(EventsLostError);
    expect(err).toBeInstanceOf(NopacsError);
    expect((err as EventsLostError).reason).toBe(reason);
    expect((err as EventsLostError).code).toBe(Code.OutOfRange);
  });

  it("throws any other failure as it is", async () => {
    const f = feed([fail(Code.PermissionDenied)]);
    const err = await collect(f.follow({ tenant: "lab" })).catch((e) => e);
    expect(err).toBeInstanceOf(NopacsError);
    expect(err).not.toBeInstanceOf(EventsLostError);
    expect(err.code).toBe(Code.PermissionDenied);
  });

  it("follows several tenants through the installation, a cursor for each, and reads past the ones not asked for", async () => {
    const f = feed(
      [alive("", { a: "a0", b: "b0" }, true), event("a1", "a"), event("b1", "b"), event("z1", "z"), alive("", { a: "a1" })],
      [event("a2", "a")],
    );
    const got = await collect(f.follow({ tenants: ["a", "b"], maxStreams: 2 }));
    expect(got.map((g) => [g.event.tenant, g.cursors.a, g.cursors.b])).toEqual([
      ["a", "a1", "b0"],
      ["b", "a1", "b1"],
      ["a", "a2", "b1"],
    ]);
    const [first, second] = f.requests.map((r) => r.request);
    expect(first!.scope.kind.case).toBe("installation");
    expect(first!.resume).toBe(false);
    expect(first!.tenantCursors).toEqual({});
    // The second stream resumes: every tenant from where it stood, new ones from their first event.
    expect(second!.resume).toBe(true);
    expect(second!.tenantCursors).toEqual({ a: "a1", b: "b1", z: "z1" });
  });

  it("starts as a resume when a map of cursors is given", async () => {
    const f = feed([]);
    await collect(f.follow({ tenants: ["a"], cursors: { a: "a7" }, maxStreams: 1 }));
    expect(f.requests[0]!.request.resume).toBe(true);
    expect(f.requests[0]!.request.tenantCursors).toEqual({ a: "a7" });
  });

  it("refuses the options that do not fit", async () => {
    const f = feed();
    for (const options of [
      {},
      { tenant: "a", tenants: ["b"] },
      { tenants: [] },
      { tenants: ["a"], cursor: "c" },
      { tenant: "a", cursors: { a: "c" } },
    ] as FollowEventsOptions[]) {
      await expect(collect(f.follow(options))).rejects.toThrow(TypeError);
    }
  });

  it("stops at an abort with a Canceled error instead of waiting out its backoff", async () => {
    const controller = new AbortController();
    const monitor = {
      watch: () =>
        (async function* () {
          yield alive("k0");
          throw fail(Code.Unavailable);
        })(),
    } as unknown as Client<typeof MonitorService>;
    const pending = collect(followEvents(monitor, { tenant: "lab", signal: controller.signal, backoff: 60 }));
    setTimeout(() => controller.abort(), 50);
    const err = await pending.catch((e) => e);
    expect(err).toBeInstanceOf(NopacsError);
    expect(err.code).toBe(Code.Canceled);
  });
});

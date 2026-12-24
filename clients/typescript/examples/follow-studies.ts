// SPDX-License-Identifier: Apache-2.0

/**
 * Keep a list of a tenant's studies in step with the archive, through lost events.
 *
 * A platform built on nopacs keeps its own table of the studies it has seen. It
 * reads the catalog once, then follows the tenant's feed of settled studies to
 * keep the table up to date. The feed can fail the platform in two ways that
 * reading the catalog again answers:
 *
 * - the cursor is older than the feed keeps (CURSOR_EXPIRED): events were lost;
 * - the feed began a new history (EVENT_HISTORY_CHANGED, after a restore or a
 *   rebuild of the catalog): the cursor means nothing in it.
 *
 * Both reach the program as one error, EventsLostError. A stream that merely
 * ends (the server stopped, the connection dropped) is followed on by the
 * client from the last cursor: nothing is lost and nothing is read twice.
 *
 * The position is taken from a status before the catalog is read, so a study
 * that settles while the catalog is being read is in the next event and is
 * counted once. It prints a line for each change of the table; with SECONDS it
 * stops after that long, without it it follows until interrupted.
 *
 *     NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \
 *         node follow-studies.js lab1
 *
 * The server, the key and the authorities come from the variables the command
 * line reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS,
 * which is accepted only for an address on this machine), NOPACS_KEY the API
 * key and NOPACS_CA_FILE a PEM file of authorities to trust, for a server with a
 * private certificate. The key needs the reader role on the tenant. In your own
 * project import the client from "nopacs/node".
 */
import { realpathSync } from "node:fs";
import { pathToFileURL } from "node:url";

import { EventType } from "../src/gen/nopacs/v1/monitor_pb.js";
import { Code, EventsLostError, NopacsError, clientFromEnv, pages, type NopacsClients } from "../src/node.js";

/** How long to wait, in milliseconds, before following on after a read of a study failed, so a database that is away is not asked in a tight loop. */
const PAUSE_MS = 1000;

/**
 * What the platform keeps between runs: its table and the feed's position. A
 * real platform stores both in its own database, in one transaction, so a
 * restart resumes from the cursor of the last event whose study it holds.
 */
export interface Mirror {
  /** Instances held, by `<patient label>/<study label>`. */
  studies: Map<string, bigint>;
  /** The last cursor seen; empty before the first read of the catalog. */
  cursor: string;
  /** Receptions already counted, so an event delivered twice is counted once. */
  seen: Set<string>;
  /** How many times the catalog was read again after the first. */
  rereads: number;
}

/** An empty mirror, which has seen nothing. */
export const newMirror = (): Mirror => ({ studies: new Map(), cursor: "", seen: new Set(), rereads: 0 });

/** Replaces the table with the catalog's studies, from a status taken first. */
export async function readCatalog(client: NopacsClients, tenant: string, mirror: Mirror): Promise<void> {
  const status = await client.monitor.getStatus({ scope: { kind: { case: "tenant", value: tenant } } });
  const studies = new Map<string, bigint>();
  for await (const study of pages(client.catalog.listStudies, { tenant }, "studies")) {
    studies.set(`${study.patientLabel}/${study.label}`, study.instanceCount);
  }
  mirror.studies = studies;
  mirror.cursor = status.tenants[0]?.eventCursor ?? "";
  // Receptions of the old position are not events of the new one.
  mirror.seen.clear();
}

/** What {@link followStudies} takes besides the client, the tenant and the mirror. */
export interface FollowStudiesOptions {
  /** Seconds each stream may stay open before it ends by a deadline and is followed on. */
  deadline?: number;
  /** Return after this many streams have ended; absent to follow for ever. */
  streams?: number;
  /** Stops the following. */
  signal?: AbortSignal;
}

/**
 * Follows the feed of settled studies, yielding a line for each change of the
 * table. Reads the catalog first when the mirror has no position. Each stream is
 * bounded by `deadline` seconds, and the call returns after `streams` of them
 * (forever when absent), so a caller that must stop does. The mirror is the
 * checkpoint: call again with it to follow on. The call also returns when the
 * read of a study fails because the server cannot answer: the event is not
 * recorded, and following on from the mirror delivers it again.
 */
export async function* followStudies(
  client: NopacsClients,
  tenant: string,
  mirror: Mirror,
  o: FollowStudiesOptions = {},
): AsyncGenerator<string> {
  if (!mirror.cursor) {
    await readCatalog(client, tenant, mirror);
    yield `read the catalog: ${mirror.studies.size} studies`;
  }
  for (;;) {
    try {
      const feed = client.followEvents({
        tenant,
        types: [EventType.STUDY_SETTLED],
        cursor: mirror.cursor,
        streamTimeout: o.deadline,
        maxStreams: o.streams,
        signal: o.signal,
      });
      for await (const followed of feed) {
        const p = followed.event.payload;
        if (p.case !== "studySettled") continue;
        const settled = p.value;
        if (mirror.seen.has(settled.reception) || !settled.studyLabel) {
          mirror.cursor = followed.cursor;
          continue;
        }
        // The cursor and the reception are recorded only once the study's
        // count is in the table: a failed read resumes from this event, which
        // is delivered again.
        const key = `${settled.patientLabel}/${settled.studyLabel}`;
        // The count is the catalog's, read now: the catalog read at the start
        // may already hold this reception's files, and a sum of the two would
        // count them twice.
        let count: bigint;
        try {
          const { study } = await client.catalog.getStudy({ tenant, patientLabel: settled.patientLabel, studyLabel: settled.studyLabel });
          count = study!.instanceCount;
        } catch (err) {
          if (!(err instanceof NopacsError)) throw err;
          if (err.code === Code.Unavailable || err.code === Code.DeadlineExceeded) return;
          if (err.code !== Code.NotFound) throw err;
          // Deleted or rejected since it settled: the table no longer holds
          // it, and the feed goes on.
          mirror.studies.delete(key);
          mirror.seen.add(settled.reception);
          mirror.cursor = followed.cursor;
          yield `gone ${key}`;
          continue;
        }
        mirror.studies.set(key, count);
        mirror.seen.add(settled.reception);
        mirror.cursor = followed.cursor;
        yield `settled ${key}: ${count} instances`;
      }
      return;
    } catch (err) {
      if (!(err instanceof EventsLostError)) throw err;
      // Events were lost, or the feed began again: only the catalog is true.
      mirror.rereads++;
      await readCatalog(client, tenant, mirror);
      yield `${err.reason}: read the catalog again, ${mirror.studies.size} studies`;
    }
  }
}

const USAGE = "usage: follow-studies <tenant> [<seconds>]";

/** Runs the example from the command line: the tenant's name, and optionally the seconds to follow. */
export async function main(
  argv: string[],
  env: NodeJS.ProcessEnv,
  out: (line: string) => void,
  err: (line: string) => void = console.error,
): Promise<number> {
  if (argv.length < 1 || argv.length > 2 || (argv.length === 2 && !/^\d+$/.test(argv[1]!))) {
    err(USAGE);
    return 2;
  }
  const seconds = argv.length === 2 ? Number(argv[1]) : undefined;
  let client;
  try {
    client = clientFromEnv(env);
  } catch (e) {
    if (!(e instanceof TypeError)) throw e;
    err(e.message);
    return 2;
  }
  const mirror = newMirror();
  for (;;) {
    for await (const line of followStudies(client, argv[0]!, mirror, { deadline: seconds, streams: seconds === undefined ? undefined : 1 })) {
      out(line);
    }
    if (seconds !== undefined) return 0;
    await new Promise((r) => setTimeout(r, PAUSE_MS));
  }
}

// Run when this file is the program, not when a test or an application imports it.
if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  process.exitCode = await main(process.argv.slice(2), process.env, console.log);
}

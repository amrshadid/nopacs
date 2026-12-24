// SPDX-License-Identifier: Apache-2.0

/**
 * Create a send job and follow its events until it ends.
 *
 * Sends a patient (or a study or a series of it) of a tenant to one of the
 * tenant's senders, then follows the tenant's event feed and prints a line for
 * each change of state and each report of progress of that job, until the job
 * is done, partial, failed or canceled. Exit status 0 when it is done, 1 when
 * it ended any other way, 2 for a wrong argument.
 *
 *     NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \
 *         node follow-job.js lab1 pacs pat-0017
 *
 * The server, the key and the authorities come from the variables the command
 * line reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS,
 * which is accepted only for an address on this machine), NOPACS_KEY the API
 * key and NOPACS_CA_FILE a PEM file of authorities to trust, for a server with a
 * private certificate. The key needs the operator role on the tenant. In your
 * own project import the client from "nopacs/node".
 */
import { realpathSync } from "node:fs";
import { pathToFileURL } from "node:url";

import { JobState, type Job } from "../src/gen/nopacs/v1/job_pb.js";
import { EventType } from "../src/gen/nopacs/v1/monitor_pb.js";
import { EventsLostError, clientFromEnv, type NopacsClients } from "../src/node.js";

/** The states a job never leaves. */
const ENDED = new Set<JobState>([JobState.DONE, JobState.PARTIAL, JobState.FAILED, JobState.CANCELED]);

/** Whether a job's state is one it never leaves. */
export const hasEnded = (job: Pick<Job, "state">): boolean => ENDED.has(job.state);

/** Where a job is, and what it sends: the label path of its target. */
export interface FollowOptions {
  tenant: string;
  sender: string;
  patient: string;
  study?: string;
  series?: string;
  /**
   * Seconds each stream may stay open, for a caller that must stop waiting on
   * one; the feed is then followed on from the same cursor.
   */
  deadline?: number;
  /** Aborting it stops the following; the job goes on. */
  signal?: AbortSignal;
}

/** Says in one line how far a job is. */
export function describe(job: Job): string {
  const c = job.counts;
  const answered = (c?.instancesSent ?? 0n) + (c?.instancesWarned ?? 0n) + (c?.instancesRefused ?? 0n);
  return (
    `${JobState[job.state]!.toLowerCase().padEnd(8)} ${answered} of ${c?.instances ?? 0n} instances answered, ` +
    `${c?.instancesSent ?? 0n} sent, ${c?.instancesRefused ?? 0n} refused, ${c?.instancesRemaining ?? 0n} remaining`
  );
}

/** The feed's position now: what a stream started from it reads after. */
async function position(client: NopacsClients, tenant: string): Promise<string> {
  const status = await client.monitor.getStatus({ scope: { kind: { case: "tenant", value: tenant } } });
  return status.tenants[0]?.eventCursor ?? "";
}

/**
 * Makes a send job and yields it as it was made, then at each event of the
 * feed that concerns it, the last time as it ended.
 *
 * The feed's position is taken before the job is made, so no event of the job
 * is missed; an event of another job is passed over. `client.followEvents`
 * opens the feed again from its last cursor when the connection drops (the
 * server applies no deadline to a stream), so nothing here counts streams.
 * `deadline` bounds each stream, in seconds, for a caller that must stop
 * waiting on one; the feed is then followed on from the same cursor. When the
 * feed's history is lost (`EventsLostError`) the job is read again, which is
 * the only source of its state then.
 */
export async function* followJob(client: NopacsClients, o: FollowOptions): AsyncGenerator<Job> {
  let cursor = await position(client, o.tenant);
  const { job: made } = await client.jobs.createJob({
    tenant: o.tenant,
    kind: { case: "send", value: { sender: o.sender, patientLabel: o.patient, studyLabel: o.study ?? "", seriesLabel: o.series ?? "" } },
  });
  let job = made!;
  yield job;

  while (!hasEnded(job)) {
    try {
      const feed = client.followEvents({
        tenant: o.tenant,
        types: [EventType.JOB_STEP, EventType.JOB_PROGRESS],
        cursor,
        streamTimeout: o.deadline,
        signal: o.signal,
      });
      for await (const followed of feed) {
        cursor = followed.cursor;
        const p = followed.event.payload;
        if (p.case === "jobStep" && p.value.job === made!.id) {
          job = { ...made!, state: p.value.state, counts: p.value.counts, reason: p.value.reason };
        } else if (p.case === "jobProgress" && p.value.job === made!.id) {
          job = { ...made!, state: job.state, counts: p.value.counts };
        } else {
          continue;
        }
        yield job;
        if (hasEnded(job)) return;
      }
    } catch (err) {
      if (!(err instanceof EventsLostError)) throw err;
      // Events were lost: the job itself says where it is. The position is
      // taken first, so an event after the read is not missed.
      cursor = await position(client, o.tenant);
      job = (await client.jobs.getJob({ tenant: o.tenant, id: made!.id })).job!;
      yield job;
    }
  }
}

const USAGE = "usage: follow-job <tenant> <sender> <patient>[/<study>[/<series>]]";

/** Runs the example from the command line: tenant, sender, patient[/study[/series]]. */
export async function main(
  argv: string[],
  env: NodeJS.ProcessEnv,
  out: (line: string) => void,
  err: (line: string) => void = console.error,
): Promise<number> {
  const [tenant, sender, target] = argv;
  const parts = (target ?? "").split("/");
  if (argv.length !== 3 || parts.length > 3 || parts.includes("")) {
    err(USAGE);
    return 2;
  }
  let client;
  try {
    client = clientFromEnv(env);
  } catch (e) {
    if (!(e instanceof TypeError)) throw e;
    err(e.message);
    return 2;
  }
  let last: Job | undefined;
  for await (const job of followJob(client, { tenant: tenant!, sender: sender!, patient: parts[0]!, study: parts[1], series: parts[2] })) {
    last = job;
    out(`${job.id} ${describe(job)}`);
  }
  return last?.state === JobState.DONE ? 0 : 1;
}

// Run when this file is the program, not when a test or an application imports it.
if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  process.exitCode = await main(process.argv.slice(2), process.env, console.log);
}

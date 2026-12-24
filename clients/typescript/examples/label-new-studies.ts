// SPDX-License-Identifier: Apache-2.0

/**
 * A small application built on nopacs: look at each new study and mark it.
 *
 * It follows a tenant's feed of settled studies and, for each study that did not
 * come from this application itself:
 *
 * 1. reads the study from the catalog (its UID and how many instances it holds);
 * 2. fetches the metadata of its first series over DICOMweb, with the key as a
 *    Bearer header;
 * 3. fetches one rendered frame of that series, the first, as a JPEG;
 * 4. records that it looked at the study by adding a topic to it, which a search
 *    finds and an event announces.
 *
 * An application that sends its own results back (a segmentation, a report)
 * stores them through a receiver of its own, and the study settles again through
 * that receiver. That event has the receiver's name (`StudySettled.receiver`),
 * so the application skips the studies that arrived through its own receiver and
 * does not follow its own work in a loop. Name that receiver with RECEIVER; a name
 * no receiver holds skips nothing. Topics are no study's files, so adding one does
 * not settle the study again.
 *
 *     NOPACS_SERVER=https://nopacs.example.org:8443 NOPACS_KEY=nopacs_... \
 *         node label-new-studies.js lab1 my-results
 *
 * It prints a line for each step. With SECONDS it stops after that long; without
 * it it follows until interrupted. It starts from now, as an application that
 * keeps no position does; a real one stores the cursor of each event it handled
 * (`followed.cursor`) with its result and starts from it, and reads the catalog
 * again when events are lost.
 *
 * The server, the key and the authorities come from the variables the command
 * line reads: NOPACS_SERVER is the server's URL (an http:// URL means no TLS,
 * which is accepted only for an address on this machine), NOPACS_KEY the API key
 * and NOPACS_CA_FILE a PEM file of authorities to trust, for a server with a
 * private certificate. The key needs the writer role on the tenant, which
 * reading and adding a topic need. In your own project import the client from
 * "nopacs/node".
 */
import { readFileSync, realpathSync } from "node:fs";
import { request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";
import { pathToFileURL } from "node:url";

import { EventType } from "../src/gen/nopacs/v1/monitor_pb.js";
import { EventsLostError, clientFromEnv, type NopacsClients } from "../src/node.js";

/** The topic the application adds to a study it looked at: 1 to 64 of a-z, 0-9, ".", "_" and "-". */
export const TOPIC = "looked-at";

const USAGE = "usage: label-new-studies <tenant> <receiver> [<seconds>]";

// Tags of the DICOM JSON model (PS3.18 F.2) the application reads.
const MODALITY = "00080060";
const SERIES_UID = "0020000E";
const SOP_INSTANCE_UID = "00080018";

type Dataset = Record<string, { Value?: unknown[] } | undefined>;

/** The first value of an attribute in the DICOM JSON model, or an empty string. */
const first = (dataset: Dataset, tag: string): string => String(dataset[tag]?.Value?.[0] ?? "");

/** The tenant's DICOMweb service, read with the application's key as a Bearer header. */
export class DicomWeb {
  private readonly base: URL;

  constructor(
    server: string,
    private readonly key: string,
    tenant: string,
    private readonly ca?: Buffer,
  ) {
    this.base = new URL(`/tenants/${encodeURIComponent(tenant)}/dicom-web`, server);
  }

  /** Answers the body of a GET, or throws for a refusal. */
  get(path: string, accept: string): Promise<Buffer> {
    const url = new URL(this.base.pathname + path, this.base);
    const make = url.protocol === "https:" ? httpsRequest : httpRequest;
    return new Promise((resolve, reject) => {
      const req = make(url, { method: "GET", headers: { authorization: `Bearer ${this.key}`, accept }, ca: this.ca, timeout: 60_000 }, (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (chunk: Buffer) => chunks.push(chunk));
        res.on("error", reject);
        res.on("end", () => {
          const status = res.statusCode ?? 0;
          if (status >= 200 && status < 300) resolve(Buffer.concat(chunks));
          else reject(new Error(`the server answered ${status} for ${path}`));
        });
      });
      req.on("timeout", () => req.destroy(new Error("the connection was silent too long")));
      req.on("error", reject);
      req.end();
    });
  }

  /** Answers the DICOM JSON array of a search or a metadata request. */
  async json(path: string): Promise<Dataset[]> {
    const body = await this.get(path, "application/dicom+json");
    return body.length === 0 ? [] : (JSON.parse(body.toString("utf8")) as Dataset[]);
  }
}

/** Follows the tenant's settled studies and yields a line for each step taken. */
export async function* labelNewStudies(
  client: NopacsClients,
  web: DicomWeb,
  tenant: string,
  receiver: string,
  seconds?: number,
): AsyncGenerator<string> {
  yield `following ${tenant}, skipping what arrives through ${receiver}`;
  // The feed is followed from now; the helper resumes it after a dropped
  // connection and throws EventsLostError when it cannot.
  const feed = client.followEvents({
    tenant,
    types: [EventType.STUDY_SETTLED],
    streamTimeout: seconds,
    maxStreams: seconds === undefined ? undefined : 1,
  });
  for await (const followed of feed) {
    const p = followed.event.payload;
    if (p.case !== "studySettled" || !p.value.studyLabel) continue;
    const settled = p.value;
    const name = `${settled.patientLabel}/${settled.studyLabel}`;
    if (settled.receiver === receiver) {
      yield `skipped ${name}: arrived through ${receiver}`;
      continue;
    }
    const { study } = await client.catalog.getStudy({ tenant, patientLabel: settled.patientLabel, studyLabel: settled.studyLabel });
    yield `study ${name}: ${study!.instanceCount} instances`;

    const uid = encodeURIComponent(study!.studyInstanceUid);
    const series = await web.json(`/studies/${uid}/series`);
    const firstSeries = first(series[0]!, SERIES_UID);
    const metadata = await web.json(`/studies/${uid}/series/${firstSeries}/metadata`);
    yield `series ${series.length}: first is ${first(series[0]!, MODALITY)} with ${metadata.length} instances`;

    const picture = await web.get(
      `/studies/${uid}/series/${firstSeries}/instances/${first(metadata[0]!, SOP_INSTANCE_UID)}/frames/1/rendered`,
      "image/jpeg",
    );
    yield `rendered image/jpeg, ${picture.length} bytes`;

    await client.topics.addTopics({
      tenant,
      target: { patientLabel: settled.patientLabel, studyLabel: settled.studyLabel },
      topics: [TOPIC],
    });
    yield `labeled ${name}: ${TOPIC}`;
  }
}

/** Runs the example from the command line: tenant, receiver, and optionally the seconds to follow. */
export async function main(
  argv: string[],
  env: NodeJS.ProcessEnv,
  out: (line: string) => void,
  err: (line: string) => void = console.error,
): Promise<number> {
  if (argv.length < 2 || argv.length > 3 || (argv.length === 3 && !/^\d+$/.test(argv[2]!))) {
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
  const web = new DicomWeb(env.NOPACS_SERVER!, env.NOPACS_KEY!, argv[0]!, env.NOPACS_CA_FILE ? readFileSync(env.NOPACS_CA_FILE) : undefined);
  try {
    for await (const line of labelNewStudies(client, web, argv[0]!, argv[1]!, argv.length === 3 ? Number(argv[2]) : undefined)) out(line);
  } catch (e) {
    if (!(e instanceof EventsLostError)) throw e;
    err(`events were lost (${e.reason}): read the catalog again, then follow on`);
    return 1;
  }
  return 0;
}

// Run when this file is the program, not when a test or an application imports it.
if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  process.exitCode = await main(process.argv.slice(2), process.env, console.log);
}

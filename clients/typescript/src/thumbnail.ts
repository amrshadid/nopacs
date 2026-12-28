// SPDX-License-Identifier: Apache-2.0

import { Code } from "@connectrpc/connect";
import { request as httpRequest, type IncomingMessage } from "node:http";
import { request as httpsRequest, type RequestOptions } from "node:https";

import { assertSecure, resolveConnection, type NopacsClients } from "./core.js";
import { NopacsError, REQUEST_ID_HEADER } from "./errors.js";
import { connectError } from "./export.js";

/** Options of {@link thumbnail}. */
export interface ThumbnailOptions {
  /** The tenant's name. */
  tenant: string;
  /** The stable id of a study (`stu_...`) or a series (`ser_...`), as the catalog and the events give it. */
  id: string;
  /** `"image/jpeg"` (the default) or `"image/png"`. */
  type?: "image/jpeg" | "image/png";
  /** The size the picture is fitted into, in pixels, as DICOMweb's `viewport`; the server's 128 when absent. It is never enlarged. */
  viewport?: { width: number; height: number };
  /** Node's own options for the connection, such as `{ ca }` for a private certificate authority; the client's when absent. */
  nodeOptions?: RequestOptions;
  /** Milliseconds the connection may be silent; the client's, or 60000, when absent. */
  timeoutMs?: number;
  /** Cancels the request. */
  signal?: AbortSignal;
}

/** What {@link thumbnail} answers. */
export interface Thumbnail {
  /** The picture's bytes. */
  bytes: Buffer;
  /** Its media type, as the server answered it. */
  type: string;
}

// A thumbnail is fitted to a viewport of at most 8192 pixels a side; an
// answer far past that is not a thumbnail, and must not fill the memory.
const MAX_BYTES = 64 * 1024 * 1024;

/**
 * Fetches the thumbnail of a study or a series by its stable id: the one
 * picture DICOMweb answers for it (PS3.18 10.4.1.1.6), the middle frame of
 * its middle instance, drawn by the server.
 *
 * The id is turned into the DICOM UIDs by the catalog (`GetStudy`,
 * `GetSeries`), so a platform that keeps only stable ids needs no UIDs of
 * its own; the request goes to the tenant's DICOMweb with the client's key,
 * address and TLS options. The key needs the reader role on the tenant. A
 * masked key is not given the UIDs, nor a picture, which may show text
 * burned into the pixels or a face: the call throws a {@link NopacsError}
 * with `Code.PermissionDenied`. A refusal of the server (an id it does not
 * hold, a series with no pixels) is thrown as its code.
 */
export async function thumbnail(clients: NopacsClients, options: ThumbnailOptions): Promise<Thumbnail> {
  const { tenant, id } = options;
  const path = await dicomwebPath(clients, tenant, id, options.signal);
  const conn = resolveConnection({ client: clients, nodeOptions: options.nodeOptions, timeoutMs: options.timeoutMs });
  assertSecure(conn.baseUrl, conn.allowInsecure);
  const url = new URL(conn.baseUrl);
  url.pathname = `${url.pathname.replace(/\/+$/, "")}/tenants/${encodeURIComponent(tenant)}/dicom-web/${path}/thumbnail`;
  if (options.viewport) {
    const { width, height } = options.viewport;
    if (!Number.isInteger(width) || !Number.isInteger(height) || width < 1 || height < 1) {
      throw new TypeError("viewport takes a width and a height of at least one whole pixel");
    }
    url.searchParams.set("viewport", `${width},${height}`);
  }
  const type = options.type ?? "image/jpeg";
  const res = await get(url, type, conn.key, conn.nodeOptions, conn.timeoutMs, options.signal);
  const body = await readBody(res);
  const status = res.statusCode ?? 0;
  if (status !== 200) throw connectError(status, String(res.headers[REQUEST_ID_HEADER] ?? ""), body);
  return { bytes: body, type: String(res.headers["content-type"] ?? type) };
}

/** The DICOMweb path of the study or series the id names, from the catalog. */
async function dicomwebPath(clients: NopacsClients, tenant: string, id: string, signal?: AbortSignal): Promise<string> {
  const withheld = () =>
    new NopacsError(
      Code.PermissionDenied,
      "this key is masked: the catalog withholds the DICOM UIDs and DICOMweb refuses it pictures, which may show burned-in text or a face",
    );
  if (id.startsWith("stu_")) {
    const { study } = await clients.catalog.getStudy({ tenant, id }, { signal });
    if (!study || study.valuesWithheld || !study.studyInstanceUid) throw withheld();
    return `studies/${study.studyInstanceUid}`;
  }
  if (id.startsWith("ser_")) {
    const { series } = await clients.catalog.getSeries({ tenant, id }, { signal });
    if (!series || series.valuesWithheld || !series.seriesInstanceUid) throw withheld();
    const { study } = await clients.catalog.getStudy(
      { tenant, patientLabel: series.patientLabel, studyLabel: series.studyLabel },
      { signal },
    );
    if (!study || study.valuesWithheld || !study.studyInstanceUid) throw withheld();
    return `studies/${study.studyInstanceUid}/series/${series.seriesInstanceUid}`;
  }
  throw new TypeError(`id ${JSON.stringify(id)} is not a study's (stu_...) or a series' (ser_...) stable id`);
}

function get(
  url: URL,
  accept: string,
  key: string,
  nodeOptions: RequestOptions | undefined,
  timeoutMs: number | undefined,
  signal: AbortSignal | undefined,
): Promise<IncomingMessage> {
  return new Promise((resolve, reject) => {
    const make = url.protocol === "https:" ? httpsRequest : httpRequest;
    const req = make(
      url,
      { ...nodeOptions, method: "GET", headers: { authorization: `Bearer ${key}`, accept }, signal },
      resolve,
    );
    const limit = timeoutMs ?? 60_000;
    if (limit > 0) req.setTimeout(limit, () => req.destroy(new Error("the connection was silent too long")));
    req.on("error", (err) => reject(NopacsError.wrap(err)));
    req.end();
  });
}

async function readBody(res: IncomingMessage): Promise<Buffer> {
  const parts: Buffer[] = [];
  let size = 0;
  for await (const chunk of res) {
    size += (chunk as Buffer).length;
    if (size > MAX_BYTES) {
      res.destroy();
      throw new NopacsError(Code.ResourceExhausted, `the thumbnail answer is past ${MAX_BYTES} bytes`);
    }
    parts.push(chunk as Buffer);
  }
  return Buffer.concat(parts);
}

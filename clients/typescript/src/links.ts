// SPDX-License-Identifier: Apache-2.0

import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { NopacsClients } from "./core.js";

/**
 * One instance's download link. Its `url` lets whoever holds it fetch the
 * instance with no key until `expires`, so hand it only to whom the fetch is
 * meant for, and keep it out of logs: printing or serializing a link leaves its
 * URL out (`link.url` is still readable).
 */
export interface DownloadLink {
  instanceId: string;
  /** The whole URL, joined to the server's address. */
  url: string;
  /** The instance's length in bytes. */
  length: bigint;
  /** The SHA-256 of its bytes, lowercase hexadecimal: check a fetch against it, a redirected one above all. */
  sha256: string;
  /** A fetch may be redirected to the instance's storage, which the server then no longer checks as it sends. */
  direct: boolean;
  /** When the link ends. */
  expires: Date;
}

/** What {@link makeLinks} takes. */
export interface MakeLinksOptions {
  /**
   * The server's address the links are joined to, such as
   * `https://nopacs.example.org:8443`; a path it holds is kept, such as
   * `https://proxy.example.org/nopacs` for a proxy that serves the API under it.
   */
  baseUrl: string;
  tenant: string;
  patientLabel: string;
  studyLabel: string;
  seriesLabel: string;
  /** One instance of the series; absent for every instance of it. */
  instanceId?: string;
  /**
   * Seconds the links live, from 1 to the tenant's `download.link-lifetime`
   * (15 minutes by default, and never more); absent for that.
   */
  lifetimeSeconds?: number;
}

/**
 * Makes a link print without its URL (`util.inspect`, `console.log`) and
 * serialize without it (`JSON.stringify`), as the Python client's `Link` does:
 * the URL is a credential until the link ends. `link.url` stays readable. The
 * two methods are not enumerable, so copying the fields keeps no hidden state.
 */
function redacted(link: DownloadLink): DownloadLink {
  const shown = () => ({ ...link, url: "<redacted>", length: String(link.length) });
  Object.defineProperty(link, "toJSON", { value: shown, enumerable: false });
  Object.defineProperty(link, Symbol.for("nodejs.util.inspect.custom"), {
    value: () => `DownloadLink ${JSON.stringify(shown())}`,
    enumerable: false,
  });
  return link;
}

/**
 * Makes download links: URLs any HTTP client (a browser, curl, a pipeline's
 * node) fetches without a key, for a short time. One link for the named
 * instance, or one for each instance of the series, every page asked for. Each
 * is the server's plain HTTP download of the instance with a signed token,
 * joined to `baseUrl`. A fetch is checked as the key of `clients`: revoking
 * it, or removing its grant, ends every link it made.
 */
export async function makeLinks(clients: NopacsClients, options: MakeLinksOptions): Promise<DownloadLink[]> {
  // The origin and any path the address has (a proxy that serves the API
  // under a path), without a trailing "/", since a link's path starts with one.
  const u = new URL(options.baseUrl);
  const base = u.origin + u.pathname.replace(/\/+$/, "");
  const out: DownloadLink[] = [];
  let pageToken = "";
  for (;;) {
    const res = await clients.data.makeLinks({
      tenant: options.tenant,
      patientLabel: options.patientLabel,
      studyLabel: options.studyLabel,
      seriesLabel: options.seriesLabel,
      instanceId: options.instanceId ?? "",
      lifetime: options.lifetimeSeconds === undefined ? undefined : { seconds: BigInt(Math.trunc(options.lifetimeSeconds)), nanos: 0 },
      pageSize: 1000,
      pageToken,
    });
    const expires = res.expireTime ? timestampDate(res.expireTime) : new Date(0);
    for (const l of res.links) {
      out.push(redacted({ instanceId: l.instanceId, url: base + l.url, length: l.length, sha256: l.sha256, direct: l.direct, expires }));
    }
    if (res.nextPageToken === "") {
      return out;
    }
    if (res.nextPageToken === pageToken) {
      throw new Error("the server repeated next_page_token while making links");
    }
    pageToken = res.nextPageToken;
  }
}

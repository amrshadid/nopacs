// SPDX-License-Identifier: Apache-2.0

import { createConnectTransport } from "@connectrpc/connect-web";
import type { Transport } from "@connectrpc/connect";

import { assertSecure, nopacsInterceptors, createClients, type NopacsClients } from "./core.js";
import type { Retry } from "./retry.js";

export { ERROR_DOMAIN, errorDetailsOf, NopacsError, REQUEST_ID_HEADER } from "./errors.js";
export type { ErrorDetails } from "./errors.js";
export { pages } from "./pages.js";
export { nopacsInterceptors, createClients, errorInterceptor, keyInterceptor } from "./core.js";
export type { Connection, NopacsClients } from "./core.js";
export { EventsLostError, followEvents } from "./events.js";
export type { FollowedEvent, FollowEventsOptions } from "./events.js";
export type { Retry } from "./retry.js";
export { Code } from "@connectrpc/connect";
export { Reason } from "./reasons.js";
export { makeLinks } from "./links.js";
export type { DownloadLink, MakeLinksOptions } from "./links.js";

/** Options of {@link createNopacsClient} for a browser or any runtime with fetch. */
export type NopacsClientOptions =
  | {
      /** The server's address, such as `https://nopacs.example.org:8443`. */
      baseUrl: string;
      /**
       * The API key, `nopacs_<id>_<secret>`. Leave it out for a client that
       * only asks `health()`: any other call then throws a `NopacsError`
       * before it is sent.
       */
      key?: string;
      /**
       * Milliseconds a unary call may take; 60000 when absent, 0 for no
       * limit. A server stream has no deadline unless its call passes one.
       */
      timeoutMs?: number;
      /**
       * Send the key over plain `http:` to a host that is not this machine.
       * Off by default: such an address is refused, because the key would
       * travel in clear.
       */
      allowInsecure?: boolean;
      /** Send an ordinary call again when the server could not answer it; see {@link Retry}. Off when absent. */
      retry?: Retry;
      transport?: undefined;
    }
  | {
      /**
       * A transport you built, whose interceptors include
       * `nopacsInterceptors(key)`. `baseUrl` and `key` are then not used.
       */
      transport: Transport;
      baseUrl?: string;
      key?: string;
      allowInsecure?: undefined;
      /** The deadline of a unary call made without its own; see above. */
      timeoutMs?: number;
      /** Send an ordinary call again when the server could not answer it; see {@link Retry}. Off when absent. */
      retry?: Retry;
    };

/**
 * Makes one typed client per service of a nopacs server, over the Connect
 * protocol with `fetch`, which works from a browser over plain HTTP/1.1.
 * Every failure is thrown as a {@link NopacsError}. For gRPC or gRPC-web from
 * Node, use `nopacs/node`.
 *
 * A browser may call a server on another origin only if the server (or a
 * proxy in front of it) answers the browser's cross-origin check.
 *
 * This entry has no `store`, `exportRows`, `download`, `downloadSeries` or
 * `fetchPackage`: they use `node:http`, `node:fs` and `node:crypto` (a
 * browser's `fetch` hides the trailers an export proves itself with, and has
 * no files), so they are on `nopacs/node` only. `followEvents`, `makeLinks`,
 * `pages` and every RPC are here.
 */
export function createNopacsClient(options: NopacsClientOptions): NopacsClients {
  const { timeoutMs, retry } = options;
  if (options.transport) return createClients(options.transport, { timeoutMs, retry });
  if (!options.baseUrl) throw new TypeError("baseUrl is required");
  assertSecure(options.baseUrl, options.allowInsecure);
  return createClients(
    createConnectTransport({ baseUrl: options.baseUrl, interceptors: nopacsInterceptors(options.key) }),
    { timeoutMs, retry },
  );
}

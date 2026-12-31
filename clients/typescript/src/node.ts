// SPDX-License-Identifier: Apache-2.0

import {
  createConnectTransport,
  createGrpcTransport,
  createGrpcWebTransport,
} from "@connectrpc/connect-node";
import type { Transport } from "@connectrpc/connect";
import type { ClientSessionOptions, SecureClientSessionOptions } from "node:http2";
import type { RequestOptions as HttpRequestOptions } from "node:http";
import type { RequestOptions as HttpsRequestOptions } from "node:https";

import { readFileSync } from "node:fs";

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
export { fetchPackage } from "./package.js";
export type { FetchPackageOptions } from "./package.js";
export { Code } from "@connectrpc/connect";
export { Reason } from "./reasons.js";
export { exportRows } from "./export.js";
export type { ExportOptions } from "./export.js";
export { download, downloadSeries, MANIFEST_NAME } from "./download.js";
export { failureWords, store, StorageFullError, warningWords, DROPPED_REASON, DEFAULT_MAX_BYTES, DEFAULT_MAX_PARTS, DEFAULT_MAX_WAITS } from "./store.js";
export type { DroppedInstance, RefusedInstance, StorageFullReason, StoredInstance, StoreFile, StoreOptions, StoreResult } from "./store.js";
export { DEFAULT_FOLLOW_TIMEOUT_MS, followStore, FollowTimeoutError } from "./follow_store.js";
export type { FollowedQuarantineReason, FollowedReception, FollowStoreOptions, SavedStoreResult } from "./follow_store.js";
export { QuarantineReason } from "./gen/nopacs/v1/quarantine_pb.js";
export { ReceptionStep } from "./gen/nopacs/v1/reception_pb.js";
export { makeLinks } from "./links.js";
export { thumbnail } from "./thumbnail.js";
export type { Thumbnail, ThumbnailOptions } from "./thumbnail.js";
export type { DownloadLink, MakeLinksOptions } from "./links.js";
export type { Download, DownloadedFile, DownloadOptions, DownloadSeriesOptions } from "./download.js";
export { DEFAULT_WEBHOOK_TOLERANCE_SECONDS, verifyWebhook, WebhookVerificationError } from "./webhook.js";
export type { VerifyWebhookOptions, WebhookHeaders } from "./webhook.js";

/** Options of {@link createNopacsClient} on Node. */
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
       * The wire protocol: `"connect"` (the default), `"grpc"` or
       * `"grpc-web"`. gRPC always uses HTTP/2 and ignores `httpVersion`.
       */
      protocol?: "connect" | "grpc" | "grpc-web";
      /**
       * The HTTP version for the Connect and gRPC-web protocols: 1.1 (the
       * default) or 2. Over plain `http://`, HTTP/2 is h2c with prior
       * knowledge, which the server accepts on a loopback address.
       */
      httpVersion?: "1.1" | "2";
      /**
       * Node's own options for the connection, such as `{ ca }` to trust a
       * private certificate authority, or `{ ca, cert, key }` to also present
       * a TLS client certificate (PEM, with its private key) to a server
       * that holds the API key to that certificate; `exportRows` takes the
       * same options. The type is that of `node:http`,
       * `node:https` or `node:http2`, as the HTTP version uses.
       */
      nodeOptions?: HttpRequestOptions | HttpsRequestOptions | ClientSessionOptions | SecureClientSessionOptions;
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
       * `nopacsInterceptors(key)`. The other options are then not used, except
       * `timeoutMs`.
       */
      transport: Transport;
      baseUrl?: string;
      key?: string;
      protocol?: undefined;
      httpVersion?: undefined;
      nodeOptions?: undefined;
      allowInsecure?: undefined;
      /** The deadline of a unary call made without its own; see above. */
      timeoutMs?: number;
      /** Send an ordinary call again when the server could not answer it; see {@link Retry}. Off when absent. */
      retry?: Retry;
    };

/**
 * Makes one typed client per service of a nopacs server on Node. The default
 * is the Connect protocol over HTTP/1.1; `protocol` picks gRPC or gRPC-web
 * instead. Every failure is thrown as a {@link NopacsError}.
 */
export function createNopacsClient(options: NopacsClientOptions): NopacsClients {
  const { timeoutMs, retry } = options;
  // What `store`, `exportRows` and `fetchPackage` read from the client, so a
  // program names the server and the key once.
  const connection = options.baseUrl
    ? {
        baseUrl: options.baseUrl,
        key: options.key,
        allowInsecure: options.allowInsecure,
        nodeOptions: options.nodeOptions,
        timeoutMs,
      }
    : undefined;
  if (options.transport) return createClients(options.transport, { timeoutMs, retry, connection });
  if (!options.baseUrl) throw new TypeError("baseUrl is required");
  assertSecure(options.baseUrl, options.allowInsecure);
  const protocol = options.protocol ?? "connect";
  const common = {
    baseUrl: options.baseUrl,
    interceptors: nopacsInterceptors(options.key),
  };
  // The union of Node's option types is narrowed by the HTTP version the
  // caller chose; a mismatch is the caller's, and Node reports it.
  if (protocol === "grpc") {
    return createClients(
      createGrpcTransport({
        ...common,
        nodeOptions: options.nodeOptions as SecureClientSessionOptions | undefined,
      }),
      { timeoutMs, retry, connection },
    );
  }
  const node =
    options.httpVersion === "2"
      ? ({ httpVersion: "2", nodeOptions: options.nodeOptions as SecureClientSessionOptions | undefined } as const)
      : ({ httpVersion: "1.1", nodeOptions: options.nodeOptions as HttpsRequestOptions | undefined } as const);
  return createClients(
    protocol === "grpc-web"
      ? createGrpcWebTransport({ ...common, ...node })
      : createConnectTransport({ ...common, ...node }),
    { timeoutMs, retry, connection },
  );
}

/**
 * Makes a client from the variables the command line reads, so every program
 * of a platform names the server the same way. `NOPACS_SERVER` is the server's
 * URL (`https://host:8443`, or `http://127.0.0.1:8080` for no TLS),
 * `NOPACS_KEY` the API key and `NOPACS_CA_FILE` the path of a PEM file of the
 * authorities to trust, for a server with a private certificate. `env` is
 * `process.env` when absent; `options` are the other options of
 * {@link createNopacsClient} (a timeout, a retry) and win over the variables.
 * Throws a `TypeError` naming the variable that is needed and not set, or
 * that is not an `http://` or `https://` URL.
 *
 * @param keyRequired - when `false`, a missing `NOPACS_KEY` makes a client that
 *   can only ask `health()`.
 */
export function clientFromEnv(
  env: NodeJS.ProcessEnv = process.env,
  options: Partial<Omit<Extract<NopacsClientOptions, { transport?: undefined }>, "baseUrl" | "transport">> & { keyRequired?: boolean } = {},
): NopacsClients {
  const { keyRequired = true, ...rest } = options;
  const baseUrl = env.NOPACS_SERVER;
  if (!baseUrl) throw new TypeError("NOPACS_SERVER is not set: it is the server's URL, such as https://nopacs.example.org:8443");
  let scheme = "";
  try {
    scheme = new URL(baseUrl).protocol;
  } catch {
    // Not a URL at all: refused below with the variable's name.
  }
  // The command line takes a URL and nothing else; a bare host:port would fail only at the first call.
  if (scheme !== "http:" && scheme !== "https:") {
    throw new TypeError("NOPACS_SERVER is not an http:// or https:// URL: it is the server's URL, such as https://nopacs.example.org:8443");
  }
  const key = env.NOPACS_KEY || undefined;
  if (key === undefined && keyRequired) throw new TypeError("NOPACS_KEY is not set: it is the API key, nopacs_<id>_<secret>");
  const caFile = env.NOPACS_CA_FILE;
  const nodeOptions = rest.nodeOptions ?? (caFile ? { ca: readFileSync(caFile) } : undefined);
  return createNopacsClient({ ...rest, baseUrl, key, nodeOptions });
}

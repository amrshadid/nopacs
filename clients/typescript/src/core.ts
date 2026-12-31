// SPDX-License-Identifier: Apache-2.0

import { createFileRegistry, fromJson, type DescMethod, type DescService } from "@bufbuild/protobuf";
import { FileDescriptorProtoSchema } from "@bufbuild/protobuf/wkt";
import { Code, createClient, type CallOptions, type Client, type Interceptor, type Transport } from "@connectrpc/connect";

import { AccessService } from "./gen/nopacs/v1/access_pb.js";
import { AuditService } from "./gen/nopacs/v1/audit_pb.js";
import { AuditSealService } from "./gen/nopacs/v1/audit_seal_pb.js";
import { BackupService } from "./gen/nopacs/v1/backup_pb.js";
import { CatalogService } from "./gen/nopacs/v1/catalog_pb.js";
import { CorrectionService } from "./gen/nopacs/v1/correction_pb.js";
import { DataService } from "./gen/nopacs/v1/data_pb.js";
import { DatasetService } from "./gen/nopacs/v1/dataset_pb.js";
import { DeidService } from "./gen/nopacs/v1/deid_pb.js";
import { JobService } from "./gen/nopacs/v1/job_pb.js";
import { MetadataService } from "./gen/nopacs/v1/metadata_pb.js";
import { MonitorService } from "./gen/nopacs/v1/monitor_pb.js";
import { NodeService } from "./gen/nopacs/v1/node_pb.js";
import { PreparedService } from "./gen/nopacs/v1/prepared_pb.js";
import { ProfileService } from "./gen/nopacs/v1/profile_pb.js";
import { QuarantineService } from "./gen/nopacs/v1/quarantine_pb.js";
import { RejectionService } from "./gen/nopacs/v1/rejection_pb.js";
import { DownloadService } from "./gen/nopacs/v1/download_pb.js";
import { ReceiverService } from "./gen/nopacs/v1/receiver_pb.js";
import { ReceptionService } from "./gen/nopacs/v1/reception_pb.js";
import { ReplicaService } from "./gen/nopacs/v1/replica_pb.js";
import { RetentionService } from "./gen/nopacs/v1/retention_pb.js";
import { RouteService } from "./gen/nopacs/v1/route_pb.js";
import { SearchService } from "./gen/nopacs/v1/search_pb.js";
import { SenderService } from "./gen/nopacs/v1/sender_pb.js";
import { SettingsService } from "./gen/nopacs/v1/settings_pb.js";
import { StorageService } from "./gen/nopacs/v1/storage_pb.js";
import { StudyLinkService } from "./gen/nopacs/v1/study_link_pb.js";
import { TenantService } from "./gen/nopacs/v1/tenant_pb.js";
import { TopicService } from "./gen/nopacs/v1/topic_pb.js";
import { TransferService } from "./gen/nopacs/v1/transfer_pb.js";
import { WebhookService } from "./gen/nopacs/v1/webhook_pb.js";
import { WorklistService } from "./gen/nopacs/v1/worklist_pb.js";
import { NopacsError } from "./errors.js";
import { followEvents, type FollowedEvent, type FollowEventsOptions } from "./events.js";
import { checkRetry, mayRepeat, sleep, waitFor, type Retry } from "./retry.js";

/**
 * The standard gRPC health service (grpc/health/v1/health.proto): `Check`
 * takes `{ service }` and answers `{ status }`. The server answers it without
 * a key. It is described here from the standard's own two messages and one
 * method, not generated: the contract the client is generated from is the
 * server's, and grpc.health.v1 is not part of it.
 */
const HEALTH_FILE = fromJson(FileDescriptorProtoSchema, {
  name: "grpc/health/v1/health.proto",
  package: "grpc.health.v1",
  syntax: "proto3",
  messageType: [
    { name: "HealthCheckRequest", field: [{ name: "service", number: 1, label: "LABEL_OPTIONAL", type: "TYPE_STRING", jsonName: "service" }] },
    {
      name: "HealthCheckResponse",
      field: [
        {
          name: "status",
          number: 1,
          label: "LABEL_OPTIONAL",
          type: "TYPE_ENUM",
          typeName: ".grpc.health.v1.HealthCheckResponse.ServingStatus",
          jsonName: "status",
        },
      ],
      enumType: [
        {
          name: "ServingStatus",
          value: [
            { name: "UNKNOWN", number: 0 },
            { name: "SERVING", number: 1 },
            { name: "NOT_SERVING", number: 2 },
            { name: "SERVICE_UNKNOWN", number: 3 },
          ],
        },
      ],
    },
  ],
  service: [
    { name: "Health", method: [{ name: "Check", inputType: ".grpc.health.v1.HealthCheckRequest", outputType: ".grpc.health.v1.HealthCheckResponse" }] },
  ],
});

/** The health service's descriptor, for {@link createClients}. */
const HealthService = createFileRegistry(HEALTH_FILE, () => undefined).getService("grpc.health.v1.Health")!;

/** HealthCheckResponse.ServingStatus.SERVING. */
const SERVING = 1;

/** One typed client for each service of the API contract. */
export interface NopacsClients {
  /**
   * Asks the server's health service whether it is serving: `true` for
   * SERVING, `false` for NOT_SERVING (it is stopping) or any
   * other answer. The service needs no key and this call sends none, so it
   * answers before it matters whether the key works. An empty `service`
   * names the whole server. No answer (a refused connection, a certificate
   * that is not trusted, the deadline) throws a {@link NopacsError}; a
   * service the server does not know throws one with `Code.NotFound`.
   */
  readonly health: (service?: string, options?: CallOptions) => Promise<boolean>;
  /**
   * Yields a tenant's events as they are committed, resuming by itself: a
   * stream that ends as `Code.Unavailable` or `Code.DeadlineExceeded` is
   * opened again from the last cursor, an event's or a keep-alive's, after a
   * capped, growing wait. Each yielded value carries the cursor to resume from
   * once its event is handled. It throws an {@link EventsLostError} when the
   * server answers `CURSOR_EXPIRED` or `EVENT_HISTORY_CHANGED`: read the
   * catalog again and start a new feed from a fresh status. See
   * {@link followEvents}.
   */
  readonly followEvents: (options: FollowEventsOptions) => AsyncGenerator<FollowedEvent>;
  /** Keys, grants and who the caller is. */
  readonly access: Client<typeof AccessService>;
  /** The audit log. */
  readonly audit: Client<typeof AuditService>;
  /** The audit log's signed checkpoints: verify, export, the public key. */
  readonly auditSeal: Client<typeof AuditSealService>;
  /** Encrypted backups of the installation and exports of a tenant. */
  readonly backups: Client<typeof BackupService>;
  /** Patients, studies and series of a tenant. */
  readonly catalog: Client<typeof CatalogService>;
  /** Deletes, relabels and replaces of archived data, and scrub findings. */
  readonly corrections: Client<typeof CorrectionService>;
  /** Pixel and other bulk data of a tenant. */
  readonly data: Client<typeof DataService>;
  /** Dataset snapshots: frozen lists of instances, what became of them and their digest. */
  readonly datasets: Client<typeof DatasetService>;
  /** The forward lookup of a value's codes, and the lookup tables of a tenant. */
  readonly deid: Client<typeof DeidService>;
  /** Jobs of a tenant, such as sending a study to a sender or importing a directory, and their failures. */
  readonly jobs: Client<typeof JobService>;
  /** DICOM metadata of a tenant. */
  readonly metadata: Client<typeof MetadataService>;
  /** Health and counters of the installation. */
  readonly monitor: Client<typeof MonitorService>;
  /** The archives a tenant queries and pulls studies in from, and their queries and retrieves. */
  readonly nodes: Client<typeof NodeService>;
  /** De-identification profiles of a tenant and the bases they build on. */
  readonly profiles: Client<typeof ProfileService>;
  /** Files set aside with a reason. */
  readonly quarantine: Client<typeof QuarantineService>;
  /** Rejection notes (IHE IOCM) a tenant's receivers applied, and their undo. */
  readonly rejections: Client<typeof RejectionService>;
  /** Download packages: a set of instances served by one link as one archive. */
  readonly downloads: Client<typeof DownloadService>;
  /** The receivers of a tenant. */
  readonly receivers: Client<typeof ReceiverService>;
  /** Receptions in progress or finished. */
  readonly receptions: Client<typeof ReceptionService>;
  /** Replica storages: their state, repair, recall and the switch. */
  readonly replicas: Client<typeof ReplicaService>;
  /** Retention rules, due studies, disposal and holds. */
  readonly retention: Client<typeof RetentionService>;
  /** Routing rule sets of each receiver: what the rules decide for a file, a dry run and the hits. */
  readonly routes: Client<typeof RouteService>;
  /** Patients, studies and series of a tenant found by a condition on their values. */
  readonly search: Client<typeof SearchService>;
  /** The senders of a tenant: the destinations its data may be sent to. */
  readonly senders: Client<typeof SenderService>;
  /** Settings of the installation and of its tenants. */
  readonly settings: Client<typeof SettingsService>;
  /** The storages of a tenant. */
  readonly storages: Client<typeof StorageService>;
  /** Study links: one study opened read-only in an outside DICOMweb viewer, until the link ends. */
  readonly studyLinks: Client<typeof StudyLinkService>;
  /** Tenants. */
  readonly tenants: Client<typeof TenantService>;
  /** Topics: short names people attach to patients, studies and series. */
  readonly topics: Client<typeof TopicService>;
  /** Copies or moves a patient or a study into another tenant of the installation. */
  readonly transfers: Client<typeof TransferService>;
  /** Webhooks: where a tenant's events are delivered, and their control. */
  readonly webhooks: Client<typeof WebhookService>;
  /** Patients and studies prepared before their files arrive. */
  readonly prepared: Client<typeof PreparedService>;
  /** The scheduled procedure steps a tenant's DIMSE receivers answer as a Modality Worklist. */
  readonly worklist: Client<typeof WorklistService>;
}

/**
 * A key is the visible ASCII characters, with no space: anything else cannot
 * be an HTTP header value, and the transport's error for it would repeat the
 * key.
 */
const KEY_PATTERN = /^[\x21-\x7e]+$/;

/**
 * Makes an interceptor that sends the key with every call as
 * `Authorization: Bearer <key>`, the credential the server reads. It throws a
 * `TypeError`, whose message never repeats the key, when the key is empty or
 * has a character a header cannot carry.
 *
 * With no key at all (`undefined`) the interceptor is for a client that only
 * asks the health service: any other call throws a {@link NopacsError} with
 * `Code.Unauthenticated` before anything is sent.
 */
export function keyInterceptor(key: string | undefined): Interceptor {
  if (key === undefined) {
    return (next) => (req) => {
      if (req.service.typeName !== HealthService.typeName) {
        throw new NopacsError(Code.Unauthenticated, "this client was made without a key: only health() can be called");
      }
      return next(req);
    };
  }
  if (!key) throw new TypeError("a key is required");
  if (!KEY_PATTERN.test(key)) {
    throw new TypeError("the key has a character that is not visible ASCII (no spaces or line breaks)");
  }
  const value = `Bearer ${key}`;
  return (next) => (req) => {
    // The health service is public: a key sent to it would go to a server not
    // yet known to be the right one, and gains nothing.
    if (req.service.typeName !== HealthService.typeName) req.header.set("authorization", value);
    return next(req);
  };
}

/**
 * An interceptor that turns every failure into a {@link NopacsError}, for a
 * unary call and for a server stream at the message that fails.
 */
export const errorInterceptor: Interceptor = (next) => async (req) => {
  let res;
  try {
    res = await next(req);
  } catch (err) {
    throw NopacsError.wrap(err);
  }
  if (!res.stream) return res;
  const messages = res.message;
  return {
    ...res,
    message: (async function* () {
      try {
        yield* messages;
      } catch (err) {
        throw NopacsError.wrap(err);
      }
    })(),
  };
};

/**
 * The interceptors a transport needs for {@link createClients}: the key and
 * the error conversion. Pass them to a transport you build yourself.
 */
export function nopacsInterceptors(key: string | undefined): Interceptor[] {
  return [errorInterceptor, keyInterceptor(key)];
}

/**
 * Whether a host names this machine: `localhost`, 127.0.0.0/8 or `::1`.
 * `hostname` is a URL's, so an IPv6 address has its brackets.
 */
function isLoopback(hostname: string): boolean {
  const host = hostname.replace(/^\[|\]$/g, "").toLowerCase();
  return host === "localhost" || host === "::1" || /^127(\.\d{1,3}){3}$/.test(host);
}

/**
 * Throws a `TypeError` when the server's address is plain `http:` on a host
 * that is not this machine, because the key would then travel in clear.
 * `allowInsecure` is the caller's explicit choice to send it anyway.
 */
export function assertSecure(baseUrl: string, allowInsecure: boolean | undefined): void {
  let url: URL;
  try {
    url = new URL(baseUrl);
  } catch {
    throw new TypeError("baseUrl is not a URL: give the server's address as https://host:8443 (or http:// on this machine)");
  }
  // Another scheme (a bare host:port reads as one) would fail at the first call.
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    throw new TypeError(`baseUrl must start with https:// or http://, not ${JSON.stringify(url.protocol)}`);
  }
  if (allowInsecure) return;
  if (url.protocol === "http:" && !isLoopback(url.hostname)) {
    throw new TypeError(
      `${url.origin} is plain HTTP and not this machine, so the key would travel in clear; use https, or pass allowInsecure: true`,
    );
  }
}

/** The deadline, in milliseconds, of a unary call made without its own: 60 s; 0 means none. */
export const DEFAULT_TIMEOUT_MS = 60_000;

/**
 * What a client remembers of how it reached the server, for the calls that are
 * not RPCs (`store`, `exportRows`, `fetchPackage` use plain HTTP): the address,
 * the key and the connection options. A client made from a transport with no
 * `baseUrl` remembers none.
 */
export interface Connection {
  baseUrl: string;
  key?: string;
  allowInsecure?: boolean;
  nodeOptions?: unknown;
  timeoutMs?: number;
}

const connections = new WeakMap<object, Connection>();

/** The connection a client was made with, or `undefined` when it was made from a transport with no address. */
export function connectionOf(client: NopacsClients): Connection | undefined {
  return connections.get(client);
}

/**
 * The address, key and connection options of a call that is plain HTTP: those
 * the call names, or else those the `client` it was given remembers. Throws a
 * `TypeError` when neither names an address and a key.
 */
export function resolveConnection<N>(o: {
  client?: NopacsClients;
  baseUrl?: string;
  key?: string;
  nodeOptions?: N;
  allowInsecure?: boolean;
  timeoutMs?: number;
}): { baseUrl: string; key: string; nodeOptions: N | undefined; allowInsecure: boolean | undefined; timeoutMs: number | undefined } {
  const known = o.client ? connectionOf(o.client) : undefined;
  if (o.client && !known && (o.baseUrl === undefined || o.key === undefined)) {
    throw new TypeError("this client was made from a transport with no baseUrl and key: pass baseUrl and key as well");
  }
  const baseUrl = o.baseUrl ?? known?.baseUrl;
  const key = o.key ?? known?.key;
  if (!baseUrl) throw new TypeError("baseUrl is required, or a client made with one");
  if (!key) throw new TypeError("a key is required");
  return {
    baseUrl,
    key,
    nodeOptions: o.nodeOptions ?? (known?.nodeOptions as N | undefined),
    allowInsecure: o.allowInsecure ?? known?.allowInsecure,
    timeoutMs: o.timeoutMs ?? known?.timeoutMs,
  };
}

/** What {@link createClients} takes besides the transport. */
export interface ClientsOptions {
  /** Send a unary call again when the server could not answer it; see {@link Retry}. Absent repeats nothing. */
  retry?: Retry;
  /** What the client remembers for `store`, `exportRows` and `fetchPackage`; see {@link Connection}. */
  connection?: Connection;
  /**
   * Milliseconds a unary call may take when the call does not say; 60000
   * when absent, 0 for no limit. A server stream has no deadline unless the
   * call passes `timeoutMs`, because a stream such as `monitor.watch` is
   * meant to stay open.
   */
  timeoutMs?: number;
}

/**
 * One service's client in which every method throws only {@link NopacsError}:
 * the deadline and cancellation errors Connect raises outside the
 * interceptors become one too, and a unary call gets the default deadline.
 */
function guarded<S extends DescService>(
  service: S,
  transport: Transport,
  timeoutMs: number | undefined,
  retry: Retry | undefined,
): Client<S> {
  const inner = createClient(service, transport) as unknown as Record<string, (...args: unknown[]) => unknown>;
  const out: Record<string, unknown> = {};
  for (const method of service.methods as readonly DescMethod[]) {
    const call = inner[method.localName]!;
    const streams = method.methodKind === "server_streaming" || method.methodKind === "bidi_streaming";
    if (streams) {
      out[method.localName] = (input: unknown, options?: CallOptions) =>
        (async function* () {
          try {
            yield* call(input, options) as AsyncIterable<unknown>;
          } catch (err) {
            throw NopacsError.wrap(err);
          }
        })();
    } else {
      out[method.localName] = async (input: unknown, options?: CallOptions) => {
        const withDeadline =
          method.methodKind === "unary" && timeoutMs && options?.timeoutMs === undefined
            ? { ...options, timeoutMs }
            : options;
        const repeatable = retry !== undefined && mayRepeat(method, input);
        let made = 0;
        let waited = 0;
        for (;;) {
          made++;
          try {
            return await call(input, withDeadline);
          } catch (err) {
            const error = NopacsError.wrap(err);
            const seconds = repeatable && !options?.signal?.aborted ? waitFor(retry, error, made, waited) : undefined;
            if (seconds === undefined) throw error;
            await sleep(seconds, options?.signal);
            waited += seconds;
          }
        }
      };
    }
  }
  return out as Client<S>;
}

/**
 * Makes one client for each service, all over the given transport. Every
 * method throws only {@link NopacsError}, and a unary call has the default
 * deadline of `options.timeoutMs`.
 */
export function createClients(transport: Transport, options: ClientsOptions = {}): NopacsClients {
  const timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  if (options.retry) checkRetry(options.retry);
  const make = <S extends DescService>(service: S) => guarded(service, transport, timeoutMs, options.retry);
  const healthClient = make(HealthService) as unknown as {
    check(request: { service: string }, options?: CallOptions): Promise<{ status: number }>;
  };
  const monitor = make(MonitorService);
  const clients: NopacsClients = {
    health: async (service = "", callOptions) => {
      return (await healthClient.check({ service }, callOptions)).status === SERVING;
    },
    followEvents: (followOptions) => followEvents(monitor, followOptions),
    access: make(AccessService),
    audit: make(AuditService),
    auditSeal: make(AuditSealService),
    backups: make(BackupService),
    catalog: make(CatalogService),
    corrections: make(CorrectionService),
    data: make(DataService),
    datasets: make(DatasetService),
    deid: make(DeidService),
    jobs: make(JobService),
    metadata: make(MetadataService),
    monitor,
    nodes: make(NodeService),
    prepared: make(PreparedService),
    profiles: make(ProfileService),
    quarantine: make(QuarantineService),
    rejections: make(RejectionService),
    downloads: make(DownloadService),
    receivers: make(ReceiverService),
    receptions: make(ReceptionService),
    replicas: make(ReplicaService),
    retention: make(RetentionService),
    routes: make(RouteService),
    search: make(SearchService),
    senders: make(SenderService),
    settings: make(SettingsService),
    storages: make(StorageService),
    studyLinks: make(StudyLinkService),
    tenants: make(TenantService),
    topics: make(TopicService),
    transfers: make(TransferService),
    webhooks: make(WebhookService),
    worklist: make(WorklistService),
  };
  if (options.connection) connections.set(clients, options.connection);
  return clients;
}

# The API: an overview

<!-- description: How to call the NoPACs API from curl, gRPC, Connect or a client: keys, errors, request ids, idempotency, paging, limits and the list of services. -->

[Documentation index](../README.md) · [Receiving through the API](reception-walkthrough.md) · [DICOMweb](dicomweb.md) · [The clients](clients.md) · [Error kinds and codes](../reference/errors.md) · [Reasons and retry delays](errors.md)

This page is for developers who build a program or a platform on NoPACs.
Everything `nopacs` does, it does through this API, and so can any program. The
contract is the protobuf files in `api/proto/nopacs/v1`: every method has a comment
that names the role it needs, what it writes to the audit log, and the error kinds it
can answer. This page is what holds for every method.

## Ways to call it

One port serves three protocols from the same methods, so use the simplest your
caller has. NoPACs ships two clients, for Python and TypeScript
([the clients](clients.md)); other languages call the same methods with their
own gRPC or HTTP library.

| Protocol | For | Notes |
|---|---|---|
| **gRPC** | the Python client, and any program with a gRPC library | `clients/python` uses it |
| **Connect** | browsers and `fetch`; the default of `clients/typescript` | works over HTTP/1.1 |
| **gRPC-web** | browsers that speak it | accepted by the server directly |
| **Plain JSON over HTTP** | `curl`, shell scripts | `POST /nopacs.v1.<Service>/<Method>` with `Content-Type: application/json` |

A call by `curl` on a server's local socket, with no key:

```sh
curl --unix-socket /var/lib/nopacs/run/nopacs.sock \
  -X POST http://local/nopacs.v1.AccessService/WhoAmI \
  -H 'content-type: application/json' -d '{}'
# {"principal":{"localOperator":{"userId":"502"}},"serverVersion":"v1.2.0","serverCommit":"0123456789ab"}
```

The answer also names the server's build, `serverVersion` and `serverCommit`, as
`nopacs-server version` prints them, so a client can warn when its own version is
not one the server is meant to serve.

Over the network the same call is made to `https://host:port` with the key as a
bearer token:

```sh
curl https://archive.example.org:8443/nopacs.v1.AccessService/WhoAmI \
  -H "Authorization: Bearer $NOPACS_KEY" -H 'content-type: application/json' -d '{}'
```

On a computer other people also use, a header given on curl's command line
can be read by them while it runs (`ps`, `/proc`). There, keep the header in a
file only you can read and give curl the file:
`(umask 077; printf 'Authorization: Bearer %s\n' "$NOPACS_KEY" > ~/.nopacs/auth-header)`,
then `-H @$HOME/.nopacs/auth-header` in place of the `-H "Authorization: ..."`
of the examples on these pages.

![A curl call of AccessService/WhoAmI with a reader's key, and the JSON answer](../images/screens/api-curl.svg)

That call as it ran against a server on the loopback (plain HTTP is for a trial; the key, its id and the times are masked). The answer says who the key is and what it holds: here one grant, `ROLE_READER` on the tenant `lab`. `grpcurl` reaches the same method over gRPC, told the contract's files because the server offers no reflection:

![A grpcurl call of AccessService/WhoAmI with the same key, and the answer](../images/screens/api-grpcurl.svg)

JSON names are the fields' lower camel case (`pageSize`), and enum values are their
full names (`TENANT_STATE_READY`). A 64-bit number is a string, as protobuf JSON says.

## Who is calling

A request on the network carries a key (`nopacs_<id>_<secret>`) in the
`Authorization: Bearer` header. A request on the local socket carries none: its caller
is the operating system user that runs the server. What each may do is in
[the security model](../concepts/security.md).

The checks run in a fixed order and the first to fail answers: the caller is
authenticated (`UNAUTHENTICATED`), holds the role the method needs
(`PERMISSION_DENIED`), and the request is valid (`INVALID_ARGUMENT`). So a caller
that may not call a method learns nothing about what a valid request looks like. A
request that is not even a well-formed call at the transport level is answered by the
protocol before any of this, and reveals nothing.

## Errors

Every failure has a **kind**, and a kind has one **code** and one **exit status** of
the command line. The codes and the HTTP status each travels with are in
[error kinds and codes](../reference/errors.md). A JSON error is:

```json
{"code":"not_found","message":"no tenant has this name",
 "details":[{"type":"google.rpc.ErrorInfo","value":"CglOT1RfRk9VTkQSBm5vcGFjcw"}]}
```

Every error carries a *reason* as a `google.rpc.ErrorInfo` detail with the domain
`nopacs` and a fixed word: the case's own where a kind names one (a relabeled label, a
moved tenant, a held delete, a cursor that expired), else the code's general reason
(`NOT_FOUND` above); a client that does not read details still has the code and the
message. A refusal that passes by itself (a storage being switched, an object
being recalled) may add a `google.rpc.RetryInfo` delay. The reasons, the delays and how to
read them in code are on [one page](errors.md). The message of an `INTERNAL` answer says nothing of the cause; the
cause is in the server's log under the request id.

## Request ids

The server makes an id for every request and returns it in the response header
`Nopacs-Request-Id`, on success and on error alike. A client cannot choose it. The same
id is in the server's log line and in the request's audit entry, so quote it when you
report a problem. The command line prints it with an error.

`request_id` means this id and nothing else: the field of an audit entry and the filter
of `ListAuditEntries` that names it.

## Idempotency keys

Every call that makes something takes `idempotency_key`, a key of the client's own
choosing: every `Create` (a storage, receiver, sender, node, webhook, rule set version,
retention rule, tenant, key, job, transfer, worklist step, pixel templates), and
`PlaceHold` and `Retrieve`. It is 1 to 64 of `A-Z a-z 0-9 . _ : -`, and the same
request with the same key from the same caller (key or local user) to the same method
within 24 hours answers what the first request made instead of making it again. Two
requests with one key at once are both answered what the first made: a retry sent
while the first call still runs is never told it failed. The key with another request
(any field but the key differs) is refused `FAILED_PRECONDITION` with the reason
`IDEMPOTENCY_KEY_REUSED`, and makes nothing: answering the first request's result
would tell the client a request was made that was not. To tell the two apart the
server keeps, with the key, a keyed digest (an HMAC under the installation key) of
the request, never the request itself. A request with `validate_only` neither claims
a key nor is answered by one. The key is kept with the request's audit entry, so it is
never a value a patient could be known by, such as an accession number. A repeat
answers what exists now: the webhook or key the first request made comes back without
its secret, which was answered once, and a key with the grants it holds.

```sh
curl -s -H "Authorization: Bearer $NOPACS_KEY" -H 'Content-Type: application/json' \
  -d '{"tenant": "lab1", "storage": {"name": "main", "directory": {"root": "fast"}},
       "idempotencyKey": "add-main-2026-12-02"}' \
  https://archive.example.org/nopacs.v1.StorageService/CreateStorage
```

## Concurrent changes

Every resource that has an `Update` (a storage, receiver, sender, node, webhook,
retention rule, pixel template, worklist step) carries an `etag`
([AIP-154](https://google.aip.dev/154)): it changes with every change of the resource
and stays the same while nothing changes it. An `Update` that sends the `etag` a read
answered is made only while the resource still has it, and is otherwise refused
`ABORTED` with the reason `STALE_ETAG`: read the resource again and make the change on
what it holds now. Two platforms that each read a receiver, change one part of it and
write it back then never undo each other unseen. An `Update` without an `etag`
changes whatever is stored. On the command line the flag is `--if-match ETAG`, and a
`show` prints the etag.

## Naming a patient, study or series

A request names a row by its labels (`patient_label`, `study_label`,
`series_label`) or by its [stable id](../concepts/archive.md#stable-ids) (`id`, or
`patient_id` and `study_id` on a list), one or the other: both together are
`INVALID_ARGUMENT`, and so is an id of another level than the field takes. Every
answer that names a row gives the ids beside the labels (`id`, `study_id`,
`patient_id`). A label may change on a relabel, a move or a merge; an id does not,
so a platform keeps the id. The id of a patient a merge absorbed answers
`NOT_FOUND` with the reason `MERGED` and the surviving patient's id
([errors](errors.md)).

```sh
curl -s -H "Authorization: Bearer $NOPACS_KEY" -H 'Content-Type: application/json' \
  -d '{"tenant": "lab1", "id": "ser_4fh2k7x9q3m5w8ze"}' \
  https://archive.example.org/nopacs.v1.CatalogService/GetSeries
```

## Values withheld from a masked key

A masked key is never answered a SOP Instance UID a sender gave. Where a record names
an instance archived as received, or one the catalog no longer vouches for, its
`instance_id` (and a storage `key` made from it) is left empty for a masked key, and the
message says so with `withheld: true`: a job's failures (`JobFailure`), a scrub's
findings (`ScrubFinding`), a sample of a storage (`SampledObject`) and a correction's
target (`CorrectionTarget`, also in a delete batch's targets). A correction whose
target's values are withheld lists only the patient's labels among the values it holds
arrivals by, and says so with `holds_withheld: true`. A client can then tell a value
withheld from one the record never had. `withheld` is always false for a key that is not
masked. `ResolveInstances` is the exception: it answers such an instance as unknown, with
no mark, since a mark there would tell whether the archive holds a sender's UID.

## Paging

A list method takes `page_size` and `page_token` and answers `next_page_token`. It
never takes an offset. A page has 100 items unless `page_size` asks for another
number, and at most 1000; more is invalid. A page token is opaque (at most 1 KiB),
valid only with the request it came from, and an empty `nextPageToken` ends the
list. `nopacs` follows it for you with `--all`.

## Limits and time

A message over 4 MB is refused (`RESOURCE_EXHAUSTED`). Every call has a deadline;
when the client sends none, the server applies 30 seconds, except to the streams that
may legitimately run long (`MonitorService.Watch`, `DataService.ReadFiles`, the audit
export and the backup and tenant export streams). Times are UTC. Ids are opaque
strings.

## Changing a configuration: masks

A `Set` method that changes a configuration of several fields (`UpdateStorage`,
`UpdateReceiver`, `UpdateSender`) takes an `update_mask` naming the fields it changes. It is
required, and not empty. A named field takes the value given, its zero value
included, so a list can be emptied; a field not named keeps its value. A secret is
the exception: it is kept unless named and never set to empty.

## Secrets

A secret crosses the API in six fields only: a tenant database's address (in), an S3
secret key (in), a STOW-RS sender's credential (in), and a key's secret, a rotated
key's secret and a tenant export's transfer key (out, once). None is ever in an
answer a second time. The same rules keep them out of logs, events and audit entries.

## Repeating a call

Every `Get` and `List` method, `WhoAmI`, `Watch` and `ReadFiles` have no side effect
and may be repeated. Most changes that can safely be repeated are marked idempotent
in the contract and say what a repeat does. A change that makes a new thing (a
tenant, a key, a storage, a receiver, a sender, a job) is not repeated plainly.

## What is served

Every method with its path, streaming and role: [the API reference](../reference/api.md).

Every method of the contract is served but those `api/not-served.txt` in the repository
lists (at this writing, none). Calling one of those, as an authenticated caller, answers
`UNIMPLEMENTED`, and the tests keep the list true.

The 27 services, one per `*.proto` file:

| Service | What it holds |
|---|---|
| access | keys and grants |
| audit | the audit log, read and exported |
| audit seal | the signed seals that make the audit log tamper-evident |
| backup | a backup of the installation while it runs, and a tenant's export |
| catalog | patients, studies and series |
| correction | delete, relabel and replace, with a record |
| data | the files of a series |
| deid | de-identification of data, checked after |
| job | long work: checks, sends, imports and the like |
| metadata | each instance's DICOM header |
| monitor | status and the live event feed |
| node | other archives to query and to retrieve studies from (C-FIND, C-MOVE, C-GET, QIDO-RS, WADO-RS) |
| profile | de-identification profiles |
| quarantine | what could not be archived, with its reason |
| receiver | a tenant's receivers |
| reception | receiving data through the API |
| replica | copies of a storage, failover and repair |
| retention | retention periods and holds |
| route | each receiver's routing rules: which storage, profile and sender a study goes to |
| search | finding patients, studies and series by the values their files hold |
| sender | where archived studies are sent |
| settings | the installation's and a tenant's settings |
| storage | a tenant's storages |
| tenant | tenants |
| transfer | copying or moving a patient or study into another tenant |
| webhook | pushing events to a URL, for a tenant or for the installation |
| worklist | the scheduled steps a receiver answers to modalities |

## Walkthroughs and clients

- [Integration models](integration.md): what a platform's key may do, from reading one tenant to making a tenant per customer.
- [Receiving data through the API](reception-walkthrough.md): three uses, call by call.
- [DICOMweb](dicomweb.md): QIDO-RS, WADO-RS and STOW-RS, under `/tenants/<name>/dicom-web`.
- [The clients](clients.md): Python and TypeScript, generated from the contract.
- [Reading the archive](../use/reading.md): which call reads what.

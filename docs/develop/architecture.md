# Architecture

<!-- description: How the parts of nopacs meet: two binaries, ports and drivers, the path of a request, where state lives and the rules that keep the layout. -->

[Documentation index](../README.md) · [A reception, end to end](../use/receiving.md) · [Reading the archive](../use/reading.md) · [The databases](database.md) · [Testing](testing.md)

This page is for developers who change nopacs. It shows how the parts meet. Each package's own documentation is its `doc.go` (open
it, or run `go doc ./internal/<package>`); this page holds what no single package
can say: the parts and how they connect, the path of a request, where state
lives, and the rules that hold the layout together.

## The shape

nopacs is two binaries from one module, built and released together with one
version:

- **`nopacs-server`**, built from [cmd/nopacs-server](../../cmd/nopacs-server/doc.go): the server
  (`nopacs-server serve`: the API over TLS and a local socket, DICOM receivers,
  and the reception pipeline of every tenant) and the commands that must touch
  the data directory with no server running (`init`, `backup`, `tenant import`);
- **`nopacs`**, built from [cmd/nopacs](../../cmd/nopacs/doc.go): a command line
  (`nopacs tenant create ...`) and an interactive program (`nopacs` with no
  arguments), both clients of that API and nothing else. It links no database or
  storage driver; lint and a test of `cmd/nopacs` keep them out.

Underneath, the code is ports and adapters. A *port* states what a kind of thing
holds or does, as Go interfaces with their rules, and has a *contract suite* every
implementation passes. An *adapter* (a driver) implements a port for one
technology. Everything else depends on ports, never on a driver.

## An installation

An installation is one server process with its data directory. Callers reach it
through the API; senders reach its receivers; everything it keeps is in one of
four places.

```mermaid
flowchart LR
    sender["Scanner or sender<br/>(DICOM C-STORE)"]
    client["nopacs, the program,<br/>clients, curl, DICOMweb"]

    subgraph process["nopacs-server serve: one process per installation"]
        direction TB
        server["server<br/>local socket and TLS listener"]
        access["access check and audit"]
        api["api<br/>services, DICOMweb"]
        receivers["receivers<br/>DICOM listeners"]
        pipeline["reception pipeline<br/>one per tenant"]
        registry["registry<br/>one open store per tenant"]
        server --> access --> api
        api --> registry
        receivers --> pipeline --> registry
    end

    master[("master database<br/>tenants, keys, audit")]
    tenantdb[("tenant databases<br/>catalog, work, events")]
    incoming[("incoming area<br/>in the data directory")]
    storage[("storages<br/>directory or S3")]

    sender --> receivers
    client --> server
    access --> master
    registry --> tenantdb
    receivers --> incoming
    pipeline --> incoming
    pipeline --> storage
    api --> storage
```

## How the packages depend on each other

A line reads "uses". Each name is a package under `internal/`, except the two
`cmd/` programs. The ports (`master`, `tenant`, `blob`) are what the rest
depends on; a driver is reached only by the one package that opens it.
`servecmd` builds the receivers and hands them to `receive/supervise`, which
runs them through its own `Listener` interface and so imports neither.

```mermaid
flowchart TD
    main["cmd/nopacs"] --> cli["cli, tui<br/>clients of the API"]
    mainserver["cmd/nopacs-server"] --> servecmd["servecmd<br/>wires the server"]
    servecmd --> server["server<br/>the request path"]
    servecmd --> supervise["receive/supervise"]
    server --> access["access<br/>keys, grants, audit"]
    server -. serves .-> api["api<br/>handlers of the contract"]
    api --> access
    api --> registry["registry<br/>one store per tenant"]
    api --> readers["dicomweb, checkedread,<br/>events"]
    servecmd --> receivers["receive/dimse,<br/>receive/stow"]
    receivers --> receive["receive<br/>the pipeline"]
    supervise --> receive
    registry --> ports["ports<br/>master, tenant, blob"]
    receive --> ports
    api --> ports
```

The ports are implemented by the drivers, and rest on the rules that do no I/O:

```mermaid
flowchart LR
    driver["driver/sqlite,<br/>driver/postgres"] -. implements .-> master["master"]
    driver -. implements .-> tenant["tenant"]
    blobdrv["blob/dir, blob/s3"] -. implements .-> blob["blob"]
    master --> core["core/*, fault, secret<br/>rules with no I/O"]
    tenant --> core
    blob --> core
```

Each part is documented where it lives:

- **Rules with no I/O**, which import nothing of nopacs' outside the core:
  [label](../../internal/core/label/doc.go), [naming](../../internal/core/naming/doc.go),
  [layout](../../internal/core/layout/doc.go), [manifest](../../internal/core/manifest/doc.go),
  [reception](../../internal/core/reception/doc.go), [settings](../../internal/core/settings/doc.go),
  [uid](../../internal/core/uid/doc.go), [ascii](../../internal/core/ascii/doc.go),
  [pathname](../../internal/core/pathname/doc.go); and [fault](../../internal/fault/doc.go),
  the error kinds every layer answers with.
- **Ports and their contract suites**: [master](../../internal/master/doc.go) (the
  installation's database, suite [mastertest](../../internal/master/mastertest/doc.go)),
  [tenant](../../internal/tenant/doc.go) (one tenant's database, suite
  [tenanttest](../../internal/tenant/tenanttest/doc.go)), [blob](../../internal/blob/doc.go)
  (a storage, suite [blobtest](../../internal/blob/blobtest/doc.go)).
- **Drivers**: [driver](../../internal/driver/doc.go) opens a database by its address;
  [sqlite](../../internal/driver/sqlite/doc.go), [postgres](../../internal/driver/postgres/doc.go)
  and what they share, [sqlkit](../../internal/driver/sqlkit/doc.go); storages
  [dir](../../internal/blob/dir/doc.go) and [s3](../../internal/blob/s3/doc.go).
- **The server**: [server](../../internal/server/doc.go) (listeners, limits, the
  request path), [installation](../../internal/installation/doc.go) (an installation's
  data directory: its id, its lock, its private directories, the check of its key file;
  apart from the server so backup and key rotation do not link it),
  [access](../../internal/access/doc.go) (keys, grants, the check, the
  audit), [api](../../internal/api/doc.go) with [codes](../../internal/api/codes/doc.go),
  [dicomweb](../../internal/dicomweb/doc.go) (the protocol without the archive),
  [checkedread](../../internal/checkedread/doc.go) (bytes checked as they are read),
  [registry](../../internal/registry/doc.go), [events](../../internal/events/doc.go),
  [place](../../internal/place/doc.go) (where data may be),
  [sealedplace](../../internal/sealedplace/sealedplace.go) (what each sealed value is sealed under, for a rotation and a tenant's export),
  [settingvalue](../../internal/settingvalue/doc.go), [randid](../../internal/randid/doc.go) (the random ids),
  [secret](../../internal/secret/doc.go),
  [obs](../../internal/obs/doc.go) and [redact](../../internal/obs/redact/doc.go).
- **Reception**: [receive](../../internal/receive/doc.go) (the pipeline),
  [dimse](../../internal/receive/dimse/doc.go), [stow](../../internal/receive/stow/doc.go),
  [supervise](../../internal/receive/supervise/doc.go),
  [incoming](../../internal/receive/incoming/doc.go),
  [header](../../internal/receive/header/doc.go), [sidecar](../../internal/receive/sidecar/doc.go),
  [frames](../../internal/receive/frames/doc.go).
- **Clients**: [cli](../../internal/cli/doc.go), [client](../../internal/cli/client/doc.go),
  [output](../../internal/cli/output/doc.go), [servecmd](../../internal/servecmd/doc.go),
  the [interactive program](../../internal/tui/doc.go), and the generated clients in
  `clients/python` and `clients/typescript`.
- **Tests only**: [testkit](../../internal/testkit/doc.go),
  [fakeserver](../../internal/testkit/fakeserver/doc.go),
  [servertest](../../internal/testkit/servertest/doc.go). Nothing the binary runs imports
  them: lint enforces it for `testkit`; for the other two, `go list -deps
  ./cmd/nopacs-server` shows it.

- **More rules with no I/O**, in `internal/core`:
  [auditchain](../../internal/core/auditchain/doc.go) (the hash chain and signed checkpoints that make an audit log tamper-evident),
  [importpath](../../internal/core/importpath/doc.go) (the rules of the paths an import reads),
  [publicaddr](../../internal/core/publicaddr/publicaddr.go) (whether an address is one a server may connect to),
  [record](../../internal/core/record/doc.go) (the small records a storage keeps so the catalog can be found again from it alone) and
  [repattern](../../internal/core/repattern/doc.go) (regular expressions a person wrote, run within bounds).
- **De-identification**:
  [profile](../../internal/deid/profile/doc.go) (the profile language and its expansion),
  [engine](../../internal/deid/engine/doc.go) (de-identifies a data set by a profile),
  [check](../../internal/deid/check/doc.go) (finds any removed value still in a file),
  [textmatch](../../internal/deid/textmatch/textmatch.go) (one-pass search for many patterns),
  [trial](../../internal/trial/trial.go) (what a trial run shares between the server and the command line),
  [forward](../../internal/forward/copy.go) (the de-identified copies a forward rule sends),
  [deidjob](../../internal/deidjob/doc.go) (jobs that judge archived data against a profile) and
  [deidcoverage](../../internal/deidcoverage/doc.go) (the report of elements no rule named).
- **Catalog work and search**:
  [query](../../internal/query/doc.go) (the condition language routing and search share),
  [search](../../internal/search/attributes.go) (the search tables),
  [searchfill](../../internal/searchfill/doc.go) (fills them for an attribute added later),
  [rebuild](../../internal/rebuild/doc.go) (makes the catalog again from the storages),
  [correct](../../internal/correct/doc.go) (delete, relabel and replace),
  [holds](../../internal/holds/doc.go) (the records of holds on a storage),
  [jobmeet](../../internal/jobmeet/jobmeet.go) (lets a job read the archive as it is now) and
  [transfer](../../internal/transfer/doc.go) (copies or moves a patient or study into another tenant).
- **Storage upkeep**:
  [scrub](../../internal/scrub/doc.go) (rereads every stored object and compares it),
  [replicate](../../internal/replicate/doc.go) (copies each series to the replicas),
  [repair](../../internal/repair/doc.go) (puts back what a scrub found missing or damaged),
  [storageswitch](../../internal/storageswitch/doc.go) (makes a replica the primary),
  [recall](../../internal/recall/doc.go) (brings cold objects back from an archive tier),
  [pace](../../internal/pace/pace.go) (keeps background reads and writes to a rate) and
  [blob/suitecheck](../../internal/blob/suitecheck/doc.go) (tests the storage contract suite itself).
- **Backup and audit**:
  [backup](../../internal/backup/doc.go) (backup and restore of an installation),
  [keyrotate](../../internal/keyrotate/doc.go) (a new version of the key file, every secret sealed again under it),
  [snapshot](../../internal/snapshot/snapshot.go) (the port a backup reads databases through) and
  [auditseal](../../internal/auditseal/doc.go) (seals, verifies and exports the audit logs).
- **DICOM on the network, other than receiving**:
  [send](../../internal/send/doc.go) (send jobs, by C-STORE or STOW-RS),
  [remote](../../internal/remote/doc.go) (queries and retrieves against another archive),
  [retrieve](../../internal/retrieve/doc.go) (the retrieve job),
  [qr](../../internal/qr/doc.go) (answers C-FIND, C-MOVE and C-GET from the catalog),
  [commitment](../../internal/commitment/doc.go) (Storage Commitment) and
  [worklist](../../internal/worklist/doc.go) (Modality Worklist and MPPS).
- **Before the files arrive**:
  [prepared](../../internal/prepared/doc.go) (patients and studies prepared for files to come: how one is found by its UID, and its end).
- **Small shared rules**:
  [localsock](../../internal/localsock/localsock.go) (the rule about the path of the server's local socket),
  [notices](../../internal/notices/notices.go) (the third-party notices of the two binaries),
  [querydigest](../../internal/querydigest/querydigest.go) (says whether two DICOM queries are the same one),
  [retryafter](../../internal/retryafter/retryafter.go) (reads an HTTP `Retry-After` header),
  [tenantkey](../../internal/tenantkey/tenantkey.go) (derives the keys a tenant's own data is sealed with) and
  [upload](../../internal/upload/doc.go) (a person's upload of files to a tenant, shared by the command and the interactive program).
- **Outward connections and integrations**:
  [dialer](../../internal/dialer/dialer.go) (connects out only to allowed addresses),
  [webhook](../../internal/webhook/doc.go) (delivers events to platforms),
  [fhir](../../internal/fhir/imagingstudy.go) (writes a study as a FHIR ImagingStudy) and
  [mcp](../../internal/mcp/doc.go) (the Model Context Protocol server).
- **Importing**: [dirimport](../../internal/dirimport/doc.go) (import jobs from a directory) and
  [mapping](../../internal/dirimport/mapping/mapping.go) (an import's map file).
- **Command line helpers**:
  [auditexport](../../internal/cli/auditexport/auditexport.go) (the audit export file),
  [contexts](../../internal/cli/contexts/doc.go) (named client contexts),
  [download](../../internal/cli/download/doc.go) (checked, resumable downloads),
  [newfile](../../internal/cli/newfile/newfile.go) (writes a file that never replaces one),
  [pixeltemplate](../../internal/cli/pixeltemplate/pixeltemplate.go) (reads pixel template files) and
  [ruleset](../../internal/cli/ruleset/ruleset.go) (reads a rule set file).
- **Time, builds and tests of the whole**:
  [clock](../../internal/clock/doc.go) (the server's "now", movable in a test build),
  [interrupt](../../internal/interrupt/doc.go) (ends the server at a named step in a test build),
  [version](../../internal/version/doc.go) (which build is running),
  [leaktest](../../internal/leaktest/doc.go) (the seeded-identifier test of what a masked key can learn) and
  the test-only programs under `internal/testkit/cmd` (`ptyserve`, `refdocs`, `searchddl`, `standin`).

[internal/blob/readat](../../internal/blob/readat/doc.go) reads a stored object at offsets
(`io.ReaderAt`) through the port's ranged reads, so go-dicom can read a header or
walk the items of encapsulated pixel data without fetching the whole object.

## The API's place

One port serves the API's three protocols from the same methods, and the
DICOMweb routes beside them. Webhooks and FHIR notifications go the other way:
the server sends them out. `nopacs mcp` is a program on an assistant's host that
speaks to the API as one more client.

```mermaid
flowchart LR
    curl["curl and scripts"] -->|"JSON over HTTP"| port
    cli["nopacs commands and<br/>the interactive program"] -->|"Connect"| port
    py["Python client"] -->|"gRPC"| port
    ts["TypeScript client, browsers"] -->|"Connect, gRPC-web"| port
    viewers["Viewers and DICOMweb clients"] -->|"HTTPS, /tenants/NAME/dicom-web"| port
    assistant["AI assistant host"] -->|"stdio"| mcp["nopacs mcp"] -->|"the API, with a key"| port
    subgraph server["nopacs-server serve"]
        port["API port<br/>TLS or local socket,<br/>access check"] --> services["the services<br/>and DICOMweb"]
    end
    services -.->|"signed webhooks, FHIR ImagingStudy"| platforms["Platforms and FHIR servers"]
```

## The path of a request

Every request to the API takes the same steps, whichever protocol it speaks. The
steps are in [server](../../internal/server/doc.go) and the check in
[access](../../internal/access/doc.go); this is how they fit together.

```mermaid
sequenceDiagram
    participant C as Caller
    participant F as Front step
    participant R as Router
    participant P as Access check
    participant H as Handler
    participant A as Audit log

    C->>F: request (only the headers are read)
    alt no valid credential
        F-->>C: refusal, chosen only by the protocol the request names
        F->>A: entry: refused
    else authenticated, or a public health path
        F->>R: request with its credential
        alt no handler serves the path
            R-->>C: UNIMPLEMENTED (NOT_FOUND for plain HTTP)
            R->>A: entry: failed, not served
        else a handler serves it
            R->>P: the method's requirement
            alt role missing on the tenant or installation
                P-->>C: PERMISSION_DENIED
                P->>A: entry: refused
            else allowed
                P->>H: Decision in the context
                H->>H: validate the request, then act
                H->>A: one entry (a change is written in its own transaction)
                H-->>C: response
            end
        end
    end
```

A caller with no valid key learns nothing from the answer: not which methods
exist, not whether a tenant does. The order of checks is the contract's: the key
(`UNAUTHENTICATED`), the role (`PERMISSION_DENIED`), then the request itself
(`INVALID_ARGUMENT`). A handler that changes something has the key checked
again first, so a key that lapsed after the check makes no change.

## Where state lives

The tables of both kinds of database are drawn in [the databases](database.md).

- **The master database** (SQLite file or Postgres): tenants, keys (hashed),
  grants, installation settings, the installation's audit log.
- **Each tenant's database** (its own SQLite file or Postgres schema):
  storages, receivers, receptions, received files, the catalog, quarantine, the
  work queue, events, the tenant's audit log.
- **The data directory**: the key file, the SQLite files, the local socket, the
  incoming area, a lock that keeps a second server away.
- **Storages**: the archived objects, a manifest and a sidecar per series.

A restart loses nothing held only in memory: a reception in progress, a unit of
work and an event not yet delivered are all rows.

## The rules, and what enforces each

| Rule | Enforced by |
|---|---|
| One static binary, pure Go | `CGO_ENABLED=0` in every build; `make check-static`; lint forbids `unsafe` and `plugin` in the core |
| The core does no I/O and imports nothing of nopacs' | lint rule `core` (`.golangci.yml`) |
| A port knows no database or file system and never imports a driver | lint rules `master`, `tenant`, `blob` |
| A database is reached only through its port; no code outside a driver knows which | lint rules `master`, `tenant`, `registry`, `receive`, `api-driver`; only `driver/postgres` imports pgx (`postgres-library`) |
| A storage is reached only through `blob.Store` | lint rules `blob`, `receive` |
| Every driver passes its port's contract suite | each driver's tests run the suite; `make test-postgres` and `make test-s3` run it against Postgres and both S3 servers |
| Only `receive/dimse`, `send` and `remote` speak DICOM on the network (go-dicom's `network` package); two files are excepted: a test of the API and one file of the de-identification engine that decodes a sequence | lint rule `dicom-network` |
| Test helpers never reach the binary | lint rule `testkit` |
| One error kind per kind the contract names, mapped in one place | `internal/api/codes` and its tests |
| A secret never appears in a log, an error or an answer | `internal/secret` (unprintable type), `obs/redact`, the proof's searches of logs, audit and databases (`make prove`) |
| Every access and change is audited | `internal/access`; the proof reconciles every request with the audit log |
| A file is acknowledged only once it and its name are synced in the incoming area, survives a crash after that, and is archived once | the incoming area's file and directory sync before acknowledgement (`TestLandSyncsBeforeItAnswers`, `TestLandAnswersNothingWhenAStepFails`); a refusal when it cannot be kept (`TestAcceptRefusesAFileTheIncomingAreaCannotKeep`, and over the network with pynetdicom, dcmtk and STOW-RS); the pipeline's crash matrix test; `make prove-reception`'s kills at each step |
| State lives in the database, not memory | recovery at start (the pipeline's `Recover`, the work queue's repair and reclaim); restart tests |
| Reception does not get slower unseen | `make bench-gate`, run before a push that changes the reception path |
| Nothing in the repository refers to notes outside it | `make check-comments` |

The gates are in [Gates and outside checks](gates.md).

## Next

- [A reception, end to end](../use/receiving.md): what happens from a sender's first
  file to a verified series.
- [Reading the archive](../use/reading.md): the catalog, metadata, data and DICOMweb,
  and what a read checks.
- Extending: [a database driver](guides/database-driver.md),
  [a storage driver](guides/storage-driver.md), [an API method](guides/api-method.md),
  [a migration](guides/migration.md), [an event type](guides/event-type.md).

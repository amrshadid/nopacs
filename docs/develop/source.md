# A tour of the source

<!-- description: A tour of the nopacs source: where each part lives, how a request moves through the code, and what to run before you send a change. -->

[Documentation index](../README.md) · [Contributing](../../CONTRIBUTING.md) · [Architecture](architecture.md) · [Testing](testing.md) · [Gates and outside checks](gates.md)

This page is for developers who are new to the nopacs source. It shows where things are in the repository, how a request moves through the code, and
what to run before you send a change. Read it once, then use
[the architecture](architecture.md) (the parts and the rules each is held to) and
each package's own `doc.go`, which says what the package holds and why: open the
file, or run `go doc ./internal/receive`.

## The folders

| Folder | What it holds |
|---|---|
| [cmd/nopacs](../../cmd/nopacs/doc.go) | The command line and the interactive program. A client of the API: it links no database or storage driver. |
| [cmd/nopacs-server](../../cmd/nopacs-server/doc.go) | The server, and the few commands that touch the data directory while it is stopped (`init`, `backup`, `tenant import`). |
| `internal/` | Everything the two programs are made of. Nothing here is importable from outside the module. The groups are below. |
| `api/` | The API contract: `api/proto/nopacs/v1` (Protocol Buffers), the list of methods not served, and the contract's own tests. |
| `gen/` | Go code generated from the contract. Never edited by hand; `make proto` writes it. |
| `clients/` | Generated clients: `clients/python` and `clients/typescript`, with their own tests. |
| `scripts/` | Checks and proofs written in Python and shell, run by `make` targets: `scripts/check` (one outside check each), `scripts/prove` (the end-to-end proofs), `scripts/lib` (the shared code), `scripts/tools`. |
| `docs/` | These pages, as plain Markdown. `docs/reference` is generated from the code by `make docs`. |
| `website/` | The documentation site, built from `docs/` (`make site`). |
| `Makefile`, `Dockerfile` | Every gate and proof as a target; the container image. |

## What is under internal/

The packages come in layers. A package may use the ones below it and never the
ones above it.

```mermaid
flowchart TD
    subgraph programs["The two programs"]
        cmdcli["cmd/nopacs"] --> cli["cli, tui"]
        cmdsrv["cmd/nopacs-server"] --> servecmd["servecmd"]
    end
    subgraph serving["Serving"]
        server["server<br/>listeners, limits, the request path"]
        access["access<br/>keys, grants, the check, the audit"]
        api["api<br/>handlers of the contract"]
        dicomweb["dicomweb, fhir, mcp, webhook"]
    end
    subgraph work["Work on the archive"]
        receive["receive<br/>the reception pipeline"]
        jobs["send, transfer, retrieve, scrub, replicate,<br/>correct, rebuild, backup, deidjob"]
    end
    subgraph ports["Ports"]
        master["master<br/>the installation's database"]
        tenant["tenant<br/>one tenant's database"]
        blob["blob<br/>a storage"]
    end
    subgraph drivers["Drivers"]
        db["driver/sqlite, driver/postgres<br/>(driver/sqlkit shared)"]
        store["blob/dir, blob/s3"]
    end
    core["core/*, fault<br/>rules with no input or output"]

    servecmd --> server
    server --> access
    server -. serves .-> api
    api --> dicomweb
    api --> ports
    servecmd --> receive
    receive --> ports
    jobs --> ports
    ports --> core
    db -. implements .-> master
    db -. implements .-> tenant
    store -. implements .-> blob
```

| Group | Packages | What they hold |
|---|---|---|
| Rules with no I/O | [core](../../internal/core/label/doc.go) (label, naming, layout, manifest, reception, settings, uid, pathname and others), [fault](../../internal/fault/doc.go), [query](../../internal/query/doc.go) | Pure functions and types: how a label is made, how a file is laid out, which error kind a failure is, the condition language routing and search share. They import nothing of nopacs outside the core. |
| Ports | [master](../../internal/master/doc.go), [tenant](../../internal/tenant/doc.go), [blob](../../internal/blob/doc.go), [snapshot](../../internal/snapshot/snapshot.go) | What the installation's database, one tenant's database, a storage and a backup's read of a database must do, as small interfaces with their rules. The contract suite of each is in its `mastertest`, `tenanttest` or `blobtest` folder. |
| Drivers | [driver](../../internal/driver/doc.go), [sqlite](../../internal/driver/sqlite/doc.go), [postgres](../../internal/driver/postgres/doc.go), [sqlkit](../../internal/driver/sqlkit/doc.go), [dir](../../internal/blob/dir/doc.go), [s3](../../internal/blob/s3/doc.go) | One implementation of a port each. `driver` opens a database from the scheme of its address; only it knows the list. `sqlkit` holds what both database drivers share. |
| The server | [server](../../internal/server/doc.go), [access](../../internal/access/doc.go), [api](../../internal/api/doc.go), [registry](../../internal/registry/doc.go), [events](../../internal/events/doc.go), [obs](../../internal/obs/doc.go), [servecmd](../../internal/servecmd/doc.go) | The process that listens, checks every request, and hands it to a handler; the registry that holds one open store per tenant; the live event feed; logging and metrics. |
| Protocols | [dicomweb](../../internal/dicomweb/doc.go), [qr](../../internal/qr/doc.go), [commitment](../../internal/commitment/doc.go), [worklist](../../internal/worklist/doc.go), [fhir](../../internal/fhir/imagingstudy.go), [mcp](../../internal/mcp/doc.go), [webhook](../../internal/webhook/doc.go) | What the server speaks besides its own API: DICOMweb, Query/Retrieve, Storage Commitment, Modality Worklist and MPPS, FHIR ImagingStudy, the Model Context Protocol, signed webhooks. |
| Reception | [receive](../../internal/receive/doc.go) and its `dimse`, `stow`, `incoming` and `supervise` parts, [deid](../../internal/deid/engine/doc.go) (profiles, the engine, the check after), [place](../../internal/place/doc.go), [prepared](../../internal/prepared/doc.go) (the patients and studies made before their files) | A file from a sender to a verified series, de-identified and checked on the way, held in quarantine with its reason when it cannot be archived. |
| Jobs and workers | [send](../../internal/send/doc.go), [transfer](../../internal/transfer/doc.go), [retrieve](../../internal/retrieve/doc.go), [dirimport](../../internal/dirimport/doc.go), [scrub](../../internal/scrub/doc.go), [replicate](../../internal/replicate/doc.go), [repair](../../internal/repair/doc.go), [rebuild](../../internal/rebuild/doc.go), [correct](../../internal/correct/doc.go), [holds](../../internal/holds/doc.go), [deidjob](../../internal/deidjob/doc.go), [backup](../../internal/backup/doc.go) | Work that runs behind the API, each as a job whose state is in the database, so a restart loses nothing. |
| Reading | [checkedread](../../internal/checkedread/doc.go), [search](../../internal/search/attributes.go), [searchfill](../../internal/searchfill/doc.go), [remote](../../internal/remote/doc.go) | Bytes checked against their checksum as they are read; the search tables; asking another archive. |
| Secrets and trust | [secret](../../internal/secret/doc.go), [tenantkey](../../internal/tenantkey/tenantkey.go), [auditseal](../../internal/auditseal/doc.go), [keyrotate](../../internal/keyrotate/doc.go), [dialer](../../internal/dialer/dialer.go) | The key file and everything sealed with it, the sealed audit log, and the one place outgoing connections are allowed. |
| Clients | [cli](../../internal/cli/doc.go), [tui](../../internal/tui/doc.go), [trial](../../internal/trial/trial.go) | The commands and the interactive program, both clients of the API through the same generated client. |
| Test support | [testkit](../../internal/testkit/doc.go) (with `servertest`, `fakeserver` and the programs under `cmd`), [leaktest](../../internal/leaktest/doc.go), [interrupt](../../internal/interrupt/doc.go) | Helpers more than one package's tests use. Nothing the binaries run imports `testkit`; lint enforces it. |

## How a request flows

A call from the command line, a generated client or `curl` takes one path:

1. The **server** ([internal/server](../../internal/server/doc.go)) takes it on the local socket or the TLS listener, bounds its size and cost, and puts it through one checked path.
2. **access** ([internal/access](../../internal/access/doc.go)) reads the key, finds its grants, decides whether the role the method needs is held on that tenant. It also owns the audit log: every request ends in one entry, written by the step that answered it (the server's front step or router, the check, or the handler).
3. The **handler** in [internal/api](../../internal/api/doc.go) validates the request, then does the work for the method. It holds no SQL and no file paths.
4. It reaches the tenant through the **registry**, which holds one open store per tenant, and through the **port** ([tenant](../../internal/tenant/doc.go), [master](../../internal/master/doc.go), [blob](../../internal/blob/doc.go)).
5. Behind the port, a **driver** (SQLite or Postgres for a database; a directory or S3 for a storage) does the I/O.
6. A failure is an error with a kind ([fault](../../internal/fault/doc.go)); only [api/codes](../../internal/api/codes/doc.go) turns a kind into an API code, and the command line turns the same kind into an exit status.

A file arriving from a scanner takes the other path: a DIMSE or STOW-RS listener
under `receive/supervise` hands it to the reception pipeline of its tenant
([A reception, end to end](../use/receiving.md)), which writes through the same ports.

## Build

You need Go 1.26 or later and nothing else.

```sh
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
bin/nopacs-server version
```

`make build VERSION=v0.1.0` builds both programs for every target into `bin/`.

## Test

Tests run at a normal size on your machine; nothing in an ordinary run needs more
than Go. A test that needs a service (Postgres, S3, dcmtk, sqlite3) skips, saying why.

```sh
go test -race -count=1 ./internal/receive/...     # the packages you changed
go test -short ./...                              # only the quick tests, no process started
make test                                         # every package, under the race detector
```

Tests sit next to the code they test (`x_test.go`). Every database driver runs
the same contract suite, and so does every storage driver. A test that measures
at scale is named `TestScale*` and runs only with `make test-scale`. Outside
checks, which compare the program with a tool that is not nopacs (pydicom, dcmtk,
curl, psql, sqlite3), are `scripts/check/*` run by `make check-*`; the end-to-end
proofs are `scripts/prove/*`, run by `make prove-*`. [Testing](testing.md) lists
the kinds of test and every `NOPACS_*` variable; [Gates and outside checks](gates.md)
says what each target needs.

## The make targets a contributor uses

| Target | What it does |
|---|---|
| `make fmt`, `make vet`, `make lint` | gofmt, `go vet` on 64-bit, 32-bit and Windows, and the linter. |
| `make check-comments` | Fails when a comment, a document or a script refers to something that is not in the repository. |
| `make check-doc-links` | Fails on a broken link or anchor in `docs/` and the root Markdown files. |
| `make docs`, `make check-docs` | Write, or check, the generated pages in `docs/reference`. |
| `make test` | `go test -race -count=1 ./...`. |
| `make gates` | The gates to run before a push: the checks above, licenses and headers, then the race tests. Never the scale tests. |
| `make proto-lint proto-breaking proto-check` | The API contract: lint, no breaking change, generated code up to date. |
| `make client-python-test`, `make client-ts-test` | The generated clients against a real server. |
| `make prove-reception` and the other `prove-*` targets | The real binary, driven from outside, with dcmtk, pydicom and the like. |
| `make site` | Builds this documentation site. |

Run `make` with no target, or read the comment at the top of the `Makefile`, for the rest.

## The rules that matter to a contributor

- **Pure Go, no CGO.** A dependency that needs C is not taken. Each dependency has a reason, and `make size` shows what it adds to a binary.
- **DICOM comes from go-dicom.** nopacs does not parse, write, send or receive DICOM with code of its own; what the library lacks is added to the library first.
- **Ports and drivers.** A database is reached only through its port (`master`, `tenant`) and a storage only through `blob`. No code outside a driver knows which one it is, and every driver passes the same contract suite.
- **One implementation per job.** Look for the function that already does it before writing one.
- **A fix has a test that fails without it.** Revert the fix, watch the test fail, restore it. Assert on output, never only on an exit code.
- **State lives in the database**, so a restart loses nothing: a reception in progress, a job, an event not yet delivered.
- **Comments say why**, cite the standard (`PS3.15 E.1`), and stand on their own. Every exported identifier has a doc comment.
- **Real data never enters the repository.** Tests use synthetic files or files from a public corpus.

[CONTRIBUTING.md](../../CONTRIBUTING.md) has the sign-off and commit rules, and the
guides under [develop/guides](guides/api-method.md) walk through adding an API
method, a database driver, a storage driver, an event type and a migration.

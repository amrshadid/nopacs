# Gates and outside checks

<!-- description: The checks a change to nopacs passes before a push: formatting, vet, lint, race tests, proofs against outside tools, and benchmarks. -->

[Documentation index](../README.md) · [Testing](testing.md) · [Architecture](architecture.md)

The checks a change passes, for people who extend nopacs. Each is one `make` target. What the tests are and the environment variables they read is in [Testing](testing.md); the rules the checks enforce are in [Architecture](architecture.md#the-rules-and-what-enforces-each).

## The gates before a push

Each gate is one `make` target. Before a push, `make check-quick` runs what a
pull request's checks run: `check-comments`, `fmt`, `go vet` on 64 bits,
linux/386 and windows, `lint`, and `go test -race` over the packages the
branch's change can affect since `origin/develop` (`BASE=` names another
base), worked out by `scripts/lib/sh/affected.sh`: those with a changed file
and every package whose code or tests import one. A change to the module, the
Makefile, the shared test kit, the contract or `CONFORMANCE.md` tests every
package. `make gates` runs every gate over the whole tree and never the scale
tests:
`check-comments`, `check-docs`, `check-doc-links`, `check-doc-wording`, `check-versions`,
`check-licenses`, `check-spdx`, `fmt`, `go vet` on 64 bits, linux/386 and windows, `lint`,
and `go test -race` over every package (whose scale tests skip unless
`NOPACS_TEST_SCALE` is set).

| Command | What it checks |
|---|---|
| `make fmt` | `gofmt -s`: fails on any file it would change or cannot parse |
| `make check-comments` | no comment, document or script message refers to a note outside the repository (`scripts/check/comments.py`) |
| `make docs` | writes the generated pages of `docs/reference` (settings, commands, error kinds and codes, event types, metrics, environment variables) from the code that defines them (`internal/testkit/cmd/refdocs`) |
| `make check-docs` | fails, naming the page, when a page of `docs/reference` differs from what `make docs` would write; it starts a throwaway server to read its metrics |
| `make check-doc-links` | every relative link and every anchor in `docs/` and `README.md` resolves (`scripts/check/doc-links.py`) |
| `make check-doc-wording` | no page of `docs/`, the README or the site claims more than nopacs does: a legal claim of compliance, or a word that promises more than de-identification (the phrases and what to write instead are in `scripts/check/doc-wording.py`, tried first on planted ones) |
| `make check-versions` | every place in the public text that names the newest release (an image tag, a release's address, "the newest release", the version `nopacs version` prints) names the version in `VERSION`, and the changelog's first section is `[Unreleased]` or that version's; `RELEASE=1`, which the checks set on a pull request into `main`, requires the version's dated section and no `[Unreleased]` left |
| `make site-check` | builds the documentation site: every page of `docs/` is copied in, each with a summary of at most 160 characters and placed in a group of the navigation (`website/scripts/sync-docs.mjs` fails otherwise), then checks the site's types and the links of `llms.txt` |
| `make check-docs-screens` | the pictures of the interactive program in the docs match what the program draws now (`make docs-screens` makes them again); it builds the programs and needs Python with pydicom and dcmtk, so it runs on a developer's machine, not in the pull request's checks |
| `make check-licenses` | every module either binary links has a license on the allow list in `scripts/lib/nopacs_scripts/licenses.py`, and `internal/notices/third_party.txt` is what those modules produce (`make notices` rewrites it); it needs the modules in the module cache |
| `make check-spdx` | every hand-written source file carries its SPDX license line (`scripts/tools/spdx.py` adds it) |
| `make vet` | `go vet` on 64 bits, on 32 bits (linux/386) and for Windows |
| `make lint` | golangci-lint with `.golangci.yml`, run for Linux, Windows and macOS so that files built for one system only are linted too, including the rule that `internal/core` imports only the standard library and itself, and from the standard library no database, network, file or system package |
| `make vuln` | govulncheck: no known vulnerability reachable from the code |
| `make test` | `go test -race -count=1 -timeout 30m ./...`: always run, never a cached result; the 30-minute bound is for a loaded machine, where Go's default 10 minutes would cut a long package as if it hung |
| `make test-scale` | the tenant registry at 1,000 tenants (`TestScaleThousandTenants`), the drivers' tests at scale and the pipeline model under every seed, without the race detector, which that test skips; its time to ready, memory and open files are in the log |
| `make build` | static binaries for linux/amd64, linux/386, linux/arm64, darwin/amd64, darwin/arm64 and windows/amd64, in `bin/` |
| `make size` | the size of each binary `make build` left, as a table |
| `make image` | the server's container image for this machine's architecture from the root `Dockerfile`, tagged `nopacs:dev` (`IMAGE=name:tag` to change it), with the version and commit stamped ([running in a container](../operate/containerization.md)) |
| `make proto-lint` | `buf lint` on the API contract in `api/proto` |
| `make proto-breaking` | `buf breaking` against the commit where `HEAD` and `PROTO_BASE` (default `origin/develop`) meet; skipped, saying so, when that commit has no proto files; a package renamed in `api/renamed.txt` is read under its new name |
| `make proto-check` | regenerates the Go code and fails if it differs from the committed `gen/` |
| `make check` | `check-comments`, `fmt`, `vet`, `lint`, `vuln`, `test`, `build`, `size` and the proto checks, in that order; not `make test-scale`, which runs on its own, on a machine meant for it |

A package whose race tests pass three minutes on a loaded machine may be run
in parts by test name (`-run` and `-skip`), each with its own `-timeout`:
`internal/deid/check` in three, `internal/driver/sqlite` in three, the Postgres
`TestSendingPlans` alone. Two single tests stay long: the SQLite
`TestTenantContract` (about 7 minutes) and the Postgres `TestSendingPlans`
(about 3 minutes).

## The API contract

The API contract is protobuf, package `nopacs.v1`, in `api/proto`; `make
proto` regenerates the Go code in `gen/`, which is committed and never edited
by hand. `make proto-python` compiles the same files with Python's
grpcio-tools as a second toolchain (it needs a `PYTHON` with
`scripts/requirements/proto.txt` installed, so it is not in `make check`).

## Outside checks

These checks need more than Go, so `make check` leaves them out; each runs on
its own, against a tool that is not nopacs:

| Command | What it checks |
|---|---|
| `make check-seal PYTHON=python3` | the format of a sealed secret against another implementation: `scripts/check/seal.py`, with Python's `cryptography` package, opens a value Go sealed, and Go opens a value Python sealed. `PYTHON` names an interpreter that has the package; `pip install --require-hashes -r scripts/requirements/check-seal.txt` installs it at the versions CI uses. An empty `PYTHON` or a missing interpreter fails |
| `make fuzz` | each fuzz target for `FUZZTIME` (10 seconds unless given) |
| `make check-fuzz-list` | that `make fuzz`'s list holds every fuzz function the test files declare, and nothing else: a target never listed is never fuzzed |
| `make test-386` | the tests as linux/386 binaries, which a Linux x86-64 machine runs natively (macOS cannot) |
| `make check-server PYTHON=... GRPCURL=grpcurl` | the server against three clients that are not nopacs: `scripts/check/server.sh` runs a real server with stand-in handlers, then curl, grpcurl and Python's grpcio (`scripts/requirements/check-server.txt`) each get the same refusal for no key, a malformed key, an unknown key and a key with no grant, and success for an admin key over TLS and for the local operator on the socket; `/metrics` is parsed by the Prometheus Python client; SIGTERM must exit 0 |
| `make check-install-container PYTHON=...`, `make check-install-systemd PYTHON=...` | the install recipes of the container and systemd pages, run from a clean machine to one study sent with `storescu` and read back with pydicom. They need Docker and jq, and remove what they made |
| `make check-upgrade PYTHON=... DCMTK=dir` | an upgrade of a whole installation: `scripts/check/upgrade.py` builds an older version from its tag (`UPGRADE_FROM`, the newest stable release below `VERSION` unless given; `make check-upgrade-stable` starts from v1.0.0 and `make check-upgrade-first` from v0.1.0-rc.1), makes an installation with it, starts this tree's server on it, and compares before and after with `sqlite3`, `psql`, `shasum` and pydicom; then a server killed while it migrates, a migration that fails, and the way back. `PROVE_POSTGRES` and `PROVE_PSQL` add the same on Postgres; without them only SQLite is checked |
| `make check-standby PYTHON=... DCMTK=dir` | a second server that takes over an installation whose host is lost: `scripts/check/standby.py` runs two Postgres servers in Docker, the second streaming from the first, kills the first host in the middle of a `storescu` send, promotes the replica and starts this tree's server on the second host, six times: the replication asynchronous, synchronous and behind, the incoming area lost and kept. It counts every file `storescu` saw acknowledged as archived, held or lost, compares the archived ones with pydicom, and starts the first server again by mistake ([a standby server](../operate/standby.md)). `STANDBY_CASES` runs some of the cases |
| `make check-compatibility PYTHON=... DCMTK=dir` | nopacs beside other DICOM products: `scripts/check/compatibility.py` starts Orthanc and dcm4chee-arc in Docker (images named by digest) and an installation of this tree's programs, moves 41 public files of most kinds and transfer syntaxes in and out with them, dcmtk, pynetdicom and dicomweb-client, over DIMSE and DICOMweb, and compares each with pydicom; it asks the same queries of nopacs with each, and the same storage commitments and rejection notes of nopacs and dcm4chee-arc. A difference passes only when its cause is written in `compat/explained.py`, and the tables must be those of [the page](../reference/compatibility.md); `COMPATIBILITY_WRITE=1` writes them there. Needs `make fetch-corpus`, Docker, about 4 GiB of memory for it, and the packages of `scripts/requirements/prove-kinds.txt`; takes about eight minutes |
| `make check-runbooks PYTHON=... DCMTK=dir` | the ten [runbooks](../README.md#runbooks), as written: `scripts/check/runbooks.py` takes each marked shell block from the pages themselves and runs them in order on an installation of this tree's programs, with Postgres and an S3 server in Docker and synthetic studies sent by `storescu`; a page's check must print what the page shows. The restore runs on a second host with a Postgres of its own, the upgrade on an installation made by the program of the tag `UPGRADE_FROM`, and the Undo blocks at the end. `systemctl`, `sudo`, `psql`, `install` and `rsync` are stand-ins, so systemd, the users and the firewall are not part of it. Blocks marked as done by hand are listed, not run. `scripts/check/runbooks.py --list` shows how each block is marked, and runs nothing |
| `make client-versions-check` | both client packages carry the version of the file `VERSION`; `make client-versions` writes it into them |
| `make check-client-packages PYTHON=... CLIENT_PACKAGES=dir` | the Python and npm packages as a person gets them: built into a new folder, installed outside the repository, and used against this tree's server. `PYTHON` needs the packages of `scripts/requirements/client-python.txt` |
| `make check-master-sqlite SQLITE3=sqlite3` | the SQLite master database against SQLite's own `sqlite3` tool: `scripts/check/master-sqlite.sh` has the driver write a sample installation, then lists its tables and rows, runs `PRAGMA integrity_check` and `PRAGMA foreign_key_check`, reads times and audit details with SQLite's functions, and searches a dump for the sample key's secret (absent) and its hash (present). The master's tables are `STRICT`, so the `sqlite3` tool must be 3.37 or later to open the database at all |
| `make check-json` | every command with `--json` against the in-process server, each output parsed by Python's `json` module (`scripts/check/cli-json.py`, standard library only) and checked for `schemaVersion` |
| `make check-completion` | the bash completion script the binary writes, parsed by `bash -n` |
| `make check-tenant-sqlite SQLITE3=sqlite3` | a tenant's SQLite database against the `sqlite3` tool: `scripts/check/tenant-sqlite.sh` has the tenant registry create a tenant on SQLite in a fresh data directory and write a sample into it, then checks that its file is `<data-dir>/tenants/<name>.db` and private, lists its tables and rows, runs `PRAGMA integrity_check`, and reads the tenant's row and its state change from the master |
| `make check-tui` | the interactive program, as built, run under a pseudo-terminal by Python's `pty` module against the in-process fake server (`scripts/check/tui.py`, standard library only): keys pressed, the screen read, quit, SIGTERM and SIGINT mid-study, and the terminal checked to be restored. Linux and macOS only |
| `make check-master-postgres` | the Postgres master database against `psql` and `pg_dump`: `scripts/check/master-postgres.sh` has the driver write a sample installation into a schema of the database `NOPACS_TEST_POSTGRES` names (a `postgres://` URL), then lists its tables and rows, checks every constraint and foreign key, reads times and audit details with Postgres's functions, and searches a `pg_dump` for the sample key's secret (absent) and its hash (present). `PSQL=` and `PG_DUMP=` name the commands, which may run in a container; then `PSQL_URL=` gives the database's address as the container sees it. The Postgres tests of `go test` use the same variable and skip without it; `NOPACS_REQUIRE_POSTGRES=1` makes a missing address a failure, as CI sets it |
| `make check-tenant-postgres` | a tenant on Postgres against `psql` and `pg_dump`: `scripts/check/tenant-postgres.sh` has the registry create a tenant on Postgres, in a schema of the database `NOPACS_TEST_POSTGRES` names, with a Postgres master in another, writes the tenant suite's sample, then lists the tables and rows, checks every constraint and index, reads times and audit details, reads the tenant's row and state change from the master, checks the schema records the tenant's id, and searches both dumps for the login's password (absent) |
| `make prove PYTHON=... GRPCURL=grpcurl` | the proof of this version, from outside: `scripts/prove/run.sh` builds every target as `make build` does, then runs the real binary: `init` and `serve` on the local socket and TLS; the first key made on the socket; every method of the contract refused without a key; tenants on SQLite and on Postgres (in a container it starts, or the one `NOPACS_PROVE_PG_CONTAINER` names); no key, a malformed, unknown, wrong, expired and revoked key, and a key with no grant tried with grpcurl, Python's grpcio and curl, the answers compared byte for byte; secrets searched for in the databases' dumps, every file, the logs and the audit log; the server with another key file; Postgres stopped and started under a running server; the server killed with signal 9 during tenant creation at least 20 times; every request reconciled with the audit log; a second server and another operating system user refused; `--json` and the interactive program; the size of each binary. One line per check and a table at the end; a check it cannot run here (a second user without sudo) is skipped and says so, and `NOPACS_PROVE_STRICT=1` (CI) fails on any skip. It needs docker and leaves nothing behind |
| `make prove-reception PYTHON=... DCMTK=dir` | the reception, from outside: `scripts/prove/reception.py` serves the real binary, sends public studies with dcmtk's storescu and pynetdicom, and checks with dcmdump, pydicom, hashlib and sqlite3 what was archived, quarantined and counted: byte for byte, manifests, duplicates, a corrected and a broken file, strangers refused, kills by signal 9 while receiving, in the quiet period and while archiving, a nearly full storage, a released file, the status and the event stream. `PROVE_S3` adds a tenant on an S3 bucket read back by GETs the proof signs itself, and `PROVE_POSTGRES` with `PROVE_PSQL` a tenant on Postgres read by psql (`scripts/requirements/prove-reception.txt`) |
| `make prove-deid PYTHON=... DCMTK=dir PYDICOM_CORPUS=dir` | de-identification, from outside: `scripts/prove/deid.py` serves the real binary and sends public corpus files and files it builds, with names, dates, identifiers, private elements, JPEG and JPEG 2000 comments and burned-in pixels planted, through de-identifying receivers; pydicom, dcmdump, dcmdjpeg, sqlite3 and a byte search find no planted value in any archived file, manifest, database or log. Every way a file is held and its release, pixel rules, routing, value patterns, the forward lookup and lookup import, `profile try --local`, `release --profile`, `deid.memory`, names written decomposed, and kills by signal 9 while archiving. It runs several minutes: `PROVE_DEID_ONLY=group,...` runs a part; `PROVE_DEID_ORTHANC=1` adds a study read back from an empty Orthanc (`scripts/requirements/prove-reception.txt` and `prove-deid.txt`) |
| `make prove-kinds PYTHON=... DCMTK=dir` | each kind of imaging, from outside: `scripts/prove/kinds.py` receives public files of CT, MR, CR, DX, MG, NM, PET, XA, ultrasound, enhanced multi-frame, tomosynthesis, SR, PDF, key objects, presentation states, RT, segmentations, video and whole-slide images at several de-identifying receivers and over STOW-RS, and pydicom, highdicom, dicomweb-client, dcmtk, ffprobe and pynetdicom judge them: de-identified, cataloged, read back, sent, deleted and purged. Needs `make fetch-corpus` and ffprobe; `PROVE_KINDS_ONLY=` runs some kinds (`scripts/requirements/prove-kinds.txt`) |
| `make prove-import PYTHON=... PYDICOM_CORPUS=dir` | importing a directory, from outside: `scripts/prove/importing.py` serves the real binary and imports trees of two layouts built from the public corpus, with a link, two names of one file, non-DICOM files, a folder wider than `import.max-dir-entries`, a path over 2048 bytes, a folder named `ct:9`, a file outside the layout, an unmapped study, a file over the largest file and an instance in two folders. `job show`, `job files` and `job units` give the counts, both identities and every skip with its code; pydicom and SHA-256 show the archive equal to the tree with the labels the layout and map give; the tree is unchanged; a second run holds everything; roots in the archive's own directories are refused; a reader sees no path; a de-identifying receiver archives no value of the tree and an SR's references resolve to remapped instances of the same tenant; a server killed with signal 9 midway ends with the counts of an uninterrupted run. No container; `PROVE_IMPORT_ONLY=tree,deid,kill` runs a part (`scripts/requirements/prove-reception.txt`) |
| `make prove-whole PYTHON=... DCMTK=dir PYDICOM_CORPUS=dir` | keeping the archive whole, from outside: `scripts/prove/whole.py` serves the real binary, archives public corpus studies with dcmtk's storescu (as received and de-identified) and checks with hashlib, os.walk, sqlite3, pydicom, curl, dcmtk and `catalog_dump.py`/`backup_open.py`. A relabel moves each instance object under the new label with equal SHA-256 and the old keys go after the purge; a replace puts the corrected file at its `.r2.dcm` key (pydicom) and changes the ETag; a catalog made again by a restore from the storages dumps identical (diff empty), and a compare rebuild finds no difference; a flipped byte, a removed object and an added one are named damaged, missing and orphan by a scrub that changes nothing, and curl of the damaged instance gets the data-loss error and no bad bytes; a deleted patient leaves no key and no row, its audit entry holds the reason, a re-send is quarantined `was_deleted` and arrives again once its held values are allowed; a restored backup lands with every key suspended and the later delete held as unresolved, a changed backup restores nothing; a correction record written by hand is counted `unauthenticated_correction` and not applied. Later groups: on Silo with versioning and object lock, a purge leaves only the locked version and records it retained until its lock's end, an unversioned bucket and a directory removed (boto3 `list_object_versions`, os.walk); a restore onto a fresh data directory names the receptions lost per receiver and the credentials to give again, and its time is printed with the hardware; a cursor from before a restore is refused with `EVENT_HISTORY_CHANGED` and the new history starts with `catalog_rebuilt`; after an export and an import on the same storages the source refuses arrivals and serves reads, and restarted is fenced (no reception, purge or reclaim, and every read refused with `TENANT_FENCED` while its state stays visible); a 200-instance send to a pynetdicom peer meets a series deleted and an instance replaced, and the peer's count, the job's counts and its failures add up; ResolveInstances answers current, superseded, deleted and unknown, and an old label points to the new one; a SEG's references resolve by QIDO-RS after a relabel and a replace, in its tenant only; the sidecar's `received_form`, syntax and checksums match hashlib and the wire; a 64 MiB damaged instance ends short on every read path before the scrub and is refused with data loss before any byte after it; an InvalidObjectState object reads as not_online and the scrub tallies it; a changed `delete.grace` moves no purge already set. `versions` and `room` start an S3 container (docker, `DOCKER_HOST`); the others need none; `PROVE_WHOLE_ONLY=` any of rebuild, scrub, delete, restore, records, versions, fresh, cursor, writer, jobs, resolve, references, provenance, client, room runs a part (`scripts/requirements/prove-whole.txt`) |
| `make check-prove-tools PYTHON=...` | the proof tools against themselves, before any proof leans on them: `audit_verify.py`, `backup_open.py` and `catalog_dump.py` (with known good and broken inputs), `s3_stub.py` (an archive-tier proxy against a fake origin: InvalidObjectState, HEAD headers, a restore, its completion and expiry), `tree_compare.py` (directories and a bucket by key, size and SHA-256) and `clock_offset.py` (the offset file, and the Go tests of the clock built with `-tags clock`) |
| `make test-interrupt` | the crash tests of the replica, switch, repair, hold and retention-disposal steps, built with `-tags interrupt`: each kills a child at every step and checks the recovery |
| `make prove-interrupt PYTHON=... DCMTK=dir PYDICOM_CORPUS=dir` | what a crash at each durable step leaves, from outside: `scripts/prove/interrupt.py` builds the server with `-tags interrupt`, archives public corpus studies with storescu, and for each step starts the server told to exit there (status 86), restarts it, and checks. A replace and a relabel killed after each step, with reads before the kill and after the restart: every whole download, If-Range resume, WADO-RS retrieve and ReadFiles stream is one revision's bytes (hashlib = ETag) and never goes back to the old after the new; the whole relabel target is under one label at every sqlite3 read; their purges killed at each step leave only the new bytes. A rebuild replace killed at each step: every ListPatients, QIDO-RS and download answer counts the old catalog or the new, never a mix, never the old after the new; a send to a pynetdicom peer across the kills ends done, resent after a kill, every data set the stored bytes; a compare killed at each of its steps ends done with no difference. A delete, its purge and its undo killed at each step: the live catalog and a rebuild compare agree; an older backup restored brings no deleted patient back, shows the abandoned and undone ones, and holds a delete left prepared as unresolved. Each group checks its server logs for a put that lost its temporary file and for any other storage write failure. No container; `PROVE_INTERRUPT_ONLY=replace,relabel,rebuild,delete` runs a part (`scripts/requirements/prove-reception.txt`) |
| `make prove-sending PYTHON=... DCMTK=dir PROVE_ORTHANC=url PROVE_ORTHANC_DIMSE=AET@host:port` | the sending, from outside: `scripts/prove/sending.py` serves the real binary, archives public and synthetic studies sent with dcmtk's storescu (five storage classes, five transfer syntaxes in one study), and sends them with its senders and jobs to an empty Orthanc by DIMSE and by STOW-RS; Orthanc's REST API and pydicom check every instance against the archived file, data set byte for byte. The server stopped by SIGTERM and by SIGKILL midway (the job ends done, each instance once, at most one batch sent twice, counted in Orthanc's log when `PROVE_ORTHANC_LOGS` gives a command that prints it), a job canceled and retried, a receiver's `--forward-to`, a pynetdicom peer refusing some instances (listed with their status, the job partial, the retry sending only those), a de-identifying receiver whose data reaches Orthanc carrying no original name, ID, date or UID, and instances per second by each way. It deletes every study in Orthanc between checks, so it starts only on an empty one (`scripts/requirements/prove-reception.txt`) |
| `make check-search`, `check-search-dicomweb` `PYTHON=...` | searching the archive against tools that are not nopacs: Search's rows, counts and facets against a reference filter over the same files read with pydicom, and QIDO-RS searches of a real server from dicomweb-client against `nopacs search` ([Testing](testing.md) names the tests) |
| `make check-metadata`, `check-catalog`, `check-frames`, `check-dicomweb`, `check-stow` `PYTHON=...` | reading the archive against tools that are not nopacs: the Metadata service against pydicom's `to_json_dict`, the Catalog service against what pydicom reads of the received files, each file's frame table against pydicom's fragments, QIDO-RS and WADO-RS from dicomweb-client against pydicom, and STOW-RS from dicomweb-client into a real server process ([Testing](testing.md) names the packages) |
| `make client-python-test`, `make client-ts-test` | the generated Python and TypeScript clients against a real server |
| `make bench-gate` | reception's speed, files a second from landing to verified, measured on the tree of `BENCH_BASE` (a commit) and this one in turns on the same machine; fails when this one is slower by more than `BENCH_MARGIN` (30) percent, the median of `BENCH_COUNT` (11) turns each. It stops a disaster only: it cannot see a loss under the margin, a cost that grows with the rows a tenant holds, or anything off the reception's path |
| `make check-e2e` | the real program from `init` to a restart, each command a process (`NOPACS_E2E`) |
| `make outside-services PYTHON=... DCMTK=dir OPENJPEG=dir PYDICOM_CORPUS=dir` | the outside checks of one service each (DICOMweb, query and retrieve, worklist, storage commitment, rejection notes, the assistant, FHIR, webhooks, links, packages, media and more), one after another with one interpreter; all run though one fails. `PYTHON` needs the packages of `prove-kinds.txt`, `prove-downloads.txt`, `check-webhook.txt` and `check-seal.txt` in `scripts/requirements` |
| `make outside` | every outside check above that needs a tool that is not Go |
| `make ci` | every job of the workflows on one machine; heavy, and needs Docker, which it uses to start Postgres and S3 servers |

## Tools, and where the checks run

`make lint` and `make vuln` install the pinned golangci-lint and govulncheck
into `bin/tools/` the first time, and the proto targets do the same for buf,
protoc-gen-go and protoc-gen-connect-go; nothing is installed outside the
checkout. buf is the release binary for Linux or macOS (x86-64 or ARM),
installed only if its SHA-256 matches the one in `scripts/tools/buf.sha256`.
`make` needs a Unix shell; on Windows run `go vet ./...` and `go test ./...`
directly.

The workflows in `.github/workflows` run the same gates on Linux with Go
1.26 and 1.27, on Windows and on macOS (Apple and Intel; one is enough when GitHub has no machine of the other), with Postgres 16 and 18 and two S3
servers (Silo and RustFS). The branches require the checks' last job, which passes only when every other job passed or was skipped because the change leaves its area untouched (`scripts/check/release-gate.py`). On a pull request into `develop` it is named `CI Passed`; on one that publishes, into `main` or a maintenance branch, `Release gate`, and there only the two proofs the release proof runs itself, the speed comparison, and for a change to documentation alone the Go suite, are left out. They run in two lanes
([how a change gets in](../../CONTRIBUTING.md#how-a-change-gets-in)):

- **A pull request into `develop`** runs the fast lane: the static checks and
  the race tests of the packages the change can affect (as `make
  check-quick`), and the jobs of the areas it touches: the database drivers
  against Postgres (`internal/driver`, `tenant`, `master`, `registry`), with
  the query plans at millions of rows on Postgres 18 when `internal/driver`
  itself changes (`TestScalePipelinePlans` and `TestCatalogPlans`, about 160
  seconds), the
  S3 driver against the S3 servers (`internal/blob`), the clients against the
  contract (`api/`, `gen/`, `clients/`, `internal/api`), the reception proof,
  its heap over many files (`make test-memory-files`, about 16 seconds)
  and benchmark (`internal/receive`, `servecmd`, `server`, `cmd/`). Every
  change to code also runs the crash tests (`make test-interrupt`). The proof
  of the installed binary (`scripts/prove/run.sh`, about thirteen minutes)
  waits for the full run. A change
  to documentation alone runs only `check-doc-links`, `check-docs` and
  `check-comments`.
- **`develop` by night** (`night.yml`, when it moved), **a pull request into
  `main` or a maintenance branch** (`release/X.Y`), a run by hand, and a pull request that changes the module, the
  workflows, the Makefile or the shared test kit run everything: every
  package, both Go releases, Windows, macOS, 32-bit and the proofs. The load
  tests (`make test-scale`), fuzzing and the speed of reception run by night
  and hold no release: they say how nopacs behaves at a size, not whether a
  version is right. A push to `develop` starts nothing.

The race tests and the Windows and Intel Mac tests are dealt to machines that run side by
side by `scripts/check/test-parts.py`. It cuts the longest packages by their
tests, using the measured times in
`scripts/lib/nopacs_scripts/test_times.json`. The times only decide which
machine runs what: a new package or test runs without being listed. To see the
split, run `go list ./... | python3 scripts/check/test-parts.py --of 12 --plan`.
When one machine runs much longer than the others, put the seconds its log
prints for each part into that file.

Whether a cost grows with the rows a tenant holds is not left to timing: the
race tests count the statements of each listed operation at n and at 4n rows
on SQLite, and `make test-postgres-packages` counts the same on Postgres
([an operation costs the same however many rows](testing.md#an-operation-costs-the-same-however-many-rows)).

A failure that only the full run finds shows on `develop` the next night, where it is fixed
before other work. The release workflow publishes a merge only when `Release gate`
and the release proof's last job, `The report`, passed on its pull request and
the merge holds the same files, whatever the branch rules let through. Once a release is out, `release-check.yml` downloads its programs on each system and pulls its image from each registry, compares and uses them, and only then are the client packages started, which wait for an approval. `make test-postgres` and `make test-s3` run the
database drivers, the S3 driver and the reception end to end against those
services, and fail if the service they need is missing. Without one, the
tests that need it skip and say so in the log.

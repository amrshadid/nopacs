# Testing

<!-- description: How to run the nopacs tests: what -short means, how slow tests are marked, and the NOPACS_* environment variables tests read. -->

[Documentation index](../README.md) · [Gates and outside checks](gates.md) · [Architecture](architecture.md)

This page is for developers who run or write nopacs tests. It says how the tests and checks are run, what `-short` means here, how a slow test is
marked, and the `NOPACS_*` environment variables the tests and scripts read. Every variable
the repository reads, the programs' as well, is listed in [the generated reference](../reference/environment.md).

## Running the tests

| Command | What it runs |
|---|---|
| `make gates` | The gates before each push, and never a scale test: `check-comments`, `check-docs`, `check-doc-links`, `check-licenses`, `check-spdx`, `fmt`, `go vet` on 64 bits, linux/386 and windows, `lint`, and the race tests of every package. |
| `make test` | `go test -race -count=1 ./...`: every package under the race detector. A test that needs a service (Postgres, S3, a tool such as dcmtk or sqlite3) skips, saying why, when the service is not there. |
| `make test-scale` | The tests that measure at scale, without the race detector (see below). Takes minutes. |
| `make test-postgres` | The database drivers' tests against a Postgres, failing if there is none (`NOPACS_TEST_POSTGRES`, or the container `make pg-up` starts). |
| `make test-left-out PYTHON=... DCMTK=dir PYDICOM_CORPUS=dir SMALL_VOLUME=dir` | The tests the race tests leave out because they need dcmtk, a Python with pydicom and pynetdicom, `djxl`, `ffmpeg`, pydicom's public files, a small volume to fill, or a run without the race detector. A test that skips fails it. |
| `make test-postgres-packages` | The tests beyond the drivers that also run on Postgres (backups, rebuilds, corrections, key rotation, imports, search, the audit seal, the leak tests, and the named Postgres tests of the reception and of serve), without the race detector, failing if there is no Postgres or no dcmtk. |
| `make test-s3` | The S3 driver's tests against each S3 server `make s3-up` starts, and the S3 tests of the reception, of serve, of the API and of backups, failing if one is not up. |
| `make test-386` | The tests as 32-bit binaries, on a Linux x86-64 host. |
| `make fuzz` | Each fuzz target for `FUZZTIME` (10 seconds unless given). |
| `make check-fuzz-list` | That `make fuzz`'s list holds every fuzz function the test files declare, and nothing else. |
| `go test -short ./...` | Only the tests that start no process and take under a second. |

The outside checks use a tool that is not nopacs' own code, so a result is
not only the program agreeing with itself. [Gates and outside checks](gates.md)
says how each is run and what it needs:

| Command | What it checks against what |
|---|---|
| `make check-seal` | The sealed-secret format, against Python's cryptography package |
| `make check-metadata` | The Metadata service's answers, against pydicom's `Dataset.to_json_dict()` |
| `make check-catalog` | The Catalog service's answers, against what pydicom reads of the received files |
| `make check-search` | Search's answers (rows, counts, facets) over a tenant of synthetic files, against a reference filter over the same files read with pydicom |
| `make check-search-dicomweb` | QIDO-RS searches of studies and series in a real server process, from dicomweb-client, against `nopacs search` for the same conditions |
| `make check-frames` | Each file's frame table, against the fragments pydicom divides each frame into |
| `make check-dicomweb` | QIDO-RS and WADO-RS, from dicomweb-client, against pydicom's reading of the files received |
| `make check-stow` | STOW-RS in a real server process, from dicomweb-client, against the bytes sent and pydicom |
| `make check-master-sqlite`, `make check-tenant-sqlite` | The SQLite databases, read back with the `sqlite3` tool |
| `make check-master-postgres`, `make check-tenant-postgres` | The Postgres databases, read back with `psql` and `pg_dump` |
| `make check-server` | The server's contract, with grpcurl, Python's gRPC client and curl |
| `make check-e2e` | The real program from `init` to a restart, each command a process |
| `make check-json` | Every command's `--json` output, parsed by Python's `json` module |
| `make check-completion` | The shell completion script |
| `make check-tui` | The interactive program on a real pseudo-terminal, driven from Python, against a fake server (about 20 seconds on an Apple silicon laptop; the program's own Go tests, `go test -count=1 ./internal/tui`, take about 70 seconds on the same Mac) |
| `make check-tui-real` | The interactive program on a real pseudo-terminal against a real server holding public corpus files: the catalog walked, a series downloaded and read back with pydicom, a receiver answered by dcmtk, quit and the terminal restored (`scripts/check/tui-real.py`; one module `scenario_*.py` per scenario under `scripts/lib/nopacs_scripts/checks/tui_real/`; about 5.5 minutes for the twelve scenarios on an Apple silicon laptop, where the storage scenario alone takes about 90 seconds; `scripts/check/tui-real.py --only NAME` runs one). The scenarios: `access` (an operator key made by arrows and used, a webhook tried before it is saved, a delivery whose signature the Standard Webhooks library verifies), `catalog` (the catalog walked down to a series' instances and compared with the files sent), `download` (a selection with an exclusion, its plan, and the files read back with pydicom), `grant` (a role granted by picking the key, checked by curl with that key), `nodes` (a DICOM peer added as a node and as a sender, each tried before it is saved, against a pynetdicom peer), `open` (the home screen at 80x24 and larger sizes, and a receiver that answers), `profile` (a rule added in the rules editor, stored, put in force and tried, checked with pydicom), `quit` (the terminal restored on any screen), `replica` (a tenant's files moved to a second directory by attach, backfill and the switch after its preview, the files under the new root hashed with hashlib, a file sent by dcmtk routed to the new storage, then all undone), `retention` (a review rule's check shows the server's count before anything is saved), `storage` (a directory storage and a receiver added by arrows, each tested first, then reached by dcmtk's echoscu and storescu) and `templates` (a pixel template made from a held file, previewed, saved and released, the archived image read with pydicom and numpy). Needs dcmtk and a Python with pydicom and pynetdicom; set `DCMTK` and `PYDICOM_CORPUS` as for the other checks. A failed expectation prints the screen as the program drew it. |
| `make check-deface` | Defacing at reception on real public head scans (IXI and OpenNeuro MR, CQ500 CT), judged by pydeface, HD-BET and deepface: the voxels changed against pydeface's, none changed inside the brain, the skin seen from the front and from each side through a face detector before and after (a face found after fails; an after of 0 proves something only where the before, on the same view, found a face: the detector finds none on the profiles of CT renders, so there only the front counts), the gate under `on` and `required`, time and memory (`scripts/check/deface.py`; needs the data below, about an hour on an Apple silicon laptop) |
| `make prove` | The proof script: checks made from outside the binary |
| `make outside` | Every outside check that needs a tool that is not Go |
| `make ci` | Every job of the CI workflow on one machine |

### A test skipped is a test written down

On GitHub the race tests fail when a test was skipped that
`scripts/lib/nopacs_scripts/test_skips.json` does not account for. Each entry
says why its tests are skipped there and where they run instead, so a test
that runs nowhere is seen.

When you add a test that skips without a service, a tool or a variable:

- A test in a package that a Postgres or S3 job runs whole needs nothing: the
  entry names the package and the words the test skips with.
- A test that needs dcmtk, a Python package, `djxl`, `ffmpeg` or pydicom's
  public files, or a run without the race detector, is named under `make
  test-left-out`. That target runs the tests listed under it and fails when
  one of them skips.
- Any other test is named with the target or the job that runs it.

A part of a test that needs a tool, inside a test that runs without it, is left
out with `testkit.PartLeftOut`, which reports it as a skipped subtest. A part
that is only logged as left out is not seen by any of this.

`python3 scripts/check/test-parts.py --self-test` checks the list against the
Makefile: a target it names must be there and must run the tests named under
it. Whether a workflow runs that target is not checked.

## Head scans for the defacing check

`make check-deface` reads three directories of public head scans and never
downloads anything itself. Put each download in a new, empty directory
outside the repository (the check writes its results and its rendered views
to a cache directory of your own, never into the repository), and check
the licenses before use.

- **IXI** (CC BY-SA 3.0, https://brain-development.org/ixi-dataset/): the T1
  and T2 archives, `IXI-T1.tar` (4.8 GB) and `IXI-T2.tar` (3.9 GB) at
  `https://biomedic.doc.ic.ac.uk/brain-development/downloads/IXI/`. The
  server answers range requests, so a few subjects can be read from the
  start of the stream with Python's `tarfile` (`mode="r|"`) and the rest left
  unread; the files are named `IXI002-Guys-0828-T1.nii.gz`. Take subjects from
  at least two of the sites (Guys, HH, IOP) and the T2 of a few of them. The
  check turns each volume into a DICOM MR series (the geometry from the NIfTI
  affine, new UIDs, made-up identifiers).
- **CQ500** (CC BY-NC-SA 4.0: non-commercial test use only, never committed
  or shared; https://headctstudy.qure.ai, also published as a torrent by
  Academic Torrents, hash `47e9d8aab761e75fd0a81982fa62bddf3a173831`, one zip
  per scan, with a web seed). Fetch the zips of a few scans (thin and thick
  slices, and some with a gantry tilt: `CQ500-CT-104` has 19.5 degrees) and
  unzip each into a folder of its own below one directory.
- **OpenNeuro** (CC0 or public domain, as each dataset says), as a negative
  control: T1 scans defaced before upload, such as `ds000030`
  (`sub-10159/anat/sub-10159_T1w.nii.gz`, defaced with FreeSurfer's
  `mri_deface`) and `ds000221` (pydeface), from
  `https://s3.amazonaws.com/openneuro.org/<dataset>/<path>`.

The outside tools live in one virtual environment (`pydeface`, `hd-bet`,
`deepface` with `tf-keras`, `nibabel`, `scikit-image`, `scipy`, `pydicom`,
`pylibjpeg` with `pylibjpeg-libjpeg` and `pylibjpeg-openjpeg` for the
compressed CT series, `Pillow`), and pydeface needs FSL's `flirt`, which
FSL's own conda channel installs without the rest of the suite:

```sh
python3 -m venv ~/nopacs-venvs/deface
~/nopacs-venvs/deface/bin/pip install pydeface hd-bet deepface tf-keras nibabel scikit-image scipy pydicom pylibjpeg pylibjpeg-libjpeg pylibjpeg-openjpeg Pillow
conda create -p ~/nopacs-venvs/fsl --override-channels \
    -c https://fsl.fmrib.ox.ac.uk/fsldownloads/fslconda/public/ -c conda-forge fsl-flirt
```

HD-BET and deepface download their model weights on first use. HD-BET runs
on the CPU, a few minutes a volume. A long run is made in parts: `--only NAME,...`
runs some series, each series' results are kept in the cache, and
`--table-only` prints the table of what the cache holds.

## The share of heads face removal refuses

The workflow **Face removal rate** (`.github/workflows/face-removal-rate.yml`)
sends every T1 head of IXI (CC BY-SA 3.0,
https://brain-development.org/ixi-dataset/; about 580 adults) to a real server
whose receiver requires [face removal](../use/defacing.md), and counts the ones
it refuses, with the reason. Start it by hand (Actions, Run workflow; T2 can
be chosen) or push a branch named `measure/...`. It runs in three parts on
GitHub's runners, each reading the archive as a stream and keeping its own
scans.

The run's summary gives the counts per reason and per scanner site (Guys, HH,
IOP) and the share refused with its 95% interval; the artifact
`face-removal-rate` holds the same numbers and, per scan, its public name, the
outcome, the fit's measures and the seconds. No image is uploaded. The run
fails when a scan has no result, and then gives no share, and when more than 7%
of the scans are refused: 5.0% were when it was first run, and more means a
change that refuses more heads.

A refusal here is any scan archived without its face removed. The series are
made from NIfTI files, so they carry no Patient's Age and none of a scanner's
own attributes: the share says how the engine takes these heads, not how it
takes a given site's files. It does not say that a face was removed well
(`make check-deface` judges that). The logic is
`scripts/lib/nopacs_scripts/checks/face_rate.py`; `scripts/check/face-rate.py
self-test` checks the counting without any download.

## The scripts

The outside checks and the proof are Python and shell under `scripts/`. The
Python is one library of plain functions with a thin file in front of each
use, so a helper is written once:

```
scripts/
  lib/
    nopacs_scripts/     the Python library; functions only
      report.py entry.py  a check that cannot go on raises Failure; the entry prints it and sets the exit status
      paths.py keys.py net.py proc.py db.py digest.py dicom.py proof.py
                          the repository's paths, the key file and HKDF, free ports, building the two
                          binaries, a catalog read by SQLite, SHA-256, pydicom readings, the result
                          lines and server handling every proof shares
      formats/            the audit chain and backup file formats, written from their descriptions
      deid.py read.py send.py importing.py whole.py interrupt.py
                          what each proof builds its studies, trees and installation from
      checks/             the body of each file under scripts/check
      tools/              the auditor's tools (audit_verify, backup_open, catalog_dump) and their self-tests
      sections/           the body of each proof under scripts/prove, and the steps it is made of
    sh/                 check.sh, psql.sh, sqlite.sh: the shell the database checks share
  check/                one entry per outside check (Python, or shell for a database)
  prove/                run.sh (the order of the proof of this version, the shell sections beside it),
                        one entry per Python proof, viewer_driver.py (which runs inside a browser
                        container and so stands alone)
  requirements/ tools/  pinned requirements; the checked installers of buf and grpcurl
```

An entry is a few lines: it puts `scripts/lib` on `sys.path` (so it works
also under `python -I`, which leaves the script's own folder off it), calls the
module's `main(argv)` and exits with what it returns. A function in the library
takes what it needs as arguments and returns data; it reads no command line and
does not end the process. A failure that must stop a run is a `Failure` the
entry prints. What several scripts share for processes, sockets and databases
is in `proc`, `net` and `db`; a check or a proof step still runs its own tools
where only it needs them. The make
targets are the way to run a script; their names and arguments are the same
as the entries' paths.

## What `-short` means

`-short` means "start no process and take under a second". A test that starts a
child process, a server or a tool, or that takes longer, calls `t.Skip` under
`testing.Short()`. `go test -short ./...` is therefore a quick check that needs
nothing installed. The ordinary run (`make test`) does not use it.

## Parallel tests and the host disk

`internal/api`'s top-level tests run in parallel: each calls `t.Parallel()`
first. A test that measures process-wide state or uses `t.Setenv` stays
serial, and a test called from the `TestEveryMethod` table does not call
`t.Parallel()`, since its subtest already does.

A test that runs a real server keeps the host disk's free space out of its
result: `testkit.Installation{}` answers the installation setting
`storage.reserve` with `testkit.Headroom` (`1%,1GiB`, the value the proofs
set), and a test that starts the server as a child process sets that setting
after init.

## An operation costs the same however many rows

A page of a list, a look of a background loop or the commit of a series must
not cost more because the tenant holds more. A benchmark does not show that:
one machine's numbers differ too much from run to run, and a small tenant is
fast whatever the code does. So these tests count instead of timing. Each
operation runs on a tenant of n rows and again when it holds 4n, and its SQL
statements, and its storage requests where the rig counts them, must be the
same:

| Test | What it counts |
|---|---|
| `TestARequestCostsTheSameHoweverManyRows` (`internal/api`) | a page of patients, studies, series and jobs, a series, a tenant's status, each also for a masked key; the DICOMweb searches at three levels and a series' metadata |
| `TestALookCostsTheSameHoweverManyRows` (`internal/servecmd`) | one look of every background loop, with jobs of other kinds waiting |
| `TestALookReadsEveryTransferEverMade` | the look for transfers, with ended transfers: a growth that is known |
| `TestACommitCostsTheSameHoweverManyRows` | the commit of a series, by the series the tenant holds and by the instances of the series |
| `TestAReceptionCostsTheSameHoweverManyRows` | a reception from its first file to archived |

Each runs on SQLite everywhere and on Postgres in `make
test-postgres-packages`. An operation states its number for SQLite, so a cost
that rose without growing with the rows fails too; on Postgres, whose
statements differ in number, only the growth is held, and the numbers are in the log
(`-v`). `testkit.MeasureGrowth` runs each operation once uncounted and then
three times, which must agree. A failure names the operation, both counts and
the statements there are more of.

- **To add an operation**, add a `testkit.GrowthOperation` to the table of the
  test it belongs to: its name, what there are n of (rows the answer does not
  hold), `Run`, and `Statements` and `Requests`. Run the test once with the
  numbers left out; the failure prints them. Nothing may run beside it: `Run`
  returns only when everything the operation started has sent its last
  statement, waited for by what the code under test says is done and never by a
  time, and what a request leaves to a worker (the first use of a key) is done
  before the count. A statement whose number a timer decides, such as a
  worker's look for work, is named in `Beside` and left out. "Not steady" in a failure
  means one of these was missed; it lists the statements that came or went.
- **A new loop** of a tenant (`startSet` in `internal/servecmd`) needs its
  look in `growthRig.looks`: `TestEveryTenantLoopIsCounted` reads the code and
  names a loop that has none. A new ticker anywhere else in `internal/servecmd`
  needs an entry in `periodic` saying what its look reads
  (`TestEveryPeriodicLookIsListed`). Loops of other packages are not found
  this way.
- **A number that changed** because the operation now does more is changed in
  the table, in the same commit.
- **To list a rise**, give the operation a `Rise` with the exact difference and
  `Why`: the page or batch it comes from. When it is a growth that should not be there but
  is not fixed yet, set `Known` as well and write its cause. The fix fails the test until the entry
  is taken out.
- **A statement that reads a whole table** is one statement at any size, so a
  count does not show it. The looks' statements are therefore planned by the
  database, and one that reads every row of `instances` or `series` fails
  unless `wholeReads` (`internal/servecmd/growth_plan_test.go`) lists it with
  its reason.

## How a slow test is marked

The build tag `interrupt` adds a kill at each named durable step to the
server (`internal/interrupt`, which lists the steps: corrections, rebuilds,
a copy to a replica, a storage switch, a repair, a hold release and a
rotation of the key file); without
it, `interrupt.At` is empty and the compiler removes it. `make
prove-interrupt` builds the server with it and kills it from outside; `make
test-interrupt` runs the tagged crash tests of the replica, switch, repair,
hold, retention-disposal and key rotation steps, each of which runs its own test binary again as a child
that exits at a step and then checks the recovery; the lint target runs once
more with the tag.

The build tag `clock` makes the server's time movable (`internal/clock`): without it `clock.Now` is `time.Now`; with it, the offset in `NOPACS_CLOCK_OFFSET` or `NOPACS_CLOCK_FILE` is added to points in time, while waits and deadlines stay on real time. `scripts/prove/s3_stub.py` is an archive tier for the proofs (a proxy in front of a real S3 server that answers a GET of an archived key with 403 InvalidObjectState, shows `x-amz-storage-class` and `x-amz-restore`, and starts and completes restores, with a control port); `scripts/prove/tree_compare.py` compares two trees (directories or `s3://bucket/prefix`) by key, size and SHA-256; `scripts/prove/clock_offset.py` moves the time of a server built with the tag. Each has `--self-test`, run by `make check-prove-tools`.

`make prove-whole` is an outside proof, not a Go test. Two of its groups
(`versions`, `room`) start an S3 server (Silo, at the digest `S3_SILO_IMAGE`
pins) in a container named for the run and remove it when the group ends; they
need docker reachable through `DOCKER_HOST` and boto3
(`scripts/requirements/prove-whole.txt`). Every other group needs no container.

A test that measures at scale is named `TestScale*` and runs only in its own
run, `make test-scale`; the ordinary run skips it. A test that needs a service
asks for it through an environment variable below and skips when the variable
is unset (or fails, when the matching `NOPACS_REQUIRE_*` variable is set, as
`make test-postgres` and `make test-s3` set it).

The catalog is measured at scale by `TestScaleCatalog` in each database
driver, on a synthetic tenant `testkit.GenerateTenant` writes through the
tenant port: it runs only when `NOPACS_SCALE_INSTANCES` says how large, since
ten million instances take from minutes to hours. `TestScaleCatalog` is
skipped in `make test-scale` without it. One run of each:

```
NOPACS_SCALE_INSTANCES=10000000 NOPACS_SCALE_SUMMARY=$GITHUB_STEP_SUMMARY \
  go test -count=1 -v -timeout 6h -run '^TestScaleCatalog$' ./internal/driver/sqlite
NOPACS_TEST_POSTGRES=postgres://... NOPACS_SCALE_INSTANCES=10000000 NOPACS_SCALE_SUMMARY=$GITHUB_STEP_SUMMARY \
  go test -count=1 -v -timeout 6h -run '^TestScaleCatalog$' ./internal/driver/postgres
go test -run '^$' -bench BenchmarkPackedSeries -benchtime 10x ./internal/blob/dir
NOPACS_TEST_S3=http://KEY:SECRET@host:port/bucket go test -run '^$' -bench BenchmarkPackedSeries -benchtime 10x ./internal/blob/s3
```

GitHub's Scale workflow (`.github/workflows/scale.yml`, started by hand or by a
push to a branch named `scale/...`) runs these, every other `TestScale` test
(at `search_instances`, 200,000 unless given) and every benchmark of the tree,
five counts each with `-benchmem`. Each job writes its numbers to the run's
summary with the runner's processor beside them, and keeps its whole log as
an artifact for benchstat.

A Postgres tenant takes about 1.7 KB of disk per instance, tables and
indexes together. The storage drivers' benchmark
`BenchmarkPackedSeries` reads a series of 500 small instances kept one object per
instance and kept as one packed object read by ranges.

The SQLite driver's event feed is measured at scale by `TestScaleEventFeed` (a
million events) and `TestScaleWriterBesideIdleWatches` (a thousand idle
watches). Both run in `make test-scale` and are skipped under `-short`, under
the race detector, on 32 bits and on Windows. They take no variable.

## Environment variables

Most variables below are read by tests and scripts. The six that the program
itself reads are listed first.

### Read by the program

| Variable | What it does | Default | Read by |
|---|---|---|---|
| `NOPACS_DATA_DIR` | The data directory: where `init` and `serve` work, and whose `run/nopacs.sock` the commands reach. `--data-dir` wins. | none: a command that needs one says so | `init`, `serve`, every command; the end-to-end and interactive-program tests and checks, the proof script |
| `NOPACS_SERVER` | The address of a server on the network, reached over TLS. `--server` wins. | none | every command; the command-line tests, the end-to-end test, the proof script |
| `NOPACS_KEY` | The key used over the network; the only place a key comes from besides `--key-file`. | none | every command; the same tests and scripts |
| `NOPACS_CA_FILE` | A PEM file of certificate authorities to trust for the network, in place of the system's. `--ca-file` wins. | the system's | every command; the command-line tests, the end-to-end test, the proof script |
| `NOPACS_TLS_CLIENT_CERT` | A PEM file of a TLS client certificate to present to the server on the network, for a key that works only with it. `--tls-client-cert` wins. | none | every command; the command-line tests |
| `NOPACS_TLS_CLIENT_KEY` | The PEM file of that certificate's private key, private to its owner. `--tls-client-key` wins. | none | every command; the command-line tests |

### Select or enable a test

| Variable | What it does | Default | Read by |
|---|---|---|---|
| `NOPACS_TEST_POSTGRES` | The address of a scratch Postgres database (`postgres://...`) the tests may make schemas in; each test that makes a tenant there gets a schema of its own (`testkit.PostgresSchema`). | unset: the Postgres tests skip | `internal/driver/postgres`, `internal/receive`, `internal/servecmd`, and the packages of `make test-postgres-packages`; `make test-postgres`, `make test-postgres-packages`, `make outside-postgres`; `scripts/check/master-postgres.sh`, `scripts/check/tenant-postgres.sh` (required) |
| `NOPACS_REQUIRE_POSTGRES` | When set to anything, a missing Postgres address is a failure instead of a skip. | unset | `internal/driver/postgres`, `internal/receive`, `internal/servecmd`; set by `make test-postgres`, `make test-postgres-packages` and by CI |
| `NOPACS_TEST_S3` | How to reach a scratch S3 server, as `http://KEY:SECRET@host:port/bucket`, with `region=NAME` and `pathstyle=0` in the query when needed. | unset: the tests against a server skip | `internal/blob/s3`, `internal/receive`, `internal/servecmd`, `internal/backup`; `make test-s3` sets it for each server; the bucket must exist (the S3 driver's tests make it) |
| `NOPACS_REQUIRE_S3` | When set to anything, a missing S3 server is a failure instead of a skip. | unset | `internal/blob/s3`, `internal/receive`, `internal/servecmd`; set by `make test-s3` and by CI |
| `NOPACS_KEEP_S3` | When set to `1`, the backup's liveness test on S3 (`TestALiveServerOnS3IsSeenByARestore`) leaves the storage's owner record and liveness record in the bucket, under the prefix it logs, so they can be read with another S3 client; whoever set it removes them. | unset: removed at the end | `internal/backup` |
| `NOPACS_TEST_SCALE` | When set, runs the scale tests (`TestScale*`, and the tests of the SQLite and Postgres drivers and the registry that work at millions of rows or 1,000 tenants); without it they skip, so a plain `go test` stays quick. | unset: they skip | `internal/receive`, `internal/driver/sqlite`, `internal/driver/postgres`, `internal/registry`; set by `make test-scale` |
| `NOPACS_WHVENV` | A Python virtual environment holding the webhook-signature verifier (the `standardwebhooks` package) that the interactive program's access scenario uses to check a test delivery's signature. | `~/nopacs-venvs/whvenv` | `make check-tui-real` (the access scenario) |
| `NOPACS_TEST_ALL_SEEDS` | When set, `TestPipelineModelAllSeeds` runs all 150 seeds of the SQLite pipeline model (minutes, without the race detector); the everyday run takes 8 seeds (6 under the race detector). | unset: it skips | `internal/driver/sqlite`; set by `make test-scale`, which CI runs |
| `NOPACS_SCALE_INSTANCES` | How many instances the catalog's scale tests make, through the tenant port, from a seed (`testkit.GenerateTenant`); they then log reception's rate into the empty and the large tenant, table and index sizes, the plan and the median and 99th percentile time of each catalog read, and the time of `VACUUM`. Ten million takes hours on SQLite and about 1.7 KB of database per instance on Postgres. No make target sets it. `TestScaleSearch` and `BenchmarkScaleCommitSeriesSearch` read it as a number of series (each of one instance, with the row a search table holds), build that tenant, and log the time of each shape of search and the write cost of a search row. | unset: they skip | `internal/driver/sqlite`, `internal/driver/postgres` (`TestScaleCatalog`, `TestScaleSearch`, `BenchmarkScaleCommitSeriesSearch`) |
| `NOPACS_SCALE_SUMMARY` | A file the catalog's scale tests append their numbers to as a Markdown table (in CI, `$GITHUB_STEP_SUMMARY`); the table is logged either way. | unset: logged only | `internal/driver/sqlite`, `internal/driver/postgres` (`TestScaleCatalog`) |
| `NOPACS_SCALE_KEEP` | When set to anything, the catalog's scale tests keep the database they made (a SQLite file in the temporary directory, a Postgres schema `scale_...`) and log where it is, so its plans can be read again with `sqlite3` or `psql`; whoever set it removes it. | unset: removed at the end | `internal/driver/sqlite`, `internal/driver/postgres` (`TestScaleCatalog`) |
| `NOPACS_SCALE` | When set, the event feed's adversarial test runs its long form (400 operations instead of 60). No make target sets it. | unset | `internal/driver/sqlite` (`TestEventFeedUnderAdversaries`) |
| `NOPACS_MEASURE` | When set, runs the measurement of the gap between the two denial paths; it is a measurement, not a check. Run it without the race detector. | unset: it skips | `internal/access` (`TestMeasureDeniedGap`) |
| `NOPACS_BLOB_SMALL_VOLUME` | A directory on a small volume (a tmpfs of a few megabytes, say) for the full-volume test of the directory storage driver. | unset: it skips | `internal/blob/dir` (`TestFullVolumeKeepsOldObject`) |
| `NOPACS_E2E` | When set, runs the real program end to end (about fifty processes). | unset: it skips | `cmd/nopacs-server` (`TestRealServerEndToEnd`); set by `make check-e2e` |
| `NOPACS_TEST_OTHER_USER` | The name of a second operating system user, for the test that the local socket refuses another user. It needs `sudo -n -u` to work without a password. | unset: it skips | `internal/server`; set by CI; `make ci` runs the test when it is set |
| `NOPACS_SQLITE3_REQUIRED` | When set to anything, a missing `sqlite3` tool is a failure instead of a skip. | unset | `internal/driver/sqlite` (kill and plan tests); set by `scripts/check/master-sqlite.sh` |
| `NOPACS_PYTHON` | The Python, with pynetdicom and pydicom, that the DICOM receiver's outside tests use, and that the held-file header test compares against pydicom's `to_json_dict` with. | `python3` on the `PATH` for the receiver's tests; unset skips the pydicom comparison of the header test | `internal/receive/dimse`, `internal/servecmd` (`TestAHeldFilesHeaderIsAnsweredByTheRealServer`), `internal/send` (`TestOutsidePynetdicom`; `make check-send`), `internal/dirimport` (`TestOutsidePydicomReadsTheImport`, which needs pydicom only), `internal/api` (`TestDICOMwebRenderedCTFrameMatchesPydicom`, which needs pydicom, NumPy and Pillow), and the JPEG XL tests of `internal/api`, `internal/send`, `internal/receive/dimse` and `internal/transcode` (`scripts/check/jxl-djxl.py`, which needs pydicom, NumPy and libjxl's `djxl` on the `PATH`), and `internal/cli` (`TestDeidentifyAtTheSource`, which needs pydicom only) |
| `NOPACS_DCMTK` | A directory holding dcmtk's programs, looked in before the `PATH` (another program of the same name may come first on it). | the `PATH` only; the test skips when dcmtk is not found | `internal/receive/dimse`, `internal/servecmd`, `internal/send` (`TestOutsideStorescp`), `internal/leaktest`; set by `make test-postgres`, `make test-s3` and `make check-send` from `DCMTK`; read by `make check-tui-real` (`scripts/check/tui-real.py`), which also takes `--dcmtk` |
| `NOPACS_FFMPEG` | A directory holding ffmpeg and ffprobe, used instead of the `PATH`: the video test makes a six-frame H.264 stream with ffmpeg and counts the frames served back with ffprobe. | the `PATH` only; the test skips when ffmpeg or ffprobe is not found | `internal/api` (`TestDICOMwebServesAVideoInItsOwnMediaType`) |
| `NOPACS_LEAKTEST_TREE` | A module root the seeded-identifier test builds the server and the command line from, in place of the checkout, for a run against a changed copy. | the checkout | `internal/leaktest` |
| `NOPACS_LEAKTEST_DUMP` | A directory that receives every surface the seeded-identifier test saw, in one file, to read what a run found. | unset: nothing is written | `internal/leaktest` |
| `NOPACS_REQUIRE_DCMTK` | When set to anything, a missing dcmtk `storescu` is a failure instead of a skip. | unset | `internal/servecmd`, `internal/send`; set by `make test-postgres`, `make test-postgres-packages`, `make test-s3` and `make check-send` |
| `NOPACS_KINDS_CORPUS` | The directory of public files the proof of each kind of imaging reads, put there by `make fetch-corpus` (each file checked against the SHA-256 in `scripts/lib/nopacs_scripts/corpus_manifest.json`). | `~/.cache/nopacs/kinds` | `scripts/tools/fetch-corpus.py`, `scripts/prove/kinds.py`; `make fetch-corpus`, `make prove-kinds` |
| `NOPACS_RECEIVE_CRASH_ONLY` | A comma-separated list of crash points to try, instead of all of them. | unset: every point | `internal/receive` (crash test) |

### Written for a script or an outside check

| Variable | What it does | Default | Read by |
|---|---|---|---|
| `NOPACS_UPGRADE_MASTER`, `NOPACS_UPGRADE_TENANT`, `NOPACS_UPGRADE_SECOND` | The addresses of the Postgres databases the upgrade check (the master's, the first tenant's and the second tenant's), and the check of a standby server (the first two), make for themselves, which they give to the programs they run (`--master-env`, `--db-env`). The check sets them; a person does not. | set by the check | `scripts/check/upgrade.py`, `scripts/check/standby.py`; `make check-upgrade`, `make check-standby` |
| `NOPACS_CHECK_JSON_DIR` | The directory the test writes each command's `--json` output into, for `scripts/check/cli-json.py`. | unset: the test skips | `internal/cli` (`TestWriteJSONOutputs`); set by `make check-json` |
| `NOPACS_CHECK_SEAL_PYTHON` | The Python, with the cryptography package, that the sealed-format check runs. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/secret` (`TestSealOpensInPython`), set by `make check-seal`; `internal/keyrotate` (`TestResealedValueOpensInPython`, a value a rotation sealed again) |
| `NOPACS_CHECK_REBUILD_PYTHON` | The Python (standard library only) that runs `scripts/prove/catalog_dump.py` on a tenant's catalog and a rebuild's shadow: the corpus archived through the real pipeline, a compare's shadow equal to the live catalog, a replace after every catalog row is removed equal to the dump before, a series a correction record deletes absent from the shadow. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/rebuild` (`TestRebuildChecksOutside`) |
| `NOPACS_CHECK_REBUILD_PSQL` | The command line of the `psql` that check reads a Postgres catalog with, split at spaces, such as `docker exec -i nopacs-test-postgres psql -U postgres`. | unset: the Postgres part skips | `internal/rebuild` (`TestRebuildChecksOutside`, Postgres part) |
| `NOPACS_CHECK_BACKUP_PYTHON` | The Python, with the cryptography package, that the backup-file check runs (`scripts/check/backup-cipher.py`: HKDF over `hmac` and `hashlib`, AES-GCM from cryptography). It opens a backup Go wrote, refuses it cut, reordered, changed and extended, and writes one Go opens. In `internal/backup` the same Python runs `scripts/prove/backup_open.py --sections` on a whole backup Go wrote (every section's SHA-256 against the footer, a changed byte refused) and `scripts/prove/catalog_dump.py` on the catalog before a backup and after its restore, which must be equal. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/secret` (`TestBackupOpensInPython`), set by `make check-backup-cipher`; `internal/backup` (`TestBackupOpensOutside`, `TestRestoreRoundTrip`) |
| `NOPACS_CHECK_RECORD_MAC_PYTHON` | The Python that the correction-record MAC check runs (`scripts/check/record-mac.py`: HKDF over `hmac` and `hashlib`). Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/core/record` (`TestRecordMACInPython`), set by `make check-record-mac` |
| `NOPACS_CHECK_WEBHOOK_PYTHON` | The Python, with the Standard Webhooks reference library (`scripts/requirements/check-webhook.txt`), that the webhook signature check runs (`scripts/check/webhook-signature.py`): the library signs a fixed delivery and must find Go's signature, and verifies with each secret alone a delivery Go signed under two (a rotation's overlap), refusing it changed. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/secret` (`TestWebhookSignatureInPython`), set by `make check-webhook-signature` |
| `NOPACS_CHECK_EDIT_PYTHON` | The Python, with pydicom, that runs `scripts/check/edit-pydicom.py` over the revisions an edit of header values wrote: each new revision read as its old one with only the edit's changes (every other element as pydicom decodes it, Pixel Data byte for byte, the transfer syntax; the character set the old one or `ISO_IR 192`), on the primary and the replica, and the old value again after an undo. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the pydicom reading is skipped, the rest of each test runs | `internal/correct` (`TestEditMakesNewRevisionsOnEveryCopy`, `TestEditPurgeRemovesTheSupersededRevisionEverywhere`); set by `make check-edit` |
| `NOPACS_CHECK_PREPARED_PYTHON` | The Python, with pydicom, that runs `scripts/check/prepared-pydicom.py`: it writes a synthetic file under the Study Instance UID minted for a study prepared without one, the real pipeline archives the file under the labels given, and pydicom reads the archived file as the one it wrote (every UID, every element, Pixel Data). Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/receive` (`TestAMintedUIDIsArchivedForPydicom`) |
| `NOPACS_CHECK_BACKUP_PSQL` | The command line of the `psql` that `catalog_dump.py` reads a restored tenant's Postgres catalog with, split at spaces, such as `docker exec -i nopacs-test-postgres psql -U postgres`. | unset: the Postgres catalog is not compared | `internal/backup` (`TestRestoreRoundTrip`, Postgres part) |
| `NOPACS_PACK_PYTHON` | The Python whose `tarfile` and `zipfile` read the download archives back. | `python3` on the PATH; the test skips when there is none | `internal/pack` |
| `NOPACS_PACK_BAGIT_PYTHON` | A Python with `bagit` (bagit-python) installed, which validates a bag extracted from a download archive (`python -m bagit --validate`, never `--fast`). | unset: the BagIt check skips | `internal/pack` |
| `NOPACS_CHECK_AUDITCHAIN_PYTHON` | The Python (standard library only) that recomputes the audit chain's entry encoding and heads with `hashlib` and has openssl verify each checkpoint's Ed25519 signature (`scripts/check/auditchain.py`). Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/core/auditchain` (`TestChainChecksInPython`), `internal/auditseal` (`TestSealChecksOutside`, on a sealed SQLite log and, with `NOPACS_TEST_POSTGRES`, a Postgres one); set by `make check-auditchain` |
| `NOPACS_CHECK_AUDITCHAIN_OPENSSL` | The openssl that verifies the checkpoints' signatures with `pkeyutl -verify -rawin`; it must be OpenSSL 3.0 or later (the macOS system LibreSSL does not take Ed25519 there). | unset: `openssl` on the `PATH` | `internal/core/auditchain` (`TestChainChecksInPython`), `internal/auditseal` (`TestSealChecksOutside`); set by `make check-auditchain` |
| `NOPACS_CHECK_AUDITCHAIN_SQLITE3` | The `sqlite3` shell that reads a sealed SQLite log's tables directly (each entry's seq, the checkpoints, the anchors) to compare with the export. | unset: `sqlite3` on the `PATH` | `internal/auditseal` (`TestSealChecksOutside`) |
| `NOPACS_CHECK_AUDITCHAIN_PSQL` | The command line of the `psql` that reads a sealed Postgres log's tables, split at spaces, such as `docker exec -i nopacs-test-postgres psql -U postgres -d nopacs_test` for a server in a container. | unset: `psql` on the `PATH` with the address of `NOPACS_TEST_POSTGRES` | `internal/auditseal` (`TestSealChecksOutside`, Postgres part) |
| `NOPACS_CHECK_AUDIT_DICOM_PYTHON` | The Python that fetches the schema of PS3.15 A.5.1.1 and checks every DICOM audit message against it, and searches the messages for original values (`scripts/check/audit-dicom.py`). Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/auditmsg` (`TestMessagesValidateAgainstTheStandard`); set by `make check-audit-dicom` |
| `NOPACS_CHECK_AUDIT_DICOM_JING` | The `jing` program (the `pyjing` of the `jingtrang` package, or a script around `java -jar jing.jar`) that validates each message against the schema. | unset: `jing` on the `PATH` | `internal/auditmsg` (`TestMessagesValidateAgainstTheStandard`) |
| `NOPACS_CHECK_AUDIT_DICOM_TRANG` | The `trang` program (`pytrang`) that converts the schema to RELAX NG XML for `xmllint`. | unset: `trang` on the `PATH` | `internal/auditmsg` (`TestMessagesValidateAgainstTheStandard`) |
| `NOPACS_CHECK_AUDIT_DICOM_XMLLINT` | The `xmllint` that validates each message against the converted schema, a second implementation beside jing. | unset: `xmllint` on the `PATH` | `internal/auditmsg` (`TestMessagesValidateAgainstTheStandard`) |
| `NOPACS_CHECK_AUDIT_DICOM_CACHE` | The directory where the schema, once fetched from the standard's site, is kept. | unset: a temporary directory, so the schema is fetched on each run | `internal/auditmsg` (`TestMessagesValidateAgainstTheStandard`) |
| `NOPACS_CHECK_AUDIT_EXPORT_PYTHON` | The Python (standard library only) that runs `scripts/prove/audit_verify.py` on what the real program exports: a server writes audit in the installation's log and a tenant's, stops (its last pass seals them) and starts again; `nopacs audit verify`, `audit export` and `audit public-key` run as processes; the tool must accept each export with that key alone and with the digest the export printed, and refuse a copy with one entry's method changed and one with that entry removed, naming its seq. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `cmd/nopacs-server` (`TestAuditExportChecksOutside`); set by `make check-audit-export` |
| `NOPACS_CHECK_AUDIT_EXPORT_OPENSSL` | The openssl the tool verifies each checkpoint's signature with; 3.0 or later (the macOS system LibreSSL does not take Ed25519). | unset: `openssl` on the `PATH` | `cmd/nopacs-server` (`TestAuditExportChecksOutside`) |
| `NOPACS_CHECK_METADATA_PYTHON` | The Python, with pydicom, that compares the Metadata service's answers with `Dataset.to_json_dict()` (`scripts/check/metadata-pydicom.py`). Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/api` (`TestMetadataEqualsPydicom`); set by `make check-metadata` |
| `NOPACS_CHECK_TRANSCODE_PYTHON` | The Python, with pynetdicom, pydicom, pylibjpeg, dicomweb-client and Pillow, that runs the outside check of lossless transcoding (`scripts/check/transcode.py`): a pynetdicom peer that takes only Explicit VR Little Endian, a sender that never transcodes, a STOW-RS peer that takes JPEG-LS lossless, dcmtk's getscu with its defaults, and dicomweb-client reading instances decoded, as stored and in a lossy syntax, with renders Pillow decodes. Set, even to nothing, it means the check was asked for and a missing interpreter fails. `NOPACS_PYDICOM_CORPUS` names the corpus. | unset: the test skips | `internal/api` (`TestTranscodedReadsWithDicomwebClient`), `internal/servecmd` (`TestTranscodingWithOutsideTools`); set by `make check-transcode` |
| `NOPACS_CHECK_MEDIA_PYTHON` | The Python, with pydicom, that runs the outside check of DICOM media (`scripts/check/media-pydicom.py`): a file-set that `download --layout media` wrote is read by pydicom's `FileSet` (every file at the place its record gives, the UID and patient of each record as its file holds them, none left out of the index, every File ID as PS3.10 8.2 allows), listed by dcmtk's `dcmdump` (and by dcm4che's `dcmdir -l` with `NOPACS_DCM4CHE`), and appended to by `dcmmkdir +A`; with `--media-syntax explicit` an archive of RLE and JPEG-LS files, converted by dcmtk's `dcmdrle` and `dcmdjpls`, ends in Explicit VR Little Endian only and `dcmmkdir -Pgp` indexes every file, while the same files as stored claim no profile and `dcmmkdir -Pgp` refuses the compressed ones. It needs dcmtk (`NOPACS_DCMTK`). The same `make check-media` imports file-sets made by `dcmmkdir` and pydicom's `dicomdirtests` (the index, and its variants without offsets, reordered, implicit, big-endian and with invalid patient records) through the `dicomdir` layout, with `NOPACS_PYDICOM_CORPUS` naming the corpus. | unset: the tests skip | `internal/cli/download` (`TestMediaSetsWithOutsideTools`, `TestExplicitMediaSetIsAcceptedByTheGeneralPurposeProfile`), `internal/dirimport` (`TestFileSetsMadeByOutsideToolsImport`); set by `make check-media` |
| `NOPACS_DCM4CHE` | The `bin` directory of dcm4che's tools (dcm4che-assembly's binary release, Java): the media check has its `dcmdir -l` list a file-set that `download --layout media` wrote and finds a record of every instance and of no other. | unset: that step of the test is left out, and says so in its log | `internal/cli/download` (`TestMediaSetsWithOutsideTools`); set by `make check-media` from `DCM4CHE`, and by the release proof |
| `NOPACS_CHECK_CATALOG_PYTHON` | The Python, with pydicom, that compares the Catalog service's answers (patients, studies, series, their counts and bytes, and the study date, series description and modality lists) with what pydicom reads of the received files (`scripts/check/catalog-pydicom.py`). Set, even to nothing, it means the check was asked for and a missing interpreter fails. `NOPACS_PYDICOM_CORPUS` adds files to the archive. | unset: the test skips | `internal/api` (`TestCatalogEqualsPydicom`); set by `make check-catalog` |
| `NOPACS_CHECK_SEARCH_PYTHON` | The Python, with pydicom, that compares what Search answers over a tenant of synthetic files (made with go-dicom, archived by reception) with a reference filter that shares nothing with the archive: pydicom reads the same files and `scripts/check/search-pydicom.py` evaluates the same conditions, written from the grammar, at each level (equality, ranges, contains, present and absent, and, or, not, has and every), with the rows, the counts and the facets. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/api` (`TestSearchEqualsPydicom`); set by `make check-search` |
| `NOPACS_CHECK_SEARCH_DICOMWEB_PYTHON` | The Python, with dicomweb-client, that makes QIDO-RS searches of studies and series against a real server process whose tenant holds synthetic files sent by dcmtk's storescu, and compares what it finds with what `nopacs search` finds for the same conditions (`scripts/check/search-dicomweb-client.py`). It runs on Postgres as well when `NOPACS_TEST_POSTGRES` is set. | unset: the test skips | `internal/servecmd` (`TestSearchWithDicomwebClient`); set by `make check-search-dicomweb` |
| `NOPACS_CHECK_RETRIEVE_ORTHANC` | The REST address of an Orthanc, with its DICOMweb plugin and no authentication, that the check of pulling studies from other nodes loads with public corpus files and synthetic ones made from them (Orthanc's own REST API stores them and says each file's study), then points three nodes of a tenant at, by C-MOVE, C-GET and DICOMweb: each must answer an echo and a STUDY query with every study and its count, and retrieve a third of the studies into de-identifying receivers, whose report must hold what Orthanc was loaded with (expected, received and the node's completed count the files loaded; archived, duplicate and quarantined adding up; each file held in quarantine missing from the catalog and no other; the archived Study Instance UID the keyed remapping, held by the catalog). It also gives the C-MOVE node a pull window that opens within two minutes: the study asked for before then must wait, with its reason, and come in once it opens. Orthanc deletes everything it holds first. It needs `NOPACS_PYDICOM_CORPUS`. | unset: the test skips | `internal/servecmd` (`TestRetrieveFromOrthanc`); set by `make check-retrieve` |
| `NOPACS_CHECK_RETRIEVE_ORTHANC_DIMSE` | That Orthanc's DICOM port on this machine, `host:port`. | `127.0.0.1:4242` | `internal/servecmd` (`TestRetrieveFromOrthanc`) |
| `NOPACS_CHECK_RETRIEVE_HOST` | The address by which that Orthanc reaches this machine, where its C-MOVE sends the files (from a container, the host's address in the container's network; `192.168.5.2` under colima). | `host.docker.internal` | `internal/servecmd` (`TestRetrieveFromOrthanc`) |
| `NOPACS_CHECK_QR_PYTHON` | The Python, with pynetdicom and pydicom, that checks a DIMSE receiver's Query/Retrieve service against a real server process: it sends the tenant public corpus files and synthetic ones made from them, unchanged, then queries them with dcmtk's findscu and with pynetdicom in both models and compares the matches and their values with a reference filter over the same files; moves a study with movescu and gets every study with pynetdicom, requiring each instance back byte for byte; and checks the refusals, a cancel, the jobs and the audit (`scripts/check/qr-scu.py`). It needs `NOPACS_PYDICOM_CORPUS` and dcmtk (`NOPACS_DCMTK`), and runs on Postgres as well when `NOPACS_TEST_POSTGRES` is set. | unset: the test skips | `internal/servecmd` (`TestQueryRetrieveWithDcmtk`); set by `make check-qr` |
| `NOPACS_CHECK_COMMIT_PYTHON` | The Python, with pynetdicom and pydicom, that checks a DIMSE receiver's Storage Commitment service against a real server process (`scripts/check/commitment-scu.py`): public corpus files stored by pynetdicom are all reported committed (event type 1) on a new association to the listed sender of the requestor's AE title; a request naming one UID never received is reported after `commitment.timeout` (set to its least, a minute) with that UID failed 0112H (event type 2); a receiver that de-identifies answers on the request's own association within its wait, naming each instance by the UID the requestor sent, after which no file of the data directory or the storage, and no line of the server's log, holds those UIDs; a caller not listed is refused its association, and a caller admitted only to store the class; every request and report has its audit entry; and at a receiver whose rules drop localizers, the archived image is committed and the localizer sent with it failed 0112H. It needs `NOPACS_PYDICOM_CORPUS`, takes about 75 seconds and as long again for the dropped one, and runs on Postgres as well when `NOPACS_TEST_POSTGRES` is set. | unset: the tests skip | `internal/servecmd` (`TestStorageCommitmentWithPynetdicom`, `TestACommitmentFailsADroppedInstance`); set by `make check-commitment` |
| `NOPACS_CHECK_PACKAGE_PYTHON` | The Python, with bagit.py, that checks download packages against tools that are not nopacs on a real server process (`scripts/check/download-package.py`): a tenant that archives a public CT study as received makes a tar, a ZIP and a BagIt bag of it, and curl (a plain fetch, a resume with `-C -`, ranges and `If-Range`), `tar`, `unzip -t`, `shasum -a 256 -c`, `bagit.py --validate` and dcmtk's `dcmdump` read what is served; a revoked package answers 410, a token that names nothing 404, a link that also carries a key or a query parameter 401, and the server's log holds no token. `scripts/check/dataset-snapshot.py` runs under the same variable: a dataset snapshot's digest found by `hashlib` and `shasum`, the snapshot unchanged after an edit and a delete, and its export a bag `bagit.py --validate` accepts with the snapshot's checksums. It needs dcmtk (`NOPACS_DCMTK`) and takes about ten seconds. | unset: the test skips | `internal/servecmd` (`TestDownloadPackagesWithOutsideTools`, `TestDatasetSnapshotsWithOutsideTools`); set by `make check-download-package` |
| `NOPACS_CHECK_STUDY_LINK_PYTHON` | The Python, with pydicom and dicomweb-client, that checks study links against tools that are not nopacs on a real server process holding two studies (`scripts/check/study-link.py`): in both forms of a link (the root whose path holds the token, and the tenant's root with the token as a bearer header) dicomweb-client reads the study, pydicom finds the pixels that were sent, and every URL of an answer stays under the root asked; with curl, each read of the other study is answered exactly as one of a study not held, a store and the API's methods are refused, only a listed origin is allowed, its preflight too, and a forged, an expired and a revoked link get one and the same answer; the server's log holds no token. It takes about seventy seconds, a minute of it the wait for a link to expire. | unset: the test skips | `internal/servecmd` (`TestStudyLinksWithOutsideTools`); set by `make check-study-link` |
| `NOPACS_CHECK_DISC_PYTHON` | The Python, with pydicom, that runs the outside check of a disc uploaded from a DICOMDIR (`scripts/check/disc-instances.py`): a disc made by dcmtk's `dcmmkdir` (nested folders, File IDs with no extension, a DICOM file the index does not name) and a disc made by `download --layout media` are read as file-sets by `nopacs upload` and uploaded whole and by a selection of one study into tenants that archive as received, and what the archive gives back holds the disc's instances by SOP Instance UID (pydicom) and SHA-256 (pydicom's script and `shasum`); the tree has as many image records as `dcmdump` reads File IDs from the index; through `nopacs mcp --folder`, as a masked key, the tree and a confirmed selection reach a tenant that de-identifies, with the disc's pixels and none of its names in the assistant's answers. It needs dcmtk (`NOPACS_DCMTK`) and takes about half a minute. | unset: the test skips | `internal/servecmd` (`TestUploadADiscWithOutsideTools`); set by `make check-disc-upload` |
| `NOPACS_CHECK_REJECTION_PYTHON` | The Python, with highdicom, pynetdicom, pydicom and dicomweb-client, that checks rejection notes (IHE IOCM) against a real server process (`scripts/check/rejections.py`): notes highdicom builds, sent by pynetdicom from a listed caller, hide what they name for each CID 7010 title (113039 also deletes the note), as DICOMweb search and retrieve and dcmtk's `findscu` then answer; a re-sent rejected instance is quarantined `was_rejected`, and archived again after a 113039 delete is purged; undo by `UndoRejection` and by a 131360 note shows every instance again, and undo after a purge is refused; a held study records `held` and hides nothing; a reference to another study or to an instance from another receiver is refused per target; a note from an unlisted caller, at a receiver with no policy, or of a title not enabled is ignored and audited refused; at a receiver that de-identifies a note's original UIDs hide the archived instances, and no original UID is then in the server's log, its audit, its rejections or any file of the data directory or the storage. It needs `NOPACS_PYDICOM_CORPUS` and dcmtk (`NOPACS_DCMTK`), takes about four minutes, and runs on Postgres as well when `NOPACS_TEST_POSTGRES` is set. | unset: the test skips | `internal/servecmd` (`TestRejectionNotesWithHighdicom`); set by `make check-rejections` |
| `NOPACS_CHECK_WORKLIST_PYTHON` | The Python, with pynetdicom and pydicom, that checks a DIMSE receiver's Modality Worklist and MPPS services against a real server process (`scripts/check/worklist-scu.py`): a synthetic worklist of ten steps made through WorklistService is queried by pynetdicom (the station filter of each caller, single value keys, the start date and time as one period, names without regard to case and a space as `^`, an empty SPS item answered whole, a step with no station, an answer in Latin-1 under `worklist.charset`, A700 past `worklist.max-matches`, C-CANCEL, a caller not listed and one admitted only to store); with `NOPACS_DCMTK` set, dcmtk's `findscu -W` asks the receiver and dcmtk's `wlmscpfs` serving the same steps as `.wl` files dcmtk's `wlistqry1` and IHE RAD-5's Patient Based and Broad queries, and both must answer the same steps; MPPS by pynetdicom (N-CREATE with and without a UID, an intermediate and a final N-SET, 0111, 0106, 0120, 0112 and 0110 with Error ID A710, a discontinued one with reason 110514); the steps follow their MPPS; one `study_completed` comes per completed MPPS once its images arrive after its final N-SET, at a receiver that archives as received and at one that de-identifies, whose original UIDs are then in no file of the data directory or the storage and no line of the server's log; every N-CREATE and N-SET has its durable audit entry and none holds a value. It needs `NOPACS_PYDICOM_CORPUS`, takes about 20 seconds, and runs on Postgres as well when `NOPACS_TEST_POSTGRES` is set. | unset: the test skips | `internal/servecmd` (`TestWorklistWithPynetdicom`); set by `make check-worklist` |
| `NOPACS_CHECK_FHIR_URL` | The base URL, `http` on loopback with its port, of a FHIR 4.0.1 server (HAPI FHIR in a container: `http://127.0.0.1:18080/fhir`) that a tenant's webhook of the format `fhir_imagingstudy` puts studies on by conditional update, on a real server process: the CT study sent by dcmtk's `storescu` through a receiver that de-identifies, in two arrivals, must leave one ImagingStudy for its archived Study Instance UID, created (`201`) then updated (`200`, version 2), with the catalog's series, modalities, counts and every instance with its SOP class, no UID the files were sent with (read by dcmtk's `dcmdump`), and no issue of severity error or fatal from the server's `$validate`. It needs dcmtk (`NOPACS_DCMTK`) and takes about 20 seconds. | unset: the test skips | `internal/servecmd` (`TestFHIRWithHAPI`); set by `make check-fhir` |
| `NOPACS_CHECK_DOWNLOAD_PYTHON` | The Python that checks the plain HTTP download of instances, from the real server's local socket after a reception through it, with curl (whole, resumed in two ranges and by `curl -C -`, a range past the end, If-Range with another tag, HEAD) and hashlib against each series' manifest as the storage holds it (`scripts/check/download-curl.py`); curl must be on the `PATH`. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the check is left out of the test | `internal/servecmd` (`TestAStudyIsArchivedThroughServe`, which needs dcmtk's `storescu`) |
| `NOPACS_CHECK_FRAMES_PYTHON` | The Python, with pydicom, that compares each file's frame table (where each frame lies in the file) with the fragments pydicom divides each frame into, the item offsets walked by the script itself, and the bytes each range names with pydicom's (`scripts/check/frames-pydicom.py`). It runs with `-I`, so the pydicom it uses is the one installed; with pydicom 3 the division is `encaps.generate_fragmented_frames` (Extended Offset Table included), with pydicom 2 `encaps.generate_pixel_data`. Set, even to nothing, it means the check was asked for and a missing interpreter fails. `NOPACS_PYDICOM_CORPUS` adds every corpus file with pixel data and two files the script builds from it. | unset: the test skips | `internal/receive/frames` (`TestTableEqualsPydicom`); set by `make check-frames` |
| `NOPACS_CHECK_DEFACE_PYTHON` | The Python, with pydicom and NumPy, that reads every copy defaced from a head series received in RLE Lossless (`scripts/check/deface-syntax-pydicom.py`): the Transfer Syntax UID of its meta information must still be RLE Lossless, and its pixels, decoded by pydicom's own RLE decoder, those of the same series received uncompressed and defaced. It runs with `-I`. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test runs without the pydicom step | `internal/receive` (`TestDefaceKeepsALosslessSeriesInItsSyntax`) |
| `NOPACS_CHECK_DEID_PYTHON` | The Python, with pydicom, that reads every file the de-identification engine's corpus test produces (`scripts/check/deid-pydicom.py`): for each pair of a public file and its de-identified result, it gathers from the original, with pydicom, the values of the attributes the test profile removes or replaces (names, identifiers, dates, UIDs, at any depth; values under 4 characters and registered UIDs skipped), and searches every element of the result for them, file meta, private elements and items included, Pixel Data excepted; it fails on any value found, on a result without Patient Identity Removed YES, and when no value was searched for. Set, even to nothing, it means the check was asked for and a missing interpreter fails. `NOPACS_PYDICOM_CORPUS` adds pydicom's files to the receiver's. A file of a pair pydicom cannot read is reported as refused and fails. | unset: the outside check is left out of the test | `internal/deid/engine` (`TestCorpusFilesAreDeidentified`; `TestValuePatternsAgreeWithPydicom`: an MRN and an accession-like number planted into each public file, de-identified by a profile with a value pattern that redacts and one that removes, and `scripts/check/deid-valuepattern.py` confirming with pydicom each redacted value and each removal and finding no matched text anywhere in the result, beside `deid-pydicom.py`; a control keeping a copy in a coded string is found by both), `internal/deid/check` (`TestAgreesWithPydicom`), `internal/receive` (`TestCorpusThroughADeidentifyingReceiver`, with `NOPACS_PYDICOM_CORPUS`: every corpus file sent through a receiver that de-identifies, and each archived file checked beside its original; `TestResultJoinsItsArchivedStudy`: `scripts/check/join-pydicom.py` reads the archived source and the result joined to its study, whose Study Instance UID and Frame of Reference UID must be the source's, whose Source Image Sequence and Referenced Series Sequence must name the source's instance and series, whose Patient ID must be the patient's label, and in which no value the application added may be left) |
| `NOPACS_CHECK_J2K_OPENJPEG` | The directory holding OpenJPEG's `opj_compress`, `opj_decompress` and `opj_dump` (2.5 or later, for HTJ2K), the outside check of the JPEG 2000 walk: over the codestreams of `internal/deid/engine/testdata/j2k`, the frames of the JPEG 2000 and HTJ2K files (with `NOPACS_PYDICOM_CORPUS`, pydicom's too) and eight codestreams `opj_compress` writes with a name in a comment (tiles and tile-parts with PLT and TLM, SOP and EPH, precincts, a progression change, an upshifted component, irreversible and lossy, no decomposition), a comment holding a name is planted in the main header and in every tile-part header; OpenJPEG must decode the planted codestream as the one received (or the check is not sound), and decode what the walk leaves to the very same samples, a PGX file a component, with `opj_dump` reading its header. With `NOPACS_CHECK_DEID_PYTHON` also set, the eight images are wrapped as DICOM files and de-identified, and `scripts/check/deid-j2k-pydicom.py` has pydicom (with pylibjpeg-openjpeg or Pillow) decode each result to the samples of its input and find no name in it; a pydicom without a JPEG 2000 decoder fails. | unset: the test skips | `internal/deid/engine` (`TestJ2KRewriteDecodesAlikeWithOpenJPEG`, `TestJ2KFreeWordsDecodeAlikeWithOpenJPEG`: a CPF and a CRG holding a name planted after SIZ, removed, and decoded alike) |
| `NOPACS_CHECK_DICOMWEB_PYTHON` | The Python, with dicomweb-client and pydicom, that checks a tenant's DICOMweb services from a client that is not nopacs' (`scripts/check/dicomweb-client.py`): it searches every study, series and instance of an archive made by reception (QIDO-RS, paging through the results), retrieves each instance as stored, its metadata, its bulk data and its first and last frame (WADO-RS), and compares each with pydicom's reading of the file received. The key reaches the script in its environment, never its command line. dicomweb-client is not in the base environment; install it into a virtual environment (`python3 -m venv`, then `pip install dicomweb-client pydicom`). Set, even to nothing, it means the check was asked for and a missing interpreter fails. `NOPACS_PYDICOM_CORPUS` adds files to the archive. | unset: the test skips | `internal/api` (`TestDICOMwebWithDicomwebClient`, and `TestDICOMwebPicturesWithDicomwebClient`, which also needs NumPy, Pillow and curl); set by `make check-dicomweb` |
| `NOPACS_CHECK_STOW_PYTHON` | The Python, with dicomweb-client and pydicom, that checks the STOW-RS receiver from a client that is not nopacs' (`scripts/check/stow-dicomweb-client.py`), in a real server process: it stores the public CT study with dicomweb-client and checks the answer (each instance with its WADO-RS Retrieve URL; an instance of another study refused 409 with A900H), then, once the reception is done, compares each archived file with the bytes sent, with hashlib against its series' manifest and as a data set with pydicom. The key reaches the script in its environment, never its command line. Install dicomweb-client into a virtual environment as for `NOPACS_CHECK_DICOMWEB_PYTHON`. Set, even to nothing, it means the check was asked for and a missing interpreter fails. | unset: the test skips | `internal/servecmd` (`TestSTOWWithDicomwebClient`); set by `make check-stow` |
| `NOPACS_DICOMWEB_KEY` | The key `scripts/check/dicomweb-client.py` sends, as `Authorization: Bearer`; given in the script's environment so it never appears on a command line. | none: the script fails without it | set by `internal/api` (`TestDICOMwebWithDicomwebClient`) and `nopacs_scripts/sections/reading_web.py` (under `scripts/lib`); read by `scripts/check/dicomweb-client.py` |
| `NOPACS_STOW_KEY` | The key `scripts/check/stow-dicomweb-client.py` stores with, given the same way. | none: the script fails without it | set by `internal/servecmd` (`TestSTOWWithDicomwebClient`) and `nopacs_scripts/sections/reading_web.py` (under `scripts/lib`); read by `scripts/check/stow-dicomweb-client.py` |
| `NOPACS_PYDICOM_CORPUS` | pydicom's `test_files` directory, from which the metadata comparison also receives implicit VR, big endian, padded, JPEG-LS and explicit big endian files, and whose files with pixel data the frame table comparison adds. | unset: only the files of `internal/receive/testdata`; the Query/Retrieve check fails | `internal/api` (`TestMetadataEqualsPydicom`, `TestCatalogEqualsPydicom`, `TestDICOMwebWithDicomwebClient`), `internal/receive/frames` (`TestTableEqualsPydicom`), `internal/receive/dimse` (`TestAnInstanceDecodedFromALossySyntaxArrivesMarkedLossy`), `internal/deid/engine` (`TestCorpusFilesAreDeidentified`), `internal/deid/check` (`TestAgreesWithPydicom`), `internal/receive` (`TestCorpusThroughADeidentifyingReceiver`), `internal/servecmd` (`TestQueryRetrieveWithDcmtk`, which needs it); set from `PYDICOM_CORPUS=` by `make check-metadata`, `make check-catalog`, `make check-dicomweb`, `make check-frames` and `make check-qr`; `make check-tui-real` passes `PYDICOM_CORPUS` to its script as `--pydicom-corpus` (the script's own variable is `PYDICOM_TEST_FILES`) |
| `NOPACS_CHECK_TENANTS` | `1` when the server under check is the real program, which makes the server check go on to tenants and receptions. | unset | `scripts/check/server.sh` sets it, `scripts/check/server.py` reads it |
| `NOPACS_CHECK_ROOT` | The directory root the real server was given as `fast`, for the reception calls of the server check. | none; required with `NOPACS_CHECK_TENANTS=1` | `scripts/check/server.sh`, `scripts/check/server.py` |
| `NOPACS_SAMPLE_DIR` | A directory the sample-writing test uses as its data directory, for a tool such as `sqlite3` to read back. | unset: the test skips | `internal/driver/sqlite`, `internal/driver/postgres`, `internal/registry`; set by `scripts/check-master-*.sh` and `scripts/check-tenant-*.sh` |
| `NOPACS_SAMPLE_SCHEMA` | The name of a Postgres schema to make for the sample-writing test (it must not exist). | unset: the test skips | `internal/driver/postgres`; set by `scripts/check/master-postgres.sh`, `scripts/check/tenant-postgres.sh` |
| `NOPACS_S3_OUTSIDE_MANIFEST` | A file the S3 driver's test writes the keys, sizes and SHA-256 of what it put into, for an outside reader to compare. | unset: the test skips | `internal/blob/s3` (`TestWriteForOutsideCheck`) |
| `NOPACS_SERVED_ANSWERS` | A file the test of refused requests writes the served method's answers into, so two builds can be compared. | unset: nothing is written | `internal/server` (`TestNotServedRefusedAsServed`) |

### The proof script

| Variable | What it does | Default | Read by |
|---|---|---|---|
| `NOPACS_PROVE_STRICT` | `1`: a check of the proof that is skipped is a failure, as in CI. | `0` | `scripts/prove/run.sh`; set to `1` by `make ci` on Linux and by CI, not by `make prove` itself |
| `NOPACS_CLOCK_OFFSET` | A fixed offset (`720h`, `400d`, `-36h`) added to the time of a server built with `-tags clock`, read once at its start; a normal build never reads it. An offset it cannot read ends the process. | unset: no offset | `internal/clock`; set by the proofs that move time |
| `NOPACS_CLOCK_FILE` | A file holding an offset for a server built with `-tags clock`, read at most every 200 ms, so a proof moves a running server's time by rewriting it; it wins over `NOPACS_CLOCK_OFFSET` once it exists. A normal build never reads it. | unset | `internal/clock`; written by `scripts/prove/clock_offset.py` |
| `NOPACS_PROVE_S3` | The address of a bucket, `http://key:secret@host:port/bucket`, on an S3 server the reading proof reads from: one more tenant is made whose storages are prefixes of that bucket, and its data is read back through the bucket. Set by `make prove-reading-s3` for each S3 server it checks; unset, the section makes no S3 tenant. | unset | `scripts/prove/13-reading-installation.sh`, `scripts/prove/run.sh`; `make prove-reading-s3` |
| `NOPACS_PROVE_S3_SECRET` | The secret key the `versions` and `room` groups of `make prove-whole` hand the command line for the S3 server they start in a container (the command line reads a storage's secret from this variable, never from an argument). Set by those groups for the commands they run; nobody sets it by hand. | unset | `scripts/lib/nopacs_scripts/wholemore.py` |
| `NOPACS_PROVE_BUILD` | `host` builds only this machine's binary, for a quicker run; the check of the static build for every target is then skipped. | `all` | `scripts/prove/run.sh` |
| `NOPACS_PROVE_ONLY` | `reading` runs the builds and the sections that read the archive (13 to 19: an installation of their own built by sending public studies with dcmtk's `storescu`, then the catalog, metadata, downloads, DICOMweb and STOW-RS, the Python client and the refusals) alone, without Docker; their tenant on Postgres is then skipped. They need dcmtk (`DCMTK=` its directory) and a `PYTHON` with `scripts/requirements/check-server.txt` and `scripts/requirements/prove-reading.txt`. | unset: every section | `scripts/prove/run.sh` |
| `NOPACS_PROVE_CRASHES` | How many times the crash check kills the server while it creates a tenant. | `24` | `scripts/prove/run.sh` |
| `NOPACS_PROVE_PG_IMAGE` | The Postgres image the proof starts, when it starts its own container. | `postgres:18` | `scripts/prove/run.sh` |
| `NOPACS_PROVE_PG_CONTAINER` | A running Postgres container (such as CI's service container) the proof uses instead of starting one. Needs `NOPACS_PROVE_PG_PORT`. | none: the proof starts and removes its own | `scripts/prove/run.sh`; set by `make ci` and by CI |
| `NOPACS_PROVE_PG_PORT` | The port of that container on `127.0.0.1`. | none | `scripts/prove/run.sh`; set by `make ci` and by CI |

### Set by a test for its own child process

A test that must kill or run a real process starts its own test binary again
with these set. Nobody sets them by hand, and the test that reads one does
nothing when it is run alone.

| Variable | What it carries | Set and read by |
|---|---|---|
| `NOPACS_CLOCK_CHILD` | Marks the clock test's own child process, which checks the offset read at start | `internal/clock` (`TestEnvAtStart`) |
| `NOPACS_BLOBTEST_FLAW` | Which promise of the storage interface a deliberately flawed driver breaks | `internal/blob/suitecheck` |
| `NOPACS_BLOB_CRASH_ROOT`, `NOPACS_BLOB_CRASH_GENERATION`, `NOPACS_BLOB_CRASH_STALL` | The root, the first generation and the stall point of the child that writes until it is killed | `internal/blob/dir` |
| `NOPACS_E2E_ARGS` | The arguments of a command the end-to-end test runs as one of the two programs | `cmd/nopacs-server` |
| `NOPACS_INTERRUPT_AT` | The durable step (`scope:kind:step`, listed in `internal/interrupt/on.go`) at which a server built with `-tags interrupt` exits with status 86, as a crash there would; a name it does not know stops it at its start. A normal build never reads it | `internal/interrupt` (`TestStopsAtStep`, `TestRefusesUnknownStep`); set by `scripts/prove/interrupt.py` for the server it starts |
| `NOPACS_TEST_CRASH_DIR` | Set only by a crash test (`testkit.Crash`, built with `-tags interrupt`) for the copy of its own test binary it starts: the directory that copy works in, so the test reopens the same stores after the copy exits at its step. Never set by hand. |
| `NOPACS_SERVECMD_BACKUP_CRASH` | The directory in which the child makes a scheduled backup and exits before it is read back | `internal/servecmd` (`TestBackupCrash`) |
| `NOPACS_HEADER_QUIET_CHILD` | Makes the child read damaged files so the test can check nothing reaches standard error | `internal/receive/header` |
| `NOPACS_INCOMING_CRASH_ROOT`, `NOPACS_INCOMING_CRASH_POINT`, `NOPACS_INCOMING_CRASH_HIT` | The area's root, the step to stop at and on which hit | `internal/receive/incoming` |
| `NOPACS_KILL_CHILD_DB` | The database the child makes changes to until it is killed | `internal/driver/sqlite` |
| `NOPACS_KILL_RECEIVED_DB` | The tenant database the child records received files into, from many receptions at once, until it is killed | `internal/driver/sqlite` (`TestKillDuringReceivedBatches`) |
| `NOPACS_MIGRATE_KILL` | The database the child migrates until it is killed | `internal/driver/sqlite`, `internal/driver/postgres` |
| `NOPACS_MIGRATE_HELPER` | Turns the test binary into one of the processes that migrate one database at once | `internal/driver/sqlite`, `internal/driver/postgres` |
| `NOPACS_OTHER_USER_DIAL` | The path of the socket the helper dials as the other user | `internal/server` |
| `NOPACS_RECEIVE_CRASH_DIR`, `NOPACS_RECEIVE_CRASH_POINT`, `NOPACS_RECEIVE_CRASH_HIT`, `NOPACS_RECEIVE_CRASH_RUN`, `NOPACS_RECEIVE_CRASH_RESEND` | The data directory, the crash point, the hit, the run and the files to send again of the pipeline's crash child | `internal/receive` |
| `NOPACS_SERVECMD_CHILD_ARGS`, `NOPACS_SERVECMD_CHILD_REAL`, `NOPACS_SERVECMD_CHILD_LIBRARY_LINE`, `NOPACS_SERVECMD_CHILD_DEFAULT_LINE` | The arguments of the command the child runs, whether it serves the real handlers, whether the DICOM library writes one warning through its global logger once serve is up, and whether a warning goes through slog's default logger then | `internal/servecmd` |
| `NOPACS_STANDIN_DELAY` | How long the stand-in server holds a listing whose page token is `wait`, as a Go duration (default `200ms`) | `internal/testkit/cmd/standin`, driven by `scripts/check/server.sh` |

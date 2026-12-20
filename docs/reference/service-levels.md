# Measured speeds and sizes

<!-- description: The NoPACs speeds and sizes that were measured, each with the machine it ran on, and a plain list of what nobody has measured yet. -->

[Documentation index](../README.md) · [Scrub coverage](../operate/scrub-coverage.md) · [Choosing a database](../operate/database.md) · [Settings](settings.md) · [Testing](../develop/testing.md)

What was measured, on which machine, and with what. **These are measurements, not
promises**: most ran on one laptop, with one tenant and nothing else to do. Your
disk, your network and your files decide your numbers. Measure your own before
you plan a large site.

"The laptop" is an Apple silicon Pro laptop: 10 cores, 32 GiB of memory, its
internal SSD, macOS. A "runner" is one of GitHub's shared Linux machines. A name
such as `BenchmarkLandToVerified` is a benchmark of the repository that you can
run again: `go test -run '^$' -bench '<name>' ./internal/...`.

## Receiving

| What | Measured | Where | With |
|---|---|---|---|
| One study arriving: from the first file to archived and verified, 200 files of 256 KiB | about 30 files a second | the laptop; SQLite, a directory storage | `make bench-gate` (`BenchmarkLandToVerified`) |
| Adding a series to the catalog of a tenant that already holds 10 million instances | SQLite: 4,575 instances a second. Postgres: 9,534 | a runner | `TestScaleCatalog` |
| Checking a tenant's quota for one file | under a microsecond; 92 to 171 microseconds at most once a second | the laptop | `BenchmarkQuotaAdmit` |

The first line is slow on purpose: each file is synced to the disk before the
sender is told "success", and macOS syncs slowly. The second measures the
database alone, with no files. Do not use one to guess the other.

## Reading and searching

| What | Measured | Where | With |
|---|---|---|---|
| The first page of a study, in a tenant of 10 million instances; 99 of 100 were faster than | SQLite 1.8 ms, Postgres 2.3 ms | a runner | `TestScaleCatalog` |
| One instance's record, the same tenant and share | under 1 ms | a runner | `TestScaleCatalog` |
| Reading files as one stream | 1.3 to 2.1 GB a second | the laptop, over its own loopback: **no network** | `BenchmarkDownload`, `BenchmarkRetrieveStudy` |
| Reading a range of a file | 3.2 to 5.0 GB a second | the same | `BenchmarkDownloadRange` |
| A page of a search in a tenant of 200,000 series | SQLite under 1 ms, Postgres about 2.5 ms | the laptop, busy with other work; Postgres in a virtual machine | `TestScaleSearch` |
| Counting what a search finds, the same tenant | SQLite 30 to 172 ms, Postgres 12 to 26 ms | the same | `TestScaleSearch` |
| Values with their counts (facets), the same tenant | SQLite 294 to 404 ms, Postgres 26 to 35 ms | the same | `TestScaleSearch` |

## Sending, snapshots, start and stop

| What | Measured | Where | With |
|---|---|---|---|
| Sending to another archive over DICOM | 142 instances a second on one association, 519 on four | the laptop, to an Orthanc server in a container on it | `make prove-sending` |
| Freezing a [dataset snapshot](../use/datasets.md) of 200,000 instances | SQLite 4.1 s, Postgres 2.3 s | the laptop, busy | `BenchmarkScaleCreateDataset` |
| Starting again with 1,000 tenants | 0.3 s until all are ready (about 20 s when they are first made) | the laptop, SQLite | `TestScaleThousandTenants` |
| Stopping, with 30 tenants | 0.5 to 1.2 s | the laptop | by hand |
| Taking over on a second host | [its own page](../operate/standby.md#the-time-it-takes) | the laptop as both hosts | `make check-standby` |
| Upgrading a catalog of 38,000 series | 0.2 s | the laptop, SQLite | by hand ([upgrading](../operate/upgrading.md)) |

## Sizes

| What | Measured |
|---|---|
| The SQLite file of a tenant with 10 million instances | 1.97 GB (`TestScaleCatalog`) |
| Connections to Postgres for 30 tenants nobody uses | [about 30](../operate/database.md) |

## Not measured

Nobody has measured these. Any number you hear for them is a guess.

- The time from a study's last file to its archiving, under a mixed load.
- How fast a scrub really reads. It reads **at most** `scrub.rate`; [the
  arithmetic](../operate/scrub-coverage.md#the-arithmetic) gives the least time.
- How fast a catalog is rebuilt, and how long a restore takes, at a real
  site's size.
- How fast a replica is filled.
- How much time de-identification and defacing add to a busy receiver.
- How long a rendered picture takes.
- Reading over a real network, and on x86 machines.
- A tenant of more than 10 million instances.
- Many tenants busy at once, or one tenant that overloads the others.
- Amazon S3 itself: the S3 checks run against two other S3 servers on one
  machine.
- Everything above on Windows.

If one of these decides your project, measure it on your own hardware first,
with [synthetic or public files](../develop/testing.md).

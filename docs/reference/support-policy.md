# What a version promises

<!-- description: What a nopacs version number promises for the API, commands, settings, events and databases, which client works with which server, and what gets fixes. -->

[Documentation index](../README.md) · [Security policy](../../SECURITY.md) · [Upgrading](../operate/upgrading.md) · [The API](../api/overview.md) · [The clients](../api/clients.md)

For people who run nopacs or build on it: what you can rely on when the version
changes, and what you cannot.

## The version number

nopacs uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html):
`MAJOR.MINOR.PATCH`. The server, the command line, the container image and the
Python and TypeScript clients are released together with one number.

**There is no stable release yet.** The versions so far are pre-releases
(`-rc.`). A pre-release, and any version 0.x, may change anything. Read the
[changelog](../../CHANGELOG.md) before each upgrade. From version 1.0.0 on, a
change that breaks something in the table below needs a new major version.

| Part | What stays the same | What holds it today |
|---|---|---|
| **The API**, package `nopacs.v1` | No method, message or field is removed or renamed; new ones are added. A change that breaks clients becomes `nopacs.v2`, beside `v1`. A client must ignore fields and values it does not know | `make proto-breaking`, on every change. Two lists of exceptions, [renamed.txt](../../api/renamed.txt) and [renamed-methods.txt](../../api/renamed-methods.txt), exist because nothing is stable yet |
| **`--json` output** | Each document has `schemaVersion`, now `2`. A change that breaks a script raises it; a new field does not | `make check-json` looks for the field. **No check finds a field that was renamed** |
| **Commands and flags** | A name in [the commands](commands.md) keeps its meaning | `make check-docs` shows every change of the list to a reviewer. No check refuses one |
| **Exit codes** | Their meaning, as `nopacs help exit-codes` prints it | Tests |
| **Settings** | A setting keeps its name and the form of its value. A default may change, and the changelog says so | `make check-docs`, as above |
| **Events and webhooks** | The events are messages of the API, so the same rule holds. New types appear: ignore those you do not know | `make proto-breaking` |
| **Log lines** | The fields and event names of [the log](log.md). The sentences are for people: do not match them | `make check-docs`, as above |
| **The assistant's tools** (MCP) | Nothing yet. An assistant reads the list of tools at each start | - |
| **Text tables and screens** | Nothing: they are for people. Use `--json` in scripts | - |
| **Go packages** | Nothing: all are under `internal` | - |

There is no fixed time yet between marking something as old and removing it.

## Your data

- **Upgrade in place.** The server brings the databases to its version when it
  starts. From v0.1.0-rc.1 to this version, `make check-upgrade` proves it.
  Skipping a release was not tested: go through each.
- **No way back by itself.** An older server refuses a newer database. Make a
  backup first ([the runbook](../operate/runbooks/09-upgrade.md)).
- **The files are yours without nopacs.** Each archived image is an ordinary DICOM
  file, in folders named by patient, study and series, with a JSON file beside
  each series. You can read them with any DICOM tool.
- **Backups.** A restore takes a backup whose databases are at a version it
  knows and brings them to its own; `nopacs-server backup verify` says whether
  it can. Only this was tested with the backup of an older release: restoring
  it with that older release's program. So keep the old programs.

## Which client works with which server

| Client and server | State |
|---|---|
| The same version | Tested on every change: `make client-python-test`, `make client-ts-test`, `make check-client-packages` |
| Different versions | **Not tested.** An older client can work with a newer server by the API's rule above, but nobody checks it. Upgrade them together |

`nopacs version` prints the version of the command line, and `nopacs-server
version` the server's. `nopacs context list --check` marks each saved server
whose version differs from the command line's.

DICOM and DICOMweb peers do not depend on the version: what the archive
supports is in the [DICOM Conformance Statement](../../CONFORMANCE.md).

## What gets fixes

Security fixes are made for the **newest release only**, until there is a stable
line. [The security policy](../../SECURITY.md) says which versions, how to report
a problem and the target times. These are targets of a small team, not a
contract.

Other bugs are fixed in the next release. There is no paid support and no
promised answer time. Report a bug as an
[issue](https://github.com/amrshadid/nopacs/issues), **with no patient data in
it**.

## Where it runs

Released programs: Linux (amd64, arm64, 386), macOS (amd64, arm64) and Windows
(amd64); the container image for Linux on amd64 and arm64. Postgres 16 and 18 are
the versions the tests run on.

SQLite is for trials and small sites. For production, use Postgres
([why](../operate/database.md)).

## Known limits

Each page says what its feature does not do, under "What is weak" or "Limits".
The ones to know before you choose nopacs:

- **One server per installation.** A second host is a
  [standby started by hand](../operate/standby.md); there is no automatic
  takeover.
- **nopacs does not encrypt images.** The disk or the bucket must.
- **De-identification has limits by kind of image**
  ([the list](deidentification-support.md)). After face removal, check a
  sample from each scanner.
- **No login with your site's accounts** (no single sign-on): access is by keys.
- **Many speeds were never measured** ([the list](service-levels.md#not-measured)).
- **No certification**, and not a cleared medical device.

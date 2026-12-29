# What a version promises

<!-- description: What a nopacs version number promises for the API, commands, settings, events and databases, which client works with which server, and what gets fixes. -->

[Documentation index](../README.md) · [Security policy](../../SECURITY.md) · [Upgrading](../operate/upgrading.md) · [The API](../api/overview.md) · [The clients](../api/clients.md)

For people who run nopacs or build on it: what you can rely on when the version
changes, and what you cannot.

## The version number

nopacs uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html):
`MAJOR.MINOR.PATCH`. The server, the command line, the container image and the
Python and TypeScript clients are released together with one number.

From **1.0.0** the versions are stable releases. A pre-release (`-rc.`) and
any version 0.x promised nothing; 1.0.0 is the first version that does. A change
that breaks something in the table below needs a new major version, and the
[changelog](../../CHANGELOG.md) says each change under *Added*, *Changed*,
*Deprecated*, *Removed* and *Fixed*.

- A release with new features raises the middle number: 1.0.0, then 1.1.0.
- A release of fixes only raises the last: 1.1.0, then 1.1.1.
- A change that breaks a promise below raises the first: 2.0.0.

## What a platform may rely on

A platform, a script or a client may rely on all of the following from 1.0.0 on,
for every 1.x release.

| Part | What stays the same | What holds it |
|---|---|---|
| **The API**, package `nopacs.v1` | No method, message, field or enum value is removed, renamed or changes its number or type; none changes what it means. New methods, new fields and new enum values are added in a minor release. A change that breaks clients becomes `nopacs.v2`, beside `v1`. A client must ignore fields and enum values it does not know | `make proto-breaking`, with buf's `FILE` rule, the strictest: it also refuses a rename, a moved type or a deleted method, which would break generated code. It compares each change with the last release, and the two lists of exceptions, [renamed.txt](../../api/renamed.txt) and [renamed-methods.txt](../../api/renamed-methods.txt), are frozen: `make check-renamed-frozen` fails when one gains a line the last release did not have |
| **HTTP routes** (DICOMweb with STOW-RS, instance downloads, the export of a search, study links, download packages) | A route keeps its path, its method, its parameters, its answer's shape and its status codes. Parameters, headers and fields may be added; a client ignores what it does not know | The route tests, and the clients' tests that drive the store, export, link and package routes against a real server |
| **Webhooks** | The headers `webhook-id`, `webhook-timestamp` and `webhook-signature`, the signature scheme (Standard Webhooks), the envelope (`type`, `timestamp`, `data.tenant`, `data.history`, `data.event`) and the JSON encoding of an event in a webhook body as [events](../api/events.md#the-json-encoding) says (the command line's `--json` output has its own row below) | The same rule as the API, since the body is the API's `Event` message |
| **Events** | An event type keeps its number, its name and the meaning of its payload's fields. New types appear in a minor release: skip those you do not know and take their cursor | `make proto-breaking` |
| **`--json` output** | Each document has `schemaVersion`, now `2`. A change that breaks a script raises it; a new field does not | `make check-json` looks for the field. **No check finds a field that was renamed** |
| **Commands and flags** | A name in [the commands](commands.md) keeps its meaning, and so does an exit code, as `nopacs help exit-codes` prints it | `make check-docs` shows every change of the list to a reviewer. No check refuses one |
| **Settings** | A setting keeps its name and the form of its value. A default may change, and the changelog says so | `make check-docs`, as above |
| **The clients** (Python, TypeScript) | Their calls, helpers and the names of their errors and reasons follow the same rule: nothing is removed or renamed within 1.x. They are released with the server, with one number | The clients' own tests, run on every change |
| **Log lines** | The fields and event names of [the log](log.md). The sentences are for people: do not match them | `make check-docs`, as above |

**Not covered.** The assistant's tools (MCP): a tool's name, its arguments and its
answer may change in any release, and an assistant reads the list of tools at
each start. A platform that must keep working calls the API. Also not covered:
the text of tables and screens, which are for people (use `--json` in scripts),
the text of an error's message (read its code and reason), and the Go packages,
all of which are under `internal`.

### Deprecation

Within `nopacs.v1` nothing is removed. A method, field or enum value that is
replaced is **marked deprecated** in the contract in a release, with the one to
use instead, and the changelog says so. It keeps working,
unchanged, for at least **one minor release** after the release that marked it,
and is removed only in the next major version (`nopacs.v2`, served beside `v1`
while `v1` is supported). The same period holds for a command, a flag, a
setting and an HTTP route's parameter. A security fix may be the one reason to
change a deprecated thing sooner, and the changelog says so.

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
| Different versions | **Not tested.** An older client can work with a newer server of the same major version by the API's rule above, but nobody checks it. Upgrade them together |

`nopacs version` prints the version of the command line, and `nopacs-server
version` the server's. `nopacs context list --check` marks each saved server
whose version differs from the command line's.

DICOM and DICOMweb peers do not depend on the version: what the archive
supports is in the [DICOM Conformance Statement](../../CONFORMANCE.md).

## What gets fixes

Security fixes are made for the **newest release**, and, once there is a newer
stable one, for a time for the stable release before it.
[The security policy](../../SECURITY.md) says which versions, how to report
a problem and the target times. These are targets of a small team, not a
contract.

When a newer stable release is out, a critical or high security fix for the
stable release before it is released as a patch of that older line: 1.0.3
after 1.1.0, for example. Such a patch never takes the names that point at
the newest release, so nothing that follows the newest moves back to it:

| Where | The newest release (1.1.2) | A patch of an older line (1.0.3) |
|---|---|---|
| Container image tags | `1.1.2`, `1.1`, `1`, `latest` | `1.0.3`, `1.0` |
| GitHub release | marked the latest | not marked the latest |
| npm | tag `latest` | tag `release-1.0` |
| PyPI | the highest version, which `pip install nopacs` takes | not taken unless asked for: `pip install "nopacs==1.0.*"` |

To stay on an older line, follow its own image tag (`1.0`), or pin the
client to it (`npm install nopacs@release-1.0`, `nopacs==1.0.*`).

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
  No long run under a mixed load has been made yet: the longest runs are the
  test suite, the proofs and the scale tests on GitHub's machines. Growth that
  shows only after hours or days of one server's life (memory, open files,
  queues) is not ruled out.
- **An assistant on the same computer as `nopacs mcp` can read that computer's
  files.** Masking binds the key, not the computer: give such an assistant no
  shell or file tool, or reach nopacs through the
  [gateway](../use/mcp.md#3-an-assistant-in-a-browser-the-gateway) from an
  assistant that runs elsewhere
  ([what masking protects](../use/mcp.md#what-masking-protects-and-what-it-does-not)).
- **No certification**, and not a cleared medical device.

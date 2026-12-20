<p align="center">
  <img src="website/public/logo.svg" alt="NoPACs logo" width="128">
</p>

<h1 align="center">NoPACs</h1>

<p align="center">
  A medical imaging archive: receive DICOM, de-identify it, keep it whole, serve it through an API with keys.
</p>

<p align="center">
  <a href="https://github.com/amrshadid/nopacs/releases"><img alt="Release" src="https://img.shields.io/github/v/release/amrshadid/nopacs?include_prereleases&sort=semver&label=release"></a>
  <a href="https://github.com/amrshadid/nopacs/actions/workflows/checks.yml?query=branch%3Adevelop"><img alt="Checks" src="https://github.com/amrshadid/nopacs/actions/workflows/checks.yml/badge.svg?branch=develop"></a>
  <a href="https://github.com/amrshadid/nopacs/actions/workflows/release.yml"><img alt="Release build" src="https://github.com/amrshadid/nopacs/actions/workflows/release.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/amrshadid/nopacs/actions/workflows/docs-site.yml"><img alt="Documentation site" src="https://github.com/amrshadid/nopacs/actions/workflows/docs-site.yml/badge.svg?branch=main"></a>
  <br>
  <a href="https://github.com/amrshadid/nopacs/pkgs/container/nopacs"><img alt="Container image" src="https://img.shields.io/badge/container-ghcr.io%2Famrshadid%2Fnopacs-2496ED?logo=docker&logoColor=white"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/amrshadid/nopacs/develop?logo=go"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/github/license/amrshadid/nopacs"></a>
  <a href="https://nopacs.shadid.dev/"><img alt="Documentation" src="https://img.shields.io/badge/docs-nopacs.shadid.dev-0A7EA4"></a>
</p>

<p align="center">
  <a href="https://nopacs.shadid.dev/">Documentation</a> ·
  <a href="docs/start/install.md">Install</a> ·
  <a href="https://github.com/amrshadid/nopacs/releases">Releases</a> ·
  <a href="CHANGELOG.md">Changelog</a> ·
  <a href="CONFORMANCE.md">DICOM Conformance</a>
</p>

NoPACs is a medical imaging archive in one Go module, built as two static
binaries: the server, `nopacs-server`, and the command line, `nopacs`. It
receives DICOM, de-identifies it, routes it to a storage, catalogs it as
patient / study / series, and serves it to other systems through an API with
keys.

It is for teams that want the images and not the DICOM plumbing: people who run
an archive for a research network, a hospital or a company, and developers who
build AI services, research platforms or viewers on top of one.

## AI assistants, with masked keys

`nopacs mcp` lets an AI assistant browse the catalog, search, look at a
series' images and, previewing each change, help run the archive. It runs
only with a **masked key**: the server answers it de-identified values alone
and refuses whatever chooses where data goes, whatever the client asks. Every
call it makes is in the audit under its key, marked masked. A test seeds
identifiers and searches every surface a masked key can reach.

![The same catalog listing twice: a plain key sees the modality and description of a study kept as received; the masked key sees withheld](docs/images/screens/masked-catalog.svg)

What the assistant reads goes to its model's vendor. Masking keeps that to
the de-identified archive; whether the vendor may see even that is your
decision. See [what an assistant sees](docs/use/ask-your-archive.md) and
[AI assistants over MCP](docs/use/mcp.md).

**Not a cleared medical device.** NoPACs has no regulatory clearance as a
medical device. A site that uses it in clinical care is responsible for its own
validation and for the regulatory obligations where it operates. This statement
is outside the license.

**Try it.** The first pre-release, v0.1.0-rc.1, is on the
[releases page](https://github.com/amrshadid/nopacs/releases). Download the two
programs for your system and check them against `SHA256SUMS`, or pull the
container image `ghcr.io/amrshadid/nopacs:0.1.0-rc.1`
([install](docs/start/install.md)); you can also build from source
([Build](#build)). Then follow
[a first archive](docs/start/first-archive.md): about ten minutes, one machine,
one synthetic test file.

**Read more.** The documentation site is
<https://nopacs.shadid.dev/>. Its machine-readable index, for AI
assistants, is <https://nopacs.shadid.dev/llms.txt>. The same pages are
in [docs/](docs/README.md).

**State: early development; v0.1.0-rc.1 is a pre-release.** A later
version upgrades its installations in place ([upgrading](docs/operate/upgrading.md)). What runs today:

- an installation made with `nopacs-server init` and served with
  `nopacs-server serve`, over TLS and a local socket;
- tenants, each with its own database on SQLite or Postgres; keys, grants and
  an audit log of every request;
- DICOM receivers per tenant, closed to callers they do not list, and a STOW-RS
  receiver for keys it lists, that archive each study to a directory or an S3
  bucket as patient / study / series, with a manifest and checksums, verified
  against what was sent; a quarantine for what cannot be archived, with its
  reason; a crash at any step loses no file a sender was told was received;
- the archive read back: a catalog of patients, studies and series, each
  instance's DICOM header as JSON, the files checked against their manifest as
  they stream, and DICOMweb (QIDO-RS, WADO-RS, STOW-RS) under
  `/tenants/<name>/dicom-web`;
- a status and a live event stream per tenant;
- de-identification by profile (a receiver de-identifies what it receives, or
  keeps it as received when told so), checked again after, with jobs that check
  or dry-run archived data against a profile;
- sending archived studies on to other systems (DIMSE and STOW-RS), importing a
  directory, corrections (delete, relabel, replace) with a record, a backup and
  restore, and moving a tenant to another installation;
- a command line and an interactive program for all of it, and generated
  clients for Python (`clients/python`) and TypeScript (`clients/typescript`);
- DICOM query and retrieve in both directions: a receiver answers C-FIND,
  C-MOVE and C-GET for viewers and workstations
  ([Query/Retrieve](docs/use/query-retrieve.md)), and a tenant queries other
  archives and pulls studies in ([pulling](docs/use/pulling.md));
- what scanners and modalities expect of an archive: Storage Commitment
  ([commitment](docs/use/commitment.md)) and a modality worklist with MPPS
  ([worklist](docs/use/worklist.md));
- telling other systems what happened: webhooks, signed, for a tenant or for
  the whole installation ([webhooks](docs/use/webhooks.md), the feed in
  [events](docs/reference/events.md)), FHIR ImagingStudy notifications
  ([FHIR](docs/use/fhir.md)), and a note when a study has settled
  ([study complete](docs/use/study-complete.md));
- getting data out: search ([searching](docs/use/searching.md)), export of the
  rows of a search ([export](docs/use/export.md)), and download links that
  need no key for a short time ([links](docs/use/links.md));
- an MCP server, `nopacs mcp`, so an AI assistant can read the archive and
  help configure it with a masked key, each change previewed first and bound
  to its preview, a person approving it through the assistant host's own
  prompt ([MCP](docs/use/mcp.md));
- face removal for head MR and CT at reception, off unless a tenant asks for
  it ([defacing](docs/use/defacing.md)).

[What proves each claim](docs/reference/evidence.md) is listed, with what
nothing has proven yet.

Until you have checked a profile on test data with `nopacs profile try`, send
only synthetic or public test data.

## Build

NoPACs needs Go 1.26 or later and nothing else: it is pure Go and builds with
`CGO_ENABLED=0` into static binaries.

```sh
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
bin/nopacs version
bin/nopacs-server version
```

`nopacs` is the command line, a client of the API that links no database or
storage driver, so it can sit on an analyst's laptop. `nopacs-server` runs the
installation and holds the commands that must touch the data directory while
the server is stopped (`init`, `serve`, `backup`, `tenant import`). Both print
the same version.

`make build VERSION=v0.1.0` builds both for every target in `bin/` with the
version stamped in. Put `bin/` on your `PATH` for the commands below.

## Run

```sh
nopacs-server init --data-dir ./data     # key file, master database; prints where the key file is
nopacs-server serve --data-dir ./data    # the server, on the local socket in ./data/run
nopacs tenant create lab1 --data-dir ./data   # a client: any other terminal
```

With no key, the `nopacs` commands reach the server on its local socket as the user that
runs it; over the network (`--listen`, `--tls-cert`, `--tls-key`, and a key on
the client) they need a key. [A first archive](docs/start/first-archive.md) goes on from here
to a first study archived and read back, [Running NoPACs](docs/operate/running.md)
to the storages, receivers and keys, and [the command line](docs/use/command-line.md)
lists every command.

## Documentation

[docs/README.md](docs/README.md) is the index. In short:

| If you | Start with |
|---|---|
| run NoPACs | [Install](docs/start/install.md), [in a container](docs/operate/containerization.md), [a first archive](docs/start/first-archive.md), [Running NoPACs](docs/operate/running.md), [the command line](docs/use/command-line.md), [settings](docs/operate/settings.md) |
| build on its API | [The API overview](docs/api/overview.md), [receiving data through the API](docs/api/reception-walkthrough.md), [reading the archive](docs/use/reading.md); the contract is in `api/proto/nopacs/v1` |
| extend the code | [Architecture](docs/develop/architecture.md), [the guides](docs/README.md#by-reader), [testing](docs/develop/testing.md), [gates and outside checks](docs/develop/gates.md) |
| connect a modality, a viewer or another archive | [the DICOM Conformance Statement](CONFORMANCE.md): the SOP classes, transfer syntaxes and statuses the server supports |

Each package's own documentation is its `doc.go` (`go doc ./internal/receive`);
the pages in `docs/` hold what no single package can say.

## Branches

`develop` is where work goes, pushed once the gates pass; `main` holds releases
and takes changes from `develop` only.

## Contributing, security and conduct

- [Contributing](CONTRIBUTING.md): the sign-off, the checks, the rules for the code.
- [Security](SECURITY.md): report a vulnerability privately, never in an issue.
- [Code of conduct](CODE_OF_CONDUCT.md).

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).

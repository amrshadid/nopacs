<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/nopacs-dark.png">
    <img src="docs/images/nopacs.png" width="470" alt="nopacs">
  </picture>
</h1>

<p align="center"><strong>A DICOM archive for imaging applications.</strong><br>
Build viewers, research pipelines and agent tools on a shared archive of studies, metadata and events.</p>

<p align="center">
  <a href="https://github.com/amrshadid/nopacs/releases"><img src="https://img.shields.io/github/v/release/amrshadid/nopacs?include_prereleases&amp;sort=semver" alt="Latest release, including prereleases"></a>
  <a href="https://github.com/amrshadid/nopacs/actions/workflows/checks.yml?query=branch%3Adevelop"><img src="https://github.com/amrshadid/nopacs/actions/workflows/checks.yml/badge.svg?branch=develop" alt="Tests and checks on develop"></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/contributions-DCO-315ba2" alt="Contributor guide and DCO sign-off"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-3c5974" alt="Apache License 2.0"></a>
</p>

<p align="center">
  <a href="https://nopacs.shadid.dev/docs/start/first-archive">First archive</a> ·
  <a href="https://nopacs.shadid.dev/docs/api/overview">API guide</a> ·
  <a href="https://nopacs.shadid.dev/docs/use/mcp">MCP guide</a> ·
  <a href="https://github.com/amrshadid/nopacs/releases/tag/v0.1.0-rc.1">Download</a>
</p>

<p align="center">
  <img src="docs/images/screens/catalog-studies.svg" width="760" alt="Terminal client listing archived studies, modalities and instance counts."><br>
  <img src="docs/images/screens/api-curl.svg" width="760" alt="Terminal showing a JSON API request and the caller's tenant grant.">
</p>

## Architecture

![Modalities send studies to nopacs. Viewers and services use DICOMweb or the application API. Assistants use MCP. The server keeps the catalog in SQLite or PostgreSQL and stores DICOM objects in a directory or S3.](docs/images/backend.drawio.png)

`nopacs-server` handles DICOM reception, de-identification profiles, storage, access grants and audit. Your application chooses how users see a study or what runs when one arrives. It uses the same public API as the `nopacs` command-line and terminal client. [Integration guide](docs/api/integration.md) · [Backend architecture](docs/develop/architecture.md)

**Release candidate · v0.1.0-rc.1.** Try it with synthetic or public test data that you can import again. This release has no guaranteed upgrade path or medical-device clearance. Read the known limits before evaluating data handling, restore, or assistant access. [Release notes](https://github.com/amrshadid/nopacs/releases/tag/v0.1.0-rc.1)

## What can you build?

| Application | What nopacs provides |
| --- | --- |
| A study browser or viewer | Search studies and series with QIDO-RS, retrieve metadata and instances with WADO-RS, and upload with STOW-RS. [DICOMweb guide](https://nopacs.shadid.dev/docs/api/dicomweb) |
| A processing pipeline | Subscribe to a signed webhook when an arrival settles. Inspect its outcome and counts before starting a job. A later arrival can add images to the same study. [Study events](https://nopacs.shadid.dev/docs/use/study-complete) · [Webhooks](https://nopacs.shadid.dev/docs/use/webhooks) |
| An archive operations tool | Use the generated Python or TypeScript client to follow jobs, inspect quarantined receptions, or export search results. Both clients install from the source checkout. [Client guide](https://nopacs.shadid.dev/docs/api/clients) |
| An assistant for the imaging team | Connect an MCP host to a masked key with a reader grant. Ask which receptions failed or which studies arrived. Operator grants also support previewing changes. Configure the host to request human approval for each change. [MCP setup and limits](https://nopacs.shadid.dev/docs/use/mcp) |

### Start a job when a study arrives

![nopacs receives a study, finishes the reception and sends a signed study_settled webhook. An application verifies the delivery, fetches study data and runs its processing code.](docs/images/study-events.drawio.png)

A configured webhook reports how an arrival ended. Verify the signature, deduplicate retries by `webhook-id`, and check the outcome before fetching images. A later series can trigger another arrival for the same study. [Webhook contract](docs/use/webhooks.md) · [Arrival semantics](docs/use/study-complete.md)

## Try a local archive

Download the server and CLI for your platform, verify both against the release checksums, and put them on your path as `nopacs-server` and `nopacs`. A container image and a pure-Go source build are also available. [Install guide](https://nopacs.shadid.dev/docs/start/install) · [Release binaries and checksums](https://github.com/amrshadid/nopacs/releases/tag/v0.1.0-rc.1)

On macOS or Linux, start in a fresh local directory. The server runs in the foreground.

```sh
nopacs-server init --data-dir ./trial
nopacs-server serve --data-dir ./trial
```

In a second terminal, open the same directory and create a tenant. A tenant is an archive with its own database and access grants.

```sh
export NOPACS_DATA_DIR="$PWD/trial"
nopacs tenant create lab1
nopacs tenant status lab1
```

The status shows an empty catalog. To see what happens when a study arrives, send the public CT fixture below.

<details>
<summary><strong>Receive one test CT and find it in the archive</strong></summary>

In the second terminal, with DCMTK's `storescu` on your path and local port 11112 free, give the tenant some storage and configure a receiver that admits the named sender from loopback.

```sh
mkdir -p "$PWD/objects"
nopacs setting set storage.directory-roots "trial=$PWD/objects"
nopacs setting set receiver.ports 11112 --tenant lab1
nopacs profile create lab1 basic --base annex-e/basic:2026d
nopacs storage create lab1 main --type dir --root trial --path main
nopacs receiver create lab1 demo --storage main --port 11112 --aet NOPACS \
  --allow-aet-from SCANNER@127.0.0.1/32 --profile basic@1 --quiet-period 5s --enabled
```

Download pydicom's public test image and send it to the receiver.

```sh
curl --fail --location --output CT_small.dcm \
  https://raw.githubusercontent.com/pydicom/pydicom/v3.0.1/src/pydicom/data/test_files/CT_small.dcm
storescu -aet SCANNER -aec NOPACS 127.0.0.1 11112 CT_small.dcm
```

After the five-second quiet period, check the reception and list the series.

```sh
nopacs reception list lab1
nopacs catalog series lab1
```

For this fixture the reception should reach `done` with one archived instance. The catalog should show one CT series. The first-archive guide also shows how to read the metadata and download the result. [First archive walkthrough](https://nopacs.shadid.dev/docs/start/first-archive)

</details>

### Make your first API call

With the local server still running, call it from the same directory. The local socket identifies the operating-system user who runs the server. Remote clients use TLS and a key.

```sh
curl --fail --unix-socket ./trial/run/nopacs.sock \
  -H 'Content-Type: application/json' -d '{}' \
  http://local/nopacs.v1.AccessService/WhoAmI
```

The response identifies the local operator and returns the server version and commit. The same contract supports gRPC, Connect, gRPC-web and JSON over HTTP. [API guide](https://nopacs.shadid.dev/docs/api/overview) · [Protobuf definitions](https://github.com/amrshadid/nopacs/tree/v0.1.0-rc.1/api/proto/nopacs/v1)

## Operating the archive

- **Receive and exchange.** Configure DICOM receivers per tenant, query and retrieve studies, send to another archive, and connect modalities using worklist, MPPS and Storage Commitment. The conformance statement lists the supported services, SOP classes and transfer syntaxes. [DICOM conformance](https://github.com/amrshadid/nopacs/blob/v0.1.0-rc.1/CONFORMANCE.md)
- **Control how studies are stored.** Use SQLite or PostgreSQL for the catalog and a directory or S3 for image files. The archive records manifests and checksums. Failed arrivals can be inspected in quarantine. [Archive concepts](https://nopacs.shadid.dev/docs/concepts/archive) · [Reception lifecycle](https://nopacs.shadid.dev/docs/use/receiving)
- **Review what leaves the system.** Configure and test a de-identification profile, scope access by tenant and role, and inspect the audit trail. Stored pixels can still contain identifying text. A masked key also leaves the assistant host's own filesystem permissions in effect. [Profiles](https://nopacs.shadid.dev/docs/use/profiles) · [Security model](https://nopacs.shadid.dev/docs/concepts/security) · [Release limitations](https://github.com/amrshadid/nopacs/releases/tag/v0.1.0-rc.1)
- **Rehearse recovery.** Follow the restore procedure on copies of storage, with the originals out of reach. A restore that reaches live storage can take over its ownership records. [Backup and restore](https://nopacs.shadid.dev/docs/operate/backup)

## Inspect the evidence

The repository includes reproducible checks that send studies with DCMTK and pynetdicom, inspect the stored files with independent tools, and exercise transfers against Orthanc. The test guide lists the programs, datasets and commands needed to repeat each check. [Test procedures](https://nopacs.shadid.dev/docs/develop/gates) · [CI runs on develop](https://github.com/amrshadid/nopacs/actions/workflows/checks.yml?query=branch%3Adevelop)

For a DICOM parser, pixel tools or network services inside your own Go program, use the library nopacs itself depends on. [go-dicom](https://github.com/amrshadid/go-dicom)

## Build from source

With Go 1.26 or later, build both binaries from the repository root.

```sh
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
bin/nopacs version
```

The documentation index includes guides for running the server, writing clients and extending the backend. A plain-text index is available for coding assistants. [Documentation](docs/README.md) · [Agent index](https://nopacs.shadid.dev/llms.txt) · [Changelog](CHANGELOG.md)

## Contributing

Development happens on `develop`. Releases land on `main`. The contributor guide covers sign-off and local checks. Please use the private reporting route for security issues. [Contributor guide](CONTRIBUTING.md) · [Code of conduct](CODE_OF_CONDUCT.md) · [Report a vulnerability](SECURITY.md)

Licensed under Apache 2.0. [License](LICENSE) · [Notices](NOTICE)

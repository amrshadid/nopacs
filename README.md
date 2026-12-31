<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/nopacs-dark.svg">
    <img src="docs/images/nopacs.svg" width="400" alt="nopacs">
  </picture>
</h1>

<p align="center"><strong>A medical imaging archive for viewers, pipelines and AI assistants.</strong><br>
Receive DICOM, de-identify it, keep it whole and serve it through one API with keys.</p>

<p align="center">
  <a href="https://github.com/amrshadid/nopacs/releases"><img src="https://img.shields.io/github/v/release/amrshadid/nopacs?sort=semver" alt="Latest stable release"></a>
  <a href="https://github.com/amrshadid/nopacs/actions/workflows/checks.yml?query=branch%3Adevelop"><img src="https://github.com/amrshadid/nopacs/actions/workflows/checks.yml/badge.svg?branch=develop" alt="Tests and checks on develop"></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/contributions-DCO-315ba2" alt="Contributor guide and DCO sign-off"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-3c5974" alt="Apache License 2.0"></a>
</p>

<p align="center">
  <a href="https://nopacs.shadid.dev/docs/start/first-archive">First archive</a> ·
  <a href="https://nopacs.shadid.dev/docs/api/overview">API guide</a> ·
  <a href="https://nopacs.shadid.dev/docs/use/mcp">MCP guide</a> ·
  <a href="https://github.com/amrshadid/nopacs/releases/tag/v1.2.0">Download</a> ·
  <a href="CONFORMANCE.md">DICOM conformance</a>
</p>

**Who it is for.** nopacs is the imaging core of research and clinical platforms: AI services, research data platforms, long-term archives and viewers build on its API instead of handling DICOM themselves.

**Not a cleared medical device.** nopacs has no regulatory clearance as a medical device. A site that uses it in clinical care is responsible for its own validation and for the regulatory obligations where it operates. This statement is outside the license.

<p align="center">
  <img src="docs/images/screens/catalog-studies.svg" width="760" alt="Terminal client listing archived studies, modalities and instance counts."><br>
  <img src="docs/images/screens/api-curl.svg" width="760" alt="Terminal showing a JSON API request and the caller's tenant grant.">
</p>

## Architecture

```mermaid
%%{init: {"look": "classic", "flowchart": {"wrappingWidth": 900, "nodeSpacing": 40, "rankSpacing": 42}}}%%
flowchart TB
  scan("<b>Modalities & archives</b><br>C-STORE or STOW-RS"):::outside
  apps("<b>Viewers & services</b><br>DICOMweb or application API"):::outside
  agent("<b>AI assistants</b><br>MCP via the nopacs client"):::outside
  server("<b>nopacs server</b><br>DICOM reception, tenant access, catalog queries and events"):::core
  db("<b>Tenant catalog</b><br>SQLite or PostgreSQL"):::store
  gap(( )):::hidden
  objects("<b>DICOM objects</b><br>Directory or S3 storage"):::store
  scan -->|images in| server
  apps <-->|queries · answers| server
  agent <-->|questions · answers| server
  server <-->|records| db
  server ~~~ gap
  server <-->|files| objects
  classDef outside fill:#4a7a5f,stroke:#7fae92,color:#ffffff
  classDef core fill:#2f5a44,stroke:#7fae92,color:#ffffff
  classDef store fill:#566b60,stroke:#93a89b,color:#ffffff
  classDef hidden fill:none,stroke:none
  linkStyle 0,1,2,3,5 stroke:#7fae92,stroke-width:2px
```

`nopacs-server` handles DICOM reception, de-identification profiles, storage, access grants and audit. Your application chooses how users see a study or what runs when one arrives. It uses the same public API as the `nopacs` command-line and terminal client. [Integration guide](docs/api/integration.md) · [Backend architecture](docs/develop/architecture.md)

**Stable release · v1.2.0.** Installations made by v1.0.0, and by the pre-releases from v0.1.0-rc.1 on, are upgraded in place when the new server starts on them; make a backup first ([upgrading](docs/operate/upgrading.md)). Until you have checked a profile on test data with `nopacs profile try`, send only synthetic or public test data. Read the known limits before evaluating data handling, restore, or assistant access. [Release notes](https://github.com/amrshadid/nopacs/releases/tag/v1.2.0)

## AI assistants, with masked keys

`nopacs mcp` lets an AI assistant browse the catalog, search, look at a series' images and, previewing each change, help run the archive. It runs only with a **masked key**: the server answers it de-identified values alone and refuses whatever chooses where data goes, whatever the client asks. Every call it makes is in the audit under its key, marked masked. A test seeds identifiers and searches every surface a masked key can reach.

![The same catalog listing twice: a plain key sees the modality and description of a study kept as received; the masked key sees withheld](docs/images/screens/masked-catalog.svg)

What the assistant reads goes to its model's vendor. Masking keeps that to the de-identified archive; whether the vendor may see even that is your decision. [What an assistant sees](docs/use/ask-your-archive.md) · [AI assistants over MCP](docs/use/mcp.md)

## What can you build?

| Application | What nopacs provides |
| --- | --- |
| A study browser or viewer | Search studies and series with QIDO-RS, retrieve metadata and instances with WADO-RS, and upload with STOW-RS. [DICOMweb guide](https://nopacs.shadid.dev/docs/api/dicomweb) |
| A processing pipeline | Subscribe to a signed webhook when an arrival settles. Inspect its outcome and counts before starting a job. A later arrival can add images to the same study. [Study events](https://nopacs.shadid.dev/docs/use/study-complete) · [Webhooks](https://nopacs.shadid.dev/docs/use/webhooks) |
| An archive operations tool | Use the generated Python or TypeScript client to follow jobs, inspect quarantined receptions, or export search results. Both clients install from the source checkout. [Client guide](https://nopacs.shadid.dev/docs/api/clients) |
| An assistant for the imaging team | Connect an MCP host to a masked key with a reader grant. Ask which receptions failed or which studies arrived. Operator grants also support previewing changes. Configure the host to request human approval for each change. [MCP setup and limits](https://nopacs.shadid.dev/docs/use/mcp) |

### Start a job when a study arrives

```mermaid
block-beta
  columns 6
  receive("<b>Receive a study</b><br>nopacs tracks the arrival") s1[" "] settle("<b>Finish reception</b><br>Record outcome and counts") s2[" "] notify("<b>Emit study_settled</b><br>Deliver a signed webhook") s5[" "]
  space:6
  run("<b>Process the arrival</b><br>Run your application code") s3[" "] fetch("<b>Fetch study data</b><br>Read through the archive API") s4[" "] handle("<b>Webhook handler</b><br>Verify signature and outcome") s6[" "]
  receive --> settle
  settle --> notify
  notify --> handle
  handle --> fetch
  fetch --> run
  classDef core fill:#2f5a44,stroke:#7fae92,color:#ffffff
  classDef outside fill:#4a7a5f,stroke:#7fae92,color:#ffffff
  classDef hidden fill:none,stroke:none
  class receive,settle,notify core
  class handle,fetch,run outside
  class s1,s2,s3,s4,s5,s6 hidden
```

A configured webhook reports how an arrival ended. Verify the signature, deduplicate retries by `webhook-id`, and check the outcome before fetching images. A later series can trigger another arrival for the same study. [Webhook contract](docs/use/webhooks.md) · [Arrival semantics](docs/use/study-complete.md)

## Try a local archive

Download the server and CLI for your platform, verify both against the release checksums, and put them on your path as `nopacs-server` and `nopacs`. A container image and a pure-Go source build are also available. [Install guide](https://nopacs.shadid.dev/docs/start/install) · [Release binaries and checksums](https://github.com/amrshadid/nopacs/releases/tag/v1.2.0)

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

The response identifies the local operator and returns the server version and commit. The same contract supports gRPC, Connect, gRPC-web and JSON over HTTP. [API guide](https://nopacs.shadid.dev/docs/api/overview) · [Protobuf definitions](api/proto/nopacs/v1)

## Operating the archive

- **Receive and exchange.** Configure DICOM receivers per tenant, query and retrieve studies, send to another archive, and connect modalities using worklist, MPPS and Storage Commitment. The conformance statement lists the supported services, SOP classes and transfer syntaxes. [DICOM conformance](CONFORMANCE.md)
- **Control how studies are stored.** Use SQLite or PostgreSQL for the catalog and a directory or S3 for image files. The archive records manifests and checksums. Failed arrivals can be inspected in quarantine. [Archive concepts](https://nopacs.shadid.dev/docs/concepts/archive) · [Reception lifecycle](https://nopacs.shadid.dev/docs/use/receiving)
- **Review what leaves the system.** Configure and test a de-identification profile, scope access by tenant and role, and inspect the audit trail. Stored pixels can still contain identifying text. A masked key also leaves the assistant host's own filesystem permissions in effect. [Profiles](https://nopacs.shadid.dev/docs/use/profiles) · [Security model](https://nopacs.shadid.dev/docs/concepts/security) · [Release limitations](https://github.com/amrshadid/nopacs/releases/tag/v1.2.0)
- **Remove faces.** Head MR and CT can lose the face and ears at reception, off unless a tenant asks for it. [Face removal](docs/use/defacing.md)
- **Rehearse recovery.** Follow the restore procedure on copies of storage, with the originals out of reach. A restore that reaches live storage can take over its ownership records. [Backup and restore](https://nopacs.shadid.dev/docs/operate/backup)

## Inspect the evidence

The repository includes reproducible checks that send studies with DCMTK and pynetdicom, inspect the stored files with independent tools, and exercise transfers against Orthanc. The test guide lists the programs, datasets and commands needed to repeat each check. [What proves each claim](docs/reference/evidence.md), with what nothing has proven yet · [Test procedures](https://nopacs.shadid.dev/docs/develop/gates) · [CI runs on develop](https://github.com/amrshadid/nopacs/actions/workflows/checks.yml?query=branch%3Adevelop)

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

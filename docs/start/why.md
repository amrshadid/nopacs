# Why nopacs, and what you build on it

<!-- description: Why nopacs exists and what you can build on it: AI services, research platforms, long-term archives and viewers, without handling DICOM yourself. -->

[Documentation index](../README.md) · [Install](install.md) · [Your first archive](first-archive.md) · [The API](../api/overview.md) · [By role](../use/by-role.md)

Most teams that work with medical images do not want to work with DICOM. They
want the images: to train a model, to run an algorithm on each new scan, to show
a study in a viewer, to share a de-identified set with a partner. Before any of
that, someone has to receive files from scanners and other archives, tell good
files from broken ones, remove the identifying values, keep the files safe and
checked, find them again by patient, study and series, and hand them out only to
the people and programs allowed to see them. That work is the same in every
project, it is easy to get subtly wrong, and a mistake leaks a patient's name or
loses a scan.

nopacs does that work once, as a core other systems are built on. It is a
medical imaging archive: a server, `nopacs-server`, and a command line,
`nopacs`, both single programs with nothing else to install. It receives DICOM,
de-identifies it, routes it to a storage (a directory or an S3 bucket), catalogs
it as patient / study / series, keeps it whole, and serves it through an API
with keys. A platform built on it talks to an API and receives events; it never
parses a DICOM file unless it wants to.

**Who it is for.** nopacs is the imaging core of research and clinical platforms:
AI services, research data platforms, long-term archives and viewers build on
its API instead of handling DICOM themselves.

**Not a cleared medical device.** nopacs has no regulatory clearance as a medical
device. A site that uses it in clinical care is responsible for its own
validation and for the regulatory obligations where it operates.

## What it takes off your hands

| You would otherwise write | nopacs gives you |
|---|---|
| A DICOM listener that scanners and other archives send to | [Receivers](../use/receiving.md) (DICOM and STOW-RS), closed to callers they do not list |
| Code that decides when a study has finished arriving | The [`study_settled` event](../use/study-complete.md), once for each arrival |
| Removal of names, IDs, dates and burned-in text | [De-identification by profile](../concepts/deidentification.md), checked after; a file that fails is quarantined, never archived as it is |
| A folder layout, checksums and a database of what is where | Storages and a [catalog](../concepts/archive.md) of patients, studies and series, each file checked against its manifest when it is read |
| Search by modality, date, description | [Search](../use/searching.md) over the values the files hold |
| Logins, permissions and an audit trail | [Keys, grants and an audit log](../concepts/security.md) of every request |
| A way to send studies on, or pull them from another archive | [Senders](../use/sending.md), [query/retrieve](../use/query-retrieve.md) and [pulling](../use/pulling.md) |
| Retention, deletion with a record, and legal holds | [Retention and holds](../use/retention.md), [corrections](../use/correcting.md) |

## How a platform plugs in

A platform is given a key, and its grants decide how far it reaches: reading one
tenant, managing one, or making a tenant for each of its customers
([integration models](../api/integration.md)). Five doors, all with the same
keys and permissions:

- **The API**, over gRPC, Connect or plain JSON over HTTP, with clients for
  [Python and TypeScript](../api/clients.md) generated from the contract
  ([overview](../api/overview.md), [every method](../reference/api.md)).
- **DICOMweb** ([QIDO-RS, WADO-RS, STOW-RS](../api/dicomweb.md)), so viewers and
  tools that already speak it work without changes.
- **[Webhooks](../use/webhooks.md)** that push events to your service as they
  happen, and a [FHIR ImagingStudy](../use/fhir.md) for each completed study.
- **The command line and its terminal program**, for people and scripts
  ([command line](../use/command-line.md), [from another machine](remote-cli.md)).
- **[MCP](../use/mcp.md)**, so an AI assistant can read the archive and help run
  it, previewing each change first.

## Patient data stays out of AI services

An AI assistant driven by an outside model sends whatever it reads to its vendor.
So `nopacs mcp` runs only with a **masked key**, and the server, not the client,
enforces what such a key sees: it is never answered a value outside its
de-identified form. Names, patient IDs and UIDs as received, a quarantined file's
header, the values of a study archived without de-identification: all are
refused or left empty and marked "withheld", and a search cannot find them by
guessing. A masked key also cannot choose where data goes (no send jobs, no new
destinations) or let identified data into the archive; a person does that. Any
outside service, not only an assistant, can be given a masked key
([masked keys](../concepts/security.md#keys-for-ai-agents-masked-keys)).

## Ideas of what to build on it

**A medical AI company's backbone.** A company that runs machine-learning
pipelines on each patient's studies and returns reports and outcomes spends its
effort on the models and the clinical value, not on DICOM. Each customer site
or project is a tenant; each new study arrives, is de-identified and checked,
and triggers the pipeline through an event; the results go back into the
archive beside the images; and every read is audited for the customer's
compliance team. The parts it relies on are tested against outside tools
(dcmtk, pydicom, Orthanc, real S3 servers, Postgres) on every change.

**A central archive for the long term.** One archive for a group of sites or a
research network, kept for years: replica storages that hold byte-identical
copies and serve reads when the primary fails
([replicas](../operate/replicas.md)), a cold tier with recall, a scrub that
re-reads every file against its checksum ([scrub coverage](../operate/scrub-coverage.md)),
retention and legal holds, backups while it runs ([backup](../operate/backup.md)),
and Postgres for the catalog, with whatever availability your Postgres has. A
restart loses nothing: a reception in progress, a job and an event not yet
delivered are kept in the database. One limit to plan around: the server runs as
one process per installation, so it is kept up by restarting it (systemd,
Kubernetes) rather than by several servers at once.

**A medical AI service.** A model that runs on every new CT, for example. The
service holds a key with the reader role on one tenant (a masked key if it sends
anything to an outside model), and a webhook tells it of each `study_settled`. It reads the series it wants through DICOMweb or the
Python client, which arrive already de-identified by the receiver's profile and
checked against their checksums. It runs the model, and can send its result
back as DICOM (a segmentation or a structured report) to a STOW-RS receiver, so
the result is archived, cataloged and searchable beside the images. The service
contains no DICOM networking, no de-identification and no storage code.

**A research data platform.** Each study or lab is a tenant with its own
database and storage. Data from hospitals arrives at a receiver that
de-identifies it with the project's profile; researchers search the catalog and
export cohorts; every read is in the audit log, so you can show who saw what.

**A training-set builder.** Search by modality, body part and date, then
export the matching series to a bucket for training, with the same
de-identification applied everywhere and a record of what went into each set.

**A teaching file or a viewer's back end.** A web viewer that speaks DICOMweb
reads studies directly; keys with the reader role keep it read-only.

**A gateway between sites.** Receive from one archive, de-identify, and forward
to another with senders and routing rules; or query and retrieve from a
hospital's PACS on demand.

**A quality or completeness check.** Listen for events, compare what arrived
with what was expected (a worklist, a protocol), and flag gaps in your own
system.

## Where to go next

- [Install](install.md), then [your first archive](first-archive.md).
- [Who does what](../use/by-role.md): administrator, operator, writer, reader.
- [The API](../api/overview.md) and [the clients](../api/clients.md), for a
  platform built on it.
- [The architecture](../develop/architecture.md), for how it works inside.

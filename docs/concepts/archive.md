# What an archive is made of

<!-- description: The words NoPACs uses: installation, tenant, patient, study, series, instance, storage, receiver, sender, key and grant, and how they fit together. -->

[Documentation index](../README.md) · [The lifecycle of a file](lifecycle.md) · [The security model](security.md) · [A first archive](../start/first-archive.md)

This page is for everyone who uses NoPACs, and defines its words: how the
things they name fit together. They are used the same way on every page, in the
commands and in the API.

```mermaid
flowchart TD
    inst["Installation<br/>one server, one data directory,<br/>one master database"]
    inst --> t1["Tenant lab1"]
    inst --> t2["Tenant lab2"]
    t1 --> subj["Patient pat-...<br/>a person or animal, by a label"]
    subj --> sess["Study stu-...<br/>one Study Instance UID"]
    sess --> series["Series ser-...<br/>a series of images"]
    series --> inst1["Instances<br/>one DICOM file each"]
    t1 -.-> store["Storages<br/>a directory or an S3 bucket"]
    t1 -.-> recv["Receivers<br/>DICOM, STOW-RS, or an import"]
    t1 -.-> send["Senders<br/>to a PACS or a DICOMweb service"]
```

## Installation

One running server and everything it keeps: its **data directory** (the key file,
the master database, the incoming area, and a database for each tenant that is in
SQLite), and the **master database**, which holds the tenants, the keys, the grants,
the installation's settings and its audit log. You make one with
`nopacs-server init` and run it with `nopacs-server serve`. One server runs
on a data directory; a second is refused.

The *installation key file* seals every secret the installation keeps (a tenant
database's password, a storage's credential), and the audit log's signatures are
derived from it. Losing it loses them all.

## Tenant

An independent archive inside an installation: its own database, its own storages,
receivers and senders, its own profiles, quarantine and audit log, and its own
settings where a setting may differ. What one tenant does never reads or changes
another's, and a key is granted a role on each tenant separately. Use a tenant for
each group of data that must be kept apart: a study, a lab, a site.

There is no level between an installation and a tenant, and none between a tenant
and a patient: no "project".

The installation decides where a tenant's data and receivers may be (which
directories, which S3 endpoints, which ports); the tenant then uses what it was
allotted. See [the settings](../reference/settings.md).

## Patient, study and series

The archive names what it holds in three levels, which follow DICOM's
patient, study and series:

| Archive | DICOM | Label looks like |
|---|---|---|
| **Patient** | a person or animal, by a label | `pat-u7ltdkd4c3hufknf` |
| **Study** | a study of that patient | `stu-t3n2ga37btqrofyp` |
| **Series** | a series of that study | `ser-btwc2xplkk5jrokz` |

Below a series are its *instances*: one DICOM file each, named by its SOP Instance
UID.

The labels are made by the receiver's **naming rule** when a study arrives. The
default rule uses a keyed hash of the identifiers, so a label carries nothing the
sender wrote and the same patient gets the same label whenever it arrives. A rule
can instead build a label from a value in the file, or from a path (for an import);
a rule that would put a patient's identifier into a label unhashed is refused on a
receiver that de-identifies. A label can be changed later with
`nopacs correction relabel`, a study filed under another patient with
`nopacs correction move`, and a patient merged into another with
`nopacs correction merge` ([correcting](../use/correcting.md)).

### Stable ids

A label can change, so every patient, study and series also has an **id**, given
when it is first cataloged and never changed:

| Level | Id looks like |
|---|---|
| Patient | `pat_7k2qx4m9a3hd5w6e` |
| Study | `stu_t3n2ga37btqrofyp` |
| Series | `ser_4fh2k7x9q3m5w8ze` |

An id is a kind prefix and 16 random characters (a-z and 2-7). It is never made
from a label, a UID or any value in the files, so it tells nothing about the data
and every key sees it, a masked key included. It is what a platform built on the
archive should keep as its reference:

- A relabel, a move and an edit keep it. A series or study moved to another
  patient keeps its own id and takes the other patient's id as its `patient_id`.
- A merge keeps the surviving patient's id. The merged patient's id then answers
  not found with the reason `MERGED` and the id of the patient that holds its data
  now (`into_id`), to anyone who may read the tenant; an undo makes it answer again.
- A delete hides the id with its data (not found); an undo brings it back.
- Each series' metadata file on the storage holds its id and its study's and
  patient's, so a rebuild of the catalog from the storage gives every row its id
  again.

Every answer that names a row gives the ids beside the labels: the catalog,
searches, exports, events and webhooks. Every request that names a row takes
either the labels or the id, never both: `id` (or `patient_id`, `study_id`,
`to_patient_id`, `into_patient_id`) in the API, and the id in place of
`<patient>/<study>/<series>` on the command line (`nopacs series show lab1
ser_4fh2k7x9q3m5w8ze`). A label never has an id's shape: a naming rule, a
relabel or an import that would make one is refused as invalid, so a text of
that shape always means the id. An old label still gives a reader no pointer to the new
one; the id is how a platform follows data through corrections.

## Storage, receiver, sender

- A **storage** is a place bytes live: a directory (a local disk or a mount) or an S3
  bucket. Each series is kept whole in one storage, with a manifest of every file's
  SHA-256, and what is read back is checked against it.
- A **receiver** accepts data into a tenant: a DICOM listener (DIMSE) on a port, a
  STOW-RS endpoint for callers that hold a listed key, or an *import* of a
  directory the server can read. It admits only the callers it lists. See
  [receiving](../use/receiving.md) and [importing](../use/importing.md).
- A **sender** sends archived data from a tenant to one named destination, a PACS
  or a DICOMweb service. See [sending](../use/sending.md).

## Key and grant

A **key** is a secret an API caller presents, with an id, an expiry and the name of
the person or system that holds it. A **grant** gives a key a **role** on one tenant
or on the installation. A key with no grant on a tenant is refused there. See
[the security model](security.md).

## What is not here

NoPACs does not keep a viewer, a worklist or a report. It stores, de-identifies,
catalogs, serves and sends. Replication goes to storages of the same installation only, never
to another installation ([replicas](../operate/replicas.md)).

# nopacs DICOM Conformance Statement

<!-- description: The DICOM Conformance Statement of the nopacs server: the services, SOP classes, transfer syntaxes and character sets it supports. -->

| | |
|---|---|
| Product name | nopacs: the server `nopacs-server` |
| Product version | 1.2.0; a build says which it is with `nopacs-server version` (the version and the commit it was built from) |
| Date of this statement | 2026-12-31 |
| Document version | 1.2 |

[Documentation index](docs/README.md) · [Query/Retrieve](docs/use/query-retrieve.md) · [Storage commitment](docs/use/commitment.md) · [Worklist and MPPS](docs/use/worklist.md) · [Pulling from other archives](docs/use/pulling.md) · [Sending data on](docs/use/sending.md) · [DICOMweb](docs/api/dicomweb.md)

This is the DICOM Conformance Statement of nopacs, in the layout of PS3.2
Annex A, its sections numbered as there (Annex A is now retired; the
current template is Annex N). It says what the server does on the
network and with what it receives.

## 1 Overview

nopacs is a medical imaging archive. Each **tenant** (an archive of its own
inside one installation) has **receivers**, which take DICOM in, and
**senders**, which send it out. A DIMSE receiver is one Application Entity with
its own AE title, on a port of its own or one it shares with other receivers of
the tenant. It always stores and answers Verification; a person
may also turn on, for the callers they list, Query/Retrieve, Storage
Commitment, and the Modality Worklist with MPPS. Every receiver either
de-identifies each file before it is stored, or (only where an admin allows it)
archives it as received.

**Table 1-1. Network services**

| SOP class | UID | User of service (SCU) | Provider of service (SCP) |
|---|---|---|---|
| Verification | 1.2.840.10008.1.1 | yes | yes |
| Storage SOP classes (194, [Table 4.2-2](#storage-sop-classes)) | | yes | yes |
| Patient Root Query/Retrieve, FIND | 1.2.840.10008.5.1.4.1.2.1.1 | yes | yes |
| Patient Root Query/Retrieve, MOVE | 1.2.840.10008.5.1.4.1.2.1.2 | no | yes |
| Patient Root Query/Retrieve, GET | 1.2.840.10008.5.1.4.1.2.1.3 | no | yes |
| Study Root Query/Retrieve, FIND | 1.2.840.10008.5.1.4.1.2.2.1 | yes | yes |
| Study Root Query/Retrieve, MOVE | 1.2.840.10008.5.1.4.1.2.2.2 | yes | yes |
| Study Root Query/Retrieve, GET | 1.2.840.10008.5.1.4.1.2.2.3 | yes | yes |
| Storage Commitment Push Model | 1.2.840.10008.1.20.1 | no | yes |
| Modality Worklist Information Model, FIND | 1.2.840.10008.5.1.4.31 | no | yes |
| Modality Performed Procedure Step | 1.2.840.10008.3.1.2.3.3 | no | yes |

The SCU roles are those of the server's own outbound work: sending to a peer
(Storage, Verification), the C-MOVE sub-operations of a retrieve it answers,
and asking another archive, a *node*, for studies (FIND, MOVE, GET,
Verification). Patient/Study Only Query/Retrieve, which the standard retired,
is never negotiated.

**Table 1-2. Media services:** none ([section 5](#5-media-interchange)).

DICOMweb (QIDO-RS, WADO-RS, WADO-URI and STOW-RS, PS3.18) is described in
[4.5](#45-dicomweb-services).

## 2 Table of contents

- [1 Overview](#1-overview)
- [3 Introduction](#3-introduction): [revision history](#31-revision-history), [audience](#32-audience), [remarks](#33-remarks) (with what is [not supported](#331-not-supported) and the [known limits](#332-known-limits)), [terms and definitions](#34-terms-and-definitions), [basics of DICOM communication](#35-basics-of-dicom-communication), [abbreviations](#36-abbreviations), [references](#37-references)
- [4 Networking](#4-networking)
  - [4.1 Implementation model](#41-implementation-model)
  - [4.2 AE specifications](#42-ae-specifications): [Receiver AE](#421-receiver-ae), [Sender AE](#422-sender-ae), [C-MOVE sub-operation SCU AE](#423-c-move-sub-operation-scu-ae), [Commitment report SCU AE](#424-commitment-report-scu-ae), [Node Query/Retrieve SCU AE](#425-node-queryretrieve-scu-ae)
  - [4.3 Network interfaces](#43-network-interfaces)
  - [4.4 Configuration](#44-configuration)
  - [4.5 DICOMweb services](#45-dicomweb-services)
- [5 Media interchange](#5-media-interchange)
- [6 Support of character sets](#6-support-of-character-sets)
- [7 Security](#7-security)
- [8 Annexes](#8-annexes)

## 3 Introduction

### 3.1 Revision history

| Document version | Date | Product version | Description |
|---|---|---|---|
| 1.0 | 2026-12-24 | 1.0.0 | The statement of the first stable release: Verification, Storage, Query/Retrieve, Storage Commitment, Modality Worklist and MPPS, as SCP and SCU, checked against a running server. A later release that changes what this statement says adds a row |
| 1.1 | 2026-12-29 | 1.1.0 | WADO-URI (PS3.18 9); JPEG XL Lossless and JPEG XL checked end to end, with frames of an instance stored uncompressed encoded in a compressed type on request; a C-MOVE converts only into the uncompressed syntaxes |
| 1.2 | 2026-12-31 | 1.2.0 | A receiver's rules may drop files: C-STORE answers them 0000, Storage Commitment reports them 0112, STOW-RS answers them D001H, a code defined here |

A test of the repository (`internal/receive/dimse/conformance_test.go`) reads
the tables of Storage SOP classes, of transfer syntaxes and of DIMSE statuses
below and fails when one differs from what the code accepts and answers; a
change to one of them changes the date above and adds a row here.

### 3.2 Audience

People who connect modalities, viewers, workstations and other archives to
nopacs, and who need to know what it accepts, answers and sends before they
do: integrators, site administrators and developers. A reader is assumed to
know the DICOM Standard's terms (PS3.2, PS3.4, PS3.7, PS3.8).

### 3.3 Remarks

This statement is written by hand from the code; where a claim concerns the
network it was checked with dcmtk (`echoscu`, `findscu`, `movescu`, `getscu`,
`storescu`, `storescp`) and pynetdicom against a running server. All DICOM
bytes are read, written, sent and received through the go-dicom library;
nopacs parses no PDU and encodes no data set with code of its own.

A statement alone does not promise that two products work together; testing
the connection with the product at the other end does.

#### 3.3.1 Not supported

- Sequence matching in C-FIND; time zone adjustment, the enhanced view and
  matching of every one of a key's values by Extended Negotiation; relational
  retrieval.
- Patient/Study Only Query/Retrieve (retired); Composite Instance Root
  Retrieve; Hanging Protocol, Color Palette, Implant Template and other
  non-patient Query/Retrieve models; Unified Procedure Step.
- Storage Commitment Pull Model (retired), and Storage Commitment as SCU:
  the archive does not ask its peers to commit what it sends.
- Lossy transcoding of an instance (PS3.3 C.7.6.1.1.5: a lossy copy is a
  new instance); senders, C-GET and DICOMweb convert without loss only.
- Encapsulated Uncompressed Explicit VR Little Endian in a receiver's
  default set.
- Decoding a video syntax (MPEG-2, MPEG-4 AVC/H.264, HEVC/H.265), or a JPEG
  XL image that uses splines, blended or cropped frames, floating-point
  samples or the HLG transfer function, for a C-GET or C-MOVE peer that does
  not take the stored syntax.
- PPS Exception Management; General Purpose Worklist; Instance Availability
  Notification; N-GET, N-DELETE.
- Media interchange by the server (the command line writes and reads
  file-sets, [5](#5-media-interchange)); Print; annotation drawn on rendered images
  over DICOMweb (the parameter is answered with a Warning).
- User Identity Negotiation.

#### 3.3.2 Known limits

These are known, and stated plainly:

- **A request other than a store past 16 MiB** (a C-FIND, C-MOVE or C-GET
  identifier, an N-ACTION, N-CREATE or N-SET attribute list) aborts the
  association with no status first: the caller is still sending and would
  not read one.
- **An N-CREATE that announces a data set and sends none** (Command Data Set
  Type other than 0101H, with no data set after it, as pynetdicom does when
  given an empty data set) gets no answer: the receiver cannot tell a data
  set that never comes from one that is late, and the association waits
  until a timeout ends it. One sent with no data set (0101H) is answered.
- **Storage Commitment.** A report on the request's own association is
  written as ended after the requestor answers it; if that write keeps
  failing for two minutes the request is let go, and a report may then also
  go on a new association, a second report of the same result. While the
  association waits for a report, requests the requestor sends on it are
  served after the report or the wait. The SOP Class of a reference is
  checked against the class stored, from the series' metadata file, when
  the report is built, or from the instance's search row when its line in
  that file records no class: a held instance of another class is reported
  failed 0119H; one whose series' metadata file is missing or cannot be
  read, or holds no line for it, or that left the catalog after it was
  decided, is reported failed 0110H; one for which neither the line nor the
  search row records a class is reported committed without that check. A request kept by an earlier
  server process, whose N-ACTION-RSP may never have been sent, is replaced
  by a retry of the same Transaction UID from the same Calling AE Title; a
  request kept by this process, one of another caller, and any request
  whose Calling AE Title is not a valid title, still refuse the UID until
  it ends. A listed caller may give another listed sender's AE title and
  have the report go there.
- **Query/Retrieve.** Instances after a C-CANCEL, or after the requestor is
  gone, are counted refused in the job. A C-MOVE or C-GET instance past
  `transcode.max-bytes` fails alone, and the rest of the retrieve is sent;
  the final answer is B000 with the completed and failed counts (PS3.4
  C.4.2.1.5). A connected peer that
  stops reading is ended only after 60 seconds without progress. A C-GET
  from a viewer that sends no role selection is served, but has been shown
  only against pynetdicom.
- **Worklist and MPPS.** Each query opens and matches up to 20,000 candidate
  steps in memory. At the final N-SET (COMPLETED or DISCONTINUED) the
  state of the MPPS is checked as PS3.4 Table F.7.2-1 asks: for COMPLETED,
  a Performed Series Sequence naming a series, sent in that N-SET or held
  from an earlier one, else 0120. nopacs chooses to accept DISCONTINUED
  with no series (Note 2 asks for the sequence): a stopped exam may have
  made none, and refusing it would leave the MPPS open for ever. PPS End
  Date and Time are not required at the final N-SET. MPPS and images
  must come through receivers of the same kind (both de-identifying, or
  both as received).
- **Receiving.** One object sent again in another lossless transfer syntax
  is the same instance when every attribute is equal and its pixel data
  decodes to the same values (files above the decode limit are not
  decoded, and count as different); a copy in a lossy syntax, or one that
  differs, is held in quarantine as a different file. STOW-RS answers its
  conflict check within one transfer syntax, so it can report a conflict
  for a copy the archive step then counts as the same. A header past
  `receiver.header-limit` (256 MiB) is held. A file past the receiver's
  largest is answered A700.
- **Sending.** One association per series; an instance whose stored
  syntax the peer refuses is converted without loss (decoded, or re-encoded
  losslessly) unless the sender says `transcode never`, and one past
  `transcode.max-bytes` decoded fails alone. "Sent" is the peer's word.
- **Pulling from a node.** Study Root only; a node that cannot be reached
  fails its studies at once, with no retry after a wait; a C-GET without SOP
  Classes in Study proposes a fixed set of classes, and an instance of
  another class may fail.

### 3.4 Terms and definitions

| Term | Meaning |
|---|---|
| Installation | one nopacs server and the tenants it serves |
| Tenant | an archive of its own inside an installation, with its own database, receivers, senders and keys |
| Receiver | a way data comes into a tenant; a DIMSE receiver is one Application Entity listening on a port, which others of the tenant may share |
| Sender | a peer a tenant sends data to; a DIMSE sender is one Application Entity that calls it |
| Node | another archive a tenant queries and pulls studies from |
| Block | the part of a receiver's configuration that turns on one more service (Query/Retrieve, commitment, worklist) for the callers it lists |
| Patient, study, series | the archive's patient, study and series, under the archive's own labels |
| Application Entity (AE) | an end point of DICOM communication, named by its AE title |
| Association | a connection on which two AEs agree what they will exchange |
| Presentation context | one SOP class and the transfer syntaxes agreed for it on an association |
| SOP class | a service applied to a kind of object, for example storage of CT images |
| Transfer syntax | how a data set is encoded: byte order, explicit or implicit VR, compression |
| De-identification | removing or replacing what identifies a patient, as PS3.15 Annex E sets out |
| Quarantine | where a file the archive will not archive as it is waits, with its reason |

### 3.5 Basics of DICOM communication

Two Application Entities communicate over an association. The one that
starts it (the requestor) proposes presentation contexts, each a SOP class
with the transfer syntaxes it can use; the other (the acceptor) accepts or
rejects each, choosing one transfer syntax for each it accepts. Each also
proposes the largest PDU it will take. On the association, DIMSE messages
carry commands (C-ECHO, C-STORE, C-FIND, C-MOVE, C-GET, N-ACTION,
N-EVENT-REPORT, N-CREATE, N-SET) and their responses, each response with a
status. Either side releases the association when done, or aborts it.

### 3.6 Abbreviations

| Abbreviation | Meaning |
|---|---|
| AE | Application Entity |
| CIDR | Classless Inter-Domain Routing, an address range such as `10.0.0.0/8` |
| DIMSE | DICOM Message Service Element |
| IOD | Information Object Definition |
| MPPS | Modality Performed Procedure Step |
| MWL | Modality Worklist |
| PDU | Protocol Data Unit |
| PPS | Performed Procedure Step |
| QIDO-RS, WADO-RS, STOW-RS | Query, Retrieve and Store over the Web, RESTful Services (PS3.18) |
| RLE | Run Length Encoding |
| SCP | Service Class Provider |
| SCU | Service Class User |
| SOP | Service-Object Pair |
| SPS | Scheduled Procedure Step |
| SR | Structured Report |
| TCP/IP | Transmission Control Protocol / Internet Protocol |
| TLS | Transport Layer Security |
| UID | Unique Identifier |
| WADO-URI | Web Access to DICOM Objects by URI, the URI service (PS3.18 9) |

### 3.7 References

The DICOM Standard, NEMA PS3 / ISO 12052, read in its current edition at the
date of this statement (2026e); PS3.15 Annex E, Table E.1-1, which the
de-identification is built from row for row, in edition 2026d.

- PS3.2 Conformance (the retired Annex A, the layout of this statement; Annex N is the current template)
- PS3.3 Information Object Definitions (C.12.1.1.2, character sets)
- PS3.4 Service Class Specifications (Annexes A, B, C, F, J, K)
- PS3.5 Data Structures and Encoding (10.1, transfer syntaxes)
- PS3.7 Message Exchange (DIMSE commands and statuses)
- PS3.8 Network Communication Support for Message Exchange (association negotiation)
- PS3.10 Media Storage and File Format (Part 10 files)
- PS3.15 Security and System Management Profiles (Annex B, TLS; Annex E, de-identification)
- PS3.16 Content Mapping Resource (CID 7050)
- PS3.18 Web Services (QIDO-RS, WADO-RS, WADO-URI, STOW-RS)

## 4 Networking

### 4.1 Implementation model

#### 4.1.1 Application data flow

```mermaid
flowchart LR
  modality[Modality or archive] -- C-STORE --> recv[Receiver AE]
  viewer[Viewer] -- C-FIND, C-MOVE, C-GET --> recv
  modality -- N-ACTION, MWL C-FIND, MPPS --> recv
  recv -- de-identify, check, archive --> archive[(Tenant's archive)]
  archive --> move[C-MOVE sub-operation SCU AE] -- C-STORE --> dest[Move destination]
  archive --> report[Commitment report SCU AE] -- N-EVENT-REPORT --> modality
  archive --> sender[Sender AE] -- C-STORE --> peer[Peer]
  pull[Node Query/Retrieve SCU AE] -- C-FIND, C-MOVE, C-GET --> node[Node]
  node -- C-STORE --> recv
```

One server process serves every tenant. Each receiver listens on a port
the installation allots to the tenant (`receiver.ports`). Receivers of one
tenant may share a port when their AE titles differ: the Called AE Title of the
A-ASSOCIATE-RQ (PS3.8 9.3.2) names the Application Entity the association is
with, and everything this statement says of a receiver then holds for that one
alone. Receivers enabled on one port have the same bind address and TLS files.
A receiver's configuration is stored in the tenant's database; a change of its
port, AE title, TLS, callers, SOP classes, transfer syntaxes or blocks
restarts its listener after the stores in flight end, and leaves the
associations of other receivers on the port alone.

#### 4.1.2 Functional definition of AEs

| Application Entity | What it does | AE title |
|---|---|---|
| Receiver AE | one per DIMSE receiver: Storage SCP and Verification SCP always; Query/Retrieve SCP, Storage Commitment SCP, Modality Worklist SCP and MPPS SCP when the receiver's blocks turn them on | the receiver's own (`--aet`); a caller must call it |
| Sender AE | one per DIMSE sender: Storage SCU and Verification SCU | the sender's calling AE title; it calls the peer's called AE title |
| C-MOVE sub-operation SCU | sends the instances of a C-MOVE the receiver answers, as the tenant's sender the move names | that sender's calling AE title, or the title the requestor called, the receiver's, when the block's `move_as_called` says so |
| Commitment report SCU | sends a deferred N-EVENT-REPORT on a new association, keeping the SCP role of Storage Commitment | that sender's calling AE title, or the receiver's when the sender names none |
| Node Query/Retrieve SCU | asks a node by C-ECHO, C-FIND, C-MOVE and C-GET; takes C-GET sub-operations back as a Storage SCP on the same association | the node's calling AE title |

#### 4.1.3 Sequencing of real-world activities

- **A modality or another archive stores.** The receiver admits the caller,
  writes each data set as a Part 10 file to an incoming area, answers
  success once the file is whole and synced to disk, then de-identifies,
  checks and archives the study once no file has come for its quiet period.
- **A viewer queries and retrieves.** C-FIND over the catalog and search
  tables; C-MOVE to a listed sender, C-GET back on the caller's association.
- **A modality asks for commitment, its worklist, or reports MPPS.**
- **A person sends data on, or pulls a study from a node.** These run as jobs
  started through the API or the command line.

### 4.2 AE specifications

Every AE shares these:

| Item | Value |
|---|---|
| Application Context Name | 1.2.840.10008.3.1.1.1 |
| SCP/SCU Role Selection | accepted for the SOP classes the receiver supports, and echoed; proposed by the server for C-GET (SCP role for each storage class) and for a commitment report (SCP role of Storage Commitment) |
| User Identity Negotiation | not used; who a caller is comes from its AE title, its address and, over TLS, its certificate |

**Implementation identifying information** (every AE):

| Item | Value |
|---|---|
| Implementation Class UID | 2.25.244434108095642205602113645982811265327 (nopacs' own, a UUID-derived UID, PS3.5 B.2; it does not change between releases) |
| Implementation Version Name | `NOPACS-` and the release as major.minor.patch (`NOPACS-1.0.0`), at most 16 characters; `NOPACS-DEV` for a build that records no release |

Both are sent in every A-ASSOCIATE-RQ and A-ASSOCIATE-AC, as acceptor and as
requestor (checked with dcmtk's `echoscu -d`).

#### 4.2.1 Receiver AE

##### 4.2.1.1 SOP classes

| SOP class | Role | When |
|---|---|---|
| Verification | SCP | always |
| The Storage SOP classes of [Table 4.2-2](#storage-sop-classes) | SCP | always (or the receiver's own list) |
| Patient Root and Study Root Query/Retrieve, FIND, MOVE and GET | SCP | when the Query/Retrieve block turns each on |
| Storage Commitment Push Model | SCP | when the commitment block turns it on |
| Modality Worklist Information Model, FIND | SCP | when the worklist block turns it on |
| Modality Performed Procedure Step | SCP | when the worklist block turns MPPS on |

##### 4.2.1.2 Association policies

###### 4.2.1.2.1 General

| Item | Value |
|---|---|
| Maximum PDU length a receiver accepts | 131,072 bytes (128 KiB), whatever the caller proposes |

###### 4.2.1.2.2 Number of associations

| Item | Value |
|---|---|
| Associations one receiver serves at once | 64; one more is rejected transient, local-limit-exceeded |
| Associations that propose a Query/Retrieve class and are held at once by the callers of one rule of the Query/Retrieve block | the rule's own `max_associations` (1 to 64), when it has one; one more is rejected transient, local-limit-exceeded |
| Query/Retrieve associations one caller holds on one receiver | `qr.caller-associations` (8 by default, 1 to 64); past it a C-FIND is answered A700 and a retrieve A702 |

A receiver reads each C-STORE's data set one PDU at a time and streams it to
disk, so memory per association does not grow with an instance's size. A
data set past twice the receiver's largest file (`--max-file-size`, 4 GiB by
default, 1 KiB to 256 GiB) aborts the association; one somewhat past the
largest file is answered A700, so the sender keeps it.

Every other request (a C-FIND, C-MOVE or C-GET identifier; an N-ACTION,
N-CREATE or N-SET attribute list) is read whole before it is served, and is
bounded at 16 MiB (16,777,216 bytes), or twice the largest file when that is
less: the association is aborted once that many bytes of its data set have
arrived, before more is read (checked with a C-FIND of a 256 MiB identifier:
aborted, the server's memory grown by under 40 MiB). The largest request
the archive takes, a storage commitment request of 20,000 references, is
under 3 MiB.

A Query/Retrieve operation whose peer stops taking answers or instances is
ended after 60 seconds without progress (ten minutes while an instance decoded
for it is being sent from memory).

###### 4.2.1.2.3 Asynchronous nature

As acceptor, the proposed window is accepted; requests are performed one at
a time, in order of arrival. A caller that sends several requests without
waiting gets a response to each, in order. What the receiver invokes on the
caller (C-GET sub-operations, a commitment report on the same association)
goes one at a time.

###### 4.2.1.2.4 Implementation identifying information

As in [4.2](#42-ae-specifications): nopacs' own.

##### 4.2.1.3 Association initiation policy

The Receiver AE starts no association of its own. What it sends on a new
association (C-MOVE sub-operations, a deferred commitment report) is sent by
the AEs of [4.2.3](#423-c-move-sub-operation-scu-ae) and
[4.2.4](#424-commitment-report-scu-ae).

##### 4.2.1.4 Association acceptance policy

###### Who is admitted

A receiver is **closed by default**. It admits a caller one of its rules
matches, and nobody when it lists none; "any caller" is something a person
writes down (`--any-caller`). Rules are of three kinds, one list each:

| List | Admits to | A rule names |
|---|---|---|
| The receiver's callers | Storage | a Calling AE Title, an address range (CIDR), or both; the title compared exactly, case and spaces included |
| The Query/Retrieve block's callers | Query/Retrieve | an address range (at most an IPv4 `/8` or IPv6 `/32` without a certificate), optionally with a title, or a client certificate by its SHA-256; never a title alone |
| The commitment block's callers | Storage Commitment | as Query/Retrieve |
| The worklist block's callers | Modality Worklist and MPPS | as Query/Retrieve, each with the scheduled stations whose steps it may see |

An IPv4 caller reaching a listener on every address (as an IPv4-mapped IPv6
address) is compared as the IPv4 address it is. Each caller then negotiates
only the SOP classes of the lists that admit it: Verification always; the
receiver's storage classes when its storing rules admit it; the
Query/Retrieve classes the block turns on (and, for C-GET, every storage
class and transfer syntax, to send back on); Storage Commitment; the
worklist classes. A caller admitted to store is not thereby admitted to
query, nor the other way round. Every other proposed context is rejected
abstract-syntax-not-supported (PS3.8 Table 9-18, result 3). Each request is
checked against the same lists again before it is served.

The decision is made before anything is negotiated, in this order, so a
stranger learns nothing of what the receiver accepts:

| Situation | A-ASSOCIATE-RJ |
|---|---|
| No list admits the caller, whatever title it called | rejected-permanent, service-user, calling-AE-title-not-recognized (1, 1, 3) |
| An admitted caller called another title | rejected-permanent, service-user, called-AE-title-not-recognized (1, 1, 7) |
| On a port that receivers share: the title called is no receiver's, or that of one that does not admit the caller, and another receiver of the port admits it | the same, called-AE-title-not-recognized (1, 1, 7) |
| On a port that receivers share: no receiver of the port admits the caller, whatever title it called | the same as for a receiver alone, calling-AE-title-not-recognized (1, 1, 3) |
| An admitted caller none of whose proposed SOP classes is one it may use (every context for a class its lists do not admit it to, or that the receiver does not take) | rejected-permanent, service-user, no-reason-given (1, 1, 1) |
| The receiver serves 64 associations already | rejected-transient, service-provider (presentation), local-limit-exceeded (2, 3, 2) |
| A caller proposes a Query/Retrieve class while the callers of its rule hold as many such associations as the rule's own limit | the same, local-limit-exceeded (2, 3, 2) |
| A caller admitted to store while the archive cannot take files (disk or storage below the reserve, the tenant over its incoming limit or its database not ready), or the listener starting or stopping | rejected-transient, service-provider (presentation), temporary-congestion (2, 3, 1) |
| On a port that receivers share: the receiver called is enabled, admits the caller and does not listen now, since it starts again or cannot start | the same, temporary-congestion (2, 3, 1) |

A caller admitted only to query, ask for commitment or use the worklist takes
no file, so a full disk does not turn it away. Every refused caller is
reported as an event of the receiver, with why; on a port that receivers share,
a caller of a title none of them has is reported with the port and no receiver.
At a receiver that answers
Query/Retrieve or the worklist, a caller refused at the association is also
an entry of the tenant's audit log, and so is every refused Query/Retrieve,
commitment, worklist or MPPS operation.

**Accepted presentation contexts**

| Abstract syntax | Transfer syntaxes | Role | Extended negotiation |
|---|---|---|---|
| Verification | those of [Table 4.2-3](#transfer-syntaxes-a-receiver-accepts) | SCP | none |
| Each Storage SOP class of [Table 4.2-2](#storage-sop-classes) | those of [Table 4.2-3](#transfer-syntaxes-a-receiver-accepts) | SCP | SCP/SCU Role Selection echoed |
| Query/Retrieve FIND, as the block turns it on | those of [Table 4.2-3](#transfer-syntaxes-a-receiver-accepts) | SCP | SOP Class Extended Negotiation (PS3.4 C.5.1.1): relational queries, combined date and time matching, fuzzy semantic matching of names and empty value matching are agreed to when proposed; time zone adjustment, the enhanced view and multiple value matching are answered 0 |
| Query/Retrieve MOVE and GET, as the block turns them on | those of [Table 4.2-3](#transfer-syntaxes-a-receiver-accepts) | SCP | SOP Class Extended Negotiation (PS3.4 C.5.2.1, C.5.3.1): answered 0, relational retrieval and the enhanced view are not agreed to |
| Storage Commitment Push Model, Modality Worklist FIND, MPPS, as the blocks turn them on | those of [Table 4.2-3](#transfer-syntaxes-a-receiver-accepts) | SCP | none |

When several transfer syntaxes of one context are acceptable, the library
takes the first the caller proposed.

A request sent on an accepted context whose abstract syntax is not the
request's SOP class (a C-FIND on a context accepted for Verification, say)
is answered 0122 SOP Class not supported before its data set is read; the
data set is then read past without being kept, within the bound of
[4.2.1.2.2](#42122-number-of-associations), and the association goes on. A
P-DATA on a context that was never accepted aborts the association.

###### 4.2.1.4.1 Activity: Verification

C-ECHO is answered 0000 (Success) to every admitted caller (PS3.4 A.4).

###### 4.2.1.4.2 Activity: Store

###### Storage SOP classes

By default a receiver accepts 194 of the Storage SOP classes the go-dicom library
lists (`network.AllStorageSOPClassUIDs`, PS3.4 Table B.5-1, and
`network.RetiredStorageSOPClassUIDs`, PS3.6 Annex A), all but those named
below the table: image, waveform,
structured report, presentation state, document, radiotherapy, segmentation,
whole slide and the other storage classes of the current standard, and the 20
the standard has retired, which modalities in use still send. A
receiver may list its own (`--sop-class`, at most 512); Verification is
always added. A class outside the list is rejected at negotiation
(abstract-syntax-not-supported).

A SOP class the standard does not hold is refused unless the receiver is set
to take unknown classes (off by default): a private one, or one a later
edition adds under 1.2.840.10008.5.1.4.1.1. Such a context is for C-STORE
alone; any other request on it is answered 0211 Unrecognized Operation. A
class the registry of PS3.6 knows is never taken as an unknown one, so a
class left out of the default set is taken only by a receiver that lists it.

**Table 4.2-2. Storage SOP classes**

| SOP class | UID |
|---|---|
| Computed Radiography Image Storage | 1.2.840.10008.5.1.4.1.1.1 |
| Digital X-Ray Image Storage - For Presentation | 1.2.840.10008.5.1.4.1.1.1.1 |
| Digital X-Ray Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.1.1.1 |
| Digital Mammography X-Ray Image Storage - For Presentation | 1.2.840.10008.5.1.4.1.1.1.2 |
| Digital Mammography X-Ray Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.1.2.1 |
| Digital Intra-Oral X-Ray Image Storage - For Presentation | 1.2.840.10008.5.1.4.1.1.1.3 |
| Digital Intra-Oral X-Ray Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.1.3.1 |
| CT Image Storage | 1.2.840.10008.5.1.4.1.1.2 |
| Enhanced CT Image Storage | 1.2.840.10008.5.1.4.1.1.2.1 |
| Legacy Converted Enhanced CT Image Storage | 1.2.840.10008.5.1.4.1.1.2.2 |
| CT Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.2.3 |
| Enhanced CT Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.2.4 |
| Legacy Converted Enhanced CT Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.2.5 |
| MR Image Storage | 1.2.840.10008.5.1.4.1.1.4 |
| Enhanced MR Image Storage | 1.2.840.10008.5.1.4.1.1.4.1 |
| MR Spectroscopy Storage | 1.2.840.10008.5.1.4.1.1.4.2 |
| Enhanced MR Color Image Storage | 1.2.840.10008.5.1.4.1.1.4.3 |
| Legacy Converted Enhanced MR Image Storage | 1.2.840.10008.5.1.4.1.1.4.4 |
| Ultrasound Multi-frame Image Storage | 1.2.840.10008.5.1.4.1.1.3.1 |
| Ultrasound Image Storage | 1.2.840.10008.5.1.4.1.1.6.1 |
| Ultrasound Waveform Storage | 1.2.840.10008.5.1.4.1.1.601.5 |
| Enhanced US Volume Storage | 1.2.840.10008.5.1.4.1.1.6.2 |
| Secondary Capture Image Storage | 1.2.840.10008.5.1.4.1.1.7 |
| Multi-frame Single Bit Secondary Capture Image Storage | 1.2.840.10008.5.1.4.1.1.7.1 |
| Multi-frame Grayscale Byte Secondary Capture Image Storage | 1.2.840.10008.5.1.4.1.1.7.2 |
| Multi-frame Grayscale Word Secondary Capture Image Storage | 1.2.840.10008.5.1.4.1.1.7.3 |
| Multi-frame True Color Secondary Capture Image Storage | 1.2.840.10008.5.1.4.1.1.7.4 |
| Nuclear Medicine Image Storage | 1.2.840.10008.5.1.4.1.1.20 |
| Positron Emission Tomography Image Storage | 1.2.840.10008.5.1.4.1.1.128 |
| Enhanced PET Image Storage | 1.2.840.10008.5.1.4.1.1.130 |
| Legacy Converted Enhanced PET Image Storage | 1.2.840.10008.5.1.4.1.1.128.1 |
| RT Image Storage | 1.2.840.10008.5.1.4.1.1.481.1 |
| RT Dose Storage | 1.2.840.10008.5.1.4.1.1.481.2 |
| RT Structure Set Storage | 1.2.840.10008.5.1.4.1.1.481.3 |
| RT Beams Treatment Record Storage | 1.2.840.10008.5.1.4.1.1.481.4 |
| RT Plan Storage | 1.2.840.10008.5.1.4.1.1.481.5 |
| RT Brachy Treatment Record Storage | 1.2.840.10008.5.1.4.1.1.481.6 |
| RT Treatment Summary Record Storage | 1.2.840.10008.5.1.4.1.1.481.7 |
| RT Ion Plan Storage | 1.2.840.10008.5.1.4.1.1.481.8 |
| RT Ion Beams Treatment Record Storage | 1.2.840.10008.5.1.4.1.1.481.9 |
| X-Ray Angiographic Image Storage | 1.2.840.10008.5.1.4.1.1.12.1 |
| Enhanced XA Image Storage | 1.2.840.10008.5.1.4.1.1.12.1.1 |
| X-Ray Radiofluoroscopic Image Storage | 1.2.840.10008.5.1.4.1.1.12.2 |
| Enhanced XRF Image Storage | 1.2.840.10008.5.1.4.1.1.12.2.1 |
| X-Ray 3D Angiographic Image Storage | 1.2.840.10008.5.1.4.1.1.13.1.1 |
| X-Ray 3D Craniofacial Image Storage | 1.2.840.10008.5.1.4.1.1.13.1.2 |
| Breast Tomosynthesis Image Storage | 1.2.840.10008.5.1.4.1.1.13.1.3 |
| VL Endoscopic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.1 |
| Video Endoscopic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.1.1 |
| VL Microscopic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.2 |
| Video Microscopic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.2.1 |
| VL Photographic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.4 |
| Video Photographic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.4.1 |
| Ophthalmic Photography 8 Bit Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.1 |
| Ophthalmic Photography 16 Bit Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.2 |
| Stereometric Relationship Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.3 |
| Ophthalmic Tomography Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.4 |
| Wide Field Ophthalmic Photography Stereographic Projection Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.5 |
| Wide Field Ophthalmic Photography 3D Coordinates Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.6 |
| Ophthalmic Optical Coherence Tomography En Face Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.7 |
| Ophthalmic Optical Coherence Tomography B-scan Volume Analysis Storage | 1.2.840.10008.5.1.4.1.1.77.1.5.8 |
| VL Whole Slide Microscopy Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.6 |
| Dermoscopic Photography Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.7 |
| Confocal Microscopy Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.8 |
| Confocal Microscopy Tiled Pyramidal Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.9 |
| Intravascular Optical Coherence Tomography Image Storage - For Presentation | 1.2.840.10008.5.1.4.1.1.14.1 |
| Intravascular Optical Coherence Tomography Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.14.2 |
| Lensometry Measurements Storage | 1.2.840.10008.5.1.4.1.1.78.1 |
| Autorefraction Measurements Storage | 1.2.840.10008.5.1.4.1.1.78.2 |
| Keratometry Measurements Storage | 1.2.840.10008.5.1.4.1.1.78.3 |
| Subjective Refraction Measurements Storage | 1.2.840.10008.5.1.4.1.1.78.4 |
| Visual Acuity Measurements Storage | 1.2.840.10008.5.1.4.1.1.78.5 |
| Spectacle Prescription Report Storage | 1.2.840.10008.5.1.4.1.1.78.6 |
| Ophthalmic Axial Measurements Storage | 1.2.840.10008.5.1.4.1.1.78.7 |
| Intraocular Lens Calculations Storage | 1.2.840.10008.5.1.4.1.1.78.8 |
| Macular Grid Thickness and Volume Report Storage | 1.2.840.10008.5.1.4.1.1.79.1 |
| Ophthalmic Visual Field Static Perimetry Measurements Storage | 1.2.840.10008.5.1.4.1.1.80.1 |
| Ophthalmic Thickness Map Storage | 1.2.840.10008.5.1.4.1.1.81.1 |
| Corneal Topography Map Storage | 1.2.840.10008.5.1.4.1.1.82.1 |
| 12-lead ECG Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.1.1 |
| General ECG Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.1.2 |
| Ambulatory ECG Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.1.3 |
| General 32-bit ECG Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.1.4 |
| Hemodynamic Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.2.1 |
| Cardiac Electrophysiology Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.3.1 |
| Basic Voice Audio Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.4.1 |
| General Audio Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.4.2 |
| Arterial Pulse Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.5.1 |
| Respiratory Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.6.1 |
| Multi-channel Respiratory Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.6.2 |
| Routine Scalp Electroencephalogram Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.7.1 |
| Electromyogram Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.7.2 |
| Electrooculogram Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.7.3 |
| Sleep Electroencephalogram Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.7.4 |
| Body Position Waveform Storage | 1.2.840.10008.5.1.4.1.1.9.8.1 |
| Waveform Presentation State Storage | 1.2.840.10008.5.1.4.1.1.9.100.1 |
| Waveform Acquisition Presentation State Storage | 1.2.840.10008.5.1.4.1.1.9.100.2 |
| Basic Text SR Storage | 1.2.840.10008.5.1.4.1.1.88.11 |
| Enhanced SR Storage | 1.2.840.10008.5.1.4.1.1.88.22 |
| Comprehensive SR Storage | 1.2.840.10008.5.1.4.1.1.88.33 |
| Comprehensive 3D SR Storage | 1.2.840.10008.5.1.4.1.1.88.34 |
| Extensible SR Storage | 1.2.840.10008.5.1.4.1.1.88.35 |
| Procedure Log Storage | 1.2.840.10008.5.1.4.1.1.88.40 |
| Mammography CAD SR Storage | 1.2.840.10008.5.1.4.1.1.88.50 |
| Key Object Selection Document Storage | 1.2.840.10008.5.1.4.1.1.88.59 |
| Chest CAD SR Storage | 1.2.840.10008.5.1.4.1.1.88.65 |
| X-Ray Radiation Dose SR Storage | 1.2.840.10008.5.1.4.1.1.88.67 |
| Radiopharmaceutical Radiation Dose SR Storage | 1.2.840.10008.5.1.4.1.1.88.68 |
| Colon CAD SR Storage | 1.2.840.10008.5.1.4.1.1.88.69 |
| Implantation Plan SR Storage | 1.2.840.10008.5.1.4.1.1.88.70 |
| Acquisition Context SR Storage | 1.2.840.10008.5.1.4.1.1.88.71 |
| Simplified Adult Echo SR Storage | 1.2.840.10008.5.1.4.1.1.88.72 |
| Patient Radiation Dose SR Storage | 1.2.840.10008.5.1.4.1.1.88.73 |
| Planned Imaging Agent Administration SR Storage | 1.2.840.10008.5.1.4.1.1.88.74 |
| Performed Imaging Agent Administration SR Storage | 1.2.840.10008.5.1.4.1.1.88.75 |
| Enhanced X-Ray Radiation Dose SR Storage | 1.2.840.10008.5.1.4.1.1.88.76 |
| Waveform Annotation SR Storage | 1.2.840.10008.5.1.4.1.1.88.77 |
| Content Assessment Results Storage | 1.2.840.10008.5.1.4.1.1.90.1 |
| Microscopy Bulk Simple Annotations Storage | 1.2.840.10008.5.1.4.1.1.91.1 |
| Grayscale Softcopy Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.1 |
| Color Softcopy Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.2 |
| Pseudo-Color Softcopy Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.3 |
| Blending Softcopy Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.4 |
| XA/XRF Grayscale Softcopy Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.5 |
| Grayscale Planar MPR Volumetric Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.6 |
| Compositing Planar MPR Volumetric Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.7 |
| Advanced Blending Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.8 |
| Volume Rendering Volumetric Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.9 |
| Segmented Volume Rendering Volumetric Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.10 |
| Multiple Volume Rendering Volumetric Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.11 |
| Variable Modality LUT Softcopy Presentation State Storage | 1.2.840.10008.5.1.4.1.1.11.12 |
| Segmentation Storage | 1.2.840.10008.5.1.4.1.1.66.4 |
| Surface Segmentation Storage | 1.2.840.10008.5.1.4.1.1.66.5 |
| Surface Scan Mesh Storage | 1.2.840.10008.5.1.4.1.1.68.1 |
| Tractography Results Storage | 1.2.840.10008.5.1.4.1.1.66.6 |
| Label Map Segmentation Storage | 1.2.840.10008.5.1.4.1.1.66.7 |
| Height Map Segmentation Storage | 1.2.840.10008.5.1.4.1.1.66.8 |
| Parametric Map Storage | 1.2.840.10008.5.1.4.1.1.30 |
| Real World Value Mapping Storage | 1.2.840.10008.5.1.4.1.1.67 |
| Raw Data Storage | 1.2.840.10008.5.1.4.1.1.66 |
| Spatial Registration Storage | 1.2.840.10008.5.1.4.1.1.66.1 |
| Spatial Fiducials Storage | 1.2.840.10008.5.1.4.1.1.66.2 |
| Deformable Spatial Registration Storage | 1.2.840.10008.5.1.4.1.1.66.3 |
| Encapsulated PDF Storage | 1.2.840.10008.5.1.4.1.1.104.1 |
| Encapsulated CDA Storage | 1.2.840.10008.5.1.4.1.1.104.2 |
| Encapsulated STL Storage | 1.2.840.10008.5.1.4.1.1.104.3 |
| Encapsulated OBJ Storage | 1.2.840.10008.5.1.4.1.1.104.4 |
| Encapsulated MTL Storage | 1.2.840.10008.5.1.4.1.1.104.5 |
| RT Physician Intent Storage | 1.2.840.10008.5.1.4.1.1.481.10 |
| RT Segment Annotation Storage | 1.2.840.10008.5.1.4.1.1.481.11 |
| RT Radiation Set Storage | 1.2.840.10008.5.1.4.1.1.481.12 |
| C-Arm Photon-Electron Radiation Storage | 1.2.840.10008.5.1.4.1.1.481.13 |
| Tomotherapeutic Radiation Storage | 1.2.840.10008.5.1.4.1.1.481.14 |
| Robotic-Arm Radiation Storage | 1.2.840.10008.5.1.4.1.1.481.15 |
| RT Radiation Record Set Storage | 1.2.840.10008.5.1.4.1.1.481.16 |
| RT Radiation Salvage Record Storage | 1.2.840.10008.5.1.4.1.1.481.17 |
| Tomotherapeutic Radiation Record Storage | 1.2.840.10008.5.1.4.1.1.481.18 |
| C-Arm Photon-Electron Radiation Record Storage | 1.2.840.10008.5.1.4.1.1.481.19 |
| Robotic Radiation Record Storage | 1.2.840.10008.5.1.4.1.1.481.20 |
| RT Radiation Set Delivery Instruction Storage | 1.2.840.10008.5.1.4.1.1.481.21 |
| RT Treatment Preparation Storage | 1.2.840.10008.5.1.4.1.1.481.22 |
| Enhanced RT Image Storage | 1.2.840.10008.5.1.4.1.1.481.23 |
| Enhanced Continuous RT Image Storage | 1.2.840.10008.5.1.4.1.1.481.24 |
| RT Brachy Application Setup Delivery Instruction Storage | 1.2.840.10008.5.1.4.34.10 |
| Basic Structured Display Storage | 1.2.840.10008.5.1.4.1.1.131 |
| CT Performed Procedure Protocol Storage | 1.2.840.10008.5.1.4.1.1.200.2 |
| XA Performed Procedure Protocol Storage | 1.2.840.10008.5.1.4.1.1.200.8 |
| Breast Projection X-Ray Image Storage - For Presentation | 1.2.840.10008.5.1.4.1.1.13.1.4 |
| Breast Projection X-Ray Image Storage - For Processing | 1.2.840.10008.5.1.4.1.1.13.1.5 |
| Photoacoustic Image Storage | 1.2.840.10008.5.1.4.1.1.6.3 |
| Surface Scan Point Cloud Storage | 1.2.840.10008.5.1.4.1.1.68.2 |
| VL Slide-Coordinates Microscopic Image Storage | 1.2.840.10008.5.1.4.1.1.77.1.3 |
| RT Beams Delivery Instruction Storage | 1.2.840.10008.5.1.4.34.7 |
| RT Patient Position Acquisition Instruction Storage | 1.2.840.10008.5.1.4.1.1.481.25 |
| Stored Print Storage (retired) | 1.2.840.10008.5.1.1.27 |
| Hardcopy Grayscale Image Storage (retired) | 1.2.840.10008.5.1.1.29 |
| Hardcopy Color Image Storage (retired) | 1.2.840.10008.5.1.1.30 |
| Ultrasound Multi-frame Image Storage (retired) | 1.2.840.10008.5.1.4.1.1.3 |
| Nuclear Medicine Image Storage (retired) | 1.2.840.10008.5.1.4.1.1.5 |
| Ultrasound Image Storage (retired) | 1.2.840.10008.5.1.4.1.1.6 |
| Standalone Overlay Storage (retired) | 1.2.840.10008.5.1.4.1.1.8 |
| Standalone Curve Storage (retired) | 1.2.840.10008.5.1.4.1.1.9 |
| Waveform Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.9.1 |
| Standalone Modality LUT Storage (retired) | 1.2.840.10008.5.1.4.1.1.10 |
| Standalone VOI LUT Storage (retired) | 1.2.840.10008.5.1.4.1.1.11 |
| X-Ray Angiographic Bi-Plane Image Storage (retired) | 1.2.840.10008.5.1.4.1.1.12.3 |
| VL Image Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.77.1 |
| VL Multi-frame Image Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.77.2 |
| Text SR Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.88.1 |
| Audio SR Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.88.2 |
| Detail SR Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.88.3 |
| Comprehensive SR Storage - Trial (retired) | 1.2.840.10008.5.1.4.1.1.88.4 |
| Standalone PET Curve Storage (retired) | 1.2.840.10008.5.1.4.1.1.129 |
| RT Beams Delivery Instruction Storage - Trial (retired) | 1.2.840.10008.5.1.4.34.1 |

Not accepted by default, and accepted by a receiver that lists them: Hanging
Protocol, Color Palette, Generic Implant Template, Implant Assembly Template,
Implant Template Group, CT and XA Defined Procedure Protocol, Protocol Approval
and Inventory Storage, objects of no patient that carry no Study Instance UID
to place them by; and the DICOS and DICONDE (eddy current, thermography)
Storage SOP classes, which are not medical imaging.

###### Transfer syntaxes a receiver accepts

By default a receiver accepts every transfer syntax in each storage context
the caller proposes, among these (checked with pynetdicom, one context per
syntax, for CT, MR, Enhanced MR, Secondary Capture, Basic Text SR, Whole Slide,
Segmentation, RT Plan, Encapsulated PDF and Grayscale Softcopy Presentation
State):

**Table 4.2-3. Transfer syntaxes a receiver accepts**

| Transfer syntax | UID |
|---|---|
| Implicit VR Little Endian | 1.2.840.10008.1.2 |
| Explicit VR Little Endian | 1.2.840.10008.1.2.1 |
| Deflated Explicit VR Little Endian | 1.2.840.10008.1.2.1.99 |
| Explicit VR Big Endian (retired) | 1.2.840.10008.1.2.2 |
| JPEG Baseline (Process 1) | 1.2.840.10008.1.2.4.50 |
| JPEG Extended (Process 2 and 4) | 1.2.840.10008.1.2.4.51 |
| JPEG Lossless, Non-Hierarchical (Process 14) | 1.2.840.10008.1.2.4.57 |
| JPEG Lossless, First-Order Prediction (Process 14, Selection Value 1) | 1.2.840.10008.1.2.4.70 |
| JPEG-LS Lossless | 1.2.840.10008.1.2.4.80 |
| JPEG-LS Near-Lossless | 1.2.840.10008.1.2.4.81 |
| JPEG 2000 (Lossless Only) | 1.2.840.10008.1.2.4.90 |
| JPEG 2000 | 1.2.840.10008.1.2.4.91 |
| JPEG 2000 Part 2 Multi-component (Lossless Only) | 1.2.840.10008.1.2.4.92 |
| JPEG 2000 Part 2 Multi-component | 1.2.840.10008.1.2.4.93 |
| JPIP Referenced | 1.2.840.10008.1.2.4.94 |
| JPIP Referenced Deflate | 1.2.840.10008.1.2.4.95 |
| MPEG2 Main Profile / Main Level | 1.2.840.10008.1.2.4.100 |
| Fragmentable MPEG2 Main Profile / Main Level | 1.2.840.10008.1.2.4.100.1 |
| MPEG2 Main Profile / High Level | 1.2.840.10008.1.2.4.101 |
| Fragmentable MPEG2 Main Profile / High Level | 1.2.840.10008.1.2.4.101.1 |
| MPEG-4 AVC/H.264 High Profile / Level 4.1 | 1.2.840.10008.1.2.4.102 |
| Fragmentable MPEG-4 AVC/H.264 High Profile / Level 4.1 | 1.2.840.10008.1.2.4.102.1 |
| MPEG-4 AVC/H.264 BD-compatible High Profile / Level 4.1 | 1.2.840.10008.1.2.4.103 |
| Fragmentable MPEG-4 AVC/H.264 BD-compatible High Profile / Level 4.1 | 1.2.840.10008.1.2.4.103.1 |
| MPEG-4 AVC/H.264 High Profile / Level 4.2 For 2D Video | 1.2.840.10008.1.2.4.104 |
| Fragmentable MPEG-4 AVC/H.264 High Profile / Level 4.2 For 2D Video | 1.2.840.10008.1.2.4.104.1 |
| MPEG-4 AVC/H.264 High Profile / Level 4.2 For 3D Video | 1.2.840.10008.1.2.4.105 |
| Fragmentable MPEG-4 AVC/H.264 High Profile / Level 4.2 For 3D Video | 1.2.840.10008.1.2.4.105.1 |
| MPEG-4 AVC/H.264 Stereo High Profile / Level 4.2 | 1.2.840.10008.1.2.4.106 |
| Fragmentable MPEG-4 AVC/H.264 Stereo High Profile / Level 4.2 | 1.2.840.10008.1.2.4.106.1 |
| HEVC/H.265 Main Profile / Level 5.1 | 1.2.840.10008.1.2.4.107 |
| HEVC/H.265 Main 10 Profile / Level 5.1 | 1.2.840.10008.1.2.4.108 |
| JPEG XL Lossless | 1.2.840.10008.1.2.4.110 |
| JPEG XL JPEG Recompression | 1.2.840.10008.1.2.4.111 |
| JPEG XL | 1.2.840.10008.1.2.4.112 |
| High-Throughput JPEG 2000 (Lossless Only) | 1.2.840.10008.1.2.4.201 |
| High-Throughput JPEG 2000 with RPCL Options (Lossless Only) | 1.2.840.10008.1.2.4.202 |
| High-Throughput JPEG 2000 | 1.2.840.10008.1.2.4.203 |
| JPIP HTJ2K Referenced | 1.2.840.10008.1.2.4.204 |
| JPIP HTJ2K Referenced Deflate | 1.2.840.10008.1.2.4.205 |
| RLE Lossless | 1.2.840.10008.1.2.5 |
| SMPTE ST 2110-20 Uncompressed Progressive Active Video | 1.2.840.10008.1.2.7.1 |
| SMPTE ST 2110-20 Uncompressed Interlaced Active Video | 1.2.840.10008.1.2.7.2 |
| SMPTE ST 2110-30 PCM Digital Audio | 1.2.840.10008.1.2.7.3 |
| Deflated Image Frame Compression | 1.2.840.10008.1.2.8.1 |

Not accepted by default: Encapsulated Uncompressed Explicit VR Little Endian
(1.2.840.10008.1.2.1.98), and any syntax not listed; such a context is
rejected transfer-syntaxes-not-supported (result 4). A receiver may list its
own (`--transfer-syntax`, at most 64); Implicit VR Little Endian is always
added.

A receiver may also be set to take, in a storage context, a transfer syntax
the standard does not hold, such as a vendor's private one (off by default).
The file is kept byte for byte under that syntax when its data set can still
be read as Explicit or Implicit VR; one that cannot is held in quarantine with
its bytes. A receiver that de-identifies holds every such file: how it is
encoded is not known, so nothing can show that what a profile removes is gone.

###### SOP specific conformance for Storage

The receiver never changes a transfer syntax: the data set is written as
the caller sent it, after file meta information the library writes.

A data set that does not arrive whole (the association aborted or lost) is
never kept and gets no answer. A success means the file is safe on the
server's disk, not yet archived: a file the de-identification cannot clear
is held in quarantine, never archived as it is, and Storage Commitment
([4.2.1.4.4](#42144-activity-storage-commitment)) is the way to know an
instance is archived.

A data set sent again with the same bytes, as a caller does after a lost
answer, is answered success and archived once. One of a SOP Instance UID
the tenant holds whose content differs (PS3.4 B.4.1.3) is also answered success,
since it is kept, and is held in quarantine as a different file; the
archived instance is not changed.

###### C-STORE statuses

| Status | When |
|---|---|
| 0000 Success | the file is whole and synced in the incoming area; de-identification and archiving follow. Also answered for a file that a discard rule of the receiver holds for, which is not archived (below) |
| 0117 Invalid SOP Instance | the command's Affected SOP Instance UID is not a valid UID; nothing kept |
| 0122 SOP Class not supported | a class the receiver negotiates only to send back by C-GET, or one left out of its own set, from a caller admitted to store |
| 0124 Not authorized | a caller admitted only to query (checked with pynetdicom) |
| A700 Out of resources | the archive cannot take files now, the file is past the receiver's largest, the listener is stopping, or the file could not be kept; at a receiver that joins results to their archived study, the study a result names could not be looked up (the file is not kept); the sender keeps its copy and may try again |
| A900 Data Set does not match SOP Class | nopacs' own use of the code: at a receiver that joins results to their archived study (below), a file that names no study it can join it to, as far as its header shows (causes found only once the whole file is read are held after a 0000, below); the file is kept and held in quarantine (`join_refused`) |
| C000 Cannot understand | a command that cannot be written as a file, or a transfer syntax the receiver takes only to send back by C-GET |

###### Files a rule of the receiver drops

An admin may give a receiver rules that drop files by a condition over their
header (localizers, for example); without such a rule every file answered 0000
is kept. A dropped file is taken from the network, counted, audited and removed: it is
in no answer of Query/Retrieve or DICOMweb. It is answered 0000, though the archive
does not keep it, because PS3.4 Table B.2-1 has no status for an instance
taken and not kept, and a failure makes the sender stop or send it again for
ever. An SCU that needs to know asks for Storage Commitment, which never
commits such an instance: it is reported failed with 0112 once
`commitment.timeout` passes. Checked with dcmtk's storescu and pynetdicom.

###### Studies prepared before their files

A platform may prepare a study through nopacs' own API before any file of it
exists: a patient label, a study label and a Study Instance UID. Until a file
of it is archived, no DICOM service shows it: C-FIND, C-MOVE, C-GET, QIDO-RS
and WADO-RS answer as for a study the archive does not hold, the counts they
answer do not include it, and it makes no worklist step.

The UID is the platform's own, or one the server makes: `2.25.` and a
UUID-derived number (PS3.5 9.1 and B.2), from a keyed hash of the record's
id. The made UID is answered to the request that prepares the study, and to
that request sent again as a repeat of itself; no list or record shows it.
Files are matched to the study by their Study Instance UID alone, at a
receiver that de-identifies as at one that does not.

At a receiver told to accept prepared labels, the files are archived under
them; at one that is not, they are answered as any file and then held in
quarantine. At a receiver that de-identifies:

- the Study Instance UID, given or made by the server, is remapped as every
  UID is (`2.25.` UIDs), unless the profile retains UIDs: a query answers the
  remapped UID, not the prepared one;
- Patient ID (0010,0020) of the file is the patient label where the profile
  left it empty, removed it or wrote a dummy (a label past 64 characters in a
  short form of 64, PS3.5 6.2); a value a rule of the profile chose stays;
- the study label is written into an attribute only where a text of the
  profile's own rules names it;
- a file whose identity is not that of the patient's first files, or in which
  a value the profile removed is found in a prepared label, is held in
  quarantine.

A receiver that archives as received keeps the file, Study Instance UID and
Patient ID as sent. At either, C-FIND and QIDO-RS answer the patient label as
Patient ID.

###### Results joined to their archived study

A receiver that de-identifies may join an application's result (a
segmentation, a structured report, a secondary capture, made from what it
read of the archive) to the study it was made from, instead of filing it as
a new study (`join_archived`, off by default; IHE RAD AI Results). The
Study Instance UID the result names must be of a study the tenant archived
de-identified, with nothing in it archived as received, whose patient
identity is sealed; the result's own SOP Instance UID must not be a
de-identified instance the tenant holds. Every UID of the result is looked
up, at most 1,000; only the ones that are this study's own study, series and
instance UIDs are kept as they are (its Study Instance UID, a Source Image
Sequence, PS3.3 C.7.6.1.1.4, a Referenced Series Sequence, an SR's UID
references), and so is a Frame of Reference UID an instance of the study
holds, read from the study's first 64 series. Every other UID is remapped as
for any file, a UID of another study the archive holds among them. The
result's own Series and SOP Instance UIDs are always remapped, so a result
is a new series of its study and never an instance of a source series. The
Patient and General Study modules are then replaced by the archived study's
own values (its Patient ID is the patient's label), which coerces attributes
of the stored instance as PS3.18 10.5.2 and PS3.4 B.4.1.3 allow; those
dates are not shifted again, while any other date the result copied is
shifted by the profile as in any file. The profile runs over everything
else, and the check after reads the file as for any other. The Original
Attributes Sequence is not written: PS3.15 E.1.1 removes it, and what it
would hold is what the profile removed. A rejection note (a Key Object
Selection whose title is a CID 7010 rejection or its withdrawal, read from
its Code Value, Long Code Value or URN Code Value, or one whose title holds
no code) is never joined; one placed in the study all the same is held
(`join_refused`, cause `rejection_note`). A receiver whose profile retains UIDs (PS3.15 E.3.9) cannot join. A
file whose header names no such study is answered A900 (DIMSE and STOW-RS)
and held (`join_refused`, with its cause), or, with `join_unknown`
NEW_STUDY, filed as a new study; a file of more than 1,000 UIDs, or whose
study changed or whose archived metadata cannot be read or is not the file
the archive wrote (neither its catalog digest nor the series' sealed
manifest, itself the one the catalog records, vouches for it, or it names
another study or series: cause `no_identity`), is found so only
after it was answered 0000 and is held the same way. A release of any hold
of such a file files it as a new study.

###### Rejection notes (IHE IOCM)

A Key Object Selection Document (1.2.840.10008.5.1.4.1.1.88.59) whose
document title is a PS3.16 CID 7010 code is read as a rejection note (IHE
RAD-66) only at a receiver whose rejection policy lists the caller
(Calling AE Title with an address range, an address range, or the
SHA-256 of a client certificate verified over TLS against the receiver's
client CA (PS3.15 Annex B), with or without a Calling AE Title; for STOW-RS
a key) and enables the title; from anyone else it is stored as an
ordinary instance and changes nothing. It is answered as any C-STORE:
0000 once it is whole on disk (A771 is not used: the archive decides after
its answer), and Storage Commitment reports it committed once archived.
After it is archived the instances its evidence names, in its own study
(and, by default, received through the same receiver), are hidden from
every read (C-FIND, C-MOVE, C-GET, QIDO-RS, WADO-RS):

| Title | Effect | Re-sent instance |
|---|---|---|
| 113001, 113037, 113038 | hidden until a person purges or undoes | 0000, then held in quarantine, no bytes kept |
| 113039 | deleted, the note with them, after the tenant's grace period | held while hidden; stored normally once purged |
| 131360 | undoes the deletes of the instances it names that earlier rejections of its own study made (through the same receiver, unless the scope is tenant), while none is purged; a rejection with every delete undone is undone, one partly undone stays applied | - |

Each instance is hidden by a delete of its own (that of a series' last
shown instance is a delete of the series), so notes naming parts of one
series do not block each other. An instance another correction covers
waits within the before-storage time, then is recorded blocked, naming
that correction.

At a receiver that de-identifies, the note's references are mapped as its
files' UIDs are, and the note is de-identified and stored as any instance.
A document whose title is one of these codes but which cannot be read as a
Key Object Selection (PS3.3 A.35.4), or names more instances than the archive
applies, is stored and changes nothing; the archive records that it was not
applied, as it does for one whose title cannot be read.
A reference not yet stored waits up to the policy's before-storage time
(1 hour by default, at most 24 hours). Held data and retention minimums
are never hidden by a note. Rejected instances stay hidden; no AE reads them
(no "regular use" view).

###### 4.2.1.4.3 Activity: Query/Retrieve

Off until the receiver's Query/Retrieve block turns it on. The block turns
on C-FIND, C-MOVE and C-GET each on its own, in the Patient Root and Study
Root models (both when neither is named), for the callers it lists.

###### Levels and keys

Matching is hierarchical (PS3.4 C.4.1.3.1.1), and relational (C.4.1.3.2.2) for
a requestor that proposes it by Extended Negotiation. A relational query may
hold keys of any level of its model and needs no unique key of the levels
above. A study prepared before its files is not matched until one is
archived. A key of a level above is matched and answered from that level's
values; a key of a level below selects the rows with one series, and one
image of that series, that holds for all of them, and is answered with no
value.

| Level | Unique key | Keys matched and returned |
|---|---|---|
| PATIENT (Patient Root) | Patient ID | Patient ID, Patient's Name, Patient's Sex; returned also: Number of Patient Related Studies, Number of Patient Related Instances |
| STUDY | Study Instance UID | Study Instance UID, Study Date, Study Time, Accession Number, Study ID, Patient ID, Patient's Name, Patient's Sex, Patient's Age, Study Description, Modalities in Study; returned also: Number of Study Related Series and Instances, Instance Availability |
| SERIES | Series Instance UID | Series Instance UID, Modality, Series Number, Series Description, and every attribute of the tenant's search tables (`nopacs search attributes`: Protocol Name, Body Part Examined, Manufacturer, Manufacturer's Model Name, Station Name, Sequence Name, Image Type, Scanning Sequence, Operators' Name, Magnetic Field Strength, Slice Thickness, Repetition Time, Echo Time, Flip Angle, Acquisition Date, Acquisition DateTime, and the study's and patient's above); returned also: Number of Series Related Instances, Instance Availability |
| IMAGE | SOP Instance UID | SOP Instance UID, SOP Class UID, Instance Number, Available Transfer Syntax UID, and the series' keys; returned also: Instance Availability |

Instance Availability is always `ONLINE`. Patient ID is the patient's label
in the archive, the value a QIDO-RS search answers, not the Patient ID the
modality sent. A key of a level above the one asked (which some viewers send)
is answered from that level's values and matched against them; Modality at
the STUDY level is read as Modalities in Study. A key the archive holds no
value of is answered with no value, and every match is then sent with status
FF01 (PS3.4 C.4.1.1.4, Table C.4-1), as is any sequence key.

###### Matching types (PS3.4 C.2.2.2)

| Type | Supported |
|---|---|
| Single value | yes; a person's name without regard to case, a space matching `^` too |
| List of UIDs (`\`) | yes, for a UID key; several values of another key are matched as any of them, an extension: Multiple Value Matching (PS3.4 C.2.2.2.8), where every value must match, is not agreed to, and without it the standard leaves such a key undefined |
| Universal (empty) | yes |
| Wildcard (`*`, `?`) | yes, anywhere in the value, on text keys; in a unique key above the level asked, refused A900 unless the query is relational; in a UID key always |
| Range (date, time, date-time) | yes, both bounds or either; a date or time key matches no row without a value |
| Empty value (`""`) | yes, an attribute with no value; read so for every caller, whether or not it proposed Empty Value Matching by Extended Negotiation, which PS3.4 C.2.2.2.7 requires first |
| Sequence matching | no: a sequence key is returned empty and the match marked FF01 |
| Combined date and time matching | when agreed by Extended Negotiation: a range of Study Date and one of Study Time with the same bounds given are one period, both ends in it, compared with their fraction of a second (an end without one covers its whole second); otherwise each is matched alone |
| Fuzzy semantic matching of names | when agreed by Extended Negotiation, by the rules below |

Fuzzy semantic matching (PS3.4 C.2.2.2.1.1) compares a name and a key
without case and without accents (Unicode full case folding, then canonical
decomposition without its combining marks). Any component group of the key
may match any component group of the name. Within a group each component of
the key must begin the component of the name, or match it as a pattern when
it holds `*` or `?`, with the family and given names in either order; an
empty component matches any. A key typed with spaces and no `^` is read both
as one component and as components in order. Names are not compared by sound.
A name of one component, or one typed with spaces and no `^`, is compared
with every row the other keys leave, so in an archive of more studies than
ten times `qr.max-matches` it ends A700 unless another key narrows it.

A relational IMAGE query reads every image of each series its keys select. A
key of the images (Instance Number, SOP Class UID) leaves out the series that
hold no such image; every image of the others counts toward the rows read.

An IMAGE key on an attribute with several values, such as Image Type,
matches an image when one of its values matches (PS3.4 C.2.2.3), and the
image is answered with all of them.

A key holds at most 64 values (100 for a UID key), each of at most 1024
bytes.

A date, a time or a number is compared by its value, as a QIDO-RS search
compares it. Every row the catalog finds is matched again by the library's
matcher, so what is answered is what the keys say. The identifier's
Specific Character Set is honored when the keys are read; answers are
written in UTF-8, with Specific Character Set `ISO_IR 192` when a value
needs it and none when all are ASCII.

###### C-FIND statuses

| Status | When |
|---|---|
| FF00 Pending | a match |
| FF01 Pending, warning | a match, with an optional key not matched |
| 0000 Success | every match sent |
| FE00 Cancel | a C-CANCEL came |
| A700 Out of resources | more than `qr.max-matches` (10,000 by default) matches, or ten times that many rows read; the caller past `qr.caller-finds-per-minute` (600) or `qr.caller-associations`; too many reads open; the Error Comment asks to narrow the query or try later |
| A900 Identifier does not match SOP Class | unless relational queries were agreed to, a key of a level below the one asked, or a unique key above the level that is a list or a pattern; a value its attribute cannot take (for example Study Date `2024XXXX`, or Study Time `1-2`, alone or combined with a date) |
| C000 Unable to process | a relational query not agreed to (a SERIES or IMAGE query without its study's unique key; a PATIENT query on Study Root, which is A900 when relational queries were agreed to); a caller the block does not list ("not permitted"); TLS required; a key with more or longer values than the bounds above, named in the Error Comment; the archive not ready |

Every refusal carries an Error Comment (0000,0902) of at most 64
characters that says why and never quotes a value of the identifier
(checked with findscu).

###### C-MOVE and C-GET

A retrieve names what it retrieves by unique keys: each one exact value, the
key of the level asked a list of UIDs at most, Patient ID one value; a
wildcard, a range or a universal key is refused A900. A Patient ID in a
Study Root retrieve is checked against the patient of what the identifier
names, and a mismatch refused A900. An Accession Number, which some
products send with a retrieve, does not select instances (a required key
of Table C.6-5, which PS3.4 C.2.2.1.2 keeps out of a retrieve's
identifier): an empty one is ignored, and one that is not the named study's
is refused A900. A UID key of a retrieve lists at most 10,000 UIDs; past
that the retrieve is refused C000 before anything is read.

- **C-MOVE destinations.** Only a DIMSE sender of the tenant that the block
  lists, found by its called AE title, which must be the Move Destination.
  Any other title is answered A801. A caller's rule may list fewer of them,
  or none; the first rule that matches a caller decides, whole, and another
  destination of the block is answered as a title nobody has, A801 with the
  same Error Comment (PS3.4 C.4.2.1.5). The sub-operations go on a new
  association made as that sender connects
  ([4.2.3](#423-c-move-sub-operation-scu-ae)). The archive never sends to an
  address a caller names.
- **C-GET.** Sub-operations go back on the caller's association, each instance
  on the context the caller proposed for exactly its class and stored syntax.
  A context that lists several transfer syntaxes is accepted in the first one
  listed that the archive supports, before any instance is known: a caller
  that lists Explicit VR Little Endian before an instance's stored syntax on
  one context receives that instance decoded, within `transcode.max-bytes`;
  one context per syntax, or the stored syntax listed first, keeps it as
  stored. A caller that proposes no SCP/SCU Role Selection is sent to all the
  same, on the storage contexts it proposed.
- **Bytes as archived.** Each instance's data set is sent as stored, read
  through checked reads (length and SHA-256), in its stored transfer syntax
  when the peer accepted a context of it. Otherwise the library decodes or
  re-encodes it losslessly on the best context the peer accepted for its
  class (Explicit VR Little Endian first); lossy encoding is never chosen,
  and the archive's copy never changes. Such an instance is read whole into
  memory first, within `transcode.max-bytes` (1 GiB, decoded size, read
  from the header when the catalog lacks it) and, for a C-GET, one
  `transcode.max-concurrent` place per instance (a C-MOVE takes none: it
  converts one instance at a time); one past the bound is not decoded.
  Video syntaxes (MPEG-2, MPEG-4 AVC/H.264, HEVC/H.265) are not decoded, nor a
  JPEG XL image using a coding feature the library refuses.

Each C-MOVE and C-GET is a job of the tenant with its counts, and an entry
of its audit log naming the caller, the level and the key tags (never their
values).

###### C-MOVE and C-GET statuses

| Status | When |
|---|---|
| FF00 Pending | sub-operations in progress |
| 0000 Success | every instance sent |
| B000 Warning | some instances failed; they are listed in Failed SOP Instance UID List (0008,0058) |
| FE00 Cancel | a C-CANCEL came; the instances not sent are reported remaining |
| A700 Out of resources | more than `qr.max-matches` instances, or too many reads open |
| A702 Out of resources, unable to perform sub-operations | no instance could be sent (where PS3.4 Table C.4-2 gives Cxxx, "Sub-operations Complete - All yielding Failure"; nopacs answers A702, which carries the counts of sub-operations); more than `qr.max-retrieves` (4) retrieves of the receiver at once; the caller past `qr.caller-associations`; a destination disabled |
| A801 Move destination unknown | a destination the block does not list, one the caller's own rule does not list, or one not marked to receive data archived as received when the block answers such data |
| A900 Identifier does not match SOP Class | as above |
| C000 Unable to process | a caller not listed, TLS required, the archive not ready, a metadata file that cannot be read |

###### 4.2.1.4.4 Activity: Storage Commitment

Off until the receiver's commitment block turns it on, for the callers it
lists (PS3.4 Annex J). An N-ACTION (Action Type ID 1) names 1 to 20,000
instances.

- **What committed means.** The tenant's catalog holds the instance whole:
  written to the receiver's storage, read back against its SHA-256, and not
  since marked damaged; with `--commit-protected`, every replica of its
  storage holds it too. A duplicate of an instance held counts as held. A
  file held in quarantine is not held. At a receiver that de-identifies,
  each UID is found by the same keyed remapping its reception used, and the
  report names each instance as the requestor did.
- **Same association.** The N-ACTION is answered 0000 at once. With
  `--commit-wait` (up to 60 seconds) the association is then held open, and
  the N-EVENT-REPORT follows on it as soon as every instance is decided, or
  when the wait passes (PS3.4 J.3.3; checked with pynetdicom on a receiver
  with a 30 s wait: a request of one held and one unknown instance answered
  0000 after 0.01 s, the report on the same association 30.0 s later listing
  one success and one Failure Reason 0112H). The association stays open up
  to the wait and 10 seconds more; requests the requestor sends meanwhile
  are served after the report. A report the requestor refuses there is
  tried again on a new association.
- **New association.** Otherwise, when the wait passes with instances
  undecided, or when the requestor ends the association before the report,
  the report is sent later on a new association
  ([4.2.4](#424-commitment-report-scu-ae)). A block with no wait and no
  sender for the requestor's title refuses the request; with a wait and no
  sender, what is undecided when the wait passes is reported failed on the
  association, and a report that association can no longer carry is given
  up.
- **Time.** An instance not held when the tenant's `commitment.timeout`
  (1 hour by default, 1 minute to 7 days) passes is reported failed.

###### N-ACTION statuses

| Status | When |
|---|---|
| 0000 Success | the request is kept; its report follows, on the association or a new one |
| 0115 Invalid argument value | no references, more than 20,000, a reference or Transaction UID that is not a UID |
| 0124 Not authorized | a caller the block does not list, or TLS required |
| 0213 Resource limitation | the archive not ready; the receiver holding 100 requests not ended, or 200,000 instances; the caller past `qr.caller-associations` |
| 0110 Processing failure | no destination for the requestor's title and no wait; a Transaction UID whose request, of this run or of another caller, has not ended; a request the library cannot read, such as an item of the Referenced SOP Sequence that is not a data set |

###### Failure reasons in the report

| Failure Reason | When |
|---|---|
| 0112 No such object instance | the catalog holds no instance of the UID, one a discard rule of the receiver dropped among them (PS3.4 J.3.3) |
| 0119 Class / Instance conflict | the catalog holds the instance, but under another SOP Class UID than the reference names |
| 0110 Processing failure | the catalog holds it but cannot vouch for it (marked damaged, or a replica not in step with `--commit-protected`), or its series' metadata file is missing or cannot be read, or holds no line for it (a line that records no class is checked against the instance's search row instead, and, where that holds none either, the instance is reported committed) |

###### 4.2.1.4.5 Activity: Modality Worklist

Off until the receiver's worklist block turns it on (PS3.4 Annex K). Steps
are given through the API by a platform, kept sealed, and answered only to
the callers the block lists, and of those only the steps of the scheduled
stations each caller's rule names. A study prepared before its files
([Storage](#studies-prepared-before-their-files)) is not a step and is not
answered here.

| Keys matched | How |
|---|---|
| Scheduled Station AE Title, Modality (in the SPS Sequence), Patient ID | single value only (a `*` is a character) |
| Patient's Name, Scheduled Performing Physician's Name | wildcards, without regard to case; a space asked matches a space or `^` stored (more than six spaces in one name are refused with A900: use a wildcard) |
| Scheduled Procedure Step Start Date and Time | ranges, combined into one period when both are ranges |
| SPS ID, Scheduled Station Name, SPS Location, SPS Status, Study Instance UID | as the library matches them |
| Accession Number, Requested Procedure ID | single value only |

Every other key asked is returned with the step's value, not matched. An
empty item of the SPS Sequence asks for the whole item. One response is sent
per step. Answers are written in the tenant's `worklist.charset`
(`ISO_IR 192` by default, or one single-byte set), in UTF-8 when the set
cannot hold a value. SPS Status is SCHEDULED, STARTED, COMPLETED or
DISCONTINUED as the step's MPPS moved it. A query naming a station the
caller may not see matches nothing.

###### Modality Worklist statuses

| Status | When |
|---|---|
| FF00 Pending | a match |
| 0000 Success | every match sent |
| A700 Out of resources | more than `worklist.max-matches` (500 by default) matches, more than 20,000 candidate steps read, or the caller past its bounds |
| A900 Identifier does not match SOP Class | an identifier the worklist model cannot read; a name with more than six spaces |
| FE00 Cancel | a C-CANCEL-FIND-RQ came: the query ends before every match is sent (PS3.4 K.4.1.3) |
| C000 Unable to process | a caller not listed, the worklist turned off, TLS required, the archive not ready |

###### 4.2.1.4.6 Activity: Modality Performed Procedure Step

Off until the worklist block turns MPPS on (PS3.4 Annex F). N-CREATE must
carry Performed Procedure Step Status `IN PROGRESS`, the PPS ID, Performed
Station AE Title, PPS Start Date and Time, Modality and a Scheduled Step
Attributes Sequence whose items name the Study Instance UID (at most 16
studies). An N-CREATE that names no SOP Instance UID is given one. An
N-CREATE with no data set (Command Data Set Type 0101H, PS3.7 10.1.5) is
answered 0120 Missing attribute, naming Performed Procedure Step Status
(checked with pynetdicom, given `None` as the data set). N-SET
moves it to `COMPLETED` or `DISCONTINUED`, after which it no longer changes.
Only the receiver that took an MPPS may change it. Nothing of the MPPS is
kept but its status, modality, discontinuation reason and the study, series
and instance UIDs mapped to those the receiver archives under. When a
completed MPPS's instances are all archived (or held in quarantine, or dropped by a rule of the receiver) the
archive reports the study complete.

N-GET, N-DELETE, N-EVENT-REPORT and N-ACTION other than a commitment
request are not served on a receiver.

###### MPPS statuses

Checked with pynetdicom.

| Status | When |
|---|---|
| 0000 Success | created or set |
| 0106 Invalid attribute value | an N-CREATE status other than IN PROGRESS; an N-SET status that is not one of the three; more than 16 studies |
| 0110 Processing failure, Error ID A710 | an N-SET of an MPPS already COMPLETED or DISCONTINUED |
| 0111 Duplicate SOP Instance | an N-CREATE of a UID the tenant holds |
| 0112 No such object instance | an N-SET of a UID the receiver does not hold |
| 0117 Invalid object instance | a SOP Instance UID that is not a UID |
| 0120 Missing attribute | a type 1 attribute missing, listed in the Attribute Identifier List |
| 0124 Not authorized | a caller not listed, the service off, TLS required |
| 0213 Resource limitation | the archive not ready, or the caller past its bounds |
#### 4.2.2 Sender AE

##### 4.2.2.1 SOP classes

Storage SCU for the classes of the instances a job sends; Verification SCU.

##### 4.2.2.2 Association policies

| Item | Value |
|---|---|
| Maximum PDU length proposed by a sender (C-STORE to a peer) | 131,072 bytes |
| Associations a sender holds | its `max_associations` (2 by default, 1 to 16), bounded by `sender.tenant-max-associations` (8) and `sender.max-associations` (32) |
| Asynchronous Operations Window | not proposed |
| Implementation identifying information | as in [4.2](#42-ae-specifications) |

##### 4.2.2.3 Association initiation policy

**Activity: send a job's instances.** A DIMSE sender sends a job's instances
by C-STORE, each as stored: its data set after the file meta information, on
a presentation context with exactly the class and the transfer syntax the
file names.

| Proposed presentation contexts | Value |
|---|---|
| Abstract and transfer syntaxes | one context per SOP class and stored transfer syntax met, at most 128 |
| Role | SCU |
| Extended negotiation | none |

Besides each stored syntax, the sender proposes Explicit and Implicit VR
Little Endian for each class (unless the sender says `transcode never`). An
instance whose stored syntax the peer did not accept is decoded, or
re-encoded losslessly into a syntax the peer accepted, and counted
transcoded with the syntax sent; never lossy. One past `transcode.max-bytes`
fails alone as too large to transcode; one that cannot be converted fails
alone, listed as not accepted. Each instance's
bytes are checked against the SHA-256 the catalog holds as they are read; a
mismatch aborts the association before the last byte, so the peer never
holds a damaged copy.

| Peer's C-STORE status | What the sender does |
|---|---|
| 0000 | counted sent |
| 0001, Bxxx | counted sent with a warning |
| 0111 Duplicate SOP Instance | counted sent with a warning when no correction ever changed the instance's bytes, or when this job or a job it retries already sent this same revision to this sender; otherwise listed refused, since the peer kept its own copy, which may be another revision (an instance whose edit was undone included: its first revision is back under the same UID) |
| A7xx | a temporary failure: the unit is tried again after a wait |
| any other failure | the instance is listed refused with its status |

**Activity: test a peer.** The sender tests a peer with C-ECHO.

It connects only to an address the installation's `sender.destinations`
allows, with the sender's connect timeout (30 s by default) for the
connection, the TLS handshake and the association, and its response timeout
(5 minutes) for each answer. A sender may send only data de-identified by
the archive unless an installation admin marks it to receive data archived
as received. A sender does not ask its peer for Storage Commitment.

##### 4.2.2.4 Association acceptance policy

A Sender AE accepts no association.

#### 4.2.3 C-MOVE sub-operation SCU AE

Sends the instances of a C-MOVE the receiver answers as the tenant's sender
the move names: its calling AE title (or the title the requestor called, when
the block's `move_as_called` says so), its TLS, its timeouts and rate, and
only to an address the installation's `sender.destinations` allows. The
association proposes one presentation context for each SOP class and
transfer syntax the retrieve holds, as SCU, with no extended negotiation; the
maximum PDU length it proposes is 131,072 bytes. Bytes are sent as described
under [C-MOVE and C-GET](#c-move-and-c-get). It accepts no association.

#### 4.2.4 Commitment report SCU AE

Sends a deferred N-EVENT-REPORT of the Storage Commitment Push Model on a new
association to the tenant's sender whose called AE title is the requestor's
Calling AE Title, among those the commitment block lists, made as that sender
connects. The archive opens that association but proposes the SCP role of
Storage Commitment by SCP/SCU Role Selection (PS3.4 J.3.3). The maximum PDU
length it proposes is 131,072 bytes. A report the requestor answers with a
failure status is not delivered. The report is tried again after 10 s, 30 s,
1, 5, 15 and 30 minutes, then hourly, for a day, then given up. It accepts
no association.

A deviation: PS3.4 J.3.3.1.2 expects a report on a new association to come
from the AE title the requestor called on the original one, the receiver's.
nopacs calls as that sender's calling AE title, or as the receiver's only
when the sender names none. A site whose requestor checks the title leaves
the sender's calling AE title empty, or sets it to the receiver's AE title.

#### 4.2.5 Node Query/Retrieve SCU AE

A tenant may query another archive, a *node*, and pull studies in from it
([Pulling](docs/use/pulling.md)). The maximum PDU length it proposes is
131,072 bytes; the associations a retrieve from a node holds are the node's
`max_associations` (2 by default, 1 to 16).

- **C-ECHO**, to test it.
- **C-FIND** in the node's model (Patient Root or Study Root), proposing
  Explicit VR Little Endian, Implicit VR Little Endian, Deflated Explicit VR
  Little Endian and Explicit VR Big Endian. A query past its limit of matches
  is ended by C-CANCEL. A match is at most 1 MiB.
- **C-MOVE**, Study Root, STUDY level, to the AE title of the tenant's
  receiver the node is configured with; the node must know that title and
  address, and the receiver must admit the node's storing title.
- **C-GET**, Study Root, STUDY level. For the SOP classes the node lists in
  SOP Classes in Study, one context of each class uncompressed and one per
  compressed syntax (JPEG Baseline, Extended, Lossless Process 14 and its
  Selection Value 1, JPEG-LS, JPEG 2000 lossless and lossy, RLE, Deflated);
  without that list, the library's common image classes in compressed
  syntaxes and its document classes uncompressed. Each storage class is
  proposed the SCP role. Each sub-operation is written as a whole Part 10
  file and handed to the receiver's pipeline; it is answered 0000 when kept
  and A700 when not.

What a node sends is de-identified by the receiver it lands through, as any
reception. Connections go through `sender.destinations`, with the node's TLS.
It accepts no association of its own; what a C-MOVE sends back arrives at the
receiver.

### 4.3 Network interfaces

#### 4.3.1 Physical network interface

TCP/IP, IPv4 and IPv6, on whatever interface the host provides. A receiver
listens on every address unless the server is given one to bind.

#### 4.3.2 TLS

A receiver may have TLS (the server requires TLS 1.2 at least, and
otherwise takes Go's default versions and cipher suites, checked with
openssl: TLS 1.2 and 1.3 negotiate; no PS3.15 Annex B profile is
claimed). Its certificate chain and key are files in the tenant's TLS
directory on the server. With a client CA file the receiver asks each caller
for a certificate and verifies one presented against it; a caller presenting
none is still admitted by a rule that names no certificate, so a modality
storing on the same port needs none, while a rule that names a certificate
admits only the leaf of a verified chain. A certificate the CA did not sign
fails the handshake. `--qr-require-tls`, `--commit-require-tls` and
`--wl-require-tls` refuse those services on plain TCP. A plain TCP caller
on a TLS port fails the handshake. An expired certificate takes the receiver
down; a changed client CA file restarts it, so a removed CA admits nobody
more.

A sender connects with TLS 1.2 at least, the peer's certificate verified
against the sender's CA file and host name, with an optional client
certificate. A node is reached with the node's TLS.

### 4.4 Configuration

#### 4.4.1 AE title and presentation address mapping

| AE | AE title | Address |
|---|---|---|
| Receiver AE | the receiver's `--aet`, its own on its port | the receiver's port, which other receivers of the tenant may share, one of the installation's `receiver.ports` for the tenant |
| Sender AE, C-MOVE sub-operation SCU, Commitment report SCU | the sender's calling AE title (the receiver's own for a C-MOVE of a block with `move_as_called`); the peer's called AE title | the sender's host and port, which `sender.destinations` must allow |
| Node Query/Retrieve SCU | the node's calling AE title; the node's called AE title | the node's host and port, which `sender.destinations` must allow |

#### 4.4.2 Parameters

| Parameter | Default | Range or note |
|---|---|---|
| `receiver.ports` | none | the ports the installation allots to each tenant's receivers |
| `--max-file-size` (a receiver's largest file) | 4 GiB | 1 KiB to 256 GiB |
| `receiver.header-limit` | 256 MiB | a header past it is held |
| `--sop-class` | the 194 classes of Table 4.2-2 | at most 512 |
| `--transfer-syntax` | the syntaxes of Table 4.2-3 | at most 64 |
| `qr.caller-associations` | 8 | 1 to 64 |
| `qr.caller-finds-per-minute` | 600 | |
| `qr.max-matches` | 10,000 | |
| `qr.max-retrieves` | 4 | retrieves of one receiver at once |
| `transcode.max-bytes` | 1 GiB | decoded size of one instance re-encoded |
| `transcode.max-concurrent` | the number of CPUs | instances held decoded at once |
| `commitment.timeout` | 1 hour | 1 minute to 7 days |
| `--commit-wait` | none | up to 60 seconds |
| `worklist.charset` | `ISO_IR 192` | or one single-byte set |
| `worklist.max-matches` | 500 | |
| a sender's `max_associations` | 2 | 1 to 16 |
| `sender.tenant-max-associations` | 8 | |
| `sender.max-associations` | 32 | |
| a node's `max_associations` | 2 | 1 to 16 |
| `sender.destinations` | none | the addresses senders, sub-operations and nodes may reach |
| a sender's connect timeout | 30 s | |
| a sender's response timeout | 5 minutes | |

Every setting is listed with its meaning in [the settings
reference](docs/reference/settings.md).

### 4.5 DICOMweb services

Each tenant serves QIDO-RS (PS3.18 10.6), WADO-RS (PS3.18 10.4: instances,
series, studies, metadata, frames, bulk data, rendered resources and
thumbnails) and STOW-RS (PS3.18 10.5) under `/tenants/<tenant>/dicom-web`,
with the API's keys, roles and audit. Searches match as C-FIND does; a
search of series or studies also takes SOP Class UID and Instance Number,
matched through the instance rows. A search with fuzzymatching=true (PS3.18
8.3.4.2) matches every person's name among its keys by the rules of fuzzy
semantic matching in 4.2.1.4.3, at the study, series and instance level; a
study matches when a series of it holds the name. Such a search reads
studies and series from the one archived last, passes over at most 10,000
rows that do not match, and reads the names of at most 100,000 series for a
search of studies; past that it is answered 200 with the matches
found and a Warning 299 header that says it stopped. fuzzymatching=false, or
none, matches as above;
instances are answered as stored, or converted without loss into a syntax
the request names; one that cannot be (no lossless target, a header marking
it lossy for a compressed target, its pixels decoded past
`transcode.max-bytes`) is left out and the answer is partial (206), 406 or
413 when every one is left out. A conversion that finds no free place among
the server's transcodes within 30 seconds is answered 503 with Retry-After
before the answer begins, and left out after. A copy decoded from a lossy
syntax carries Lossy Image Compression (0028,2110) 01 and, when absent, its
method (PS3.3 C.7.6.1.1.5). Frames are
answered as stored, or, when the request accepts no stored form, decoded to
application/octet-stream in Explicit VR Little Endian or encoded into the
compressed type it names: without loss, unless it names a lossy syntax and
the frames have not lost detail already. JPEG XL frames made this way, under
1.2.840.10008.1.2.4.110 and under .112 alike, are coded without loss; an
instance itself is converted into .110 and not into .112. A video instance (an MPEG-2, MPEG-4 AVC/H.264 or
HEVC/H.265 transfer syntax) holds one stream, its frame 1 (another number is
404): answered video/mp4 (H.264), video/H265 (H.265, an Annex B stream) or
video/mpeg (MPEG-2), per PS3.18 Table 8.7.3-5, put into that type without
decoding, or as stored when the request accepts application/octet-stream;
a stream of more than 2^20 fragments is 406 as video; no picture of a video
is drawn. Rendered resources of a study, a series,
an instance or a frame list (PS3.18 10.4.1.1.3) and thumbnails (PS3.18
10.4.1.1.4) are image/jpeg or image/png, with the query parameters window,
viewport, quality, iccprofile and annotation of PS3.18 8.3.5.1 (annotation
burned in; refused 403 to a masked key, as it draws the patient's
identifiers and the study date); image/gif is 406. A grayscale image of one
frame with no window and no VOI LUT, asked for with no window, is drawn from
its lowest to its highest modality value (a LINEAR_EXACT window, PS3.3
C.11.2.1.3.2); one of several frames over the range of its stored bits (the
identity VOI LUT, PS3.3 C.11.2.1.2.2). A request turns at most 256
frames into pixels, at most 128 MiB decoded a frame and 1 GiB in all (413
past them). A key made for an AI agent or another outside service (a masked key) is
answered 403, with the reason and what an administrator can do, and the
refusal is audited, for a rendered resource or thumbnail of an instance
whose pixels the archive does not know free of burned-in text (PS3.15
E.3.1): one archived as received or let through at risk by a pixel rule; one
whose archived header is at risk by Burned In Annotation (0028,0301) YES, a
secondary capture, or a modality or SOP class commonly drawn on, without
Burned In Annotation NO; or one whose Image Type (0008,0008) names a screen
save, a screen capture, a dose page or a report (SCREEN SAVE, SCREEN
CAPTURE, DOSE INFO, DOSE REPORT, REPORT) without Burned In Annotation NO.
The resources, media types and limits are in
[DICOMweb](docs/api/dicomweb.md).

Each tenant also serves the URI service, WADO-URI (PS3.18 9), at
`/tenants/<tenant>/wado`, answered by the code of the WADO-RS read that asks
the same, with its keys, roles, masked-key rules, bounds and audit.
requestType=WADO, studyUID, seriesUID and objectUID are required (400 when
one is missing or not a UID; 404 for an instance the tenant does not hold).
contentType=application/dicom (PS3.18 9.4) answers the instance in the
syntax transferSyntax names, or in Explicit VR Little Endian when it names
none, converted without loss as WADO-RS converts (406 when it cannot be),
its media type without the transfer-syntax parameter (PS3.18 9.1.3).
image/jpeg, the default rendered type (PS3.18 Table 8.7.4-1), and image/png
(PS3.18 9.5) draw the frame frameNumber names, or the one frame of a
single-frame image (406 for several frames without frameNumber), with rows
and columns as the viewport (both or neither, 400 otherwise), region,
windowCenter and windowWidth as a linear window, imageQuality and
annotation. charset is ignored. anonymize=yes is 400 (an instance is
archived as its receiver's profile made it, and no second de-identification
is made at a read), as is a presentation state (presentationUID,
presentationSeriesUID); every other media type, image/gif and the types of
reports and documents among them, is 406.

STOW-RS answers each part refused with a Failure Reason (0008,1197) in the
Failed SOP Sequence (PS3.18 Annex I.2). PS3.18 I.2.2 allows codes beyond
its own when the conformance statement defines them; 0111 and D001H are such uses.

| Failure Reason | Meaning | When nopacs sends it |
|---|---|---|
| A700 | Refused: out of resources | The archive cannot take the part now (for example a quota is reached, or, at a receiver that joins results, the study a part names could not be looked up, or, at a receiver with discard rules, the part could not be judged by them: a request none of whose parts was stored for that reason is answered 503 with `Retry-After`), or the part is larger than the receiver's largest file; the client keeps its copy and may send it again |
| A900 | Data Set does not match SOP Class (PS3.18 Table I.2-2, A9xx); nopacs' own use: the Study Instance UID does not match | The request stores into one study and the part belongs to another; or, at a receiver that joins results to their archived study, the part names no study it can join it to (the part is held in quarantine, `join_refused`) |
| C000 | Cannot understand | The part is not a DICOM file, its media type is not `application/dicom`, or its four placing UIDs cannot be read or are not well formed |
| 0110 | Processing failure | The part could not be kept for any other reason |
| 0111 | Duplicate SOP Instance (PS3.7), used here as an implementation-specific STOW-RS code | The archive already holds the part's SOP Instance UID as another file or under another study or series. The part is held in quarantine for a person and is not archived. It is never sent by a receiver that de-identifies, so the archive's UIDs are not disclosed |
| D001H | nopacs' own code: dropped by a rule of the receiver | A discard rule of the receiver holds for the part, so the archive did not keep it, by its admin's choice. Sending it again changes nothing. The request is answered 202 when another part was stored, 409 when none was |

A request into one study may give the labels its files are archived under in
two request headers of nopacs' own, `Nopacs-Patient-Label` and
`Nopacs-Study-Label` (the study's only with the patient's), each the
percent-encoded UTF-8 of one label (RFC 9110 5.5, RFC 3986 2.1). PS3.18 10.5.1
defines no field for them, and a client that sends neither sees no difference.
A request whose labels cannot be read is answered 400; one with a masked key,
403; and one whose labels the receiver does not accept, or that the study or
another study is in the way of, 409. Each of these is a JSON message in place of
the Store Instances Response Module, and no instance of the request is stored.
An answer to a request whose labels were taken has the header `Nopacs-Labels`
with the value `accepted`. The labels are kept as a prepared study
([Storage](#studies-prepared-before-their-files)), which no search or
retrieve answers until a file of it is archived.

A key that holds the uploader role (a key that can only upload) is answered
without Retrieve URL (0008,1190), in the answer and in each Referenced SOP
Sequence item: PS3.18 10.5.3 gives it for the resource stored, which that key
may not read. Each stored part is still named by its SOP Class and SOP
Instance UID, and the duplicate count and 0111 are answered as to any key.

The answer for 0111 is best effort: it is made from a read before the part
is claimed, so an undo or a delete in between can make it differ from what
becomes of the part.

A request the archive cannot take now (a disk below its free-space reserve,
a catalog rebuild, a storage switch, an incoming limit, or a stopping
receiver) is answered 503 with `Retry-After: 60` and a plain-text sentence.
The response header `Nopacs-Refusal-Reason` holds a fixed token:
`storage_nearly_full`, `incoming_nearly_full`, `rebuilding`, `switching`,
`over_limit` or `stopping`. The first two do not clear until space is freed
or the reserve is lowered.

## 5 Media interchange

nopacs writes and reads DICOM file-sets (PS3.10 chapters 8 and 9) from the
command line; the server writes no media.

- **File-set Creator.** `nopacs dataset download --layout media` (or
  `bagit,media`) writes the instances as archived at File IDs under
  `DICOM/` (up to eight components of up to eight characters from A to Z,
  0 to 9 and underscore, PS3.10 8.2) and a `DICOMDIR` with patient, study,
  series and image records, written last and only when every file is
  whole. The set claims the transfer syntax rule of the general-purpose
  media profile (STD-GEN-CD, PS3.11 Annex D) only when every instance is in
  Explicit VR Little Endian, which `--media-syntax explicit` asks the
  server for (a lossless conversion); otherwise it claims no profile and
  lists the syntaxes it holds. Checked with pydicom's `FileSet`, dcmtk
  `dcmdump` and `dcmmkdir` (`+A` appends; `-Pgp` accepts an explicit set).
- **File-set Reader.** An import receiver with the `dicomdir` layout reads a
  `DICOMDIR` and hands in the files its in-use records name; each File ID is
  checked against the same rule before any file is opened (matched
  case-insensitively, an ISO 9660 `;1` suffix tolerated). Files the index
  does not name are skipped as `not_in_dicomdir`, a named file that is
  missing as `missing_file`, an unsafe File ID as `bad_file_id`; an
  unreadable `DICOMDIR` fails the job before any file is read.
- **Record types.** Each instance gets the directory record type of its SOP
  class (PS3.3 F.4 and F.5): IMAGE, SR DOCUMENT, PRESENTATION, WAVEFORM, RT
  DOSE, SEGMENTATION and the rest, and PRIVATE for a class the standard does
  not hold.

## 6 Support of character sets

Files are stored with the bytes and the Specific Character Set they came
with; nothing is converted on receipt or on sending. The catalog, the
search tables and de-identification read text through the library, which
decodes the character sets of PS3.3 C.12.1.1.2: the default repertoire,
the single-byte sets (`ISO_IR 100`, `101`, `109`, `110`, `126`, `127`, `138`,
`144`, `148`, `166`, `13`), their ISO 2022 forms with code extensions
(including `ISO 2022 IR 87`, `149`, `159` and `58`), `ISO_IR 192` (UTF-8),
`GB18030` and `GBK`. A C-FIND identifier is read in its own character set;
C-FIND answers are UTF-8 ([C-FIND](#c-find-statuses)); worklist answers follow
`worklist.charset`.

## 7 Security

### 7.1 Security profiles

TLS on receivers, senders and nodes, TLS 1.2 at least
([4.3.2](#432-tls)): mutual TLS on receivers through a client CA file and
callers named by certificate digest. On the network the API is served over
TLS, with keys.

### 7.2 Association-level security

As in [who is admitted](#who-is-admitted): closed by default;
Query/Retrieve, commitment and worklist callers named by address range or
certificate, never by AE title alone; per-caller bounds; every refusal
audited and reported as an event.

### 7.3 Application-level security

- **De-identification on receipt (PS3.15 Annex E).** A receiver that
  de-identifies applies a stored profile version to every file before any
  byte of it reaches a storage. A profile is built from the bases the
  server ships, the Basic Application Level Confidentiality Profile
  (`annex-e/basic:2026d`) and its options (Clean Descriptors, Clean
  Graphics, Clean Pixel Data, Clean Recognizable Visual Features, Clean
  Structured Content, Retain Device Identity, Retain Institution Identity,
  Retain Longitudinal Temporal Information with Full or Modified Dates,
  Retain Patient Characteristics, Retain Safe Private, Retain UIDs), and a
  person's own rules. Clean Structured Content Option: the Content Sequence
  items are processed by concept name per Table E.3.4-1 on top of the basic
  profile, items of concepts it does not list by their value type (a text
  cleaned, a name a dummy, a date by the date option, a UID remapped); the
  value of a removed item that names a person, an organization, a device or
  a place, or identifies, is searched for in what the file keeps; code 113104
  is recorded beside 113100. A value element an item holds beside the one its
  Value Type (0040,A040) declares, or in an item with none, and every one of the
  root, is processed by its own kind in the same way; a Text Value (0040,A160) in
  no content item, the items of sequences other than Content Sequence,
  Acquisition Context Sequence and Specimen Preparation Step Content Item
  Sequence among them (Protocol Context Sequence (0040,0440)), is cleaned, or
  removed without the option; in the cells of a
  TABLE item (PS3.3 C.18.10) Selector UC Value (0072,006F) is cleaned, or emptied
  without the option, and Selector UI Value (0072,007F) remapped. Referenced Content Item
  Identifier (0040,DB73) is rewritten when the removal of items moves the item
  it names, and a content item or table cell whose identifier names no item left
  in the report is removed (from any other item the identifier alone).
  Concepts are matched under their current codes and the retired ones PS3.16 gives an equivalence for (Annex O, Table O-1; Annex
  D, Table D-1), NCDR's by Coding Scheme Version 2.0b or none. No code of CID
  7050 is recorded when a person's own rule keeps, or only cleans, the value of
  an item the table removes or replaces or the text, UID or bytes of a table's
  cell, keeps the year of its date, or cleans a report the basic profile alone gives
  a dummy. Under the basic profile alone, a report's items
  are kept as dummies of themselves and an item the table does not list is
  removed unless it is a container. UIDs are remapped by a key of the tenant (`2.25.`
  UIDs). The result is read again for every name, identifier, date and UID
  the profile removed; a file in which one is found again, which the
  profile cannot process, whose pixels may carry burned-in text no rule
  covers, or whose compressed pixel data holds segments that are not
  searched, is held in quarantine and never archived as it is. A Deflated
  file is held at such a receiver, since the check cannot read it.
  [De-identification](docs/concepts/deidentification.md) and
  [profiles](docs/use/profiles.md) say more.
- **As received.** A receiver that archives as received keeps the file as
  sent; it needs an installation admin's setting on the tenant, and its
  data is left out of every Query/Retrieve answer and retrieve unless the
  block says `--qr-allow-identified`.
- **What is logged.** Logs carry no AE title, address or UID; audit entries
  and events carry the caller's AE title and address and the key tags of a
  query, never a value of a file. A C-FIND that ends normally with no match
  and repeats the one before is counted in an entry, not written as its own.
- **Audit Trail Messages (PS3.15 A.5).** `nopacs audit export --format
  dicom` writes XML Audit Trail Messages built from the audit log: DICOM
  Instances Accessed, Query, DICOM Instances Transferred, Begin Transferring
  DICOM Instances, Data Import, Data Export, DICOM Study Deleted, Patient
  Record, Procedure Record, Security Alert, Audit Log Used and Application
  Activity. The messages are validated against the schema of A.5.1.1 with
  jing and xmllint. They carry the archive's identifiers (patient and study
  labels, the archived Study Instance UID when readable, key id and holder,
  AE titles as `AETITLES=`, address) and never an original identifier,
  secret, disk path or query value. Differences: the Query participant
  carries the keys of the search as text, not the encoded query data set;
  and one message may stand for several identical queries or reads, those
  the audit log counted instead of writing: the Participant Object of the
  audit entry then carries their number, not counting this one, as the
  detail `repeated_reads`.
  Per A.5.3: a DIMSE C-MOVE or C-GET names each study it planned as a
  Participant Object (the Study Instance UID label, then its patient), at
  most what one detail holds, with the total; a STOW-RS request is DICOM
  Instances Transferred (EV 110104, action C), the key and its network
  address as the source and the receiver as the destination; a
  de-identifying receiver's gathering of a held file for defacing is DICOM
  Instances Accessed (EV 110103, action U), with the application as the
  participant; a batch send is Begin Transferring DICOM Instances
  (EV 110102). The STOW-RS and defacing messages name no Study or Patient
  object. Delivery over syslog and TLS (the
  ATNA transport) is not provided; an administrator exports the files.

## 8 Annexes

### 8.1 IOD contents

#### 8.1.1 Created SOP instances

The archive stores no new kind of object; it keeps what it receives, changed
only by de-identification. What an archived file contains, at a receiver
that de-identifies: the data set as the profile left it, with
Patient Identity Removed (0012,0062) `YES`, De-identification Method
(0012,0063) naming the profile's bases, the profile version and the versions
of nopacs and go-dicom, De-identification Method Code Sequence (0012,0064)
with the codes of CID 7050, one for each base (none when a person's own
rule keeps what a base removes or changes), Clean Structured Content's only
beside the basic profile's, and
Clean Pixel Data's only where a pixel rule filled the image (checked with
pydicom on an instance retrieved by C-GET), and, when dates are kept or shifted,
Longitudinal Temporal Information Modified (0028,0303) saying which.

Where defacing is on for the series (the tenant's setting `deface`, the
receiver's or the route's choice), a head MR or CT image has the face and
ears filled with the background, is written uncompressed, and
De-identification Method (0012,0063) gains the defacing method's value and
De-identification Method Code Sequence (0012,0064) the code 113102 (DCM,
Clean Recognizable Visual Features), checked with pydicom and dcmdump on
files received by storescu; Patient Identity Removed is left as the profile
wrote it. The method and the code are added only to instances a profile
de-identified: an instance archived with its identifiers is defaced but
carries no de-identification record (PS3.15 E.1.1).

#### 8.1.2 Usage of attributes from received IODs

Patient ID and Patient's Name hold what the profile left (empty under the
basic profile); the archive's own patient label is answered as Patient ID by
C-FIND and QIDO-RS. Icon images and pixel data inside sequences are always
removed.

### 8.2 Data dictionary of private attributes

nopacs defines no private attribute. The basic profile removes the private
attributes of a received file unless the Retain Safe Private option or a
rule keeps them.

### 8.3 Coded terminology and templates

De-identification Method Code Sequence (0012,0064) holds codes of CID 7050
(PS3.16), one for each base of the profile, none when a person's own rule
keeps what a base removes or changes, Clean Structured Content's only
beside the basic profile's, and
113102 for a defaced image. No template is created.

### 8.4 Grayscale image consistency

Not applicable: the archive displays no image.

### 8.5 Standard extended, specialized and private SOP classes

A DIMSE receiver may take C-STORE of a SOP class this version does not know
(a vendor's private class, or a storage class of a later edition), when its
accept_unknown_classes option is on; it is off by default, and such a
context is then refused at association negotiation (PS3.8 9.3.3.2). A
context of an unknown class serves C-STORE only: any other request on it is
answered Unrecognized Operation (0211H, PS3.7 C.5.23). The file is kept as
sent and placed by its study, series and instance UIDs.

### 8.6 Private transfer syntaxes

A DIMSE receiver may take a storage context in a transfer syntax this
version does not know, such as a vendor's private one, when its
accept_unknown_syntaxes option is on; it is off by default, and such a
syntax is then refused at negotiation (PS3.8 9.3.3.2,
transfer-syntaxes-not-supported). The file is kept byte for byte in that
syntax and never de-identified: at a receiver that de-identifies it is
quarantined (deid_failed).

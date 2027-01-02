# Query/Retrieve: viewers and workstations that ask the archive

<!-- description: DICOM Query/Retrieve in nopacs: answer C-FIND, C-MOVE and C-GET from viewers, workstations and other archives. -->

[Documentation index](../README.md) · [Receiving](receiving.md) · [Searching a tenant](searching.md) · [Sending data on](sending.md) · [Settings](../operate/settings.md) · [Commands](../reference/commands.md)

A viewer, a workstation or another archive often finds studies with
DICOM's own Query/Retrieve service (PS3.4 Annex C): a *C-FIND* asks which
patients, studies, series or images match some keys; a *C-MOVE* asks the
archive to send them to a node the caller names by AE title; a *C-GET* asks
for them back on the caller's own association. A DIMSE receiver of a tenant
can answer these for the tenant, on its own AE title and port, so a site
configures one AE title per archive, as it does for storing.

It is off until a person turns it on, and closed apart from storing: a
modality allowed to send files is not thereby allowed to read the archive.

## Turning it on

The receiver's *Query/Retrieve block* turns on C-FIND, C-MOVE and C-GET, each
on its own, in the Patient Root and Study Root models (Patient/Study Only,
which the standard retired, never), for the callers it lists:

```sh
nopacs receiver update lab1 scanner --qr-find --qr-move --qr-get \
    --qr-caller VIEWER@10.20.0.0/24 --qr-caller WS1@10.20.0.31/32 \
    --qr-destination viewer
```

- Any `--qr-*` flag sets the whole block; the services left out are off. With
  neither `--qr-patient-root` nor `--qr-study-root`, both models are answered.
- `--qr-caller` admits a caller to query and retrieve, written `TITLE@CIDR`
  or `@CIDR`, or by client certificate (below). An AE title alone is
  refused ([Who may query](#who-may-query)). An empty list admits nobody. A caller the block
  lists may query without being admitted to store, and a caller admitted to
  store may not query unless the block lists it: each caller negotiates only
  the SOP classes it may use, and a C-STORE from a caller admitted only to
  query is refused (`0124`).
- `--qr-destination` names a DIMSE sender of the tenant that a C-MOVE may send
  to. A C-MOVE names its destination by AE title alone (PS3.4 C.4.2.1.3): the
  listed sender whose *called AE title* it is receives the instances, sent as
  that sender sends (its calling AE title, its TLS, its timeouts, its rate,
  and only to an address `sender.destinations` allows). A caller may be given
  fewer of them ([one caller less than another](#giving-one-caller-less-than-another)).
  Any other title is
  answered `A801`, move destination unknown: the archive never sends to an
  address a caller names. Two listed senders may not share a called AE title,
  and a sender a block lists cannot be removed until the block no longer
  names it.
- `--qr-move-as-called` makes a C-MOVE call its destination under the AE
  title the caller called, which is the receiver's own (`--aet`), in place of
  the sender's calling AE title: for a destination that takes instances only
  from the title it asked. Everything else of the sender holds either way.
- `nopacs receiver update lab1 scanner --no-qr` removes the block.

The block is refused, as a precondition, while one of the search attributes
that serve the required keys is still being filled (`nopacs search
attributes` shows them). On a tenant that holds data archived as received,
or has a receiver that archives as received, a block without
`--qr-allow-identified` is taken and leaves that data out of every answer and
every retrieve: a C-FIND at the patient, study, series and image levels
answers none of it, and a C-MOVE or C-GET sends none of it, since a DIMSE
caller has no key that could be masked. A study or series that holds an
instance archived as received is left out whole.

### Check it with dcmtk

From the host `VIEWER` is allowed to call from, ask for each study's UID, modalities
and series count:

```sh
findscu -S -aet VIEWER -aec NOPACS -k QueryRetrieveLevel=STUDY \
    -k StudyInstanceUID -k PatientID -k ModalitiesInStudy -k NumberOfStudyRelatedSeries \
    127.0.0.1 11411
```

Each match is one data set. This one is from a receiver that de-identifies, so
the Patient ID is the patient's label and the UID is the archived (remapped) one:

```text
I: Find Response: 1 (Pending)
I: (0008,0052) CS [STUDY ]                                 #   6, 1 QueryRetrieveLevel
I: (0008,0061) CS [CT]                                     #   2, 1 ModalitiesInStudy
I: (0010,0020) LO [pat-z2phyt7eycpxkzk2]                   #  20, 1 PatientID
I: (0020,000d) UI [2.25.146966540472752208322351042864578664789 ] #  44, 1 StudyInstanceUID
I: (0020,1206) IS [1 ]                                     #   2, 1 NumberOfStudyRelatedSeries
```

Retrieve a study with its UID from that answer. `getscu` asks for it on its own
association, `movescu` asks the archive to send it to the sender whose called AE
title is the one you name with `-aem`:

```sh
getscu -S -aet VIEWER -aec NOPACS -od ./got \
    -k QueryRetrieveLevel=STUDY -k StudyInstanceUID=<UID> 127.0.0.1 11411
movescu -S -aet VIEWER -aec NOPACS -aem VIEWER \
    -k QueryRetrieveLevel=STUDY -k StudyInstanceUID=<UID> 127.0.0.1 11411
```

A destination no listed sender answers to is refused, and `movescu` says
`Move response with error status (Refused: MoveDestinationUnknown)` (`A801`).
A retrieve takes unique keys only: a key such as Modalities in Study in a
C-GET or C-MOVE identifier is refused with `A900` (dcmtk prints `Error:
DataSetDoesNotMatchSOPClass`). Find the study with a C-FIND, then retrieve it by
its UID. Each retrieve is a job: `nopacs job list lab1` shows it as `c-move
scanner1` or `c-get scanner1`.

## Who may query

A C-FIND answers patients' archived names and labels; a C-MOVE sends whole
studies. So who may ask is decided more strictly than who may store:

- **A caller is more than an AE title.** An AE title is a label any program
  may send. A Query/Retrieve caller is named by the address range it calls
  from (`TITLE@CIDR`, `@CIDR`) or by the client certificate it proves itself
  with; a rule of an AE title alone is refused. A range without a
  certificate is at most an IPv4 `/8` or an IPv6 `/32`: a caller from
  anywhere (`/0`, or any wider range) is admitted only by its certificate.
  A site's network is not a trust boundary: list the narrowest range, `/32`
  for one workstation.
- **Mutual TLS.** For any caller outside the site's own network, give the
  receiver TLS with a client CA file and name each caller by certificate
  (the recipe below). The receiver then asks each caller for a certificate
  and verifies one presented; a caller with none is still served what a rule
  without a certificate admits, so a modality storing on the same port
  needs none. `--qr-require-tls` refuses Query/Retrieve on plain TCP. The
  client CA file is read when the receiver starts; a changed file (a CA
  added, or removed to revoke the callers it signed) restarts the receiver
  within the supervisor's next check, so a removed CA admits nobody more.
- **Who may change it.** Setting or changing a block, or the receiver's
  client CA file, needs admin on the tenant and is refused to a masked key,
  since they say who may read and where data may go. A block with
  `--qr-allow-identified`, and every change of one that has it, also needs
  what a sender's `allow_identified` needs: admin on the installation, or
  the local operator; such a block lists only senders marked
  `allow_identified` as destinations (checked again at each C-MOVE), and
  each keeps that mark's guard: it is pointed elsewhere only by whoever may
  set the mark. Each change's audit entry names the block's callers and
  destinations, and whether it moves as called, before and after; a list too long for one detail is recorded
  by its count and the SHA-256 of the whole list (its items joined by `,`),
  with as much of it as the entry holds in numbered details.
- **Several sites.** Every caller a receiver lists may move to every
  destination it lists (always the tenant's own senders, never an address a
  caller names), unless the caller's rule names its own
  ([below](#giving-one-caller-less-than-another)). To keep more than the
  destinations apart, such as the services each site may use, give each site a
  receiver of its own: on one port with an AE title each
  ([several receivers on one port](receiving.md#several-receivers-on-one-port)),
  or on a port each.
- **Bounds per caller.** One caller (by its certificate when it presents
  one, otherwise by its address, an IPv6 address by its `/64`) may hold
  `qr.caller-associations` (8) Query/Retrieve associations open and make
  `qr.caller-finds-per-minute` (600) C-FINDs a minute. Past them a C-FIND
  is answered `A700` and a retrieve `A702`. Both settings are the
  installation's admin's to set on a tenant. A rule may have a limit of its
  own beside them ([below](#giving-one-caller-less-than-another)).
- **Seen.** Every refused attempt (a caller not listed, plain TCP where TLS
  is required, a bound passed) is an entry of the tenant's audit log and an
  event `qr_refused` (`nopacs tenant watch lab1 --type qr_refused`, and webhooks):
  the first at once, then at most one a minute for a caller's refusals of
  one kind, its count saying how many it stands for; a receiver writes at
  most 60 such events a minute, keeps at most 4,096 callers apart (the rest
  counted together, unnamed), and writes them behind its callers, in a
  queue of 256 that drops, and counts, what does not fit.
- **A caller that disappears or hangs.** A caller that aborts the
  association or drops its connection (a reset, a closed socket) ends its
  query or retrieve at once, audited, its association freed. One still
  connected that stops taking anything (a hung viewer) is ended the same
  way once it has taken nothing for 60 seconds: for a retrieve, no byte of
  the instance being sent, and ten minutes while an instance decoded for it
  is sent from memory.

### Giving one caller less than another

A caller's rule may name its own C-MOVE destinations and its own limit of
associations. Write them after the caller in `--qr-caller`:

```sh
nopacs receiver update lab1 scanner --qr-find --qr-move \
    --qr-destination site-a --qr-destination site-b \
    --qr-caller SITEA@10.20.0.0/24+to:site-a \
    --qr-caller SITEB@10.30.0.0/24+to:site-b+max:2 \
    --qr-caller KIOSK@10.40.0.5/32+to: \
    --qr-caller ADMIN@10.50.0.5/32
```

| Written | The callers the rule admits |
|---|---|
| no `+to:` | may move to every `--qr-destination` of the block |
| `+to:NAME`, repeated for more | may move to those alone, each one of the block's |
| `+to:` with no name | may move nowhere: every C-MOVE is answered `A801` |
| no `+max:` | have no limit but the receiver's (64) and `qr.caller-associations` |
| `+max:N`, 1 to 64 | hold at most N associations that ask for Query/Retrieve, all of them together |

- **The first rule that matches decides, whole.** When several rules match a
  caller, the first in the order given says where it may move and how many
  associations it holds; what a later rule says is never added. Put a narrow
  rule before a wide one, and read below who it holds: after `@10.0.0.0/8`, a rule for `SITEA@10.20.0.0/24`
  decides nothing.
- **A destination that is not the caller's own is answered as one that does not
  exist**, `A801` with the same Error Comment (PS3.4 C.4.2.1.5), so the caller
  does not learn that another site's is there. The tenant's audit log says
  which it was.
- **An association past `+max:N` is rejected** before anything is negotiated, as
  transient, local limit exceeded (PS3.8 Table 9-21): the caller may try again.
  It is counted from when it is admitted until its connection ends, whether it
  is released, aborted or dropped, or until it is rejected for another reason.
  An association that proposes no Query/Retrieve class, such as the same host's
  stores, is not counted.
- **A narrow rule holds a caller only if no later rule admits the same address
  without that rule's certificate or title.** With `SITEA+sha256:3f2a...+to:site-a`
  followed by `@10.0.0.0/8`, the holder of that certificate calls from 10.20.0.7
  without presenting it, or under another AE title, and has all the second rule
  gives. So does a caller of `SITEA@10.20.0.0/24+to:site-a` under another title:
  any program may send any AE title. To hold a caller, leave every address it can
  call from out of the rules that give more, or name every caller by its
  certificate.
- **The limit is the rule's, not each caller's.** One host in a rule's range can
  use up all its places. Give `+max:N` to a rule of one host (`/32`, or an IPv6
  `/128`) or of a certificate where callers must not crowd each other out.
- **An association that proposes storage and Query/Retrieve together** is counted,
  and past the limit is refused whole, its storage with it.
- In the contract these are `CallerRule.move_destinations` and
  `CallerRule.max_associations`. A `move_destinations` that is present and empty
  is no destination; one left out is all of the block's. A `max_associations` of
  0 is refused.

The block is always written whole, so a command line, client or program from
before these settings (1.2.0 or earlier) that changes the block removes them from
it, and its callers then have all the block has: change it with the version the
server runs. A server of 1.2.0 or earlier never reads them: it does not open a
tenant's database, or restore a backup of it, once a newer version has changed it
([upgrading](../operate/upgrading.md)).

### Mutual TLS, step by step

1. Put the receiver's certificate chain and key, and the PEM file of the CA
   that signs your callers' certificates, in the tenant's TLS directory on
   the server, `<data directory>/tls/<tenant>/`.
2. Give the receiver TLS with the client CA file:

   ```sh
   nopacs receiver update lab1 scanner --tls-certificate-file server.pem \
       --tls-private-key-file server.key --tls-client-ca-file clients.pem
   ```

3. Read the SHA-256 of each caller's certificate, in lowercase without
   colons:

   ```sh
   openssl x509 -in viewer.pem -noout -fingerprint -sha256 | cut -d= -f2 | tr -d : | tr A-F a-f
   ```

4. Name each caller by it, and require TLS:

   ```sh
   nopacs receiver update lab1 scanner --qr-find --qr-move \
       --qr-caller VIEWER+sha256:3f2a...e9 --qr-require-tls --qr-destination viewer
   ```

5. Check it from the caller with dcmtk:

   ```sh
   findscu -S -aet VIEWER -aec ARCHIVE +tls viewer.key viewer.pem +cf ca.pem \
       -k QueryRetrieveLevel=STUDY -k StudyInstanceUID archive.example 11112
   ```

   Without `+tls` (or with a certificate the block does not name) the
   association is rejected, and the refusal is in `nopacs audit list
   --tenant lab1` and on `nopacs tenant watch lab1 --type qr_refused`. A
   certificate the CA did not sign fails the TLS handshake itself, which the
   receiver reports as `association_failed` (`tls_failed`).

DICOMweb with keys and grants stays the way for platforms and programs: a
key can be masked, scoped to a tenant and revoked; a DIMSE caller cannot.

## What a query matches and answers

Matching is hierarchical (PS3.4 C.4.1.3.1.1): a query below the top level
carries the unique key of each level above as one value. What desktop
viewers send beside that is answered, as the standard lets an SCP treat keys
of other levels as keys it does not support (C.2.2.1.3, C.4.1.1.4):

- A key of a level above the one asked (Horos opens a study with a SERIES
  query that carries the study's keys; Slicer sends the patient's) is
  answered with the parent's value, and when it has a value, matched against
  it; one the archive keeps no value of is answered empty, each match `FF01`.
- Modality at the STUDY level is read as Modalities in Study, and answered
  as both.
- An IMAGE query with the study's UID and a universal series UID (Horos
  lists a study's images so) answers every image of the study, each with its
  Series Instance UID.
- Patient ID in a Study Root C-MOVE or C-GET (Slicer sends one) is checked
  against the patient of what the identifier names: a mismatch is `A900`.
- Accession Number in a C-MOVE or C-GET (Orthanc sends one with each study
  it retrieves) is no unique key (PS3.4 C.6.2.1.2), so it does not select
  what is sent: empty, it is ignored; with a value, it is checked against the
  study the identifier names, and a mismatch is `A900`.
- A unique key above the level that is a list or a pattern stays `A900`.
  A PATIENT query on Study Root, and a SERIES or IMAGE query without its
  study's UID, are answered `C000` with an Error Comment saying so, as
  dcmqrscp answers them, unless the viewer agreed relational queries with the
  archive (below).

### What a viewer can agree with the archive

A viewer may propose more than this when it connects (Extended Negotiation,
PS3.4 C.5.1.1). Nothing is configured on the archive: it agrees to each of
these, for C-FIND, with a viewer that asks for it, and changes nothing for
one that does not.

- **Relational queries.** A query may hold keys of any level and leave out the
  unique keys above: every MR series of a day, or one image by its UID alone.
  A key of a level below selects the studies that have such a series or image
  and is answered empty. A PATIENT query on Study Root stays refused, now
  `A900`: that model has no patient level.
- **Combined date and time.** A range of Study Date and one of Study Time are
  one period: 1 January to 2 January with 22:00 to 02:00 is those four hours.
  Both ends are in the period, compared with the fraction of a second they
  and the study hold; an end written without one covers its whole second.
  Without it each is matched alone, and "the last hours" asked just after
  midnight finds nothing.
- **Fuzzy names.** A name is matched without accents, family and given name in
  either order, each by its beginning: `doe^jo` and `john doe` both find
  `DÖE^JOHN`. A single name (`doe`), or one typed with a space instead of
  `^` (`john doe`), is compared with every study the other keys leave: in an
  archive of more than ten times `qr.max-matches` studies, add a date, or the
  query ends `A700` asking to narrow it. The search narrows `doe^john` first.
  A DICOMweb search with [`fuzzymatching=true`](../api/dicomweb.md#what-a-search-matches)
  matches names by the same rules.

Every refusal carries an Error Comment (0000,0902) that says why; a viewer
shows it as the reason.

Each key's value is read the one way QIDO-RS reads it (PS3.4 C.2.2.2): a UID
or a list of UIDs, a date (`20240115`, `20240101-20240131`, `20240101-`, `-20240131`) or a time range,
fractions of a second included, a pattern with `*` and `?` anywhere, a
person's name without regard to case and with a space matching `^` too
(`doe jane*` finds `DOE^JANE`), several values
separated by `\`, the value `""` for an empty attribute. A date or time key
matches no row without a value. The keys are matched on the catalog and the
search tables, and every row they find is matched again by the DICOM
library's own matcher, so what is answered is exactly what the keys say. A
date, a time or a number is compared by value, as a QIDO-RS search compares
it: Instance Number `06` matches instance 6, and a Study Time is
compared with its fraction of a second, which the archive keeps.

A key holds at most 64 values (100 for a list of UIDs) of at most 1024 bytes
each. Past that the query is refused `C000` before anything is read, with the
key and the bound in the Error Comment (`PatientName: more than 64 values`).
Sending it again does not help; asking for fewer does. A unique key of the
level asked, such as the SOP Instance UIDs of a C-GET, may list up to 10,000
UIDs; an identifier one of whose UID keys lists more is refused `C000`
before it is matched or the catalog read (`SOPInstanceUID: more than 10000
UIDs`).

| Level | Matched on |
|---|---|
| PATIENT (Patient Root) | Patient ID (the patient's label), Patient's Name, Patient's Sex |
| STUDY | Study Instance UID, Study Date, Study Time, Accession Number, Study ID, Patient ID, Patient's Name, Modalities in Study, Study Description, Patient's Sex and Age |
| SERIES | Series Instance UID, Modality, Series Number, Series Description, and every attribute `nopacs search attributes` lists |
| IMAGE | SOP Instance UID, SOP Class UID, Instance Number, and every instance attribute `nopacs search attributes` lists (Image Type among them) |

A key on an attribute with several values, such as Image Type, matches an
image when one of its values does (PS3.4 C.2.2.2.1): `AXIAL` finds an image
of Image Type `ORIGINAL\PRIMARY\AXIAL`, which is answered with all three.

A key the archive holds no column for is not matched, is answered with no
value, and each match is sent with the pending status `FF01`, as PS3.4
C.4.1.1.4 allows. The counts (Number of Study Related Series and Instances,
Number of Series Related Instances, Number of Patient Related Studies and
Instances) and Modalities in Study come from the catalog.

What is answered is what the archive holds: the values after
de-identification, and the archived (remapped) UIDs. **Patient ID is the
patient's label**, as a QIDO-RS search answers it, so the two services agree
on what a patient is. A query by an original Patient ID, name or UID matches
nothing: no DIMSE path reaches an original value (the forward lookup of a
code stays `nopacs deid code`).

A C-FIND answers at most `qr.max-matches` (10,000 by default) and then ends
`A700` with the Error Comment "narrow the query". It also reads at most ten
times that many rows: a key no index serves (a pattern that begins with `*` on
an attribute with no trigram index) is matched on each row the other keys
find, and a query that reads that many for fewer matches ends `A700` "too
many rows examined; narrow the query". A relational IMAGE query reads every
image of each series its keys select: a key of the images (Instance Number,
SOP Class UID) leaves out the series with no such image, but in a series that
has one, every image counts toward that bound. A date, a modality or a study
narrows such a query best. A `C-CANCEL` stops it at the row it has reached.

## Using a desktop viewer

A viewer queries and retrieves as any DIMSE caller does: its AE title and
address are a `--qr-caller` of the receiver, and for C-MOVE its listener is a
DIMSE sender of the tenant that the block lists as a `--qr-destination`. On
an archive that de-identifies, a viewer's search by name or Patient ID
searches the archived values: the patient's label is the Patient ID.

**Horos** (and OsiriX). In Preferences, Locations, add a node:

- AE Title: the receiver's AE title (`--aet`); Address and Port: the
  server's address and the receiver's port.
- Retrieve: **C-GET** or **C-MOVE** (the default). Horos's C-GET sends no
  SCP/SCU role selection item (PS3.7 D.3.3.4); the archive sends on the
  storage contexts it accepted anyway, where dcmqrscp and Orthanc refuse
  (`A702`). For C-MOVE, add a DIMSE sender of the tenant for Horos's
  listener: its called AE title is Horos's own AE title (Preferences,
  Listener; by default the host's name or `OSIRIX`), its host Horos's
  address, its port Horos's listening port (11112 by default), and list it
  as a `--qr-destination`; `sender.destinations` must allow the address.
- Its search, opening a study and a series, and listing a study's images all
  work; its stop button aborts the association, and the archive ends the
  query.
- A study stored compressed (JPEG 2000, JPEG Lossless, JPEG-LS, RLE) is sent
  decoded when the viewer accepts only uncompressed syntaxes for it (see
  [below](#sent-decoded-when-the-viewer-asks-for-uncompressed)).

**Weasis**: a DICOM node of the receiver's AE title, host and port, Study
Root. Its search, its levels and its C-GET (a context per syntax, with the
SCP role) work as they are; its "limit" sends C-CANCEL and is answered
`FE00`. Its fuzzy matching option, when turned on, is agreed to.

**3D Slicer**: in the DICOM module's Query/Retrieve, a server of the
receiver's AE title, address and port. The classic dialog works, its C-GET
with it (it offers uncompressed syntaxes only: an instance stored compressed
is sent decoded). The visual browser's PATIENT
search on Study Root and its series search without a study are relational
and answered `C000`, since it does not propose them; search by study instead.

**RadiAnt**: a PACS node of the receiver's AE title, address and port; its
leading and trailing `*` and carets work. C-MOVE needs its listener added
as a sender, as for Horos.

`make check-qr` replays what each of these sends (`scripts/check/qr-viewers.py`)
against a real server and prints any limit it meets.

## What a retrieve sends

A C-MOVE or C-GET names a patient, studies, series or images by their unique
keys. Each instance is sent as archived: its data set read through the same
checked reads as every read of the archive (its length and SHA-256 compared
as it is read, a replica in step when the primary cannot serve it), in the
transfer syntax it is stored in whenever the peer accepted a context of it.

- A C-MOVE proposes to its destination one presentation context for each
  SOP class and transfer syntax the retrieve holds, so a study of several
  classes arrives whole, and for each class one of Explicit and Implicit VR
  Little Endian beside them. So a C-MOVE converts only into an uncompressed
  syntax: a destination that takes only a compressed one the instance is not
  stored in (JPEG XL Lossless, say) is not sent it. A C-GET whose caller
  proposes JPEG XL Lossless, a [STOW sender](sending.md) that lists it, or a
  DICOMweb read gets it converted.
- A C-GET sends each instance back on the context its caller proposed for
  exactly that class and syntax (PS3.4 C.4.3.1), or, when it proposed none,
  on another it proposed for the class, the instance decoded (below). A
  caller with no context for the class at all gets nothing of it: that
  instance fails alone and is listed. A caller that proposes no SCP/SCU role
  selection is sent to all the same.
- Each context a caller proposes is accepted in one transfer syntax: the
  first one it lists that the archive supports, before any instance is known.
  A C-GET caller that lists Explicit VR Little Endian first and a compressed
  syntax after it on one context gets every instance of that class decoded,
  and one past `transcode.max-bytes` fails though it could have gone as
  stored. To have instances sent as stored, propose one context per transfer
  syntax, or list the stored syntax first. A C-MOVE is not affected: the
  archive proposes each stored syntax on a context of its own.
- An instance whose bytes are not what was archived fails alone. The final
  response lists every failed instance in Failed SOP Instance UID List
  (0008,0058); a retrieve none of whose instances went ends `A702`, some
  `B000`, all `0000`.

### Sent decoded when the viewer asks for uncompressed

Many viewers (Horos's and 3D Slicer's C-GET, dcmtk's `getscu` by default)
accept only uncompressed syntaxes, and an archive keeps what it received:
JPEG 2000, JPEG Lossless, JPEG-LS, RLE. For a peer that accepted no context
of an instance's stored syntax, the instance is decoded and sent on the best
context the peer accepted for its class: Explicit VR Little Endian first,
then another uncompressed syntax, then a lossless compressed one. Lossy
encoding is never chosen. The archive's copy is never changed; the
retrieve's audit entry counts, by syntax, the instances that went out in
another syntax than their stored one (its `transcoded` detail).
`--qr-transcode never` on the receiver turns this off: an instance the peer
does not take fails `syntax_not_accepted`.

- **Memory.** An instance sent decoded is read whole into memory first, where
  one sent as stored streams, and, for a C-GET or a DICOMweb read, holds one
  of the server's `transcode.max-concurrent` places (a C-MOVE takes none: it
  converts one instance at a time).
  An instance larger than `transcode.max-bytes` (1 GiB by default, set on the
  installation), counted as the larger of its stored bytes and its pixels
  decoded, is not decoded: for a C-GET or a C-MOVE it fails alone,
  `too_large_to_transcode`, listed with that reason, and the rest of the
  retrieve is sent; the final answer is B000 with the completed and failed
  counts. It is never sent as stored in its place.
- **Lossy images.** An instance decoded from a lossy syntax (JPEG baseline,
  lossy JPEG 2000 and the like) is sent with Lossy Image Compression
  (0028,2110) `01` and its method (0028,2114), whether its header had them
  or not (PS3.3 C.7.6.1.1.5).
- **What cannot be decoded.** The video syntaxes (MPEG-2, MPEG-4 AVC/H.264,
  HEVC/H.265), and a JPEG XL image that uses a coding feature the library refuses
  (splines, blended or cropped frames, floating-point samples, the HLG transfer
  function), are not decoded: such an instance, to a peer that does not accept its
  syntax, fails alone, listed with why. Retrieve it by C-MOVE to a node that
  accepts the stored syntax, or read it by DICOMweb.
- A lossy instance (JPEG 2000 irreversible, JPEG baseline) decoded is the
  same lossy image, its pixels within the decoder's tolerance of another
  decoder's; it is not made worse.
- A retrieve plans at most `qr.max-matches` instances, refused `A700` past
  it; at most `qr.max-retrieves` (4) of one receiver run at once, one more
  answered `A702`. A `C-CANCEL` stops it after the instance in flight.

Each C-MOVE and C-GET is a job, listed with the others:

```sh
nopacs job list lab1
nopacs job show lab1 <job>
nopacs job failures lab1 <job>
```

The job, listed as `c-move <receiver>` or `c-get <receiver>` (in the
contract, `Job.qr_move` and `Job.qr_get`), names the receiver, the caller's AE
title and address, the sender a move went to and the level asked; its counts
are of instances, as the peer answered each C-STORE, and agree with the
C-MOVE or C-GET responses its requestor read: *sent*, that the peer accepted
(status Success); *warned*, accepted with a warning (each listed as one);
*refused*, that failed, each listed with why: the peer's failure status, no
context for its class, a syntax that cannot be decoded, a destination that
could not be reached, a cancel, the requestor gone, or bytes that could not
be read; *remaining*, never handed to the association.

A job ends done, partial, failed, or canceled on its requestor's `C-CANCEL`;
it is neither canceled nor retried through the jobs. One a server stopped in,
or whose receiver was removed or disabled, is ended failed when its receiver
starts again or the server starts, with its audit entry.

## What is recorded

Every C-FIND, C-MOVE and C-GET is in the tenant's audit log
(`nopacs audit list --tenant lab1`): the method (`dimse.CFind`, `dimse.CMove`,
`dimse.CGet`), the receiver, the caller's AE title and address, the level,
the model, the tags of the identifier's keys (never their values) and the
counts. A retrieve's entry is written with its job's end, in the same
transaction; a C-FIND's, and a retrieve refused before it sent anything, is a
read's, written in batches. The same C-FIND asked again that ends normally with
no match is counted, not written: the next entry says how many in
`repeated_reads` ([when](../concepts/security.md#audit-and-sealing)). The
server's log names no AE title, address or UID.

With `--qr-move-as-called`, the entry of a C-MOVE that ran has the calling AE
title its destination was called under (`calling_as`) beside the title of the
caller who asked (`calling_ae`); in the log's [DICOM form](../concepts/security.md#audit-and-sealing)
it is the source's `AlternativeUserID`.

The entry of a change of the block says what it turned on before and after
(`qr_block_before`, `qr_block_after`, such as `find=true move=true get=false
patient_root=false study_root=true require_tls=true allow_identified=false
transcode=lossless move_as_called=false`, or `none` for no block), beside its
callers and destinations; the entry of a receiver added with a block has the after
alone. A worklist block is recorded the same way (`worklist_block_before`,
`worklist_block_after`). An entry with no room for these has the change in its one
list of `fields_changed`. One given more than it can hold says how many details it
left out (`details_left_out`).

## Checking it

`make check-qr PYTHON=... DCMTK=/opt/homebrew/bin PYDICOM_CORPUS=...` runs dcmtk's
findscu, movescu and getscu and pynetdicom against a real server, compares
every answer with a reference filter over the files the tenant was sent,
requires every instance retrieved in its stored syntax back byte for byte,
and every one sent decoded with the pixels pydicom decodes from the stored
file ([testing](../develop/testing.md)).

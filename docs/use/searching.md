# Searching a tenant

<!-- description: Search a tenant's patients, studies and series by the header values their files hold, with counts and facets, from the command line or the API. -->

[Documentation index](../README.md) · [The command line](command-line.md) · [Routing studies with rule sets](routing.md) · [Reading the archive](reading.md) · [DICOMweb](../api/dicomweb.md)

This page is for readers and operators who need to find data in a tenant. A
search finds the patients, studies or series of a tenant by the header values
their files hold: every series that is MR with a slice thickness under 1.5 mm,
every study that has a CT series, every patient all of whose studies have a
T1 series. It is answered from the tenant's own database alone, by indexes, and
never reads a file from a storage.

```sh
nopacs search lab1 'Modality == "MR" and SliceThickness < 1.5' --count
nopacs search lab1 'has series (Modality == "CT")' --level study
nopacs search lab1 'Manufacturer = "siemens"' --facet ManufacturerModelName
```

The same search is `SearchService.Search` of the API, and a reader's grant on
the tenant is all it needs. Series-level QIDO-RS searches the same index, and
study-level QIDO-RS does for the patient's and the study's attributes.
Either level also takes an attribute of an instance, its `SOPClassUID`, its
`InstanceNumber` or its `SOPInstanceUID`, and answers the series or
the study that holds an instance with the value, even an instance whose header
is too long for its series' metadata file (an enhanced multi-frame image's).
Study-level QIDO-RS also takes an attribute of a series, such as `ImageType`,
and answers the study that holds a series with the value. The DICOMweb standard
allows these keys only on the resources that list instances, so a client that
needs to stay portable asks there.

A [topic](#topics) a person put on a row is a field too: `topic == "to-check"`
finds the rows marked so, and [`nopacs topic change`](#topics) adds or removes
topics on every row a search finds.

## What a search can name

A condition is written in the condition language that [routing](routing.md#conditions)
uses: `=` compares text with case and accents folded, `==` exactly, `!=`, `<`,
`<=`, `>`, `>=`, `in (...)`, `between A and B` (both ends included), `prefix`,
`like` (`*` for any run, `?` for one character), `contains`, `words`, `present` and
`absent`, joined by `and`, `or` and `not`; `nocase` folds the exact comparisons
(`Modality nocase in ("mr", "ct")`). A date is written `2024-01-31`, a time
`10:30`, `10:30:15` or, with a fraction of a second, `10:30:15.25` (up to six
digits, as DICOM writes a time), a date and time `2024-01-31T10:30:00`, and a
recent one `last 30 days`.

Each operator either compares text as it is written or folds it. Folding makes
letters lower case (Unicode's full case folding: `ß` is `ss`) and removes
accents, and trims the spaces at either end, so `Müller`, `MULLER` and `muller`
fold alike:

| Operator | Case and accents | `nocase` |
|---|---|---|
| `==`, `in`, `<`, `<=`, `>`, `>=`, `between` | exact | folds `==` and `in` |
| `=` | folded | (already folded) |
| `prefix` | exact: `PatientName prefix "mul"` does not find `Müller^Hans` | folds: `PatientName nocase prefix "mul"` does |
| `like` | exact | folds |
| `contains`, `words` | always folded: `SeriesDescription contains "mprage"` finds `T1 MPRAGE` | (already folded) |
| `present`, `absent` | not a comparison of text | — |

The rule is the one routing uses, on purpose: a rule set that routes studies and
a search over the same archive must agree on what a condition means, so the
exact operators stay exact (as DICOM's own matching is, PS3.4 C.2.2.2) and the
ones that look inside a text fold, since their trigram index is kept over the
folded text only. Write `nocase` before `prefix` or `like` to find a name
whatever its case.

A search does not read every attribute a file holds. It reads the attributes the
tenant's search table has a column and an index for, and a condition that names
any other is refused, naming the attribute. A series has one value for each (or none),
read from its file with the lowest SOP Instance UID, so the answer does not
depend on the order the files arrived in; an [edit](correcting.md) of that
file changes it.

| Attribute | Held as | Compared with |
|---|---|---|
| `Modality`, `BodyPartExamined`, `Manufacturer`, `ManufacturerModelName`, `StationName`, `SequenceName` | text | `=` and `==`, `in`, `prefix`, `like` |
| `SeriesDescription`, `ProtocolName`, `StudyDescription` | text | the same, and `contains`, `words` and a `like` that begins with `*` |
| `ImageType`, `ScanningSequence`, `OperatorsName` | text, with several values a series, kept in the order the file wrote them | the same as the first row; a comparison holds when one value does |
| `PatientSex`, `PatientAge` | text | `==`, `in`, `prefix` (exact only) |
| `PatientID`, `AccessionNumber`, `StudyID` | text | the same as the first row |
| `PatientName` | person's name, with several values a series | the same as the first row; a name matches by each of its component groups (alphabetic, ideographic, phonetic), as `OperatorsName` does |
| `SeriesNumber`, `MagneticFieldStrength`, `SliceThickness`, `RepetitionTime`, `EchoTime`, `FlipAngle` | number | `==`, `in`, `<`, `<=`, `>`, `>=`, `between` |
| `AcquisitionDate` | date | the same, with dates |
| `AcquisitionDateTime` | date and time | the same, with dates and times |
| `StudyTime` | time, with its fraction of a second | the same, with times of day (`StudyTime between 09:00:00 and 10:00:00`) |

A time keeps the fraction of a second its file wrote, so it is matched as the
time it is: a study at `101500.25` is found by `StudyTime == 10:15:00.25` and by
`StudyTime between 10:15:00 and 10:15:01`, and not by `StudyTime == 10:15:00`,
which is the whole second's start; `10:15:00.250` and `10:15:00.25` are one time.
`AcquisitionDateTime` keeps its fraction the same way. A DICOMweb search
(QIDO-RS) by a time written to the second, `StudyTime=101500` or a range that
ends at `101500`, covers that whole second, so it finds `101500.25`.

`PatientID` and `PatientName` are the values the archive holds, which are the
de-identified ones when the receiver's profile changed them: a search never
reads who the patient was before de-identification. A series archived as received
(no profile) holds the values as they arrived, so a [masked key](#masked-keys)
never sees it. The patient's, accession and study attributes are those of the
series' file with the lowest SOP Instance UID like the others, and are what a
DICOM query by patient or study matches.

`nopacs search attributes <tenant>` lists every field a search can name with
what it holds, its kind (text, code, person name, number, date, time, date and
time, UID), the other names a condition may give it, an example value and
whether it is ready; the API's `SearchService.ListSearchAttributes` answers
the same, with the catalog fields.

**When a search misses a series for a while.** Deleting the file a series'
values were read from makes the server read them from the next file, and an undo
may read them again from the file put back. When the storage does not answer at
that moment, the delete or the undo still goes through, but the values that were
not read are left empty and a search by them does not find the series: no value is
better than the deleted file's. The server notes the series and reads the values
again by itself, after a minute and then at growing intervals of up to six hours,
until it can. You have nothing to run. Until then `nopacs search attributes`, the
Search line of `nopacs tenant status`, the interactive program's search screen and
the assistant's `search_attributes` say how many series a search may miss; the API
answers the number as `series_owing`. They say nothing when there are none, and to
a [masked key](#masked-keys) that the number is withheld while the tenant's mask is
off. A file its storage holds in a cold tier, or does not find, is still to be read:
the server asks for no recall by itself, and reads the values once the file is back.
A file that does answer and holds no header that can be read, or a header past
`receiver.header-limit`, is not read again: the log names the series, which keeps
no value.

The catalog fields are the archive's own values of a row, not read from a
file's header:

| Field | Level | Held as | Compared with |
|---|---|---|---|
| `patient.label` | patient | the patient's label | `=` and `==`, `in`, `prefix`, `like` |
| `study.label` | study | the study's label | the same |
| `series.label` | series | the series' label | the same |
| `study.date` | study | date | `==`, `in`, ranges, `last 30 days` |
| `study.receiver`, `calling_ae`, `called_ae` | study | text: the receiver's name, the sender's and the receiver's AE titles | `==`, `in`, `prefix`, `like` (exact only) |
| `study.study_uid` | study | UID: the Study Instance UID | `==` and `=` (the same for a UID), `in`, `prefix`, `like`, `present` |
| `series.series_uid` | series | UID: the Series Instance UID | the same |
| `patient.created`, `study.created`, `series.created` | patient, study, series | date and time, shown as RFC 3339 in UTC (`2024-03-15T09:30:00Z`): when the series was first archived; for a study or a patient, when the oldest series or study it holds now was, so a delete of that one moves it | nothing; a search sorts by it (`--order 'series.created desc'`), read from its index at any size |

A UID has no case or accent, so `=` compares it exactly, as `==` does, on its
index. A value compared with a UID must be one (PS3.5 9.1): at most 64 bytes of
digits in components joined by `.`, no component but `0` starting with `0`; a
`prefix` may end in `.` (`study.study_uid prefix "2.25."`). Any other value, such
as one pasted with a space, is refused, naming the field and the value's place
(`value 2 is not a UID`) but never the value, rather than finding no row.

`study.date` is the study date the archive read from the files when it received
them, changed only by a [correction](correcting.md), so it is what Study Date
(0008,0020) in the files says unless a correction changed both.

A label is the one a listing shows (`pat-u7ltdkd4c3hufknf`, `stu-…`, `ser-…`),
so `has patient (patient.label == "pat-u7ltdkd4c3hufknf")` lists that patient's
series, and `patient.label = "PAT-U7LTDKD4C3HUFKNF"` finds it whatever the case. An attribute a file
does not hold makes a comparison false, never an error, so `not Modality == "CT"` holds for a
series without a modality, as it does in routing. A new attribute is filled by a
backfill job for the series already archived (`nopacs search backfill <tenant>
<attribute> --wait`); until it is, a condition that names it is refused as not
ready.

## Extra attributes

A tenant's search names the attributes in the list above. An admin of the tenant
can make one more DICOM attribute searchable, an extra attribute, without
changing the server:

```sh
nopacs search attribute add lab1 ContrastBolusAgent
nopacs search attributes lab1                  # ContrastBolusAgent (extra): building
nopacs search attribute remove lab1 ContrastBolusAgent --yes
```

What can be added is a public attribute of the data dictionary (a keyword such
as `ContrastBolusAgent`, or a tag such as `(0018,0010)`) that is not a sequence,
not binary or bulk data (pixel data, overlay data, an unknown VR), not a
private attribute, not a retired one without a keyword, and not one the search
holds already (a built-in attribute, a catalog field, an alias, or an attribute
of an instance's own row). The answer names the kind the attribute is searched
as, from its VR: date, time, date and time, number, UID, person name, code or
text. A value is read from the series' file with the lowest SOP Instance UID,
the way the built-in header attributes are, so an extra attribute holds what
that file says for the whole series. Several values are kept in the order the
file writes them, a condition holds when one of them matches, and `absent` is
not served on it.

An extra attribute is matched by an exact and a folded index, as the other
header attributes are, but it has no trigram index: `contains`, `words` and a
`like` that starts with a wildcard are refused on it, naming the reason. A
tenant holds at most 32. A value longer than 1 KiB is kept as absent, and only
the first 64 values of a series are kept.

**The job.** Adding writes the attribute as `building` and, when the tenant
holds series, makes a search backfill job that reads each series' metadata file
and writes only that attribute's values; the answer shows the job and how to
follow it (`nopacs job show <tenant> <id>`, `nopacs job watch`, or `--wait` on
the command). A series archived while the job runs is written by the archive
itself, so none is missed. Until the job ends a search that names the attribute
is refused as not ready, and `nopacs search attributes` marks the attribute
`(extra)` with its state: `building`, then `ready`. A tenant holding no series
has the attribute ready at once and makes no job. One search backfill runs at a
time for a tenant: an add or a removal while another has not ended is refused
(exit 5).

**Who may.** Adding and removing need the admin role on the tenant, and both are
refused to every masked key: an added attribute makes a header value searchable
for every key of the tenant that is not masked, which widens what original
values a search reaches, so it is a person's decision. For the same reason the
assistant's server (`nopacs mcp`), which runs with masked keys only, has no tool
for either. Each add and each removal is one entry of the audit log, naming the
attribute, its tag and kind, and the job.

**Removing.** A removal makes the attribute `removing` at once (a search that
names it is refused), then a job of the same kind deletes its values in pages
and the attribute itself, and its place is free for another. An attribute can be
added again afterwards; a new job fills it again. An attribute that was not
added (a built-in one) is not found. The command asks for the keyword to be
typed again unless `--yes` is given.

**In the program.** On the search attributes screen of a tenant, an admin's
screen offers `p`, add an attribute: a picker over the data dictionary, narrowed
as you type by keyword, name or tag, that lists only what can be added, each with
the kind it is searched as. Enter shows a summary before anything is sent: the
kind, how many series the job will read, what is refused meanwhile and how it is
undone; choose add it, and the job opens. `k` removes the added attribute under
the cursor after its name is typed, and opens its job. The attributes list marks
an added attribute `(added)`, and its ready column says `no: building` or `no:
removing` until its job ends. The same list offers each attribute of an
instance's own row as a row marked `(instance)`, so a condition on it is picked,
not typed.

## DICOM keywords for catalog fields

A condition may name a catalog field by the DICOM keyword or the tag of the value
it holds, as a DICOMweb search does (PS3.18 10.6.1):

| Written | Means | Where |
|---|---|---|
| `StudyInstanceUID`, `(0020,000D)` | `study.study_uid` | wherever the field is |
| `SeriesInstanceUID`, `(0020,000E)` | `series.series_uid` | wherever the field is |
| `StudyDate`, `(0008,0020)` | `study.date` | wherever the field is |
| `ModalitiesInStudy`, `(0008,0061)` | `has series (Modality ...)`, with the same operator and values | a search of studies only |

```sh
nopacs search lab1 'StudyInstanceUID == "1.2.826.0.1.3680043.8.498.1"' --level study
nopacs search lab1 'SeriesInstanceUID in ("1.2.826.0.1.3680043.8.498.2", "1.2.826.0.1.3680043.8.498.3")'
nopacs search lab1 'StudyDate between 2024-01-01 and 2024-03-31' --level study
nopacs search lab1 'ModalitiesInStudy == "MR"' --level study
```

`ModalitiesInStudy` finds the studies holding a series of that modality, its
meaning in a DICOM query (PS3.4 C.6.2.1.2); in a search of series or patients it
is refused, saying to compare `Modality` instead. A study holds a value of no
modality of its own, so neither a facet nor an export column takes it; facet
`Modality` in a search of series.

The keyword is another spelling of the field, nothing more: the search, its
audit entry and its page token name the field itself, so a page token of a
search written with `StudyDate` serves the same search written with
`study.date`. A facet, an export's `fields` and a batch send's search take the
keywords the same way (an export column asked as `StudyDate` is headed
`study.date`). `nopacs search attributes` lists each field's other names under
ALSO NAMED, and `ModalitiesInStudy` on the `Modality` attribute, at level study.

## Levels, has and every

`--level` says what is listed: series (the default), studies, patients or
[instances](#instances). The attributes of a series are compared at the series level; to use them from another level
a condition reaches across with `has` and `every`:

```text
has series (Modality == "MR" and SliceThickness < 1.5)              # studies
every series (SeriesDescription present)                            # studies
has study (has series (Modality == "PT"))                         # patients
every study (study.date >= 2023-01-01) and Modality == "CT"   # series
```

`has LEVEL (...)` holds when one row of that level that belongs with this one
meets the condition, and `every LEVEL (...)` when at least one exists and all of them
do. They reach down (a patient's studies and series, a study's series) and up (the
study or patient a series is in), and nest.

## Instances

`--level instance` lists single files. A row is an instance's own: the labels of its
patient, study and series, its SOP Instance UID (the archive's, which a profile that
remaps UIDs has changed), its SOP Class UID, its Instance Number, its size and the
time it was archived. A condition at this level names the attributes that vary
inside a series, which `nopacs search attributes` lists under INSTANCE ATTRIBUTES;
`ImageType` there is the instance's own, where inside `has series (...)` it is the
series'. A condition on the series, study or patient the file belongs to is reached
with `has`, and `has instance (...)` and `every instance (...)` reach down from a
series, study or patient:

```sh
nopacs search lab1 'SOPClassUID == "1.2.840.10008.5.1.4.1.1.4" and has series (Modality == "MR")' --level instance --count
nopacs search lab1 'ImageType == "LOCALIZER"' --level instance --order InstanceNumber --facet SOPClassUID
nopacs search lab1 'has instance (ImageType == "LOCALIZER")' --level series
nopacs search export lab1 'ImageType == "LOCALIZER"' --level instance --format jsonl --out localizers.jsonl
```

**Readiness.** Instance rows are kept as files are archived, and the files archived
before they were kept have none until a job reads them. While that is so, a search at
the instance level, or one that reaches instances with `has instance`, is refused
and says so; `nopacs search attributes` shows the instance attributes as `filling`,
and `nopacs search backfill <tenant> instance` (an admin's) builds the rows, as it
fills any attribute. Searches at the other levels are not affected.

**Downloading the instances found.** A reference can name one instance
(`patient/study/series/<SOP Instance UID>`), so exactly the files a search found are
downloaded, nothing more of their series:

```sh
nopacs dataset download lab1 --search 'ImageType == "LOCALIZER"' --level instance --out ./localizers
nopacs search lab1 'ImageType == "LOCALIZER"' --level instance --all --refs |
  nopacs dataset download lab1 --refs-file - --out ./localizers
```

The first freezes the set in a selection file, as a download by search at any level
does; the second downloads the rows as they are when the search ran.

**Masked keys.** A key that may not see original values finds no instance of a series
that holds one archived as received, and a condition on such an instance is never
taken as false for it, so a count, a facet or `has instance` says nothing of those
files.

## An index must serve the query

A search that no index serves would read every row of the tenant, so it is refused
with its reason rather than run slowly. The rule is made of the tree of the
condition:

- A comparison is served by the index its operator needs: an exact or a folded
  index for `=`, `==`, ranges, `prefix` and a `like` that begins with a literal
  (`StationName like "MRC0?"` reads the rows that start with `MRC0` and keeps those
  the pattern matches), a trigram index for `contains`, `words` and a `like` that
  begins with a wildcard.
- An `and` is served when one of its children is, since the others only filter
  the rows that child finds; an `or` only when every child is.
- `contains` needs at least three characters in a row (a shorter term would read
  the whole index, or, in one database, match nothing); a `like` with a wildcard
  at the start needs three literal characters somewhere between wildcards.
- A query is refused as too complex when it would compile to more than 64 KiB
  of SQL or more than 999 values: deep nesting of `every` and `has`, or many long
  `in` and `words` lists, can reach it. Split such a query into smaller ones.
- A `not` alone is never served (`not Modality == "CT"` is every row but some): add
  a condition that is, as in `Modality == "MR" and not SliceThickness < 1.5`.
- `absent` of an attribute with several values is not served, and nor is `matches`,
  which is for routing.

A refused search exits 2 with the reason, for example `no index serves the search
on SeriesDescription: a term with three characters in a row the trigram index can
use`.

## Counts and facets

`--count` adds how many rows match. A count reads the rows it counts, so it stops
at the setting `search.facet-rows` (default 1,000,000; the installation's value is
every tenant's default, and a tenant's admin may set its own): a search that
matches more answers "at least" that many, which the command line writes as
`nopacs: at least 1000000 in all` and the API as `total_is_lower_bound`.

`--facet FIELD` lists the distinct values of an attribute of the rows that match
with how many rows have each, the most frequent first, at most 1,000 values. The
field must be held at the level searched. A facet reads every row that matches, so
it is refused, naming the bound, when the search matches more than
`search.facet-rows`; narrow the search.

The rows that have no value of the field (a file without the attribute, a study
with no AE title recorded) are one more value of every facet, counted like the
others and placed by their count: the command's table names it `(no value)`, and
the JSON and the API give it as the empty value `""`. So a facet of a field with
one value a row adds up to the rows that match. A row with several values of a
field (`ImageType`) counts once under each, so that facet adds up to more. A
person's name written in more than one form (alphabetic, ideographic,
phonetic: `Yamada^Tarou=山田^太郎=やまだ^たろう`) counts once under each form,
as the search matches each form on its own. A
value is written as the search tables hold it: a date `20240115`, a time
`101500.25`.

The command prints the rows' table first and the facet's table after it; over
eight series, four of them without a model name, the facet's table reads:

```text
$ nopacs search lab1 --facet ManufacturerModelName
...
VALUE       ROWS
(no value)  4
MRT50H1     1
Prisma      1
RHAPSODE    1
Skyra       1
```

```sh
nopacs setting set search.facet-rows 5000000 --tenant lab1
```

Counts, facets and searches across levels cost in proportion to the rows they
match; a page of an equality or a range does not (its first page is the same
whether the tenant holds a thousand series or a million). Pages are in the order of
the rows' ids, or in the order `--order` names, and resume from a cursor, so a row
archived or removed between two pages neither shifts one nor repeats a row.

## Ordering

`--order` sorts the rows by up to three fields, each written as a condition writes
it (a keyword, a tag, a catalog field or its DICOM keyword) and followed by `asc`
(the default) or `desc` (in any case), separated by commas:

```sh
nopacs search lab1 --level study --order 'study.date desc'
nopacs search lab1 'Modality == "MR"' --order 'SeriesNumber, AcquisitionDateTime desc'
nopacs search export lab1 'Modality == "CT"' --order 'StudyDate desc' --out ct.csv
```

**Which fields sort.** A field sorts when a row holds one value of it at the level
listed: at the series level every single-valued attribute; at the study level
`study.date`, `study.receiver`, `calling_ae`, `called_ae` and `study.study_uid`; at
the patient level `patient.label`. `nopacs search attributes` marks each field
`SORTABLE` with its level, and `ListSearchAttributes` answers `sortable` for each.
A field with several values a row (`ImageType`, `PatientName`), a field of another
level, more than three fields, or one field named twice (by any of its names) is
refused, naming the field and why:

```text
$ nopacs search lab1 --level study --order Modality
nopacs: search: order: Modality: it is held at level series; a study cannot be sorted by it (request id ...)
```

**How values sort.** Text sorts by its folded form where the attribute has one
(case and accents ignored, so `mr` and `MR` sit together), else in byte order;
numbers numerically; dates, times and date-times in time order. A row without a
value sorts last in both directions. Rows that tie sort by their id, the first
field's way, so the order is total and a walk by pages never repeats or loses a row.
A search keeps the first 256 bytes of a text value (cut at the start of a
character), so conditions and orders compare those bytes: values that differ only
after them tie and sort by id.

**What it costs.** An order of one field with no condition, or with a condition on
that field only (`study.date last 30 days` sorted by `study.date`), is read from the
field's index: a page costs the same at any size. Any other order is sorted by the
database from the rows that match, which the first page counts up to the setting
`search.sort-rows` (default 100,000; from 1,000 to 10,000,000; the installation's
value is every tenant's default, and a tenant's admin may set its own). A search that
matches more is refused:

```text
nopacs: the search matches more than 100000 rows, which an order is not made of;
narrow the search, sort by the field the condition names, or ask the tenant's admin
to raise search.sort-rows
```

A later page of such a search resumes after the row its cursor names: the
database drops the rows already served before it sorts, and sorts only the rows that
remain to read the next page from them. Walking all of the rows still costs more than
walking the same rows by id, since each page sorts what is left; the bound keeps that
in reach.

**Page tokens.** The page token of an ordered search holds the sort values of the
page's last row, which come from the files (a sort by `PatientID` would put a
patient's identifier in it), so the server seals it with a key derived from the
installation key file: it cannot be read, and a token altered, forged, made for
another order or another tenant, or made under another key file is refused as
`page_token: is not one this list returned for these arguments`. A token made before
[the key file was rotated](../operate/key-rotation.md#what-ends-with-a-rotation) is
refused the same way: start the search again. A search's token is at most 2 KiB, where
other lists' tokens are at most 1 KiB.

The audit entry of a search or an export records the order's fields and directions
(`order: study.date desc, SeriesNumber`), never a value.

**In an assistant and in the program.** The `search` and `export_search` tools of
[the assistant's server](mcp.md) take `order` as a string written as `--order` is, with the same
refusals; the tools' description points to the `sortable` field of `search_attributes`.
The program picks the order instead of typing it: on the search screen, `a` lists the
fields the server marks sortable at the level being searched and, with left and right,
the direction; up to three, `d` removes the last. The screen says the order and the
command line that does the same, the rows come in it, and the results and the export
carry it. The export form asks the server for the same fields when it opens and offers
the search's own order first, the rows as archived, and each field, smallest first and
largest first, as a choice to pick: one field only, and only a field the server named.
While the answer is awaited, or when the server refuses it, the form says so and the
rows keep the search's order.

## Saved searches

A saved search is a search kept by name in a tenant: its level, its condition, its
order and a description. It is run again by its name, so a search someone built with
care is not typed again or written down in a note.

```sh
nopacs search save lab1 thin-mr 'Modality == "MR" and SliceThickness < 1.5' --order SeriesNumber --description "thin MR slices"
nopacs search saved lab1                   # the saved searches you may see
nopacs search saved lab1 thin-mr           # one, whole
nopacs search lab1 --saved thin-mr --count # run it
nopacs search save lab1 thin-mr 'Modality == "MR" and SliceThickness < 1.0' --replace
nopacs search unsave lab1 thin-mr --yes
```

`--saved` takes the place of the condition, `--level` and `--order`; giving one of
them beside it is refused. `--count`, `--facet`, `--refs` and `--limit` still apply,
so a saved search pipes into a download like any search. A saved search of a level
other than series lists rows of its own level, instances too.

**Who sees it.** A saved search is private to the key that made it, and to the keys
that key was renewed into (`key rotate`). With `--shared` every key with a grant on
the tenant sees and runs it. A reader may keep private searches; sharing a search,
and changing or removing a shared one, needs the writer role on the tenant. An admin
of the tenant sees every saved search and may remove any, but never changes another
key's private one: its owner alone decides what it holds. A tenant holds at most
1,000 saved searches and a key at most 100.

The holder shown with a saved search is the holder the installation keeps of its
owner's key now (`ownerHolder`), read when the search is shown; the holder the key
named when it made the search is shown only when the installation no longer holds
the key, and for a search the local operator made.

**A run is under your own key.** It uses your grants and your mask, never its
author's, so a saved search shows nobody a row their own key could not find. A search
another person made may therefore give you different rows than it gave them.

**Names are not secret.** A name is 1 to 64 of `a-z`, `0-9`, `.`, `_` and `-`, unique
in the tenant. It says what is searched for and never a value, so a patient's name
cannot be one, and it appears in the audit log. The condition and the description
are free text a person typed and may hold a patient's name or identifier; they are
shown only to those who may read them, and the audit log records a saved search's
fields and its name, never a literal.

**Masked keys.** A key that may not see original values is not shown the condition or
the description of a saved search that no masked key wrote, both free text that may hold a patient's original values: each reads `withheld` (`queryWithheld` and `descriptionWithheld` are `true` in `--json`), never an empty
text, which would read as "every row". It may still run it, as it runs any search:
the run is restricted like all of its searches, so the rows say nothing of files
archived as received. A masked key may keep, share and remove searches of its own.

**Replacing.** `--replace` changes the saved search of that name: the command reads
the one there now and changes only that version, and is refused (exit 5) when
another change came between; `--if-match` names the version a read printed with
`--verbose`. A page token of a run is bound to the saved search as it is, and
sealed: once the search is replaced or removed, a token of an earlier page no
longer opens and the run starts again from its first page.

**What a save checks.** The condition is checked as a search checks it, against the
tenant's search tables as they are, and its order is run as a search runs it, on one
row: a condition no index serves, an order no field can sort, or a field still being
filled is refused at save with the message a search would give. The bound
`search.sort-rows` applies when the search runs, not at save, so a search that
matches many rows can be saved. The
condition is kept in its canonical form (an alias is written as its field), so a
saved search reads the same however it was typed. A saved search is kept in the
tenant's database, not in storage: a rebuild of the catalog from storage does not
bring it back.

**In an assistant.** The `saved_searches` tool of [the assistant's server](mcp.md)
lists, shows, keeps and removes saved searches (each change previewed and
confirmed), and the `search` tool runs one with `saved_search`. A masked key reads
a withheld condition as such.

**In the program.** On the search screen, `n` keeps the search being built: it asks
for the name and a description, offers sharing only to a writer, and shows the
`nopacs search save` command that does the same. The same key on a search's rows
keeps that search. `o` opens the saved searches: owner, level, whether it is shared
and the condition (or `withheld`); enter runs one under your own key and opens its
rows, and `d` removes one after the name is typed again.

## Topics

A topic is a short name you put on a patient, a study or a series, so a platform
can mark records and find them again. It is 1 to 64 of `a-z`, `0-9`, `.`, `_` and
`-`, compared exactly, and a row holds at most 32. The alphabet has no case and
no space, so a topic cannot hold a person's name as free text. A name exists
while a row has it: there is no list of allowed names.

A topic grants nothing and does nothing. No route, retention rule, hold, send or
de-identification reads one, and no topic widens or narrows what a key may read:
a grant is per tenant, so every key that may read a row sees its topics. A topic
is not inherited: a study's topic is not its series'. Adding or removing needs
the writer role on the tenant; reading needs the reader role. A change that adds
or removes any writes one `topics_changed` event and one audit entry.

Topics follow the rows they are on. A [correction](correcting.md) that merges
one patient into another gives the patient kept the names the other held, and
its undo gives them back; each writes a `topics_changed` event for the patient
that gained names. A [transfer](transferring.md) gives the target's rows the
names of the rows they come from.

```sh
nopacs topic add lab1 pat-0017/stu-01 to-check batch-3
nopacs topic show lab1 pat-0017/stu-01
nopacs topic list lab1 --level study
nopacs topic remove lab1 pat-0017/stu-01 batch-3
```

A row is named by its labels, as `<patient>`, `<patient>/<study>` or
`<patient>/<study>/<series>`. `add` says what it added and which names the row
held already; `remove` says what it removed and which names the row did not hold.
`list` answers each name with its level and how many rows of that level hold it,
and `--json` of each command answers the contract's own message.

**Searching by topic.** `topic` is a search field at the patient, study and
series level, each level holding its own topics, so `topic` means the topics of
the rows being listed and a condition on another level's topics is reached with
`has` or `every` (`has study (topic == "trial-x")` from series). It is served by
an index of its own, with these operators:

| Operator | Means for `topic` |
|---|---|
| `==` | the row holds this name (a topic has no case, so `topic == "X"` finds nothing) |
| `=` | the same, with the value folded: `topic = "To-Check"` finds `to-check` |
| `in (...)` | the row holds one of the names |
| `prefix` | one of the row's names starts so (`topic prefix "batch-"`) |
| `like` | one of the names fits the pattern, `*` for any run and `?` for one character, when it starts with a literal (`topic like "batch-?"`); a pattern that starts with a wildcard is refused |
| `present` | the row holds at least one topic |
| `has`, `every` | a topic of a row of another level, from this one |

`not` and `!=` follow the rule of every field: a `not` alone is never served,
so write `topic == "to-check" and not Modality == "CT"`. `absent` is refused
alone, as it is for every attribute with several values, and `contains`,
`words` and ranges are refused (`topic` has no trigram index and is not a
number). A row holds up to 32 topics and the condition holds when one of them
matches.

```sh
nopacs search lab1 'topic == "to-check"' --level study --count
nopacs search lab1 'topic prefix "batch-" and Modality == "MR"' --order 'series.created desc'
nopacs search lab1 'has study (topic == "to-check") and Modality == "CT"'
nopacs search lab1 'topic present' --level patient --facet topic
```

The second finds the MR series that hold a topic starting with `batch-`, newest
first; the third the CT series of studies marked `to-check`. `--facet topic`
lists the names the rows found hold, with how many rows hold each and
`(no value)` for the rows with none; a row with several topics counts once under
each. The
`nopacs search` table and the exports carry each row's own topics: in CSV they are one cell, in order of name and joined by `\`, and
in JSON Lines an array (`topics` of [the export](export.md#what-a-row-holds)).

**Changing topics by search.** `nopacs topic change` adds or removes topics on
every patient, study or series a search finds, in one job, so a platform does
not run `topic add` row by row:

```sh
nopacs topic change lab1 --level series --query 'Modality == "MR"' --add to-check --preview
nopacs topic change lab1 --level study --query 'study.date last 30 days' --add recent --remove stale
nopacs topic change lab1 --level patient --remove batch-3 --yes --wait
```

`--level` (patient, study or series) says what the rows are, and `--query` is a
search of that level written as `nopacs search` reads it; with none, every row
of the level. `--add` and `--remove` take names separated by commas, at least
one name in all and none on both sides. The instance level has no topics and is
not offered.

- **The preview.** The command first asks the server how many rows the search
  finds now and shows the first 20 by their labels. `--preview` stops there.
- **The confirmation.** Without `--yes` the command asks for the tenant's name to
  be typed; with no terminal it changes nothing and exits 2.
- **The job.** Confirmed, the change is a job that goes through the rows in pages
  that survive a restart. It changes each row as `topic add` and `topic remove`
  would, writes one `topics_changed` event for each row changed, and reaches no
  row cataloged after the job was made. `--wait` follows it until it ends, with
  the exit codes of `job watch`.
- **Bounds.** A change reaches at most 100000 rows, and one runs at a time in a
  tenant; a second is refused (exit 5) while one has not ended, and so is one
  made while the tenant's catalog is being rebuilt.
- **A full row.** A name a row holds already is left, and a row that would hold
  more than 32 topics is left as it is and counted, never partly changed.
- **Its counts.** `nopacs job show` prints them as Rows (the rows found),
  Changed, Unchanged (the rows left as they were) and Left full (the rows
  that would have held more than 32).
- **Who may.** The writer role on the tenant, as for `topic add`. A masked key
  previews and changes only the rows it may see, and the job says it reaches
  only those.

In the program, `T` on a search's rows (series, study and patient levels, not a
saved search's) opens a form that picks the names to add and remove, shows the
preview and the command that does the same, and starts the job after the
tenant's name is typed. In the assistant, `change_topics_by_search` of
[the assistant's server](mcp.md) does the same, previewed and confirmed like
every change it makes.

**What keeps them.** A tenant's backup and its export carry its topics, and an
import and a restore bring them back. A rebuild of the catalog keeps each topic
on its row by the row's stable id. A topic is in no storage, so a catalog rebuilt
from the storages without the tenant's database does not bring them back.

**Masked keys.** A masked key may add, remove and read topics on the rows it may
see. A patient, study or series archived as received is answered not found to
it, as a search answers it nothing, and a name held only by such rows is not
listed to it.

**In an assistant.** `read_topics` (views `row` and `names`) of
[the assistant's server](mcp.md) read at once; `add_topics` and `remove_topics`
change a row's topics, each previewed and confirmed. Call `read_topics` with view `names`
first, to reuse a name in use rather than invent a second spelling.

**In the program.** In the catalog, `k` opens the topics of the patient, study or
series under the cursor, with when and by which key each was added. `a` adds
topics: pick names already in use at that level and type new ones, each checked
before anything is sent; `d` removes the topic under the cursor, or others picked
among those the row holds. Each form shows the command that does the same.

## Masked keys

A key made with `--masked` may not learn the values a file held as it was
received. Its search therefore never returns a series archived as received, nor a
study that has one: the rows are the values of files that were read before any
de-identification, so a row's presence would tell the key a value, whatever
the condition. This is stricter than the catalog, which lists such rows with
their values withheld, and with their counts and sizes withheld too
(`countsWithheld`): a patient that holds such a study is listed with no
instance or byte totals, since they would count what the search leaves out
(its studies are still listed, values withheld, so how many it has is not
hidden). The tenant's own totals in its status (`nopacs status`) count every series, so a
masked key is not answered them while the tenant's mask is off (or when the mask
cannot be read): the counts of patients, studies, series and instances, each
storage's use, each replica's series, the quota's use, the studies due to
retention, the recalls and the throughput are answered as 0 with
`countsWithheld` set (the command line prints "withheld"), and the pending
deletes, unresolved corrections and findings are 0 with the status's own flag.
What says how the tenant is set up (bounds, states, times) is kept. Once the
mask is on, the totals are given, as the catalog's are. Counts and facets over
a masked key's rows are exact over the rows it may see.

Every such answer says rows may have been left out: `originalsMayBeOmitted` is
`true` in the answer (and in `nopacs search --json`), `nopacs search` writes a
line saying so beside its table, and the assistant's `search` tool answers it
with a `note`. It says the answer **may** be short, not that it is: it is set
for every search of a masked key while the tenant's mask is off, whether or not
the tenant holds a row archived as received, so it tells nothing of what the
tenant holds, and it never says how many rows were left out or which. An answer
with no row and this set does not mean nothing matches; a key that is not
masked, with a grant on the tenant, searches every row. With the tenant's mask
on (below) the rows are answered masked, and it is not set.

A masked key's DICOMweb search of studies, series and instances
leaves such rows out the same way (an instance archived as received, and every
instance of a series or study that holds one); a retrieve of them, their
metadata, frames and pictures, is refused. See [the security model](../concepts/security.md).

A masked key searching by a UID searches the UIDs the archive holds. For
de-identified data they were replaced at reception, so they carry no original
value, and they are the UIDs the key reads in every file it is served. Searching
by the UID of a study or series archived as received finds nothing: the answer,
count and facet included, is byte for byte the one for a UID the tenant never
held, so it tells the key nothing.

### The tenant's mask

What is said above holds while the tenant's `mask` setting is `off`, the
default. A person with the tenant's admin role may turn it `on` and tick, in
`mask.keep`, which options of the de-identification standard's table (PS3.15
Table E.1-1) a masked key is shown of the series archived as received:

| Box | What the masked key is shown |
|---|---|
| (none) | What the Basic Profile keeps that is a code or a number: the modality, the series and instance numbers, the body part, the image type, the acquisition parameters |
| `full-dates` | Dates and times as received, the times rows were archived and changed, and a study's place among its patient's visits |
| `modified-dates` | Dates, and the times rows were archived and changed, moved back by a number of days that is the same for every date of a patient, and is the key's own; times of day as received; a study's place among its patient's visits |
| `patient-characteristics` | The patient's sex, age, size and weight |
| `device-identity` | The station's name |
| `descriptors` | Nothing more in this version: descriptions and other free text stay withheld, since only a profile at reception cleans them; a later version may clean them on read |

`full-dates` and `modified-dates` may not be ticked together. Names,
identifiers, addresses, institutions, physicians, UIDs and free text are never
shown; nor is an attribute the table does not name, unless it holds a code or a
number (a person's name, a UID, a date or a text the table leaves out may hold
what the profile would have removed); rows are named by their labels. A series a
profile de-identified at reception is answered as it is: the mask is never
applied twice.

The labels themselves are the tenant's naming. A naming template that writes a
value of the file as it is, such as `{PatientID}` or `{StudyDate}` without a
hash, puts that value in the label, and the mask shows labels and lets them be
searched: a tenant that turns the mask on names with hashed values only.

With the mask on, a masked key's search, the catalog and the export answer the
rows archived as received, masked, and every answer says so (`maskNotice` in
the answer, the `Nopacs-Mask-Notice` header of an export, a `Warning` on a
DICOMweb search, which still leaves those rows out since its results carry
UIDs). The search reads the true values and answers them masked, so:

- a condition, an order or a facet may name only a field the mask shows; one
  that names another field is refused, naming the field, why, and the command
  a key that is not masked runs instead. With `modified-dates`, a condition,
  an order or a facet on a date or an archive time is refused too. A catalog
  list may not filter by a range of archive times unless `full-dates` is
  ticked, and one sorted by a value the mask withholds (a study date, a
  description, a visit order with no date box) lists the rows archived as
  received after the rest, in label order. A list newest first, the default,
  still follows the order in which rows reached the archive, though it shows
  no time;
- a count, or a facet's count of a value, of fewer than 5 patients is
  answered as "fewer than 5" (`totalFewerThan`, `fewerThan`), and such facet
  values follow the others, in order of value. The floor keeps a count from
  telling how many patients a small group holds; it does not hide the rows a
  search answers, which a caller may count on its pages, so a search on shown
  values still answers whether such rows are held;
- a masked key may make `mask.searches-per-hour` searches with a condition an
  hour on the tenant (600 by default); past it, it is refused until the hour
  turns;
- with `mask.exact-lookup` set to `true`, a masked key may look a patient up
  by its whole identifier, `PatientID == "..."` alone; the answer says whether
  the patient is held, with labels only, and the log records it as such.

## In the interactive program

The program builds a search by choosing, so no condition is typed. On a tenant's
screen choose search and press enter: the list names every attribute with what it
means and an example. Enter on an attribute opens a form: left and right choose how
to match, tab moves to the value, enter adds the condition. The screen says the
search in words and as the `nopacs search` command that does the same; the `$` line
above the keys quotes the real condition for the shell, so it pastes as shown.
Every attribute has an example. For a text attribute the form offers the values the
archive holds as a list (a value typed that is none of them is still taken), and a
time is written `09:30:00`. On the rows found, `v` asks for a field and lists the
values the rows hold of it with how many rows have each, as `--facet` does.

The level is picked, not typed: `l` on the search screen goes round series, studies,
patients and instances, and the search form's Level offers the same four. The
attributes list ends with a row, `instance`, that says whether the instance rows are
built; on an admin's screen tab, then backfill, builds them. An instance row opens its
own header screen. `A` on a search's rows downloads every row found: it reads them
all (at most 100,000), asks for a directory, shows a plan (how many files and bytes)
and fetches nothing until it is chosen there; a search at the instance level
downloads exactly its instances. The command that does the same is shown beside it.

![The search screen after a condition was added: the attributes, the search in words and the command that does the same](../images/screens/search.svg)

The search screen with one condition added: choose search on a tenant's screen, enter on Modality, tab, the value MR, enter twice.

Tab opens the screen's actions; choose run and count and press enter to read the rows.

![The rows a search found, with the selected row's card](../images/screens/search-results.svg)

The rows that match: tab, then run and count, on the search screen. Enter opens a row; esc goes back to the conditions.

## The command

`nopacs search <tenant> [<condition>] [--level instance|series|study|patient] [--order 'FIELD [desc], ...'] [--count] [--facet FIELD] [--limit N | --all]`;
`nopacs search attributes <tenant>` lists the fields; `nopacs search <tenant> --saved <name>` runs a
[saved search](#saved-searches).
Quote the condition for the shell. Without a condition every row of the level is
listed. `--limit` fetches at most 100 rows by default and the command says when
more exist; `--all` fetches every page. `--json` writes the rows as `{"series": [...], "more": ..., "totalCount": ...}`
(or `studies`, `patients`, `instances`) and, with `--facet`, the facet as a second document
`{"facet": [{"value": ..., "count": ...}]}`. Every flag is in
[the command reference](../reference/commands.md#nopacs-search).

`--refs` writes each row as its reference alone, one per line (`pat-01`,
`pat-01/stu-01`, `pat-01/stu-01/ser-01` or, for an instance,
`pat-01/stu-01/ser-01/<SOP Instance UID>`), the form `dataset download
--refs-file` reads, so what a search finds downloads in one line:

```sh
nopacs search lab1 'Modality == "CT" and study.date last 30 days' --all --refs |
  nopacs dataset download lab1 --refs-file - --out ./ct
```

## From Python and TypeScript

The search the command line runs finds the same rows through the API: a condition, a level, and pages that the client follows for you. In both blocks `client` is made as the guides' [connect](../api/python.md#connect) section ([in TypeScript](../api/typescript.md#connect)) shows, from the variables of the command line. The full task is in the guides: [Python](../api/python.md#search), [TypeScript](../api/typescript.md#search).

### Python

```python
from nopacs.v1 import search_pb2

request = search_pb2.SearchRequest(
    tenant="lab1",
    query='Modality == "MR" and SliceThickness < 1.5',
    level=search_pb2.SEARCH_LEVEL_SERIES,
)
for series in client.pages(client.search.Search, request, "series"):
    print(series.patient_label, series.study_label, series.label)
```

### TypeScript

```ts
import { pages } from "nopacs/node";
import { SearchLevel } from "nopacs/gen/search_pb";

const request = {
  tenant: "lab1",
  query: 'Modality == "MR" and SliceThickness < 1.5',
  level: SearchLevel.SERIES,
};
for await (const series of pages(client.search.search, request, "series")) {
  console.log(series.patientLabel, series.studyLabel, series.label);
}
```

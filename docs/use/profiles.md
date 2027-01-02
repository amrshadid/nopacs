# Profiles, trials and lookup tables

<!-- description: Make a de-identification profile, try it on sample files before use, fill lookup tables, and check the archive against a profile. -->

[Documentation index](../README.md) · [De-identification](../concepts/deidentification.md) · [Receiving](receiving.md) · [The command line](command-line.md)

How to make a de-identification profile, try it before any data depends on it,
describe what it does, find a patient from the identifier a site holds, fill a
lookup table, and check the archive against a profile. What de-identification is,
and what a receiver does with it, is in [the concept page](../concepts/deidentification.md).

## Make a profile, try it, then point a receiver at it

A profile is a JSON document: its bases (the profiles the server ships, listed
by `ProfileService.ListProfileBases`, such as `annex-e/basic:2026d`) and its
own rules. A version never changes; each document stored under a name makes its
next version. `nopacs/longitudinal` and `nopacs/strict` remove Issuer of Accession
Number Sequence (0008,0051); on bare `annex-e/basic` a site that writes its
namespace there adds a rule
`{"selector":{"keyword":"IssuerOfAccessionNumberSequence"},"action":{"remove":{}}}`.

```
cat > research.json <<'DOC'
{"bases": ["annex-e/basic:2026d"],
 "rules": [{"name": "keep-weight", "selector": {"keyword": "PatientWeight"},
            "action": {"keep": {}}, "reason": "dose calculations need the weight"}]}
DOC
nopacs profile create lab1 research --document research.json --note "basic, weight kept"
nopacs profile try lab1 --profile research@1 ./samples/ --changed-only
nopacs profile explain lab1 --profile research@1 ./samples/one.dcm
nopacs receiver update lab1 scanner1 --profile research@1
```

`profile try` runs the version over sample files (or held files, `--record`)
exactly as a receiver would, in memory, and shows each element's value before
and after with the rule that decided it, and whether the file would be archived
or held and why. Nothing is stored and no secret of the tenant is used: each
run has keys of its own, so its remapped UIDs, hashes, shifted dates and codes
never equal what the archive holds (only their form carries over), and it reads
no lookup table (every lookup shows `UNASSIGNED`). With `--receiver`, and for
held files, the receiver's own checks run too, so "passed" means that receiver
would archive the file; without one the verdict is de-identification's alone.
The audit entry keeps the counts per rule and reason as evidence the version
was tried, never a value. At most two trials run at once on a server. `profile explain` shows, for one
file, which rule or base decides each element and why the others do not, with
no value; `profile describe` says in plain words what a version does, with its
method record and every rule it runs;
`profile diff` shows what a new version changes.

To change a profile, `nopacs profile edit lab1 research` opens its latest
document in the editor `VISUAL` or `EDITOR` names. When the editor closes the
document is checked as `profile validate` checks it; a problem is listed and
the editor opens again on what was written. A valid document is shown line by
line against the version it came from, with its warnings, and stored as the
next version once confirmed, with a note (`--note`, or asked for), and only
while the version opened is still the latest (exit 5 otherwise). A document
whose spaces, line breaks or key order alone changed is unchanged and stores
nothing. A changed document declined, refused or with problems is kept in a
file the message names, and so is one the server could not check (unreachable,
say), so a server that does not answer costs no edit; on an interrupt the file
is removed. The editor is given standard input only when it is a terminal,
so answers piped to the command stay the command's. Without a terminal it needs
`--yes` and `--note`.

Trying needs the operator role
(it answers the files' values, and can read held files); making a version needs
admin. Every command takes `--json`.

A rule can also choose elements by their value, and cut only part of a value.
A `valuePattern` selector (an RE2 pattern of at most 256 bytes; the whole value
by default, anywhere in it with `"search": true`) selects the SH, LO, UC, ST,
LT, UT and PN elements whose text matches, at any depth, each value of a
multi-valued element apart with its padding removed. Matching is exact: case
counts unless the pattern says `(?i)`. A value is matched in Unicode NFC: an
accented letter the file wrote decomposed (`u` and a combining diaeresis) is
matched as its composed letter (`ü`), so a pattern writes accented letters
composed, as editors do (a pattern written decomposed is refused as
`bad_pattern`); redact writes what it keeps in NFC. Clean and the
check after compare names in the same form. A search takes the longest
match at each place, so `MRN|MRN\d+` finds the whole MRN. A rule naming an
element by its tag, path, private creator or group wins over it, and it wins
over a rule of a whole VR. The `redact` action cuts the matches of its pattern
out of a text value and keeps the rest: with `{"redact": {"pattern":
"MRN\\d{6}"}}` on Study Description, `Head CT MRN123456 follow-up` becomes
`Head CT  follow-up`. A name component is cut apart from the others, so a name
keeps its `^` and `=`; but a person's name is never partly kept, so redact on a
PN removes it as keep would. The spaces a cut leaves at an end of a value are
padding (PS3.5 6.2) and go before the pattern is tried again, so `[A-Z]+$` takes
every word in capitals the value ends with, not the last alone.

Neither ever passes a value unread or half done: the file is held when a value
a pattern would read is longer than 64 KiB (`too_large`) or cannot be read as
text (`bad_value`), when a pattern finds more than 256 distinct texts in one
value (`too_many_matches`), when the value left after a cut would not be valid
for its VR or would not fit its element (`redact_invalid`), and when a file's
patterns would run past their bound of work (`too_large`: the bytes each reads
times its compiled size). Every distinct text a pattern rule removes or cuts is
searched for by the check after, as a whole word when it begins or ends with a
letter, so a copy of a redacted MRN kept elsewhere in the file holds it.
`profile try` shows each element's `redactions` and `patternMatches`, and
`profile explain` names the selector `value_pattern`. A version that uses
either is of language edition 2; versions that do not keep their checksums.

### Text lists: names of staff, sites and departments

A profile can hold named lists of terms that `clean` and `redact` cut out of
free text, such as the names of a site's staff or its clinics. A list is part
of the version: changing a term makes a new version, as changing a rule does.

```
{"bases": ["annex-e/basic:2026d"],
 "textLists": [{"name": "staff", "version": 3,
                "terms": ["Ann Lee", "Okonkwo-Hale", "North Riverbend Clinic"]}],
 "rules": [
   {"name": "clean-desc", "selector": {"keyword": "StudyDescription"},
    "action": {"clean": {"lists": ["staff"]}}},
   {"name": "cut-comments", "selector": {"keyword": "ImageComments"},
    "action": {"redact": {"pattern": "MRN\\d{6}", "lists": ["staff"], "replacement": "[x]"}}}]}
```

- **A list** has a name (1 to 63 of `a-z`, `0-9` and `-`, starting with a
  letter), a version of its own from 1 (raise it when the terms change, so a
  description tells two lists of one name apart), and 1 to 10,000 terms. A
  profile has at most 16 lists and 20,000 terms in all, at most 512 KiB of
  terms folded and 3 MiB of their forms in every case and Unicode form, in
  UTF-8 and in the character set that writes them longest (`too_large` past
  either: 20,000 terms of ASCII of 25 bytes each take 0.5 MB, 10,000
  accented names of 10 letters 1.6 MB, 20,000 of 5 letters 1.5 MB; 20,000
  of 20 letters are past it). The second bound counts each term's forms
  exactly, written in each encoding the server reads, so a version it
  accepts never has a file refused for the set the file was received in; it
  bounds the automata a version's search holds to some tens of megabytes. In
  a set of several encodings (ISO 2022 code extensions), a form of a term
  written across them that would pass what was counted for the term is left
  to the search of the decoded text. A term is at most 256
  bytes of UTF-8, with no control
  character and no backslash (which separates the values of an element), and
  at least 2 characters, or 1 in a script written without spaces (Han,
  Hiragana, Katakana, Hangul). Two terms of a list that are one once folded
  are refused as `duplicate_term`. A list past a bound is refused whole,
  never cut to fit; a problem names the list's and the term's position
  (`textLists[1].terms[17]`), never the term.
- **Matching** ignores letter case and full-width forms, compares in Unicode
  NFC (an accented letter written decomposed is its composed letter), and
  takes a run of white space in the text for the one space of a term: "ann
  lee", "ANN  LEE" and full-width "ＡＮＮ ＬＥＥ" are "Ann Lee". A term is taken
  only where it stands as a word: on a side where the term ends in a letter or
  a digit, no letter or digit may stand beside it, so "Ann" is not cut out of
  "Annual" nor "Lee" out of "Leeds"; on a side where it ends in punctuation
  ("Dr."), anything may. A term of a script written without spaces is taken
  wherever it stands. Removing what does not identify is a failure as much as
  leaving what does (PS3.15 E.3.3 keeps a descriptor's text that does not
  identify; the MIDI-B evaluation scores over-removal as an error). A soft
  hyphen, a zero-width space, joiner or word joiner, or a zero-width
  no-break space inside a term does not hide it: they are dropped before
  comparing, in clean and in the check alike. Not folded, a limit: full case
  folding (`ß` is not `ss`), compatibility forms (the ligature `ﬃ` is not
  `ffi`) and the Turkish dotted `İ`; an accented letter is its own letter
  (`José` is not `Jose`). List each spelling a site writes.
- **`clean` with `lists`** cuts the terms of those lists, besides the file's
  own identifying values it always cuts, and keeps every other character.
  **`redact` with `lists`** cuts the terms with the matches of its pattern,
  each becoming the replacement, terms that overlap cut as one, a person's
  name component by component; a redact may name lists and no pattern. A rule
  names at most 16 lists, each a list of the profile (`unknown_list`). A
  redact's replacement, and a replace or set constant or template, holding a
  term of any list of the profile is refused (`bad_value`): the check after
  would hold every file the rule writes it into.
- **The check after** searches every value of every file the version makes for
  every term of every list, whether or not a rule named the list, in the text
  of each element and in the raw bytes, in UTF-8 and in the character set the
  file was received in, by the same rule of words. A value of unknown kind
  (OB, UN, private) too long to decode whole (over 256 KiB) is decoded a
  piece at a time in the file's character set, the state of its ISO 2022
  escapes carried from piece to piece, so a Greek name in Title Case in ISO
  8859-7, or a name an escape or a shift splits, is found in it as in a
  short value, as a term and as a value the profile removed. A standard
  element the data dictionary gives binary VRs only (an ICC profile, a LUT,
  pixel, overlay and waveform data) is not searched for the terms, whatever
  VR it was sent with, since names of four letters occur by chance in a few
  hundred kilobytes of random bytes. An encapsulated document (0042,0011)
  is read by its MIME Type (0042,0012): one of text (`text/*`, such as a
  CDA's `text/XML`, `application/xml`, `application/json`, or a type ending
  in `+xml` or `+json`) is searched as text, and a term in it holds the
  file; any other (a PDF, whose text is compressed) cannot be searched.
  The MIME Type is the sender's word: a document labeled text whose bytes
  are not text (a zero byte inside it, the start of a PDF, zip, gzip or
  other binary format, or a PDF's filtered streams) cannot be searched
  either. The basic profile dummies the Encapsulated Document, so under it
  and the profiles built on it a PDF is replaced before the check unless a
  rule keeps it. So under a profile with text lists, **every file that keeps an
  encapsulated document that is not text, a PDF report or one with no
  MIME Type, is held** as `residual_value` with the kind
  `list_unsearchable` and the element's path, whatever the document
  holds. A site that receives PDF reports removes the document, or
  replaces it with a dummy of two zero bytes (which keeps the Type 1
  element present), by a rule:

  ```
  {"name": "drop-pdf", "selector": {"keyword": "EncapsulatedDocument"},
   "action": {"dummy": {}}, "reason": "a PDF cannot be searched for the lists' terms"}
  ```

  (`{"remove": {}}` in place of `{"dummy": {}}` removes it), or receives
  such files with a profile without lists. Everything else is searched: a
  standard text element sent as OB (the dictionary says it is text), a
  value sent as UN, a private value whatever its VR, and a value of a tag
  the dictionary does not know. A private value of
  unknown type is read in the character set the file declares as well as in
  UTF-8 and ISO 8859-1, so a name written in GB 18030, Shift_JIS or another
  declared set in a private element is recognized as a name, removed and
  searched for.
  A label a naming rule made from a value as received is searched too. A term
  found again, in a value the profile kept or anywhere else, holds the file as
  `residual_value` with the kind `list_term` and the element's path, never the term. So a
  list is also a list of words that must not leave the site: a term a profile
  keeps somewhere holds every file that has it.
- **Terms are never printed.** `profile try`, `explain`, `diff` and their
  `--json`, problems, errors, logs and audit entries never hold a term;
  `profile describe` gives each list's name, version, number of terms and the
  SHA-256 of its terms folded and sorted, each followed by a line feed, so two
  lists written apart are seen to be the same; `profile diff` lists each list
  added, removed or changed between two versions with those summaries on
  each side. The checksum is not keyed, so a list of a few terms could be
  found from it by hashing guesses: it is answered only to a key that may
  read the terms. A masked key (an outside model's) is never answered a term
  nor what confirms a guess of one. A version with lists is answered to it
  with its lists' names and versions and no term, and without its expanded
  form and its checksum, which covers the terms (`terms_withheld`; `profile
  export` refuses such a document); a list's summary without its checksum.
  It may not store a version with lists (the answer for a document equal to
  a stored version would confirm it), nor try or explain a stored version
  with lists (whether a value changes tells a guessed name in the list from
  one that is not); it may check a document of its own (`profile
  validate`). Masking bounds what the API answers, not what goes through the
  archive: a key that may both send files and read archived headers can send
  a file holding a guessed word and see whether it was held or cut, and so
  learn whether the word is a term. Give a masked key one of the two, not
  both. A private creator holding a term, or a value the profile removed
  from the file (the patient's name written as a block's creator), is
  withheld from the report of elements no rule named. A list's term is
  found in a creator by the same rule of words as the check after; the
  patient's name and identifiers are found anywhere inside a creator, as
  part of a longer word too.

Bounds of the work: the terms of every list are found in one pass over a text
whatever their number, and a file's searches for them share clean's bound of
work; past it the file is held (`too_large`). A list of 10,000 terms adds about
30 µs to clean a text of 1 KiB, and about 45 ms to the check after for each
MiB of text and binary values a file keeps outside its pixel data (measured
on a 10-core Apple silicon laptop). A stored version's automata are built
once, by one caller while the others wait, and kept in a cache all its
receptions, jobs and corrections share, bounded by the bytes of the automata
it holds (256 MiB by default, the setting `deid.list-cache-bytes`), the
least recently used dropped first; the
raw forms of up to 8 character sets per version are kept with them and
counted. A document tried, described or validated builds its own, uses them
and drops them, never entering the cache. Each file's check counts the
automata it searches with in the memory it takes from `deid.memory`.

### Write the archive's labels and visit number into a file

A `replace` or `set` template is literal text and placeholders in braces
(`{{` and `}}` write a brace):

- `{#Keyword}` or `{#GGGGEEEE}`: the keyed hash of a top-level text element's
  value as received, the code a naming rule's `{#...}` makes;
- `{label:patient}`, `{label:study}`, `{label:series}`: the label of the file's
  patient, study or series in the archive;
- `{@visit}`, or `{@visit:N}` padded to N digits (1 to 9): the visit number of
  the file's study among its patient's studies, 1 for the first.

PS3.15 E.1 lets a replaced identifier be the de-identified one, so a site that
wants each file to name its patient and visit as the archive does writes them
into Clinical Trial Subject ID (0012,0040) and Clinical Trial Time Point ID
(0012,0050) (PS3.3 C.7.1.3, C.7.2.3):

```
{"name": "subject", "selector": {"keyword": "ClinicalTrialSubjectID"},
 "action": {"set": {"template": "{label:patient}"}}, "reason": "the file names its patient as the archive does"},
{"name": "visit", "selector": {"keyword": "ClinicalTrialTimePointID"},
 "action": {"set": {"template": "ses-{@visit:2}"}}, "reason": "the file names its visit as the archive does"}
```

The values are the archive's, never read from the file nor made by the
profile: the labels the receiver's naming rule gave the file's patient, study
and series, and the study's visit number, reserved when the study's first file
is received, whether or not the naming rule writes it, so every file of a
study holds the same number. A version that uses them is of language edition 5.

A template is checked when the version is stored, each problem naming the
position in the template and the fix: an unknown placeholder (`{label:subject}`,
`{@run}`), a width that is not one digit, and a label in an element of VR CS,
which holds no lower-case letters, `.` or `-` (Clinical Trial Subject ID is LO
and Clinical Trial Time Point ID is LO, so both take them). A file is held
(`deid_failed/bad_value`, with the rule's name) rather than archived with a
value that is not the archive's, when the label written is longer than its
element holds (a label of 70 characters into an LO of 64), when a label is
empty, and when the study has no visit number (one the catalog rebuilt from
metadata written before the numbers were kept).

The check after searches a written label as any other value: a label is
the archive's own identifier and passes, but a label that holds a value the
profile took out, such as a naming rule that writes the Patient ID as it is,
holds the file as `residual_value` at the element written, so the template
opens no way around the check.

The other places that run a profile give it the same values: a check or
dry-run job, a re-run, an edit's judge and the copy a send job or a forward
rule makes for a sender's profile read the
labels and visit number from the catalog for the series in question, so a
patient relabeled and then re-run (see
[Run a newer version over the archive](#run-a-newer-version-over-the-archive))
gets the new label in its files, once the relabel is purged. A template of labels alone reads nothing of
the original and needs no key to remake. `profile try` with no receiver shows
the stand-ins `patient-label`, `study-label`,
`series-label` and visit 1 where the values go; with `--receiver` it shows
the labels that receiver's naming rule makes of the file (its hashes made
under the trial's own key) and visit 1.

## Describe a version, and try it with no server

`nopacs profile describe lab1 research@1` says what the version does in plain
words: for each class of element (names of persons, identifiers and addresses,
dates, times and ages, UIDs, private elements, pixels, the rest), which
elements are removed, kept, emptied, remapped, shifted, hashed or looked up,
those under a condition marked; the defaults and what is never kept whatever
the rules say; and the method record every file it makes carries, the text a
DICOM Conformance Statement needs (PS3.15 E.1.1, E.3): the PS3.16 CID 7050
codes in De-identification Method Code Sequence (0012,0064) with their
meanings, the values of De-identification Method (0012,0063) this server
writes (the meanings, the version, nopacs' and go-dicom's versions), Patient
Identity Removed (0012,0062) YES, and Longitudinal Temporal Information
Modified (0028,0303). A version whose own rules keep what an Annex E base
changes claims no code, and says why. Then every rule in order (`--no-rules`
leaves them out); `--json` gives all of it. The classes are judged from each
rule's selector and VRs, not from a file: an element's own decision is
`profile explain`'s. Needs the operator role.

### Structured reports: text a person typed

A structured report's content is a tree of content items, each named by a
concept (a code) and holding a value of its type: a text, a name, a date, a UID,
a code, a measurement. Over a version built on `annex-e/basic:2026d`, each item
of a concept that PS3.15 Table E.3.4-1 lists is treated by its row: the basic
profile's code, or an option's where the version is built on one that gives a
code (Retain Device Identity keeps a Device Observer Name, Clean Descriptors
cleans a Comment). X removes the item and what it holds; D replaces its value
by a dummy (a UID is remapped, a reference's UIDs are remapped as any UID is);
K keeps the value; C cleans the text, or shifts a date under Retain
Longitudinal Temporal Information with Modified Dates. The rest of each item,
and the items inside it, follow the profile's rules.

- With `annex-e/clean-structured-content:2026d`, the report keeps its items. An
  item of a concept the table does not list (a site's own template) is treated
  by its value type, at any depth: a text is cleaned, so the names the file
  holds elsewhere leave it; a name is given a dummy; a date or a time is a
  dummy, kept under Retain Longitudinal Temporal Information with Full Dates
  and shifted under Modified Dates; a UID is remapped, and kept under Retain
  UIDs. A code, a measurement, coordinates and references follow the profile's
  rules. The file records the option's code (113104) in (0012,0064).
- The value of an item the table removes that names a person, an
  organization, a device or a place, or identifies (an accession number, a
  serial number, a UID), is searched for in what the file keeps, as the
  attribute of the same meaning is (Institution Name for an organization):
  Clean Descriptors cuts it out of a description, and the check after refuses
  a file that still holds it. A value the file keeps whole at its top level
  (an organization that is also the Manufacturer) is not searched for, so once
  a value is kept there, a copy of it in a description is kept too. A
  comment, a finding, a conclusion or a Device Description is removed with no
  search, so an ordinary
  word ("Normal") the report's codes repeat does not hold it. An organization,
  a device or a place in an item nested under a removed one (a comment, a coded
  item) goes with it and is searched for the same way.
- The meaning of an unlisted container's concept, a text its template's author
  wrote, is given a dummy.
- A value an item holds beside the one its Value Type (0040,A040) declares, such
  as a Text Value in an item typed NUM or CODE, or in one with no Value Type, is
  treated by its own kind, as in an item the table does not list: with the option
  a text is cleaned, with the basic profile alone it is removed. So is every
  value in the report's root, the one its Value Type declares too. Where the
  table removes or replaces that kind of value for the concept, it does so here
  too; the rest of the item stays.
- A Text Value that is in no content item (in a table, its cell or a column's
  definition, in the item of a code, a measured value or a reference, or in a
  file that is no report) is cleaned with the option and removed without it. A
  name, a date, a time or a UID there follows its row of Table E.1-1. The
  content items of a sequence that is not Content Sequence, Acquisition Context
  Sequence or Specimen Preparation Step Content Item Sequence count here too: a
  text item of a CT's Protocol Context Sequence (0040,0440) keeps its name and
  Value Type and, without the option, loses its text. A content item rule of
  your own that keeps it applies there.
- In the cells of a TABLE item (PS3.3 C.18.10) a text (Selector UC Value
  (0072,006F)) is cleaned with the option and emptied without it, a UID (Selector
  UI Value (0072,007F)) is remapped, or kept under Retain UIDs, and bytes nopacs
  does not read (OW, OF, OD, OL, OV) are emptied. Names, dates and short texts
  follow their rows of Table E.1-1; numbers and codes stay.
- An item that refers to another names it by its position (Referenced Content
  Item Identifier (0040,DB73)). When items before the target are removed the
  identifier is written again, so it names the same item. When the target itself
  is gone, or the identifier names no item or cannot be read, the content item or
  the table's cell that holds it is removed, with what it holds: a wrong
  reference is worse than none. In any other item (of a Referenced SOP Sequence)
  the identifier goes alone. `profile try` shows each. A version not built on the
  basic profile leaves an identifier that named nothing; where a rule of it took
  the target out, the item by reference goes, or the identifier alone from an
  item that has a Value Type.
- With the basic profile alone, Table E.1-1 gives Content Sequence (0040,A730) a
  dummy: each item becomes a dummy of itself by the table's basic column, and
  an item of a concept the table does not list is removed, since PS3.15 E.3.4
  lets a report's content stay only under the option. A container of such a
  concept stays as the frame of the items it holds, the meaning of its concept
  name (a text its template's author wrote) given a dummy. A report all of
  whose items go keeps an empty Content Sequence.
- A rule of your own version that names an item's value (a `contentItem`
  selector, a path, or a tag such as Text Value) stands over the table: it
  keeps, replaces or holds as it says. A rule over a whole VR, a group or a
  value pattern does not keep an item the table removes: it was not written for
  that item. Nor does a rule by VR keep or clean a value the table replaces when
  the file wrote it in another VR than the element's own (a Text Value as LT). A
  version that removes every element no rule
  names (`nopacs/strict:1`) keeps removing a text the table would only clean.
- A rule of your own that names the value and keeps, cleans or redacts what the
  table removes or replaces, or keeps or redacts what it cleans, is warned of
  when the version is checked, stored or described (`keeps_base_change`, each
  concept named), and the files record no code of PS3.16 CID 7050: neither
  113100 nor 113104 is true of them. A rule by VR, group or value pattern counts
  where it leaves more of a value the table replaces or cleans, and so does one
  that keeps the meaning of the concept of a container the table does not list
  (Code Meaning (0008,0104)), that keeps the text, the UID or the bytes of a table's
  cell, or a Text Value that is in no content item, by its path (a clean of
  either text counts only over the basic profile alone). Two more count: a clean
  of Content Sequence
  (0040,A730) or Acquisition Context Sequence (0040,0555) where your bases
  remove it or give it a dummy, as the basic profile alone does, since the
  items of concepts the table does not list then stay; and a `generalize` of a date the table removes
  or replaces, whose true year stays. A rule that removes or empties the value,
  or writes one that holds nothing of it (a dummy, a constant, a hash, a shifted
  date), leaves the codes.
- With the option, a rule of your own over an item the table does not list (a
  `contentItem` selector of your own code, with `keep` or `redact`) decides that
  item's text alone: what it leaves there stays, with no warning, and the files
  still record their codes.
- Where profiles stack (the tenant's base profile, a receiver's, a route's, a
  destination's), each layer's table and own rules decide an item as that
  profile alone would, and the strictest decision stands. A receiver's clean of
  every Text Value (0040,A160) keeps no item the tenant's profile removes, and
  an item the tenant's own rule keeps stays under a receiver not built on the
  basic profile, but not under one that is. A keep in any profile above the
  tenant's says nothing: it never keeps an item a table removes. What a
  profile's redact or value pattern finds in a value another one replaces is
  still searched for in what the file keeps, and so are the names and
  identifiers of a report one profile keeps item by item and another removes or
  empties whole.
- The table's codes are matched by Code Value and Coding Scheme Designator as
  the edition the DICOM library holds writes them. The concepts it writes
  "NCDR [2.0b]" are matched by the designator `NCDR` with the Coding Scheme
  Version (0008,0103) `2.0b`, or with none; another version is not listed. The value is read from Code
  Value, or from Long Code Value or URN Code Value when the item codes its
  concept that way. A retired SNOMED-RT style code (designators SRT, SNM3 or
  99SDM) is read as its SNOMED CT concept where PS3.16 Annex O gives the
  equivalence, and a retired DCM code as the one PS3.16 Annex D, Table D-1, says
  replaced it (121060 History as 11329-0 of LOINC), for the concepts the table
  lists. Any other retired code counts as not listed. An item known only by such
  a DCM code, or by NCDR's version, takes the stricter of its row and of what an
  unlisted item is given, so an option never keeps it whole where an unlisted
  one would go.

**Without the basic profile, the option cleans no text.** A version that takes
`annex-e/clean-structured-content:2026d` but is not built on
`annex-e/basic:2026d` keeps its reports' content items as they are: no item is
judged by its concept or value type, and typed text is not cleaned. A telephone
number, an address, or a name the file holds nowhere else stays. A name or
identifier removed elsewhere in the file is still searched for afterwards, and a
file whose text holds one is held, not archived. Creating, changing, checking
and describing such a version says so (the warning `keeps_report_text`); nothing
is refused. Either add `annex-e/basic:2026d` to its bases, or empty the text:

```
{"name": "report-text", "selector": {"keyword": "TextValue"}, "action": {"empty": {}},
 "reason": "what a person typed into a report may name the patient"}
```

Cleaning takes out the names and identifiers the file holds elsewhere, not
every kind of text a person may type (a telephone number, an address). To take
out what a person typed into items of concepts the table does not list, add a
rule of your own:

```
{"name": "report-text", "selector": {"keyword": "TextValue"}, "action": {"remove": {}},
 "reason": "what a person typed into a report may name the patient"}
```

### UIDs that follow a listed twin

Besides the attributes PS3.15 Table E.1-1 lists, two UID attributes that name
an instance or the equipment follow their listed twin when no rule names them
(PS3.15 E.1.1 item 5). SOP Instance UID of Concatenation Source (0020,0242)
takes SOP Instance UID's decision, so it maps to the same new UID as its source
instance, and Creator-Version UID (0008,9123) takes Device UID's. A local
vocabulary UID (Coding Scheme UID, Context UID, Mapping Resource UID, Context
Group Extension Creator UID) is remapped unless the standard registers it.

At a receiver that joins results to their archived study
([Results that join their study](receiving.md#results-that-join-their-study)),
the UIDs a result shares with the study it joins are the one exception:
the archive gave them, so they are kept as they are, never remapped again,
and are not values the check after looks for. A UID of another study is
remapped, even one the archive gave, and so are the result's own Series and
SOP Instance UIDs, so the result is always a new series. Such a receiver
cannot run a profile that retains UIDs. A profile for results keeps the sequences
the result references its source by (Source Image Sequence, which the basic
profile removes; a structured report's Content Sequence), so those UIDs are
there to keep:

```
{"name": "keep-sources", "selector": {"keyword": "SourceImageSequence"}, "action": {"keep": {}},
 "reason": "a result names the images it was made from"}
```

### A tenant's base profile, and the effective profile of a receiver

A tenant may name a base, a profile version every receiver's profile must be at
least as strict as: `nopacs setting set deid.base-profile floor@1 --tenant lab1`
(the tenant's admin; a masked key never sets it). The actions are ordered by
strictness: keep, then hash, shift and generalize, then replace and dummy, then
empty, then remove, then quarantine. A rule that lets through more of an element
than the base decides for it is refused, with every such rule as a detail of the
error (`loosens_lower_layer`; `incomparable_actions` when a rule and the base's
have the same strictness and differ, such as a hash and a shift). It is judged
where a profile is pointed at: when the base is set, against every receiver that
de-identifies and every archive rule's and destination's profile of the rule set
each runs; when a receiver is added or its profile changed; when a rule set
that names profiles is created with activation or activated; and when a
quarantined file is released through a named profile. A later rule of a profile
for an element replaces its earlier one (an option after the basic profile), and
only the one that decides is judged. Pixel rules are not judged as layers.
An image is decided by the base's pixel rules when one matches it (the last that
does), and by the receiver's own only when no pixel rule of the base matches, so
a receiver's catch-all rule never replaces what the base does to an image.

`nopacs profile describe --effective lab1 scanner1` prints the receiver's profile
stacked over the base: one row for each selector with the action that decides
it, the layer it came from (`receiver` for what the receiver's profile names,
`tenant` for what only the base names) and that layer's profile version.

An element both layers decide is decided by the stricter of the two decisions,
each made as the layer would alone: a base's rule for one tag does not weaken a
receiver's rule for a whole VR, and the other way round.

The effective profile is what runs. A reception de-identifies a file by the
receiver's profile (or the archive rule's) stacked over the base, read for each
file, so an element the base decides and the receiver's profile does not name
is decided by the base, and a base set or changed is taken by the next file
received. A trial or an explanation as a named receiver runs the same stack.
Each instance's metadata line records the base beside the profile
(`base_profile`; the profile stays the receiver's, so the instance still has
its profile provenance and may be sent). If a base can no longer be stacked
(a profile of the receiver loosens it, or the base is gone) the file is held
as `deid_failed`, cause `profile_unusable`, never archived with less. Files
archived before a base was set are not changed by it. Use `deid coverage` below
to see what no rule named.

`nopacs profile try --local --document draft.json ./samples/` runs the same
trial as `profile try` inside the command, with no server and no tenant: the
engine and the check after run in the process, under keys made for the run and
thrown away, every lookup `UNASSIGNED` unless `--lookup` gives its table's
codes, pixel template rules reading `--template-file`, nothing sent and, without
`--out`, nothing written. The
document may be a version's export (`profile export`, or its `--json` answer,
which names the version; one whose checksum this build does not reach is
refused). Files are read one at a time, each up to 64 MiB, at most 4096 files
under one directory; the verdict is de-identification's alone, with
`receiver.header-limit` and `deid.pixel-limit` at their defaults. The answer
and `--json` are those of a server's trial with no receiver.

## De-identify before sending

A site can de-identify on its own machine, before anything leaves it:

```
nopacs profile export lab1 research@3 --json > research-3.json
nopacs profile try --local --document research-3.json \
  --lookup subject=codes.csv --template-file devices.json \
  --out ./deidentified ./study/
```

No server is contacted by the second command. Each file is de-identified by the
same engine a server runs, checked after by the same separate read, and written
only if it passes.

**What is written, and where.** `--out DIR` gets
`DIR/<study UID>/<series UID>/<SOP instance UID>.dcm`, named by the new UIDs of
the written file, never by anything of the input's name or path, which may name
a person. Directories are created for the owner only (mode 0700) and files 0600
(on Windows, a file is readable by the current user alone); a directory that
already exists keeps its own mode. Each file is written to a temporary name and
then given its own, and an existing file is never replaced: two inputs of one
instance give one output, the second reported. `DIR` may not be, or lie inside,
a directory given to read, and no file given to read may lie under `DIR`: a
later run would read what an earlier one wrote and write it again under new
UIDs. An empty `--out` is refused.

**What is not written.** A file that would be held (`held: <reason>`, as a
receiver's quarantine says it), that needs a lookup code you did not give, or
that cannot be read is not written. The report lists every file as `written` or
`NOT written` with the reason, and the command exits 5 when any was not written.
A file under a directory that does not begin as a DICOM file does is not used,
and a link or another entry that is not a regular file is not followed or read;
the report counts each, and neither changes the exit status. A run that is
interrupted lists what it had written. The report names input files as you gave them, so treat
it as identifying. `--json` gives the same as `files`, `written`, `notWritten`,
`notDicomSkipped` and `notRegularSkipped`.

**Lookup tables.** `--lookup TABLE=FILE` gives a table's codes, in the CSV
`profile lookup import` reads (value, code, and for a Patient ID optionally its
issuer), at most 10,000 entries a table. A value with no code is never given
one here, even by a rule that would assign the next code on a server. An entry
with a namespace applies to no file, since a namespace is a receiver's.

**Pixels.** Pixel rules apply as on a server. A rule that fills by template
reads the templates of `--template-file` (the file `deid template import`
reads); an image no template or rule covers is held.

**The keys are not the server's.** A local run makes keys of its own and throws
them away; the installation's secrets are never brought to your machine. So the
UIDs, hashed values (a hashed Patient ID among them) and shifted dates it writes
differ from the ones the server would make for the same files, and from another
local run's. Within one run they agree: give all of a patient's and a study's
files in one run, or they arrive as different studies and, with a hashed or
shifted value, as different patients. Lookup codes are yours and stay the same
from run to run.

**What the server would do differently.** No tenant base profile is stacked
over the document, no rule conditioned on a receiver applies, and there are no
archive labels: a file a rule writes `{label:...}` or `{@visit}` into is not
written. What a server receives is de-identified again by its receiver's
profile, and its naming rule reads the de-identified file: give the profile a
rule that leaves a Patient ID (a lookup or a hash), since the basic profile
empties it.

## Find a patient from its identifier, and fill lookup tables

The archive keeps no map from a label or a code back to the identifier it
replaces. When a person withdraws consent, an admin finds their data the
forward way, from the identifier the site holds:

```
nopacs deid code lab1 --patient-id -          # reads the ID from standard input
nopacs deid code lab1 --value - --json < id.txt
```

The answer is the keyed hash of the value under the tenant's naming key (what
`{#PatientID}` writes into a label and a `hash` rule into a file), the patient
label each receiver whose naming rule makes it from that hash alone gives the
value, whether the catalog holds that patient now, and the code each lookup
table holds for the value. `--attribute` names another attribute (a keyword or
eight hexadecimal digits); the value's padding is removed as its VR says,
exactly as at reception. It needs the admin role on the tenant, takes one value
per call, at most 60 calls a minute a key and 60 a minute into one tenant (exit
7 past either), and each call is in the tenant's audit log, written before the
answer (a call whose entry cannot be written is refused), and in the server's
log, with the key and the attribute, never the value. `--patient-id -` and
`--value -` read the value from standard input, keeping it out of the shell's
history and the process list. The call is never served over HTTP GET, so a
value never travels in a URL.

A Patient ID is unique only within the issuer that gave it, so the archive
tells patients apart by their **patient identity**: the Patient ID together with
its Issuer of Patient ID (0010,0021) and the identifying values of the Issuer of
Patient ID Qualifiers Sequence (0010,0024). The default patient label, the date
shift, a `hash` or `lookup` rule on the Patient ID, and the check against
deleted patients all key on it. Give the issuer as the files give it:

```
nopacs deid code lab1 --patient-id - --issuer HOSPITAL_A
nopacs deid code lab1 --patient-id - --issuer-qualifier UniversalEntityID=2.16.840.1.113883.3.1 \
  --issuer-qualifier UniversalEntityIDType=ISO
nopacs deid code lab1 --patient-id - --namespace site-b   # a Patient ID that came with no issuer
```

A file with no issuer takes its receiver's namespace (`receiver create --namespace`)
in the issuer's place; each receiver's patient label is answered under its own
namespace, while `--namespace` chooses the one the keyed hash and lookup codes
are answered under. A Patient ID with no issuer under the default namespace
keeps the label, shift and codes of its value alone. A site's own naming rule
that writes `{#PatientID}` keeps hashing the Patient ID alone.

Within one study, a file that adds or lacks the Issuer of Patient ID is archived
under the study's patient when its Patient ID matches, so one patient has one date
shift. The study's identity is sealed per study, with one issuer allowed to join a
study named without one, and only within the receiver's namespace. Every other
mismatch (another Patient ID, or another issuer) is held as `patient_mismatch`.

A `lookup` rule replaces a value by the code its table gives it. Codes are
assigned in order on first sight (`"onMissing": "LOOKUP_MISSING_ASSIGN"`), or
chosen by a person beforehand: then a file whose value has no code is held
(`deid_failed`, `lookup_missing`), and the codes are imported from a CSV of
value and code:

```
printf 'value,code\n98890234,SUBJ001\n' > cohort.csv
nopacs profile lookup import lab1 patients cohort.csv
nopacs profile lookup list lab1
```

Each value is stored as its keyed hash, never as given (its padding removed as
an LO value's). For a table a `lookup` rule on the Patient ID reads, a third
column `issuer` and a fourth `namespace` store each entry by its patient
identity, which is what the rule meets in a file from that issuer (or with no
issuer, through a receiver of that namespace); an entry with both empty is
stored by its value alone:

```
printf 'value,code,issuer,namespace\n98890234,SUBJ001,HOSPITAL_A,\n98890234,SUBJ002,,site-b\n' > cohort.csv
```
 An import is all or nothing, at most 10000 entries: one value
with two codes in the file, or one code for two values, refuses all of it,
naming the entry; values the table gives another code, or codes it gives
another value, refuse all of it too, answered by how many conflict and never
which, so an import cannot be used to learn whether a person is in the table.
An entry it already holds is counted unchanged. A code assigned later in order
passes over every imported code. A key makes at most 10 imports an hour,
stored or refused (exit 7 past it). Every import is audited before its answer,
with counts and no value or code. Import needs admin; `lookup list` (each
table's count, nothing else) needs operator.

## Check the archive, and dry-run a version over it

```
nopacs deid check lab1 --wait
nopacs deid dry-run lab1 research@2 pat-0017 --wait
nopacs job failures lab1 <job id> --warnings
```

Both are jobs of the kind deid that change nothing: no catalog row, no stored
byte, no lookup table. `deid check` verifies each archived instance against the
profile version its catalog row records, by what that version would leave of
each element the archive holds: no element it removes (a private element it
does not keep among them), no value in an element it empties
(`kept_value`), nothing but what the IOD keeps of an element it removes or
empties unless required; Patient Identity Removed (0012,0062) YES;
De-identification Method (0012,0063) naming the version; and no UID outside the
standard's registry that a file the tenant received carried, found by
remapping the file's UIDs with the tenant's UID key, as the reception did, and
looking them up in the catalog (the lookup answers only whether one was found;
a UID the remapping itself made, as in de-identified data received again, is
none). Only Study, Series and SOP Instance UIDs the catalog holds are
recognized: an original Frame of Reference UID, or a Referenced UID of an
instance never archived, is not. An instance archived as received passes with
a note. An archived file no longer holds the Patient ID a version that shifts
dates keyed each patient's shift by, so both jobs give the engine the
instance's patient label in its place; a check compares no shifted date, only
which elements remain. `deid dry-run` runs a version (NAME alone is the latest, fixed when the
job is made; `--own` runs each instance's own) over each archived file in
memory, as `profile try` does: keys made for the job, never the tenant's; no
lookup table read; the check after; no receiver's checks. It says what the
version would archive and what it would hold and why.

A rule's conditions read the instance's reception: its receiver, its calling AE
title when its files came with exactly one, and its receiver's called AE title
as configured now. A condition on Modality, SOP Class UID, Manufacturer, Model
Name or Software Versions reads the archived file, which says what the file
said only where the archiving version kept that element. In a check, an element
whose decision rests on such a condition, or on a reception fact not known, is
a note (`check|undecidable|<tag>`), not a finding; in a dry run, the version
decides on what the archive says.

With no target a job judges the whole tenant. `job watch`, `show`, `failures`,
`cancel` and `retry` work on them as on send jobs: a unit per series, progress
recorded every 64 instances or second, a cancel seen within one batch, a
restart judging again at most one batch per unit. `job show` adds the counts
per rule and per reason (`rule|<rule>|<action>`, `hold|<reason>|<cause>`,
`check|<finding>|<tag>`, `class|<SOP class>|passed`), names and tags only,
never a value read from a file; `--json` gives them as `tallies`. A file larger
than 64 MiB is not read and passes with a note (`too_large`); one whose bytes
differ from the catalog's checksum is `damaged_in_storage`. A dry run holds
about three times the file it judges, and a pixel rule's image within the
lower of `deid.pixel-limit` and 256 MiB. The server works at most two units of deid
jobs at once, one per tenant, and their reads count in the same bound as the
API's and the senders'. Both need the operator role.


## See what no rule named: the coverage report

```
nopacs deid coverage lab1 --refresh
nopacs deid coverage lab1 --json
```

A profile decides each element a rule names; every other element is decided by
a default (a private element is removed, any other kept or removed as the
profile's `unnamed` says). `deid coverage` lists those: every standard element
and every private element, by its private creator and its element within the
creator's block, that files archived by a receiver that de-identifies held as
received and no rule named, with its VR as the file gave it, how many instances
held it and how many times in all. It is where to look for a vendor's private
elements. It holds no value of any file. A private creator is a vendor's name
written in the file; one that is not printable ASCII of at most 64 bytes, or
that holds a value the profile removed from the file or a term of its text
lists, is shown as `(withheld)` and its elements are counted together. A key
that is masked may read it. A name written as a private creator is
withheld only when the part of the name that matches is at least three
characters long, so a very short name used as a creator may be shown.

The report is built by a job of the kind `deid_coverage`, made by `--refresh`
(operator on the tenant), which reads each series' metadata file once, line by
line, and adds up what each line records of its unnamed elements, a page of
series at a time in the tenant's database: a restart goes on after the last
page, and no series is counted twice. It reads no instance's file and writes no
storage. A series whose metadata is missing or not in its form is counted skipped
and the report is marked partial. A line records the elements only when it was
written by a build that does, for a file a receiver de-identified; an instance
archived as received, or before that, is counted as read but not as recorded.
A line lists at most 1,024 distinct elements; the occurrences past it are
counted, not listed. A report lists at most 100,000 distinct elements. Only the
latest report is kept: a new job's end replaces it. Without `--refresh` the
command shows the stored report and says when there is none.

## Run a newer version over the archive

A profile version that takes more from a file than the one that archived it
(a newer, stricter version) can be run over data already archived, as a job of
the kind `deid` in the mode `rerun`:

```sh
nopacs deid rerun lab1 pat-0017 --profile research@5 --reason "the site now removes KVP" --preview --wait
nopacs deid rerun lab1 pat-0017 --profile research@5 --reason "the site now removes KVP" --wait
```

It needs the admin role on the tenant and is refused to a masked key. When the
tenant has a base profile, a version that does not stack over it is refused when
the job is made (`loosens_lower_layer`), and the files are judged and the new
revisions made by the version stacked over the base, as a reception runs it;
each new revision's line records the base in force. A target
is a patient, a study or a series; with none it is the whole tenant. `--reason`
is recorded in the audit log with the request. `--preview` writes nothing: its
tallies count what would change, by element and action
(`rerun|element|00180060|remove`), the files left alone (`rerun|unchanged`) and
the files that would be held, with no value.

The archived file is the only original there is, and what the version that made
it decided is already done in it (a hash, a remapped UID, a shifted date), so a
re-run does not run the newer version whole. It does, to each archived file,
what the newer version decides otherwise than the older one and only where it
lets through less: an element it removes, empties, replaces by a constant,
generalizes or cleans, or adds. Each file that changes becomes a new revision
through the path `correction edit` uses: the superseded revision stays on every
copy until the purge, `correction undo` gives it back before then (the file's
profile version and the series' catalog values with it), the series' metadata and
checksums name the new revision, and the new revision's method record
(De-identification Method, 0012,0063) names the newer version. The check after
runs over each new revision before it is written, searching for the values the
newer version took out and for its text lists. A file the newer version changes
nothing in is skipped and not rewritten.

A re-run also takes out what an earlier nopacs left in a file and this one
removes under the very same rules: a term or a value `clean` cuts today, a match
of a `redact`, a date not yet made coarse by `generalize`, an item of a
structured report, a value under a constant. So after an upgrade that takes more
out, run the version that archived the files over them again (`--profile` naming
that same version); a second such run finds nothing and changes nothing. What
the archive wrote itself (a hash, a remapped UID, a shifted date, a code, a
constant, a dummy, the patient label) is never taken for a value received: it is
not hashed, remapped or shifted again, and `clean` does not cut it from a text
(but a value a template of hashes makes, which is not told from one received).

A `clean` in a re-run finds only what the archived file and the text lists still
tell it. The patient's name is no longer in the file, so a name an earlier nopacs
left in a report's text or a table's cell is not found by it, and the file counts
as unchanged. Where that matters, run a version whose rules remove those elements
(Text Value, Selector UC Value) or whose text list holds the names.

Nor does a re-run take back the codes a file already records (De-identification
Method Code Sequence, 0012,0064), whether or not it changes the file. A version
whose own rule keeps a text or a UID of a table's cell, or a text in no content
item, records no code in the files it receives from now on, and those archived
before keep the codes they have.

Run the version that archived the files first, and a newer version that dropped
a rule after it. Where a file still holds something its own version takes out and
the newer one leaves, the newer is refused
(`deid_failed/rerun_run_own_version_first`): the new revision would carry the
newer version's name, and no later run would look for what is left.

A re-run goes over every file in its scope, whichever version archived it. So an
older version run over a whole tenant also changes files a newer one archived, and
takes out what that one rightly keeps (the first version removes Convolution
Kernel, the second keeps it). Name the patient, study or series that holds the
files `job failures` lists, and run it with `--preview` first. The file's own
version may refuse it too (`rerun_catalog_element`, `residual_value/...`): the
file then stays as it is, under both.

Some values cannot be told from one received, so a re-run leaves them as
archived and counts the file, changed or not, under `rerun|undecidable|` and the
kind of value. `job show`, `--wait` and the job's screen say what each means:

| Kind | The file holds | Why it cannot be told |
|---|---|---|
| `shift` | a date the version shifts | a shifted date looks like any other |
| `lookup` | a value the version looks up in a table | a code may look like any text |
| `hash` | a word of 16 small letters where the version writes a hash | about one hash in thirty has no digit either |
| `replace` | a value a template makes from hashes | the values it was made of are gone, so it cannot be made again |
| `label` | a Patient ID that is not the patient's label, in a file nothing else changes | the label holds it (`pat-1` renamed `pat-12`), as a label made of an identifier would |
| `clean` | the description of an overlay in the pixels, which a rule keeps | it reads the same once the overlay is cleared |

Such a count is usual: every file under a version that shifts dates has one,
though the archive made every date. It matters where an earlier nopacs, or a
person's edit, may have left a value received. Look at a file's header then, and
where that is so run a version that removes or empties the element: it takes the
value out whoever wrote it. A hash or a remapped UID of another form is known for
a value received, and holds the file (below).

A `redact` whose pattern is bound to an end of the value, such as `[A-Z]+$`, cuts
on until nothing there matches, the space a cut leaves being padding (PS3.5 6.2).
Files archived before nopacs did so at reception may lose one more word or more
by a re-run, once. A replacement that ends in a space the pattern reaches
(`"REMOVED "` with `[A-Z]+$`) is refused in a new version, as what it writes at
the end of a value would be cut again. A stored version with one still runs, but
cannot be carried into a new one as it is, nor with only the space dropped: files
it archived can move only to a stricter action there, such as `remove`. Under such a
version, a replacement of two words or more (`"NAME REMOVED "`) grows at each cut,
so a file it cuts at the end of a value is held at reception (`too_large`), where
it was archived before.

A version whose text list gained terms, or whose `clean` or `redact` names more
lists, is stricter than the one before and is run like any other: the added
terms are cut from what those rules read, and every file is searched for them. A
file that holds one where no rule cuts it is refused (`residual_value/...`).
A list that lost a term is refused (`loosens_lower_layer`), and so is a list the
newer version no longer has, unless one of its lists holds every term of it: the
files are searched for the newer version's terms alone.

A version that writes the archive's labels or visit number by a template
rewrites the elements it writes them into wherever they differ from the catalog's, so a patient, study or series
relabeled after reception gets its new label by a re-run, even of the version
that archived the file (`--profile` naming that same version); a value the
older version kept as received there stays searched for. The relabel holds
its target until it is purged, so a re-run started before then rewrites none
of its files: each is refused with the detail `held_by_correction` (counted
under `hold|skipped|correction`), the job ends `partial`, `job show` and
`--wait` say how many files were not rewritten and why, and `job failures`
lists them. Purge the relabel (`nopacs correction purge TENANT ID`, or wait
for its grace period to end) and run the re-run again. An instance archived
as received passes with a note: a profile run over it is a reception's work.

A new revision whose Patient ID ends empty, absent or a dummy holds the
patient label, as a reception writes it; a label longer than the 64 characters a
Patient ID holds is written as its first 47 characters, a hyphen and 16
hexadecimal digits of its SHA-256, so two long labels stay apart. A Patient ID
that holds another value under an older version after whose action there a
reception writes the label (the label of before a relabel, most often) is
replaced by the current label too, so the file names its patient in Patient ID
as the catalog and a label template do; the value it held is not known to be
the archive's own, so it stays searched for, and a new label that holds it
(`pat-1` relabeled `pat-12`) holds the file at the patient's level. A file
whose Patient ID holds such a value is rewritten for that alone, but left as it
is, and counted under `rerun|undecidable|label`, where the new label holds the
value and nothing else of the file changes.

A file is not written, and `job failures` lists it with a fixed detail, when:

- the check after holds it (`residual_value/...`, `deid_failed/...`). An
  archived Patient ID the newer version takes out is taken for the identifier
  received unless the archive wrote it itself: a hash the older version made, a
  dummy, or exactly the patient label under an older version after whose action
  at Patient ID a reception writes the label (remove, empty, dummy, or
  remove-unless-required, which a keep, clean or redact of Patient ID becomes).
  An identifier received is searched for in the whole new revision and in the
  patient, study and series labels, the label written in its place included,
  even when the label is that very value (a patient relabeled to it). An
  archived Patient ID equal to the label under such an older version is taken
  for the label the archive wrote and is not searched for: a file left by
  another tool or by hand holding an identifier, under a label that is that
  identifier, is not told apart from it, so such a label is corrected by a
  relabel;
- the series' patient, study or series label holds a value the newer version
  takes out (`residual_value/...`, at the label's level), as a reception holds a
  file whose label carries one;
- it still holds something the version that archived it takes out and the newer
  one leaves (`deid_failed/rerun_run_own_version_first`): run that version over
  it, then the newer;
- the newer version would shift or look up an element the older one left, would
  hash or remap one the older version changed (replaced, hashed, generalized),
  would hash the Patient ID, or would replace or set an element by a template
  whose placeholders read an element the older version did not keep as received
  or the Patient ID (`deid_failed/rerun_needs_original`): the value would have
  to be made from the original. A hash, a UID remapping or a template of an
  element the older version kept as received is made from the archived value,
  which is the value received, under the tenant's keys, so it is the value a
  reception under the newer version writes, and the value received leaves the
  file. A shift is keyed by the patient's identity, and a hash of the Patient ID
  is taken over that identity, which the archive no longer holds;
- an element the older version hashes or remaps holds a value neither writes (one
  an earlier nopacs left, or a person's edit), or one it shifts stands in a file
  that records no date shifted (Longitudinal Temporal Information Modified,
  0028,0303, is not MODIFIED): `deid_failed/rerun_needs_original`, unless the
  newer version takes the element out. A UID that the archive holds for a study,
  series or instance archived as received is not one;
- the file still holds what the version takes out, but the rule that decides it,
  or one that would keep it, has a condition on an element the older version
  changed or a fact of the reception no longer known
  (`deid_failed/rerun_needs_original`): what stands there may be what the version
  keeps;
- the newer version changes an element the catalog is built on, such as a UID,
  the study date, a character set the file does not declare yet or how the pixel
  data is laid out
  (`deid_failed/rerun_catalog_element`);
- the file's character set would not be kept by a rewrite
  (`deid_failed/rerun_charset`);
- the newer version would change the image's pixels, by a pixel rule's fill or
  by clearing an overlay embedded in them (an overlay with no Overlay Data, in a
  bit of every sample) that the older version kept, or whose description it kept
  and the newer one takes out, and the archived pixels are
  not known to be those received. A re-run makes that change only over pixels
  archived as received, with the same pixel step a reception under the newer
  version runs (its fill, its check of frames and sizes against
  `deid.pixel-limit`, and what it records: Burned In Annotation NO and the Clean
  Pixel Data code for a fill by rectangles), so the new revision's image is the
  one that reception archives. The newer version's pixel rules are judged
  stacked over the tenant's base profile, as a reception runs them, and the
  checks below about the pixels and the instance's history apply whenever the
  newer version has a pixel rule, even when it would change nothing in the
  file. It holds the file instead when:
  - the older version has pixel rules too, or the file's method record says a
    pixel rule filled it at reception (the Clean Pixel Data code, or the
    detector's note), such as one of the base profile in force then: the fill
    is already in the pixels (`deid_failed/rerun_pixel_rules`);
  - the series was defaced, wholly or in part, or a correction (an edit, a
    relabel, an earlier re-run, a replace) rewrote the instance since its
    reception (`deid_failed/rerun_pixels_not_original`): only an instance never
    rewritten is known to hold the pixels received, and the values a rule's
    condition reads, such as Modality, as received;
  - a condition of a newer pixel rule reads an element the older version
    removed or changed, or a fact of the reception no longer known, or a rule
    that fills by template needs Manufacturer, Manufacturer's Model Name or
    Station Name and the older version did not keep them
    (`deid_failed/rerun_pixel_conditions`): whether the rule matched the file
    received cannot be told, so the file is held even when nothing of it would
    change;
  - the fill would write the image uncompressed (a lossy syntax, or one no coder
    here writes) or describe its samples otherwise, which changes what the
    catalog is built on (`deid_failed/rerun_catalog_element`, naming Transfer
    Syntax UID or Photometric Interpretation);
  - the pixel step itself refuses the image or a frame does not decode, as a
    reception would hold it (`deid_failed/pixel_region_outside`,
    `deid_failed/pixels_undecodable` and the other causes of a pixel rule);
  - the newer version would change Float or Double Float Pixel Data
    (`deid_failed/rerun_pixel_changed`);
- the file records its face removed and the series' defacing record names no
  method, or one the file does not record (`deid_failed/rerun_defacing_record`).
  A new revision keeps what the archived file records of work the re-run leaves
  in it: the defacing code and method of a defaced image, and the Clean Pixel
  Data code and Burned In Annotation NO of an image filled at reception that the
  re-run does not fill again; every other code is the newer version's own;
- the tenant's base profile does not stack with the version that archived the file
  or with the one run (`deid_failed/profile_unusable`): both are run stacked over
  the base in force now, so a base added later that conflicts with the archived
  version refuses its files even to that same version, which an earlier nopacs
  answered as unchanged;
- the newer version lets through more than the older one, or cannot be compared
  with it, by the layer rule of [the tenant's base profile](#a-tenants-base-profile-and-the-effective-profile-of-a-receiver)
  (`loosens_lower_layer`, `incomparable_actions`): a looser version would need the
  original, which de-identified data does not keep;
- a hold covers the instance (`held_by_hold`);
- another correction not ended holds it (`held_by_correction`): a relabel, an
  edit or a move still undoable keeps what it covers until
  it is purged. The file is rewritten by a re-run after that purge.

A re-run touches pixels only as described above. To blank images already
archived by the tenant's pixel templates as they are now, under the version that
archived them, run `nopacs deid rerun <tenant> [target] --pixels --reason TEXT`
(see [pixel templates](pixel-templates.md)).

The files a series' run changes are published together, up to 64 instances or
64 MiB of new files at a time, as one correction of the series in the name of
the key that made the job (which is checked again before each one): one
rewrite of the series' metadata, one entry in the audit log, one
`correction undo`. A larger series takes several such corrections, each of
other instances, made one after the other and undone in the reverse order (once
a later one is purged, or its purge has started, the earlier ones can no longer
be undone; see [correcting](correcting.md#edit)). When
a hold, another correction or a change since refuses a batch, its instances are
published one by one, each its own correction, so only the instance refused is
left. Holds, the overlap with other corrections and
the purge apply as to an edit, and the job goes on after a restart: an instance
already at the newer version is met again as unchanged, and a batch not
published is judged again.
A job stops being served when its key is revoked or loses the admin role: the
remaining instances are refused as `key_refused`.

### Try a version over a receiver's last receptions before pointing it there

`receiver update --profile` needs the new version tried first, whether the receiver runs another version or archives as received:

```sh
nopacs receiver try-profile lab1 scanner1 --profile research@5
nopacs receiver update lab1 scanner1 --profile research@5
```

The trial runs the version over the first archived file of each series of the
receiver's newest studies (the setting `deid.change-trial-studies`, 20 by
default, 1 to 200), as `deid rerun --preview` does, and records how many files
it would change and hold. It answers the counts, each element it changes with
its action and in how many files, and why files would be held; no value of any
file. The command that points the receiver is refused when the version was
never tried for that receiver, when its trial read no file (a receiver that
has received nothing shows nothing), or when its trial found files it would
hold. `--force` with `--force-reason` makes the change anyway; the audit entry
of the change says it was forced, why, and what the trial had found. The same
gate stands in front of the other ways to run a version on a receiver: making
a rule set active (`CreateRuleSet` with `activate`) or activating one
(`ActivateRuleSet`) when an archive rule names a profile version the receiver
does not already run needs each such version tried, or `force` with a reason,
audited alike. A change of the tenant's base profile (`deid.base-profile`) is
not gated by trials, since a base applies to every receiver: it is checked
for strictness against every receiver and rule set, and audited. The trial reads
one file of each series, not every instance: a file of the series that differs
from the first is found by `deid rerun --preview` over the whole target.

# Routing studies with rule sets

<!-- description: Drop files as they arrive, and route each study to a storage, a sender or quarantine, with versioned rule sets: write, test and activate them. -->

[Documentation index](../README.md) · [A reception, end to end](receiving.md) · [De-identification](../concepts/deidentification.md) · [The command line](command-line.md)

## Rule sets

A receiver's routing is a **rule set**: a numbered version, never changed
once made. A change is a new version, and the receiver runs the version it is
pointed at, so the version a reception records always means the rules it was
routed by. A rule set has three phases:

- **Discard rules** judge each file by itself as it arrives, before anything
  else is decided about it. The first whose condition holds drops the file: it
  is counted and never archived ([Drop files with a rule](#drop-files-with-a-rule)).
- **Archive rules** run in order over the first file of a new study's first
  reception, as received (the first, by SOP Instance UID, of its first series,
  by Series Instance UID), before any byte of it is de-identified. The first
  whose condition holds chooses the study's storage and, optionally, a
  profile version that de-identifies it in place of the receiver's. No rule
  holds, and the rule set's default decides: the receiver's storage and
  profile, or, with `quarantineUnmatched`, every file held as `unrouted`.
- **Forward rules** all run, over each reception's first file. Each whose
  condition holds forwards the reception to its senders when it reaches done:
  one send job per series the reception brought, or, with a **series filter**,
  one per such series whose first file the filter holds for. A series that an
  earlier arrival of the study brought is never sent again by a later
  reception's rule. A rule may name a
  **destination profile**: each copy is de-identified by it, over the archived
  file, and checked after by the same check a reception runs, before it is
  sent (DIMSE senders only). A destination profile may only tighten what the
  archive's profile did: a rule of it that would keep more of an element is
  refused with `loosens_lower_layer`. The same holds for an archive rule's
  profile over the receiver's: a rule naming a profile that would keep more
  than the receiver's profile removes is refused, when the version is made, when
  it is activated and when the receiver's profile is changed. Only the
  element rules are compared, never the pixel rules: a route's or a
  destination's own pixel rules decide its images, so a profile with weaker
  pixel rules than the receiver's is accepted like any receiver's profile
  (an image at risk of burned-in text that it does not fill is held, never
  archived unfilled), and a rule may name the receiver's own profile version.
  The tenant base's pixel rules are the floor: they decide first for every
  receiver and route.

The receiver's own `--forward-to` senders still receive every reception.

### Drop files with a rule

Some files a scanner sends are never wanted: localizers, a vendor's screen
captures, a series sent twice under another description. A discard rule drops them at
the receiver:

```json
{
  "discardRules": [
    {"name": "no-localizers", "when": "ImageType[2] == \"LOCALIZER\"",
     "reason": "scout images are not read"}
  ]
}
```

All three fields are required. The condition is written in the language below,
over the file's header as received. The reason is one line of at most 256
characters, repeated in the audit log, the events and the assistant's answers:
it is your own text, so never write a value of a file in it.

**A dropped file cannot be had back.** Its sender is told success (see
[what a sender is told](#what-the-sender-of-a-dropped-file-is-told)) and may delete
its own copy. So:

- Say what is to be dropped, not what is to be kept. An attribute the file does
  not hold makes a comparison false, so `not (ImageType[2] == "AXIAL")` drops
  every file without a third image type.
- Try the version first. `nopacs route dry-run` judges every instance of the
  receiver's latest studies and says how many each rule would have dropped, and for
  how many that cannot be known because de-identification removed what the
  condition reads.
- `nopacs route activate`, and `route create --activate`, show the same before a
  version with discard rules runs, and ask for the receiver's name. `--yes`
  skips both. The terminal program shows and asks the same.

**In doubt a file is kept.** A rule drops a file only when its condition was read
and holds. A file whose header cannot be read is held or kept, never dropped. An
attribute that is there but cannot be read for certain keeps the file, whatever the
condition asks of it, `absent` and `not` too:

- bytes that give no value: only blanks or, in a comparison, a representation (VR)
  that holds no text or number, or a wrong length;
- text that does not decode in the character set the file declares, or past ASCII
  when it declares none;
- a number, date or time that is not one. One bad value of several is enough;
- a private attribute whose representation the file does not say (UN, as every one
  in an implicit VR file may be), when it is compared and is not plain text, or is
  compared with a number. A private attribute whose creator is missing is not read either;
- something else in a sequence's place, or a file that writes an attribute twice.

Such a file is counted as not judged, and `nopacs route hits` shows how many each
rule has. An attribute that is there with no bytes at all is absent. Archive and
forward rules, and searches, read all these as no value, as they always have.

**What is judged.** Every file that arrives: by DICOM, STOW-RS, an import, or a pull from
another archive. Three kinds are not: a file a person released from quarantine,
since the person decided; a copy of a study from another tenant of the
installation; and a [rejection note](correcting.md#rejection-notes-from-a-sender) the
receiver's rejection policy applies, since the images it rejects would stay in use.
A dry run counts an archived note like any file. A file sent by STOW-RS that the server
had not told dropped before it stopped is kept when it starts again, and counted as not
judged. A change of version applies to files that arrive about a second
after it, and a drop is always decided by the version that runs at that moment.

**What is kept** of a dropped file is a count: by rule, version and study, with
the size and the first and last time. At a receiver that de-identifies the study is
kept under the UID the archive gave it, never the original. Which instances were
dropped is not kept, so a file sent twice is dropped twice and counted twice.
While a receiver of the tenant takes MPPS, the archive's UIDs of dropped instances are kept
for some days, so that a performed step that names them can be complete.
Each batch written adds one entry to the audit log (`reception.files_dropped`)
and one event ([`FILES_DROPPED`](../reference/events.md#filesdropped)) per rule. A masked
key is not sent the event.

A study whose files are all dropped makes no patient, no study and no reception. A
[prepared study](prepared-studies.md) they were meant for goes on waiting.

#### What the sender of a dropped file is told

| How it came | What is answered |
|---|---|
| C-STORE | 0000, success. No status of the standard says "taken and not kept" (PS3.4 Table B.2-1), and any other makes a modality stop or send the file again |
| Storage commitment | the instance is never committed: it is reported failed with `0112H`, no such object, when the request's time runs out ([Storage commitment](commitment.md)) |
| STOW-RS | in the Failed SOP Sequence with the Failure Reason `D001H`, nopacs' own ([Conformance Statement](../../CONFORMANCE.md#45-dicomweb-services)); 409 when no file of the request was stored. A file the rules cannot judge for now, because the database is away, is refused as a temporary failure |
| `nopacs upload`, `client.store`, `store` | listed as dropped, apart from stored and refused; never sent again |
| An import, a pull | a count of its own in the job and its report; it does not make the job partial |

A modality that deletes its images on a success status deletes the dropped ones
too. Have it ask for storage commitment if it must keep what the archive does not.

### A route's own naming rule

An archive rule may carry a `naming` rule of its own, in place of the receiver's
([Naming rules](receiving.md#naming-rules)): one receiver fed by sources that name
their studies differently files each by its own rule. The rule that routes a
study's first file names that study, and every later series of the study follows
the same route, so a study is never labeled by two rules. The rule is kept with
the version, is checked as the receiver's is, and on a receiver that
de-identifies may put no value into a label unhashed. On a receiver that
archives as received, a rule that puts a value identifying a person into a
label is refused unless `route create` or `route activate` is given
`--allow-identifying-labels`, the audit entry then naming the placeholders,
and a masked key may put no value into a label unhashed at all.

## Conditions

A condition is written in the condition language a search uses too:

```text
Modality in ("CT", "MR") and SeriesDescription contains "t1"
calling_ae == "SCANNER1" or called_ae prefix "ARCH"
ImageType[2] == "LOCALIZER"
ReferencedImageSequence.ReferencedSOPClassUID present
(0029,"SIEMENS CSA HEADER",10) present
(0018,0050) < 2.5
```

`=` compares text with case and accents folded, `==` exactly; `prefix`,
`like` (`*`, `?`), `contains`, `words`, `matches` (RE2), `in`, ranges and
`present`/`absent`, joined by `and`, `or`, `not`. A condition may read private
elements, whose contents are not known from their tags; values are never shown
without `--show-values`, which a masked key may not use. A field is a keyword, a tag,
a value index, a sequence path (any item), a private tag by its creator, or
the catalog fields `calling_ae` and `called_ae` (absent for a file not
received by DIMSE; a discard rule that reads one keeps a file the server finds
again after a crash, whose caller is no longer known). `TransferSyntaxUID` and
`SpecificCharacterSet` are read as the file declared them; `route dry-run` and
`route explain` cannot tell them of an archived instance. No other field of the
file meta information (group 0002) is read: a discard rule that names one is
refused, and in an archive or a forward rule it is absent. **An attribute the file does not hold makes a comparison
false, never an error.** `present` holds for any attribute with bytes that are more than blanks, binary and
long ones too. A value longer than 1024 bytes cannot be compared: an
archive rule that reads one holds the study as `unrouted` (`route_unusable`),
whatever rules come after it; a forward rule that reads one forwards nothing.
In a discard rule such a value leaves the file kept.
**No condition may read who the patient is**: Patient's Name and ID, other
patient IDs, birth date and time, addresses, telephone numbers and any
attribute whose VR is PN are refused, at any depth.

A time keeps the fraction of a second its file wrote, as in a search: a
condition `StudyTime == 10:15:00` does not hold for a file written `101500.25`;
write `StudyTime >= 10:15:00 and StudyTime < 10:15:01` to take the whole
second ([what a search can name](searching.md#what-a-search-can-name)).

## Making and running a version

A rule set is a JSON file (the API's `RuleSet`):

```json
{
  "archiveRules": [
    {"name": "site-a", "when": "calling_ae == \"SITE_A\"", "storage": "lab-a"},
    {"name": "mr", "when": "Modality = \"MR\"", "storage": "lab-b",
     "profile": {"name": "strict", "version": 2}}
  ],
  "quarantineUnmatched": true,
  "forwardRules": [
    {"name": "t1-to-ai", "when": "Modality = \"MR\"", "series": "SeriesDescription contains \"t1\"",
     "senders": ["ai"], "destinationProfile": {"name": "ai-copy", "version": 1}}
  ],
  "comment": "split by site; T1 series to the AI service"
}
```

```sh
nopacs route create lab1 scanner1 rules.json --activate
nopacs route get lab1 scanner1                 # the version it runs
nopacs route list lab1 scanner1                # every version, newest first
nopacs route export lab1 scanner1 --out rules.json
nopacs route activate lab1 scanner1 2          # back to version 2; 0 runs none
```

An activation (with `create --activate`, or `activate`) is refused, and a new
version not stored, when a rule names a storage, sender or profile version the
tenant does not have, a storage that is a replica or of the archive tier, a
profile on a receiver that archives as received, or a destination profile that
loosens. A storage or a sender the running version names cannot be removed.
Making and activating need admin, and are refused to a masked key when they
could forward.

An archive rule's profile version that the receiver does not already run is
also refused until it has been tried over the receiver's last receptions
(`nopacs receiver try-profile`) with no file it would hold. `--force` with
`--force-reason TEXT`, on `create --activate` or `activate`, activates without
a trial (a receiver that has received nothing has none to try over); the
reason is audited.

## Trying a rule set

- `nopacs route explain lab1 scanner1 --file f.dcm --calling-aet SCANNER1`
  (or `--instance PATIENT/STUDY/SERIES[/UID]` for an archived instance) shows
  what a version decides, rule by rule, and the comparison that decided each:
  its tag, VR and whether the file holds it. The values it saw are hidden
  unless `--show-values`, which the audit log records and a masked key is
  refused.
- `nopacs route dry-run lab1 scanner1 --version 3 --studies 200` tries a
  version on the receiver's latest studies, one metadata file read per series
  and the study's AE titles, beside the rules that routed them: `same`,
  `changed` or `unknown`. The archive's headers are de-identified, so a
  study whose result depends on an attribute its profile removed or
  replaced is `unknown`, never counted as matching or not. A masked key is
  refused a run that would read a study archived as received.
- `nopacs route hits lab1 scanner1` counts, per rule and version, the
  receptions it routed and the series its forwards sent, from the record
  each reception keeps; and what each discard rule dropped or could not judge.
  `--study PATIENT/STUDY` counts what was dropped of one study.
- `nopacs profile try --receiver NAME` applies the receiver's archive rules,
  as before.

## What is kept

- **The archive choice is the study's.** The rule that chose, its version
  and profile, and the AE titles of the first file are kept with the reception
  and with the study; every later arrival goes where the first did. Should
  two receptions of a study be routed apart all the same (two receivers at
  the same moment), the files of the second to archive are held as `unrouted`
  (`study_elsewhere`).
- **Forwards are each reception's own.** A later arrival is forwarded by the
  rules the receiver runs when it is identified, over its own series.
- **A release** naming a storage (`nopacs quarantine release ... --storage`)
  chooses the storage only; the archive rules still choose the profile.
- **Limits.** 64 discard rules, 64 archive rules and 64 forward rules per version, 16 senders
  per forward rule; a condition at most 16 KiB, 16 levels and 64
  comparisons; a version's conditions at most 256 KiB together; a dry run
  at most 1000 studies and 20,000 metadata files, and, for a version with discard
  rules, 200,000 instances.

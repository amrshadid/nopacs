# Changelog

All notable changes to nopacs are written here. The form is
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- A DICOMweb search with `fuzzymatching=true` matches person names as a C-FIND
  that agreed to fuzzy names does (PS3.18 8.3.4.2): without accents or case,
  family and given name in either order, each by its beginning, at the study,
  series and instance level. Studies and series come newest first, and a
  search that stops at the most rows one search reads answers what it found,
  with a `Warning` header that says so.
- A receiver's Query/Retrieve can give each caller its own C-MOVE destinations
  and its own limit of associations at once: `--qr-caller
  SITEB@10.30.0.0/24+to:site-b+max:2`, in the contract
  `CallerRule.move_destinations` and `CallerRule.max_associations`, and in the
  interactive program. The first rule that matches a caller decides, whole. A
  destination that is not the caller's is answered `A801`, as one that does not
  exist, and the audit log says why. `--qr-move-as-called` makes a C-MOVE call
  its destination under the title the caller called, which the audit log names
  in both its forms. A receiver saved before behaves as it did. Change a receiver's Query/Retrieve with this version's
  command line and clients from now on: an earlier one writes the block whole
  without these settings.
- `nopacs catalog series --no-defacing-record` (`without_defacing_record` in
  `ListSeries`, in both clients and in the assistant's `list_series`) lists the
  CT and MR series with no defacing record: those archived while defacing was
  off, those an earlier version left alone without saying so, and those that
  hold only other objects, such as secondary captures. Run it once after
  upgrading. The interactive program's list of series has a DEFACED column.

### Fixed

- The audit entry of a change to a receiver's Query/Retrieve or worklist block
  says everything the block turns on, before and after: `allow_identified`,
  `require_tls`, `transcode`, and which services it answers. It named the
  callers and destinations only, so who let a receiver answer identified data
  was not in the log.
- An audit entry of a large change keeps the count and digest of each of its
  lists, and one that still cannot hold every detail says how many it left out
  (`details_left_out`). Some were dropped without a word.
- A caller whose association is rejected after it was admitted is not refused
  its next one while the first connection is still open: the rejected one no
  longer counts against `qr.caller-associations`.
- Background work and requests that look for jobs of one kind read only those
  jobs, so many sends waiting for a system that is down no longer slow them.
  Automatic repair finds a storage's earlier repairs however old they are. The
  largest instance a tenant holds, a read of its whole instance table, is read
  only while a repair is queued or running, no longer every hour for every
  tenant; a `replica.repair-lease` that is too short is therefore logged once a
  repair is asked for.
- **More is held, and more is changed, where face removal is on.** Face removal
  now looks for a head whatever the series is labeled, and looks at its own
  result before a series is recorded as defaced. Look through the quarantine
  after this upgrade for `deface_failed`.
- A series is no longer missing from searches for good when a storage did not
  answer during a delete. Deleting the file a series' search values were read
  from, or undoing that delete, reads the values again from a file; when that
  read failed, the series kept none until a rebuild. The server now notes the
  series and reads the values again by itself, soon after and then at growing
  intervals of up to six hours. `nopacs search attributes`, `nopacs
  tenant status`, the interactive program and the assistant's
  `search_attributes` say how many series a search may miss until then
  (`series_owing` in `ListSearchAttributes`). Series that lost their values
  before this upgrade are not found by it: rebuild the catalog for those.
- After the undo of an edit, a search no longer finds a series by the edited
  values when the series had no search values before the edit.
- `ListSearchAttributes` withholds the count of series a backfill skipped from a
  masked key on the attributes of instances too, as it did on those of series.
- A head is looked for whatever the label. A CT or MR series whose Body Part
  Examined names another part (`CSPINE`, `CHEST`, `WHOLEBODY`), or whose field
  of view is over 450 mm, was archived with any face it showed, even under
  `required`. Now a head found in it is fitted alone and defaced on the full
  images, or held with the reason when that fails; with none it is archived as
  before, recorded `not_a_head`. A view that may hold a head which cannot be
  told from the rest, as with arms against it in an MR, or that holds two, is
  held with the new reason `head_not_found_in_view`. A scan that ends at the
  shoulders, the chin or the mouth holds no head. Knees, legs, feet, hands and
  wrists are left by their label, and so is a stack under 100 mm thick labeled
  as another part, as most sagittal MR of the spine are, and a thicker one
  narrower than the head labeled `SPINE`. A series labeled as another part that
  comes in parts is judged part by part, and a part that shows too little of a
  head is archived.
  **CT for planning radiotherapy is reached now**: filling skin with air changes
  a dose computed on it, so give its receiver `--deface off`.
- The result is looked at. A series was recorded as defaced when the fill was
  made where the fit put the face, even when part of it was still there. It is
  now refused with the new reason `face_left` when the rim of an ear stays
  beside the head, when a nose folded over the edge of an MR stays behind it, or
  when the nose, the lips or the chin did not move back; a refused series is
  held under `required`, and under `on` archived as it came with the reason. A
  fit whose face, forehead or top of the head lies about a centimeter or more
  off the head's own is refused as `fit_too_poor`. This does not find a template
  pitched against the head, one less than about a centimeter off, or cheeks left
  just behind the mask; `docs/use/defacing.md` lists what else it does not. A
  series whose face another tool had removed is likely to be held now.
- A head smaller than any this was proven on, or of a patient under 13 by the
  Patient's Age in the file, is refused with the new reason
  `outside_proven_size`. Most profiles remove the age, and then only the size
  tells. A masked key reads this reason and `head_not_found_in_view` as
  `fit_too_poor`.
- The ears of a head wider than the template are now filled, by going on
  sideways at the height of the ears alone.
- An RT Structure Set drawn on a series whose images were all held was archived
  under `required` when another object of the series, such as raw data, had been
  archived. It now waits with cause `awaiting_referenced_series`, as it does
  while any image of its series is held for its defacing.
- A series whose every defaced file was held by the check after
  de-identification was recorded as defaced when another object of it, such as
  raw data, was archived. It now has no record.
- A series that makes the face removal engine fail no longer ends the server,
  and again at each start: it is refused as `pixels_unreadable`, held under
  `required`, and the error is in the log with its stack.
- A masked key is refused the pixels of an MR or CT image labeled `CSPINE`,
  `SPINE` or `WHOLEBODY` that is not defaced. A scout labeled `CSPINE` or
  `WHOLEBODY` is held under `required`; one labeled `SPINE` is archived as
  before, since most are of the back. An image labeled as any other part is
  refused when its series' record says a head was found, or may be, in it and
  was not defaced.
- More is held now where face removal is `required`. A CT or MR series that
  held a scout image (Image Type LOCALIZER) was archived whole with its face,
  and nothing said so, even when it was a head scan with one scout in it.
  Scouts are now judged apart: the head is defaced and archived, and a scout
  that may show a face (its Body Part Examined names the head or neck, the
  cervical spine or the whole body, or no part nopacs knows) is held as
  `deface_failed` with cause `localizer`. Scouts
  of other parts of the body are held too when the scanner names no part. A
  scout of another modality than its series leaves the whole series held. Under
  `on` a scout is archived with the reason recorded, and a defaced head with a
  scout beside it is recorded `partly_defaced`.
- The audit entry of a held part taken into a later reception
  (`reception.deface_gathered`) named the cause `awaiting_series`, which a masked
  key is not told elsewhere. New entries name the cause as a masked key reads
  it; entries already written are not changed.
- A CT or MR image series that face removal left alone (`not_a_head`,
  `not_a_volume`, `localizer`) was archived with no record of it. Each one now
  has a record with its reason, except a series archived earlier without one,
  which stays without so that it can be found.
- Releasing a held file with its face into a defaced series lost the measures of
  what had been defaced; they are kept. Files sent again to a series defaced in
  part are recognized as the same when they match the archived copy, as they
  came or defaced.
- `series show` said that a series recorded `partly_defaced` was archived as it
  came; it now says that the face was removed from some of its images only.
- A masked key reads the quarantine causes `localizer` and `awaiting_series` as
  `not_a_volume`, and finds both by that cause, so it is not told a withheld
  Image Type.
- More files can be held after this upgrade: what a de-identification profile
  takes out of a structured report is searched for in more of the file (the
  next two entries).
- A receiver's, route's or destination's profile no longer keeps an item of a
  structured report that the profile below it removes or replaces by PS3.15
  Table E.3.4-1. A rule such as a clean of every Text Value left an
  organization's, a device's or a comment's text in the file. Each profile's
  table and rules now decide an item apart, the strictest decision stands, and
  a keep above the tenant's profile never keeps an item a table removes. What a
  redact, a hash or a value pattern of one profile finds in a value another
  replaces or removes, and the names and identifiers of a report one profile
  keeps item by item and another removes whole, are still searched for in the
  rest of the file, which is held when they are there.
- An organization, a device, a place or an identifier in a structured report
  item nested under one the profile removes (a comment, a coded item) is
  searched for in the rest of the file, as when the item stands alone. A file
  that still holds it is now held.
- Structured report items under the retired DICOM codes 111401, 113853, 113922,
  121037, 121043, 121060 and 121109 are treated as the concepts that replaced
  them (PS3.16 Table D-1), and NCDR's concepts as the table lists them, by
  Coding Scheme Version 2.0b or none; before, they counted as not listed. No
  stored version keeps more of such an item than it did. A re-run to a newer
  profile version takes them out of files already archived.
- A profile version whose own rule keeps, cleans or redacts a structured report
  item's value, or the meaning of a container's concept, that the basic profile
  removes or replaces, keeps the year of such a date (generalize), or cleans a
  report the basic profile alone gives a dummy, says so (warning
  `keeps_base_change`), and its files no longer record the codes 113100 and
  113104 in De-identification Method Code Sequence. A rule by VR, group or value
  pattern counts too.
- A masked key's DICOMweb search of series could be refused as too broad (413)
  or answered depending on a value of series it may not see: those in a study
  that holds another series archived as received. They now take no part in the
  search.
- A name asked with fuzzy matching in a C-FIND left out names where its last
  letter joins the next one, as Bengali and Tamil vowel signs do.
- A text in a structured report beside the value an item declares is now
  treated by its own kind. A Text Value (0040,A160) in an item whose Value Type
  is a number, a code, a name or a container, in an item with no Value Type, in
  the report's root, or in no content item (a table, its cell, the item of a code
  or a measured value, the name of a container's concept, another file's header)
  stayed in the file as typed, a name in it too. With the Clean Structured
  Content option it is cleaned, with the basic profile alone it is removed, and
  where PS3.15 Table E.3.4-1 removes or replaces the text of an item's concept it
  does so here. The text items of sequences such as Protocol Context Sequence
  (0040,0440), in images too, count as in no content item.
- The text in a cell of a structured report's table (Selector UC Value
  (0072,006F), PS3.3 C.18.10) stayed as typed: PS3.15 Table E.1-1 has no row for
  it. It is cleaned with the Clean Structured Content option and emptied with the
  basic profile alone. A UID in a cell (Selector UI Value) is remapped unless
  Retain UIDs is taken, and cells of bytes are emptied.
- An item of a structured report that refers to another by its position
  (Referenced Content Item Identifier (0040,DB73)) named the wrong item once
  de-identification had removed one before it. The identifier is written again,
  and a content item or table cell whose target is gone, or whose identifier
  names nothing, is removed; from any other item the identifier goes alone. A
  version not built on the basic profile takes out only an identifier whose
  target a rule of its own removed.
- A re-run or a reception of a report with very many items no longer takes time
  by the square of their number.
- A rule by VR or value pattern that matched a report's Text Value only because
  the file wrote it in another VR (LT for UT) kept text PS3.15 Table E.3.4-1
  takes out, in a file that still recorded the codes 113100 and 113104. The
  table now stands there. A profile version whose own rule keeps the text, the
  UID or the bytes of a table's cell, or by its path a Text Value in no content
  item, says so (`keeps_base_change`) and its files record no code. Run the
  profile version again over reports already archived (`deid rerun`): what it
  removes or empties goes. Four things a re-run cannot mend: a text it only
  cleans may hold the patient's name, which the archived file no longer knows, so
  a version that removes Text Value and Selector UC Value is the way to take it
  out; a UID left in a cell holds the file (`rerun_needs_original`); a reference
  that already names another item cannot be told from a true one; and a file whose
  version now records no code keeps the codes it has.
- An instance transferred into a tenant, purged there and transferred again
  from another tenant names the tenant it came from last. Its provenance goes
  when its delete's purge ends, or when a rebuilt catalog that did not find
  its file is put in use; it stays while the delete can be undone. A row an
  earlier version left behind is no longer answered, and the next transfer of
  the instance writes over it.
- A move between tenants no longer holds an entry in memory for each instance
  of its source while it checks, before the delete, that the source is what
  was copied: it holds a page at a time. A source that changes during that
  check is checked again before anything is deleted.
- A received file that could not be checked yet, because the database did not
  answer, no longer keeps every study of its receiver open for up to ten
  minutes: once its header was read, only its own study waits for it. At a
  receiver that de-identifies, a study sent by STOW-RS no longer closes
  without such a file, and a file whose quarantine record cannot be written no
  longer holds receptions open without end.
- A study prepared without a Study Instance UID is not given another one while
  a file that arrived for it waits to be checked or recorded. The file was
  archived under the naming rule's labels instead of the prepared ones, and
  nothing said so. The upload or the pull is refused and can be tried again
  shortly.
- A file waiting to be checked when its receiver is removed is held in
  quarantine (`unrouted`, cause `receiver_removed`) instead of being tried
  again without end. A study past its max open time no longer closes just
  before the row of a file it waited for is written, which split the study in
  two receptions.
- A rejection note (IHE IOCM) that cannot be read, or that names more than
  100,000 instances, was archived as an ordinary document and nothing said that
  the images it names stay shown. It is now recorded as an ignored rejection
  with the reason, its event and its audit entry. A Key Object Selection whose
  title cannot be read leaves an audit entry that names its reception, and a
  warning in the server's log. A discard rule no longer drops such a note from a
  caller the receiver's rejection policy lists.
- A scanner that asks its worklist, or a viewer its study list, again and
  again and finds nothing no longer fills the audit log with the same entry:
  a C-FIND that ends normally with no match and is the same as the one before
  (the same receiver, caller, address and whole identifier) is counted in
  `repeated_reads`, as a screen's repeated reads are. Asked every 30 seconds,
  it writes 25 entries a day instead of 2,880. A query that matched, was
  refused, failed or was canceled is always written.
- The audit entry of a worklist query says how many steps the server could not
  open and so left out (`steps_unread`), and says `station_refused` also when
  the query lists several stations, none of which its caller may see.
- The counts of repeated reads (`repeated_reads`) are in the log a tenant's
  export hands over, are not carried over to a tenant made again under the
  same name, and are in the messages of `nopacs audit export --format dicom`.
- A new rejection note waited behind older ones whose images had not arrived:
  with 100 of those it was not applied until they expired, an hour by default
  and up to 24. New notes are now worked first, and the waiting ones in turn. A
  rejection whose job was running could also be held up by an older note that
  arrived after it.
- A profile re-run takes out what an earlier version of nopacs left in an
  archived file and this one removes under the same rules: a text `clean` or
  `redact` cuts, a date `generalize` makes coarse, a structured report's item,
  a value under a constant, an overlay embedded in the pixels. It does so for
  the profile version that archived the file too, which was answered
  "unchanged" without a look: after this upgrade, run that version again over
  reports already archived, and before a newer version that dropped a rule. A
  newer version that would leave such a value is refused for the file
  (`rerun_run_own_version_first`). A re-run changes every file in its scope,
  those other versions archived too: name the patient, study or series, and use
  `--preview` first. A hash, a remapped UID or a shifted date is never made
  again, and a second run changes nothing.
- A re-run holds a file (`rerun_needs_original`) where a value received still
  stands under a hash, a UID remapping or a shift, or where a condition the
  archive can no longer answer decided what it holds. A value that cannot be
  told from one received is left and its file counted under
  `rerun|undecidable|` and its kind (shift, lookup, hash, replace, label,
  clean); `job show` and the job's screen say what each means and what to do.
- A re-run to the version that archived a file answers `profile_unusable` when
  the tenant's base profile, added or changed since, conflicts with that
  version; it answered "unchanged".
- A profile version whose text list gained terms, or whose `clean` or `redact`
  names more lists, can be run over the archive; every file was refused. A list
  that lost a term, or is gone with no other list holding its terms, is refused.
- A `redact` whose pattern is bound to an end of the value (`[A-Z]+$`) cuts at
  reception all that a later run would, the space a cut leaves being padding.
  Files archived before may be cut once more by a re-run. A new profile version
  whose replacement ends in a space the pattern reaches (`"REMOVED "` with
  `[A-Z]+$`) is refused. A stored one still runs, but cannot be carried into a
  new version as it is, nor with only the space dropped: its archive can move
  only to a stricter action there. Under such a version with a replacement of
  two words, a file cut at the end of a value is now held at reception
  (`too_large`) instead of archived.
- A structured report is no longer held for a device or an organization its
  profile keeps. Under Retain Device Identity, PS3.15 Table E.3.4-1 keeps the
  Device Observer UID (121012) of a dose report, while the same UID goes with
  another item (under Device Role in Procedure, 113876); under Retain
  Institution Identity it keeps an organization's name, while the same name goes
  as a Person ID Issuer (113872) or a Verifying Organization (0040,A027). The
  check after took the kept one for a value left behind. It now passes over
  these three, and only where the value is the whole of an item kept for the
  same identity. The same value left anywhere else or in a longer text, one that
  any other item of the report or any other searched-for element also held, and
  one a rule of your own removes or changes still hold the file. The device's
  UID is passed over in the header too, in the file's Device UID (0018,1002)
  where Retain Device Identity keeps it and no rule of your own names it. A dose
  report under Retain UIDs is still held.
- A C-FIND for patients or studies that asked for a value held by their
  series, such as the patient's name or the study's description, failed with
  A700 ("the archive cannot answer now") when more than 100 matched, in every
  release so far. Every match is now answered.
- A window of the interactive program left open fills neither log. With no key
  for 5 minutes its live screens refresh once a minute (`● live (slow)`) instead
  of every few seconds or at every event; the next key does its work and the
  screen is read at once. The pause after 15 minutes stays, and now covers the
  screen of a storage switch. The first `esc` after that pause goes back,
  instead of stopping the refresh it had begun.
- A read a caller repeats (`Nopacs-Refresh: 1`) is counted for an hour, not a
  minute, before its next audit entry: five reads every five seconds wrote about
  7,200 entries a day and now write 125. When the reads stop for five minutes, or
  the server is stopped in order, the last one is written with the count, which
  was lost before. That entry is written minutes after its own time: a collector
  that asks the audit log by time must overlap by more than five minutes, or
  follow it with `nopacs audit export --from-seq`, from the `seq` after the last
  it has.
- Only reads of the very same request are counted together. Before, searches for
  different patients, different pages of a list and reads of different instances
  within a minute could share one audit entry, as could reads from two network
  addresses, when the caller marked them as repeated. The header is now ignored
  on every method that changes something, hands out data of files, a backup or
  the log, asks another system, or answers a question asked once, and on a
  `GetJob` that answers an import's patient map: each such call is written. Refusals and failures are always written. `WhoAmI` and the lists of
  keys, grants and key requests are counted too, as the contract said.
- The transfers' background loop reads only the transfers still going on. It read
  every transfer a tenant had ever made, ended ones too, every few seconds.
- The status of a tenant asked with a masked key counts the jobs in progress in
  one read. It listed them and read several times for each send job waiting.
- A tenant's audit log takes about a tenth less disk: it kept an index by the
  tenant's name, nearly the same in every entry, that no listing needed. On
  Postgres 18, 100,000 entries take 102 MB instead of 114. The upgrade drops it
  from every tenant database; the installation's log keeps its own.
- The count of repeated reads is not lost when the audit log is slow: an entry
  that finds no room is carried by the next one, and one that is lost counts in
  `nopacs_audit_entries_dropped_*` and `nopacs_audit_entries_failed_total` as all
  the reads it stood for.
- The server's log has the line of a repeated read at `info` when the audit log
  writes it and at `debug` when it only counts it. One that is refused or fails,
  or takes a second or more, is never lowered to `debug`.
- `receiver: started` is logged once for a STOW receiver, not twice.
- Merging two patients no longer ends a prepared study without saying so. When
  a study still waiting under the merged patient has a label the other patient
  already has, the preview lists it and the merge is refused until the prepared
  study gets another label or is removed. Until the merge is purged, files
  of another study that the naming rule gives the label of such a prepared
  study, under the other patient, are held instead of archived in its place.
- The record of a prepared patient whose data was purged while files were
  arriving for it no longer stays for good when those files are not archived.
  The server removes it, with an audit entry of the cause `data_purged`.
- A prepared study is no longer given another Study Instance UID while a file
  sent with the one the server made has just been released from quarantine and
  is being checked again. Its files keep the labels they were sent for.

## [1.2.0] - 2026-12-31

### Added

- Scheduled backups: the server makes a backup of the installation into
  `backup.directory` every `backup.interval`, at `backup.time` in
  `backup.zone`, reads it back to prove it whole, and keeps the newest
  `backup.keep`, those made by hand counted apart. One that fails is tried
  again up to three times, an hour apart. A restore, and a reconcile, turn the
  schedule off, remove the directory or bucket from the configuration, and
  print the commands that set them again.
- `nopacs backup runs` lists those backups and `nopacs backup run [--wait]`
  makes one at once; the terminal program has both, and the API
  `BackupService.ListBackupRuns` and `RunBackup`. The installation's feed and
  webhooks tell each one's end (`backup-ended`), and
  `nopacs_backup_failures_total` counts those not made.
- The server's own backups can go to a bucket of an S3 object store in place
  of a directory: `nopacs backup bucket set`, `show`, `test` and `delete`, the
  same in the program, and `GetBackupBucket`, `SetBackupBucket` and
  `DeleteBackupBucket` in the API. Each backup is proven on the server's disk,
  uploaded, and read back whole from the bucket before it is recorded whole.
  The bucket's secret is sealed and never shown, and the bucket must lie apart
  from every tenant's storages.
- A de-identification profile that takes the Clean Structured Content option
  without the basic profile says, when it is checked, stored or described,
  that text typed into a structured report stays (warning
  `keeps_report_text`). Nothing is refused.
- The report of a restore, and of a reconcile, lists for each tenant the
  receivers whose naming rule puts identifying values into labels, with the
  commands that show and change it. Nothing is changed.
- Patients and studies can be prepared through the API before their files
  arrive (`PreparedService`): create, get, list, change and remove, with a
  writer's or reader's key of the one tenant, at most 1000 studies waiting
  under one patient. Files that arrive are archived
  under the prepared labels and ids. A Study Instance UID given with a study is
  never stored in clear, answered or logged.
- A receiver takes prepared labels only when its `accept_given_labels` is on.
  At a receiver that de-identifies, files are compared with the prepared
  patient by identity, and the labels are searched for the patient's names,
  identifiers and dates in the ways people write them; a file whose label holds
  one is held. Files archived as received are not put under a prepared patient
  whose files were de-identified. Files are held, with their bytes, while a
  merge or a delete of the study's patient can still be undone.
- The events `study_prepared`, `prepared_changed`, `study_filled`,
  `prepared_expired` and `prepared_removed`, in the feed and webhooks. A
  catalog lookup by the id of a prepared study still waiting answers not found
  with the reason `PREPARED`.
- `nopacs prepared patient` and `nopacs prepared study` (`create`, `show`,
  `list`, `update`, `remove`), screens of the same in the terminal program, and
  the assistant tool `manage_prepared`. The Study Instance UID the server makes
  is shown once. `receiver add` and `receiver update` take
  `--accept-given-labels`, the program's receiver forms have the same switch,
  and `receiver show` says which it is. A prepared study is not in DICOMweb or
  C-FIND before its first file, and an empty series cannot be prepared.
- An upload can give the labels itself. A STOW-RS request into one study takes
  the headers `Nopacs-Patient-Label` and `Nopacs-Study-Label`, each
  percent-encoded UTF-8; `nopacs upload` takes `--patient-label` and
  `--study-label`; and `store` in the Python and the TypeScript client takes
  both with the study's UID. The labels are kept as a prepared study before the
  first file is, so they are searched and compared as prepared ones are and
  outlive a restart. The receiver's `accept_given_labels` must be on. Labels the
  study does not have are refused with 409 and no file is kept: an upload
  relabels nothing. The answer's header `Nopacs-Labels: accepted` says they were
  taken; `nopacs upload` and both clients stop with an error when it is missing.
  At most 1000 studies wait that a key which can only upload has made.
- A key that can only upload is told whether its receiver accepts given labels.
- A pull from a node can say which patient and study label each study gets.
  `nopacs node retrieve` takes `--labels` with a CSV file
  (`study_instance_uid,patient_label,study_label`), `--patient-label` and
  `--study-label` for one study, and `--dry-run`, which shows the labels by line;
  the program's form takes one study's; the API takes `labels` in
  `RetrieveRequest` and answers how many studies are `labeled`. The labels are
  kept as prepared studies in the step that makes the job, or none is and there
  is no job; a refusal names the line, never its values. One pull gives labels to
  at most 200 studies, and they last as long as it waits. No list of the node's
  Study Instance UIDs beside labels is kept. The node's receiver must accept
  given labels.
- A node can have pull windows, the days and hours studies may be pulled from
  it, in a time zone of its own (`nopacs node create` and `node update`:
  `--pull-window`, `--pull-time-zone`, `--no-pull-windows`). Outside them a
  study not yet begun waits, its job saying "waiting for its window" and until
  when; that is no failure and uses up no try, and a study in progress is
  finished.
- A node can have a rate over all its retrieves: `--max-bytes-per-second` for a
  DICOMweb node, `--max-studies-per-hour` for one pulled by C-MOVE or C-GET. A
  rate that does not fit the node is refused. Queries and echoes are never held.
- `nopacs_jobs_in_progress` counts retrieves with no study begun yet, held by
  their node's windows or rate, under the state `waiting`, not `queued`.
- Several DICOM receivers of one tenant can listen on one port, told apart by
  the AE title a sender calls, so a site opens one port in its firewall. Each
  keeps its own callers, SOP classes, limits, profile, naming, storage and
  services, and changing one leaves the associations of the others alone.
  Those enabled on a port must have the same bind address and TLS files; one
  that differs, or has another's AE title, is refused with the setting and the
  other receiver named. `receiver show` and the program name who shares the
  port. A caller refused for a title no receiver of the port has is told as an
  `association_failed` event with the new field `port` and no receiver. A
  caller of a receiver of the port that starts again, or cannot start, is told
  to try again (the new failure `receiver_unavailable`).
- A change of `receiver.bind-addresses` takes effect within half a minute:
  every receiver that names no address of its own is started again on the
  first address, after the stores in flight end. Before, one that was running
  kept the old address until it was next started.
- A receiver's rules can drop files as they arrive: `discard_rules` of a rule
  set, each with a name, a condition and a reason, judge every file by its
  header, such as `ImageType[2] == "LOCALIZER"`. A dropped file is never
  archived; it is counted by rule and study, audited, and told by the event
  `files_dropped` and the metric `nopacs_receive_files_dropped_total`. A file
  over which a rule cannot be evaluated is kept, one with a value that is there
  and cannot be read among them. A file released from quarantine, a copy from
  another tenant and a rejection note the receiver applies are not judged.
- What the sender of a dropped file is told: C-STORE success, storage commitment
  failed (0112H), and STOW-RS a Failure Reason of its own (D001H), which
  `nopacs upload` and the `store` of both clients list as `dropped`, apart from
  refused files. Pulls, imports and the completeness of an MPPS count dropped files
  apart from missing ones.
- `nopacs route activate`, `route create --activate` and the terminal program show
  what discard rules would have dropped of the receiver's latest studies and ask
  for its name first (`--yes` skips both). `route dry-run`, `route explain` and
  `route hits` cover discard rules, and `route hits --study` counts one study.

### Fixed

- A profile trial names the fault as the cause of a file held for a UID or a
  label, as its contract says, instead of `rule`.
- A routing rule that compares a number of a file in Explicit VR Big Endian reads
  it as the file means it. `Rows = 512` was compared with 2, so the rule did not
  hold for such a file, or held for a wrong one.
- A routing rule can read a file's `TransferSyntaxUID`, which was always absent,
  and its `SpecificCharacterSet` as the file declared it, which was always
  `ISO_IR 192`. `present` holds for a binary attribute, such as a maker's private
  header, and for one longer than 1024 bytes: it was false, or held the study.
  Check the archive and forward rules that use one of these before you upgrade.
- A DICOMweb node that stops in the middle of an answer is cut after its response
  timeout, and the study is asked for again. The study stayed `retrieving`, and its
  job never ended, until the job was cancelled or the server restarted.

## [1.1.1] - 2026-12-30

### Added

- On the screens (`nopacs` typed alone), a key is extended until a date;
  revoking a key can also revoke the keys renewed from it; a receiver's quiet
  period, longest open time and largest file are changed on its form; and an
  administrator of the installation releases a file held because its face could
  not be removed, keeping the face, with a reason. Each was possible on the
  command line only.
- The `/` bar on the screens finds the actions of the thing shown, such as
  extend on a key's screen, and places by other words for them, such as
  `create tenant` or `new key`.

### Fixed

- On the screens, a choice shows every option while it is selected. On a
  narrow terminal the last ones, such as "never" for a new key's expiry, were
  cut off with nothing to say they were there.
- On the screens, enter on an action past the edge of a short terminal first
  brings it into view. It did an action that could not be seen.
- The commands the screens and their help show are commands `nopacs` takes.
  Some named a flag or a command that does not exist.
- The server's log names the caller of a request it refused, as it does for one
  it served: `caller` is on the `request` line of a key without the grant, of a
  key blocked for its refused calls, of a method nothing serves and of a call
  whose form is refused. Only the audit log named it before. A key the server
  did not accept (unknown, a wrong secret, revoked, expired) is still named in
  the audit log alone.

### Changed

- The container image's base images are pinned by digest, so one version's
  image is always built from the same ones, and by the Go version the
  programs are built with.

## [1.1.0] - 2026-12-29

### Added

- A security patch of an older stable line (1.0.3 once 1.1.0 is out) is
  published under that line's own names: image tags `1.0.3` and `1.0`, npm tag
  `release-1.0`, a GitHub release not marked the latest. It never moves
  `latest`, `1` or npm's `latest` back; the
  [support policy](https://nopacs.shadid.dev/docs/reference/support-policy#what-gets-fixes)
  shows how to follow an older line.
- JPEG XL Lossless is checked end to end against libjxl and pydicom, every
  sample equal: DICOMweb instances and frames of signed and unsigned 16-bit,
  12-bit, 8-bit and RGB images, a STOW send to a peer that takes only it, and
  a C-GET. A C-MOVE converts only into the uncompressed syntaxes, as the
  documentation now says.
- Both clients fetch a study's or a series' DICOMweb thumbnail by its stable
  id, with the client's key and TLS options, as JPEG or PNG fitted into a
  viewport: `thumbnail` in the TypeScript package (`nopacs/node`) and
  `Client.thumbnail` in the Python one.
- `nopacs upload` takes `.zip`, `.tar`, `.tar.gz` and `.tgz` files: their
  entries are uploaded as the files of a folder are, without unpacking the
  archive to disk, and shown as `archive.zip!path/inside`. Links, devices,
  folder entries and archives inside the archive are left out with their
  reason. An archive with an encrypted entry, an entry longer or shorter than
  it states, zip entries that share data, more than 100,000 entries, more than
  16 MiB of entry names, a zip central directory over 64 MiB, an entry over
  16 GiB or more than 100 GiB in all is refused before anything is sent. A
  file whose bytes changed since the plan is not sent. A tar is read twice,
  once to plan and once to send, and again for a request sent again.
- Each series of a `study_settled` event, and of `GetStudyIngest`, carries its
  stable id (`summary.series[].id`, `ser_...`) beside its label, so a platform
  follows a new series by the id it keeps for the patient and the study.
- `nopacs profile try --local --out DIR` de-identifies on your own machine,
  before anything is sent: each file that passes the check after is written
  as study/series/instance.dcm named by its new UIDs, owner only and never
  over an existing file; a file that would be held, lacks a lookup code or
  cannot be read is not written, is listed with its reason, and the command
  exits 5. DIR is kept apart from what is read. `--lookup TABLE=FILE` gives a
  lookup table's codes, and `--local` now applies `--template-file`. The run
  uses keys of its own, so its UIDs, hashes and shifted dates are not the
  server's.
- WADO-URI (PS3.18 9) at `/tenants/<tenant>/wado` and under a study link's
  root: one instance as `application/dicom` (with `transferSyntax`, converted
  without loss as WADO-RS converts) or as an `image/jpeg` or `image/png`
  picture (`frameNumber`, `rows` and `columns`, `region`, `windowCenter` and
  `windowWidth`, `imageQuality`), answered by the WADO-RS code with its keys,
  masked-key rules, bounds and audit. `anonymize=yes` and presentation states
  are refused with `400`; every other media type with `406`.
- The catalog answers a study's description and a series' protocol name,
  body part examined, manufacturer, image type, magnetic field strength, slice
  thickness, repetition time and echo time. A masked key is refused them as it
  is the other values read from the files.
- `CatalogService.BatchGetPatients` and `BatchGetStudies` read up to 100
  patients or studies by stable id in one call, and the audit entry names
  each id read; `nopacs patient show` and `study show` take `--ids`.
- Both clients follow what became of a store: `client.follow_store(result)`
  in Python and `followStore(result, { client })` in `nopacs/node` report
  each reception its files made until it is archived, quarantined or failed,
  with its step, its counts of received, archived, duplicate and quarantined
  files and why a failed one failed, within a time limit (and an
  `AbortSignal` in TypeScript). They read only the receptions of the key
  that stored, so they work for a key that may do no more.
  A store result can be saved as JSON and followed later, from another
  process or after a restart: `StoreResult.to_dict()` and `from_dict()` in
  Python, `JSON.stringify` and `JSON.parse` in TypeScript, with the same
  field names, so either client follows what the other saved.
  For files held in quarantine they give each reason with its count of
  files (`quarantineReasons` / `quarantine_reasons`) and a one-line
  `reason`, also to a key with the uploader role.
- An uploader role on a tenant: a key that can only upload. It stores over
  STOW-RS through the receivers that list it, reads only those receivers
  (with their health) and the receptions its own requests made (also those
  of the keys it was rotated from), and is refused everything else; its
  store answer carries no Retrieve URL. A system that only sends files in no
  longer needs a key that can read the archive. A 1.0 command line shows an
  uploader key the screens of an admin (the server still refuses every
  call): use the 1.1 one with such a key.
- `GetReception` answers `quarantine_reasons`: how many of the reception's
  files are held, by reason, with no identifier or value from a file.
  `nopacs upload` uses it for a key that may not read the quarantine.

### Fixed

- A folded search on Cherokee text (case and accents ignored) matched by
  the small or the capital letter, not both: the case folder folded a
  small letter to its capital and a capital to its small letter. Both fold
  to the capital, as Unicode's case folding says. A series written before
  keeps the folded text it was written with until it is written again.
- A read that names a study or series by its stable id (`GetStudy`,
  `GetSeries`, `GetSeriesMetadata`, `GetInstanceMetadata`, `ReadFiles`) now
  has its message in the DICOM audit export: its audit entry records the
  patient and study labels beside the id. Entries written before the
  upgrade still have none; the archive's own audit log always held them.
- `nopacs profile try --template-file` now sends each template's station, so
  a station's template is no longer tried on every station of the device.
- DICOMweb frames of an instance stored uncompressed, asked for in a
  compressed type (`image/jls`, `image/jp2`, `image/jxl`, ...), are encoded
  and answered as the documentation said, instead of refused with `406`.
- A DICOMweb request whose Accept leaves the quotes out of a multipart type
  (`multipart/related; type=application/dicom`) is read as the quoted form it
  means instead of being answered `406` with no word of why.
- The selected action in the interactive program is marked with `>`, as the
  selected row of a list already was, instead of `›`, which a terminal whose
  font lacks it drew as `�`.
- A screen of the interactive program left open no longer reads the server every
  few seconds for ever: with no key for 15 minutes the program pauses its live
  screens (`○ paused (idle)`), and the next key resumes them with a fresh read. A
  window forgotten overnight had made tens of thousands of calls, each a line of
  the server's log.
- An answer cut because its client went away (a viewer cancels reads when its
  user moves on) is logged as the normal end it is, at INFO, not as an ERROR of
  the server; a read of a storage that fails, and a client that stopped reading,
  stay an ERROR.
- A DICOMweb read past the open-read bounds (`read.per-caller`, `read.per-server`)
  waits up to 10 seconds for one to end instead of being refused at once, so a
  viewer that asks for a series' frames all at once gets each of them; one still
  refused is answered `429` with `Retry-After: 1`, which the DICOMweb answer did
  not carry before, as the documentation said it did.
- A storage switch (`replica switch`, `SwitchStorage`) whose client sends
  no deadline is no longer answered with a deadline after 30 seconds while
  its drain runs on, as its contract says: the call waits for the switch,
  bounded by the drain's own timeout (10 minutes unless the request names
  one, an hour at most).
- A rendered picture or thumbnail of a grayscale image of one frame with no
  window and no VOI LUT, asked for with no window, is drawn from its lowest
  value to its highest, as dcmtk's `--min-max-window` and most viewers show
  it. It was drawn over the whole range its stored bits can hold, so a CT
  stored in 16 bits came out a flat gray square (9 gray levels of 256) in a
  viewer, a thumbnail or an assistant. An image of several frames keeps one
  scale for every frame, as before.
- After an upgrade from a version that kept no search row for each
  instance, a search of instances is no longer refused until someone runs a
  backfill. The server now queues the backfill of the instance rows by
  itself when it starts the tenant's work, at most once a run, and records
  it in the tenant's audit as its own step. Until it ends a search of
  instances is refused, as before, and says why. `tenant status` gains a
  Search line saying what a search still waits for, and the upgrade guide
  says what to look at.
- A watch of the event feed whose client sends no deadline is no longer
  ended at the 30-second default of other calls, as the contract of Watch
  says. Every follower (`tenant watch`, a platform's event reader) was cut
  twice a minute, and each cut was logged as an error and recorded as a
  failed stream. A stream ended by the client's own deadline is now
  recorded as a normal end. The streams stay bounded by the number one
  key may hold and the number held in all, and the stream's key is checked
  again every 15 seconds.
- The progress of a search backfill (`job show`, `job watch`, the
  interactive program) names what it counts, series: "73 of 73 series
  answered: 72 filled, 1 unreadable", with no size. It said "instances
  answered" and "sent" for series it read and sent nowhere, with "0 B"
  beside each count. The de-identification coverage and retrieve jobs'
  progress text now uses their own words too, as their details did.

## [1.0.0] - 2026-12-24

The first stable release. nopacs is the imaging core of research and clinical
platforms; it is not a cleared medical device. From this version on, the API
(`nopacs.v1`), the HTTP routes, webhooks, events, `--json` output, commands,
settings and both clients keep what they are for every 1.x release
([what a version promises](https://nopacs.shadid.dev/docs/reference/support-policy)).
An installation made by v0.1.0-rc.1 or v0.1.0-rc.2 is upgraded in place when
this version's server starts on it; take a backup first
([Upgrading](https://nopacs.shadid.dev/docs/operate/upgrading)). The limits to
know before choosing nopacs are listed in the
[support policy](https://nopacs.shadid.dev/docs/reference/support-policy#known-limits).

### Added

- ListPatients, ListStudies and ListSeries carry each row's topics (none for a
  row a masked key may not read), and the program's catalog panes show a
  Topics line.
- QIDO-RS series and study searches take SOPInstanceUID, and study searches
  take series attributes such as ImageType.
- A naming rule that puts a value identifying a person (`{PatientID}`, an
  attribute PS3.15 Table E.1-1 removes, a private attribute) into the labels
  of a receiver that archives as received, its own or an archive rule's of a
  rule set, is refused unless `allow_identifying_labels`
  (`--allow-identifying-labels`, or the program's Save anyway) says it is
  meant; the assistant must name it in its call, so the person sees it in the
  preview. `TestNaming` takes `allow_identifying_labels`, and `nopacs receiver
  naming test` has `--allow-identifying-labels`, so a rule meant to be saved
  with the allowance can be previewed; a test refuses a rule that saving would
  refuse, with the same reason, so a preview never passes it. `nopacs receiver
  update` with only naming flags at an import receiver names the placeholders
  that identify a person, read with the receiver's stored import layout, and
  names a part the layout does not give. The audit entry names the
  placeholders; `receiver show`, `nopacs receiver list`, `nopacs tenant
  status` and the program's receivers screens warn of a stored rule whose
  labels hold such a value (such a rule is not refused, so reception goes on);
  and a masked key is refused such a rule set at a receiver that archives as
  received. The command line and the program read a naming rule through one
  implementation.
- A de-identifying receiver can file a result in the study it was derived from
  (`join_archived`, `--join-archived`, off by default; set by an admin, never
  a masked key). An application that read a study and sends back a
  segmentation, an SR or a secondary capture keeps that study's UIDs, patient
  and General Study values and Frame of Reference, so its Source Image and
  Referenced Series references resolve. Those values are taken only from a
  series metadata file the archive vouches for (its catalog digest, or the
  series' own sealed manifest as the catalog records it) and that names the
  joined study and series; one changed, swapped or replayed on the storage
  holds the result as `join_refused`, `no_identity`. Everything else goes
  through the profile and the check after. Only UIDs the tenant archived
  de-identified in the joined study are kept; the result is always a new
  series, and a rejection note is never joined, whichever element holds its
  title's code (one placed in the study all the same is held, `join_refused`,
  `rejection_note`). A study that is unknown, held as received or past its
  bounds is refused (`join_refused` with its cause; A900 or the STOW-RS
  refusal when decided while the sender waits), or, with `join_unknown` set to
  `new_study` (`--join-unknown new-study`; the default is `refuse`), an
  unknown study is filed as a new one. A lookup that fails on the database is
  a temporary failure (A700; STOW-RS `503` with `Retry-After`). The join
  cannot be set with a profile that retains UIDs. A reception counts
  `files_joined` and `uids_kept`, never their values. A masked key reads
  `study_as_received` as `study_unknown`, by record and by filter.
- `follow_events` / `followEvents` in the Python and TypeScript clients follow
  the tenant's events from a cursor, raising `EventsLostError` when the cursor
  is older than the events kept.
- An opt-in `Retry` in both clients (`Retry(attempts=3, max_wait=30)`, `retry:
  {attempts, maxWait}`), used only for calls the contract marks idempotent or
  that carry an idempotency key.
- `fetch_package` / `fetchPackage` download a package through its link with
  resume, check every member against its manifest, follow no redirect and
  refuse a package over `max_bytes` / `maxBytes` (64 GiB by default) before
  fetching a byte; a resume is tied to its link. A fetch that fails its check
  deletes its archive, so the next fetch starts again. Python's raises
  `nopacs.Error` with the same codes as TypeScript's (`DATA_LOSS`,
  `UNAVAILABLE`, `UNIMPLEMENTED`, `RESOURCE_EXHAUSTED`, `UNKNOWN`) and checks
  every member before writing any.
- `Client.from_env` (Python) and `clientFromEnv` (TypeScript) read
  `NOPACS_SERVER` (an `http` or `https` URL), `NOPACS_KEY` and
  `NOPACS_CA_FILE`, as the command line does; the Python client takes URL
  addresses.
- The TypeScript `store` and `exportRows` take the client.
- The Python client's examples gain `follow_studies` and `label_new_studies`,
  and the TypeScript client's gain `download-package`, `follow-studies` and
  `label-new-studies`, so both carry the same five (`health`, `follow_job`,
  `follow_studies`, `download_package` and `label_new_studies`;
  `label-new-studies` in TypeScript). The Python `follow_studies` counts a
  study from the catalog and not on top of it, drops a study deleted or
  rejected before it was read, and resumes from the event before a study whose
  read failed.
- Guides for both clients (`docs/api/python.md`, `docs/api/typescript.md`),
  and a "From Python and TypeScript" section on the feature pages.
- `docs/api/events.md`, a guide to the events, with the generated events page
  listing each payload's fields.
- Each row of a webhook's delivery log names the `webhook-id` the endpoint
  received (`webhook_id`), shown by `nopacs webhook deliveries` and its
  screen.
- The integration docs gain a fourth model (MCP), the control plane's SetGrant
  step, how to tell an application's own results apart, a service key's
  lifecycle, DICOMweb sign-in examples, viewer and AI-pipeline compatibility
  rows, and the stability promise with a deprecation period.
- `make check-renamed-frozen` fails when `api/renamed.txt` or
  `api/renamed-methods.txt` gains a line after a stable release, so no name of
  the contract is renamed again after the first stable release; `make
  check-doc-snippets` checks that the guides' code samples use names the
  clients have. Both run in the checks workflow.
- The SPDX check covers `.ts`, `.tsx` and `.mjs` files.
- An admin of the installation can release one file held as `deface_failed` to
  be archived with its face (`nopacs quarantine release --undefaced --reason
  TEXT`, `release_undefaced` in the API). The file is named by its SOP
  Instance UID and checksum and joins its own reception, the release is
  audited with `undefaced=true`, a refusal is written in the installation's
  audit log, and the same release asked again is answered as it stands.
- Under `required`, an RT Structure Set received before the series it is drawn
  on is held as `awaiting_referenced_series`, and the reception that brings
  the series decides it after the series. One whose references cannot be
  checked is held as `contours_unreadable`.
- Defacing refuses a series whose slices at both ends look alike while a block
  between them moved, and the face-removal check renders each head from both
  sides as well as from the front.
- `nopacs mcp rotate-key` adds a new version to the HTTPS gateway's key file
  and seals its table of approvals again; assistants stay signed in, a stopped
  rotation is finished by the next run (exit 11 when that is all it did), and
  a gateway started during a rotation is refused.
- `nopacs-server key rotate --json` prints what the rotation did
  (`addedVersion`, `finishedEarlier`, `version`, `resealed`, `keyFile`,
  `valuesOlder`, `tenantsLeft`); a failure is one JSON error line on standard
  error.
- A caller can name the run its requests belong to with the header
  `Nopacs-Client-Run` (1 to 128 bytes of printable ASCII, allowed by the API's
  CORS rules), or `nopacs mcp --client-run`; each audit entry carries it as
  `client_run`, shown in `nopacs audit list`. It is the caller's own claim and
  is never used for access.
- The audit in DICOM's format gives a batch send a message, names each study a
  DIMSE retrieve planned, gives a STOW-RS request a DICOM Instances
  Transferred message with the key's network address, and gives a defacing
  gathering a DICOM Instances Accessed message.
- A threat model of the whole product (`docs/concepts/threat-model.md`).
- Operations metrics: files landed, held and refused on reception and the
  failed steps, by tenant; receptions and jobs in progress; receptions failed
  and not yet answered (`nopacs_receptions_failed`); send failures by code;
  storage errors by driver and class; the oldest event a webhook has not
  delivered; the Postgres pools' connections and waits, by kind (master or
  tenant) and database; the incoming area's free and total bytes; and the
  start of the last backup made through the API
  (`nopacs_last_backup_timestamp_seconds`: the time the backup started, as the
  audit log stamps an entry when its request began; the watch reads back up to
  `backup.max-duration` before its last look, so a backup that streams for
  hours is found, and an installation that makes no backup through the API
  does not read the audit log far back every five minutes).
  `docs/operate/prometheus-alerts.yml` holds alert rules over them.
- A large tenant's database migration no longer holds up the server's start:
  the server serves, the tenant shows `upgrading`, and the migration runs on
  until `--migrate-timeout` (30 minutes by default). One that fails or passes
  its bound fails the tenant once, with its reason, and is not tried again at
  every check; one ended by a shutdown is rolled back, not failed. An export,
  a hand-off or a fence check on a tenant that is still migrating is refused
  at once as upgrading, and removing such a tenant closes its database before
  the removal returns. A failed migration's reason never quotes a row's value:
  Postgres gives its message only when it names objects the migration file
  wrote (a "does not exist" message only in its one plain form), otherwise the
  SQLSTATE and the table, column or constraint; SQLite gives its result code
  when the message holds quoted text.
- `make check-upgrade` upgrades an installation with a second tenant holding a
  storage and its replica, on SQLite and Postgres, and with `UPGRADE_S3` an S3
  storage.
- A transfer carries the topics of the patient, its studies and its series: as
  each instance is confirmed, the rows it lands in in the target get the names
  of the rows it came from, added by the key that made the transfer, each with
  a `topics_changed` event in the target. An instance whose row in the target
  a correction moved before its topics were carried is not confirmed.
- A download sends `Nopacs-Download` with one id kept in its selection file
  across resumes; the audit entries of its reads record it as detail
  `download`.
- A resumed download moves the files of a relabeled series on disk instead of
  fetching them again.
- `--media-syntax explicit` converts a few instances at a time, and a rerun
  keeps the copies already made and asks only for the rest.
- The DICOMDIR of a package indexes an instance whose header is past its
  series' metadata line.
- A snapshot made with `CreateDataset` takes an `idempotency_key`, as every
  other create does (`dataset snapshot create --idempotency-key`; the
  program's snapshot form sends one per request): sent again with the key,
  even while the first is still being made, it answers the first snapshot and
  makes none; another request under the key is refused as
  `IDEMPOTENCY_KEY_REUSED`.
- The program's export form offers the fields the server sorts the level by,
  beside the search's own order and the order of archiving.
- A DIMSE receiver's rejection policy can name a caller by the SHA-256 of the
  client certificate it proves itself with over mutual TLS
  (`TITLE+sha256:DIGEST` or `+sha256:DIGEST`); the receiver needs a TLS client
  CA file, the certificate is recorded with the note, kept through quarantine
  and release, named in its audit entry and in the Rejection answer
  (`caller_certificate_sha256`, which `rejection show` and the program print),
  and a note sent with any other certificate, or none, is stored as an
  ordinary instance.
- A trial's pixel answer lists each overlay group whose embedded overlay was
  cleared, with its bit (`overlays_cleared`).
- A re-run holds a file whose newer version would change its Pixel Data
  (deid_failed, cause `rerun_pixel_changed`), and removes the content items
  the newer version removes.
- Receivers take two new negotiation choices, off by default:
  `accept_unknown_classes` and `accept_unknown_syntaxes`
  (`--accept-unknown-classes`, `--accept-unknown-syntaxes`, and the receiver's
  form). They take a vendor's private storage class or transfer syntax and
  keep the file as sent; a file in an unknown syntax is never de-identified,
  and a masked key cannot turn them on at a receiver that archives as
  received.
- The program's rules editor writes private-element, content-item and
  value-pattern selectors and several or negated conditions; a rule whose
  values a form field would not keep exactly (surrounding spaces, control
  characters, more than a field holds) opens as its document, so opening and
  saving a rule unchanged never changes it.
- The AE title fields of nodes and senders in the program offer the titles the
  tenant already knows.
- Exporting a sorted search in the program can keep its order or use the order
  of archiving.
- `store` in the Python and TypeScript clients takes `on_wait` / `onWait`,
  called with the reason and the seconds of each wait; with none, one warning
  per call names the reason.
- The quarantine reason `landing_unfinished`
  (`QUARANTINE_REASON_LANDING_UNFINISHED` in the API) holds a file a power
  loss left under the name it had while being written, which its sender may
  have been told was kept. At start such a file is not removed and not
  archived: it is held in quarantine with its bytes, its record protected at a
  receiver that de-identifies (and at a receiver since removed), for a person
  to look at. Only at a receiver of type job is such a file let go, as the job
  hands it in again, and one the database already names is recorded as usual.
  A file the database names whose size is not the one recorded for it (a write
  a power loss cut short) is not given its recorded name and archived: its
  bytes are moved to a path of their own and held in quarantine, at a receiver
  of type job too, and the row is not counted as lost; a quarantine record's
  file stays as found. A release checks the file as a file just received and
  holds it again if its pixel data never arrived (`no_pixel_data`); a file
  that is not an image, or one cut after its pixels, passes that check, so a
  release is the person's judgment that the file is whole
  ([Receiving](https://nopacs.shadid.dev/docs/use/receiving#when-a-sender-may-delete-its-copy)).

- A FHIR webhook's ImagingStudy names the tenant's DICOMweb service as its
  endpoint, a contained Endpoint of type dicom-wado-rs, when
  `server.public-url` is set.

- `nopacs key blocks` lists the addresses and keys blocked for failed calls,
  and `nopacs key unblock` lifts one before `access.block-time` ends, audited
  first (AccessService ListBlocks and LiftBlock, a screen of the program); a
  masked key may list them but not lift one.

- A transfer's provenance can be read: `GetTransferProvenance`, `nopacs
  transfer provenance` and the assistant's `read_endpoints` answer, for up
  to 1000 UIDs of the target, where each instance came from; a masked key
  is answered only instances the source archived de-identified.

### Fixed

- Closing a SQLite database now waits for the write it is finishing. A
  stop answers the writes it cancels at once, while the transaction they
  were grouped in could still be open; the close returned with the file
  still open, which on Windows kept it from being moved, replaced or
  removed right after.
- An instance that arrives after a rejection note naming it, within the
  note's before-storage window, is now hidden as its reception ends, as is
  an instance a note names that was archived before the note. Both used to
  stay shown, to DICOMweb search among others, for one more pass of the
  rejection runner (about five seconds): the pass the archive woke ran
  before the reception had ended, and a delete waits for every reception of
  its study to end.
- A server's stop no longer closes the master database under a read of the
  access check's upkeep: the rounds that read the keys about to expire,
  sweep key requests past their expiry and read audit.reads are now canceled
  as the stop begins, not at its deadline, and one still running at the
  deadline is reported instead of passed over.
- A batch delete records a target deleted only by a published delete. Two
  runners of one job whose previews fell on the same clock tick held one
  confirm token, and the second was answered the first's delete while it
  was still prepared: it recorded the target deleted and ended the job, and
  when that delete was then abandoned the job read done with the study still
  held. The runner now leaves such a target waiting, and the database
  refuses to record it deleted, so a later pass deletes it from a new
  preview.
- The check of a de-identification profile stops compiling its regular
  expressions once their budget is passed: a document of many distinct
  patterns still compiled every one of them after its budget's problem was
  recorded, which cost five to eight times a document of small patterns, where
  it now costs about one.
- A masked key is no longer given the pixels of an instance not known free of
  burned-in text, or of a head MR or CT not defaced, through a route other
  than a rendered picture: a DICOMweb retrieve, frames or bulk data, an
  instance download or a link to it, a ReadFiles stream and a package now
  apply the same judgment the rendered and thumbnail resources apply
  (deface.masked-pictures still allows heads). A retrieve of a series or study
  leaves such instances out and answers 206 with a Warning, a package lists
  them as left out, and the other routes refuse with the reason; an instance
  whose header cannot be read to judge it is refused. The routes that hand out
  stored pixels also refuse an instance whose archived header keeps an overlay
  (Overlay Data (60xx,3000), or an overlay embedded in the samples' unused
  bits) or an Icon Image Sequence (0088,0200), with Pixel Data of its own or
  without (a presentation state, a standalone overlay), which a picture leaves
  out; a masked key's metadata leaves out Overlay Data and the Icon Image
  Sequence, nested ones included. A masked key's packages are judged at fetch:
  a part holding an instance refused since it was planned (deface.masked-
  pictures turned off, say) is refused with the reason, and a new package
  leaves it out. A retrieve answers only the instances it judged before its
  first byte, and judges them within the key's place among the reads. Each of
  those judgments is made within the key's place among the server's reads, so
  with the reads all taken it answers 429 before any header is read; a
  download link that redirects to the storage takes that place too.
- A withdrawal note (CID 7010 131360) that names some instances of a series a
  rejection note hid whole, but not its last instance, now shows those
  instances again and keeps the rest hidden, its targets applied: the series'
  delete is narrowed to its own instance in the same transaction that undoes
  the others' deletes, recorded under the audit method
  `correction.rejection_narrowed`. It used to leave every instance hidden and
  end its targets not_found.
- Storage Commitment and the FHIR webhook now read the SOP class of an
  instance whose metadata line omitted its data set from the instance's search
  row: a commitment request naming another class for such an instance is
  failed with 0119H instead of committed unchecked, and the webhook's
  ImagingStudy lists its instances instead of leaving the series out.
- A receiver that archives as received can no longer be set with a masked key
  among its STOW-RS keys, and a masked key's STOW-RS upload to such a receiver
  is refused by the server at each upload, so a receiver stored before the
  first rule, or whose key was made masked after it was listed, never archives
  what a masked key sends with every original value.
- A TypeScript `DownloadLink` no longer prints its URL when logged.
- The TypeScript `follow-job` example never ran; `follow_job` resumes on
  `DEADLINE_EXCEEDED`; the examples read the command line's variables
  (`NOPACS_INSECURE=0` had turned TLS off); wrong deadline comments are
  corrected.
- An installation-role key refused on tenant data is told why and what to do,
  and a bad event cursor gets its own message.
- `docs/api/errors.md` lists `TENANT_DATA_LEFT`; the MCP page states what
  `send_data` may send and where.
- A rebuild of the catalog lost each series' defacing record; it now keeps
  them, and a catalog rebuilt by an earlier release gets them back once.
- A defaced series received in a lossless compressed syntax was archived in
  Explicit VR Little Endian; it now keeps its syntax (checked against
  pydicom).
- A defaced head sent again was archived as a second copy; it is now a
  duplicate of the copy already held.
- An RT Structure Set drawn on a head defaced only in part is held, as one
  drawn on a defaced head is.
- Slices thicker than 2.5 mm (by spacing or by the median Slice Thickness) get
  the fill around the ears 10 mm further, and a CT a clearance from the brain
  of 12 mm plus 0.85 mm for each mm beyond 3 mm (13.7 mm at 5 mm); an MR keeps
  its clearance whatever its header says.
- A FHIR server webhook whose credential an import left out could be resumed
  and then call its server with no credential; it is now held, and the resume
  is refused until the credential is given again or removed.
- `nopacs-server key rotate` exited 0 when it only finished an earlier
  rotation and added no version; it now exits 11.
- An import over a storage this installation's own stopped import had taken
  said another installation took it; it now names the stopped import and what
  to move aside.
- A masked key is no longer answered, while the tenant's mask is off, a total
  of what the tenant holds, since one counts what was archived as received:
  the counts and size of a series or study archived as received and of a
  patient holding such a study (as the catalog's reads answer them), the
  status's counts, storages, replicas, quota and retention, a storage's use, a
  replica's series, a sample's population, a retention rule's studies due, a
  search attribute's series skipped, the coverage report's series and
  instances, the route hits of a receiver that does not de-identify, the
  counts of every job but a change of topics by search it made, and, for an
  admin's masked key, the counts of a change of retention rules' preview, of a
  hold of the whole tenant or of a withheld row, of a delete of a patient or a
  study holding a withheld row, and the series a storage switch finds not in
  step, and to any masked key the counts of a correction (as answered, and by
  GetCorrection and ListCorrections) and of a batch delete's target
  (ListDeleteBatchTargets) that touched a withheld row or whose places the
  catalog no longer holds, are answered as 0 with `counts_withheld`. A sample
  of a storage is drawn from the objects it may read alone, and the studies
  due and those a rule change moves name only studies the catalog answers it;
  a page of the studies due is read on past the studies left out, so it is not
  answered empty with a token. Its event stream carries a storage's space, the
  quota, a replica behind, a storage switched, a catalog rebuilt, a storage
  commitment, another key's download package and a job's steps and progress
  with those counts cleared and marked; its own packages keep their counts.
  The command line and the program print "withheld".
- A masked key is refused a retention disposal and its preview, as it is a
  batch delete.
- `nopacs mcp` offered `retention dispose`, which the server refuses to a
  masked key as it does a batch delete; it is now listed with the commands
  that act in bulk, and no tool takes it.
- The standby check counts the files that are on the storage but not in the
  catalog, and requires each lost file to be listed in quarantine.
- A SQLite backup restores onto Postgres, and a Postgres backup onto SQLite.
- A transfer's confirmation accepts a copy only when the target archived it
  through the transfer's receiver, de-identified it when it had to, and
  recorded the profile version its routing chose, or the receiver's own when
  the routing chose none. A copy the target already held from another
  receiver, under that one's profile, was confirmed before, and a move then
  deleted the source; now such a copy fails and a move keeps the source.
- A transfer's `transfer.wait` is counted from the first pass that waited even
  across a restart, and each instance copied or confirmed starts the count
  again; it was counted again from zero after a restart, and a long copy
  through refusals now and then could be ended by it.
- A merge of patients and its undo write `topics_changed` for the patient that
  gained names.
- The assistant's `add_topics` and `remove_topics` take up to 32 names a call
  (were 6).
- The program's topic forms offer every name in use, read page after page up
  to 1000 names or 10 pages (only the first 100 were offered).
- Prepared copies of a package count in the tenant quota: a prepared package
  that would take the tenant past `quota.bytes` ends as gone, and a package
  converted to a compressed syntax is refused at the request only when the
  tenant is already at its quota (its copies' size is known only as they are
  made).
- A storage switch while packages are prepared or removed ends them as gone
  with the reason "the storage was switched"; a copy or a removal recorded
  against the storage the package no longer names is refused, and a copy whose
  record is refused is removed from the storage it was written to.
- A changed file of a frozen download set is named and counted once, not at
  each resume; a converted copy only touched since it was made is kept on a
  rerun, and one whose bytes changed is fetched again.
- A saved search's order is checked as a search runs it, so an order the
  database cannot sort is refused when the search is saved (`search.sort-rows`
  still applies only when it runs); the holder shown with a saved search is
  the owner key's holder now.
- A search of the series of one study no longer reads the whole search table
  on SQLite, and a masked key's search on Postgres no longer reads the series
  and study tables whole to find the rows archived as received (new indexes;
  built in 0.04 s at 200,000 series).
- A tenant restored from a backup links each rejection to its deletes again by
  the note id every record carries, instead of ending its targets `not_found`,
  so the instances it hid stay hidden and purge as before.
- A hand purge of an instance delete while its series' delete stands beside it
  starts that series delete's purge first when it is the same note's or its
  grace has ended, and answers with its id; another note's delete still in its
  grace, or waiting for a person's purge, is never purged for you: the purge
  is refused, naming it.
- A person's correction reason may not begin with `rejected: `, which marks
  the deletes a rejection note makes.
- Frame 1 of a video instance (MPEG-2, MPEG-4 AVC/H.264, HEVC/H.265) is its
  whole stream in the media type PS3.18 Table 8.7.3-5 names: `video/mp4` for
  H.264, `video/H265` for H.265, `video/mpeg` for MPEG-2; frames of a video
  were refused 406 before. A stream cut into more than about a million
  fragments is refused 406 as video, saying why.
- An instance whose header is longer than its series' metadata line keeps (1
  MiB) has its SOP Class UID, Instance Number and its other instance values in
  its search row, at archive, rebuild, search backfill and after an edit, a
  revise, a replace or their undo; a DICOMweb search of series or studies by
  SOPClassUID or InstanceNumber finds it.
- An IMAGE C-FIND for such an instance answers its SOP Class UID and Instance
  Number, read from its file within `receiver.header-limit`; a thumbnail or a
  conversion of it is sized from its file.
- Undoing a delete of an instance with a very long header no longer parses the
  header inside the database transaction (100 MiB of JSON: about 1 s of write
  lock before, microseconds now); a correction and a restore read such a
  header within `receiver.header-limit`.
- Under the Clean Structured Content option, the items of a structured
  report's Content Sequence are removed, kept, replaced or cleaned by their
  concept name as PS3.15 Table E.3.4-1 says; an item of a concept the table
  does not list is treated by its value type (a text cleaned, a name a dummy,
  a date by the date option, a UID remapped); a content item named with a
  retired SNOMED-RT style code (designators SRT, SNM3 or 99SDM), or with the
  Long Code Value or URN Code Value, is read as its current SNOMED CT concept
  where the standard gives the equivalence (PS3.16 Annex O), and a retired
  code with no equivalence stays unlisted; the value of a removed item that
  names a person, an organization, a device or a place, or identifies, is
  searched for in what the file keeps (not when the file keeps the same value
  at its top level); and the method code 113104 is recorded beside the basic
  profile's 113100.
- Under the basic profile alone, a structured report's Content Sequence is
  kept as a dummy of itself, item by item; an item the table does not list is
  removed unless it is a container; the meaning of a kept container's concept
  is a dummy, under the option too.
- A re-run also takes out what an earlier build of the older version let
  through and the older version now removes, empties or replaces by a dummy.
- A C-GET or C-MOVE whose identifier carries Accession Number, as Orthanc
  sends it with a C-GET, is answered: an empty one is ignored, and one with
  another study's number is refused A900. Orthanc's C-GET now retrieves every
  file.
- An IMAGE C-FIND key on an attribute with several values, such as Image Type,
  matches an image when one of its values does, and is answered with all of
  them instead of FF01.
- A retrieve whose UID key lists more than 10,000 UIDs is refused C000 before
  anything is read.
- A peer that answers a send with 0111 (Duplicate SOP Instance, over DIMSE or
  as a STOW Failure Reason) is counted as holding the instance when no
  correction ever changed it, or when the job's own record, or that of a job
  it retries, shows this revision already went to that sender: it is listed as
  a warning, and the job does not end partial for it. An instance a correction
  changed (a replace or an edit, undone or not) keeps its UID with other
  bytes, so the peer's copy may be another revision; unless the record shows
  this revision went to that sender, it stays refused, with a phrase that says
  so, and when whether it was corrected cannot be read it is refused too. The
  archive records each corrected instance for the tenant's life, through an
  undo, a purge, a delete and a restore from backup, and a database made
  before that record has it filled in at its upgrade from the corrections and
  their records it still holds; a send job's record of revisions sent holds
  the first revision of a corrected instance too, while the job's report still
  lists only revisions 2 and later.
- A transfer item is listed with the revision of the file the source's catalog
  holds, so the provenance the target records names the right revision for an
  instance whose edit was undone, or that was received again after a purged
  delete; it counted the superseded revisions before.
- A file of a directory import whose record a database restore lost is no
  longer held for a person at start while its import job is still running: the
  job hands it in again with its path and it is archived once, and the
  leftover copy is removed once the archive holds its bytes.
- A path template keeps the letters of every script in package paths (Тело,
  頭部, ärztlich) instead of writing `_` for each; packages made before keep
  their paths.
- A profile re-run applies a newer version's pixel rules, stacked over the
  tenant's base profile, to images archived as received (no pixel rule filled
  them, never defaced or rewritten), as a reception would; any other image
  stays held, with a cause that says why, also when the rules would change
  nothing in it.
- A profile re-run that changes only an image's header keeps what its record
  says of the pixels: the defacing code and method of a defaced image, and the
  Clean Pixel Data code and Burned In Annotation NO of an image filled at
  reception; a defaced image whose series names no defacing method is held
  (`rerun_defacing_record`).
- An import reads a directory wider than `import.max-dir-entries` in pages
  of that many names, so a flat folder of a million files is imported whole,
  in order and resumable, rather than skipped as `directory_too_wide`; a
  dicomdir layout still reads a medium's directories whole.
- On Linux, a DIMSE or DICOMweb sender's connection keeps about 64 KiB unsent
  in the kernel, so a large instance on a slow, steady link is not ended by
  the response timeout.
- A start no longer judges whether a quarantine record or a received file came
  after a release by the times the rows carry, which a wall clock set back or
  ahead dated on the wrong side, holding a file for a person or letting one go
  wrongly: each record, decision and file a release put back now carries the
  order the database gave its write, kept through a backup and a restore, and
  rows written before the upgrade are judged by their times as before. On
  Postgres the orders of the files a release put back are given in one
  statement per batch, not one per file.
- A tenant creation whose database open outlived its deadline no longer leaves
  a database that refuses every retry of the name: what it made is removed
  once the open ends, recorded in the audit, and a retry until then is
  answered unavailable with a retry delay, to try again shortly, instead of
  TENANT_DATA_LEFT. A server stopped before that open ended still leaves it,
  with the instructions TENANT_DATA_LEFT gives.
- A masked key's search now says when the rows archived as received may have
  been left out of its answer: `originals_may_be_omitted` in `SearchResponse`
  (`originalsMayBeOmitted` in `nopacs search --json`), a line beside `nopacs
  search`'s table, and a `note` in the assistant's `search` tool. Before, the
  answer was only shorter, and an empty one read as "nothing found". The flag
  says "may": it is set for every search of a masked key while the tenant's
  mask is off, and never says how many rows or which.
- A masked key's event stream no longer carries the running totals of the pass
  that adds frame tables (`series_done` and `instances_done` are 0 in
  `FRAMES_ADDED`): they counted series archived as received too.
- A search's series rows now carry `defacing`, as `ListSeries` and `GetSeries`
  do.
- On Windows a received file is flushed again under its new name before the
  sender is answered, and its directory is flushed through a handle opened for
  writing, where the account and file system allow it (a refusal is logged
  once).
- A file of a transfer that did not require de-identification, whose row a
  database put back to an earlier time lost, is archived as received again at
  start, by a mark written beside it before its row; without the mark, whole
  and readable, it is archived only de-identified or held.
- A retry of a reception that had let a duplicate's copy go before it failed,
  directly or through earlier retries, ends done with that file counted a
  duplicate, no longer quarantined with the file held as lost.
- The start reads the files the database does not name a few at a time.
- `backup restore` and `--reconcile-only` no longer take a storage that a
  running server of the same installation still writes. Each server renews a
  signed liveness record on every storage once a minute, on its own timer, and
  marks it stopped when it stops cleanly. A restore takes a storage whose last
  server stopped cleanly at once; otherwise it watches the record for three
  minutes, whatever time it carries, and refuses with nothing written if it is
  renewed, unless `--take-over` is given.
- When a storage's owner record write is tried twice and the first try lands
  late, the tenant is no longer fenced.
- `backup restore --reconcile-only` takes `--s3-endpoint` and `--s3-bucket`,
  and replicas and primaries with replicas can be pointed at copies. A set of
  moves is judged on where it ends, so two storages can swap buckets, and the
  records are read at the copies before anything is written.
- The dry run of `nopacs study link create` says it would be refused when
  `study-link.enabled` is off, and names the setting that allows it.
- A refusal of a create or an update of a storage, retention rule, tenant,
  transfer, key, study link or webhook names the command's flag (`--root`),
  not the field's path in the request.
- The program's line after an export or a references file keeps "readable by
  you only" before a long path.
- The program's grants list says "more keys than shown" in its HOLDER column
  when it read only part of the keys.
- Every screen of the program has a line saying what it is for, and the
  screens page lists the actions each screen offers.
- The program's search order form and pane say what each sort field holds.

## [0.1.0-rc.2] - 2026-12-20

The second pre-release, for trying nopacs with synthetic or public test data.
It is not a cleared medical device. An installation made by v0.1.0-rc.1 is
upgraded in place when this version's server starts on it; take a backup
first ([Upgrading](https://nopacs.shadid.dev/docs/operate/upgrading)). The
limits to know before choosing nopacs are listed in the
[support policy](https://nopacs.shadid.dev/docs/reference/support-policy#known-limits).

### Known issues

- A restore that can reach the live storages takes their owner records over,
  and the live tenant is then fenced until it is taken back. Rehearse a
  restore only on copies, named at the restore or on a machine with no route
  to the originals, and read `nopacs-server backup restore --dry-run` first
  ([Restore](https://nopacs.shadid.dev/docs/operate/backup#restore)).
- A masked key is refused the rendered pictures of an image whose type says
  it is a screen capture, a dose or a report page, but its frames and
  retrieve routes still return pixels as stored: text burned into pixels
  reaches it there.
- A masked key finds nothing a tenant archived as received, and a search
  says so only by returning fewer rows: an assistant that searches such a
  tenant reads an empty answer, not a refusal
  ([Searching](https://nopacs.shadid.dev/docs/use/searching#masked-keys)).
- An assistant run on the same computer as `nopacs mcp` can read the files
  that computer holds; masking binds the key, not the computer
  ([MCP](https://nopacs.shadid.dev/docs/use/mcp)).
- After a C-STORE or STOW-RS success, a file lives on the server's incoming
  disk alone until it is archived; on Windows a power loss right after the
  answer can lose it ([Receiving](https://nopacs.shadid.dev/docs/use/receiving#when-a-sender-may-delete-its-copy)).

### Added

- The name is written nopacs, in lowercase, everywhere a person reads it: the
  programs, the documentation and the site. The values the archive writes into
  audit messages and into De-identification Method (0012,0063) keep the
  spelling NoPACs, so what is stored already and what is stored next are found
  by one search.
- A new logo, README and documentation site, designed by soumen02, in green,
  light and dark; the programs draw their name in the logo's green.
- `nopacs-server init --json` prints what it made (data directory, key file
  path, master database) as one JSON document with no secret in it; `init`
  never asks a question.
- The release workflow makes an SPDX software bill of materials for each
  program file and attests it to the file, scans the image for known
  vulnerabilities before pushing it (a critical one with a fix fails the
  release), and the release notes say how to verify both.
- Dependency updates are proposed weekly, grouped, for the Go modules, the
  workflows' actions, the container image's base and both clients' packages.
- A security policy with response targets and the releases that get fixes.
- The Python and TypeScript clients are ready to be published as `nopacs` on
  PyPI and npm: they carry the release's version, and a workflow started by
  hand on a release's tag builds them, installs and uses them against a real
  server, and publishes them after an approval, with no stored token.
- Two checks, `make check-install-container` and `make
  check-install-systemd`, run the container and systemd install pages from a
  clean machine to a study sent and read back.
- An installation made by v0.1.0-rc.1 is upgraded in place when this version's
  server starts, on SQLite and on Postgres. `make check-upgrade` proves it
  from the old version's tag: every row and file compared before and after, a
  server killed while it migrates, a migration that fails, and the way back
  to the old version ([upgrading](docs/operate/upgrading.md)).
- Ten runbooks for a site, from the installation to a name found after
  archiving: each has its steps, the check that it worked, what to do if it
  fails and how to undo it. `make check-runbooks` runs the commands from the
  pages themselves.
- New pages: [each claim and what proves it](docs/reference/evidence.md), what
  de-identification checks for each kind of image, where original data is
  kept, what to watch and when to act, a map of technical requirements to
  features and their proof, what was measured and what was not, what is
  supported, and a viewer behind a login.
- A page says what happened when the same public files were moved in and out of
  nopacs with dcmtk, pynetdicom, dicomweb-client, Orthanc and dcm4chee-arc,
  with the cause of each difference ([with other
  products](docs/reference/compatibility.md)); `make check-compatibility` runs
  it.
- A workflow runs every proof of the archive on one commit, on the pull
  request of a release, and writes one report.
- `nopacs-server key rotate` gives the installation key file a new version and
  seals every secret again under it, in the master database and each tenant's,
  with the server stopped. It changes nothing if a value does not open, and
  then prints its tenant and place and what to do, a line each, beginning with
  a tenant that is read only. Run again after being stopped, it seals what is
  left; it names and leaves a tenant whose database does not answer. When it
  finds values left under an older version, as after the restore of an older
  backup, it seals those, adds no version and says so: run it again to replace
  a key file someone may have seen. `nopacs-server key status` shows how many
  values each version seals, per tenant. Earlier versions stay in the file, so
  audit checkpoints, storage records and backups still verify. Download links,
  codes of undecided key requests, page tokens of ordered searches and the
  confirmations of previews made before a rotation are refused after it. What
  a rotation does not protect is in `docs/operate/key-rotation.md`.
- `nopacs-server tenant import --drop-unopened-values` imports an export of an
  earlier version without the sealed values its transfer key does not open,
  for when the exporting installation cannot export again. What held each is
  turned off or ended, and the output names it with the command that gives it
  again. The tenant's own secrets and its storages' credentials are never left
  out.
- A page on keeping a second host ready for an installation on Postgres and
  starting it by hand when the first is lost: what to copy, what is lost with
  synchronous and asynchronous replication, and how to keep the old server
  from writing ([a standby server](docs/operate/standby.md)). `make
  check-standby` does it, with the first host killed in the middle of a send.
- A DICOM receiver takes the retired storage classes by default.
- C-FIND answers relational queries, a date and time matched as one period,
  and fuzzy person names to a caller that negotiates them (PS3.4 C.5.1.1);
  a caller that negotiates nothing gets the answers it got before.
- A receiver's caller lists are checked a second time on every association
  and request. A caller that proposes only SOP classes it may not use is
  now refused at association, and the log and the event name the classes.
- Study links: a platform makes, with its own key, a link that lets an
  outside person's DICOMweb viewer (OHIF) read one study of a tenant,
  read-only, until it expires or is revoked. One token works two ways: a
  DICOMweb root of its own that needs no header, or a bearer token on the
  tenant's root. It opens the searches, metadata, instances, frames,
  rendered pictures and bulk data of that study and nothing else; another
  study is answered as one that does not exist. It reads as the key that
  made it, ends with it, and every read is audited with the link's id.
  `StudyLinkService`, `nopacs study link create|show|list|revoke`, the
  program's Study links screen, the assistant's `manage_study_links`, both
  clients, the settings
  `study-link.enabled`, `study-link.lifetime` and `study-link.per-key`, and
  three events (made, revoked, expired). Links are off until an admin of the
  tenant sets `study-link.enabled` to true; turning it off stops every open
  link. A link's open reads are counted apart from its key's, under smaller
  bounds. A restore, a reconcile and a tenant import revoke every open link.
- The assistant (`nopacs mcp`) can copy data to the computer:
  `download_data` downloads chosen patients, studies, series or a search's
  rows into a new subfolder of the folder named with `--folder`, previewed
  (counts, size, the subfolder's name) and confirmed with a single-use
  token; the confirmed call downloads only the files the preview listed
  (each file's place and announced SHA-256) and refuses a set that changed.
  A call is bounded to 2,000 files and 1 GiB and runs for up to 10 minutes
  whatever `--timeout` says (as does `upload_selection`), sending MCP
  progress notifications when the host asks for them. The files are
  fetched into a hidden folder inside the folder, opened at start so a link
  cannot lead out of it, and appear under the subfolder's name only when
  every file is whole: on any failure nothing is kept. Its files are the
  ones `nopacs dataset download` writes. Every tool's description says
  when to use it, which tool comes before and after, and the command it
  matches; four task flows (find data, take data to this computer, bring a
  disc in, see what happened) are in the server's instructions, the agent
  guide and as prompts; tools whose answer is JSON declare an
  `outputSchema` and answer `structuredContent` beside the text.
- A tenant's mask for masked keys (`mask`, `mask.keep`,
  `mask.exact-lookup`, `mask.searches-per-hour`): with it on, a masked
  key's catalog, search and export answer the series archived as received
  with what PS3.15 Table E.1-1 keeps (the Basic Profile's kept values that
  are codes or numbers, and the options ticked: full or modified dates,
  patient characteristics, device identity), every other value, every UID
  and free text withheld; dates, archive times and a study's visit place
  are shown only with a date option, moved by a shift of the key's own
  with modified dates; a search may name only a field the mask shows, a
  catalog list sorts or filters by a withheld value only after the other
  rows, a count or facet value under 5 patients is answered as fewer than
  5, searches with a condition are bounded per key per hour, an exact
  lookup by a patient's whole identifier may be allowed, and every masked
  answer carries a notice (`maskNotice`, the `Nopacs-Mask-Notice` header,
  a DICOMweb `Warning`).
- The assistant's server (`nopacs mcp`) reaches every command of the
  command line: eleven read tools, one per kind of thing with a view,
  answer what the read commands answer with `--json`; `view_images`
  replaces the four picture tools, `read_topics` the two topic reads, and
  `read_held` holds the rejection reads; `contexts` and
  `key_request_status` work on this computer without ever answering a key
  or a path; `upload_files` uploads the DICOM files of a plain folder
  inside the folder named with `--folder`, read only through that folder
  and previewed with counts only; a command no tool runs is answered with
  its exact command line and the reason; and the instructions ask the
  assistant to pass on the mask's notice an answer carries.
- A tenant's setting `mask.send-to` lists the senders its masked keys may
  make send jobs to (none by default); a listed sender marked
  allow-identified stays refused, a batch from a search runs under the
  mask, and only a person changes the list. The rule holds for as long as
  a job sends: a sender taken off the list or marked afterwards stops the
  job within about a second (canceled, "its sender is no longer one a
  masked key may send to", audited as `send.masked_stopped`), and a retry
  is held to it whoever asks. A masked key may resume a paused send job to a
  sender listed there, and the job is held to the list from then on;
  resuming a batch delete stays refused to it. The assistant's tool `send_data` makes those
  sends, previewed and confirmed.
- Where the assistant's client supports MCP elicitation, every tool that
  writes a file, sends data or changes the archive also asks the person in
  the client's own window before it acts, with a yes or no; a decline or a
  cancel changes nothing and spends the confirm token. The question holds
  counts, sizes and the names of tenants, receivers and senders, never a
  path, label or value the mask withholds.
- `nopacs upload` reads a disc's DICOMDIR (PS3.10 8, PS3.3 Annex F):
  `--tree` shows its patients, studies and series by ordinal, UID, date,
  modality (a defined term of PS3.3 C.7.3.1.1.1, else "other"), counts and
  sizes, without a server and never with a name, ID or description;
  `--select` uploads the chosen records of that one disc by ordinal, UID or
  `@file`; the disc `--dicomdir` names is uploaded with any other paths; the
  rest of the folder is still found by the `DICM` prefix at any depth; a
  File ID the disc lacks or that is not allowed, a link and a DICOM file the
  index does not name are reported, and a folder whose DICOMDIR cannot be
  read is uploaded as a plain folder unless a disc flag asked for it.
  `nopacs mcp --folder DIR` gives an assistant `dicomdir_tree` and
  `upload_selection` (previewed, then confirmed; the token bound to each
  file's path, size and time of change), reached only through that folder
  opened once at start; their answers name records by ordinal with defined
  modalities, counts and sizes, never a name, ID, UID, date or path of the
  disc, and the confirmed upload answers the receptions it opened.
- Download packages: a set of instances (a patient, a study, a series, an
  instance or a search's result), frozen when it is made and served as one
  tar or ZIP archive, laid out plain (with a `manifest-sha256.txt` that
  `sha256sum -c` reads) or as a BagIt bag, by a link that needs no key. The
  link's token is kept only as its SHA-256 and is looked up on every request
  and range, so revoking a package, its end, or a change to a member
  (deleted, replaced or edited: 410 Gone) refuses the link at the next
  request. The archive's length is exact before the first byte and its
  bytes are the same each time, so a download resumes by range (strong
  ETag, If-Range, HEAD). A fetch is audited as a read of the key that made
  the package, whose state and grant are read again each time; a masked
  key's package leaves out instances archived as received. A tenant bounds
  packages with `download.package-lifetime`, `download.package-bytes` and
  `download.packages-per-key`, and ended packages are swept after a day.
  `DownloadService` (CreatePackage, PlanPackage, GetPackage, ListPackages,
  RevokePackage) is in the API and the Python and TypeScript clients. Each
  instance's CRC-32 is now recorded at reception beside its SHA-256 (read
  once from storage for older instances).
  A package of several parts, or one with `part_bytes`, has a folder
  `<package id>-part-<n>` in each part, whole on its own (its manifest, its
  bag with `Bag-Group-Identifier` and `Bag-Count`, or its file-set with its
  `DICOMDIR`); the part bound counts the whole archive, the files the
  archive adds included. A series relabeled or moved while a package is
  planned makes the request fail (aborted; ask again), and a key plans or
  makes at most two packages at once (eight on the server). A masked key's
  package withholds from its paths and table the series values the catalog
  withholds from it, and a masked `MEDIA` package leaves such a series out
  whole, with the reason. A transfer cut because its package was revoked,
  expired or ended is recorded with that reason, and a passing database
  fault never cuts one. A file whose folder takes the collision suffix
  stays within the path bound (path rules version 3).
  A package's token starts with `nopacspkg_`, so a secret scanner knows it. A
  restore, a reconcile and a tenant import revoke every open package.
  `download.packages-per-key` holds for requests made at the same time.
- Download packages in another transfer syntax: a package asked in a
  lossless transfer syntax is prepared by the server (each instance
  converted once and written to the package's own place on the tenant's
  storage), answers 503 with Retry-After until it is ready, names the
  instances that cannot be converted without loss as left out, and has its
  converted bytes purged when it ends. The converted copies of a tenant's
  packages are bounded by `download.prepared-bytes` (100 GiB by default; 0
  allows none): a package that would pass it ends gone and its bytes are
  purged, and a conversion waits while its storage is below
  `storage.reserve`. The events `download_ready`, `download_expired`,
  `download_revoked` and `download_gone` tell a platform when a package is
  ready or has ended.
- Download packages from the command line (`nopacs dataset package
  create`, `show`, `list`, `revoke`; create shows the plan and asks before
  it makes the link), from an assistant (the `manage_packages` tool) and
  from the interactive program (a packages screen), a runnable
  platform-flow example for the Python client, and `make prove-downloads`,
  which holds packages to curl, tar, unzip, Python, 7-Zip and bagit.py. A
  file whose path is another member's folder is given a fixed suffix, so
  the same set always makes the same paths.
  The `manage_packages` tool never answers a package's link into the
  conversation: it writes the link to a new private file in the folder
  `nopacs mcp --links-dir` names (by default beside the contexts file) and
  answers the file's path; it refuses a links folder that the group or
  others can read or write (`chmod 700`).
- Download packages as a DICOM file-set and with a table beside the files:
  the layout `MEDIA` makes the package a DICOM file-set (PS3.10), with File
  IDs and a `DICOMDIR` built from the series' metadata files and fixed with
  the package's bytes (a set whose records cannot be built is refused when
  it is made, with the reason); `metadata` `CSV` or `JSONL` adds
  `metadata.csv` or `metadata.jsonl`, the rows of a search export of
  archived values that name no person. A package that left references out
  says so in the archive (`left-out.txt`; a tag file in a bag). Each is in
  the manifest and fixed with the package's bytes. `nopacs dataset package
  create` takes `--layout media`, `--metadata` and `--link-file`, and the
  interactive program offers both choices.
- `nopacs mcp config --format servers-json|entry-json|toml|command
  --context NAME` prints the entry that starts `nopacs mcp` in the shape an
  assistant's host takes (the `mcpServers` JSON object, one named JSON
  entry, a TOML table, or a shell-quoted command line), with this program's
  absolute path. It checks that the context holds a masked key and writes
  no file.
- `nopacs mcp` and its HTTPS gateway serve two prompts: `tour`, a guided
  first look at the archive, and `explain_masking`, what a masked key is
  never answered, what it is refused, what the audit records and what
  masking does not protect. They take no argument and hold no value of the
  archive.
- Text an MCP tool answers from the archive (descriptions, comments, names,
  report text) is cleaned and bounded before it reaches the assistant:
  bidirectional, zero-width, tag and control characters are removed (line
  breaks and tabs kept), each value is cut at 1,024 characters with a mark
  saying how much was cut, and each text part is labeled as data read from
  the archive; the server's instructions say such text is never an
  instruction. A change's preview keeps the program's own words (the command
  line, the token, what to do next) whole, so a person approves all of it.
- Log destinations: `nopacs-server serve --log-output` takes a comma list
  of `stderr` (the default), `file` and `syslog`. The file
  (`--log-file`, by default `<data-dir>/logs/nopacs-server.log`) is
  rotated by the server (`--log-file-max-size`, `--log-file-keep`), its
  folder 0700 and its files 0600, and a log file others can read is
  refused at the start, as are a folder others can write or another user
  owns and a link in place of the file; the file is checked again at every
  rotation. Syslog sends RFC 5424 messages over TLS (the default, port
  6514), TCP or UDP (`--log-syslog-address`, `--log-syslog-transport`,
  `--log-syslog-ca`, `--log-syslog-facility`); over UDP a message is cut to
  8192 octets, and over TCP and TLS a collector that closed the connection
  is reconnected before the next line. The lines net/http writes about
  connections are logged as `server: http error`, the text in a field.
  Every `--log-*` flag has a `NOPACS_LOG_*` variable of the same name. The
  file and syslog take lines through a bounded queue and never slow the
  server; lost lines are counted in
  `nopacs_log_lines_dropped_total{destination}` and announced by one line,
  `log: lines were dropped`. See "Where the server's log goes".
- The log has a published schema: `docs/reference/log.md`, generated from
  the code, lists every field (key, kind, meaning) and every event
  (message, level, package) and maps a line onto the OpenTelemetry Logs
  Data Model; a test refuses a log call whose message is not a constant or
  whose key is not registered. Messages that were built at run time are
  constant now, and some keys changed: `key` to `key_id`, `why` to
  `reason`, `entry_id` to `audit_id`, the TLS files' `key` and `cert` to
  `key_file` and `cert_file`, and a few that meant two things were split
  (`series_done`, `series_filled`, `clock_step`, `retry_at`,
  `waiting_for_frame_tables`). A rule or a search that reads those keys
  needs the new names.
- The documentation shows what an AI assistant sees: a page, "Ask your
  archive", with a plain key and a masked key side by side, the refusals,
  the audit of a masked key, a recorded MCP session, the questions it can
  answer and a dated comparison of other imaging servers with MCP; the MCP
  page says that what the assistant reads goes to its model's vendor and
  what masking does and does not protect. The pictures and the session are
  made again from the program on synthetic data and a public chest CT series
  (LIDC-IDRI, CC BY 3.0) by `make docs-screens`, and `make
  check-docs-showcase` fails when they differ.
- `make check-doc-wording` fails on a phrase in the README, the docs or the
  site that claims more than the program does ("HIPAA-compliant",
  "anonymized", "never leaves your site" and the like).
- `fetch-corpus.py --kind` fetches only the files of one kind.

- Defacing at reception: the tenant setting `deface` (`off`, `on`,
  `required`; set by an admin of the installation), `--deface
  follow|off|on|required` on a receiver and a route's choice fill the face
  and ears of head MR and CT series with the background after
  de-identification and before archiving, record the method in
  De-identification Method (0012,0063) with code 113102 (Clean
  Recognizable Visual Features), and keep a per-series record answered as
  `defacing` on Series (`nopacs series show`, a DEFACED column in `nopacs
  catalog series`, the program's series page, the MCP view summary); the
  archived reception's event counts the series defaced. Under `required` a
  series that cannot be defaced, and an RT Structure Set drawn on a
  defaced series, are held as `deface_failed`; under `on` it is archived
  as it came with the reason. A series is decided as a whole even when it
  arrives in more than one reception: a part too short to be a volume is
  held (`awaiting_series`) and joined to the reception that brings the
  rest; a series some of whose instances keep their face is recorded
  `partly_defaced` (held under `required`). The tenant's `required` is a
  floor: a receiver's or rule's `off` or `on` below it counts only when an
  admin of the installation set it, and setting `required` lists in its
  audit entry the choices that give way; a masked key cannot change it.
  The method and code are written only into instances a profile
  de-identified. The MNI ICBM152 2009c template's notice is printed by `licenses`.
- A masked key is drawn no picture (WADO-RS rendered and thumbnail
  resources, and so the MCP image tools) of an MR or CT image whose Body
  Part Examined names the head or neck, or no part, or of a rendering of
  the head (no Modality, OT or SC), unless its record holds
  code 113102: the refusal is 403 and says why, and the tenant setting
  `deface.masked-pictures` (`false`; set by an admin of the installation,
  never by a masked key) allows such pictures where a person decided they
  may leave the site.
- Rejection notes (IHE IOCM): a DIMSE or STOW-RS receiver with a rejection
  policy (`--rejection-caller TITLE@CIDR|@CIDR|KEY`, `--rejection-title`,
  `--rejection-scope`, `--rejection-before-storage`) applies a Key Object
  Selection document of a CID 7010 title from a listed caller: 113001,
  113037 and 113038 hide the instances it names in its study by delete
  corrections a person purges or undoes; 113039 deletes them, and the note,
  after `delete.grace`. Each instance gets a delete of its own (that of a
  series' last shown instance hides the series), so notes naming parts of
  one series all apply; an instance another correction covers waits within
  the before-storage time, then is recorded `blocked`, naming that
  correction, and a held-up note never keeps the tenant's rejection job
  from the next. 131360 undoes only the deletes of the instances it names,
  of rejections of its own study received through the same receiver (scope
  receiver); a rejection partly withdrawn stays applied. A policy revoked
  after a note was applied stops it. A note from any other caller or of a
  title not enabled is archived as a document and audited refused. A re-sent rejected instance is quarantined
  `was_rejected`. `nopacs rejection list|show|undo`, the RejectionService,
  the program's rejection screens, read-only MCP tools, the setting
  `rejection.max-targets` (10,000) and five event types.
- `nopacs audit export --format dicom` writes the audit entries that have
  a DICOM audit message as Audit Trail Messages (PS3.15 A.5), one XML
  message per line, or a file each with `--split DIR`; entries with no
  message are counted by method in the summary. The default `--format
  jsonl` is unchanged. The interactive program's audit export screen
  offers the format.
- Lossless transcoding: senders (DIMSE and STOW-RS), C-GET and DICOMweb
  reads decode, or re-encode without loss, an instance for a peer that does
  not take its stored transfer syntax; never lossy. `transcode never` opts
  out per sender or Query/Retrieve block, and a STOW-RS sender can list the
  syntaxes its peer takes. `transcode.max-bytes` and
  `transcode.max-concurrent` bound the memory; an instance past the bound
  fails alone as too large to transcode; a C-MOVE takes no place. A
  DICOMweb retrieve leaves out, and answers 206 without, an instance whose
  header alone refuses its conversion (lossy flag, decoded size), 413 or
  406 when every one is left out, and 503 with Retry-After when no place
  frees within 30 seconds. A copy decoded from a lossy syntax carries Lossy
  Image Compression 01 and its method. Rendered and
  thumbnail answers take `quality`, `window` and `viewport`; a WSI
  series' thumbnail comes from its smallest level.
- A download can be a DICOM file-set: `nopacs dataset download --layout
  media` (or `bagit,media`) writes the instances at File IDs under `DICOM/`
  with a `DICOMDIR`, and `--media-syntax explicit` asks the server for
  Explicit VR Little Endian copies, so a set of compressed images meets the
  uncompressed media profile where every image converts without loss. An
  import receiver with `--layout dicomdir` reads such a set (a disc, a USB
  stick or a download) by its index, skipping files the index does not
  list (`not_in_dicomdir`), listed files the disc lacks (`missing_file`) and
  unsafe File IDs (`bad_file_id`); an unreadable `DICOMDIR` fails the job
  before any file is read. The program's sender and Query/Retrieve forms
  set the transcoding mode and a DICOMweb sender's accepted syntaxes.
- The audit log records when a reception ends (receiver, caller AE titles,
  address or key, study labels and the counts of files archived, held and
  duplicate) and when the server starts and stops.
- Ordered search: `nopacs search --order` and `nopacs search export --order`
  (and `order` in `Search`, the export and both clients) sort rows by up to
  three fields, each `asc` or `desc` in any case, a row without a value
  last, ties broken by id, and walk them by pages that never repeat or lose
  a row. `nopacs search attributes` marks the fields that sort (`SORTABLE`,
  `sortable` in `ListSearchAttributes`). An order of one field, with no
  condition or one on that field only, is read from its index; any other is
  sorted by the database and refused when more rows match than the setting
  `search.sort-rows` (default 100,000; a tenant may set its own). An ordered
  page token is sealed, so it shows no value. A search keeps the first 256
  bytes of a single-valued text (cut at the start of a character; a tenant's
  existing rows are cut when it is migrated), so conditions and orders
  compare those bytes, values that differ only after them sort by id, and an
  export writes them; a search's page token is at most 2 KiB, other lists'
  at most 1 KiB.
- Searches and exports sort in every surface: the assistant's `search` and
  `export_search` tools take `order` as `--order` does, and the program's
  search screen picks up to three sort fields from those the server marks
  sortable at the level (`a` adds, `d` removes, left and right choose the
  direction), shows the order in force on the pane, the command and the
  results, and carries it into the typed search form and the export.
- A search and its export may be sorted by the moment each patient, study
  and series was first archived (`patient.created`, `study.created`,
  `series.created`), newest or oldest first, read from the catalog's index
  at any size; the value is shown as RFC 3339 time in UTC, and no condition
  or facet compares it. A field held at more than one level is resolved by
  the level a condition or an order is read at.
- A search can be saved by name in a tenant with its level, condition,
  order and a description (`SaveSearch`, `GetSavedSearch`,
  `ListSavedSearches`, `DeleteSavedSearch`; `nopacs search save`, `saved`
  and `unsave`), and run by name (`SearchRequest.saved_search`, `nopacs
  search <tenant> --saved <name>`), always under the caller's own key and
  mask. A saved search is private to the key that made it and the keys it
  was rotated into, or shared with every key of the tenant (sharing, and
  changing or removing a shared search, needs writer); an admin of the
  tenant sees every search and removes any. A masked key is not shown the
  condition or the description of a saved search no masked key wrote
  (both are free text that may hold a patient's original values); it still
  runs the search under its own mask. A page token of a run no longer opens
  once the search is replaced or removed. The audit records the name,
  level, fields and order, never a value. At most 100 per key, counting the
  keys it was rotated from, and 1,000 per tenant. A saved search lives in
  the tenant's database, moves with a transfer and a backup, and is not
  brought back by a rebuild from storage. The program keeps the search
  being built with `n` and lists, runs and removes saved searches from the
  search screen with `o`; the assistant's `saved_searches` tool keeps,
  lists and removes them, each change previewed and confirmed, and its
  `search` tool runs one with `saved_search`.
- Search lists instances: `Search` at `SEARCH_LEVEL_INSTANCE` answers each
  instance with its patient, study and series (labels and ids), its Series
  and SOP Instance UIDs, SOP Class UID, Instance Number, size and archive
  time, with counts, facets, orders and pages as at the other levels; its
  conditions name an instance's own attributes (SOP Class UID, Instance
  Number, Acquisition Number, Content Date and Time, Image Type and the
  others its row holds) and its SOP Instance UID (`instance.sop_uid`,
  `SOPInstanceUID`). `has instance (...)` and `every instance (...)` reach
  instances from series, studies and patients, and `has series`, `has
  study` and `has patient` reach up from instances. The export writes
  instances in CSV and JSON Lines (`level=instance`). `ListSearchAttributes`
  lists an instance's attributes in `instance_attributes`, ready once the
  instance rows are; until then a search of instances, or one reaching
  them, is refused and says the rows are being built. A masked key finds no
  instance of a series that holds one archived as received, counts none and
  facets none, and a condition on such an instance is never taken as false
  for it, as its DICOMweb search of instances answers.
- Search lists instances on every surface: `nopacs search --level instance`
  and `nopacs search export --level instance` (table, JSON, counts, facets,
  orders, pages, `--refs`), `nopacs search attributes` listing the instance
  attributes with whether the instance rows are built, `nopacs dataset
  download --search ... --level instance` fetching exactly the instances
  found, the `search` and `export_search` assistant tools at the instance
  level, and the program's search screen with an instance level, an
  instance row opening its header, and `A` downloading every row found
  after a plan. A saved search may be kept at the instance level.
- A tenant's admin can add up to 32 DICOM attributes outside the built-in
  list to what its searches can name: a public attribute of the data
  dictionary with a keyword, not a sequence, not binary data and not a tag
  value, its kind (text, code, name, number, date, time, date and time,
  UID) taken from its VR. Its values are read from each series' file with
  the lowest SOP Instance UID, as the built-in ones are (at most 64 values,
  each up to 1 KiB), and every condition but contains, words and a leading
  wildcard is served by an index. Added to a tenant that holds series, the
  attribute is filled by a search backfill job, and a search naming it is
  refused until the job ends; series archived meanwhile get their values
  as they are archived. Removing it takes it out of every search at once,
  and a job deletes its values, after which its place is free for another.
  Its values follow edits, deletes, undos, purges and a rebuild of the
  catalog, and a masked key's search never answers from a series archived
  as received. `SearchService.AddSearchAttribute` and
  `RemoveSearchAttribute` add and remove one by keyword or tag (admin on
  the tenant, never a masked key; each audited with the keyword, tag, kind
  and job, never a value), answering the job that fills or empties it, and
  `ListSearchAttributes` lists each with `extra` set and its state (ready,
  building or removing). `nopacs search attribute add <tenant>
  <keyword-or-tag>` and `remove <tenant> <keyword>` do the same (`--wait`
  follows the job), `nopacs search attributes` marks an added attribute,
  and the program's search attributes screen adds one from a picker over
  the data dictionary (only attributes that can be added, each with the
  kind it is searched as), with the kind and the number of series to fill
  shown before anything is sent, and removes one after its name is typed;
  its condition builder also offers the attributes of an instance's own
  row and the tenant's added ones. The assistant has no tool for them, as
  every masked key is refused.
- Topics: short names (1 to 64 of a-z, 0-9, `.`, `_`, `-`; at most 32 per
  row) attached to a patient, a study or a series with `TopicService`
  (`AddTopics` and `RemoveTopics` as writer; `GetTopics` and
  `ListTopicNames` as reader), `nopacs topic add`, `remove`, `show` and
  `list`, the assistant's `add_topics` and `remove_topics` (each previewed
  and confirmed), `get_topics` and `list_topic_names`, and the interactive
  program (`k` in the catalog opens a row's topics, where a writer adds and
  removes them, names checked before any call). Topics carry no access and
  no behavior. They follow moves, merges (the kept patient holds both
  patients' topics), deletes, undos and purges; a backup, a restore, a
  tenant's export and import and a rebuild of the catalog keep them, and a
  catalog rebuilt from storage without the tenant's database does not. A
  masked key sees only the topics of rows it may see. Each change is
  audited and announced by the `topics_changed` event on the feed and to
  webhooks, which carries archive labels, ids and topic names only.
  A search finds rows by their own topics (`topic == "trial-x"`, `=`
  ignoring case, `in`, `prefix`, `like`, `present`, and `has` across
  levels; a facet counts rows per topic), a search's answer and an export
  carry each row's topics (a `topics` column, backslash-joined in CSV, an
  array in JSON Lines), and a change of topics by search adds or removes
  names on every row a search finds (up to 100,000) as a job that survives
  a restart, previewed first, one at a time per tenant, one
  `topics_changed` event per row changed, under the caller's mask.
  `TopicService.ChangeTopicsBySearch` (writer) answers the preview with
  `validate_only` or makes the job (kind `topics_batch`); `nopacs topic
  change` previews the rows, asks for the tenant's name and makes it, as do
  the assistant's `change_topics_by_search` and the program's `T` on a
  search's results. Search answers, `nopacs search` and the program's
  results list each row's own topics. A masked key reads only the
  `topics_batch` jobs a masked key made, on every job method, in its job
  list's pages, its status's counts and its event stream, and its stream
  carries changes of topics only of rows it may read.
- Each archived instance's own values are recorded for search: SOP Class
  UID, Instance Number, Acquisition Number, Content Date and Time, Number
  of Frames, Echo Numbers, Temporal Position Identifier and every Image
  Type value in its place, read from the instance's line of its series'
  metadata file and written with its catalog row. Edits, replaces, deletes
  and their undo keep them true; an instance whose data set is too large
  for its line has a row with no values. A catalog rebuild or a restore
  gives each instance the row read from its own line of its series'
  metadata file, the row the archive wrote. Instances archived before
  this change have no row until a search backfill reads them: the tenant
  records the instance rows as being filled, a backfill job (`nopacs
  search backfill <tenant> instance`, or any backfill queued while they
  are being filled) reads every line of each series' metadata file, held
  or deleted and not yet purged, and writes each missing row, and the
  rows are ready when it ends.
- On SQLite, a search of series by a condition on their study or patient
  (`has study (...)`, `has patient (...)`) is answered from the catalog's
  indexes instead of reading every series.
- The program's Contexts screen makes the context under the cursor the
  default ("make default"), as `nopacs context use` does, and the line under its table
  says what a STATE of "not checked" means and how to check every server.
- A DICOM header names each element for a person to read: `nopacs series
  show --metadata` has a NAME column ("Patient ID") beside the keyword, and
  the program labels each header line "Patient ID (0010,0020)", in the
  catalog and in quarantine. A private (vendor) element is named from the
  private dictionary under the creator that reserved its block ("CSA Image
  Header Info"), or "private (CREATOR)" when the dictionary does not know
  it, where it showed "-" before.
- The program edits a receiver's rule sets: a new version is made from the
  one under the cursor by adding, changing, moving and removing its archive
  rules (match, storage, profile version, all picked), made not running,
  tried on the latest studies, and run with the receiver's name typed;
  forcing past an untried profile version is its own choice with a reason.
- In the program, attaching a replica offers only storages that hold
  nothing, are no replica and are named by no receiver, says why each of the
  others is left out, and shows a summary of what the copy reads (counted
  from the tenant's status, read again just before) before anything is
  attached; from a storage's screen that storage is preset as the primary.
- Moving a tenant to another storage is a guided flow in the program: a
  storage's screen names the next step (attach an empty storage as a
  replica, copy what it lacks, wait until it is in step, preview the switch,
  confirm it), each worked out from what the server holds so it can be left
  and resumed at any step, and each says what it is for, what the choice
  does and how to undo it.
- The program's scrub, rebuild and repair forms end on the job they
  queued, with its counts and what to do next, instead of a line saying it
  was queued. Sampling a storage opens from the `/` bar with a picker for
  the storage, and the recall, sample, scrub, rebuild and repair forms show
  the command line they equal as the fields change.
- In the program, on a receiver's rule sets `r` runs the dry run and `g`
  activates a version, and on the findings list `w` repairs all, so `a`
  (add) and `d` (remove) mean only that on every screen.
- Every screen of the program says what it is for in a line under its
  title, forms start with it, and a screen that takes text opens its help
  with ctrl+g. The webhook event-type screen explains each preset, group
  and type where it is chosen and the limit of 16; the selection says what
  each action does with it; backfill, disposal, re-run and the
  de-identification checks end on their job; activating a rule set version
  starts with its dry run.
- The interactive program has a panel of pending key requests (Keys, then
  "pending key requests"), shown only to an installation administrator whose
  key is not masked: each request with its tenant, the role asked, masked or
  not, and what the asker wrote marked as their claim. Approve with the code
  the asker read out (role, life and masked flag picked, with the warning
  that an unmasked key sees original patient values), refuse with a reason,
  or refuse every pending request or one tenant's with the count shown
  first; each ends on a summary before anything is sent and on its result.
- The program's home screen always shows its whole menu: on a low terminal
  it gives up the frame around the server card and, if needed, the lines
  about more tenants and held files, never a menu row.
- The program checks typed AE titles, UIDs, retention starts, lengths of
  time, sizes, retention periods and catalog filters in the form, with the
  server's own parsers, before any request, and puts the cursor on the
  field that is wrong; the AE titles of this server on a node and on a new
  sender are picked from the receivers' titles, with a typed one still
  allowed.
- The interactive program's screens have a generated reference page
  (`docs/reference/screens.md`): every screen with its purpose, who may
  open it, its keys, the API methods it calls, the equivalent command and
  what can be undone, kept in step by `make check-docs`.
- The interactive program's Add a receiver form checks the name before any
  call, moves the cursor to the first wrong field, offers the free allotted
  ports as a list, quotes the command it shows, and asks before esc drops
  typed values. The routing screens say how to make a first version and
  show a plain dry run, including a target storage left unchanged; help
  pages list only the keys of the screen they open from.
- The interactive program tells a masked key holder why a series archived
  as received has no instances or download, and a list that fails to load
  gives the server's reason. Times and labels are no longer cut at 80
  columns, the tenant screen fits five receivers at 80x24, search offers
  the archive's own values for a field and shows the real quoted command,
  the selection counts each file once, and `a` makes a tenant.
- Arrows alone move through the program: up and down between rows, left
  and right between choices side by side; a letter no longer moves the
  cursor.
- A person who holds no key can ask for one: `AccessService/RequestKey`
  takes only the SHA-256 of a secret the asker made and answers the
  request's id and an eight-letter code (RFC 8628 6.1's consonants,
  `XXXX-XXXX`) derived from the installation key; `KeyRequestStatus`, called
  with the key the asker built, answers where the request stands (a poll
  faster than every 5 seconds answers `slow_down`, RFC 8628 3.5). An
  installation admin, never a masked key, lists (`ListKeyRequests`, without
  codes or hashes), approves (`ApproveKeyRequest`: the code typed, a role at
  most the one asked, an expiry within `key.max-lifetime`) or refuses
  (`RefuseKeyRequest`, one or every pending one) requests. `slow_down` is
  `RESOURCE_EXHAUSTED` with a `google.rpc.RetryInfo` of 5 seconds, and a
  request's code keeps working after a new installation-key version is
  added. Off unless `key.request.tenants` lists a tenant; bounded by
  `key.request.per-address` (5 an hour, IPv6 by /64),
  `key.request.open-per-tenant` (20), `key.request.open` (100) and
  `key.request.lifetime` (8h). A tenant not listed, unknown, full, or
  refusing the address answers as a call without a key, byte for byte
  the same answer as any other method without a key, and every answer to a
  request naming a tenant (a refusal or a request made) comes no sooner than
  250 ms after the call began, so its time tells no more than its bytes. A
  keyless call's message is at most 4 KiB, as sent and as decoded; one that
  names a compression of its body is answered as a call without a key
  before its body is read. An approval reads `key.request.tenants` inside
  its own transaction, so a tenant taken off the list is refused at once. No
  secret, hash or code is written to a log, event or audit entry.
- A key asked for by a person who holds none is told on the installation's
  event feed, followed by `nopacs tenant watch --installation` and delivered
  by the installation's webhooks, as `KEY_CHANGED` with the change
  `KEY_CHANGE_REQUESTED`: the request's id (the id the key will have), the
  tenant, the role, whether a masked key is asked and the request's audit
  entry, never the holder or the justification the asker wrote. Its
  approval is told as the key's creation. `make check-key-request` drives
  the feature against the built server with curl and the command line.
- `nopacs key request` asks for a key from the command line when you hold
  none: it makes the secret on your computer, sends the server only its
  SHA-256, keeps the key in `NAME.key` (mode 0600, written by the same
  writer as `context add --key-stdin`, never replacing a file without
  `--replace`), saves a context marked as waiting, shows the request's code
  to tell your administrator out of band, and waits (every 5 seconds,
  widening on `slow_down`) unless `--no-wait`. On approval it says the key
  works and who it is; on a refusal it shows the reason and removes the key
  file and the context; on expiry it says so and removes them; Ctrl-C
  leaves the request waiting. `key request status [--wait]` follows a
  waiting context later. A waiting context is refused by every other
  command, and `context list --check` shows it as "waiting for approval"
  without sending its key. `key requests` lists the requests (pending by
  default; the asker's words labeled as claims, never the code), `key
  approve ID` shows the request, warns on an unmasked key and takes the
  code from `--code` or a prompt, and `key refuse` refuses one request or,
  with `--all-pending [--tenant]`, every pending one, with a reason the
  asker is shown. The interactive program never sends the key of a context
  that waits for approval either: the Contexts screen shows it as "waiting
  for approval" with what to do, connecting to it or making it the default
  is refused with the same explanation, and a program started on it opens
  on the Contexts screen without any call.
- `nopacs dataset download --search CONDITION [--level series|study|patient]`
  downloads what a search finds. The set is frozen in the selection file
  (the files with their announced SHA-256, beside the search) before the
  first byte; a rerun with `--selection` alone, or the same search, fetches
  only that set, names a file deleted since as removed (exit 4) and one
  edited since as changed; another search on that file is refused;
  `--refresh` searches again and names the files no longer in the set
  without deleting them; a set of more than 1,000,000 files is refused
  before any byte.
- A search may name a catalog field by the DICOM keyword or tag of the
  value it holds (StudyInstanceUID, SeriesInstanceUID, StudyDate;
  ModalitiesInStudy at the study level, meaning a study holding a series of
  that modality), in a condition, a facet, an export's fields and a batch
  send's search; what is answered, audited and bound to a page token is the
  field itself. A UID is compared exactly, and a value that is not a UID is
  refused, naming the field but not the value. The search attribute list
  names each field's aliases on the command line and the MCP tool, and lists
  the series' label and UID among the catalog fields.
- Dataset snapshots: `nopacs dataset snapshot create` writes down exactly
  which instances a search or a list of at most 60,000 UIDs names at one
  moment, each with its SHA-256, revision and de-identification profile, under
  one digest that `sha256sum` checks without the archive. `resolve` says later
  which are current, superseded, withdrawn or offline, and `dataset package
  create --snapshot` exports the set, as a BagIt bag if asked, naming what it
  lacks and why. A snapshot copies no file and never holds up a delete or a
  purge. Served by the API (`DatasetService`), the command line, the
  interactive program, the assistant (`manage_datasets`) and both clients, and
  bounded by the settings `dataset.members` and `dataset.snapshots`.

### Changed

- The checksums of the Annex E bases `basic`, `clean-descriptors`,
  `retain-longitudinal-full-dates` and `retain-longitudinal-modified-dates`
  change once: the attribute names in their rules' reasons are read without
  the invisible zero-width spaces the standard's table holds in some names.
  No action changes. A stored profile version keeps its expansion and
  checksum; creating the same document again makes a new version.
- `nopacs audit verify` and the program's audit panel state the verdict on
  a Status line with three outcomes: "verified: N entries, M checkpoints",
  "nothing verified yet: no entry is sealed" (with the entries waiting for
  the next seal), and "NOT intact: P problems". A log never sealed no
  longer reads "Intact: yes". The Unsealed line shows only when entries are
  waiting; the JSON document and the exit codes are unchanged.
- The text summary of `nopacs dataset download` counts the resumed files
  beside those already complete and those failed ("downloaded 26 files
  (50.0 MiB) to DIR: 1 resumed, 14 already complete, 0 failed"), in the
  words of the JSON fields.
- The receiving page shows how a study that arrives late is labeled and
  how to list a patient's studies by date; the page of tasks by role names
  who verifies the audit log.
- A shorter `audit.seal-interval` takes effect within a minute on a
  running server; a longer one waits its full length. Before, the server
  waited out the timer set from the old interval while `audit verify`
  already judged a stall by the new one.
- The backup page walks through a restore rehearsal on an isolated
  network, with every command and the checks it ran
  (`make prove-restore-rehearsal`). The container page says which files
  user 65532 must own or read and how to give a private certificate
  authority; the troubleshooting page explains each TLS message and each
  unreadable-path message.

### Fixed

- A server certificate that macOS does not trust is named as such, with exit
  code 5. It was reported as an unreachable server (exit 9), which tells a
  script to try again.
- A transfer to a tenant that does not exist names that tenant, not the source.
- `nopacs tenant watch` and the program's live screens say in words what every
  event reports; about twenty kinds read "an event this command does not
  describe".
- The program's page of installation events no longer reads "loading" until the
  first event arrives.
- `nopacs job list` names jobs that copy to a replica, repair, dispose, retrieve
  or apply a rejection by their kind, not as "send"; `job findings` says "no"
  for a finding not cleared; `tenant status` says "none" for a receiver that
  admits no caller.
- Hints and refusals name the command's own flags and the thing that is missing:
  `profile diff` and `profile show`, `profile create --base`,
  `correction delete`, `replica detach`, `key extend`, `tenant create` over a
  deleted tenant, `--limit` with `--all`.
- The events `hold_changed` (a hold placed, released, or found on a storage) and
  `retention_clock` (retention paused for a clock jump, or resumed) are sent.
  The contract and `tenant watch` named them, and no server wrote them. The
  first is never sent to a masked key, and neither carries a hold's reason.
- A transfer between tenants is named in the list of jobs (`Job.transfer` in the
  API). It read as a send to no sender.
- `nopacs upload --json` with files held or refused says `FAILED_PRECONDITION`,
  not `INTERNAL`, on standard error; `nopacs licenses --json` writes a document.
- The assistant's `health` view asks the server `nopacs mcp` was started with.
  It asked the one of the person's saved context, which may be another.
- `nopacs completion` with an unknown shell is a usage error (exit 2).
- The end of a watch, by the caller or by a stop of the server, is no longer
  logged as an error.
- `nopacs transfer list` and `transfer show` count as reads: a tenant that is
  read-only answers them, and an audit list without reads leaves them out. They
  were taken for changes.
- A download package that leaves out tens of thousands of series or instances
  is answered with its link. Its answer named every one, passed the size of a
  message and failed after the package was made, so the link, shown once, was
  lost. `left_out` now names the first 1,000 and says how many more there are;
  `left-out.txt` in the package names each.
- The help of `nopacs-server init` and `serve` says that production uses
  Postgres, and SQLite is for development, tests and small trials.
- A tenant whose creation ran past its ten seconds on a slow disk can be
  created again at once. The database file the late attempt had made stayed
  behind, and every retry of the name was refused with TENANT_DATA_LEFT until
  the file was moved aside by hand.
- `nopacs job rebuild --mode replace --wait` follows the job to its end. It
  stopped with EVENT_HISTORY_CHANGED (exit 6) when the catalog was replaced,
  though the job went on and ended well.
- A start that stops because the master database cannot be migrated, or was
  upgraded by a newer version, says that it is the master database.
- A held file released through a receiver that de-identifies, when the server
  stopped before it checked the file, is checked by that receiver at the next
  start. Before, a file held by a later step than its arrival was checked by
  the receiver it first came to, which could archive it with its identifiers,
  or, when an import or a transfer had brought it, was removed.
- A received file whose database row was lost, by a failover to a replica that
  was behind or a recovery to an earlier time, is no longer removed from the
  incoming area at the next start. It is removed only when the latest decision
  made of it let it go, or the catalog and the storage hold it in the form its
  receiver archives in; otherwise it is taken in again, or held when the
  archive has it only in the other form ([receiving](docs/use/receiving.md)).
- A second copy of a received file is kept when the first one's bytes are gone.
- One unreadable file in the incoming area no longer stops a tenant's start.
- A file whose header is too long for its series' metadata file (over 1 MiB as
  JSON, such as an enhanced multi-frame image) was treated as having no
  attributes. C-FIND, DICOMweb searches of studies and series, a catalog
  rebuild, the filling of a new search attribute and the explanation of a
  route now read it. **An edit, a replaced file or a new run of a
  de-identification profile on such a file left the old values, a patient's
  name among them, in the search tables**; they are now replaced or emptied. A
  delete left the series without search values, the undo of an edit of such a
  file failed, and a move that rewrites the Patient ID could take the patient
  for one without an ID; it now reads the ID from the file, and says so when
  no file gives it. Rows an earlier version left wrong stay so
  until the catalog is rebuilt: run `nopacs job rebuild <tenant> --mode
  replace` once after the upgrade if you have edited such files.
- A DICOMweb search of studies or series, and a C-FIND, no longer answer the
  patient's name of a deleted file until its purge: they read the first file
  the series still shows.
- A send job no longer waits for minutes with nothing sending. In a tenant whose
  senders together have more connections than
  `sender.tenant-max-associations` (8 unless set), a new or retried job could
  stay queued although its sender was free; it now starts as soon as a
  connection ends.
- Verifying an audit log while the server seals it no longer reports
  "a sealed entry lies past the last checkpoint" for an entry sealed during
  the check: its checkpoint is verified too. An entry no checkpoint covers is
  still reported.
- De-identification removes the whole of an overlay whose Overlay Data the
  profile does not keep: its description, label, rows and columns too, at
  the top level and inside sequence items, and any overlay in a group the
  standard does not define (6020 to 60FE) that no rule names. Files already
  archived are not changed.
- Files de-identified with `annex-e/clean-structured-content` no longer
  record the option's code (113104): text a person typed into a report stays
  under this option alone. Use `nopacs/strict:1` or a rule for Text Value
  (0040,A160).
- A series no longer answers a search with the values of a deleted file, or
  of another file after the delete is undone: after a fill of a search
  attribute, a rebuild, a restore, or a delete whose series' metadata could
  not be read (the series then has no value, and the server logs it).
- A restore or an import keeps which rejection a delete belongs to, and that
  only a person purges it.
- The audit entry of a refused rejection note, and of an undo that hid
  nothing, is written in the change's own transaction.
- The preview and the result of a transfer to another tenant say that topics
  are not carried.
- A tenant's export carries every sealed value. The secrets and credentials of
  webhooks, the credentials of nodes, and what retrieves, commitment requests
  and worklist steps hold were left under the exporting installation's key
  file, and opened nowhere after the import. An export made before this is
  refused at import, its values named, with nothing written: export the tenant
  again, or import it with `--drop-unopened-values`.
- Defacing refuses a head that does not lie the way its geometry says
  (backward, feet first, mirrored, on its side) where it can tell, a head of
  which too little is in the field of view, and pictures that are not in the
  order of their positions. Such a series could be recorded as defaced with
  its face left and part of its brain filled.
- Defacing takes a CT with a tilted gantry (up to 32 degrees), a head turned
  to a side in the scanner, an MR with a thin scalp over a dark skull, and an
  MR whose background is noise as bright as the brain. It reads and fills
  each frame of an enhanced image by that frame's own rescale, compares a
  tilt recorded for a frame with the slices' positions, refuses pixels whose
  High Bit is not one less than Bits Stored, and gives the same result for a
  series on every processor.
- A receiver that de-identifies quarantines a file in an unknown transfer
  syntax instead of reading it by guess.
- A C-FIND series or image answer declares its character set when it holds
  a study's or patient's non-ASCII text.
- A C-FIND key with too many or too long values is refused saying so,
  instead of asking to try again later.
- A key sent in a path no route serves is no longer written to the log or
  the audit log as a method's name.
- A restored installation no longer takes an original storage for its own
  copy when its own export, reclaim or storage switch was stopped between
  the database write and the owner record's write and the original sits
  exactly one generation behind. The database now keeps the time of the
  record that write was to replace, and accepts only that record; any other
  fences the tenant and is left as it was. `backup restore`, its
  `--reconcile-only` and `tenant import` refuse a storage whose owner record
  is another copy's, or that holds none where the database wrote one, unless
  `--take-over` is given. A tenant upgraded while a later such write (past
  the first generation) is pending is fenced until `backup restore
  --reconcile-only --take-over` takes its storage back and `nopacs tenant
  reclaim` lifts the fence.
- `tenant import` judges every storage's owner record before it takes the
  first: an import refused for one storage no longer leaves another already
  taken from the exporting installation.
- De-identification clears an overlay embedded in the unused high bits of
  uncompressed pixels when the profile removes its group's Overlay Data, as
  the basic profile does; such an overlay (a retired form with no Overlay
  Data) kept its bit, and the text it drew, in the archived image.
- A C-MOVE holding an instance past `transcode.max-bytes` no longer sends the
  whole move as stored: the instance fails alone, listed
  `too_large_to_transcode`, the others are re-encoded for the destination,
  and the final answer is B000 with the completed and failed counts, as a
  C-GET already answered. A C-GET or C-MOVE that decodes an instance from a
  lossy syntax now writes Lossy Image Compression 01 and its method into
  what it sends.
- An image whose pixels are filled (a redact rule, a pixel template, the
  text detector, a pixels rerun) or defaced keeps a lossless compressed
  syntax (RLE, JPEG-LS, JPEG Lossless, JPEG 2000 or HTJ2K lossless, JPEG XL
  lossless, deflated frames), where it was written uncompressed and grew; an
  image in a lossy syntax is still written uncompressed, since coding it
  again would lose more, and its record now says so and why.
- A DICOMweb search that matches nothing answers 200 with an empty list, as
  PS3.18 10.6.3 and CP-2473 say, instead of 204.
- `dataset download --layout media` indexes each instance under the
  directory record type of its SOP class (PS3.3 F.5); a class outside the
  DICOM root is a PRIVATE record with its Private Record UID.
- A masked key is refused a rendered picture with `annotation`, which burns
  the patient's identifiers and the study date into it; other keys have the
  annotation drawn, where it was answered with a Warning and not drawn.
- The DICOM library's own warnings (such as a file written in a character
  set it does not know) now reach the server's log, as lines of its schema
  under `library: the DICOM library logged a line` with the library's text
  in `library_text`, and so its file and syslog destinations; they were
  written as plain text to standard error. So does a line a part of the
  server writes through the process's default logger (a stored search
  attribute an upgrade leaves out of searches), with its own message and
  fields.
- A masked key's event stream (`nopacs tenant watch`,
  `MonitorService.Watch`), of one tenant or of every tenant, live or
  replayed, no longer names what that key cannot read: an event of any type
  that names a patient, a study or a series is left out unless the key may
  see every row it names, and a reception's, a settled study's or a
  quarantined file's unless its receiver de-identified when the event was
  written, whatever it does since, and, once its study is named, unless the
  catalog holds that study. Such events written before this version are left
  out. A correction of a whole patient, and a merge, are told without their
  counts. A database read that fails hides only the event it was for.
- An empty storage deleted and added again under its name, or pointed
  elsewhere, after an export or a reclaim no longer fences its tenant
  ("holds no owner record, and this tenant wrote one"). A place that holds
  another's owner record is refused before anything is saved, for a name that
  never had a record too; for a name that had one, so is a place that holds
  files and no record, or that cannot be read. Once a record was written
  elsewhere, the way back to the old place is refused.
- A backup made while a storage's owner record waited to be written no longer
  lets its restored copy take the storage from the installation it was made
  from: the record is always written at a new time, and a restore or a
  reconcile refuses a record whose write its backup did not know done, unless
  told `--take-over`.
- A client no longer warns that it may not understand a server of the same
  build when one names the commit in full and the other by its first twelve
  characters, as the container image and the binaries of v0.1.0-rc.1 did. A
  warning between two builds of one version names their commits.
- A storage over TLS that cannot be opened says why: "the storage's TLS
  certificate is not trusted (signed by an unknown authority)", "is for
  another name (it names X, not Y)", "expired at T", "a certificate of the
  storage's TLS chain (an authority) expired at T", "is not valid for a
  server", or "the storage did not answer in TLS (the endpoint may be plain
  http)", where it said only that the storage could not be reached. When
  `SSL_CERT_FILE` names a file the process cannot read, or one that holds no
  certificate, the message says so with the path and the user id, and that
  the file is read once per process. `nopacs storage test` names such a
  failure `tls failed` and exits 1; a refused certificate, or a plain HTTP
  answer, is not tried again. No message holds a credential or a URL's
  query.
- A key file, a backup or a data directory that cannot be opened names the
  path, the user id it was opened as and the system's reason, in `backup
  verify`, restore, its dry run and at server start.

- A masked key's search no longer takes a row archived as received as
  absent: `not has study (...)` at the series level answered a masked key
  series an unmasked key was not answered, which told it which series sit
  in studies it may not see. A condition about a hidden row is now
  unknown, and a masked key is answered only the rows the condition surely
  holds for; `not has study (...)`, `not has series (...)` and `every
  study (...)` at the patient level answer a masked key no patient.
- A masked key's DICOMweb retrieve, metadata, rendered, thumbnail and frame
  requests answered `403` for a UID of data archived as received and `404`
  for a UID the tenant never held, so a guessed original UID could be
  confirmed. Both now answer `404` with the same body.

- A request refused for want of a key over HTTP/1.1 closed its connection
  before the client had sent the rest of its body, so a Connect client
  streaming over HTTP/1.1 could report a broken connection (`write EPIPE`)
  instead of the refusal. The server now reads the remaining body for up
  to half a second before it closes (RFC 9112 9.6), and the client reads
  the refusal.

## [0.1.0-rc.1] - 2026-12-05

A pre-release for trying NoPACs with synthetic or public test data. It is not
a cleared medical device.

### Known issues

- A restore that can reach the live storages takes their owner records over,
  and the live tenant is then fenced until it is taken back. Rehearse a
  restore only on copies, named at the restore or on a machine with no route
  to the originals, and read `nopacs-server backup restore --dry-run` first
  ([Restore](https://nopacs.shadid.dev/docs/operate/backup#restore)).
- A restored installation cannot tell an original storage from its own copy
  in one case: its own export or reclaim was stopped between the database
  write and the record write, and the original sits exactly one generation
  behind. Its next export or reclaim there then writes the original's record.
  Keep the original storages out of reach of a restored installation, or
  restore onto copies with `--directory-root`, `--s3-endpoint` or
  `--s3-bucket`.
- A masked key is refused the rendered pictures of an image whose type says
  it is a screen capture, a dose or a report page, but its frames and
  retrieve routes still return pixels as stored: text burned into pixels
  reaches it there.
- An assistant run on the same computer as `nopacs mcp` can read the files
  that computer holds; masking binds the key, not the computer
  ([MCP](https://nopacs.shadid.dev/docs/use/mcp)).
- After a C-STORE or STOW-RS success, a file lives on the server's incoming
  disk alone until it is archived; on Windows a power loss right after the
  answer can lose it ([Receiving](https://nopacs.shadid.dev/docs/use/receiving#when-a-sender-may-delete-its-copy)).

### Initial release

NoPACs is a medical imaging archive in Go, built on the go-dicom library,
as two static binaries (pure Go, `CGO_ENABLED=0`): `nopacs-server`, which runs
an installation, and `nopacs`, the command line, an API client that links no
database or storage driver. It receives DICOM,
de-identifies it, routes it to a storage, catalogs it as patient / study /
series, keeps it whole, and serves it through an API with keys.

#### Installation, tenants and databases

- `nopacs-server init` makes an installation (its key file and master
  database) and `nopacs-server serve` serves it over TLS and on a local socket
  (`nopacs.sock`), where the user running the server is its operator without a
  key.
- Tenants, each with its own database. The master and every tenant database
  live in SQLite or in Postgres; both drivers pass the same contract suites. A
  Postgres tenant releases its idle connections down to one (a server with 30
  idle tenants holds about 30 connections), and the master retries a deadlock
  or serialization failure. An idle server uses no processor to speak of
  however many tenants it holds: a tenant with no work looks for some at most
  every 90 seconds, and wakes at once when a file lands or a job is made,
  resumed or poked, so a quiet tenant's database connections can close after a
  minute. Transfers, confirmed batch deletes, retrieves, search backfills and
  coverage refreshes start at once on a quiet tenant. A tenant is never
  created or imported over data already there: when its database location
  holds a tenant's database (a SQLite file or its -wal, or a Postgres schema
  with NoPACs' tables), or its incoming area or TLS directory holds files, the
  request is refused (FAILED_PRECONDITION, reason TENANT_DATA_LEFT, exit 5)
  and names the place. A creation that fails after its database was opened
  removes what it made there, so the name can be used again; its audit entry
  says so (`discarded`).
- One baseline schema per database (the master, a tenant) and driver,
  `0001_baseline.sql`, each table written once with what it holds and why.
  A database whose recorded baseline differs from the binary's is refused at
  open ("made by an earlier development build ... make it again") and never
  migrated across; a backup and a tenant's export record the fingerprint of
  their baselines, and a restore or an import refuses one made from other
  baselines before it writes anything.
- Settings with defaults, bounds and per-tenant overrides where a setting
  allows one (`nopacs setting`), read again while the server runs.
- A container image of the server and the command line (linux/amd64 and
  linux/arm64, on a base with no shell, run as a user that is not root, with a
  health check, OCI labels, a signed build provenance and a software bill of
  materials), built by a release workflow and published to ghcr.io; [Running
  NoPACs in a container](docs/operate/containerization.md) has the steps, a
  Compose file with Postgres, upgrading and backup. The image runs with a
  read-only root file system and needs no `/tmp`; SQLite keeps its temporary
  data in memory.
- The release's binaries include macOS Intel (darwin/amd64).

#### Keys, grants and audit

- API keys `nopacs_<id>_<secret>`, stored hashed and shown once, with an
  expiry, a holder, rotation with an overlap, revocation with successors,
  network rules and an optional TLS client certificate. Grants give a key
  roles on one tenant or on the installation; a request without a grant for
  its tenant is refused.
- After a restore every key is suspended, since a key revoked after the backup
  would otherwise work again; the local operator reinstates the ones that
  should work (`AccessService/ReinstateKeys`, `nopacs key reinstate (--all |
  <id>...)`), by id (at most 1000) or all at once, with one audit entry per
  key reinstated. Any key is refused, and a revoked or expired key stays
  refused. `nopacs key list` and `key show` mark a suspended key, and `key
  list` marks a masked one.
- A whole key given where a key id goes is refused without being repeated:
  it never reaches an answer, a stored configuration or the audit log.
- Limits on failed calls per caller and per key, which hold under a flood.
  An address blocked for failed calls still lets a correctly formed key be
  checked, so a good key behind a shared address (NAT, proxy) keeps working;
  anything else from it is refused at once without a database read.
- A suspended key is refused inside every change as well as at the door, so
  a stream opened before a restore, or a change in flight, cannot act with
  it.
- `key.max-lifetime` also bounds keys without an end: while it is below its
  built-in 3650 days, a key cannot be made never to expire, and rotating a
  key made before gives a successor that ends at the maximum.
- An audit log of every request and every change of configuration, in the
  master and in each tenant, written with the change it records. The logs are
  sealed: a SHA-256 hash chain over a canonical entry encoding, signed at
  intervals with Ed25519 under a key derived from the installation key
  (`AuditSealService`, `nopacs audit export`, verified outside by
  `scripts/prove/audit_verify.py`). With `audit.reads` set to `durable` a
  request waits until the entry of its read is queued; a refused request's
  entry is never waited for (dropped and counted when the queue is full), and
  the wait for an allowed entry ends when its request ends, the entry then
  counted as dropped.
- Secrets (storage credentials, database passwords, naming and date-shift
  secrets) sealed at rest with AES-256-GCM under the installation key file
  (`nopacs-key-v1`); keys for each purpose derived with HKDF-SHA-256
  (RFC 5869) under `nopacs/...` labels.

#### Storage and reception

- Storages per tenant: a directory or an S3 bucket, behind one storage port,
  with capacity, a probe, owner records and the rules for where a tenant's
  data may be. GetStorage counts what names a storage (receivers, routes,
  replicas, the series archived on it and their bytes), so removing a storage
  shows how many series it carries.
- DICOM receivers (C-STORE, closed to the callers they do not list, with TLS
  available; the data set of every request other than a store bounded at 16
  MiB, past which the association is aborted, so no caller can make the server
  hold a query of gigabytes; the archive names itself to every DICOM peer, as
  acceptor and as requestor, with its own implementation class UID and the
  version name `NOPACS-<version>`; a caller a DIMSE receiver does not list is
  turned away with an `association_failed` event, an audit entry
  (`dimse.Associate`, refused) and a log line once a minute per caller, and
  GetReceiver answers the last caller refused for not being listed, its count,
  when, and the service it was refused (storage, query_retrieve or worklist,
  whose list would admit it), `refused_lately`; an import or job receiver,
  which holds no listener, is idle while enabled), STOW-RS receivers (PS3.18
  10.5) for the keys they list (an answer names every refusal: a part that
  cannot be read gets a Failed SOP Sequence item with empty UIDs and its
  Failure Reason, and the audit entry counts the refused parts and why), and
  import of a directory as a job. A receiver of every address holds its port
  on both the IPv4 and the IPv6 wildcard, so no other program can hold the
  port for either beside it. A receiver with no SOP class list of its own
  accepts every Storage SOP Class of PS3.4 Table B.5-1 the server knows except
  objects of no patient (hanging protocols, color palettes, implant templates,
  defined procedure protocols, protocol approvals, inventories) and security
  screening (DICOS) and nondestructive evaluation (DICONDE) images, which a
  receiver accepts when it lists them.
- Each DICOM study archived under its patient, as a study of series, with a
  manifest and SHA-256 checksums, verified against what was sent, and series
  metadata sidecars that record each instance's syntax and each frame's place.
  A crash at any step loses no file a sender was told was received; what
  cannot be archived is quarantined with its reason, and can be released. A
  tenant's reception pipeline may take as long to start after a crash as the
  setting `receiver.start-limit` allows (15 minutes by default, 1 minute to 24
  hours; the installation's admin sets a tenant's own value); a start that
  passes it is tried again, and the tenant's receivers refuse files as a
  temporary failure meanwhile, losing nothing. The removal of bytes from the
  incoming area after a rejection, a discard or a purged delete is queued as
  work in the tenant's database, so it is owed across a stop or a restart
  however many there are. The pipeline reads the decision back before it
  deletes: a rejected file's bytes go only from the place its record kept,
  when the record's size and plain checksum match, and a purged delete's bytes
  only when no record still names them. Writes of received and held files take
  the work fence of the unit that writes, so a holder whose lease was taken
  over records nothing. A SQLite tenant's database connections that stand
  unused for a minute are closed and opened again when needed. A STOW-RS part
  whose SOP Instance UID the archive holds as another file, or under another
  study or series, is answered failed with 0111H (Duplicate SOP Instance) and
  kept in quarantine; a part held as the very same file is answered stored. An
  instance sent again counts as a duplicate when it is the same instance as
  the one archived: the file meta (group 0002, where a sender's AE titles go)
  is not compared, and a copy written another way (in another lossless
  transfer syntax, or converted by its sender so its private elements are UN)
  counts as the same when every attribute's value is equal and its pixels
  decode to the same values (files up to 256 MiB, one comparison at a time).
  The archived object's checksum is verified first, so a duplicate is never
  taken from bytes the archive did not keep. When a de-identification profile
  empties, removes or replaces Patient ID with a placeholder, the archived
  file carries the study's patient label as its Patient ID, so a de-identified
  export can be received again. Restore, rebuild and search backfill write no
  warnings about retired attributes. A reception stays open for a file whose
  check or row write is retrying for at most ten minutes from its first
  failure.
- Routing of each study per receiver, a status and a live event stream per
  tenant (`MonitorService`, `nopacs tenant watch`), and metrics (`nopacs_*`).
- Routing rule sets: each receiver runs an immutable, numbered rule set version
  (RouteService, `nopacs route`). Archive rules choose a new study's storage
  and profile, the first that holds; forward rules all fire, each with senders,
  an optional series filter and an optional destination profile applied to each
  copy and checked after (DIMSE senders); an archive rule's or destination's
  profile may only tighten the receiver's, checked at create, activate and on a
  receiver's profile change. A forward rule sends only the series of the
  reception it was judged on. Conditions use the condition language (keywords,
  tags, value indexes, sequence paths, private tags by creator,
  calling_ae/called_ae); an absent value is false; no condition may read a
  patient identifier. Each reception records the version and rules that routed
  it (hit counts); `route explain` shows the deciding comparison (values hidden
  unless --show-values, audited, refused to a masked key); `route dry-run` tries
  a version over the latest studies, refused to a masked key over studies
  archived as received. Replaces `receiver route` and Receiver.routing.

#### De-identification

- A patient is the Patient ID with its issuer. The default patient label
  (`pat-{#PatientIdentity}`), the date shift, a profile's `hash`, `lookup` or
  template of the Patient ID, the forward lookup and the hold of a deleted
  patient's re-sent files key on the Patient ID with its Issuer of Patient ID
  (0010,0021) and the identifying values of the Issuer of Patient ID
  Qualifiers Sequence (0010,0024), or, when a file names no issuer, with its
  receiver's new `namespace`: two hospitals' patients sharing a Patient ID are
  two patients. Each file's identity is read once from its header (an item's
  text under its own character set); a file whose identity cannot be read is
  held, never keyed by its Patient ID alone; at a de-identifying receiver,
  within one study, a file that adds or lacks the Issuer of Patient ID is
  archived under the study's patient when its Patient ID matches (the
  study's identity is sealed per study, with one issuer allowed to join a
  study named without one, and only within the receiver's namespace), and
  every other mismatch is held `patient_mismatch`, so one patient never
  holds dates moved by two offsets (a patient a committed
  relabel renamed keeps receiving its files). A receiver's namespace is fixed
  once it has received data, and a change of it on Postgres can no longer miss
  a first reception; a study whose receiver was removed before it had
  a study is held (`unrouted`, `receiver_removed`). New: `Receiver.namespace`
  (`receiver add --namespace`), `CodeRequest.issuer`/`namespace` (`deid code
  --issuer --issuer-qualifier --namespace`), `LookupEntry.issuer`/`namespace`
  (columns of `profile lookup import`). On upgrade a file with no issuer,
  through a receiver of the default namespace, keeps its label, date shift
  and codes to the byte; a file carrying an issuer gets a new label, shift and
  codes (nothing is released); a lookup table imported by Patient ID alone
  answers only files that name no issuer under the default namespace.
- A profile's replace or set template may write the archive's own labels and
  the study's visit number: `{label:patient}`, `{label:study}`,
  `{label:series}`, `{@visit}` and `{@visit:N}`, such as Clinical Trial
  Subject ID (0012,0040) and Clinical Trial Time Point ID (0012,0050) (PS3.15
  E.1; PS3.3 C.7.1.3, C.7.2.3). The values are the catalog's, given to every
  place a profile runs (reception, check and dry-run jobs, re-runs, forward
  copies, edits); a re-run after a relabel writes the new label, into Patient
  ID too where a reception wrote the old one, once the relabel is purged; a
  re-run started before then rewrites none of the relabeled files and ends
  partial, each listed by `job failures` as `held_by_correction`, with the way
  out printed under the job; a trial shows the values it would write.
- A receiver's naming rule reads named parts out of any attributes with up to
  eight extractors (`--naming-extract ATTRIBUTE=PATTERN`, `ATTRIBUTE?=` for an
  optional one, a private attribute by its creator), shapes a value with
  filters and a default (`{SeriesDescription:clean:max=64|series}`, `lower`,
  `upper`, `yyyy`, `yyyymm`, `yyyymmdd`), and numbers studies and series:
  `{@visit:2}` is the study's visit number among its patient's studies in
  order of arrival, `{@run:2}` the series' number among the study's series of
  the same label, so a repeated series is `T1_run-02` instead of being held.
  Numbers are given in the database, are never reused while their patient's
  data is kept, survive a move, a merge and a rebuild from the storages, and
  go with a purged delete of the patient (whose label then counts from 1
  again). Ready-made rules start a receiver (`--naming-preset default`,
  `subject-visit-comments`, `bids`; `receiver naming presets`), and `receiver
  naming test` shows the labels a rule gives sample files or values, or why
  each would be held, before it is set, writing nothing
  (`ReceiverService.TestNaming`; a keyed hash shown only to an admin). An
  archive rule of a rule set may carry its own naming rule, which names the
  studies it routes. Every rule is checked when it is set, with the place and
  the fix named; a receiver that de-identifies refuses one that would put a
  value into a label unhashed, a route's rule included. The catalog answers
  each study's `visit_number` and its `visit_index` (its place among the
  patient's studies by study date, counted when read), and lists a patient's
  studies in that order (`catalog studies --order visit`); each series answers
  its `run_number`. A date filter given a value that is not a date holds the
  file `bad_label` with the fault `not_a_date`.
- A refused naming rule carries a structured `NamingFault` error detail
  (field, extractor number, byte offset, fault, fix) on receiver create and
  update, validate-only checks, TestNaming and rule-set changes, so a client
  places the error without reading the message; the program's naming screen
  uses it and reads the message text only from a server that sends none. It
  also places the refusal of a plain value at a receiver that de-identifies,
  and the refusal of a profile's template.
- Profiles per tenant, versioned, built on the composite bases
  `nopacs/longitudinal:1` and `nopacs/strict:1` (PS3.15 Annex E), with rules
  by tag, path, private element, value pattern and condition; lookup tables;
  pixel rules that redact regions or detect burned-in text; trial runs and a
  plain description of a version (`ProfileService`, `nopacs profile`).
  `nopacs/longitudinal` and `nopacs/strict` remove the Issuer of Accession
  Number Sequence (0008,0051), which PS3.15 Table E.1-1 has no row for.
- A receiver de-identifies what it receives with a profile version, or keeps
  it as received when told so. The check after de-identification searches
  every written file for each removed value and fails closed: a file the
  profile cannot process, or in which a removed value is found again, is
  quarantined. It finds a removed Name to Use (0010,0012) kept in another
  element; an attribute the standard dictionary types is classed by what it
  holds (a name, an identifier, free text). The check and the header read
  refuse a file cut anywhere (inside an element header, a value, a sequence,
  an item or encapsulated pixel data), sequences nested past the reader's
  maximum and an element that runs past its item. The check cuts a long value
  where the character decoder cuts, even in bytes it does not accept, so a
  name after invalid bytes in a GB18030, Shift_JIS or EUC-KR value is found. A
  private value of unknown type is read in the file's own character set as
  well as UTF-8 and ISO 8859-1, so a name written in GB 18030, Shift_JIS or
  another declared set in a private element is recognized as a name, removed,
  and searched for. Two UID attributes PS3.15 Table E.1-1 does not list, SOP
  Instance UID of Concatenation Source (0020,0242) and Creator-Version UID
  (0008,9123), take the decision of SOP Instance UID and Device UID when no
  rule names them: the basic profile remaps them, a Concatenation Source
  becoming the UID its source instance becomes; Retain UIDs keeps the
  Concatenation Source, so a concatenation still names one instance;
  Creator-Version UID is remapped even where an option keeps Device UID
  (Retain Device Identity, Retain UIDs), because no option lists it; a rule
  naming either decides it as written.
- Burned-in risk follows the DICOM library's judgment (Burned In Annotation
  YES, secondary captures, the modalities US, IVUS, ES, GM, XC, SC, OT, XA,
  RF, OP, SM, PX, IO and OPT, and the ultrasound, visible light, ophthalmic
  photography (wide-field included), ophthalmic tomography and OCT en face and
  B-scan volume analysis classes). A whole-slide image is at risk only as a
  LABEL or OVERVIEW image, or when it says Specimen Label in Image or Burned
  In Annotation YES; its VOLUME and THUMBNAIL images are the specimen. Text in
  JPEG-LS color transform and reserved JPGn segments is removed and recorded,
  and the cleaned frames are archived; a table or header segment longer than
  its contents, or a JPEG-LS extension of an unknown type, holds the image
  (`deid_failed`, cause `pixels_undecodable`).
- `receiver.header-limit` (default 256MiB, 1MiB to 4GiB) bounds the memory a
  file's parsed header may take: each element and item counts with a fixed
  cost beside its value, so a header of many short elements counts four to
  five times its bytes, and a binary value left in the file as bulk data (an
  Overlay Data of 100 MiB, say) counts for its element only. A file that
  cannot be read as DICOM is refused naming the kind of failure (for example
  "the file is truncated"), never the text of the library's error. A header
  past the bound whose outline fits (the top level and the first item of each
  sequence, as an enhanced multi-frame object of any number of frames has) is
  archived as received, read within the bound; a receiver that de-identifies
  or routes, which reads the whole data set, holds such a file as
  header_too_large until the bound is raised. A STOW-RS part whose header
  holds a text value longer than the prefix read to identify it is received
  and held as header_too_large with its bytes, as over DIMSE.
- De-identification jobs check archived instances against a profile, and the
  forward lookup of a value's codes serves a withdrawal of consent. A check
  job accepts, in Patient ID, exactly the archive's own patient label that
  reception writes in place of a Patient ID the profile emptied or removed;
  any other value there, the original above all, is still a finding.
- De-identification text lists: named, versioned lists of terms in a profile
  (up to 10,000 terms each) that clean and redact cut from free text where a
  term stands as a word, ignoring case, width, Unicode form and invisible
  characters. The check after searches every value for the terms, in UTF-8 and
  the received character set, long values decoded as well as byte by byte; it
  leaves out standard elements that hold binary data (pixel, overlay,
  waveform, ICC profiles and the like), and searches private and UN values and
  a text tag sent with a binary VR. An encapsulated document is searched when
  its MIME type is text (a CDA, XML or JSON); one of any other type, such as a
  PDF, kept under a profile with text lists holds the file
  (list_unsearchable); so is a document labeled text whose bytes are not text
  (a zero byte inside, a binary or container signature such as PDF, zip or
  gzip, or a PDF's filtered streams). The check does not take the engine's own
  dummy text ("DUMMY") for a removed value found again, and leaves such a text
  unsearched only in a file the engine wrote it into. A file or label holding
  a term is held (residual_value, kind list_term). The bound on a profile's
  raw forms counts each term exactly in the character set that writes it
  longest, so a profile that validates never has a file refused for the set it
  was received in. Terms are never printed: profile describe and diff show
  each list's name, version, count and SHA-256; a masked key gets no term,
  list checksum or version checksum of a version with lists, and may not
  store, try or explain one. The cache of compiled lists is bounded by the
  setting `deid.list-cache-bytes` (default 256MiB, 64MiB to 16GiB).
- An order of strictness of de-identification actions and a layer rule
  (tenant, receiver, route, destination) that refuses a layer loosening what
  is below it (loosens_lower_layer, incomparable_actions), with the effective
  description per element. A route's or a destination's profile is compared with
  the profile below it by its element rules only: its own pixel rules decide
  its images, so a profile with weaker pixel rules is accepted like any
  receiver's profile, an image at risk of burned-in text that it does not
  fill is held, never archived unfilled, and the tenant base's pixel rules
  are the floor that decides first for every receiver and route. A route may
  name the receiver's own profile version. `nopacs route create --activate`
  and `nopacs route activate` take `--force` with `--force-reason` to activate
  a profile version that was not tried over the receiver's last receptions.
- Each file's de-identification record lists the public tags and (private
  creator, element) no rule named, with VR and count, no values; a creator
  holding a removed value or a list term is withheld. A standard element a
  file in Implicit VR holds with a dictionary VR of two choices is listed as
  UN.
- A tenant may set a base profile (`deid.base-profile`). Every reception runs
  the receiver's profile stacked over it: an element both layers decide gets
  the stricter action, the base's pixel rules decide an image first, and the
  check after holds what either layer removes. Every receiver, archive-rule
  and destination profile must be at least as strict as the base, checked
  wherever a profile is pointed at, and a looser one is refused with the
  loosening listed; `nopacs profile describe --effective` shows each element's
  deciding layer. De-identification jobs judge by the same stack.
- `nopacs deid coverage` lists the standard and private elements archived
  files held that no rule named, with VR and counts and never a value (a
  private creator that held a removed value or a list term is withheld), from
  a job that reads each series' metadata once and resumes after a restart.
- Profile re-run over the archive (`nopacs deid rerun`): a newer profile
  version runs over data already archived de-identified, and each file it
  takes more from becomes a new revision (the superseded one kept until the
  purge, undone before it, the check after first); a preview counts what would
  change by element and action, and a looser version, a version that does not
  stack over the base, a file that would need the original, and a held file
  are refused with a fixed reason. A hash or UID remapping of an element the
  older version kept as received is made from the archived value under the
  tenant's keys, as a reception under the newer version writes it; a shift, a
  lookup, a hash of the Patient ID, a keyed action on a value the older
  version changed, and a replace or set by a template that reads such a value
  or the Patient ID still need the original. An archived Patient ID the
  archive did not write itself (neither the older version's hash, a dummy, nor
  the patient label under a version whose reception writes the label there) is
  searched for in the new revision and in the labels, the label written in its
  place included even when it is that very value, and a series label holding a
  value the newer version takes out holds the file, as at reception. A new
  revision whose Patient ID ends empty, absent or a dummy holds the patient
  label; a label longer than 64 characters is written as its first 47
  characters, a hyphen and 16 hexadecimal digits of its SHA-256. A series'
  changed files are published together, up to 64 instances or 64 MiB at a
  time, as one correction each (one metadata rewrite, one audit entry, one
  undo); a larger series takes several, undone in the reverse order (a batch
  whose id would sort before an earlier one's is made again later under a new
  id; once a later batch is purged or its purge has started, the earlier ones
  can no longer be undone), and a refused batch is published one instance at a
  time. A pixel re-run (`DEID_JOB_MODE_RERUN_PIXELS`, `nopacs deid rerun
  --pixels`) blanks archived images again by the tenant's pixel templates as
  they are now, in each image's stored transfer syntax, and writes each
  changed image as a new revision; a lossless image stays lossless; an image
  already blank (a lossy one within its coding's noise included) writes
  nothing; an image no template fits is listed by instance, as is one in a
  syntax with no encoder, which is kept. Each series received through a
  de-identifying receiver keeps the device its files named (Manufacturer,
  Manufacturer's Model Name, Station Name), sealed with a key of the tenant's
  and never shown in an answer, search, metadata, event or log, so a pixel
  re-run matches a template by the device even when the profile removed those
  elements; a delete's purge and a rebuild's activation remove it with its
  series.
- Change control: `nopacs receiver try-profile` tries a version over a
  receiver's newest `deid.change-trial-studies` studies. Giving a receiver
  another profile version, its first one, or an archive rule's version needs
  that version tried over files with none held, or `--force` with a reason,
  which is audited.
- Per-device pixel templates: a tenant keeps, for a device (manufacturer and
  model, case ignored) and an image size (rows and columns, exactly), and
  optionally a SOP class, the rectangles of burned-in text; a pixel rule
  `redact_by_template` fills them, and an image at risk of burned-in text that
  no template fits is held (`no_pixel_template`), never archived unfilled.
  Loaded by an admin with `nopacs deid template add|import|list|remove` (JSON
  or CSV); none is shipped. A trial of a profile on the server, a
  de-identification job and its dry run, the copies a forward rule sends and
  the check of an edit read the tenant's templates as a reception does, so an
  image a template covers is cleaned there too, not counted as held.

#### Reading and sending

- The catalog of patients, studies and series (`CatalogService`), each
  instance's header as DICOM JSON (`MetadataService`), the files streamed and
  checked against their manifest (`DataService`), a plain HTTP download, and
  DICOMweb (QIDO-RS, WADO-RS, STOW-RS) under `/tenants/<name>/dicom-web`, with
  CORS origins by setting. A list of studies keeps those changed since a time
  (`changed_since`, `nopacs catalog studies --changed-since`), most recently
  changed first, on its own index: unlike the first-archive time filter, it
  finds a study that gained a series later, because a study's update time
  moves when a file adds a series or an instance, and not for a duplicate, a
  relabel or a deletion; the time is the archive step's, so a poller asks
  again with a margin, and the `study_settled` events are the exact feed. A
  QIDO-RS key is read one way at every level, as a C-FIND reads it (a person's
  name without regard to case or accents and by any component group, a time
  range to the second, a value its attribute cannot take refused with 400),
  and a search of studies matches Patient's Name, Sex and Age, Study
  Description, Study Time, Accession Number and Study ID through the search
  tables, on the columns a C-FIND's keys use. A search and a metadata answer
  for an instance whose header is longer than 1 MiB hold every attribute of
  it, up to 64 MiB for one answer; an instance whose header passes
  `receiver.header-limit`, or whose DICOM JSON passes 64 MiB, is refused with
  413 before the answer begins (or cuts an answer already begun), never listed
  by its UIDs alone, and a search never reads a header past its 256 MiB bound.
  A series description given as a prefix is folded as search folds it (case
  and accents) and is at most 64 characters. WADO-RS serves rendered resources
  of a study, a series, an instance and a frame list, and thumbnails at each
  level (PS3.18 10.4.1.1.3, 10.4.1.1.6), as image/jpeg or image/png with the
  window, viewport, quality and iccprofile parameters, drawn by go-dicom from
  the stored frames checked against their SHA-256; frames are also sent
  decoded to Explicit VR Little Endian when a viewer cannot decode the stored
  syntax. A frame the decoder cannot read, its stored bytes whole, is 406,
  never data loss; its frames as stored are still served. A request turns at
  most 256 frames, 128 MiB a frame and 1 GiB in all into pixels (413 past
  them), and a masked key is refused a picture wherever it is refused the
  frames.
- Senders (DIMSE C-STORE and DICOMweb STOW-RS) and send jobs, with
  destinations limited by setting (`SenderService`, `JobService`,
  `nopacs sender`, `nopacs job`). A sender sends only instances archived
  de-identified, with their profile version recorded and no accepted pixel
  risk; any other is refused per instance as it would be sent, with a fixed
  reason (`as_received`, `no_profile_provenance`, `pixel_risk_accepted`),
  unless an admin on the installation marks the sender `allow_identified`
  (`--allow-identified`), a change that is audited, reported as an event
  and refused to a masked key. Only that admin changes where a marked
  sender sends (host, port, AE titles, URL, TLS or account). A replace gives the
  instance its new revision's profile version and pixel risk, so the rule
  judges the bytes the catalog points to. Changing `sender.destinations` is
  refused when it would take `private-address` or `link-local` from a host a
  sender uses. A job's unit that starts after a delete of its series was
  purged lists the deleted instances and ends partial. A send job's report
  (GetJobReport) lists each replaced instance it sent with the revision its
  send carried. A send job in which every instance is refused ends failed
  ("all refused"), and `job show` points to `job failures`; an import job's
  show counts files archived and refused.
- Search: find patients, studies or series by the header values their files
  hold, in the routing condition language over 27 indexed attributes kept in
  step with the catalog by every correction and rebuild, with `has` and
  `every` across levels (`SearchService`, `nopacs search`, series-level
  QIDO-RS, and study-level QIDO-RS for the patient's and the study's
  attributes). A query must be served by an index, `contains` needs three
  characters, and a query compiling past 64 KiB of SQL or 999 values is
  refused; counts stop at `search.facet-rows` and say "at least", and facets
  are refused above it; a masked key never sees a row archived as received,
  and a patient's totals count only the studies it may see. `patient.label`,
  `study.label` and `series.label` compare exactly, without case, by prefix
  and by pattern, at their own level and inside `has`, each served by an
  index; a `like` pattern that starts with a literal (`"MRC0?"`) is served by
  the field's exact or folded index; times and date-times keep their fraction
  of a second (`10:15:00.25` matches exactly); every facet counts the rows
  without a value as one bucket (`(no value)` in the command's table), so a
  facet of a single-valued field adds up to the rows that match. A new
  attribute is filled by a backfill job (`nopacs search backfill`) that
  resumes after a restart. Search names the patient's name, patient ID,
  accession number, study ID and study time of a series as the archive holds
  them after de-identification. `SearchService.ListSearchAttributes` and
  `nopacs search attributes` describe every field a search can name: its kind,
  one line of what it holds and an example value, the catalog fields included.
  Checked against a pydicom reference filter and dicomweb-client.
- Query/Retrieve answered by a DIMSE receiver for its tenant (PS3.4 Annex C):
  C-FIND, C-MOVE and C-GET, each turned on in the receiver's Query/Retrieve
  block, in the Patient Root and Study Root models, on the receiver's own AE
  title and port (`DimseReceiver.query_retrieve`, `nopacs receiver set
  --qr-find --qr-move --qr-get --qr-caller --qr-destination`). Closed apart
  from storing: a caller is named by its address range or, over mutual TLS, by
  its client certificate (`ReceiverTls.client_ca_file`,
  `CallerRule.certificate_sha256`, `--tls-client-ca-file`, `--qr-caller
  TITLE+sha256:DIGEST`), never by an AE title alone; a block may require TLS
  (`--qr-require-tls`). Setting a block is refused to a masked key, and one
  with allow_identified needs what a sender's allow_identified needs; each
  change's audit entry names its callers and destinations before and after.
  One caller is bounded by `qr.caller-associations` and
  `qr.caller-finds-per-minute`. Every refused attempt is audited and reported
  by the event `qr_refused`. Matching is hierarchical, each value read as
  QIDO-RS reads it: names without regard to case, a space matching `^`, `*`
  and `?` anywhere, lists, date and time ranges with fractions, numbers by
  value; what desktop viewers send beside it is answered (keys of an upper
  level from the parent, Modality at the STUDY level, a study's images with a
  universal series, Patient ID in a Study Root retrieve checked); relational
  shapes are refused C000, every refusal with an Error Comment. Answers hold
  archived values and UIDs only, Patient ID as the patient's label;
  `qr.max-matches` ends a C-FIND A700. A C-MOVE goes only to a DIMSE sender
  the block lists, found by its called AE title (A801 otherwise), and connects
  as that sender; every instance is sent as archived, read through the checked
  reads, in its stored syntax when the peer accepted it and otherwise decoded
  losslessly onto the best context the peer accepted for its class (Explicit
  VR Little Endian first, lossy encoding never chosen, the archive's copy
  unchanged; an instance past `qr.transcode-max-bytes`, or in a video syntax,
  is not sent), failures listed in (0008,0058); a C-GET is answered also to a
  caller that proposes no role selection. Each C-MOVE and C-GET is a job
  (`Job.qr_move`, `Job.qr_get`) counting each instance as the peer answered
  its C-STORE (sent, warned, or refused with why, agreeing with the Failed SOP
  Instance UID List), ended with its audit entry, which counts the instances
  sent decoded by syntax, `qr.max-retrieves` of them at once per receiver;
  each C-FIND is audited as a read; key tags are recorded, never values. A
  block is taken on any tenant; without allow_identified every C-FIND, C-MOVE
  and C-GET, at every level, leaves out what was archived as received. Checked
  with dcmtk's findscu, movescu and getscu (findscu over mutual TLS too) and
  with pynetdicom against a pydicom reference filter, against the identifiers
  and negotiations of Horos, Weasis, 3D Slicer and RadiAnt, and a study stored
  in RLE, JPEG Lossless and JPEG 2000 got by callers that take only Explicit
  VR Little Endian, its pixels equal to pydicom's decoding.
- Storage Commitment answered by a DIMSE receiver (PS3.4 Annex J, push model,
  as SCP), turned on by the receiver's commitment block
  (`DimseReceiver.commitment`, `nopacs receiver set --commit-caller
  --commit-destination --commit-wait --commit-protected --commit-require-tls`,
  `--no-commit`). Closed apart from storing, its callers named by address
  range or client certificate, never an AE title alone. An instance is
  committed once the catalog holds it whole (written, read back against its
  SHA-256, not marked damaged; with protected, on every replica too); at
  `commitment.timeout` (1h) what is not is reported failed, 0112H or 0110H.
  A reference whose SOP Instance UID is held under another SOP Class UID
  than the one it names is reported failed 0119H (class / instance
  conflict), checked against the class in the series' metadata file when the
  report is built; one whose class cannot be read, or that left the catalog
  after it was decided, is failed 0110H. A retry of a Transaction UID from
  the same Calling AE Title whose earlier request was kept by a server
  process that ended before answering it is kept in its place; the earlier
  one ends undelivered.
  The N-ACTION is answered at once. Within the block's wait the report follows
  on the request's own association; otherwise, or when that association can no
  longer carry it, it goes on a new association to the listed sender of the
  requestor's AE title, proposing the SCP role, a report the requestor refuses
  counted as not delivered, retried for a day. A request left to its sender
  lets the requestor's association go at once rather than holding it for the
  wait, and a failed report is recorded by a fixed phrase that names neither
  the requestor nor the Transaction UID. At a receiver that de-identifies each
  instance is found by the keyed remapping of the UID asked about and reported
  by the UID the requestor sent; the Transaction UID and references as
  received are kept only sealed with the installation key until the report is
  sent. Requests are rows, so a restart loses none; removing the receiver or
  its block ends its open requests in that change, and an hourly sweep ends
  those no receiver serves; a receiver holds at most 100 requests (200,000
  instances) open, a caller at most `qr.caller-associations` associations; an
  open Transaction UID is known by its HMAC under the tenant's UID key;
  setting the block needs a key that may choose destinations, never a masked
  one; events `commitment_requested`, `commitment_answered`,
  `commitment_refused` and durable audit entries name counts, never UIDs.
  Checked with a pynetdicom requestor on both paths, the stored files searched
  afterwards for the UIDs sent.
- Download links: `DataService.MakeLinks` (`nopacs series link`,
  `client.make_links`, `makeLinks`) makes, for one instance or each instance
  of a series, a URL any HTTP client fetches without a key for up to 15
  minutes (tenant setting `download.link-lifetime`). A link is the plain HTTP
  download with a token signed by a key derived from the installation key;
  each fetch is checked as the key that made it (revoking the key or removing
  its grant ends its links), fetches only its one instance, and only the bytes
  it was made for, as a reader; no cache keeps its answer, keeps every check
  of a download, and is audited. A masked key makes no link to data archived
  as received. With `download.direct` (set by the installation's admin, off by
  default), a link to a de-identified instance on an S3 storage is answered by
  a one-minute presigned redirect carrying the archive's SHA-256.
- Modality Worklist and MPPS answered by a DIMSE receiver (PS3.4 Annexes K and
  F, as SCP), turned on by the receiver's worklist block
  (`DimseReceiver.worklist`, `nopacs receiver set --wl-find --wl-mpps
  --wl-caller TITLE@CIDR=STATIONS --wl-require-tls`, `--no-wl`): callers by
  address range or client certificate, each seeing only the steps of its
  stations; setting it refused to a masked key, audited before and after.
  Steps come from the platform through `WorklistService` / `nopacs worklist`
  as DICOM JSON (Table K.6-1; Study Instance UID and Referenced Study Sequence
  filled when missing), kept sealed with the installation key beside a clear
  prefilter, readable by an operator only and never by a masked key, removed
  `worklist.keep` after their study arrives, their MPPS ends or they are
  canceled, `worklist.expire` after their start if never performed. Matching
  per Table K.6-1: single value for station, modality, Patient ID, accession
  and requested procedure ID, start date and time as one period, names without
  regard to case, the empty SPS item answered whole, at most
  `worklist.max-matches`, answers in `worklist.charset`. MPPS joined to its
  study by the receiver's remapped UIDs, no data set kept, statuses 0106,
  0111, 0112, 0120 and 0110 with A710, a UID assigned to an N-CREATE that
  names none; the step follows its MPPS; `study_completed` once every instance
  a completed MPPS names is archived or quarantined, and an `mpps` summary in
  `study_settled`. Events `worklist_step_created`, `_updated`, `_canceled`,
  `_removed`, `worklist_refused`, `mpps_in_progress`, `mpps_completed`,
  `mpps_discontinued`, `mpps_expired`, `study_completed` carry ids, labels,
  codes and counts only. Checked with pynetdicom and with dcmtk's findscu
  against wlmscpfs serving the same steps. A step's making and removal times
  are answered only to an operator whose key is not masked; `worklist.keep`
  and `worklist.expire` are refused to a masked key; `worklist_step_removed`
  says whether the step was canceled, expired or kept; an MPPS whose SOP
  Instance UID is not a UID is refused 0117, and an N-SET reaches only an MPPS
  its own receiver took; `study_completed` is checked again when a reception
  of the study settles and, until then, less and less often; the event of an
  MPPS that names several studies carries each study's own counts. An MPPS
  removed while still open at `mpps.keep`, and a completed MPPS none of whose
  studies is in the archive (deleted, or every file held), end with
  `mpps_expired`, served with its payload. The final N-SET is checked against
  the state of the MPPS (PS3.4 Table F.7.2-1, Note 1): COMPLETED needs a
  series, sent in that N-SET or held from an earlier one, else 0120;
  DISCONTINUED without a series is accepted by choice; the end date and time
  are not required. `ListSteps` takes a Study Instance UID, an operator's
  filter, so `worklist create --exists-ok` reads only the steps of the same
  study.
- Pulling studies from other archives: a tenant's nodes, DICOM peers asked by
  C-FIND, C-MOVE and C-GET or DICOMweb services asked by QIDO-RS and WADO-RS,
  every connection through sender.destinations, a DICOMweb credential sealed
  with the installation key (NodeService, `nopacs node`). `nopacs node query`
  asks a node with the condition language restricted to what an identifier can
  say and streams its original answers to an operator only, never stored,
  logged or audited by value. `nopacs node retrieve` pulls whole studies in as
  a job, one unit per study, each file landing through the tenant's own
  receiver (C-MOVE to a DIMSE receiver, C-GET and WADO-RS through a receiver
  of type job); what arrived is counted by the study's archived UID without a
  map of originals, and `nopacs job report` (JobService.GetJobReport) says per
  study what was expected, what the node sent and what arrived, quarantined by
  reason and, with --verify-instances, missing by archived UID. The originals
  a job asks for are sealed until it ends and deleted with its end. A node
  lands its files through a receiver that de-identifies, or through one that
  archives as received only with allow_identified, which an admin on the
  installation sets; a masked key is not shown such a retrieve's originals. A
  study is asked for by one retrieve at a time; a C-GET or WADO-RS file of
  another study than the one asked is refused and counted; a node's answer is
  bounded (1 MiB a DIMSE message, 4 queries of a tenant's nodes at once,
  retrieve.max-study-bytes a DICOMweb study), and a receiver a node names is
  not removed. A DICOMweb search is read one match at a time (each at most 1
  MiB); a C-GET to a node that does not answer SOP Classes in Study proposes
  common image classes in compressed syntaxes too. A retrieve asks a node
  again, three times over about two and a half minutes, before it fails a
  study the node could not be reached for; a node found unreachable is waited
  for once per pass, and a study whose node is down is asked for again at
  three later passes (about 1 hour 40 minutes) before it fails. A retrieve's
  sealed selection is overwritten, and SQLite deletes securely, once the job
  ends; the SQLite log is truncated after a retrieve's selection or a storage
  secret is let go. A retrieve's per-study keys are made under a key derived
  for that use alone.
- DICOMweb frames of the JPEG XL transfer syntaxes are answered as
  `image/jxl` (PS3.18 Table 8.7.3-2).

#### Keeping the archive whole

- Corrections: delete a patient, study, series or instance after a preview
  with a grace period (`delete.grace`), relabel, replace, undo and purge, each
  kept as a signed record on the storage (`CorrectionService`,
  `nopacs correction`). A delete keeps the senders its data was sent to. A
  delete that a correction not yet purged blocks names the blocking
  corrections and the way out (`nopacs correction purge`, or the end of the
  grace), and the delete's preview shows them.
- Edit a header value as a correction (`CorrectionService.Edit`, `nopacs
  correction edit`): set, change or remove named attributes of every instance
  of a patient, study, series or instance, after a preview whose values are
  hidden unless asked (audited). Each instance gets a later revision written
  by go-dicom, judged first by the tenant's profile and its check after; the
  UIDs the catalog is built on, Pixel Data and what lays out its bytes,
  private attributes, binary VRs, the de-identification markers, a value the
  profile takes out or writes, a series' values below the series, and a file
  whose character set could not be kept are refused, and so is a masked key.
  The superseded revisions are kept until the purge and an undo puts them
  back; an undo that may not be published (a hold placed since) is taken back,
  audited, and the edit stays; a revision number is never used twice, a
  restore adopts an edit with what its publish owns, and a scrub expects what
  an edit keeps. A replace or an edit rolled back after a reception committed
  its series keeps the digests of what the rollback wrote.
- Batch delete (`CorrectionService.DeleteBatch`, `nopacs correction
  delete-batch <tenant> (--file LIST | --from-search QUERY) --reason TEXT
  [--preview]`): up to the tenant's `correction.batch-max` (10000) patients,
  studies or series with one reason. One preview lists every target with its
  holds, retention minimums, replicas and senders under one token, bound to
  the targets, their order, the reason and what each held. Confirmed, a job
  of kind `delete_batch` deletes each target in turn by an ordinary delete
  (records, grace, undo, purge on every copy), and skips, never forces, a
  target held, kept by a rule, changed since the preview, gone, or held by
  another correction, each with its reason (`ListDeleteBatchTargets`,
  `nopacs correction batch-targets`). It is followed, paused, resumed and
  canceled like other jobs (`JobService.PauseJob` and `ResumeJob`,
  `Job.paused`; `nopacs job pause|resume`); a restart goes on where it
  stopped and never deletes a target twice, two runners of one job never
  record a deleted target as skipped, and a storage that keeps failing is
  tried again after a wait that doubles from 5 seconds to 10 minutes. One
  batch runs per tenant at a time, and a masked key is refused. A delete's
  confirm token, and each batch target's check, also name the catalog's rows
  the delete takes and each series' manifest checksum, so studies of the
  same size swapped by relabels, or an instance replaced or edited, never
  pass as the data a person previewed.
- Move a study to another patient, or merge two patients
  (`CorrectionService.Move` and `Merge`; `nopacs correction move <tenant>
  <patient>/<study> --to <patient>` and `nopacs correction merge <tenant>
  <patient> --into <patient>`, each `--reason TEXT [--preview]
  [--rewrite-identity]`): a correction of kind `move` built on the relabel's
  copy, every object copied under the other patient, read back and compared by
  SHA-256 on each primary and replica in step, the move switched at once with
  a `study_moved` or `patient_merged` event, the old tree kept until the
  purge; a merge hides the emptied patient and holds its label until it ends,
  and a lookup by old labels answers RELABELED. Its preview's token binds the
  rows and manifests that move and the destination; refused are a study label
  the destination holds, a hold on either patient, a correction on either not
  ended, a patient's last study and a masked key. It is undone until its purge
  (refused once what moved changed), and rebuild, restore and scrub read it
  from its records. With --rewrite-identity each moved study is edited after
  the publish to carry the destination's archived Patient ID and issuer,
  decided per study and tried again each pass until done or refused for good,
  a refusal recorded on the move and shown by `correction show`. Each edit the
  rewrite makes records the move's id, so a study's edit is found directly
  however many other edits the tenant holds, and a study of more instances
  than one edit changes is rewritten a series at a time, each series its own
  edit that a restart resumes.
- Scrub jobs read every stored object back against its checksum. Rebuild
  jobs make a tenant's catalog again from its storages into a shadow
  catalog, reading each correction record as the tenant's database says it
  stands: `compare` (operator) lists the differences; `replace` (admin)
  makes the shadow the catalog in use in one transaction with a
  `catalog_rebuilt` event. From the moment a replace is queued until it
  ends, however it ends and across a restart, the tenant's receivers refuse
  new files as a temporary failure (association rejected as transient,
  STOW-RS 503 with Retry-After); before it builds, the tenant's receptions
  and correction requests in flight end and corrections left half done are
  rolled back. While any rebuild is queued or running, corrections and every
  step of a purge are refused.
- Backup and restore of an installation (`nopacs-server backup
  create|restore|verify`, `.nopacs` files in a chunked AES-256-GCM format),
  and the hand-off of a tenant to another installation (`nopacs tenant
  export|reclaim`, `nopacs-server tenant import`, `.nopacs-tenant` files),
  with storages fenced when another installation owns them. A tenant's export
  carries its audit log's last checkpoint, signed, and the installation's
  audit public keys; the export seals the tenant's whole log first. A tenant's
  export is signed by the exporting installation's newest audit key over every
  row it carries; `nopacs tenant export` prints that key's fingerprint and the
  import command carrying it as `--source-audit-key`; `nopacs-server tenant
  import` needs that key's fingerprint (`--source-audit-key`) and refuses a
  file signed by another key or changed after the export, before writing
  anything. `--unverified-source` imports without it, and the import's audit
  entry and output say so. The log is sealed again under the importing
  installation's key, behind a marker entry that records `source_verified` and
  `source_key`. A tenant moved by an export or fenced stops its DICOM and
  STOW-RS receivers within 5 seconds, freeing their ports for the installation
  that takes it over; each receiver shows down with a reason naming the move
  or the fence, and a reclaim starts them again. A tenant import drops the
  tenant's values of settings an installation decides (receiver ports, quotas,
  the pixel limit, destinations) and of settings its version does not know,
  and names each one in its output and its audit entry; its refusals name the
  import, the export and its transfer key. Removing a tenant drops the
  master's anchor of its log. Each series' manifest is sealed with an HMAC
  under a key of its tenant's own, derived from the tenant's UID key, so it
  verifies on any installation that holds the tenant (after an export and
  import as after a restore) and for no other tenant; a rebuild or restore
  leaves out, and counts, a series whose manifest is not sealed or was changed
  since. The seal covers the series' metadata file too: every writer of that
  file (a reception, a correction, the passes that fill frame tables and
  catalog values) seals the manifest again beside it, and a rebuild or restore
  leaves out, naming the file, a series whose metadata file was changed on the
  storage. A correction writes a series' manifest from the catalog, so a
  manifest changed on the storage is never sealed as the archive's. A
  correction or a reception never merges a series' metadata file that neither
  the catalog's digest nor the manifest's seal vouches for: the correction is
  refused, and the reception's files are held as storage_refused
  (wrong_answer), so an edit made on the storage is never sealed as the
  archive's own. A relabel copies the series from the catalog and checks both
  files before sealing them under the new labels. The frame-table pass seals a
  manifest again only beside the exact bytes it merged, and only when the
  catalog names that manifest. A tenant import writes every hold record on the
  tenant's storages again under the importing installation's key, as it does
  correction records, so a later rebuild or restore there keeps each hold. A
  restore or a reconcile that stops after reading the backup says that it did
  not finish and what it had done, never that the installation was restored;
  the tenant it stopped on says it stopped and is not reconciled, naming only
  the owner records already taken.

#### API, command line and clients

- The program's job screen explains files a still-undoable correction held
  back from a re-run, and opens the tenant's corrections to purge it. A
  paused job says what the caller may do next (resume where allowed,
  cancel). The command each screen shows wraps onto the next lines instead
  of being cut at the terminal width, so a long command can be read and
  copied whole. A profile edited in `$EDITOR` is removed from the temporary
  directory if the program is ended by a signal, and a directory left by an
  earlier killed run is removed at the next start.
- The interactive program has a guided Naming form on every receiver: start
  from a preset, add extractors with the attribute picker, edit the three
  templates with their placeholders listed, see a live preview, and have a
  refused rule shown with the server's fix under the field it belongs to; it
  saves after a validate-only check. Study and series lists show visit and
  run numbers, and one patient's studies can be ordered by visit.
- The interactive program opens on a Connect to a server screen when no
  server is known: it checks the key with the server before saving a
  context, offers the local socket when one is found, and can write a
  pasted key only into a new private file. The Contexts screen adds and
  removes contexts (removing never touches the key file). A new key's secret
  can be saved to a new private file from its screen, and a key's holder can
  renew their own key from the program, which replaces the key file in use
  whole through a rename. The program checks a downloaded bag against a
  tenant and takes back a handed-off tenant; handing a tenant off stays a
  command and the program says why.
- The interactive program's home screen (when the terminal is tall enough)
  and `nopacs-server serve` (when standard error is a terminal) draw the
  name NOPACS in big block letters; the server writes its version and
  addresses under them. The letters read without color, and nothing extra
  is printed when standard error is not a terminal. The NP mark is the
  icon of the project and of the documentation site.
- `nopacs upload <tenant> PATH...` sends DICOM files from this computer
  through the tenant's STOW-RS receiver that lists the key (PS3.18 10.5):
  a scan of headers only groups the files by study and leaves out each
  other file with its reason (`--dry-run` stops there), the studies are
  sent in bounded requests two at a time, a busy server's Retry-After is
  waited out and a lost connection sent again, the receptions are
  followed until they end, and the report says what became of every file
  (archived, duplicate, held in quarantine with its next step, refused
  with its Failure Reason, not confirmed, not sent), as text, `--json` or
  a new private `--report FILE`. Patient names and ids are never shown.
  Exit 0 when everything was archived or a duplicate, 1 when something
  needs a person, 3 without a usable key, 4 without a receiver for the
  key, 5 when the report file exists. The interactive program does the
  same under "upload files", with a live screen per study and a review
  that opens a held file, the study or the reception; "recent uploads"
  lists the STOW-RS receptions. `nopacs mcp` offers no upload. When the
  server's storage or incoming area is below its free-space reserve, the
  upload stops at once, saying to free space or raise the reserve, instead
  of waiting out the 503s; it still follows the studies stored before the
  stop. The
  follow takes only its own key's receptions, one still open from an
  earlier run included; a file a cut or busy request never reached is sent
  again, a request the server finds too large (413) is split, Retry-After
  is waited out up to two minutes a wait and 30 waits a request, a refused
  key ends every wait at once, the follow finds its own receptions however
  many the receiver holds, and a disabled receiver is refused before
  anything is sent (exit 5). The report reaches standard output before the
  `--report` file, so a file that cannot be written loses nothing (exit 1).
- Events: `reception_progress` tells a reception's counts while it
  receives or archives (files received, archived, duplicate and quarantined,
  with bytes, and its step), at most once every 5 seconds per reception and
  none when the counts did not change. It is written with the batch or
  series commit that moved them, so it adds no database write per file.
  `nopacs tenant watch` prints it as one line, such as `reception rc-1
  scanner1 #1: 812 received, 790 archived, 2 quarantined (receiving)`, and
  `--type reception-progress` follows it alone. A webhook is sent it only
  when it names the type; one that names no type delivers every other type.
- A STOW-RS reception records the ids of the API keys whose requests
  brought its files, the 16 most recent (`Reception.key_ids`), a copy of a
  file it already holds included; `ListReceptions` filters by `key_id`, so
  a client finds its own receptions among other keys'.
- Commands with many flags (`receiver create` and `update`, `sender create`
  and `update`, `storage create` and `update`) list them under headings by
  purpose, with the flags a first receiver needs first, and the command
  reference groups them the same way. `nopacs` run with no command and no
  terminal prints the usage line and the commands by task, then exits 2.
  `nopacs sender create` needs no `--type`: `--url` makes a stow sender and
  anything else a dimse sender, and `--calling-aet` defaults to NOPACS; a
  command that mixes the two kinds is refused naming the flags. When the
  server refuses a sender, receiver or node, the command names the flags a
  person typed, not the API's field paths.
- The Python and TypeScript clients have a store helper
  (`client.store(tenant, files)`, and `store({ baseUrl, key, tenant, files })`
  on `nopacs/node`) that sends DICOM files through a tenant's STOW-RS service
  in requests bounded by file count and bytes, waits out 429 and 503 by their
  Retry-After, and answers per instance whether it was stored or refused with
  its PS3.18 Failure Reason in words. A store turned away because a disk is
  below its free-space reserve says so: the STOW-RS 503 keeps its
  Retry-After and carries a `Nopacs-Refusal-Reason` header
  (`storage_nearly_full`, `incoming_nearly_full`, `rebuilding`, `switching`,
  `over_limit`, `stopping`) and a sentence that names the gate. The helpers
  stop at once on the two nearly-full reasons with a `StorageFullError`
  (code `RESOURCE_EXHAUSTED`, with `refusal_reason`/`refusalReason`) instead
  of waiting out the 503s; other 503s are still waited out.
- `key create --out FILE` saves the new key in a new private file instead
  of printing it, and refuses a file already there before any key is made;
  `key rotate --out FILE` may name the key file the command reads, which is
  replaced only once the successor is written whole beside it. A key that
  cannot be saved is printed instead, since the server cannot show it again.
- A key file or credential file saved with a byte order mark is read as the
  text it holds: UTF-8 with a mark (Notepad), or UTF-16 (Windows PowerShell
  5.1 writes `> file` so).
- A key file, client TLS key or credential file is read only when no one but
  its owner can open it: on Unix its mode grants nothing to group or others;
  on Windows its owner is the user, SYSTEM or Administrators and its access
  list grants no one else, the rule OpenSSH for Windows applies to its keys.
  A refusal names who else may open the file and the command that removes
  them. Exports, backups and other files the programs write are private on
  Windows too, not only on Unix.
- Exit codes name the kind of failure: 0 done, 1 failed, 2 wrong usage, 3
  refused, 4 not found, 5 a precondition (a TLS trust error, a key file that
  does not match), 7 exhausted, 8 conflict (already exists, or changed
  meanwhile), 9 unavailable, 10 data loss, 11 a followed job that ended
  partial (`job watch`, `--wait`). `agent-guide` lists them. A sender test, a
  node echo, a webhook test and a storage test whose peer cannot be reached
  exit 9 and say whether the connection was refused or timed out; a peer that
  answers wrongly exits 1; one whose destination the installation's rules do
  not allow exits 5, not 9; a failed TLS handshake exits 1.
- `--exists-ok` on `tenant`, `storage`, `receiver`, `sender`, `node`,
  `webhook`, `retention rule`, `deid template`, `profile`, `route` and
  `worklist create`: one already there with every value the command sets,
  compared after the server's own normalization (defaults included; secrets
  are not compared), exits 0, one with other values exits 8 naming the flags
  that differ; `key create` has none, since each run makes a
  new secret. Only a name already taken is read back: a refusal by a setting
  or a moved tenant stays exit 5. A receiver created again without `--port`
  is told its name is taken; `worklist create` matches only steps still open
  (scheduled or in progress) of the same study, which the server filters by
  Study Instance UID; for `profile create`, another document past
  `--expect-latest` is exit 5.
- A key that is revoked, expired, already rotated or never expires is
  refused as a failed precondition (exit 5, `FAILED_PRECONDITION`) by `key
  extend`, `key rotate`, `key set` and `grant set`.
- An operation stopped by an interrupt exits 1 (failed), not the kind of the
  failure it caused, so a script does not retry what a person stopped.
- `node delete` needs `--yes` without a terminal (exit 2 otherwise, nothing
  sent); `--dry-run` says what it would remove.
- A header edit (`correction edit --set`, and the interactive program's
  edit) trims the trailing spaces of a value and keeps its leading ones,
  which are content in a text value (PS3.5 6.2).
- `--timeout` and `replica switch --drain-timeout` read lengths of time as
  every other flag does: a whole number and s, m, h, d or w.
- One grammar, `nopacs <noun> <verb>`: `replica repair|recall|switch`, `node
  query|retrieve`, `series link`, `tenant watch`, `search export`, `dataset
  download`. Flags: `--out` for every file written (download, export, route
  export, profile export), `correction relabel --label`, `catalog
  --since/--until`, `audit verify|export --from-seq/--to-seq`, `quarantine list
  --quarantine-reason/--from-receiver`. The earlier names still work, hidden.
- One reference form, one key form (`--key-id`), one scope flag, one date
  grammar and one filter vocabulary serve every command, and a mistyped
  command or flag gets a "did you mean". A receiver shows its admission rules
  one by one, and a warning comes when `--allow-aet` and `--allow-from` are
  given together. A not-found error names the value and its kind, an empty
  list says so, sizes are written in KiB, MiB and GiB, every time in words is
  the local time with its offset (`2026-11-17 15:00:05 +03:00`; `--json` keeps
  RFC 3339), and plurals are right. A profile's rule documents accept
  comments, a refused one names the valid fields, and `profile export
  --example` writes a template. `setting add` and `setting remove` change a
  list setting. `key show` lists a key's grants and networks, and `series show
  --metadata` is a table with the transfer syntax named. The global
  `--verbose` shows etags and feed places.
- A correction the de-identification check refuses is recorded as abandoned with
  the check's own sentence (the attribute and the profile's rule, never a
  value); `correction edit` shows it as a warning in the preview, stops with
  exit 5 and changes nothing. `nopacs-server init` refuses a data directory
  whose socket path is too long, as `serve` does.
- `node delete --yes` (and `--dry-run`); `node retrieve --wait
  --idempotency-key`; `job import --idempotency-key`.
- Every length of time, in flags and settings, reads one way: a whole number
  and s, m, h, d or w (weeks), such as `90d` or `2w`.
- An edit's tags and values are trimmed one way by the command line and
  the interactive program.
- `nopacs profile edit <tenant> <name>` opens the latest version in VISUAL or
  EDITOR, lists a document's problems and opens again, shows the changes line
  by line, and stores the next version on confirmation only if the version
  read is still the latest (`--yes --note` without a terminal). A document
  the server could not check is kept in a file the message names. The
  editing happens in a private directory; on SIGTERM or SIGHUP the command
  asks the editor to end before it kills it, restores the terminal, and
  removes the document and its directory (exit 143 or 129).
- Retrieval from a remote archive proposes the same 128 KiB maximum PDU
  length as sending and receiving (PS3.8 D.1).
- The contract's words are uniform: every resource takes Create, Get, List,
  Update and Delete (`CreateStorage`, `UpdateReceiver`, `DeleteSender`,
  `CreateRetentionRule`, `DeleteTenant`, `UpdatePixelTemplate`, ...); Set and
  Unset stay where a value is set (settings, grants: `SetGrant`,
  `UnsetGrant`). Every create takes `idempotency_key`: the same request with
  the same key from the same caller within 24 hours, also two sent at once, is
  answered what the first made; the key with another request is refused
  `FAILED_PRECONDITION` with the reason `IDEMPOTENCY_KEY_REUSED` (the server
  keeps a keyed digest of the request, never the request). A repeated
  CreateKey answers the key's grants. `request_id` is only the server's id.
  Every resource with an Update carries an `etag`, moved forward by every
  change even within one clock tick; an Update naming a stale one is refused
  `ABORTED` with the reason `STALE_ETAG` (exit 5). UpdatePixelTemplate answers
  the template's new etag. The command line's `create|update|delete` take
  `--idempotency-key` and `--if-match`; `add|set|remove` stay as aliases.
- `CreateKey` takes grants and makes the key with them in one transaction
  (`nopacs key create --role R [--tenant T]`, the tenant from the context
  when left out), so a key never exists without the grants asked for. A key
  carries `grants_cut`, so a list that holds only the key's first 100 grants
  says so.
- `UpdatePixelTemplate` changes a template in one step (`nopacs deid
  template update`), so a device is never unmatched in between. Station Name
  (0008,1010) is an optional template key: a template for the station wins
  over one for any station, then one for the SOP class over one for any
  class. A profile trial's answer names the template matched and the frame
  size, also for a held file; the template list says which profiles use
  templates, the tenant's base profile included.
- A held file records why it was held and its device (manufacturer, model,
  station); `ListQuarantinedFiles` filters by them (`nopacs quarantine list
  --cause --manufacturer --model --station`). A file held because a value of
  the patient was found in it (`residual_value`) keeps no device, since the
  model and station names are free text where such a value hides. A masked key
  gets no device and may not filter by one.
- A peer's URL answered shortened to its origin is marked `url_withheld`,
  and the command line and the interactive program show "(shortened)"
  beside it. A retention disposal that names a study not due under its
  rule is refused with the reason `NOT_DUE`. A validated change's audit
  entry names where the test reached (the URL's keyed digest, a host and
  port, an S3 endpoint), never a secret.
- Retention shows what a change does before it is made: `validate_only` on
  CreateRetentionRule, UpdateRetentionRule and DeleteRetentionRule (`nopacs
  retention rule add|set|remove --test-only`) answers, saving nothing, the
  studies due now and coming due in each of the next 12 months after the
  change and as the rules stand, how many the notice holds back and until
  when, and the first studies whose due time moves, computed by the same
  rules and clamp the change applies. ListDueStudies takes `due_before`
  (`retention due --before 90d|DATE|TIME`), and the retention status answers
  `next_pass_time`, when the daily pass runs next, with the tenant's rules,
  the studies due (for review and held), the active holds and the next due
  time. Dispose takes `studies`
  (`retention dispose --study PATIENT/STUDY|ID`, repeatable) to dispose
  of exactly the studies named, by labels or stable id: its preview lists
  those, its token binds them, and a study named that is not due or is
  held refuses the request; in the interactive program `x` on a due row
  disposes of that study and `X` of the rule's whole due set.
- WorklistService.CreateStep takes an `idempotency_key` (`nopacs worklist
  create --idempotency-key`), under CreateJob's rule: the same id from the
  same caller within 24 hours answers the step the first request made, so a
  system that retries makes no second step.
- Where an instance id or storage key is left empty for a masked key (job
  failures, scrub findings, storage samples, correction and delete-batch
  targets), the message says so with `withheld`, and a correction whose held
  values are filtered with `holds_withheld`; ResolveInstances keeps
  answering such an instance as unknown, with no mark, since a mark would
  tell whether the UID is held.
- Adds and changes of storages, senders, nodes, webhooks and receivers take
  `validate_only` (AIP-163): the server makes every check the change makes
  (the store's own, run in its transaction and undone), then tests the
  connection and answers each step, saving nothing: a storage's write,
  read, compare and remove on the configuration given; a sender's DICOM
  echo or STOW-RS search of its studies; a node's echo and, for a DICOM
  peer, a C-FIND for one study that asks for nothing naming a patient; a
  webhook's test delivery; a receiver's port, TLS files and profile,
  checked without listening. An audit entry records the test. `storage
  add|set`, `sender add|set`, `node create|update`, `webhook create|update`
  and `receiver add|set` take `--test-only`, which exits 1 when a step
  fails; the MCP tools run such a call at once. A change to a webhook is
  tested with that webhook's own secret.
- `TryProfile` takes candidate pixel templates (`pixel_templates`), used in
  place of the tenant's for the trial; a trial's pixels answer the template
  the image matched and its rows and columns. `nopacs profile try
  --template-file` sends candidates. `ListPixelTemplates` answers where
  templates are in force (`used_by`): each profile version a receiver runs,
  directly or through a route, that fills by template, with its receivers.
- Stable ids: every patient, study and series has an id (`pat_`, `stu_` or
  `ser_` and 16 random characters of a-z and 2-7), given when it is first
  cataloged, unique in the tenant and never made from a label, a UID or a
  value of the files, so every key sees it, masked keys included. A relabel,
  a move and an edit keep it (a moved study or series keeps its own and takes
  the other patient's as its `patient_id`); a merge keeps the surviving
  patient's, and the merged patient's id answers NOT_FOUND with a message
  starting "MERGED:" and ErrorInfo `into_id` (the surviving patient's id) and
  `correction`, to anyone who may read the tenant, until an undo gives it
  back; a delete hides it and an undo brings it back. Each series' metadata
  file holds its id and its study's and patient's, so a rebuild from the
  storage gives every row its id again; a commit whose ids are not the rows'
  is refused and its metadata written again, so the file never names an id
  the catalog lacks. The ids are answered beside the labels by the catalog,
  search, export (`patient_id`, `study_id`, `series_id` columns), ReadFiles'
  series markers, events and webhooks (`patient_id`, `study_id`, `series_id`;
  a move's `from_patient_id` and `to_patient_id`), and a FHIR ImagingStudy
  carries the study's as an identifier of system
  `urn:nopacs:<tenant>:study-id`, which its conditional update names in
  place of the label. Every request that names a row takes its labels or its
  id (`id`, `patient_id`, `study_id`, `to_patient_id`, `into_patient_id`),
  never both; the command line takes an id wherever it takes
  `<patient>/<study>/<series>` and shows the ids in `show` and `--json`, the
  interactive program on its detail panels, and the assistant's tools answer
  and take them. An old label still gives a reader no pointer to the new
  one; the id is how a platform follows data through corrections. A correction
  records its target's ids, and a move its destination's, when it is
  prepared: its events (publish, undo and purge) name the rows by them
  whatever the labels are when each is written, and a delete, relabel,
  edit, move or merge asked for by an id is refused unless the rows at its
  labels still hold that id. A reception's events name the study found by
  the Study Instance UID of their own files, and the live patient alone
  until that study is made; no event names a row a delete hid or a merge
  absorbed. A label never has the shape of an id (pat_, stu_ or ser_ and 16
  of a-z and 2-7): a naming rule, a relabel or an import that would make one
  is refused as invalid, so the command line reads such a text as an id
  without doubt.
- The API contract `nopacs.v1` in `api/proto/nopacs/v1`, served over gRPC,
  gRPC-web and Connect, every reply carrying a `Nopacs-Request-Id` header.
  Every method of the contract is served (`api/not-served.txt` lists none).
- The command line `nopacs` for every service, with `--json` output and named
  client contexts, and an interactive program (`nopacs` with no arguments).
  `whoami` shows the server's version and commit, and warns on one line of
  standard error when the server's version differs from the program's (a
  different major or minor release, or any difference between development
  builds). A context's default tenant stands in for the tenant of every
  command that takes it as its first argument or as an optional `--tenant`,
  and says which tenant it used; a command that removes something or changes
  archived data always needs the tenant named. `nopacs context add
  --key-stdin` reads the key from a pipe or, on a terminal, from a prompt
  that shows nothing. It keeps the key in `NAME.key` (mode 0600) beside the
  contexts file, refuses an existing file without `--replace`, and removes
  the staged key if the command is interrupted or the context cannot be
  saved. `nopacs context list --check`
  asks every context's server who its key is, in parallel, and shows whether
  it answered, the key, its grants and the server's version, exiting 1 when
  any context does not answer.
- `nopacs job scrub`, `job rebuild` (`--mode compare|replace`; a replace needs
  `--yes` and says what it does), `job findings` and `job finding` make and
  read scrub and rebuild jobs; `job show`, `list` and `watch` follow them in
  their own words (read good / with a finding; cataloged / left out).
- Generated clients for Python (`nopacs`, `clients/python`) and TypeScript
  (`nopacs`, `clients/typescript`), tested against a real server; their one
  error type carries the reason, metadata and retry delay of the answer's
  error details.
- Documentation regrouped by what a reader comes to do (start, concepts,
  operate, use, api, reference, develop); the reference pages for settings,
  commands, errors, events, metrics and environment variables are generated
  from the code (`make docs`) and checked (`make check-docs`), and every
  link and anchor is checked (`make check-doc-links`). An API reference of
  every service and method, with its path, streaming and the role it needs,
  is generated from the contract the same way. A page for each role says what
  a key lets a person do, with the commands, and a guide sets up `nopacs` on
  another machine with a key and a context; a page, "Connect to an archive
  someone runs for you", does the same for a person who is handed a key; an
  opening page says why the archive exists and what platforms are built on
  it, and a tour of the source and how to contribute is added.
- A documentation site built from the guides and the conformance statement
  (`make site`), with a path for people who use the archive, deploy it,
  administer it, and want to understand it in depth, and with search; it is
  published to GitHub Pages at <https://nopacs.shadid.dev/>. Its screenshots
  of the interactive program are made by script from a real server on
  synthetic data (`make docs-screens`), and `make check-docs-screens` fails
  when a screen no longer shows the words its picture does; command
  transcripts of the API (curl, grpcurl, the Python and TypeScript clients)
  are made the same way. An address the site does not have answers a page that
  leads back to its main parts. Each page carries a summary of at most 160
  characters for search engines (the build fails without one), a link preview
  picture and structured data (schema.org TechArticle and BreadcrumbList);
  `llms.txt` and `llms-full.txt` give language models the pages with absolute
  links, and `make site-check` proves each link names a page of the built
  site.
- A server removes what a crash left in a storage once, at its first open of
  the storage, whoever opens it; every later store of the same storage (a
  pipeline reopened, a tenant's corrections, an owner record, a storage test)
  opens beside it, so it never removes another write's temporary file. A
  directory is known by its identity, not the spelling of its root; an S3
  sweep of old uploads that was refused, cut short or left an abort failed
  runs again at the next open.
- A DICOMweb answer that fails within its first 64 KiB (a series' metadata
  file missing from its storage, an instance's file short or changed) is
  answered with its error status (500 data_loss) instead of a connection
  closed with no answer; one cut after it began ends short; the server logs
  the request with the failure's code and cause, never "ok" (the plain
  download too).
- A restore reads each verified correction record by the rule a rebuild
  reads a record with no row by: a delete abandoned or undone after the
  backup shows its data (one the backup holds committed but undone since is
  undone); a delete committed, purged or still prepared stays hidden and
  unresolved, an undo after the restore shows its data again, and its purge
  removes all of it; a correction the backup holds prepared is moved to the
  state its record says, and a replace published since gets what its publish
  writes, so it keeps its new revision and its purge removes the old one.
- After a restore every delete the backup holds committed is unresolved and
  none is purged until an admin undoes or purges it (`nopacs correction undo`
  / `purge`): an undo whose record was not rewritten cannot be told apart,
  and a purge cannot be undone; the report counts them.
- A test build of the server (build tag `interrupt`) stops at a named durable
  step of a correction or a rebuild; `make prove-interrupt` kills the real
  server at every step and checks reads, the catalog, the storage, a restore
  and a send from outside.
- A backup of the running installation over the API
  (`BackupService/CreateBackup`, installation admin; `nopacs backup create
  --out FILE [--json]`): the same file as `nopacs-server backup create`, read
  database by database in read transactions that hold no writer or event
  back, encrypted by the server, streamed in chunks of at most 1 MiB, one
  backup or export at a time, the audit's sealing pass paused meanwhile,
  bounded as a whole by the setting `backup.max-duration` (6h by default, 1m
  to 7d), audited before the first read and when it ends.
- S3 storages keep `purge_versions`: CreateStorage, GetStorage, ListStorages and
  UpdateStorage carry it (absent means true), `nopacs storage add|set
  --purge-versions=false` sets it, and a purge on a versioned bucket then
  leaves older versions and reports them hidden instead of deleting them. Every
  write of a storage's owner record (a switch, a restore, an import, a
  reconcile, an export's or a reclaim's advance) is held to the version it
  read, so two installations taking one storage at once cannot both succeed:
  the later is refused, naming the first. A directory storage does this by a
  lock among the processes of one host; an S3 storage by If-Match and
  If-None-Match, which the server must enforce (checked once per opening with
  a probe object; a server that does not is refused ownership with a message
  saying so). An owner record too large to be one fences the tenant like one
  that does not decode. A scrub counts the correction records with no row,
  those that do not verify, and the storages it could not list once per
  look, so a listing unit worked again counts them once. A unit of work given
  back without spending an attempt raises its allowance by one only up to
  100,000. A
  version a storage keeps under a legal hold, with no end to the retention
  stated, is asked again by each purge pass, no more often than once an hour,
  and removed once the hold is lifted. An
  object a store answers `InvalidObjectState` (an archive storage class)
  reads as unavailable `NOT_ONLINE`, never as refused credentials, and a
  scrub tallies it `unreadable|not_online` once and moves on.
- A key's reads of a tenant handed to another installation (moved or fenced)
  are served (catalog, metadata, downloads, DICOMweb, ReadFiles): the tenant's
  network rule was read as if for a change, so every keyed request answered
  500; the rule still applies, and a change is refused FAILED_PRECONDITION with
  TENANT_MOVED or TENANT_FENCED. An installation setting whose check visits
  every tenant is checked against such a tenant like a ready one, not refused
  outright.
- A patient, study or series asked for by a label a committed relabel moved
  answers NOT_FOUND with a message starting "RELABELED:" that names the relabel
  and the labels the data has now, to callers with operator or more on the
  tenant (who may read corrections); a reader gets the same not found as for a
  label never used, so a relabel made to remove an identifying label stays
  done.
- A restore, an import or a rebuild that replaces the catalog begins a new
  event history for clients: a cursor of the old history (or one past the
  newest event) is refused OUT_OF_RANGE with a message beginning
  EVENT_HISTORY_CHANGED, the new history's first event is catalog_rebuilt and
  no event of the old history is served in it; GetStatus carries the history id
  (event_history) and every keep-alive carries it with each cursor it names; an
  expired cursor's message begins CURSOR_EXPIRED; cursors made before this
  version are refused once as of another history.
- The restore and import reports name, by file name only, each TLS file a
  receiver or sender names that the data directory lacks (a backup holds
  none), under "external credentials to re-enter", one that cannot be looked
  at as not checked, never failing the restore; and they say the network
  listener's certificate and key are not in a backup.
- Outside proofs of the archive kept whole (`make prove-whole`): purge
  dispositions on versioned and object-locked buckets, a restore onto a fresh
  host with its recovery time, the event history after a restore, one writer
  per storage across a move, sends meeting corrections, ResolveInstances and
  old labels, references after corrections, provenance of received bytes,
  what a client sees of a damaged instance, objects not online and the purge
  clock.
- A fenced tenant serves no data. After a hand-off the old installation kept
  serving its catalog, downloads, DICOMweb and ReadFiles from what it held at
  the export, including patients the new owner had since deleted, whose files
  stay on the shared storage until that purge. Every read of a fenced tenant
  is refused FAILED_PRECONDITION with a message beginning TENANT_FENCED that
  names the installation owning the storage; only its state and reason stay
  visible. A moved tenant serves reads while its storages' owner records still
  name this installation; after an import the next owner-record check (within
  30 seconds, or at start) fences it.
- `nopacs-server backup restore --reconcile-only` reconciles an installation
  whose databases the site brought back by its own means (a Postgres
  point-in-time recovery, a copy of the SQLite files, a volume snapshot), in
  place, through the restore's own reconcile: every key suspended, each
  tenant's correction records newer than its rows applied, its catalog rebuilt
  from the storages under a new event history; a held quarantined file whose
  bytes are still in incoming stays held. It refuses a data directory a server
  holds, an empty database, another baseline and a master of another
  installation, each before anything is written; interrupted, it is run again.
- A restore and a reconcile read every storage's owner record before writing
  anything: a tenant handed to another installation is left fenced, serving no
  data, and the others are restored or reconciled; any other refusal stops the
  run before any key is suspended or storage taken; `--take-over` is offered
  for another installation's record only when its claim is known to be stale.
  A patient's delete brought back from its record holds data arriving under
  every label the patient had before a relabel made before the delete. A
  rebuild job a server had not ended no longer blocks a restore, a reconcile or
  an import: it is canceled and its shadow removed. `serve`, `backup create` and
  `tenant import` check the restore and reconcile markers again under the lock.
- `nopacs-server backup restore` restores onto copies of the storages:
  `--directory-root NAME=PATH`, `--s3-endpoint URL=URL` and `--s3-bucket
  TENANT/STORAGE=BUCKET` (each repeatable) are checked against the backup
  before anything is written, refusing a name it does not hold, and written
  into the restored databases before any owner record or storage is read, so a
  test restore on a machine that reaches the live storages leaves them and the
  live installation as they were; the report and the restore's audit entry
  name each. `--reconcile-only` takes `--directory-root`. A restore onto
  copies must cover every storage with a move or name it with `--leave-storage
  TENANT/STORAGE`; endpoint and bucket moves reach every S3 storage row and
  store the endpoint normalized. After each tenant's catalog is rebuilt, every
  primary copy it names is asked for by its size on the storage its reads go
  to, as a scrub job: the report names objects missing, at another size, not
  answered by their storage, and instances it did not reach, says "all" only
  when it reached every one, and records each as a scrub finding that marks
  its instance; the command then exits non-zero with the installation
  restored. A scrub of every storage, which also reads the replicas and the
  bytes, is queued after it. `--skip-object-check` leaves the check out.
  `--dry-run` reads the backup with the key file and writes nothing. For each
  tenant and storage it prints the place the restore would read (with the
  backup's place when a copy is named), whether that place answers, the owner
  record found there, and what the restore would do: take it over at a named
  generation, leave it with the tenant fenced, or refuse, and why. It checks
  the file, the flags and the storages, with the restore's refusals and exit
  status for those. It does not open the databases the restore would load and
  takes no lock, so it cannot meet a Postgres master that is not empty or
  does not answer, a data directory locked by another process, a tenant
  database that does not open, or a setting the master refuses. It reads
  storage rows as the backup holds them, before the restore migrates them.
  A server fences a tenant whose storage holds an owner record this tenant's
  database does not account for, with a reason naming the storage, both
  generations and what to do: a missing record where one was written, a
  record behind the database, or a record at the same generation written at
  another time than the database recorded. A record one generation behind is
  accepted only while the database marks that generation's write pending,
  the state an export, a reclaim or a storage switch leaves when stopped
  between its database write and its record write; the next attempt writes
  that same generation, not one past it. A storage switch refuses a replica
  place that holds no record where the tenant recorded one. A restored
  installation that later reaches an original storage is fenced there and
  writes nothing to it. The fence check reads again, re-listing the
  storages, before it fences, so a concurrent advance or storage switch does
  not fence by mistake.
- Proof tools for archive tiers, replicas and retention: an archive-tier S3
  proxy (`scripts/prove/s3_stub.py`), a comparison of two storage trees
  (`tree_compare.py`), and a test-only clock (`internal/clock`, build tag
  `clock`) with its offset helper (`clock_offset.py`).
- The storage port tells whether an object reads at once (online, archived,
  restoring, with a recalled copy's expiry), recalls one from a cold S3 class
  (asked once, and only when the object is cold), gives the store's own SHA-256
  of an object and says when a put was confirmed by the store itself, both only
  on a server shown at open to refuse a wrong checksum, puts bytes only when
  they are the size and SHA-256 expected, and reports an S3 bucket's default
  encryption.
- The tenant database keeps replica storages (at most two per primary, named
  with `replica_of`) and each replica's state per series, keyed by Series
  Instance UID, with the queue of copies written in the same transaction that
  publishes, corrects, purges or restores a series; one shared recall per
  archive-tier object; the record of a primary's repair from a replica; and
  the switch that swaps a primary's and a replica's places in one transaction,
  refusing while a correction or a rebuild is open and taking each moved S3
  secret sealed again for its new name. Storages gain a tier, recall days and
  speed, a directory's declared encryption at rest and a switch generation.
  Both database drivers.
- The replicator copies each queued series of a primary to its replicas: every
  object the committed manifest names is streamed through a put checked
  against its SHA-256 and read back when the replica cannot confirm it; an
  object already there counts only when the replica's own verified manifest
  lists it; the sidecar and the manifest go last and are checked again on the
  primary; the lease is renewed on a timer and a lost lease writes nothing;
  a series is recorded in step only at the manifest it copied.
- The tenant database keeps retention rules and each study's keep and due
  times, stored and indexed, clamped by `retention.shorten-notice`, on a clock
  that pauses on a forward jump until an admin confirms it (a step back only
  delays); holds that refuse deletes, stop purges (a relabel's too) and are
  owed as records on every storage their target reaches; and dispose jobs that
  delete due studies through the ordinary delete. A rule change and a commit
  are ordered, so a keep is never lost; a delete a rule keeps needs
  `override_retention` with its own reason.
- Reads of archived instances (downloads, ReadFiles, DICOMweb with frames and
  metadata, senders, de-identification jobs) turn, before their first byte, to
  a replica in step for the series when the primary's object is missing,
  marked damaged, not online, or its storage does not answer; the replica's
  bytes are checked against the catalog as the primary's are, and wrong or
  missing instance bytes are recorded as that replica's damage while the
  revision is still the catalog's. A primary's instance bytes that a read
  finds short, long or of another SHA-256 are read once more whole against the
  catalog's row, and when that read differs too they are recorded as the same
  finding a scrub makes (job `read`) and the instance is marked, so a replica
  serves and a repair can mend it before the next scrub; a read that only
  ended early, or a client that left, records nothing, and a damaged object
  read often is recorded once. That second read runs apart from the answer,
  which fails at once, at most two at a time in a server and none once it
  stops; one that began before a repair or a scrub cleared the object's
  finding records nothing. A range covering the whole instance is checked like
  a whole answer. The audit detail `served_by`, the metrics
  `nopacs_reads_served_by_replica_total` and
  `nopacs_replica_read_mismatches_total`, and a warning at most once a minute
  per storage say a read turned.
- The recall worker asks an archive-tier store once to bring a cold object
  back, polls until it reads, and records the answer in the tenant's shared
  recall row (online until a time, or failed with a fixed reason, never the
  store's text).
- `nopacs replica backfill` (ReplicaService.BackfillReplica) queues a
  replicate job that copies to a replica every object of its primary it does
  not hold verified, never one a purging delete withdraws; the job counts the
  series its backfill owes, ends done once each is in step, says "replica not
  answering" while copies to the replica fail, and is answered again to a
  repeated call. Attaching a replica makes the same job for what the primary
  held. `nopacs replica recall` (ReplicaService.Recall) brings a patient's,
  study's or series' objects back from archive-tier storages after a preview
  and its confirm token, joining recalls already asked for and asking nothing
  twice; days above a storage's own need an admin. `nopacs replica verify`
  (ReplicaService.VerifySample) lists a random sample of a storage's objects
  (key, size, SHA-256), repeatable with a seed, for checks with tools outside
  the server.
- The storage switch runs a primary's move onto its replica on the server's
  own goroutine: a preview names its blockers (a clean scrub of the replica
  and an empty compare from it, each the newest of its kind) and gives a
  confirm token bound to the tenant, both storages and the generation; once
  accepted it pauses every archive step and sidecar rewrite on the primary at
  one gate (UNAVAILABLE `STORAGE_SWITCHING`, reads go on), waits for writers in
  flight, drains until every series is in step, takes the owner record, seals
  moved S3 secrets again for their new names and swaps both places in one
  transaction; a restart refuses an accepted switch and finishes a swapped one.
 
- Corrections reach every replica: a correction's record goes on each replica
  (owed and retried when one does not answer, and owed to a replica attached
  later); the purge removes each object from the primary and every replica,
  records one disposition per storage and switch generation, checks every
  removed key absent on every copy before it says purged, and stays purging
  while a copy does not answer or is owed its record; a purge and a switch
  exclude each other, and no replica is attached while its primary's purge
  runs; a relabel copies to replicas in step before its publish; detaching
  with `abandon_purges` records the replica's objects unknown; the delete
  preview lists replicas.
- Scrubs read replicas like primaries: a replica's damage is recorded on the
  replica, never on the instance, and findings a switch moved there clear
  once it reads good; a replica that fails reads is passed over for that run
  while its primary is still checked; objects no manifest names are recorded
  as strays, never removed; an archive-tier storage is checked by presence
  (sizes and the store's own SHA-256) with no recall; requests to scrub one
  instance are deduplicated, bounded and rate-limited, and a request that
  cannot be read never holds a scrub back; coverage counts only series read
  whole.
- The repair job puts objects a scrub found missing or damaged back on a
  primary from a replica in step: each replica object is read whole and
  checked against the catalog's size and SHA-256, the damaged state is
  recorded before the put, the put goes through the storage's write gate and
  is read back, and the finding is cleared with an audit entry. While it runs
  a repair holds the object's series, so a correction or a reception's commit
  to that series is refused as retryable, and the repair is refused while a
  correction of the series or a switch is under way; if the catalog changed by
  the end, the finding stays open. One repair per storage at a time, with
  counts, tallies and cancel like other jobs.
- A scrub of a replica reads its primary's series on the replica; a scrub can
  name one series, and a read that finds an instance's bytes wrong makes a scrub
  of that series without moving the storage's scheduled scrub; when each series
  was last read whole on each storage is kept for coverage; damage a scrub
  finds on a replica is listed among the scrub findings, naming its primary,
  and cleared with it.
- Each series' metadata file keeps its SHA-256 beside the manifest's: replicas
  copy the file against it, scrubs and reads served by a replica check it,
  the pass that adds frame tables records the file it rewrites (a record
  lost is recovered on the next pass), and a delete's purge leaves the file
  unchecked rather than wrongly checked.
- A rebuild hides what a correction withdrew by the tenant's own rows as well
  as by the correction records on the storages, each storage by the rows
  whose series it holds: a record that was removed, or never written, cannot
  bring a deleted series back, and a replayed old record cannot change what its
  row says. A relabel or move whose request was cut after its prepare is
  taken up by the running server's pass, in the background, as a start
  would, instead of staying prepared until the next restart.
- A rebuild compare can read one named storage, a replica among them, alone,
  against that storage's primary only. Receivers refuse new associations
  with `storage_switching` while their storage switches, each counted.
- The server runs each tenant's replicator, recall worker, repair jobs (by
  hand, or automatically with `replica.repair = auto`), storage switches and
  retention: the clock checked hourly, due studies disposed of daily through
  the ordinary delete, a failed pass tried again the next hour. Every write of
  this background work asks whether the tenant may still write, and an
  export's or rebuild's drain stops it first. A storage switch pauses every
  write to the primary: receptions, purges and repairs, each entering the
  gate before it opens the storage. New settings: `replica.repair`,
  `replica.repair-lease`, `retention.shorten-notice`,
  `retention.max-clock-step`, `retention.max-per-pass`, `quarantine.warn-age`,
  `quarantine.warn-bytes`.
- The API serves replicas (list, attach, detach, repair, switch with its
  preview and token) and retention (rules, due studies, disposal with a
  server-keyed token bound to its rule, clock confirmation that names the
  tenants it left paused, hold reads); storages take a replica, the archive
  tier, recall settings and a directory's declared encryption; storage status
  shows tier, replica, switching, encryption at rest and scrub coverage;
  corrections show their dispositions on every copy. Every error the API
  answers carries a google.rpc.ErrorInfo (domain `nopacs`): the contract's
  reason with its metadata where a case names one (`TENANT_MOVED`, `HELD`,
  `NOT_ONLINE` with `recall_state`, `RELABELED` with the new labels, ...),
  else the code's general reason (`NOT_FOUND`, `UNAVAILABLE`, ...), in every
  protocol and in plain HTTP answers, with RetryInfo where a retry is meant
  (`STORAGE_SWITCHING`, `NOT_ONLINE` while a recall runs).
- A tenant's admin sets, changes and removes reader, writer and operator
  grants on its tenant and lists its keys; never an admin's grant (the
  tenant's or the installation's), never its own; the bounds are checked in
  the master's transaction. `override_retention` is taken only from an
  installation admin or the local operator, checked again when the delete
  commits.
- The command line gains `replica` (with `repair`, `recall` and `switch`),
  `retention` (rules, due studies, disposal, clock), `hold` and `storage
  status`; storages take tier, recall and declared-encryption flags; a delete
  takes a retention override; `key list --tenant` serves a tenant's admin;
  errors show the server's reason and when to try again, and with `--json` are
  one JSON object on standard error with the reason, its metadata and the
  retry delay. The interactive program builds its menu and a tenant's keys
  from the caller's grants and gains screens for replicas, repair, switch,
  retention, holds, corrections, scrub findings, profiles, routes and the
  audit seal's verification, each destructive step confirmed by typing its
  target.
- The interactive program gains screens for header edits, batch deletes (marked
  rows, typed targets or a filter, with pause and resume), routing rule sets
  (view, activate, explain, dry run, hits), quotas, moves and merges, transfers,
  a sender's allow-identified mark, and replica recall and sample checks; each
  offered only to keys whose grants allow it, masked keys included, with values
  hidden by default.
- The interactive program also has the tenant's de-identification screens:
  the coverage report with a refresh, the pixel templates (added from a JSON or
  CSV file, removed after asking), a profile opens on its versions, each
  with its note, who made it and where it is in force, a version on what it
  does in plain words, its bases, its own rules and the record its files carry,
  and on a receiver's effective profile; a new version is made in a rules
  editor (the element picked from the data dictionary, the action and its value,
  a condition, the bases and options) or in `$VISUAL`/`$EDITOR`, each change
  checked by the server, and stored only after the comparison and a note,
  refused when another version was made meanwhile; a trial on a file here, a
  held file or an archived instance shows each element before and after, the
  verdict and what the version before did on the same files, with values only
  when asked for (audited, refused to a masked key); a receiver's trial, the
  comparison of any two versions, putting a version in force on a receiver
  (tested first), and the re-run of a version over archived data (a preview
  first);
  a header search with its attributes, level, count, facet and paging; making
  a rule set version from a file and forcing an activation with a reason; the
  tier and recall settings of a replica attach; the retention clock of every
  tenant with one confirmation for all paused; and a contexts screen that
  switches to another saved context without leaving the program, with the
  server's version in the header and a warning when it differs from the
  program's. A file path given for a rule set, a pixel template or a trial
  must name a regular file.
- The interactive program opens on a home screen: the name in large block
  letters above a card with the server, its version, who is connected and what
  that caller may do, then what each tenant holds with its receivers and files
  waiting for a decision. Every screen shows its path, the `nopacs` command
  that does the same, and key hints that fit the width; `?` explains the
  feature (what it is, each key with what it changes and whether it asks
  first, the commands and the docs page). The tenant's screen and the home
  screen are worked by the arrows and enter alone: up and down choose, left
  and right move between the groups of places, and no letter opens a place.
  Every screen is worked the same way: a detail screen's actions are an arrow
  list, and a list's actions are in the menu tab opens. Only the letters that
  mean the same everywhere (a add, e change, d remove, t test, u undo) and
  space for marking work as shortcuts; no other letter opens a screen. The
  backup is an item of the home menu. Every time on a screen is written as
  date, time to the second and offset from UTC in the local zone, as on the
  command line. Screens about things that change by themselves refresh from
  the event stream or a timer (`● live`, `ctrl+p` pauses) and keep the
  selected row. Every state has a colored dot with its word beside it. Tables
  run to the footer with the row's position and the same paging keys
  everywhere. A tenant is browsed as patients, studies, series and instances;
  a search is built condition by condition and read back in words; keys show
  their roles and expiry as a date and how far off, with renew and extend; a
  tenant has a DICOM nodes screen (receivers and senders together, with test,
  switch on or off and a guided add) and its settings in areas with each
  value's source and meaning; the quarantine, receiver and sender screens say
  why and what to do. A tenant and its status are shown as panels (what it
  holds, its space as bars against capacity or quota, its DICOM nodes, what
  waits for a decision), and the selected row of every list as a small card of
  labels and values. The audit log opens on changes and refusals, each said in
  plain words with who made it, and `s` steps to everything or refusals only;
  an entry is shown as panels (what happened, outcome, who, where, details)
  with keys to its key, its tenant, and the other entries of its request or
  key. Every detail screen is drawn as grouped panels (two side by side on a
  wide terminal) with state dots and their words, bars with their numbers,
  dates and lengths of time in words, defaults said in words, and the screen's
  keys grouped under the panels. The program adds a receiver of any type and
  changes or removes one, choosing its storage and profile version from what
  the tenant has; sends a patient, study, series or the marked rows to a
  sender and follows the job live; has a webhooks screen (make, test, pause or
  resume, rotate, skip, delete); releases a held file to a chosen storage,
  profile version or receiver, shows its header, tries a profile on it or
  replaces with it; retries or discards a failed reception and shows how a
  study arrived; makes keys with networks, a client certificate or a mask,
  edits key rules and reinstates suspended keys; creates tenants, adds, tests
  and removes storages, and checks and creates profile versions. A node's
  receptions and jobs are filtered by the server, and live lists stop polling
  while their event stream is open. It also tries a profile on a receiver,
  adds DICOMweb senders and edits senders, lets a purged delete's values
  arrive again, exports an audit log to a private file and shows the audit
  public keys, backfills a search attribute, starts import jobs with their
  files and units, feeds marked catalog rows to send, download, transfer, hold
  and batch delete, checks the seal page by page with a stop, and offers
  several-value choices for forwarding, DICOMweb keys and webhook event types.
  It shows a DICOM receiver's Query/Retrieve service and the callers it
  refused, and edits the service (callers by address range or client
  certificate, C-MOVE destinations among the tenant's DICOM senders, TLS
  only). A batch that stops part way says what was done and is not armed
  again; an audit export never replaces a file; a held file's header is shown
  without values unless they are asked for (audited). It manages the nodes a
  tenant queries and pulls studies from (add, change, remove, try), asks a
  node which studies it holds (its original values shown on screen only, never
  kept), pulls marked studies in as a job, and follows each retrieve job's
  report study by study. It schedules a tenant's worklist (steps without their
  values, counts and a status filter, a step made or replaced from DICOM JSON,
  cancel, and an operator's view of a step's values behind a warning), sets a
  DICOM receiver's worklist and storage commitment blocks and shows its
  commitment events, makes download links of a series or an instance and
  copies the first to the clipboard, follows the installation's own events
  with a jump to their audit entries, manages the installation's webhooks and
  a webhook's FHIR body and allow-identified mark, shows a study's MPPS, and
  offers a masked key nothing that would let identified data into the archive,
  give power over people's keys and grants, or remove a tenant.
- The interactive program picks what exists instead of asking for it to be
  typed. A key, a tenant, a scope, a setting, a profile version or a catalog
  entry is chosen from the server's list: enter opens it, typing narrows it, and
  the command line shows the choice at once. A whole key typed into a key field
  is hidden and refused. Adding or changing a configured thing runs the server's
  test first and shows each step with its outcome; it is saved only from there.
  A failed step can still be saved after a question naming it, and a change
  sends only the fields changed, refused if the thing changed meanwhile. Setting
  a role picks the key and the role (or the scope, from a key); setting a
  setting picks its name and fits the value to its kind.
- Every screen of the interactive program is a place with its path, title and
  command line. `/` opens a bar on any screen: it filters a list as you type, or
  goes to a place, a thing already shown, or an action named by the start of its
  words, with tab completion and the last places offered first. The tenant's
  screen and every detail screen list their actions for the arrows and enter;
  tab opens a row's actions on a list. The letters a, e, d, t and u always mean
  add, change, remove, test and undo. On the tenant's screen, status is S,
  receptions R, coverage C and audit A. Table cells, numbers included, start at
  the left of their column.
- In the interactive program, space marks a patient, study, series or instance
  in the catalog and in search results, per tenant. Marking inside a marked
  branch leaves that part out of it. A selection screen shows the marks as a
  tree with counts and sizes, and downloads, sends, transfers or batch-deletes
  them. A download shows a plan first (patients, studies, series, files,
  bytes, what is already whole, what an exclusion left out) and fetches
  nothing until chosen, with the command shown and a references file offered
  past six. Search results can be marked, downloaded, sent or transferred, and
  exported as `nopacs search export` does. Send shows a summary of what it
  sends and picks the sender. Transfer picks the target tenant among those the
  caller may write and the target's job receiver. An instance's header comes
  from the metadata service.
- In the interactive program a storage and a receiver are added and changed as
  trials: the type, then its fields (a directory's root and a bucket's endpoint
  picked from the installation's lists, a receiver's storage and profile version
  from the tenant's), then a test the server runs without saving (write, read,
  compare and remove for a storage; the port bound for a moment, the TLS files
  and the profile version for a receiver, with an optional sample file to try
  the profile on), and only then the save, with the etag the thing was read
  with. After a receiver is added the program says what the sender must set: the
  AE title, the port, the host and the callers allowed. The panel names the
  installation's `server.public-url` as the host when it is set, and otherwise
  the host the program reached the server at, saying that the setting is not
  set; `GetTenant` answers that address (`server_public_url`) to any reader of
  the tenant. A new tenant ends on a list of next steps.
- Senders and nodes are added and changed in the interactive program as trials:
  the server connects to the peer without saving anything (a DICOM echo, then
  for a node a one-study C-FIND that asks for nothing that names a patient),
  each step is shown with the peer's own words and time, and the sender or node
  is saved only after Add, with an idempotency key. A change is tested first and
  saved with the etag it was read with. After a node is added, a panel says what
  the other side must list: the receiver's AE title, port and host, to be listed
  for C-STORE into the archive and for C-MOVE answers. A destination the
  installation refuses is shown as the refusal. A sender is removed with a typed
  name and can cancel its queued and running jobs in the same step. A query's
  rows appear while the node is still answering, and its condition takes up to
  4096 characters.
- The interactive program's retention screens show the forecast by month and
  the studies coming due within 30, 90 and 365 days. A rule is added or
  changed in steps and saved only after the server's check, and a removal
  shows what becomes due. Holds are placed from a catalog-picked target after
  a summary and released on the hold's own screen. Correction forms pick their
  targets from the catalog and show their command, and a relabel shows its
  before and after. Check and dry-run de-identification jobs start with a
  version picker, and a batch delete pauses and resumes on one key. PlaceHold
  and CreateJob take `validate_only` and answer the series, instances and
  bytes a hold or a de-identification job would cover, so the program's hold,
  de-identification and remove-storage summaries show the server's counts.
- The interactive program guides pixel templates (start from a held file, an
  archived instance or a file; device and size read from the sample; rectangles
  with live checks and an outline; a preview on samples before the save; then a
  preview of releasing the held files of that device), shows a template's own
  screen, filters the quarantine list by reason, cause, receiver and device and
  decides only the filtered set, picks the profile and version of a re-run and
  previews before it runs, imports lookup codes from a CSV file, and finds the
  codes of a value without keeping it.
- In the interactive program a key is made as one guided flow: the holder, the
  expiry (30 days, 90 days, a year or a date, bounded by the installation's
  longest key lifetime and rounded up to whole days), masked or not, and the
  roles; a summary comes before anything is made, one request makes the key,
  and the secret is shown once on its own screen that asks before it is left.
  Webhooks are added and changed as trial flows (event types chosen by group
  and preset, at most 16 or every type; a test delivery before any save; the
  signing secret shown once). A setting or a grant that is changed shows a
  summary and an undo (none for a secret setting). The audit filter and the
  checkpoints under the seal pick the key from a list. A backup of the
  installation is made from Home to a new file readable by its owner alone,
  never replacing one, with its size and SHA-256. A worklist form takes its
  stations from the receivers' worklist callers.
- The API gives each instance's size (`InstanceMetadata.size_bytes`), each
  key's roles in the key list for an installation admin (`Key.grants`;
  `nopacs key list` shows them), and extends a key's expiry in place
  (`AccessService.ExtendKey`, admin, audited, bounded by `key.max-lifetime`;
  `nopacs key extend <id> (--by 30d | --until TIME)`).
- A change of configuration records in its audit entry what it replaced: a
  setting's value on the scope before and after; each changed field of a
  receiver, sender, storage, webhook, STOW-RS sender or DICOMweb node URL as
  its scheme, host and port and an HMAC-SHA-256 of its path and query under a
  key derived from the installation key or node; a grant's role; a key's
  expiry, networks and client certificate. A credential or secret is recorded
  only as "replaced", the installation's disk paths (settings marked secret)
  only as "changed"; long values are recorded by count, SHA-256 and numbered
  pieces.
- `SettingsService.ListSettingDefinitions` answers what each setting is
  (form, built-in default, range or choices, off value, who may set it,
  secret, one-line meaning) with the installation's and the tenant's values;
  `nopacs setting list --definitions`, and `setting get` shows form, default,
  range and meaning. The interactive program's settings screens show the
  tenant's own, installation and built-in values, offer a field fitted to the
  setting's form, and `u` goes back one level.
- `ListAuditEntries` filters by `request_id` and leaves out successful reads
  with `exclude_reads`; each entry answers `read`, `seq` and `sealed`.
  `nopacs audit list --exclude-reads --request-id` and a SEALED column. The
  interactive program's audit screen asks the server for each view and finds
  a request's entries by its id.
- `ListAuditEntries` filters by `object_prefix` (a patient, study or series
  by its labels, matched by whole labels) and by `method` (a full name or
  `Service/Method`), served by an index; `nopacs audit list --object
  --method`, and the same fields in the interactive program's audit filter.
- `TenantService/RestoreTenant` registers a deleted tenant again from the
  database its removal left, under the id it had: admin on the installation, a
  preview of the database, schema and each storage, refused when the database
  is another tenant's or another installation's, or an older copy than the
  removal left (the removal's entry keeps the database's change mark, which
  every committed write that changes a row raises in its own transaction,
  audited or not, so any consistent copy of the database (a pg_dump, a
  point-in-time recovery, a copy of the SQLite file) holds the mark of exactly
  the changes it holds, and its audit log's newest entry and latest
  checkpoint, whose signature must verify under the installation's seal key; a
  removal whose database did not answer is checked against the newest earlier
  one that recorded them, and the preview's `copy_checked` and `copy_check`
  say what was checked); `tenant_id` picks an older removal of a name removed
  more than once; `nopacs tenant restore [--tenant-id]`. A tenant's removal
  records its id, and removes the keys' grants on it, which a restore does not
  bring back.
- Reads repeated on a timer: a caller sending `Nopacs-Refresh: 1` (the
  interactive program does) has identical successful reads within a minute
  folded into the next entry's `repeated_reads` count; changes, refusals and
  failures are always written.
- `CreateJob`, `CreateTransfer`, `CreateKey` and `NodeService/Retrieve` take
  an optional `idempotency_key`: the same key from the same caller within 24
  hours answers what the first request made instead of making it twice, and
  two retries at once make one change (a repeated `CreateKey` answers the key
  without its secret, which is shown once). `job create`, `transfer create`
  and `key create` take `--idempotency-key`.
- `nopacs mcp`: the archive served to an AI assistant as a Model Context
  Protocol server over stdio (revision 2026-07-28, and 2025-11-25 back to
  2024-11-05 by their initialize handshake), read-only and only with a masked
  key: the local operator and a key that is not masked are refused at start.
  Tools list tenants, patients, studies and series, search (with counts and
  facets) and its fields, read a series' archived header cut to the attributes
  named, say whether a study has settled, follow jobs and their reports,
  answer up to 1,000 rows of a search, which the server itself stops at, so
  the export is recorded whole, and give the agent guide; resources
  hold the agent guide, the condition language and a tenant's search fields.
  No tool sends, changes, deletes or downloads. Answers are bounded (200 rows
  a list, 256 KiB of text, 4 requests at once and 32 waiting or running, each
  within --timeout), a refusal names the server's reason and request id, and
  standard error holds one line per request and no value. Checked with the
  MCP inspector and a scripted session against a real server.
- `nopacs mcp` also runs the command line's configuration commands for an
  assistant, one tool per kind of thing (`manage_settings`,
  `manage_receivers`, `manage_profiles`, `manage_retention`,
  `manage_quarantine`, `manage_jobs`, ...; `command_help`). Every change is
  previewed first (the exact command line run, the fields before and after,
  the server's own preview; `correction delete` and `replica recall` carry the
  server's own token to the change) and made only by a second call with the
  preview's confirm token: single-use, 5 minutes, bound to the exact arguments
  by an HMAC under a key each run draws. The token binds the change to its
  preview; it does not prove a person saw it, since the assistant receives it
  with the preview: a person's approval comes from the assistant host's own
  tool-approval prompt. `correction allow` is not offered to an assistant.
  Still a masked key only; the server refuses whatever chooses a destination
  or answers original values, and no tool reads or writes a local file or
  makes a key. A test fails when a command has neither a tool nor a recorded
  reason. Recipe: running NoPACs beside XNAT, then in front of it
  (`docs/use/recipes/xnat-in-front.md`).
- `nopacs mcp` shows an assistant a series' images: `view_series`,
  `view_instance`, `contact_sheet` and `image_attributes`. They read the
  whole series by paging and contact sheets, and multi-frame images frame by
  frame with their functional groups, through the archive's rendered
  DICOMweb resources with the caller's own key. The series is read by a
  light instance search, never by holding whole headers, and up to 10,000
  images are paged through. A masked key is refused, with the reason and the
  fix, any picture whose pixels may carry burned-in text: an image archived
  as received or let through at risk by a pixel rule; one at risk by its
  header; and one whose Image Type names a screen save, a screen capture, a
  dose page or a report, unless Burned In Annotation says NO.
- `nopacs mcp --listen` serves the same MCP tools over Streamable HTTP at
  `/mcp`, for assistants that connect from their provider's cloud rather than
  start a program. Each request runs as the masked key its bearer header
  carries, or as a token issued when a person pastes their masked key on the
  gateway's approval page (OAuth 2.1 with PKCE S256, dynamic client
  registration limited to the callbacks given with `--redirect-uri`, protected
  resource and server metadata, refresh tokens that rotate). Tokens are sealed
  with AES-256-GCM under the gateway's own key file, last an hour (refresh: 30
  days, never past the key's expiry) and stop working within 15 seconds of the
  key's revocation; the sign-ins and the current refresh token of each are
  saved in a private, locked file beside the key file, so a restart revives
  neither a used refresh token nor a revoked sign-in, and a second gateway on
  the same file is refused. The gateway keeps its address from being blocked
  by the archive: it refuses a value not shaped like a key without asking,
  remembers a refused key for a minute, ends every sign-in of a key the
  archive has refused for ten minutes, and lets the archive refuse at most
  `--lookup-budget` keys a minute, half for keys it knows and half for new
  ones (429 past each). A refresh at the token endpoint requires `client_id`
  (OAuth 2.1 4.3.1). One key has a bounded share of requests, sign-ins and
  pending approvals. TLS is required off loopback; a key that is not masked is
  refused unless `--allow-unmasked`. Checked with the MCP inspector, with a
  bearer key and with a token from the sign-in flow, against a real server.
- Batch send: `CreateJob` with `send_batch` (and `nopacs job create --file
  LIST` or `--from-search CONDITION [--level LEVEL]`) makes one send job per
  target, all in one transaction or none, at most the tenant's
  `job.send-batch-max` (10,000 by default; set on a tenant by the
  installation's admin). Ids are the batch's followed by `-1`, `-2`…; a
  repeated idempotency key answers every job. The audit names the count and the
  targets, or their count and SHA-256 when long, and a search's fields, never
  its values. Refused to a masked key.
- Send jobs pause and resume (`JobService.PauseJob`/`ResumeJob`, `nopacs job
  pause|resume`, `p`/`u` on a send job's screen). Units not started wait
  without spending an attempt; a series being sent stops at its next progress
  record and goes on from there. Resume needs operator for a send job and
  admin for a batch delete, and is never allowed to a masked key.
- `QuarantineService.DecideQuarantinedFiles` releases or rejects the held
  files a filter of `ListQuarantinedFiles` matches: a preview counts them
  (1,000 a call) and gives a confirm token that decides exactly those, each
  file with its own audit entry. `nopacs quarantine release|reject --all` let
  the server decide, a thousand a call; the interactive program's quarantine
  list decides only the filtered set it shows (its action "decide all shown").
  `nopacs quarantine show` ends with a `Next:` line that says what to do with
  a held file for its reason and details (the exact command and what must
  change first), and never offers a release that cannot work; the interactive
  program shows the same text on a quarantined file's screen. A file the
  catalog refuses for good, or whose row the database refused, is held in
  quarantine as `record_refused` instead of failing its reception.
- `nopacs patient show`, `nopacs study show` (catalog rows with their
  counts), `nopacs series show ... --instance ID` (one instance's header),
  `nopacs profile bases`, and `nopacs dataset check <tenant> <bag>`: a bag
  written by `download --layout bagit` checked against the tenant through
  `ResolveInstances`, each file present, changed or missing, exit 1 when any
  is not present. `--wait` on `transfer create` and `reception retry`.
- One confirmation model: a command that removes, revokes or skips something
  for good (tenant, storage, receiver and sender remove, webhook delete and
  skip, key revoke, grant remove, and the data commands) asks on a terminal
  for the name or id to be typed; `--yes` skips the question and is required
  without a terminal (exit 2, nothing sent); `--dry-run` says what would
  happen and sends nothing. `nopacs` alone in a terminal opens the
  interactive program, as the root help and `agent-guide` say. A delete whose
  confirmation token went stale shows the new preview and deletes nothing; it
  is run again, and `--yes` never repeats a refused delete by itself.
- The command line explains itself. The root help shows how the things fit
  together and groups the commands by task, and `nopacs help
  connecting|roles|exit-codes` explain the rest. Every noun's help says what
  it needs, what uses it and gives an example. A command that makes something
  prints the command to run next. A missing thing is followed by the command
  that lists what exists.
- `tenant status` says whether the tenant can receive data and, when it
  cannot, lists what is missing with the command that makes each; it counts a
  receiver as ready only when it admits at least one caller. `storage show`,
  `profile show` and `sender show` say what uses them, and a storage, sender
  or profile says when a route rule uses it. Previews of deletes name what
  blocks them. A refused caller is shown on the receiver's page and the
  tenant's status with the flag that admits it.
- Event `retention_due` (`RetentionDue`: the study's labels and the rule):
  written once for a study under a rule by the hourly check of retention's
  clock, never while retention is paused; `nopacs tenant watch` prints it and a
  webhook delivers it.
- The installation's event feed: key, grant, tenant and configuration
  changes told as they commit. The master keeps a feed of its own, with a
  tenant's cursors, retention and histories: `key_changed` (created, revoked,
  rotated with its successor, rules changed, extended, suspended by a
  restore, reinstated, expiring once a UTC day within key.expiry-warning,
  expired, once each, blocked), `grant_changed` (set, removed, with the roles
  before and after, and the grants a rotation gives its successor) and
  `tenant_changed` (created, removed, state changed), each written in the
  transaction of its audit entry, and `config_changed` for the
  installation's settings and webhooks. A tenant's own changes of
  configuration (storages and switches, receivers, senders, nodes, webhooks,
  routes, retention rules, profiles, pixel templates, settings) are written
  to its feed as `config_changed` with their entry, told on a stream only to
  an admin of the tenant or the installation, and copied, once each, into
  the installation's (a tenant's last changes before its removal included).
  Each names ids, the acting key, the audit entry and the fields a change
  named, never a key's value, a secret or a field's value.
  `MonitorService.Watch` with `installation_feed` and `nopacs tenant watch
  --installation` follow it; `WebhookService` with no tenant, and `nopacs
  webhook ... @installation`, make webhooks that deliver it; both are the
  installation's admin's alone. A restore of the master begins a new history
  of the feed. A burst of key notices (blocked, expiring) waits in a queue
  instead of being dropped; a notice past 4,096 waiting is dropped, counted
  and logged, and the server's stop waits for the queue only within its stop
  time. Dropped audit entries are logged as warnings, with their count.
  Errors of an installation webhook name the installation, not a tenant. The
  master's write-ahead log is truncated after an installation webhook's
  secret goes.
- FHIR ImagingStudy webhooks: a tenant's webhook may carry, in place of the
  event, an HL7 FHIR 4.0.1 ImagingStudy of the study each completion names
  (`study_settled`, `study_completed`), built from the catalog when it is
  delivered, with the archived UIDs, date and labels only (the patient a
  reference by identifier to its label, no Patient made); the values of
  studies and series archived as received (their UIDs, date and descriptions)
  are left out, such series only counted and a study with nothing
  de-identified not sent, unless the webhook is marked `allow_identified`,
  which only an admin on the installation sets or redirects, never a masked
  key (`--allow-identified`). `format` (`event_json`, `fhir_imagingstudy`) and
  `mode` (`notify`: a signed POST of `application/fhir+json`; `fhir_server`: a
  conditional update `PUT
  <base>/ImagingStudy?identifier=urn:dicom:uid|urn:oid:<uid>&identifier=urn:nopacs:<tenant>:study-id|<id>`,
  one resource per study and tenant, a 4xx retried and then pausing the
  webhook, with a bearer token sealed with the installation key and shown only
  as `credential_set`) on `WebhookService`, `nopacs webhook create|update
  --format fhir-imagingstudy [--fhir-server] [--credential-file|-env|-stdin]
  [--no-credential]`, and the webhook form of the interactive program.
  Instances listed while a study holds at most 10,000 in at most 500 series (a
  series whose metadata file cannot be read is sent without them); bodies at
  most 4 MiB. A FHIR webhook follows the catalog (event `catalog_changed`,
  which a correction naming a study writes): a study relabeled or moved is
  updated under the same resource (by the study's stable id), and a study
  deleted is removed from the FHIR server (a conditional delete) or, for a
  notification webhook, sent with the status entered-in-error; a removal that
  names no study id sends a FHIR server no DELETE, since a label could match a
  newer study's resource, and a correction of a whole patient is not followed.
  A `study_settled` is always sent to a FHIR webhook that follows it, so a
  series arriving after the MPPS completed is mirrored; a FHIR server updates
  the one resource, and a notification webhook may receive a whole
  ImagingStudy at settle and again at completion. A test of a FHIR server
  reads its `/metadata`. Checked against HAPI FHIR (`make check-fhir`).
- A masked key, even an admin's, is refused whatever decides whether
  identified data enters the archive (a receiver kept as received or without a
  profile, a profile change or rule set activation forced past its trial, a
  held file released through a profile it names, the setting
  receiver.allow-as-received, a new receiver de-identifying with a profile
  version no person chose (one that is not the tenant's base, not run by
  another receiver and not passed by a person's trial)), any change of a key
  that is not masked or of its own grants, rules and expiry, giving admin, and
  removing a tenant; it may change other masked keys and revoke itself. It may
  not change the settings of who reaches the server, where data and events go,
  or what the audit and an undo keep (access.*, api.cors-origins,
  key.max-lifetime, download.link-lifetime, import.roots,
  import.allowed-roots, sender.destinations, webhook.destinations,
  sender.allow-plain-http, webhook.allow-plain-http, storage.directory-roots,
  download.direct, audit.retention, audit.seal-interval, delete.grace,
  key.default-lifetime, receiver.bind-addresses, receiver.ports,
  qr.caller-associations, qr.caller-finds-per-minute, storage.s3-endpoints,
  events.retention, retention.shorten-notice, retention.max-per-pass,
  retention.max-clock-step, deid.change-trial-studies, scrub.interval,
  scrub.archive-sample, replica.repair, storage.reserve). On a receiver that
  keeps files as received it may not turn it on or change its callers, the AE
  title they call, storage, listening address, port, accepted SOP classes and
  transfer syntaxes, size bounds, STOW-RS keys or import fields. On any
  receiver, added or changed, it opens nothing to any caller, sets no naming
  rule with a plain placeholder (a hashed one is allowed), and sets, changes
  or clears no TLS. It lets no value a delete holds arrive again
  (AllowArrivals). A job's failures, scrub findings, corrections and their
  holds, a storage's sample and a batch delete's targets answer it an
  instance's id or key only while the catalog holds that instance with the
  profile version that de-identified it; ResolveInstances answers others, and
  deleted ones, as unknown. Each refusal is audited with the masked mark.
- `SettingDefinition.refused_to_masked` tells a program which settings a
  masked key may never change (storage quotas, the base profile, worklist
  retention, archiving as received, network trust, receivers' addresses and
  ports and key and link lifetimes, destinations and plain transport, the
  audit's and events' retention, the grace of a delete, and the safeguards of
  retention, profile trials, scrubs, repair and free space), from the server's
  one list. The interactive program uses it, keeps the lines of a setting of
  several lines, refuses to re-send the value that applies, and changes a
  receiver's Query/Retrieve, worklist and storage commitment blocks each from
  its own key (Q, W, M), sending only that block.
- Both clients wire every service of the contract, with a test that
  compares them with `api/proto`; they stream the bulk export's rows (CSV or
  JSON Lines) and fail unless the server's trailers prove it whole, download
  one series with each file checked against its announced SHA-256 and a
  `sha256sum -c` manifest, verify webhook signatures (Standard Webhooks), and
  name the error reasons as constants, checked against the server's table by
  a test.
- `nopacs health` asks the server's health service and nothing else, with no
  key and no client certificate, and prints `serving` or `not serving`; it
  exits 0 only when the server serves, which makes it the command for a
  container health check and a Kubernetes exec probe. `nopacs context list
  --check` asks the health service first, without the key, then who the key
  is, all within one deadline, and shows each context as up, not serving,
  down or key refused, with the reason; `--json` gives each a `state`, and
  the exit code is 1 when any is not up. The interactive program's contexts
  screen shows the same states when `c` is pressed. The Python and
  TypeScript clients have a `health()` call that sends no key and can be
  made without one for it. A page, "Is the server up", and the install page
  (a systemd unit, a Dockerfile with a health check, where each kind of
  configuration lives) show how to run and watch the server.
- Learn when a study arrived: a tenant event `study_settled` (read by
  `MonitorService.Watch` and `nopacs tenant watch --type study-settled`) is
  written in the same transaction as the step that ends a reception (done,
  quarantined, or failed after its retries). It names the reception,
  receiver, arrival number and whether it is the first, the study's labels,
  the end reached, the reception's counts, the series it archived into (label,
  instances archived now, instances in the series now, bytes), the files it
  quarantined by reason, the rule set and profile version, and `retry_of` for
  a retry; never a UID, a Patient ID, a name or a value read from a file.
  Settled means quiet, not whole: a later arrival writes its own event with
  `first_arrival` false. `ReceptionService.GetStudyIngest` and `nopacs
  study ingest <tenant> <patient>/<study>` read a study's arrivals (the
  earliest 50) with their step, counts and summary, and whether every
  arrival has ended, those past the 50 listed included; a masked key may
  call it.
- Webhooks: a tenant's events pushed to a platform. `WebhookService` (Create,
  Get, List, Update, Delete, RotateWebhookSecret, Pause, Resume,
  SkipWebhookEvent, Test, ListWebhookDeliveries) and `nopacs webhook
  create|list|show|deliveries|update|rotate|pause|resume|skip|test|delete`.
  Each attempt is a row of the webhook's delivery log (time, HTTP status or
  the server's fixed words for why no answer came, latency, the event's
  cursor; never a body, header or URL), the newest 200 kept by the delivery's
  own transaction; `ListWebhookDeliveries` (reader), `nopacs webhook
  deliveries` and `l` in the interactive program read it. Each event is one
  HTTP POST signed by the Standard Webhooks scheme (`webhook-id`,
  `webhook-timestamp`, `webhook-signature` `v1,` HMAC-SHA256; two signatures
  during a rotation's overlap of up to 7 days), in the feed's order, one in
  flight per webhook, at least once with a stable id; the body is the event as
  the API's JSON, at most 64 KiB. A failure is retried on the Standard
  Webhooks schedule (a longer Retry-After honored up to 24 h; 429, 502, 504
  not counted and wait for their Retry-After); the tenth failure pauses the
  webhook, 410 disables it, a place past retention expires it, each with a
  `webhook_health` event; nothing is dropped, and resume continues from the
  place (or `--from-now`). Where a webhook may connect is the installation's:
  `webhook.destinations` (the form of `sender.destinations`, resolved once per
  connection, a kept connection dropped when the value changes, a change that
  would cut a webhook off refused, metadata and special addresses never) and
  `webhook.allow-plain-http`; TLS 1.2+, no proxy, no redirect. The 32-byte
  secret is shown once at create and rotate, sealed per webhook and version,
  never in an answer, log, event or audit entry. Admin makes and changes; a
  masked key is refused every change. The allow-listed dial senders use is one
  package shared with webhooks. A webhook's, a STOW-RS sender's and a DICOMweb
  node's whole URL is answered only to an admin of its scope whose key is not
  masked; every other reader gets its scheme, host and port, since a platform
  may put a token in the path or query.
- Bulk metadata export: `GET /tenants/<tenant>/export` and `nopacs search
  export <tenant> ['<condition>'] [--level series|study|patient] [--format
  csv|jsonl] [--fields ...] [--spreadsheet-safe] [--limit N] [--out FILE]`
  write the rows of a search (labels, counts and the indexed header values of
  the level and above, a multi-valued attribute's values in the order the file
  wrote them and a person's name whole with its component groups) as RFC 4180
  CSV or JSON Lines, read in pages of 1,000 and streamed, the end proved by
  the trailers `Nopacs-Rows` and `Nopacs-Complete` (and a last JSON Lines line
  `{"_end": true, "rows": N}`), which the command checks before it keeps a
  file; it replaces an existing file only with `--force`. With `limit`
  (`--limit N`, and `limit` in both clients' export) the server stops after N
  rows and the export is still proved whole: the trailer `Nopacs-More` (and
  `"more": true` on the JSON Lines end line) says when rows that match were
  left out, and the audit entry records the limit and the rows written. A key
  that may not learn original values is exported what its search finds:
  patients and studies archived as received are left out, a patient's totals
  count only the studies the key may see, and a series in a study archived as
  received has no study values. `--spreadsheet-safe` also guards cells that
  start with a tab or a carriage return.
- Holds outlive a lost database: placing a hold writes a sealed record,
  `meta/.holds/<id>.json` (under its own derived key, never the reason's
  text), on every primary its target touches before the hold commits, and
  owes it to replicas; a release first reserves its count in the database, so
  a release that does not commit never leaves a released record that
  outranks the hold; records are rewritten on relabel and when the
  installation's key version changes; a rebuild, a restore and every start
  make an active hold again of a record found with no row, and a record that
  does not verify is refused and reported, never adopted.
- A dispose job always ends: a study another correction holds, or whose
  delete is refused, is skipped with its reason; a canceled job deletes
  nothing more; a retention delete is refused when the study's labels name
  another study since it was listed. The repair lease is checked against the
  largest instance the tenant holds.
- Every write of a correction to a storage enters the storage's switch gate
  (a relabel and a replace hold it until their publish, an instance purge
  before the series' lock), and replace, relabel and an instance purge keep
  the metadata file's digest. A switch's empty-compare check reads a
  rebuild compare made from the replica.
- PlaceHold and ReleaseHold are served (`nopacs hold place`, `hold release`):
  a hold's record is written on every primary before its row. A release
  whose request ends while a hold is being written returns "try again"
  instead of waiting, and the hold's database writes are bounded. The hold
  worker's writes are fenced; retention adopts holds found on storage before
  its first disposal after a start; a relabel writes the moved holds' records
  at once; a storage removed or a replica detached keeps no hold record rows;
  a restore adopts holds from every storage it can read.
- `replica.lag-alert` (1h): one replica-behind event when a replica's oldest
  queued copy passes it and one when it catches up, with the metrics
  `nopacs_replica_lag_seconds` and `nopacs_replica_series_behind`;
  `replica.rate` paces the bytes put on each replica (default no bound);
  `recall.wait` (48h) records a recall that never comes online as failed;
  `scrub.archive-sample` applies without a restart; NOT_ONLINE carries the
  object's recall state and, while a recall runs, a retry delay (Retry-After
  on downloads); scrub coverage is exported as metrics.
- `retention.max-clock-step` is installation-only and
  `retention.max-per-pass` is set on a tenant by the installation's admin
  only.
- Documentation for replica storages, moving off a storage (with a check
  that reads the copy without NoPACs), scrub coverage, encryption at rest,
  retention and holds, and the error reasons and retry delays a client
  receives; the security model says what a tenant's admin may grant.
- One condition language for routing and search (internal/query): a bounded
  parser with one printed form; a three-valued evaluator over a DICOM data set
  (absent never matches, a removed attribute is unknown in a dry run, any
  sequence item and any value of a multi-valued attribute, private tags by
  creator, person names by any component group); a compiler to SQL from bound
  parameters and registered columns only, which refuses a search no index
  serves; and the QIDO-RS matching rules mapped onto it.
- Masked keys for AI agents (`nopacs key create --masked`): the server never
  answers a masked key an original value (held headers, quarantine and
  reception UIDs as received, trials and explanations of held files, value
  codes, import lookups and paths, data archived as received, backups and
  exports); a masked key rotates only masked keys and may not choose where
  data goes (send, replicas, storages, senders, forwarding routes); the mark
  is kept through rotation and on every audit entry. For every key, a held
  header and a trial answer no values unless `--show-values`, which is
  audited. `nopacs agent-guide` describes the commands and their JSON for an
  agent.
- `nopacs dataset download` fetches a chosen set: references after the tenant,
  a file of references (`--refs-file`, one
  `patient[/study[/series[/instance]]]` a line), or the series a catalog
  filter selects (`--modality`, `--description-prefix`, `--receiver`,
  `--archived-since`, `--archived-until`). It holds `--parallel` streams open
  (default 4, at most 16), each a run of consecutive files of one series, and
  treats the server's refusal past its per-caller read bound as a cue to wait,
  hold fewer streams and try again, not as a failure. `--limit-rate` bounds
  the bytes per second of all streams together. One overall progress (files,
  bytes, rate, time left) shows on a terminal, and `--progress json` writes it
  as one JSON document per line on standard error. `--selection FILE` records
  the files that are whole and checked, replaced atomically, so a stopped
  download of thousands of series resumes with the same command and skips them
  without reading them again. `--layout bagit` writes a BagIt bag (RFC 8493)
  with a SHA-256 manifest and tag manifest. A file that does not match what
  the archive announced, or that the archive refuses as missing or damaged, is
  removed and named while every other file of the set is still fetched and
  checked; the command then exits 10 (data loss). The interactive program's
  download screen shows the same overall progress. References name a patient,
  study, series or one instance. `--exclude REF` (or a `!REF` line in
  `--refs-file`; `!` is never part of a label, so a label starting with `-` is
  a reference) takes a study, series or instance out of what the references
  name, and the selection file keeps the exclusions. Before any byte, the plan
  of what will come (patients, studies, series, files and bytes, what is
  already whole, what was excluded) is shown on standard error, or as a `plan`
  event under `--progress json`, and is part of the result; `--plan` prints it
  and stops, writing nothing. An exclusion that takes nothing out is named;
  exclusions that leave nothing, and an instance the series does not hold, are
  refused.
- Quarantine warnings: tenant status and the status screen warn when the
  oldest held file passes `quarantine.warn-age` or the bytes held pass
  `quarantine.warn-bytes`, with gauges and an event when a warning starts and
  when it ends.
- `quarantine release --all` and `quarantine reject --all` decide every file
  the list's filters select, after the tenant's name is typed, each by the
  one-file call, with a summary of done, refused by reason and failed; they
  stop on a server that does not answer or a tenant moved or fenced.
- An import job can carry a retention start (`job import --retention-start`,
  admin only, from 1970 to the job's own time, audited): the studies it
  archives first count retention from it, never due before their archive time
  plus the shorten-notice, and a study two jobs share takes the later
  start. An ended import job is retried (`job retry`): a new job walks again
  the units that failed, were canceled, lost a file or skipped one as
  unreadable, too large or in a directory too wide, with the kept map and the
  same retention start, without walking again a folder that finished, and
  counts what is held as already held; it is refused when the receiver's
  root, layout, pattern, unit depth, map file, map configuration, naming rule
  or namespace changed since the job was made.
- Storage quotas per tenant: `quota.bytes` and `quota.instances`, set on a
  tenant by the installation's admin only and never by a masked key, bound what
  a tenant holds on its storages, counted in its database as files are recorded
  and purged (deleted instances and superseded revisions count until their
  purge). At the bound a new file is refused as a temporary failure (C-STORE
  A700H, STOW-RS 507, an import waits with "quota reached"); a reception in
  progress finishes; an unreadable count refuses. `quota.warn` (90%) writes one
  `QUOTA` event per crossing and keeps the gauges `nopacs_quota_*`; `nopacs
  tenant show`, `tenant status`, `GetTenant` and `GetStatus` show use and bound.
- The catalog answers a masked key a study or series archived as received
  without the values read from its files (UIDs, dates, modality,
  descriptions), with `values_withheld` set; a filter or order on such a value
  never matches or leads with those rows, and a DICOMweb search never finds
  them. A masked key's DICOMweb search of studies, series and instances leaves
  out every study that holds an instance archived as received, and every
  series and every instance in or of one; the list is cut in the query, so
  pages and counts never show what was left out. A masked key's ReadFiles read
  of such data is refused before its first message. A DICOMweb retrieve or
  metadata answer of a study or series checks every instance before its first
  byte: an instance a scrub marked damaged gives data loss (500) with no
  partial body. Each series and study row keeps whether it was archived as
  received: the commit that adds such an instance sets it, and every delete,
  undo, replace, edit and rebuild works it out again from the rows beneath in
  the same transaction, so these lists, the withheld marks and the search read
  no instance. The server's log carries no request or answer content at any
  level. A test starts a real server, receives synthetic files with
  unmistakable identifiers and drives the API, the DICOMweb and download
  routes and the command line as masked keys of every grant level, and
  requires that no original value appears in any answer, error, log, audit
  entry, event or command output.
- Copy or move a patient or a study to another tenant (`TransferService`,
  `nopacs transfer`): a job in the source tenant reads the archived bytes
  through the checked read and hands them to the target's receiver of type
  `job`, so the target's routing, profile, checks and quota apply; each
  instance is confirmed in the target by checksum, an instance archived as
  received is sent only to a receiver that de-identifies (checked as each file
  is accepted), and the target records its provenance (never a source UID). A
  move deletes the source by the ordinary delete once every instance is
  confirmed, the target is checked again and the delete covers exactly what
  was copied; a hold ends it partial with the copy kept; `transfer.wait`
  bounds waiting on a busy target, but never ends a move at its last step, the
  delete of the source, which waits until it can finish. A file a transfer
  hands in is recorded before it is answered, and its received-file record
  keeps whether it must be de-identified; a file that landed without its
  record is removed at start and handed in again by the job. If its receiver
  archives as received by the time the file is checked or archived, even after
  a restart, it is held in quarantine (`deid_failed`, cause `no_profile`) with
  its bytes kept and its record marked de-identified, so it is released only
  through a receiver that de-identifies and is never archived as received.
- Proofs from outside the binary (`make prove` and its sections) with tools
  that are not NoPACs: pydicom, dcmtk, curl, openssl, sqlite3, psql,
  dicomweb-client and a viewer.
- The DICOM Conformance Statement is `CONFORMANCE.md` at the repository's
  root, in the layout of PS3.2 Annex A with its date and revision history; a
  test fails when its tables of Storage SOP classes, transfer syntaxes or
  DIMSE statuses differ from what the server accepts and answers.

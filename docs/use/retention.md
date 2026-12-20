# Retention rules and holds

<!-- description: Keep a tenant's studies for as long as rules say and stop deletion with holds: how retention rules and holds work in nopacs. -->

[Documentation index](../README.md) · [Correcting archived data](correcting.md) · [Settings](../operate/settings.md) · [The security model](../concepts/security.md) · [Replica storages](../operate/replicas.md)

A **retention rule** says how long a tenant's data is kept at least and when it becomes due
to go. A **hold** is a mark, with a reason, that stops any data it covers from going,
whatever the rules say. Both act on the tenant's **studies** (one study of a patient)
and on nothing above them: there is no grouping by label, modality or collection. A platform
that has its own collections places holds and deletes by patient through the API.

A rule does what it says and nothing more. Whether it meets a law, a consent form or a
contract is the institution's to judge; nopacs makes no legal claim for any rule. The rules
are in the comments of
[`retention.proto`](../../api/proto/nopacs/v1/retention.proto) and in
[tenant](../../internal/tenant/doc.go).

| What | Role on the tenant |
|---|---|
| add, change, remove a rule; dispose; place and release a hold; confirm the clock | admin |
| show a hold with its reason | operator |
| list rules, list what is due | reader |
| lift a rule's keep-at-least for one delete | admin **on the installation** |

## Rules

```
nopacs retention rule create lab1 trial7 --receiver scanner1 --keep-at-least 10y --dispose-after 15y --action review
nopacs retention rule list lab1
nopacs retention rule update lab1 trial7 --dispose-after 20y
nopacs retention rule delete lab1 trial7
```

A rule has a name and:

- a **selector**: no flag for every study of the tenant; `--receiver R` for studies
  archived through that receiver, with `--route RT` for only one route of it; or `--storage
  S` for studies first archived to that primary storage. A receiver, route or storage that
  is removed later keeps matching what was archived through it. A replica is never a
  selector, since nothing is archived to it first;
- **`--keep-at-least`**, how long a matched study is kept at least, `7y` or `90d`, or
  `none`;
- **`--dispose-after`**, how long after its start a matched study is due, never shorter
  than keep-at-least, or `none`. At least one of the two periods is needed; a period is
  between 1 day and 100 years;
- an **action**: `review` (the default: due studies are listed for a person) or `delete`
  (the daily pass deletes them).

A study's series may have come through different receivers or routes, so the gentler
reading wins: a rule's keep-at-least matches a study when **any** of its series came
through the selector, its dispose-after only when **all** of them did.

### When a study is due

A period counts from the study's **start time**: when it was first archived, by the
server's clock, kept as the earliest arrival of its series. **No date inside a DICOM file ever
sets it**, shifted or not, so a study dated 1990 or 2030, or whose dates de-identification
moved, is due on the same day as one dated today. A series that arrives later joins its
study's start time. An import job may carry a start time an admin gives
(`nopacs job import --retention-start`, from 1970 to the job's own time), audited; a study the
tenant held before keeps its own start, and a study that takes its start from the job is
never due before it was archived plus the notice below
([Importing](importing.md#giving-the-studies-an-older-start-for-retention)).

Of the rules that match a study, the latest keep-at-least and the earliest dispose-after
apply: the study is due when its start plus that dispose-after has passed and no matching
rule still keeps it. A study no rule's dispose-after matches is never due. Due times are
stored when a study is archived, when a series joins it and when a rule changes, so a
listing computes nothing.

### Changing a rule, and the shortening notice

Every change applies at once, but a change that would make data due **sooner**, or keep it
for **less**, is clamped: nothing is due, and nothing is let go of, before the change's time
plus `retention.shorten-notice` (30 days by default, from `1d` to `365d`; an installation
admin sets a tenant's own). A mistyped rule cannot make a year's data due tonight, and a
change that keeps data longer takes effect now. A rule that is removed keeps what it kept
until the notice ends; adding it again keeps it at once.

### See what a change does before you make it

`--test-only` on `rule create`, `rule update` and `rule delete` saves nothing. It answers what the
change would make due, computed by the same rules and the same notice the change applies,
from the studies held now:

```
nopacs retention rule create lab1 trial-end --dispose-after 2y --action delete --test-only
nopacs retention rule update lab1 trial7 --dispose-after 5y --test-only
nopacs retention rule delete lab1 trial7 --test-only
```

It shows the studies due now after the change and as the rules stand, how many the notice
would hold back and until when, the studies coming due in each of the next 12 calendar
months (UTC) after the change and as the rules stand, and the first 20 studies whose due time
would move, with both times. For a removal, it shows what would stop being due, and what would
become due once the notice ends. The counts take every study of the tenant under every rule,
held ones included (a hold is released by a person; the rules still make them due). Studies
archived later and holds placed later are not foreseen. Made right after, the change stores
exactly what the preview showed.

## What is due

```
nopacs retention due lab1
nopacs retention due lab1 --rule trial7 --held
nopacs retention due lab1 --before 90d
```

This lists the studies due now, oldest first. Held studies are left out unless `--held`,
and then marked. It changes nothing.

`--before` lists what comes due by then instead, those due now among them: a span from now
(`90d`, `1y`), a date (`2027-01-01`, from its first instant in UTC) or a time with its offset.
It is a forecast from the due times stored now; a rule changed, a study archived or a hold
placed later changes it, and while retention is paused nothing it lists becomes due.

A platform need not ask: when a study becomes due under a rule, the server writes a
`RETENTION_DUE` event ([events](../reference/events.md)) naming the study's patient and
study labels and the rule, nothing else. It is written by the hourly check of the
retention clock, so within about an hour of the due time, and once for a study under a
rule: a check after it writes none, and a rule change that leaves the study due under the
same rule writes none either; a study that becomes due under another rule is noted again.
A held study, and a study of a `review` rule, is noted too: the event says the study
may now be reviewed or disposed of, not that it was. Nothing is noted while retention is
paused for its clock. A study a delete hides when it becomes due is not noted, even after
an undo. A check notes at most 10,000 studies; a rule that makes more due at once is noted
over the next hours. `nopacs tenant watch lab1 --type retention-due` follows them, and a webhook
delivers them (`--type retention-due`, see [Webhooks](webhooks.md)).

## The trusted clock

Retention depends on the server's clock, so a wrong clock must not delete data. nopacs asks
no clock outside the server, since asking would send data out. It trusts the clock **forward
in small steps**: once a day, and before any purge started by its time, and at least every
hour, it compares the clock with the last time it trusted. If the clock moved forward by
more than `retention.max-clock-step` (2 days by default, from `1h` to `30d`; one value for
the installation, since the clock is the server's) the tenant's retention **pauses** with the reason "clock jumped", which
`nopacs retention clock` shows, and a `RETENTION_CLOCK` event is written
([events](../reference/events.md)), as one is when it resumes. A server that was off for longer
than that pauses too when it starts again, since it cannot tell a long stop from a wrong clock. While paused nothing
becomes due, the daily disposal does not run, and no purge starts because its time came
(only a purge a person asks for goes on). A clock moved **back** never pauses it: the trusted
time stays the latest one, so going back only delays what is due. That the clock slowly
drifts is not caught, only jumps are.

You see the state, and end a pause after reading the time from a clock you trust:

```
nopacs retention clock lab1
nopacs retention clock lab1 --confirm 2026-11-26T14:03:00+01:00 --reason "ntp was off after the power cut; read from the wall clock"
```

Type the time yourself, with its offset; do not copy it from the server's answer, or the
check confirms nothing. A time that differs from the server's clock by more than 5 minutes
is refused: the server's time is wrong, or you misread yours. Through the API an admin on
the installation may confirm every paused tenant at once; each is audited.

The state shows when the daily pass runs next: a day after the last one. The server checks
the clock every hour, so the pass runs at the first check at or after that time, at most an
hour later. Before the first pass the next hourly check makes it; while retention is paused
no pass runs.

## Disposal

Due data is deleted by a **dispose job** that deletes each due, unheld study through the
ordinary [delete](correcting.md#delete): its records, its grace period, undo, a purge on
every copy, and the values a later arrival is checked against. There is no second way to delete. A
retention delete is marked with the rule's name.

By hand, after a preview that gives a confirm token:

```
nopacs retention dispose lab1 --rule trial7 --reason "trial 7 closed, approved by the data office" --preview
nopacs retention dispose lab1 --rule trial7 --reason "trial 7 closed, approved by the data office" --confirm <token> --wait
```

The preview lists the studies, at most `--max-studies` (1 to 1000; 100 by default), oldest
due first, none held. The token digests the rule, the studies and their counts and the time
of the preview, and is good for an hour. The disposal is refused if a preview made now would
list others (data that became due, a hold placed, a rule changed), so a disposal deletes
exactly what a person saw. Each delete carries your key and your reason.

To dispose of some of a rule's due studies and not the rest, name each with `--study`,
by `PATIENT/STUDY` or by the study's id, in the preview and again in the confirmation:

```
nopacs retention dispose lab1 --rule trial7 --reason "consent withdrawn" --study pat-3f9a/stu-81c2 --preview
nopacs retention dispose lab1 --rule trial7 --reason "consent withdrawn" --study pat-3f9a/stu-81c2 --confirm <token>
```

The preview lists exactly those studies; the others due under the rule are counted as not
listed (or held). A study named that is not due under the rule now, or that a hold covers
(refused with `HELD`), refuses the whole command, so you never dispose of fewer than you
named without being told. The token binds the studies named: it is refused for a disposal
of other studies, or of the rule's oldest due. In the interactive program, tab on a row of
the due list opens its actions: "dispose this study" disposes of that study, and "dispose
all due under this rule" of every study due under its rule.

**In the interactive program**, the retention screen of a tenant shows whether retention is
running, when it last ran and runs next, the studies due now, and a bar for each of the next
twelve months of the studies the rules make due (calendar months in UTC, counted by the server
from a check of the first rule that saves nothing; a reader sees the lists instead of the
bars). The actions "coming due in 30 days", "90 days" and "a year" (choose one and press
enter) list the studies that come due then (`retention due --before 30d`); nothing is disposed of from those lists. A rule is added or
changed in steps (what it matches, its periods and action) and then the server's own check, the
same as `--test-only`: the save is a separate action, and a rule that deletes asks for its name
typed. Leaving the steps saves nothing. Removing a rule shows what stops being due and what
becomes due when the notice ends before it asks for the name. A hold is placed in two steps
too: what it covers is picked from the catalog, and a summary counted from the catalog comes
before the hold; release is an action of the hold's own screen (choose release and press enter).

**The daily pass** handles rules whose action is `delete`: once a day, for each such rule
with due studies and no dispose job already queued or running, it queues one that deletes up
to `retention.max-per-pass` studies (1000 by default, from 1 to 100000; set on a tenant by an
admin on the installation only). Its deletes carry no key and the
reason `retention rule <rule>, due <date>`. A rule with action `review` never deletes by
itself.

- If a person **undoes** a retention delete, that study is left out of that rule's daily
  pass until a person disposes of it with `dispose` or the rule changes: the pass never
  deletes again what a person brought back.
- A dispose job is not retried.
- A held study is never disposed of, and no DICOM date changes when anything goes.
- Disposal is refused while retention is paused for a clock jump, and while a rebuild of the
  tenant runs.

## Keep-at-least, and lifting it

A person's delete of data a rule keeps at least until a time to come is refused with the
reason `RETENTION_MINIMUM`, and the time in `keep_until` (RFC 3339, UTC). A consent withdrawn
must stay possible, so one delete may lift the rule, with its own reason, which the
correction and its audit entry keep. Only an **admin on the installation**, or the local
operator, may do it: a tenant's admin is refused with `PERMISSION_DENIED`. Whoever wants
the delete is not the one who lifts the rule that refuses it, and a keep-at-least is often a
legal duty whose lifting should be rare and seen:

```
nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn" \
  --override-retention --override-reason "legal advice of 2026-11-03"
```

The delete's preview and its token cover what retention keeps, so lifting it is a decision
about exactly what was shown.

## Holds

```
nopacs hold place lab1 pat-3f9a --reason "litigation hold, case 24-117"
nopacs hold place lab1 pat-3f9a/stu-01/ser-4 --reason "pending audit"
nopacs hold place lab1 --whole-tenant --reason "regulator's request"
nopacs hold list lab1 --state active
nopacs hold show lab1 <id>
nopacs hold release lab1 <id> --reason "case closed" --yes   # without --yes it asks for the id to be typed on a terminal
```

A hold is on a patient, a study, a series or the whole tenant, and has a reason of 1 to 1024
bytes in your own words. It has **no expiry**: it lasts until a person releases it. It covers
what it names now and what arrives under it later, and follows a relabel.

`hold place` writes the hold's record (below) on every primary it touches before the hold
commits, so a hold that is placed is already safe from a lost database. `hold release`
reserves its count first, then rewrites the record as released.

### What a hold stops

- A new **delete** of what it covers is refused: failed precondition, reason `HELD`, with the
  hold's id.
- A **purge** of it waits, with the state reason "held", before its next object. A delete
  committed before the hold stays committed and may still be undone.
- **Disposal** skips it.
- A **replace** or a **relabel** under a hold is allowed, since nothing is lost; the purge of
  what it superseded waits.
- A storage's **object lock** is not a hold. A purge that an object lock refuses is
  recorded as `retained` until the time the store states ([correcting](correcting.md#what-purged-means)).

That a hold exists, its id and what it covers are shown wherever it stops something (a
delete's refusal and preview, a due study marked held, and the `HOLD_CHANGED` event, which
a masked key is never sent). Its reason, which may say something about a person, is shown only to an operator or more.

### Holds outlive a lost database

A hold is a row in the tenant's database, and also a **hold record**,
`meta/.holds/<id>.json`, put on every storage the target touches and on every replica of
them, **before** the row commits as active, and rewritten when the hold is released. The
record is sealed with a MAC under the installation key, as a correction's record is. So a
rebuild of the catalog from the storages, a restore from a backup older than the hold, and
every server start read the records; one found **active with no row** makes an active hold
again. Keeping data longer is the lesser error, so a restore from a backup made before a hold
was placed still keeps what the hold protects. A replica that does not answer when a hold is
placed is owed the record, kept in the database in the same transaction, and put there when
it answers; until then no purge removes anything from it and no switch to it swaps. A
primary that does not answer leaves no hold placed.

A relabel writes the records of the holds it moves at once. A storage that is removed, or a
replica that is detached, keeps no hold records of the tenant. After each start, retention
adopts the holds it finds on the storages (an active record with no row) before its first
disposal, so a disposal never runs ahead of a hold the database lost.

A **refused record** is a hold record whose MAC is missing, does not verify for this tenant,
or is not in the record's form. It makes no hold: anyone who can write to a storage could
put a file there. It is not passed over quietly. It is counted, named by its key, and
shown by a rebuild's tally, by a restore's report and by the server's log at start. Treat
one as a sign that somebody wrote to the storage, or that a storage holds files of another
installation, and look into it. The weakness runs the other way too: a hold record is lost
with a storage rolled back to before it was written.

## Quarantine

A tenant's status warns when held files age in quarantine past `quarantine.warn-age` (30
days) or grow past `quarantine.warn-bytes`; the settings only warn and remove nothing. A
retention rule that removes held files by age is not offered yet.

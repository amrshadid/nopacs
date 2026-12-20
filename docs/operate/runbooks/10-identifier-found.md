# Runbook 10: An identifier is found after archiving

<!-- description: A name is found in de-identified data already in nopacs: stop more from coming, find every copy, learn who read it, remove it for good, and prove it. -->

[Documentation index](../../README.md) · Before: [09 Upgrade](09-upgrade.md) · [The limits of de-identification](../../reference/deidentification-support.md) · [Where originals are kept](../../concepts/originals.md) · [Correcting archived data](../../use/correcting.md)

## Goal

A name was found in an archived study. At the end no more arrive, the name is
gone from every copy the archive holds, and you know who may have seen it.

The example: somebody typed a name into the series description, "T1 repeat for
Okafor". The profile of [runbook 04](04-test-a-profile.md) keeps that element.

## Before you start

- An administrator of the tenant.
- **Tell the person who answers for privacy now**, not at the end. Your site's
  rules say what must be reported, and by when. This page does not.
- Do not write the name into a chat, a ticket or the `--reason` of a command:
  reasons are kept as long as the tenant. Write "a name in a description".

Two studies are needed to follow the example:

```sh run
storescu -aet PRISMA1 -aec NOPACS +sd archive.example.org 11112 /srv/samples/typed
until [ "$(nopacs catalog studies lab1 --json | jq '.studies | length')" = 3 ]; do sleep 2; done
```

## Steps

**1. Stop more from arriving** through the same profile. The scanner keeps its
studies and sends them later:

```sh run
nopacs receiver update lab1 scanner1 --enabled=false
```

**2. Find every place.** One study is seldom alone:

```sh run
nopacs search lab1 'SeriesDescription like "*Okafor*"' --all
nopacs search lab1 'SeriesDescription like "*Okafor*"' --all --refs > found.txt
```

The search knows only the indexed elements. On a directory storage you can also
look in the files themselves, which is slow on a large archive and does not see
into compressed pixels:

```sh run
grep -rl Okafor /srv/archive > files-before.txt
wc -l files-before.txt
```

Also look at all the values of that element, for other names:

```sh run
nopacs search lab1 --facet SeriesDescription
```

**3. Learn who read it.** Reads are in the audit log, by patient, study or
series, with the id of each key. `nopacs key list` says whose key it is:

```sh run
cut -d/ -f1 found.txt | sort -u | while read -r patient; do
  nopacs audit list --tenant lab1 --object "$patient" --all
done > who-read-it.txt
nopacs audit list --tenant lab1 --method SearchService/Search --all > who-searched.txt
nopacs job list lab1 --all
```

A search, or a list, shows descriptions too, but its entry names no patient. So
whoever searched in that time may have seen the name.

The jobs show what was sent to another archive. Copies that left, by a download or
a job, must be asked for: nothing here can reach them.

**4. Make a profile that removes it**, and try it on the sample:

```sh run
cat > research-2.json <<'DOC'
{"bases": ["annex-e/basic:2026d"],
 "rules": [
   {"name": "keep-weight", "selector": {"keyword": "PatientWeight"},
    "action": {"keep": {}}, "reason": "dose calculations need it"}
 ]}
DOC
nopacs profile create lab1 research --document research-2.json --expect-latest 1 --note "series description removed"
nopacs profile try lab1 --profile research@2 --changed-only --fail-on-held /srv/samples/typed > typed.txt
grep SeriesDescription typed.txt | sort -u
```

**5. Clean what is archived.** First see what would change, then do it. Every file
that changes gets a new revision without the element; the rest stays as it is:

```sh run
nopacs deid rerun lab1 --profile research@2 --reason "a name in a description" --preview --wait
nopacs deid rerun lab1 --profile research@2 --reason "a name in a description" --wait
```

Nobody can read the old revisions any more, but **their bytes are still on the
storage**, for 7 days unless you changed `delete.grace`.

**6. Remove the old bytes now**, once you have looked at a cleaned study. There is
no undo after this:

```sh run
nopacs correction list lab1 --state committed
nopacs correction list lab1 --state committed --all --json |
  jq -r '.corrections[] | select(.reason | startswith("profile re-run research@2 ")) | .id' > to-purge.txt
while read -r id; do nopacs correction purge lab1 "$id" --wait --yes; done < to-purge.txt
```

The second command takes only what step 5 made: other corrections in the list may
be somebody's delete that they still want to undo.

If the name is in the **pixels**, or in an element the rerun cannot change, delete
the study instead and let the scanner send it again through the new profile. The
preview shows everything the delete would take:

```sh run
PATIENT=$(cut -d/ -f1 found.txt | head -1)
nopacs correction delete lab1 "$PATIENT" --reason "a name in a description" --preview
```

Then the same without `--preview`, and `nopacs correction purge` for that one. The archive refuses the
same study when it comes again, until you
[allow it](../../use/correcting.md#letting-data-arrive-again).

**7. Open the receiver again** with the new profile. It takes a version only after
a trial on the last files it received:

```sh run
nopacs receiver try-profile lab1 scanner1 --profile research@2
nopacs receiver update lab1 scanner1 --profile research@2 --enabled
```

**8. What the commands above did not reach.** Go through the list:

| Copy | What to do |
|---|---|
| Replicas of the storage | Nothing: the purge waits until each one has removed it |
| A bucket that keeps versions, or has an object lock | `nopacs correction show lab1 <id>` says per storage: `removed`, `hidden` or `retained`. Only `removed` is gone |
| **Copies of the storages**, snapshots, the spare machine of [runbook 08](08-back-up-and-restore.md) | They still hold the old files. Remove them, or let them run out, and write down when |
| Backup files | They hold no images. The records in them may hold labels and reasons |
| Downloads, other archives, notebooks | Ask each person and site of step 3, and keep the answer |
| Profiles of other tenants | The same element may be kept there too |

## Check it worked

The search finds nothing, also not in the files on the disk, and every purge is
done:

```sh check
nopacs search lab1 'SeriesDescription like "*Okafor*"' --count
grep -rl Okafor /srv/archive || echo "not on the disk"
nopacs correction list lab1 --json | jq -r '.corrections[].state' | sort | uniq -c
```

```text
no series match
nopacs: 0 series in all
not on the disk
2 CORRECTION_STATE_PURGED
```

## If it fails

| What you see | Cause and cure |
|---|---|
| The rerun ends `partial` | `nopacs job failures lab1 <id>` lists each file with its reason: a hold, or a value that only the original could give. Delete those studies instead |
| `HELD` | A [legal hold](../../use/retention.md#holds) covers the data. Ask the person who placed it |
| A correction stays in `purging` | A storage or a replica does not answer. It goes on by itself when it does |
| The receiver refuses the profile: `was not tried`, or the trial held files | Read what the trial held, and make a better version. `--force` with `--force-reason` goes on all the same, and is logged |

## Undo

Before the purge, `nopacs correction undo lab1 <id> --reason ...` gives a study
back as it was, with the name. After the purge nothing does.

Afterwards, write down what happened: which element, since when, which studies,
who read them, when the purge ended. `nopacs audit export` gives the part of the
log that proves it. Then [try your profile](04-test-a-profile.md) on new samples
of every scanner.

All runbooks: [the documentation index](../../README.md#by-task).

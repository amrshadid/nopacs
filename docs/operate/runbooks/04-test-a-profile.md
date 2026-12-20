# Runbook 04: Test a de-identification profile

<!-- description: Write a NoPACs de-identification profile, try it on sample files from each of your scanners, and see what is removed, kept or held before data arrives. -->

[Documentation index](../../README.md) · Before: [03 Attach a storage](03-attach-a-storage.md) · Next: [05 The first study](05-receiver-and-first-study.md) · [Profiles](../../use/profiles.md) · [By kind of image](../../reference/deidentification-support.md)

## Goal

A profile named `research`, tried on real samples of your scanners, so that you
know what the archive will remove, keep and hold **before** the first study
arrives.

## Before you start

- [Runbook 03](03-attach-a-storage.md) is done.
- **Sample files: at least one study from each scanner and each kind of exam**,
  here in `/srv/samples`. They hold real identities: keep them on an encrypted
  disk, and delete them after.
- The rules of your study or your ethics board: what must go, what may stay.
- An hour with the person who answers for privacy.

## Steps

**1. Write the profile.** It starts from the standard's basic profile, which
removes almost everything, and keeps two more elements:

```sh run
cat > research.json <<'DOC'
{"bases": ["annex-e/basic:2026d"],
 "rules": [
   {"name": "keep-weight", "selector": {"keyword": "PatientWeight"},
    "action": {"keep": {}}, "reason": "dose calculations need it"},
   {"name": "keep-series-description", "selector": {"keyword": "SeriesDescription"},
    "action": {"keep": {}}, "reason": "readers choose series by it"}
 ]}
DOC
nopacs profile create lab1 research --document research.json --note "basic, weight and series description kept"
```

**Each element you keep is a risk you take.** Staff type names into descriptions.
[Runbook 10](10-identifier-found.md) shows what happens then.

**2. Read in plain words what it does.** The first page is the summary; the long
list after it has each rule with its reason:

```sh run
nopacs profile describe lab1 research > what-it-does.txt
```

**3. Try it on the samples.** Nothing is stored in the archive. Only elements
that change are listed, without their values. The last lines have the result:

```sh run
nopacs profile try lab1 --profile research@1 --changed-only /srv/samples/ct > ct.txt
tail -4 ct.txt
```

To see the values too, add `--show-values`. That is recorded in the audit log.

**4. Try the other samples**, one kind after the other. Here is an ultrasound
image:

```sh run
nopacs profile try lab1 --profile research@1 --changed-only /srv/samples/us
```

It would be **held**: such images often have the patient's name in the picture
itself. To let them in, describe the area to cover for each device
([pixel templates](../../use/pixel-templates.md)).

**5. Look at what stays**, not only at what goes: run step 3 without
`--changed-only`, and read every element of one file with the person who answers
for privacy.

## Check it worked

The samples you want in would be archived. `--fail-on-held` ends with status 5
when one would not:

```sh check
nopacs profile try lab1 --profile research@1 --changed-only --fail-on-held /srv/samples/ct > result.txt && echo "all archived"
nopacs profile try lab1 --profile research@1 --changed-only --fail-on-held /srv/samples/us > result.txt || echo "held, exit $?"
```

```text
all archived
nopacs: 1 of 1 files would be held, and 0 depend on a lookup table
held, exit 5
```

This says what **the program** finds. It does not find a name in the pixels of an
X-ray, or a name that is nowhere else in the file
([the list of limits](../../reference/deidentification-support.md)). Look at the
pictures too.

## If it fails

| What you see | Cause and cure |
|---|---|
| The profile is refused | The message names the line and the rule. `nopacs profile validate --help` checks a file before you store it |
| `burned_in_risk` | The kind of image may have text in its pixels: step 4 |
| `residual_value` | A value that was removed is still somewhere else in the file. The result names the element: add a rule for it |
| `pixel_text_unsearched` | A compressed video or a rare compression: the program cannot look inside ([which ones](../../reference/deidentification-support.md#by-transfer-syntax)) |

## Undo

Nothing to undo: no receiver uses the profile yet. A stored version never
changes. A better one becomes `research@2`:
`nopacs profile create lab1 research --document research-2.json --expect-latest 1`.

Next: [05 A receiver and the first study](05-receiver-and-first-study.md).

# Runbook 06: Read, search and download

<!-- description: Find a study in NoPACs, read its DICOM header, download it as a checked package, and open it with another DICOM tool, with a reader's key. -->

[Documentation index](../../README.md) · Before: [05 The first study](05-receiver-and-first-study.md) · Next: [07 Daily checks](07-daily-checks.md) · [Searching](../../use/searching.md) · [Reading](../../use/reading.md)

## Goal

A researcher finds a study, reads its header, and takes it to their computer with
proof that each file arrived whole. All of it with a **reader** key.

## Before you start

- [Runbook 02](02-tenant-and-access.md), step 4, is done on this computer: the
  server and the key are saved as `lab1`.
- [Runbook 05](05-receiver-and-first-study.md) is done: there is a study.
- Free space for the download. `--plan` in step 4 says how much.

## Steps

**1. Who am I, and what may I do?**

```sh run user
nopacs whoami
```

**2. Search.** A condition names DICOM elements. The result is series, unless you
ask for another level:

```sh run user
nopacs search lab1 'Modality == "CT"'
nopacs search lab1 'has series (Modality == "CT")' --level study --count
```

**3. Read a header** without downloading the file:

```sh run user
SERIES=$(nopacs search lab1 'Modality == "CT"' --refs | head -1)
nopacs series show lab1 "$SERIES" --metadata > header.txt
grep -E 'Modality|PatientWeight|SliceThickness' header.txt
```

**4. See what a download would hold**, then take it. `bagit` is a folder with a
list of checksums, which other programs can check too:

```sh run user
nopacs dataset download lab1 "$SERIES" --out ./first-study --layout bagit --plan
nopacs dataset download lab1 "$SERIES" --out ./first-study --layout bagit --quiet
```

If the connection breaks, run the same line again: it goes on where it stopped.

For a viewer, notebooks and other programs:
[DICOMweb](../../api/dicomweb.md), [Python and TypeScript](../../api/clients.md).

## Check it worked

The checksums agree, by a program that is not NoPACs, and the server still has
the same files:

```sh check user
( cd first-study && shasum -a 256 -c manifest-sha256.txt )
nopacs dataset check lab1 ./first-study
```

```text
data/….dcm: OK
data/….dcm: OK
data/….dcm: OK
3 present, 0 changed, 0 missing, of 3 files in first-study/manifest-sha256.txt
```

The files open in another DICOM tool, and hold no name of the patient:

```sh check user
find first-study -name '*.dcm' -exec dcmdump -q +P PatientName +P PatientWeight {} +
```

```text
(0010,0010) PN (no value available)  …  PatientName
(0010,1030) DS […]                    …  PatientWeight
…
```

## If it fails

| What you see | Cause and cure |
|---|---|
| `the key may not do this` | The key has no role in this tenant: `nopacs whoami` |
| `the request carries no valid key` | The key has ended or was revoked. Ask for a new one |
| The search finds nothing | The study may be held, not archived: ask an operator for `nopacs quarantine list lab1` |
| `unknown attribute keyword` | A typing error. `nopacs search attributes lab1` lists the elements a search knows |
| The download stops with a full disk | Free some space and run the same line again |

## Undo

```sh undo user
rm -r ./first-study header.txt
```

The audit log keeps the record that it was downloaded, by whom and when.

Next: [07 Daily checks](07-daily-checks.md).

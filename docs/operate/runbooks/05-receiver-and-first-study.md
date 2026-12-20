# Runbook 05: A receiver and the first study

<!-- description: Open a DICOM receiver in NoPACs for one scanner, send a first study, follow it into the archive, and decide about a file that was held. -->

[Documentation index](../../README.md) · Before: [04 Test a profile](04-test-a-profile.md) · Next: [06 Read and download](06-read-search-download.md) · [Receiving](../../use/receiving.md)

## Goal

A port where one scanner may send, the first study de-identified and archived,
and a held file decided.

## Before you start

- [Runbook 04](04-test-a-profile.md) is done, with samples of this scanner.
- From the scanner's service engineer: its **AE title** (here `PRISMA1`) and its
  network (here `10.20.0.0/24`).
- The firewall lets the scanner reach the port, here 11112.
- `storescu` from [dcmtk](https://dicom.offis.de/dcmtk), to play the scanner.

## Steps

**1. Say which port the tenant may open:**

```sh run
nopacs setting set receiver.ports 11112 --tenant lab1
```

**2. Make the receiver.** It accepts one AE title from one network, and closes a
study when nothing has arrived for ten seconds. For a real scanner leave the
quiet period out: the default suits one.

```sh run
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
  --allow-aet-from PRISMA1@10.20.0.0/24 --profile research@1 --quiet-period 10s --enabled
until nopacs receiver show lab1 scanner1 | grep -q 'Health: *up'; do sleep 1; done
```

An AE title is not a password: anyone in that network can use it. When the
scanner can do TLS with a certificate, use it
([how](../../use/receiving.md)).

**3. Send a sample study**, from a machine in the scanner's network:

```sh run
storescu -aet PRISMA1 -aec NOPACS +sd archive.example.org 11112 /srv/samples/ct
```

**4. Wait until it is archived:**

```sh run
until nopacs reception list lab1 --step done | grep -q scanner1; do sleep 2; done
nopacs reception list lab1
```

**5. Send a file that is held**, to learn what it looks like. This is the
ultrasound image of runbook 04:

```sh run
storescu -aet PRISMA1 -aec NOPACS +sd archive.example.org 11112 /srv/samples/us
until nopacs quarantine list lab1 --state held | grep -q burned; do sleep 2; done
nopacs quarantine list lab1 --state held
```

**6. Decide.** A held file is in no search and no download. Either make it
possible to archive it (a pixel template, a new profile) and
[try it again](../../use/receiving.md#what-a-person-can-do-about-it)
(`nopacs quarantine release`), or reject it with a reason:

```sh run
HELD=$(nopacs quarantine list lab1 --state held --json | jq -r '.files[0].id')
nopacs quarantine show lab1 "$HELD"
nopacs quarantine reject lab1 "$HELD" --reason "test image, not a study" --yes
```

**7. Now the real scanner.** Let the engineer add the archive: its address, port
11112 and the called AE title `NOPACS`. Run its connection test (C-ECHO), then
send one study of a phantom and repeat the check below.

## Check it worked

One study is in the catalog, and no file waits:

```sh check
nopacs catalog studies lab1
nopacs quarantine list lab1 --state held
```

```text
PATIENT  STUDY  VISIT  VISIT NO  STUDY DATE  MODALITIES  SERIES  INSTANCES  SIZE  RECEIVER  ARCHIVED
pat-…    stu-…  1      1         -           CT          1       3          …     scanner1  …
nopacs: 1 study in all
no files are quarantined
```

The sample's patient name is in no file of the storage:

```sh check
grep -rl 'Sample^One' /srv/archive || echo "not on the disk"
```

```text
not on the disk
```

## If it fails

| What you see | Cause and cure |
|---|---|
| The scanner says "association rejected" | The AE title or the address is not on the list: `nopacs receiver show lab1 scanner1` names the last caller it refused |
| The scanner says "connection refused" | The receiver is not enabled, or the firewall is closed: `nopacs receiver show lab1 scanner1` |
| The reception stays `receiving` | The quiet period is not over: files still arrive, or the scanner keeps the connection open |
| The reception is `failed` | `nopacs reception show lab1 <id>` has the step and the reason. The files are safe: cure the cause, then `nopacs reception retry lab1 <id>` |
| Every file is held | The profile does not fit the scanner: back to [runbook 04](04-test-a-profile.md) |

## Undo

Close the port; what is archived stays:

```sh undo
nopacs receiver update lab1 scanner1 --enabled=false
```

A study that should not be there:
[take it out](10-identifier-found.md).

Next: [06 Read, search and download](06-read-search-download.md).

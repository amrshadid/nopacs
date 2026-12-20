# Runbook 07: Daily checks

<!-- description: The ten-minute daily check of a NoPACs archive: the server, held files, failed receptions, storages, the audit log, backups and keys that end. -->

[Documentation index](../../README.md) · Before: [06 Read and download](06-read-search-download.md) · Next: [08 Back up and restore](08-back-up-and-restore.md) · [What to watch](../signals.md)

## Goal

Ten minutes each morning to see that studies arrive, nothing waits for a person,
and last night's backup is there.

## Before you start

- A terminal on the server, as in [runbook 01](01-install-for-production.md),
  step 6.
- The alerts of [what to watch](../signals.md#alert-on-these) are set up. This
  page does not replace them: nobody looks at night.

## Steps

**1. Does it serve, and is each tenant ready?**

```sh run
nopacs health
nopacs tenant list
nopacs tenant status lab1
```

In the status, look for a receiver that is not `up`, and for a line that begins
with `WARNING`.

**2. Does a file wait for a decision?** A held file is an original, with the
patient's name in it. Do not let them collect
([why](../../concepts/originals.md)):

```sh run
nopacs quarantine list lab1 --state held
```

Decide each one as in [runbook 05](05-receiver-and-first-study.md), step 6.

**3. Did a reception or a job fail?**

```sh run
nopacs reception list lab1 --step failed
nopacs job list lab1 --state failed --state partial --since 2d
```

Remove the cause, then `nopacs reception retry` or `nopacs job retry`.

**4. Is every stored file whole?** The server reads all files again, little by
little. A finding is a damaged or missing file:

```sh run
nopacs job findings lab1
nopacs storage status lab1
df -h /srv/archive /var/lib/nopacs
```

**5. Who was refused?** A few are normal: a typing error, an old key. Many from
one address are not.

```sh run
nopacs audit list --tenant lab1 --outcome refused --since 24h
```

**6. Is there a backup younger than 36 hours?** No line means no:
[runbook 08](08-back-up-and-restore.md).

```sh run
find /var/backups/nopacs -name 'nopacs-*.backup' -mmin -2160
```

**Once a week**, also look at what ends soon: keys, and the certificate.

```sh run
nopacs key list
openssl x509 -enddate -noout -in /etc/nopacs/cert.pem
```

## Check it worked

The audit log is whole: nobody changed or removed an entry of what was done
yesterday. Check the installation's log and each tenant's:

```sh check
nopacs audit verify
nopacs audit verify --tenant lab1
```

```text
Log:             the installation's audit log
Status:          verified: …
…
Log:             the audit log of tenant lab1
Status:          …
…
```

`verified` is what you want. New entries are sealed every few minutes: those still
waiting are counted as `Unsealed`, and a log of the first minutes says `nothing
verified yet`.

And nothing waits:

```sh check
nopacs quarantine list lab1 --state held
nopacs reception list lab1 --step failed
nopacs job findings lab1
```

```text
no files are quarantined
no receptions found
no findings found
```

## If it fails

| What you see | Cause and cure |
|---|---|
| `nopacs health` does not answer | `systemctl status nopacs`, then [when it does not answer](../health.md#when-it-does-not-answer) |
| A tenant is not `ready` | `nopacs tenant show lab1` has the reason. A database that is back is found again in about 30 seconds |
| A finding | [Repair it from a replica](../replicas.md), or ask for the file again. Then look at the disk |
| `NOT intact` from `audit verify` | Somebody or something changed the log. Change nothing, keep a copy, and tell the person who answers for security |
| The disk is nearly full | Receivers stop at `storage.reserve` (the larger of 10% and 10 GiB unless changed). Add space before that |

## Undo

Nothing to undo: these commands only read.

Next: [08 Back up, and rehearse a restore](08-back-up-and-restore.md).

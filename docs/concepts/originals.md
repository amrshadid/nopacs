# Where identifying originals can be

<!-- description: Every place where a file with the patient's identity can be in a nopacs installation, for how long it stays there, who can read it, how to clear it. -->

[Documentation index](../README.md) · [De-identification](deidentification.md) · [The lifecycle of a file](lifecycle.md) · [The security model](security.md) · [Correcting archived data](../use/correcting.md)

An **original** here is a file, or a value of a file, as the sender sent it: with
the patient's name, numbers and dates. A receiver that de-identifies keeps the
original for a short time only. This page lists every place where one can be, so
you can protect each place and answer for it.

**The short answer**, for a tenant whose receivers all de-identify: in the
incoming area until the study is archived, and in quarantine until a person
decides. Nothing ends the quarantine by itself.

```mermaid
flowchart LR
    s["Sender"] --> i["Incoming area<br/>original, minutes"]
    i --> a["Archive<br/>de-identified"]
    i -- "held" --> q["Quarantine<br/>original, until a person decides"]
    q -- "released" --> a
    q -- "rejected" --> x["Removed"]
```

## Files

| Place | How long | Who can read it | How to clear it |
|---|---|---|---|
| **Incoming area**, `incoming/` in the data directory | Until the study is archived and verified: the receiver's quiet period (60 seconds unless changed) and the work after it. Longer when the storage does not answer | The system user of the server, and whoever reads its disk. No method of the API serves these files | By itself. A reception that failed keeps its files until `nopacs reception retry` or `discard` |
| **Quarantine**: the held files, in the same folder | **Until a person releases or rejects each one.** There is no automatic end | As above. An operator of the tenant can see a held file's header; its values are shown only on request, and that is logged. A masked key never can | `nopacs quarantine reject <tenant> <id> --reason ...` |
| **The storage of a tenant that archives as received** | As long as the data is kept | Every key with the reader role on the tenant, except masked keys | [A delete](../use/correcting.md#delete), then its purge |
| **Replicas** of such a storage | The same | As the storage | The purge reaches every replica |
| **Older versions in a bucket** | Until the purge, or the end of the bucket's object lock | Whoever can read the bucket | The purge deletes the versions unless the storage says to keep them; it records what it could not delete |
| **Deleted data waiting for its purge** | `delete.grace`: 7 days unless changed | Nobody through the server; whoever reads the disk | `nopacs correction purge <tenant> <id>` |
| **A directory you import from** | nopacs never changes it | Your own rules | You do |

Is a tenant allowed to archive as received? It is not, unless an administrator
of the installation allowed it:

```sh
nopacs setting get receiver.allow-as-received --tenant lab1
nopacs receiver list lab1        # what each receiver does with what it takes
```

## Values in the database

A de-identifying receiver never puts the original header in the catalog. What
the databases hold:

| Value | In what form | For how long |
|---|---|---|
| Who a patient or study is, so that a later arrival gets the same label | Keyed hashes and sealed values | As long as the tenant |
| Codes of a [lookup table](../use/profiles.md#find-a-patient-from-its-identifier-and-fill-lookup-tables) | The value as a keyed hash; the code as it is | Until you remove it |
| A held or waiting file's UIDs as received | As they are. Masked keys do not see them | With the reception's or quarantine's record |
| The scanner's maker, model and station name of a de-identified series, as received | Sealed | As long as the series |
| Patients and orders of the [worklist](../use/worklist.md) | Sealed | `worklist.keep` after the study arrives |
| The catalog and the search tables of a tenant that archives as received | As they are | As long as the data |

"Sealed" means encrypted with the key file of the installation. Whoever has the
key file **and** the databases can open the sealed values, and can work out
whether a known patient number is in the archive.

Postgres and SQLite can keep removed rows on the disk for some time. Encrypt the
disks of the databases.

The log, the events and the audit log carry the archive's own labels, never
original names or numbers ([the security model](security.md)). An exception is
yours: a label rule that writes a Patient ID as it is (`{PatientID}`), on a
receiver that archives as received, puts it everywhere the label goes. Such a
rule is refused unless the person setting it says so (`--allow-identifying-labels`, or
`allow_identifying_labels` in the API), the audit entry names the
placeholders, and `receiver show` warns of it
([naming rules](../use/receiving.md#naming-rules)).

## Copies outside the archive

nopacs cannot reach these. Keep a list of them.

- **Backups**: encrypted, and they hold the databases, not the image files. An
  original that was deleted later is still described in an older backup of a
  tenant that archives as received, until you delete that backup.
- **A copy of the data directory** holds the incoming area and the quarantine.
- **What was sent on** to a PACS, and what a person downloaded. The preview of a
  delete says how many instances each sender sent.
- **The scanner, the PACS or the folder** the files came from.
- **Files made by a trial**: `nopacs profile try` writes nothing to the server,
  but your sample files are originals.

## What to do about it

1. Put the data directory on an **encrypted disk** of its own, readable by the
   server's user only. That is where originals are in every installation.
2. Look at the quarantine each day ([the daily
   checks](../operate/runbooks/07-daily-checks.md)). Give the review to a named
   person, with the operator role.
3. Keep tenants that archive as received apart from those for research, and give
   few keys to them.
4. When an identifier is found in the archive after all, follow
   [the runbook](../operate/runbooks/10-identifier-found.md).

## How this was checked

`make prove-deid` plants names, numbers and dates in public files, sends them
through de-identifying receivers, and searches the archived files, the
databases and the logs for them. `make prove` searches the databases, files and
logs for secrets. How long an original stays is the settings' doing
([settings](../reference/settings.md)); it is not timed by a check.

# The lifecycle of a file

<!-- description: What happens to a DICOM file in NoPACs, from landing to a verified series: three facts and six dimensions you can check, and what you can rely on. -->

[Documentation index](../README.md) · [What an archive is made of](archive.md) · [A reception, end to end](../use/receiving.md) · [Correcting archived data](../use/correcting.md)

A file in NoPACs is not simply "stored" or "not stored". You can ask three
plain questions about an instance (did it land, is it archived, is it protected)
and, beyond them, six more that the archive answers on their own. No one word
says they all hold. This page names each question, says what the archive
answers, and shows where you can see the answer. An *instance* is one DICOM
file; [what an archive is made of](archive.md) defines the other words.

The path of a file from a sender to a verified series, with the places it can be
held back:

```mermaid
flowchart TD
    sender["Scanner or sender"] --> receiver["Receiver<br/>admits only callers it lists"]
    receiver --> incoming["Incoming area<br/>written whole and synced"]
    incoming -. "only now" .-> told["Sender is told: received"]
    incoming --> header{"Header<br/>readable?"}
    header -->|"no"| quarantine["Quarantine<br/>with its reason and its bytes"]
    header -->|"yes"| identify["Complete after the quiet period,<br/>then identify: labels from the naming rule"]
    subgraph archive["The archive step"]
        deid["De-identify by the receiver's profile<br/>(when it has one)"] --> check{"Check after:<br/>removed values gone?"}
        check -->|"yes"| put["Put in the storage, read back,<br/>write sidecar and manifest"]
    end
    identify --> deid
    check -->|"a value found, or cannot show it is gone"| quarantine
    put --> catalog["Commit the series to the catalog"]
    catalog --> verify["Verify every object the manifest lists"]
    verify --> done["Done"]
    archive -.-> events["Events: each step writes its event<br/>in the same transaction as its effect"]
```

## Three facts about an instance

| Fact | Means | Where you see it |
|---|---|---|
| **Landed** | The file reached the incoming area whole, was synced to disk, and only then was the sender told it was received. From now on a crash loses nothing. | `nopacs reception show`, the tenant's status (the incoming bytes) |
| **Archived** | The file was put in its storage, read back and compared, and the catalog committed it. It is listed, readable and checked on every read. | `nopacs catalog`, `nopacs reception show` (step *verified*, *done*) |
| **Protected** | The file is verified on a second storage. A replica storage holds a second copy, and a series is protected once the replica is in step for it ([replicas](../operate/replicas.md)). | `nopacs replica list` |

The first two are in the pipeline described in [a reception, end to end](../use/receiving.md).
`nopacs reception show` and `MonitorService.GetStatus` say, for each reception, how
many files are received, archived and quarantined.

## Six dimensions

| Dimension | What the archive answers | What is built |
|---|---|---|
| **Reception** | Whether a file was refused, landed, held in quarantine (with its reason) or archived; which receiver, which caller, which import job | Built: receptions, quarantine, import outcome counts |
| **Identity and provenance** | Which tenant, patient, study, series and instance it is; which de-identification profile version made it, in what form and transfer syntax it was received, and by which version of the software | Built: the catalog, and a sidecar next to each series on its storage |
| **Publication** | Which revision of an instance is the current one, with its length, transfer syntax and SHA-256, and the manifest that commits it | Built: one transaction makes a change visible; a replace publishes a new revision |
| **Preservation** | How many copies there are, when each was last checked, and whether an object is online, damaged or missing | Partly built: the server's scrub re-reads every stored object against its checksum and marks a damaged instance so a read fails as data loss, never returning wrong bytes. Replicas with their backfill, repair, recall from an archive tier and a verification sample for tools outside the server are built ([replicas](../operate/replicas.md)). |
| **Distribution** | Which revision a send delivered and what the peer answered | Built: send jobs say, for each instance, sent, sent with a warning or refused, and why ([sending](../use/sending.md)) |
| **Disposition** | Whether it is active, hidden, awaiting purge or removed, and why | Partly built: delete, relabel, replace, edit and move (a study to another patient, or a merge), with a grace period and a record ([correcting](../use/correcting.md)). Holds and retention rules are built ([retention rules and holds](../use/retention.md)). |

## What a person can rely on

- **Once a sender is told success, the file is on the server's disk, and it is
  archived once.** The file and its name in the incoming area are synced before
  the answer; a crash after it leaves the file there, and the next start takes
  it on. Every later step is a unit of work held in the database that a crash
  runs again with no further effect, and a file sent again with the same bytes
  is archived once. Until it is archived the incoming area holds its only copy,
  on one local disk ([When a sender may delete its copy](../use/receiving.md#when-a-sender-may-delete-its-copy)).
- **A file the pipeline cannot take is held, not dropped.** It is in quarantine with
  its reason and its bytes until someone releases it or rejects it.
- **Nothing is archived de-identified wrongly.** A receiver that de-identifies
  checks the result for the values the profile removed, and holds the file when it
  cannot show they are gone.
- **A read is checked.** Every file read back is compared with the checksum in the
  manifest as it streams; a mismatch is an error (`DATA_LOSS`), not wrong bytes.
- **Nothing is deleted from a storage without a recorded reason** and, for a
  delete, a grace period in which it can be undone.

## What is weak

A replica storage keeps a second copy of a tenant's files, but only if you attach
one, and it protects only as far as it is apart from the primary: a replica on the same
disk or in the same bucket is lost with it ([replicas](../operate/replicas.md)). The
copy is asynchronous, so a series not yet in step has only its primary's copy. A
scrub finds damage, and a repair mends it from a replica in step, by a person or, with
`replica.repair = auto`, by the server; with no replica, or none that holds a good copy,
damage is found and not mended, and the way left is to send the file again
([correcting](../use/correcting.md)). The scrub reads every byte, so it costs reads on
every storage, and no speed of it is measured yet ([scrub
coverage](../operate/scrub-coverage.md)). Retention rules and holds are built
([retention](../use/retention.md)); a rule that removes held quarantined files by age
is not offered, and whether a rule meets a law or a contract is the institution's to
judge. A replica does not hold the databases: that is the job of the
[backup](../operate/backup.md), which leaves the storages to their own tools.

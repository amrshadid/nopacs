# Recipe: NoPACs in front of XNAT

<!-- description: Try NoPACs beside an XNAT server, then in front of it, forwarding each study to XNAT without changing XNAT. -->

[Documentation index](../../README.md) · [Receiving](../receiving.md) · [Sending data on](../sending.md) · [Routing](../routing.md) · [Knowing a study has arrived](../study-complete.md)

A lab that runs [XNAT](https://www.xnat.org) can try NoPACs without changing
how its studies reach XNAT: first **beside** it, receiving a copy of what the
scanner sends, then **in front of** it, receiving everything and forwarding
each study on to XNAT. Nothing here changes XNAT; at each step the scanner, or
NoPACs, sends XNAT the same DICOM it receives today.

The names below are examples: tenant `lab1`, a scanner calling as `PRISMA1`
from `10.20.0.0/24`, XNAT's DICOM receiver at `xnat.lab.example` port `8104`
with the AE title `XNAT`. An administrator of the installation runs the
`setting set` lines and `sender update --allow-identified`; an admin of the
tenant runs the rest.

## The tenant, once

```sh
nopacs tenant create lab1
nopacs setting set storage.directory-roots "fast=/srv/nopacs/fast"
nopacs setting set receiver.ports 11112-11113 --tenant lab1
nopacs storage create lab1 main --type dir --root fast --path mri
```

`storage.directory-roots` names the directories on the server that storages
may use; `receiver.ports` allots the tenant its DICOM ports
([running NoPACs](../../operate/running.md#make-a-tenant-that-receives)).

## Step 1: beside XNAT

NoPACs receives a copy and de-identifies it, while XNAT keeps receiving from
the scanner as it does now. Make a profile (here PS3.15 Annex E's Basic
Profile; see [profiles](../profiles.md)) and a receiver that uses it:

```sh
echo '{"bases": ["annex-e/basic:2026d"]}' > basic.json
nopacs profile create lab1 basic --document basic.json
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
    --allow-aet-from PRISMA1@10.20.0.0/24 --profile basic@1 --enabled
```

Then send it a copy, one of two ways:

- **The scanner sends to both.** Add NoPACs to the scanner's DICOM
  destinations (AE title `NOPACS`, the server's address, port `11112`) and
  send each study to XNAT and to NoPACs, or set the scanner to send to both
  on its own.
- **XNAT forwards a copy.** Where your XNAT already sends studies on by
  C-STORE (a plugin or a site script of yours), point it at the same
  destination, and admit XNAT's calling AE title and address on the receiver
  in place of the scanner's:
  `nopacs receiver update lab1 scanner1 --allow-aet-from XNAT@192.0.2.10/32`.

Compare what arrives with what XNAT holds: `nopacs catalog studies lab1`
lists the studies, `nopacs study ingest lab1 <patient>/<study>` what each
arrival brought, and `nopacs quarantine list lab1` what was held and why
([a reception, end to end](../receiving.md)).

## Step 2: in front of XNAT

The scanner now sends only to NoPACs, which archives each study and sends it
on to XNAT. For XNAT to receive what it receives today, the identified study
as the scanner wrote it, this receiver keeps files **as received**: that is
the installation's choice, so an installation admin allows it on the tenant,
allows XNAT as a destination, and marks the sender as one that may receive
identified data ([what a sender may send](../sending.md#what-a-sender-may-send)):

```sh
nopacs setting set receiver.allow-as-received true --tenant lab1
nopacs setting set sender.destinations "xnat.lab.example ports=8104"
nopacs sender create lab1 xnat --type dimse --host xnat.lab.example --port 8104 \
    --called-aet XNAT --calling-aet NOPACS --enabled
nopacs sender update lab1 xnat --allow-identified
nopacs sender test lab1 xnat
```

XNAT must admit NoPACs' calling AE title (`NOPACS`) on its receiver.
`sender test` says in plain words whether XNAT answered. Then the receiver:

```sh
nopacs receiver create lab1 front --storage main --port 11113 --aet NOPACS \
    --allow-aet-from PRISMA1@10.20.0.0/24 --as-received --forward-to xnat \
    --quiet-period 2m --enabled
```

and point the scanner at it (port `11113`) in place of XNAT.

**What is forwarded is what NoPACs archived.** With `--as-received` that is
the identified study, byte for byte as it arrived. A receiver that
de-identifies (`--profile`) forwards the de-identified study instead, which
XNAT then receives with the profile's labels and dates. Archiving a
de-identified copy while forwarding the original bytes is not available.

### Which XNAT project a study goes to

NoPACs sends the bytes it archived, so XNAT files a study into a project just
as it did when the scanner sent it there: by the AE title the study is sent to
(where your XNAT has a receiver per project), or by the DICOM elements its
project rule reads (depending on its configuration, such as Study
Description, Accession Number, or a `Project:` line in Patient Comments or
Study Comments).

To choose the project in NoPACs instead, make one sender per XNAT AE title
and a routing rule set whose forward rules pick the sender
([routing](../routing.md)). The receiver then forwards by its rules, so leave
`--forward-to` empty (`--forward-to ""`): its senders would receive every
study as well.

```sh
nopacs sender create lab1 xnat-neuro --type dimse --host xnat.lab.example --port 8104 \
    --called-aet NEURO --calling-aet NOPACS --enabled
nopacs sender create lab1 xnat-cardio --type dimse --host xnat.lab.example --port 8104 \
    --called-aet CARDIO --calling-aet NOPACS --enabled
nopacs sender update lab1 xnat-neuro --allow-identified
nopacs sender update lab1 xnat-cardio --allow-identified
cat > projects.json <<'RULES'
{"forwardRules": [
  {"name": "neuro", "when": "StudyDescription prefix \"NEURO\"", "senders": ["xnat-neuro"]},
  {"name": "cardio", "when": "Modality == \"CT\" and BodyPartExamined == \"HEART\"", "senders": ["xnat-cardio"]}
 ],
 "comment": "XNAT projects by study"}
RULES
nopacs receiver update lab1 front --forward-to ""
nopacs route create lab1 front projects.json --activate
nopacs route hits lab1 front
```

A condition may also read the AE titles the study came with (`calling_ae`,
`called_ae`), so a scanner that already sends with one AE title per project
keeps its choice. No condition may read who the patient is (names, IDs, birth
dates). `route hits` counts what each rule forwarded.

## When XNAT receives a study

A study is forwarded once its reception is complete: when no file of it has
arrived for the receiver's **quiet period** (`--quiet-period`, 60 seconds
unless set, from 5 seconds to an hour), its files are archived, and one send
job per series starts. XNAT therefore receives a study about a quiet period
after its last file, plus the time to archive and send it. Set the quiet
period longer than the longest pause the scanner makes between the series of
one study; a series that arrives after the study was completed is a new
reception of the same study, forwarded on its own when it completes, and
XNAT adds it to the study it already holds by its Study Instance UID. See
[knowing a study has arrived](../study-complete.md).

## Watching it

| What | How |
|---|---|
| Forwards waiting or running | `nopacs job list lab1 --sender xnat --in-progress` |
| Why an instance was not sent | `nopacs job failures lab1 <job id>` (XNAT's DICOM status for each one it refused) |
| Whether XNAT answers | `nopacs sender show lab1 xnat` (its health), `nopacs sender test lab1 xnat` |
| Each study as it completes and each job as it moves | `nopacs tenant watch lab1 --type study-settled --type job-step --type sender-health` |
| What a study's arrivals brought | `nopacs study ingest lab1 <patient>/<study>` |
| What each forward rule sent | `nopacs route hits lab1 front` |

A platform that should hear the same without polling gets a webhook
([webhooks](../webhooks.md)), and its delivery log shows each attempt:

```sh
nopacs setting set webhook.destinations "platform.lab.example ports=443"
nopacs webhook create lab1 platform https://platform.lab.example/nopacs --type study-settled --type job-step
nopacs webhook deliveries lab1 platform
```

A sender that is down holds its jobs and fails nothing; when XNAT answers
again they go on ([sending data on](../sending.md#what-a-job-does-and-how-it-ends)).
An AI assistant with a masked key ([MCP](../mcp.md)) can help watch and tune
the receiver (its quiet period, its callers), but the server refuses it a
forward, a forward rule, any change of a sender, a receiver that keeps files
as received and the setting `receiver.allow-as-received`: whether identified
data enters the archive, and where it goes, stays a person's decision.

## Going back

To send straight to XNAT again, point the scanner back at XNAT and stop the
receiver: `nopacs receiver update lab1 front --enabled=false`. What NoPACs
archived stays, and so do the jobs' records.

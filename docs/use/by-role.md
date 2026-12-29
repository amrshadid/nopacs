# The archive by role

[Documentation index](../README.md) · [The command line](command-line.md) · [The security model](../concepts/security.md) · [The command line on another machine](../start/remote-cli.md) · [What an archive is made of](../concepts/archive.md)

This page is for a person who was given a key. It says what that key lets you do,
how to start, and the everyday tasks, with the commands. Pick your role in the
table and go to its section.

A **key** is the secret that proves who you are to the server; an administrator made
it for you and gave it to you in a file. A **grant** gives a key a **role** on one
**tenant** (one archive inside the installation) or on the **installation** (the
whole server). A key can hold different roles on different tenants. The four roles
from reader to admin each include the ones before them; the uploader role stands
apart and includes none of them:

| Role | In one line |
|---|---|
| **reader** | looks: finds and reads studies, downloads, watches receptions and jobs |
| **writer** | a reader that may also send files in through the API, and keeps the worklist |
| **operator** | a writer that may also run jobs, decide on quarantined files, and retry receptions |
| **admin** | an operator that may also change the tenant's configuration, grants, corrections and holds. On the installation: tenants, keys, installation settings, backups |
| **uploader** | a key that can only upload: stores through the STOW receiver that lists it and follows what became of its own files, and reads nothing else ([a key that can only upload](../concepts/security.md#a-key-that-can-only-upload)) |

## I want to...

| I want to | Role needed | Command |
|---|---|---|
| see who I am and what I may do | any key | `nopacs whoami` |
| find studies by what their files hold | reader | `nopacs search lab1 'Modality == "CT"'` ([searching](searching.md)) |
| list patients, studies, series | reader | `nopacs catalog studies lab1` |
| see one study, and how it arrived | reader | `nopacs study show lab1 PATIENT/STUDY`, `nopacs study ingest lab1 PATIENT/STUDY` |
| look at a series' DICOM headers | reader | `nopacs series show lab1 PATIENT/STUDY/SERIES --metadata` |
| download a series, a study, a set | reader | `nopacs dataset download lab1 PATIENT/STUDY --out DIR` |
| download as a BagIt bag for preservation | reader | `nopacs dataset download lab1 PATIENT --out DIR --layout bagit` |
| download as a DICOM file-set (a DICOMDIR and DICOM/ files, for a disc or a viewer) | reader | `nopacs dataset download lab1 PATIENT --out DIR --layout media` |
| hand a tool a link that works for ten minutes | reader | `nopacs series link lab1 PATIENT/STUDY/SERIES` |
| read from a viewer or a script | reader | DICOMweb under `/tenants/lab1/dicom-web` ([DICOMweb](../api/dicomweb.md)) |
| upload a folder of DICOM files from my computer, and see what became of each | writer | `nopacs upload lab1 ./scans` ([uploading](uploading.md)) |
| write down exactly which images a set is, to cite or to train on | operator | `nopacs dataset snapshot create lab1 --search 'Modality == "CT"'` ([dataset snapshots](datasets.md)) |
| see what became of the images of a snapshot | reader | `nopacs dataset snapshot resolve lab1 ID` |
| store files through the API | writer | STOW-RS `POST .../studies` into a STOW receiver |
| add a scheduled procedure step to the worklist | writer | `nopacs worklist create lab1 --file STEP.json` |
| watch what is arriving | reader | `nopacs reception list lab1 --in-progress`, `nopacs tenant watch lab1` |
| settle a file that was held | operator | `nopacs quarantine list lab1`, `quarantine show`, `release` or `reject` |
| send a study on to a PACS | operator | `nopacs job create lab1 --sender NAME PATIENT/STUDY --wait` |
| retry a reception that failed | operator | `nopacs reception retry lab1 ID` |
| fix a wrong label, delete data, merge patients | admin | `nopacs correction relabel ...`, `correction delete ...` ([correcting](correcting.md)) |
| add a storage, a receiver, a route, a profile | admin | `nopacs storage create`, `receiver create`, `route create`, `profile create` |
| let another key use my tenant | admin on the tenant | `nopacs grant set KEY --role reader --tenant lab1` |
| read the tenant's audit log | admin | `nopacs audit list --tenant lab1` |
| check that the tenant's audit log was not changed | admin on the tenant | `nopacs audit verify --tenant lab1` |
| check that the installation's own audit log was not changed | admin on the installation | `nopacs audit verify` ([running](../operate/running.md#check-that-the-audit-log-was-not-changed)) |
| make a tenant, make keys, back up | admin on the installation | `nopacs tenant create`, `nopacs key create`, `nopacs backup create` |

A command that the key's role does not allow is refused (`permission denied`, exit
status 3) and changes nothing; `nopacs whoami` shows what the key holds. A command
that does not say a tenant takes the context's default tenant ([contexts](command-line.md#contexts)).

## Start here, whatever the role

An administrator gives you a key file, the server's address and, if the site runs its own
certificate authority, a CA certificate file. Put them where only you can read them
and save them as a **context**, a name for one way to reach one server:

```sh
chmod 600 ~/.nopacs/lab1.key
nopacs context add lab1 --server https://archive.example.org:8443 \
    --key-file ~/.nopacs/lab1.key --ca-file ~/.nopacs/ca.pem --tenant lab1
nopacs whoami
```

`context add` tests the key against the server before it saves anything, and prints
the caller and its grants (`SCOPE`, `ROLE`). `nopacs whoami` prints them again any
time. Getting `nopacs` onto your computer, and what each failure means, is in [the command
line on another machine](../start/remote-cli.md). On the server's own machine nothing
is needed: `nopacs` uses the local socket and acts as the administrator.

![The answer of nopacs whoami over the network: the key's holder, when it expires, the server, and the key's role on each scope](../images/screens/remote-whoami.svg)

`nopacs whoami --server ...` with a reader's key: the caller, the server and one row for each grant (here reader on the tenant lab).

**The terminal program.** `nopacs` with no arguments, in a terminal, opens screens for
the same tasks. Its menu and each tenant's screens are built from your grants: a
reader sees the catalog, search and downloads and not the screens that change
things. The line above the keys shows the command that does what the screen shows, so
it teaches the command line. `?` explains the screen, and `/` finds a place or an
action. Every change asks first and shows a preview where one exists
([the interactive program](command-line.md#the-interactive-program)).

![The home screen of the program started with a reader's key: only Tenants and Contexts are offered](../images/screens/reader-home.svg)

The home screen as a reader sees it: `nopacs` started with a reader's key over `--server`. The menu has only what the grants allow; no Keys, Settings or Audit log.

![The contexts screen: the saved context lab1 with its server, default tenant and a state of up](../images/screens/contexts.svg)

Contexts: on the home screen choose Contexts and press enter, then tab and choose check servers. Each saved server is asked whether it is up (before that, its state reads "not checked"); enter on a row switches to it, and tab, then make default, makes it the default that commands use.

## Reader

**May:** read everything a tenant holds, as it is archived: the catalog (patients,
studies, series, instances), search, DICOM headers, downloads and download links,
receptions and their progress, jobs and their results, a tenant's status and
settings, storages, receivers, senders and routes as listings, retention rules and
what is due. A reader on the installation lists every tenant and reads the
installation's settings.

**May not:** store anything, run or cancel a job, decide on a quarantined file, or change
any configuration. A reader may not read a quarantined file's header, nor filter
receptions or quarantine by a UID the sender gave, because that is a search for
a person's data ([quarantine](#operator)).

**Getting started:** the context above, then `nopacs catalog patients lab1` to see
what is there.

![A tenant's screen as a reader sees it: what it holds and its places, without the screens that change things](../images/screens/reader-tenant.svg)

A tenant as a reader sees it: on the home screen enter on Tenants, then enter on the tenant. The places that change things are not in the menu.

### Find studies

1. See what can be searched: `nopacs search attributes lab1` lists each field with an
   example.
2. Search, at the level you want (`series`, `study` or `patient`):

   ```sh
   nopacs search lab1 'Modality == "CT"' --count
   nopacs search lab1 'has series (Modality == "CT")' --level study --limit 20
   ```

   A value of a series (its modality, its description) is compared at the series level, so
   a search of studies names it inside `has series (...)`; the server says so when a
   condition is at the wrong level.
3. Or browse: `nopacs catalog studies lab1` and `nopacs catalog series lab1 PATIENT/STUDY`.

In the terminal program: a tenant, then choose search for a guided search or catalog for the catalog, and press enter.

![The search screen with one condition added, Modality is MR, and the command that does the same](../images/screens/search.svg)

Search: on a tenant's screen choose search and press enter; enter on an attribute, left and right to pick how to match, tab to the value, enter to add.

![The rows a search found](../images/screens/search-results.svg)

The result: tab on the search screen, then run and count. Enter opens a row.

![The catalog's patients](../images/screens/catalog-patients.svg)

Browsing instead: on a tenant's screen choose catalog and press enter; enter on a row goes down a level.
[Searching a tenant](searching.md) has the condition language.

### See a study

1. `nopacs study show lab1 PATIENT/STUDY`: its date, modalities, series, size, storage
   and receiver.
2. `nopacs study ingest lab1 PATIENT/STUDY`: every time it arrived, and what became of
   each file.
3. `nopacs series show lab1 PATIENT/STUDY/SERIES --metadata`: the DICOM header of every
   instance, each element by its name (`Series Description`), keyword, tag, VR and
   value; the terminal program labels each line of a header the same way.

Terminal program: the catalog, enter to go down a level, and on a series the actions (tab) have its record.

![A series' instances as a reader sees them: class, transfer syntax, whether the header is whole, and the selected instance's card](../images/screens/reader-instances.svg)

A series' detail: in the catalog, enter on a patient, a study and a series. Enter on an instance shows its header; tab opens what can be done to the row.

### Download a series or a dataset

1. See what a download would fetch, without fetching: add `--plan`.
2. Download. Each file is written next to its name only once its SHA-256 matches the
   one the server announced, and a second run skips what is whole:

   ```sh
   nopacs dataset download lab1 PATIENT/STUDY --out ./study --plan
   nopacs dataset download lab1 PATIENT/STUDY --out ./study
   nopacs dataset download lab1 PATIENT --out ./bag --layout bagit
   ```
3. A BagIt bag (`--layout bagit`, [RFC 8493](https://www.rfc-editor.org/rfc/rfc8493))
   is for handing a set on or keeping it; `nopacs dataset check lab1 ./bag` asks the
   archive later whether each file of the bag is still the archived one.

Terminal program: mark rows with space in the catalog or in search results, then
download the selection (a plan comes first). More: [the command line, "Downloading a
set"](command-line.md#downloading-a-set), [reading the archive](reading.md).

### Make download links

A link is a URL that fetches one file with no key, for a few minutes, so a browser or a
tool that cannot carry a key can read it. The server still checks your key's grant on
each fetch.

1. `nopacs series link lab1 PATIENT/STUDY/SERIES --lifetime 10m`
2. Give the printed URLs to the tool. They stop working by themselves.

More: [download links](links.md).

### Read through DICOMweb

A viewer or a script that speaks DICOMweb reads with the same key as a bearer token:

```sh
curl -s https://archive.example.org:8443/tenants/lab1/dicom-web/studies \
  --cacert ~/.nopacs/ca.pem -H "Authorization: Bearer $(cat ~/.nopacs/lab1.key)" \
  -H 'Accept: application/dicom+json'
```

A search that matches nothing, as on an empty tenant, answers `200` with an empty list (`[]`). [DICOMweb](../api/dicomweb.md) lists what is served.

## Writer

**May:** everything a reader may, and store files through the API (STOW-RS, into a
STOW receiver that lists the key), and keep the worklist: add, change and cancel the
scheduled procedure steps a modality is answered with.

**May not:** run jobs, release quarantined files, or change configuration.

A scanner or a PACS that sends over DICOM (C-STORE) does not hold a key: it is let in by
a receiver that lists its AE title and network, which an admin sets up
([a reception, end to end](receiving.md)). A writer's key is for a program or a person that
stores over HTTPS.

### Send files in

1. An admin makes a STOW receiver that lists your key and says how files are
   de-identified:
   `nopacs receiver create lab1 web --type stow --storage main --profile research@1 --allow-key KEYID --enabled`.
2. From a folder on your computer: `nopacs upload lab1 ./scans` scans it, sends
   each study, follows what the archive does and reports every file's outcome
   with its next step (`--dry-run` shows the plan alone;
   [uploading files from your computer](uploading.md)). The interactive program
   does the same under *upload files*.

   Or store with any STOW-RS client with your key as a bearer token, for example
   `dicomweb-client` in Python:

   ```python
   from dicomweb_client.api import DICOMwebClient
   import pydicom

   client = DICOMwebClient(url="https://archive.example.org:8443/tenants/lab1/dicom-web",
                           headers={"Authorization": "Bearer " + key})
   client.store_instances(datasets=[pydicom.dcmread("file.dcm")])
   ```
3. The answer lists what was stored and what failed. Files from a receiver that
   de-identifies are de-identified before they are kept.

Or, for DICOM, an admin opens a receiver and you send with `dcmsend` or `storescu`
from the machine it admits: `storescu -aet SCANNER -aec NOPACS HOST 11112 file.dcm`.

### Check a reception

1. `nopacs reception list lab1 --since 2026-12-01T00:00:00Z` shows each reception and its step.
2. `nopacs reception show lab1 ID` shows the files, the series they went to and anything
   quarantined, with the reason.
3. `nopacs study ingest lab1 PATIENT/STUDY` says the same for a study.

A file that is held shows in `nopacs quarantine list lab1`; deciding on it is an
operator's task. Terminal program: the tenant's receptions screen follows the events live.

### The worklist

`nopacs worklist create lab1 --file STEP.json` adds a scheduled procedure step (as
DICOM JSON) that a modality's worklist query is answered with; `worklist update` and
`cancel` change it, `worklist list` is open to any reader, and `worklist show`, which
prints the step's values, needs an operator ([worklist and MPPS](worklist.md)).

## Uploader

**May:** store files through the STOW receiver that lists the key, read that
receiver (its health, quiet period, size limits and whether it de-identifies),
and follow the receptions its own uploads made: their step, their counts and,
for held files, how many by reason.

**May not:** read the catalog, search, retrieve, read the quarantine's records,
see other keys' receptions, or change anything. `nopacs upload lab1 ./scans`
works with it and reports held files by reason; a reader of the tenant reads the
records. Give each sending system its own key and its own receiver, so its
receptions and counts are its own
([why](../concepts/security.md#a-key-that-can-only-upload)).

## Operator

**May:** everything a writer may, and run jobs (send archived data to a sender, import,
scrub, deid checks), watch and retry receptions and discard a failed one, release or
reject quarantined files, see holds and transfers, try profiles and routes, and query
and retrieve from another archive (a node).

**May not:** change configuration (storages, receivers, senders, routes, profiles,
settings), make corrections (delete, relabel, edit, move, merge), place holds, set
grants, or read the audit log: those are admin tasks. A key may do an operator's task
only if it also holds operator on that tenant.

### Watch receptions and jobs

An upload a writer made reports its held files with their next step; the
receptions it made are listed under *recent uploads* in the interactive program
and by `nopacs reception list lab1 --receiver web`
([uploading files from your computer](uploading.md)).

1. `nopacs tenant status lab1`: whether the tenant can receive, and what it still needs.
2. `nopacs reception list lab1 --in-progress`: what is arriving now.
3. `nopacs tenant watch lab1`: the tenant's events as they happen; Ctrl-C ends it.
4. `nopacs job list lab1 --in-progress` and `nopacs job watch lab1 JOBID` follow a job;
   `watch` exits 0 for done, 11 for partly done and 1 for failed.

Terminal program: a tenant's status and jobs screens refresh from the event stream.

![A tenant's screen as an operator sees it: the places include jobs, transfers, corrections and quarantine](../images/screens/operator-tenant.svg)

A tenant as an operator sees it: enter on Tenants, then on the tenant. Compared with a reader's menu it adds the De-identify group and, among others, transfers, holds, corrections and findings.

![The receptions of a tenant: each with its step and the counts of files received, archived and quarantined](../images/screens/operator-receptions.svg)

Receptions: on a tenant's screen choose receptions and press enter. The list follows the events live; enter opens a reception.

![The jobs of a tenant with a progress bar](../images/screens/operator-jobs.svg)

Jobs: on a tenant's screen choose jobs and press enter. A running job's bar follows the events; enter opens it.

### Review and release or reject quarantined files

A file is **quarantined** when the archive could not or would not keep it as it
came: a file that is not well formed, a de-identification that could not be checked
clean, a different file under a UID already archived. It is held with its reason and
its bytes in the incoming area until a person releases or rejects it.

1. `nopacs quarantine list lab1` lists the held files; filter with `--quarantine-reason`
   or `--from-receiver`.
2. `nopacs quarantine show lab1 ID` shows the file, and ends with a **`Next:`** line: what
   to do for that reason, with the exact command and what must change first.
3. Fix what it names (often a receiver or profile change, which an admin makes), then
   `nopacs quarantine release lab1 ID`, or decide against it:
   `nopacs quarantine reject lab1 ID --reason "duplicate of an archived file"`.
4. For many at once, `--all` with the filters of `list` shows the files counted by
   reason and asks for the tenant's name to be typed first.

`show --header` reads the file's header (values hidden unless `--show-values`, which the
server audits); naming a profile version to release through needs an admin.
Terminal program: the quarantine screen. [A reception, end to end](receiving.md#what-a-person-can-do-about-it).

![The quarantine list with one held file and what releasing or rejecting does](../images/screens/quarantine.svg)

Quarantine: on a tenant's screen choose quarantine and press enter.

![A quarantined file with its cause and the Next step](../images/screens/quarantine-file.svg)

A held file: enter on a row of the list. The Next step names the command and what must change first.

### Run jobs: send on, import, scrub

1. Send a study to a PACS or another archive that an admin set up as a sender:

   ```sh
   nopacs job create lab1 --sender pacs PATIENT/STUDY --wait
   nopacs job failures lab1 JOBID        # if it ended partly done
   nopacs job retry lab1 JOBID           # sends what was not sent
   ```
2. Import a directory the installation allows: `nopacs job import lab1 RECEIVER PATH --wait`.
3. Check the stored files against their checksums: `nopacs job scrub lab1 --wait`.
4. Pull studies from another archive: `nopacs node query lab1 NODE 'condition'`, then
   `nopacs node retrieve lab1 NODE --study UID --reason "second opinion" --wait`.

More: [sending data on](sending.md), [importing](importing.md), [pulling](pulling.md).
Copying or moving data between tenants (`nopacs transfer create`) and corrections are
admin tasks.

## Tenant admin

**May:** everything an operator may, on the tenant, and change the tenant's configuration
and data: storages, receivers, routes, profiles, senders and nodes, webhooks, retention
rules and holds, replicas, the tenant's own settings, corrections (delete, relabel,
edit, move, merge), transfers into other tenants, and read the tenant's audit log. May
give other keys `reader`, `writer` or `operator` on the tenant.

**May not:** grant or remove `admin`; change its own key's grant or another admin's; grant
on another tenant or on the installation; make, rotate or revoke keys; change
settings that only the installation sets (the settings reference marks which a tenant
may set) ([what a tenant admin may grant](../concepts/security.md#what-a-tenant-admin-may-grant)).

### Set a tenant up

1. A storage: `nopacs storage create lab1 main --type dir --root fast --path main`, then
   `nopacs storage test lab1 main`.
2. De-identification: `nopacs profile create lab1 research --base annex-e/basic:2026d`
   makes version 1 of a profile from the standard's basic profile.
3. A receiver, which admits only the callers it lists and de-identifies with that
   version: `nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS --allow-aet-from SCANNER@10.20.0.0/24 --profile research@1 --enabled`.
   (The tenant's port must be one the installation allotted it.)
4. Where studies go: a route rule set, `nopacs route create lab1 scanner1 rules.json --activate`.
5. Where they go on: `nopacs sender create lab1 pacs --type dimse --host H --port 104 --called-aet T --calling-aet NOPACS`,
   then `nopacs sender test lab1 pacs`. The host must be one the installation allows
   (`sender.destinations`); an installation admin adds it with `nopacs setting add
   sender.destinations H`, and the refusal says so.
6. `nopacs tenant status lab1` says what is still missing.

Terminal program: a tenant's storages, receivers and senders are added as trials: the
server tests each before it is saved. More: [running nopacs](../operate/running.md),
[routing](routing.md), [profiles](profiles.md), [sending](sending.md).

![A tenant's receivers with name, port, AE title, storage and health](../images/screens/receivers.svg)

Receivers: on a tenant's screen choose receivers and press enter; `a` adds one as a trial.

### Settings

`nopacs setting list --tenant lab1` shows each setting, and whether the value is the
tenant's own or inherited; `nopacs setting set NAME VALUE --tenant lab1` changes one
and `setting unset` returns to the inherited value. The names are in [the settings
reference](../reference/settings.md).

### Give a key access to the tenant

1. The key must exist: an installation admin makes it (see below).
2. `nopacs grant set KEYID --role operator --tenant lab1`
3. `nopacs grant list --tenant lab1` and `nopacs key list --tenant lab1` show who has
   access (each key's id and holder).
4. `nopacs grant unset KEYID --tenant lab1` takes it back.

![The grants on a tenant: each key with its scope and role](../images/screens/grants.svg)

Grants: on a tenant's screen choose grants and press enter; `a` adds a role and `d` removes one.

### Correct and keep

`nopacs correction relabel`, `delete`, `edit`, `move` and `merge` each show a
preview and ask for the target to be typed again; a delete waits out a grace period
and can be undone until then ([correcting](correcting.md)). `nopacs hold place lab1
PATIENT/STUDY --reason "legal"` stops data being deleted; `nopacs retention rule create`
says how long it is kept ([retention](retention.md)).

### Read the audit log

`nopacs audit list --tenant lab1 --exclude-reads` lists changes and refusals: who (which
key), what, when and from where. `nopacs audit list --tenant lab1 --key-id KEYID` is
what one key did. `nopacs audit verify --tenant lab1` checks the log was not changed
([the security model](../concepts/security.md#audit-and-sealing)).

![The audit log: each change with its outcome, who did it and the object](../images/screens/audit.svg)

The audit log: on a tenant's screen choose audit (the installation's own log is on the home screen, Audit log) and press enter.

## Installation admin

**May:** everything, on the installation and on every tenant: create and remove
tenants; make, rotate, extend and revoke keys and set every grant, `admin` included; change
the installation's settings; read the installation's audit log; make backups; see every
tenant's status. The local operator, who runs `nopacs` on the server's machine, is this
role with no key.

**May not:** read a key's secret again after it was shown once; no role can.

### Make a tenant and a key

```sh
umask 077                                  # the key file is private from its first byte
nopacs tenant create lab1
nopacs key create --holder "Dr Example" --role reader --tenant lab1 --expires 90d > dr.key
nopacs grant set KEYID --role admin --installation     # when someone needs it
```

The key is shown once, so the redirect keeps it. Hand the file over safely, with the
server's address and CA certificate ([the command line on another machine](../start/remote-cli.md#2-the-administrator-makes-the-person-a-key)).
For keys: `nopacs key list`, `key show ID`, `key rotate ID --overlap 24h`, `key extend ID --by 30d`,
`key revoke ID`; limit a key with `--network` and `--client-cert`. A key for an AI
assistant is made `--masked`.

![The key list: each key's holder, status, roles, expiry and last use](../images/screens/keys.svg)

Keys: on the home screen choose Keys and press enter; `a` makes a key. Enter on a key shows what can be done to it.

### Installation settings

`nopacs setting list` and `nopacs setting set NAME VALUE` (without `--tenant`) change what
holds for the installation: the networks that may reach the server, the longest a key may
live, the directories storages may use, what is kept and for how long
([settings](../operate/settings.md)).

![The installation's settings, grouped, each with its value and what it is](../images/screens/settings.svg)

Settings: on the home screen choose Settings and press enter; enter on a setting changes it.

### Back up

`nopacs backup create --out FILE` makes an encrypted backup of the running installation
over the API. `nopacs-server backup create` and `restore` run on the server's machine
with the server stopped. Keep the key file apart from the backups
([backup](../operate/backup.md)).

### Health and upgrade

1. Is it up: `nopacs health --server https://archive.example.org:8443` (no key needed),
   `nopacs context list --check` for every saved server ([is the server up](../operate/health.md)).
2. Is it well: `nopacs tenant status lab1`, `nopacs job scrub lab1 --wait` and
   `nopacs audit verify`.
3. Upgrade: make a backup, stop the old program, start the new, check `nopacs version`
   and `nopacs tenant status` ([upgrading](../operate/upgrading.md)).

Terminal program: the Keys screen, the installation's settings and Home's backup are
offered only to this role. A key is made there in one guided flow, with its secret shown once.

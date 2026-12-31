# nopacs documentation

[Back to the project's README](../README.md)

nopacs is a medical imaging archive: it receives DICOM, de-identifies it, catalogs it
as patient, study and series, keeps it whole, and serves it through an API with keys.
These pages hold what no single package can say: how the parts meet, how to run and
use the archive, and how to build on or extend it. What one package holds, and its
rules and why, is in that package's `doc.go` (open the file, or run `go doc
./internal/receive`); the pages link to those instead of copying them.

**Not a cleared medical device.** nopacs has no regulatory clearance as a medical
device. A site that uses it in clinical care is responsible for its own validation
and for the regulatory obligations where it operates. This statement is outside the
license.

The pages are grouped by what you came to do:

| Folder | You come to | Pages |
|---|---|---|
| [start](start/why.md) | get going | why nopacs and what to build on it; install the two programs; [connect to an archive someone runs for you](start/connect.md); a first archive end to end; the command line on another machine |
| [concepts](concepts/archive.md) | understand | what an archive is made of; the lifecycle of a file; the security model; de-identification; [where original data is kept](concepts/originals.md) |
| [operate](operate/running.md) | run a site | running; containerization (the image); is the server up; where its log goes; settings; backup and moving a tenant; a standby server; replicas; moving off a storage; scrub coverage; encryption at rest; rotating the key file; choosing a database; upgrading; [what to watch](operate/signals.md); troubleshooting; ten [runbooks](#runbooks) |
| [use](use/command-line.md) | work in the archive | the command line; the archive by role; receiving; uploading; routing; reading; searching; sending; importing; correcting; retention and holds; profiles |
| [api](api/overview.md) | build on it | the overview; every service and method; reasons and retry delays; a walkthrough; DICOMweb; the clients, and a guide for Python and one for TypeScript |
| [reference](reference/settings.md) | look a fact up | settings, commands, errors, the API's services and methods, events, metrics, the [log's fields and events](reference/log.md), environment variables, the [screens of the interactive program](reference/screens.md), all generated from the code; written by hand: [what de-identification checks](reference/deidentification-support.md), [the requirements map](reference/requirements.md), [service levels](reference/service-levels.md), [each claim and its proof](reference/evidence.md), [what is supported](reference/support-policy.md) and [other DICOM products](reference/compatibility.md); the [DICOM Conformance Statement](../CONFORMANCE.md) sits at the repository's root |
| [develop](develop/architecture.md) | change the code | architecture; the databases; testing; gates; guides |

## By reader

**You run nopacs for a site.**
Follow [the runbooks](#runbooks), one job a page, or go your own way: [install](start/install.md), make [a first archive](start/first-archive.md), give people [the command line on their own machines](start/remote-cli.md), then
[run it](operate/running.md) (as [a service](start/install.md#run-it-as-a-service-on-linux) or [a container](operate/containerization.md), and see [whether it is up](operate/health.md)), set [its settings](operate/settings.md), [back it up](operate/backup.md), keep [a standby server](operate/standby.md),
[choose a database](operate/database.md), keep a second copy on [a replica](operate/replicas.md) (and [move off a storage](operate/moving-off-a-storage.md) with it), watch [scrub coverage](operate/scrub-coverage.md), know [what to watch](operate/signals.md), what [encryption at rest](operate/encryption-at-rest.md) records, and keep [troubleshooting](operate/troubleshooting.md) and
[upgrading](operate/upgrading.md) at hand. The security side is [the security model](concepts/security.md), [where original data is kept](concepts/originals.md) and [the requirements map](reference/requirements.md).

**You work with the data.**
[The archive by role](use/by-role.md) (what a reader, writer, operator, admin or uploader does with a key), [the command line](use/command-line.md) (with contexts for many installations, and the
interactive program), [receiving](use/receiving.md), [uploading files from your computer](use/uploading.md), [knowing a study has arrived](use/study-complete.md), [webhooks](use/webhooks.md), [FHIR ImagingStudy](use/fhir.md), [reading](use/reading.md), [Query/Retrieve from viewers](use/query-retrieve.md), [storage commitment](use/commitment.md), [the worklist and MPPS](use/worklist.md), [pulling from other archives](use/pulling.md), [searching](use/searching.md), [exporting rows](use/export.md), [AI assistants over MCP](use/mcp.md) (and [what an assistant sees](use/ask-your-archive.md)),
[sending on](use/sending.md), [pixel templates for burned-in text](use/pixel-templates.md), [defacing head scans](use/defacing.md), [importing](use/importing.md), [copying and moving between tenants](use/transferring.md), [correcting](use/correcting.md) and
[retention rules and holds](use/retention.md). Recipes: [nopacs in front of XNAT](use/recipes/xnat-in-front.md), [a viewer behind a login](use/recipes/viewer-behind-a-login.md).

**You build on the API.**
[The overview](api/overview.md), [integration models](api/integration.md) (what a platform's key may do, up to making a tenant per customer), [events](api/events.md) (the webhook and the feed, order, duplicates, resuming), [every service and method](reference/api.md), [reasons and retry delays](api/errors.md), [receiving through the API](api/reception-walkthrough.md),
[DICOMweb](api/dicomweb.md) and [the clients](api/clients.md), with a guide for each language: [Python](api/python.md) and [TypeScript](api/typescript.md). The contract is `api/proto/nopacs/v1`; the
generated clients are in `clients/python` and `clients/typescript`.

**You change the code.**
[Architecture](develop/architecture.md), [the databases](develop/database.md), [testing](develop/testing.md), [gates and outside checks](develop/gates.md),
[when a release is bad](develop/bad-release.md)
and the guides: [a database driver](develop/guides/database-driver.md), [a storage driver](develop/guides/storage-driver.md),
[an API method](develop/guides/api-method.md), [a migration](develop/guides/migration.md) and
[an event type](develop/guides/event-type.md).

## Runbooks

One job a page, in the order a new site needs them: the commands, the check that it
worked, what to do if not, and how to undo it. `make check-runbooks` runs the
commands from the pages themselves.

| Runbook | At the end |
|---|---|
| [01 Install for production](operate/runbooks/01-install-for-production.md) | a server on Postgres, over TLS, that starts by itself |
| [02 A tenant and access](operate/runbooks/02-tenant-and-access.md) | a tenant, and a key for each person |
| [03 Attach a storage](operate/runbooks/03-attach-a-storage.md) | a place for the images, tested |
| [04 Test a de-identification profile](operate/runbooks/04-test-a-profile.md) | a profile tried on files of your scanners |
| [05 A receiver and the first study](operate/runbooks/05-receiver-and-first-study.md) | a study archived, a held file decided |
| [06 Read, search and download](operate/runbooks/06-read-search-download.md) | files on your computer, with their checksums checked |
| [07 Daily checks](operate/runbooks/07-daily-checks.md) | ten minutes each morning |
| [08 Back up, and rehearse a restore](operate/runbooks/08-back-up-and-restore.md) | a backup that was proven on a spare machine |
| [09 Upgrade](operate/runbooks/09-upgrade.md) | the new version, and a way back |
| [10 An identifier is found after archiving](operate/runbooks/10-identifier-found.md) | a name removed from every copy the archive holds |

Two more jobs have pages of their own: [a lost host](operate/standby.md) and
[a new key file](operate/key-rotation.md).

## By task

| I want to | Go to |
|---|---|
| know why it exists and what to build on it | [Why nopacs](start/why.md) |
| install the programs | [Install the two programs](start/install.md) |
| see the whole thing work once | [A first archive](start/first-archive.md) |
| understand the words (installation, tenant, patient, study, series) | [What an archive is made of](concepts/archive.md) |
| make an installation and a server | [Running nopacs](operate/running.md) |
| run the server as a container (Docker, Podman; Docker Compose with Postgres) | [Containerization](operate/containerization.md) |
| run the server as a service or in a container | [Install: a systemd unit, a container](start/install.md#run-it-as-a-service-on-linux) |
| tell whether the server is up, and takes my key | [Is the server up](operate/health.md) |
| give a person or a program a key | [Running nopacs: the first key](operate/running.md#the-first-key), [the security model](concepts/security.md) |
| work with several installations from one computer | [Contexts](use/command-line.md#contexts) |
| use `nopacs` from my own computer against a server elsewhere | [The command line on another machine](start/remote-cli.md) |
| see what my key lets me do, task by task | [The archive by role](use/by-role.md) |
| set a tenant up to receive series | [Running nopacs: make a tenant that receives](operate/running.md#make-a-tenant-that-receives) |
| know what de-identification checks for each kind of image, and what it cannot see | [De-identification by kind of image](reference/deidentification-support.md) |
| know where original data is kept, for how long, and who can read it | [Where originals are kept](concepts/originals.md) |
| remove a name that was found in archived data | [Runbook 10](operate/runbooks/10-identifier-found.md) |
| remove identifying data on the way in | [De-identification](concepts/deidentification.md), [profiles](use/profiles.md) |
| send each study to a storage by where it comes from | [Routing](use/routing.md) |
| send a folder of DICOM files from my computer into a tenant | [Uploading files from your computer](use/uploading.md) |
| see what arrived, and why a file is held | [A reception, end to end](use/receiving.md) |
| know when a study has arrived and what it brought | [Knowing a study has arrived](use/study-complete.md) |
| push a tenant's events to a platform as signed HTTP requests | [Webhooks](use/webhooks.md) |
| tell a FHIR server or platform of each completed study as an ImagingStudy | [FHIR ImagingStudy](use/fhir.md) |
| read the archive back | [Reading the archive](use/reading.md), [DICOMweb](api/dicomweb.md) |
| hand a browser, a tool or a pipeline a URL that fetches a file without a key, for a few minutes | [Download links](use/links.md) |
| hand a platform's user one URL that fetches a whole study as a tar or ZIP, for a day or a week | [Download packages](use/packages.md) |
| write down exactly which images a model or a study used, cite them by one number, and see later what became of each | [Dataset snapshots](use/datasets.md) |
| know where a study's images will be before the scanner makes them | [Prepared studies](use/prepared-studies.md) |
| let an outside person's viewer (OHIF) open one study, read-only, until a day I choose | [Study links](use/study-links.md) |
| put a web viewer behind my site's login | [Recipe: a viewer behind a login](use/recipes/viewer-behind-a-login.md) |
| let a viewer or a workstation find and pull studies by C-FIND, C-MOVE and C-GET | [Query/Retrieve](use/query-retrieve.md) |
| tell a modality which instances the archive has taken responsibility for, so it may delete its copies | [Storage commitment](use/commitment.md) |
| give modalities their scheduled patients and orders, and hear by MPPS what they performed and when a study is complete | [Worklist and MPPS](use/worklist.md) |
| find studies on another PACS or DICOMweb service and pull them in | [Pulling studies from other archives](use/pulling.md) |
| find series, studies or patients by the values their files hold | [Searching a tenant](use/searching.md) |
| load a tenant's catalog and header values into a spreadsheet, a notebook or a database | [Exporting metadata](use/export.md) |
| let an AI assistant read the archive, de-identified, and help configure it, each change previewed first and approved in the assistant's host | [AI assistants over MCP](use/mcp.md) |
| send archived data on to a PACS | [Sending data on](use/sending.md) |
| run nopacs beside XNAT, then in front of it, forwarding what it receives | [Recipe: nopacs in front of XNAT](use/recipes/xnat-in-front.md) |
| bring in a directory of existing files | [Importing a directory](use/importing.md) |
| copy or move a patient or a study to another tenant | [Copying and moving data between tenants](use/transferring.md) |
| delete, relabel or replace archived data | [Correcting archived data](use/correcting.md) |
| back up, restore, or move a tenant | [Backup, restore and moving a tenant](operate/backup.md) |
| have a second host ready, and start it when the first is lost | [A standby server, started by hand](operate/standby.md) |
| keep a second copy of a tenant's files | [Replica storages](operate/replicas.md) |
| move a tenant to another disk or bucket | [Moving off a storage](operate/moving-off-a-storage.md) |
| set up monitoring: what to watch, and from which value to act | [What to watch](operate/signals.md) |
| tell whether scrubs keep up with the archive's size | [Scrub coverage](operate/scrub-coverage.md) |
| see which storages are said to be encrypted | [Encryption at rest](operate/encryption-at-rest.md) |
| give the installation key file a new version | [Rotating the key file](operate/key-rotation.md) |
| keep data for a time, or stop it going | [Retention rules and holds](use/retention.md) |
| let a tenant's admin give keys access | [What a tenant admin may grant](concepts/security.md#what-a-tenant-admin-may-grant) |
| read a refusal's reason and retry delay in code | [Reasons and retry delays](api/errors.md) |
| check that the audit log was not changed | [Running nopacs](operate/running.md#check-that-the-audit-log-was-not-changed) |
| choose where the server's log goes | [Where the server's log goes](operate/logging.md) |
| pick SQLite or Postgres | [Choosing a database](operate/database.md) |
| find out why something fails | [Troubleshooting](operate/troubleshooting.md), [error kinds and codes](reference/errors.md) |
| look up a setting, a flag, a metric, a log field | [settings](reference/settings.md), [commands](reference/commands.md), [API methods](reference/api.md), [metrics](reference/metrics.md), [log](reference/log.md), [events](reference/events.md), [environment](reference/environment.md), [screens](reference/screens.md) |
| see which feature meets which technical requirement of HIPAA and GDPR, and its proof | [The requirements map](reference/requirements.md) |
| know how fast it is, how much it holds, and what was never measured | [Service levels](reference/service-levels.md) |
| see what proves each claim, and what nothing has proven | [Claims and their proof](reference/evidence.md) |
| know which versions and systems are supported, and for how long | [What is supported](reference/support-policy.md) |
| know which other DICOM products it was tried with | [Other DICOM products](reference/compatibility.md) |
| know which SOP classes, transfer syntaxes and DIMSE statuses the archive supports | [DICOM Conformance Statement](../CONFORMANCE.md) |
| call the API from code | [The API overview](api/overview.md), [the clients](api/clients.md) |
| look up a method's path, role and streaming | [API reference](reference/api.md) |
| add a driver, a method or a migration | [The guides](develop/architecture.md#next) |

## Conventions

- Diagrams are Mermaid code in the Markdown; GitHub draws them.
- Commands shown here were checked against the programs' `--help`; if one differs
  from what you see, the program is right and the page is a bug.
- The pages in [reference](reference/settings.md) are written by `make docs` from the
  code, and `make check-docs` fails when one is out of date. Do not edit them by hand.
  The [DICOM Conformance Statement](../CONFORMANCE.md), at the repository's root,
  is written by hand; a change of what the DICOM services do changes it too, and
  a test fails when its tables of storage SOP classes, transfer syntaxes and
  DIMSE statuses differ from the code.
- `make check-doc-links` fails when a link or an anchor in these pages does not resolve.

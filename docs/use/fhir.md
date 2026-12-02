# FHIR: ImagingStudy for each completed study

[Documentation index](../README.md) · [Webhooks](webhooks.md) · [Knowing a study has arrived](study-complete.md) · [The worklist and MPPS](worklist.md) · [The command line](command-line.md)

A platform that keeps its records in HL7 FHIR wants to learn of a study the
way FHIR describes one: as an
[ImagingStudy](https://hl7.org/fhir/r4/imagingstudy.html) resource (FHIR
4.0.1). A
[webhook](webhooks.md) of the format `fhir-imagingstudy` sends one, built from
the catalog, each time a session completes; it either posts the resource to a
URL the platform serves, signed as every webhook is, or puts it on a FHIR
server, where one study stays one resource however often it completes.

## When a resource is sent

A FHIR webhook delivers two events, the two that say a study is complete:

- `session_settled`: a reception reached its end after the receiver's quiet
  period (see [knowing a study has arrived](study-complete.md));
- `session_completed`: the modality's MPPS said it was done and every instance
  it names has arrived (see [the worklist and MPPS](worklist.md)).

Both are delivered when the webhook names no `--type`; naming one keeps only
it. A site with MPPS may keep only `session-completed`; one without keeps
`session-settled`, which also comes when a sender pauses past the quiet period
and sends more (a second arrival). Each delivery reads the session as the
catalog holds it at that moment and sends the study whole, so the same study
is sent once per completion; on a FHIR server the second is an update of the
same resource, and a platform that receives notifications keeps the latest by
the study's identifier. A completion of a session the catalog no longer holds
(moved or purged since) is passed without a request. Any other event type is
refused for this format: only these two name a session.

## Making one

The installation lists where webhooks may go, as for every webhook
(`webhook.destinations`, and `webhook.allow-plain-http` for an `http` URL).
Then an admin of the tenant makes it.

A notification, posted to the platform's URL and signed by the Standard
Webhooks scheme over the resource's bytes:

```sh
nopacs webhook create lab1 studies https://platform.lab.example/fhir-in \
    --format fhir-imagingstudy > studies.secret
```

Put on a FHIR server, whose base URL the webhook names; a server that needs a
bearer token reads it from a file readable only by you, the environment or
standard input, never from an argument:

```sh
nopacs webhook create lab1 fhir https://fhir.lab.example/fhir \
    --format fhir-imagingstudy --fhir-server --credential-file ./fhir.token
nopacs webhook test lab1 fhir     # reads <base>/metadata with the token; writes nothing
```

The token is sealed with the installation key and never shown again: `show`
says only that one is held. A change of the URL of a webhook that holds a token
needs the token again (`--credential-file`) or `--no-credential`, so a token is
never sent to a place it was not given for; `--fhir-server=false` removes it.
In the interactive program the webhook form offers the three bodies; the token
is set on the command line. The installation's own webhooks (`@installation`)
always carry event JSON: the installation's feed names no session.

## What is sent

To a FHIR server, a conditional update
([FHIR 4.0.1 RESTful API](https://hl7.org/fhir/r4/http.html#cond-update)):

```http
PUT /fhir/ImagingStudy?identifier=urn%3Adicom%3Auid%7Curn%3Aoid%3A2.25.2486...&identifier=urn%3Anopacs%3Alab1%3Asession-id%7Cses_t3n2ga37btqrofyp HTTP/1.1
Content-Type: application/fhir+json
Accept: application/fhir+json
Prefer: return=minimal
Authorization: Bearer <the token>
webhook-id: evt_...
```

The server creates the resource the first time (`201`) and updates it after
(`200`). The condition names both identifiers, which the server joins with
AND: the Study Instance UID and the session's [stable id](../concepts/archive.md#stable-ids)
in the tenant, so two tenants that archive one Study Instance UID on the same
server never overwrite each other's resource, and a relabel or a move of the
session updates the resource it made rather than making another (a session
whose UID is left out, below, is named by its id alone). Resources made by a
development build before stable ids hold no session-id identifier, so the
first update of each after an upgrade matches none and the server makes a
second resource: remove the older one, found by its `urn:nopacs:<tenant>:session`
identifier, or start from an empty FHIR server. An answer of `4xx` (a refused token, a resource the server will
not take, `412` for a condition that matches more than one resource) is a
failure as for every webhook: tried again on the schedule, about three days,
then the webhook is paused and waits for a person, its delivery log holding
each status. A notification is a `POST` of the same body to the URL, with
`Content-Type: application/fhir+json` and the Standard Webhooks headers. The
body:

```json
{"resourceType":"ImagingStudy",
 "identifier":[{"use":"official","system":"urn:dicom:uid","value":"urn:oid:2.25.2486..."},
               {"use":"usual","system":"urn:nopacs:lab1:session-id","value":"ses_t3n2ga37btqrofyp"},
               {"use":"secondary","system":"urn:nopacs:lab1:session","value":"sub-oujj.../ses-gnkd..."}],
 "status":"available",
 "modality":[{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"CT"}],
 "subject":{"type":"Patient","identifier":{"system":"urn:nopacs:lab1:subject","value":"sub-oujj..."}},
 "started":"2024-01-02",
 "numberOfSeries":2,"numberOfInstances":7,
 "series":[{"uid":"2.25.1089...","number":4,
            "modality":{"system":"http://dicom.nema.org/resources/ontology/DCM","code":"CT"},
            "numberOfInstances":2,
            "instance":[{"uid":"2.25.1576...","number":2,
                         "sopClass":{"system":"urn:ietf:rfc:3986","code":"urn:oid:1.2.840.10008.5.1.4.1.1.2"}}]}]}
```

- **Identifiers are the archive's.** The Study, Series and SOP Instance UIDs,
  the study date, modality, series description and numbers are what the
  tenant archives: in a tenant that de-identifies, the de-identified UIDs and
  the shifted or removed date, never what the modality sent. The labels are
  the archive's subject and session labels, and the session's stable id
  (`urn:nopacs:<tenant>:session-id`, random, never a value of the data), in
  systems named after the tenant, so one tenant's labels are never taken for
  another's. `started` is
  the study date when it is a date that exists; a series of no modality is
  written `OT` (Other), since FHIR requires one.
- **Values archived as received stay unless the installation says.** A
  receiver without a profile archives files as received, so their UIDs, date
  and descriptions are the sender's own. A webhook leaves them out: a session
  holding any such scan is sent without its Study Instance UID and date, each
  such scan is left out of `series` and only counted in `numberOfSeries` and
  `numberOfInstances`, and a session with nothing de-identified is not sent
  at all. Only an admin on the installation (or the local operator) may mark
  a webhook `--allow-identified`, as for a sender, and only they may change
  the URL of a marked webhook; a tenant's admin and a masked key are refused,
  the refusal recorded in the installation's log.
- **The subject is a reference by identifier**, to a Patient, holding the
  subject's label; no Patient resource is made or named, since the archive
  holds no person's record. A platform joins the study to its own Patient by
  that identifier.
- **Instances are listed while the session holds at most 10,000 in at most
  500 scans**, each with its SOP class and number read from the scan's
  metadata file. A larger session is sent with its series and their counts
  only, as is a scan whose metadata file cannot be read for any reason (the
  server logs which); a study is never held back for its instances. A body is at most 4 MiB: past it the
  instances are left out; past it even so, the webhook is paused as a body
  too large, as for an event.
- **The rest of a webhook stays.** Order, retries, pauses, the delivery log
  (each attempt with the HTTP status the server answered), `skip` and
  `resume` work as for every webhook. A catalog that cannot be read when a
  study is due is a failed attempt, tried again on the schedule.

A masked key may read FHIR webhooks but never make or change one, as for every
webhook.

## Checked against a FHIR server

`make check-fhir` starts a HAPI FHIR server in a container for the run, sends
a CT study through a receiver that de-identifies in two arrivals, and checks
that the server holds one ImagingStudy for it, created then updated (version
2), matching the catalog's series, counts and archived UIDs, holding no UID
the files were sent with, and that the server's `$validate` finds no error.
Its validator reports warnings only: the DICOM value sets of modality (CID
29) and SOP class are not loaded in it, and a resource without narrative is
not best practice.

## Not here

HL7 v2 (ORM, ORU) is not sent by the server; a site that needs it bridges
from these webhooks or from event JSON with an interface engine. The Endpoint
of the tenant's DICOMweb service is not named in the resource (the server does
not know the address its readers reach it by); a platform knows its own.

# Storage commitment: telling a modality it may delete its copies

<!-- description: DICOM Storage Commitment in nopacs: tell a modality the archive has taken responsibility for its instances, so it may delete its copies. -->

[Documentation index](../README.md) · [Receiving](receiving.md) · [Query/Retrieve](query-retrieve.md) · [Sending data on](sending.md) · [Settings](../operate/settings.md) · [Commands](../reference/commands.md)

A modality that has sent a study often keeps its own copy until the archive
says, in so many words, that it has taken responsibility for it. DICOM's
*Storage Commitment Push Model* (PS3.4 Annex J) is that exchange: the
modality sends an *N-ACTION* naming the instances it stored (by SOP Class
and SOP Instance UID, under a *Transaction UID* of its own); the archive
answers at once that it received the request, and later sends an
*N-EVENT-REPORT* listing each instance as committed or failed, with a
reason for each failure. Event type 1 means every instance was committed,
event type 2 that some failed.

A DIMSE receiver of a tenant can answer this as the archive (the SCP), on its
own AE title and port. It is off until a person turns it on, and closed as
[Query/Retrieve](query-retrieve.md) is: a modality allowed to send files is
not thereby allowed to ask.

## Turning it on

The receiver's *commitment block* lists who may ask and where the answer
goes:

```sh
nopacs receiver update lab1 scanner \
    --commit-caller CT1@10.30.0.0/24 --commit-caller MR2@10.30.0.12/32 \
    --commit-destination ct1 --commit-destination mr2
```

- Any `--commit-*` flag sets the whole block; `--no-commit` removes it.
- `--commit-caller` admits a caller to ask, written `TITLE@CIDR` or `@CIDR`,
  or by client certificate (`TITLE+sha256:DIGEST`), by the same rules as a
  Query/Retrieve caller ([Who may query](query-retrieve.md#who-may-query)):
  an AE title alone is refused, since any program may send one. An empty
  list admits nobody. Each caller negotiates the Storage Commitment class
  only when the block lists it.
- `--commit-destination` names a DIMSE sender of the tenant the report may
  go to. Many modalities expect the report on a new association to their
  own AE title and port (PS3.4 J.3.3 allows it on the request's own
  association or on a new one): the report goes to the listed sender whose
  *called AE title* is the requestor's Calling AE Title, sent as that sender
  sends (its calling AE title, its TLS, its timeouts) and only to an address
  the installation's `sender.destinations` allows. Make one sender per
  modality, pointing at its host and port. Two listed senders of one called
  AE title are refused, and a listed sender cannot be removed.
- `--commit-wait 20s` (at most 60 seconds) answers on the request's own
  association instead, when every instance is decided within that time: the
  N-ACTION is answered at once, the association is held open, and the
  report follows on it as soon as the request is decided. The modality need
  only keep the association open for the wait; requests it sends on it
  meanwhile are served after the report. When the wait passes undecided,
  the report goes to the listed sender of the requestor's title and the
  request's association is let go at once, so the modality's next request on
  it is not kept waiting; with no sender, the report follows on the
  association at once with the undecided instances failed. When the modality leaves before the report, or refuses it, the
  report goes to the listed sender instead (or, with none, is given up). A
  block has a wait, a destination, or both: a request the block could
  answer neither way is refused.
- `--commit-protected` commits an instance only once every replica of its
  storage holds it too, not only its primary storage.
- `--commit-require-tls` refuses a request on plain TCP; it needs the
  receiver's TLS.

Setting, changing or removing the block needs a key that may choose where
data goes, never a masked key, as a Query/Retrieve block does. It is a
change of the receiver, audited with its fields
before and after, and takes effect when the receiver restarts, at once.

## What "committed" means

An instance is committed once the tenant's catalog holds it whole:

- its file was written to the receiver's storage, read back and checked
  against its SHA-256 before its row was kept (the reception's archive
  step), and no scrub or read has since marked it damaged;
- with `--commit-protected`, every replica of its storage also holds its
  series in step.

A duplicate of an instance the archive already held counts as held. A file
held in quarantine is not held, and fails when the request's time runs out.

Archiving follows the reception's quiet period, so a request sent right after
the last file is not decided at once: the receiver decides its requests
every two seconds. When the tenant's `commitment.timeout` (default an hour,
1 minute to 7 days) passes, every instance not yet held whole is reported
failed:

| Failure Reason | When |
|---|---|
| `0112H` (no such object) | the catalog holds no instance of that UID: it never came, or a [discard rule](routing.md#drop-files-with-a-rule) of the receiver dropped it |
| `0119H` (class / instance conflict) | the catalog holds the instance, but under another SOP Class UID than the reference names; it is reported failed at once, not after the timeout |
| `0110H` (processing failure) | the catalog holds it but cannot vouch for it: a scrub marked it damaged, or, with `--commit-protected`, a replica does not yet hold it; or the class it was stored under cannot be read |

A report to a sender that cannot be reached is tried again after 10 seconds,
30 seconds, a minute, 5, 15 and 30 minutes, then every hour, for a day; then
it is given up. Before each attempt the receiver checks that its block
still lists the sender and that the sender's called AE title is still the
requestor's; when either changed since the request, the report is not sent
and the request ends undelivered, saying which. A request is kept in the
tenant's database, so a restart loses nothing; it is decided and reported
while its receiver runs.

## A receiver that de-identifies

At a receiver that de-identifies, the archive holds every instance under a
remapped UID, while the modality names the UIDs it sent. The receiver finds
each instance by the keyed remapping of the UID asked about, the same one its
reception used, and the report names each instance exactly as the
modality did, so the modality can match it.

No UID the modality sent is kept readable. The request's Transaction UID and
its references as received are sealed with the installation key, under a
context naming the tenant, the receiver and the request, and removed in the
transaction that ends the request (the report sent, or given up). What the
database keeps in the clear is the instances' remapped UIDs, the requestor's
AE title and address, and counts. A Transaction UID still open is recognized
by a keyed digest (HMAC-SHA-256 under the tenant's UID key, the key of its
UID remapping, with a domain of its own), which cannot be found again by
hashing guessed UIDs, and that digest is cleared when the request ends.

A caller allowed to ask learns whether the archive holds an instance of a
UID it names. That is why the block's callers are named by address or
certificate, never by AE title alone.

A report goes to the listed sender whose called AE title is the Calling AE
Title the request came with, and a caller may give any title. A listed
caller can therefore make the archive send a report to another listed
sender by calling as that sender's title. Such a report names only the
instances the caller itself named, under its Transaction UID, and says
which of them the archive holds; it carries nothing else. List as callers
only hosts you would trust with that, and give each modality its own
address range or certificate.

## What is refused

A request is refused, its N-ACTION answered with a failure status, and
nothing reported after, when:

- its caller is not listed (a caller no rule of the receiver admits at all
  is refused its association), or it comes on plain TCP where TLS is
  required;
- it names no instance, more than 20,000, or a reference that is not a
  pair of UIDs;
- it reuses a Transaction UID of a request of the receiver that has not
  ended;
- the receiver already holds 100 requests not ended, or they and this one
  would name more than 200,000 instances, or the caller holds more
  associations open on the receiver than `qr.caller-associations` (the bound
  every caller a block of the receiver admits is held to): resource
  limitation, `0213H`;
- the block has no wait and lists no sender of the requestor's AE title;
- the tenant cannot keep it now (the requestor asks again).

Each refusal is an audit entry and an event `commitment_refused`. The
N-ACTION's status says which: `0124H` (refused, not authorized) for a caller
not listed or on plain TCP where TLS is required, `0115H` for a request that
cannot be read as one, `0213H` for a bound or a tenant not ready, `0110H`
otherwise.

A reference of the request that is not an item of a data set makes the
DICOM library refuse the whole request, `0110H`, before it reaches the
receiver; so does a reference whose UIDs are missing or not UIDs, `0115H`.

## When a receiver or its block is removed

Removing the receiver, or its commitment block (`--no-commit`), ends every
request of it not yet reported, undelivered, in the same change: no report
is sent for them, their sealed copies are removed, and a receiver made later
under the same name takes none of them over. A sweep, hourly, ends any left
whose receiver has no block, and those of a receiver kept disabled a day
past their time. A requestor that hears nothing asks again, as for any
undelivered report.

## What is recorded

- Each request taken: an event `commitment_requested` (the receiver, the
  request's id, the requestor's AE title and address, the number of
  instances, the sender its report goes to) and an audit entry of method
  `dimse.NAction`, written with the request.
- Each request ended: an event `commitment_answered` (reported or
  undelivered, on the association or to which sender, how many committed
  and failed) and an audit entry of method `dimse.NEventReport`, written
  with its end.

Neither names a UID. Platforms see both through the [event feed and
webhooks](webhooks.md).

## Checking it

`make check-commitment PYTHON=... PYDICOM_CORPUS=...` stores public corpus
files with pynetdicom and asks for their commitment on both paths, a UID
never received included, a receiver that de-identifies included, then
searches the server's files and log for the UIDs it sent
([Testing](../develop/testing.md)).

## Limits

- A report the modality took on its association is recorded as reported
  after it answered; when that write keeps failing for two minutes the
  request is let go, and the report may also go to the listed sender, a
  second report of the same result.
- The archive answers requests; it does not ask a destination for
  commitment of what it sends.

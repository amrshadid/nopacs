# Troubleshooting

<!-- description: Find what went wrong in nopacs from the message, the request id, the exit status, the server log and the audit log. -->

[Documentation index](../README.md) · [Running nopacs](running.md) · [Error kinds and codes](../reference/errors.md) · [Settings](settings.md) · [Is the server up](health.md)

The message a command prints is the first thing to read: it says what is wrong in
words, with the request id. The request id is also in the server's log and in the
audit entry of the request, so a person on the server can find the same call. The
exit status says the kind of failure (the table is in
[error kinds and codes](../reference/errors.md)).

## The command cannot reach the server

First find out whether the server answers at all, apart from your key:
[Is the server up](health.md) asks its health service with curl or a gRPC
client, and `nopacs context list --check` says for each saved server whether it
is `up`, `not serving`, `down` (nothing answered, with the reason) or `key
refused` (it answered and did not take the key).

**`cannot reach the server at .../run/nopacs.sock: connect: invalid argument`.** The
path of the data directory is too long. A local socket's path is limited to about a
hundred characters, and the socket is `<data-dir>/run/nopacs.sock`. Use a shorter
data directory.

**`connect: no such file or directory` or `connection refused` on the socket.** The
server is not running, or runs on another data directory. Check `--data-dir` or
`NOPACS_DATA_DIR`.

**`cannot reach the server at https://...: connection refused`.** The server was
started without `--listen`, or the address or port is wrong.

**A certificate is refused.** The server's certificate must be one the client trusts.
For a private certificate authority give `--ca-file` (or `NOPACS_CA_FILE`) to every
command. A key that works only with a TLS client certificate also needs
`--tls-client-cert` and `--tls-client-key`.

**`the server address http://... is refused: http is allowed only for a loopback host`.** Use
`https://`.

**`the key file ... may be opened by other users (mode 0644)`.** Make it private:
`chmod 600`. A key file other users can read is not accepted. On Windows the message names
instead the owner or each group and account (by SID) the file's access list grants besides you,
SYSTEM and the Administrators group, and gives the `icacls` commands that remove exactly those.

## A write is refused and retried, or a read says NOT_ONLINE

`STORAGE_SWITCHING`, `NOT_ONLINE`, `HELD` and `RETENTION_MINIMUM` are reasons, each with its own
cause and whether to retry: [reasons and retry delays](../api/errors.md). A switch pauses writes
until its drain ends ([moving off a storage](moving-off-a-storage.md#what-pauses)); a cold replica's
object needs a recall ([replicas](replicas.md#cold-archive-tier-replicas-and-recall)); a held or kept
delete needs a person ([retention rules and holds](../use/retention.md)). A repair that never runs
may be refused for a lease that is too short ([replicas](replicas.md#the-repair-lease-and-a-very-large-object)).

## Refused (exit 3)

All of these are one answer on purpose, so a caller cannot tell which was wrong: no key,
a wrong secret, a key that has expired, been revoked or been suspended by a restore, a
key used from a network it is not limited to, and a key with no grant for what it asks.

- `nopacs whoami --server ...` says who the server takes you to be and what you are
  granted. If it works and another command is refused, the key lacks the role
  ([the security model](../concepts/security.md)).
- A key a restore suspended works again only after the local operator runs
  `nopacs key reinstate` ([backup](backup.md#keys-come-back-suspended)).
- After repeated failures an address or a key is slowed, then blocked for
  `access.block-time`: the audit log (`nopacs audit list --outcome refused`) says why.
  `nopacs key blocks` lists the blocks running on the server, and, once the cause is
  fixed (a client given a wrong key), `nopacs key unblock ADDRESS` or
  `nopacs key unblock KEY-ID` lifts one at once; the lift is audited.
- On the server's own socket there is no key and no network rule.

`nopacs: ...: no tenant has this name` is answered to a caller who may list every
tenant; a caller without that right gets the answer for "no grant", which is the same
whether the tenant exists or not.

## The server will not start

| The message says | What it means |
|---|---|
| `no installation in ...; make one with: nopacs-server init` | The data directory is not an installation. Check the path, or run `init`. |
| `another nopacs-server serve is running on the data directory ... (process N)` | One server per data directory. Stop the first, or use another directory. |
| `the key file is not the one this installation was made with; nothing was changed` | Put the installation's own key file back in the data directory. |
| `the master database is not the one this installation was made with` | `--master-env` points at an empty database or another installation's. Nothing was changed. |
| `the database is at schema version N and this binary knows only up to M` | A newer version has upgraded the databases. Start the newer program, or [go back](upgrading.md#go-back-to-the-old-version). |
| `the master database cannot be migrated: migration ... failed` | See [a migration that fails](upgrading.md#if-a-migration-fails). |
| `the database was made by an earlier development build ... make it again` | See [upgrading](upgrading.md). |
| A message about an interrupted restore | See [backup](backup.md#restore): empty the data directory except the key file, and run the restore again. |
| A message about an interrupted `init` | They say which files to remove before running `init` again. |

## A receiver does not receive

Start with `nopacs tenant status <tenant>` (receiver health, callers, storage space)
and `nopacs receiver show <tenant> <name>`.

- **Health is down with a port reason.** The port is used by another program, or not
  allotted: `the port 11112 is not among the ports the installation allotted to this
  tenant` is answered when the receiver is made. Set `receiver.ports` on the tenant.
  Receivers that share the port are all down with it.
- **A receiver is refused beside another on its port.** The answer names the other
  receiver and what they do not agree on: the AE title must differ, and the bind
  address and TLS files of enabled receivers must be the same
  ([several receivers on one port](../use/receiving.md#several-receivers-on-one-port)).
- **The sender is rejected.** A receiver admits only the callers it lists, by
  Calling AE title, by address range, or both. The tenant's events say why
  (`nopacs tenant watch <tenant> --type association-failed`): caller not allowed, called AE
  title not recognized, no acceptable presentation context, nearly full, or the
  incoming limit. On a port that receivers share, an event with a port and no receiver
  is a caller of an AE title none of them has, or a failed TLS handshake; "called AE
  title not recognized" is also what a sender is told when it calls a receiver of the
  port that does not list it and another one does. `receiver unavailable` is a
  caller of a receiver that is enabled and not listening on its shared port: it is
  starting again, or its health says why it cannot start; the sender is told to try
  again. A sender told "rejected, no reason given" is listed but asked only
  for SOP classes the receiver does not take, or does not let that caller use.
  The server's log line `receiver: a caller was turned away` names the classes it
  proposed (`sop_classes`).
- **Rejected as nearly full.** The incoming area or the storage has less free space than
  `storage.reserve`, or the tenant holds as many incoming bytes as `incoming.limit`
  allows. Free space, or raise the setting.
- **Stores answered A700, STOW-RS answered 507, an import waits with `quota
  reached`.** The tenant is at its storage quota (`quota.bytes` or
  `quota.instances`): `nopacs tenant show <tenant>` prints its use against the bounds
  and what its purges will give back. Purge what is deleted, or raise the bound
  (an admin on the installation); the senders' next attempt is taken
  ([storage quotas](settings.md#storage-quotas)).
- **The file is accepted and never arrives in the catalog.** A reception is complete
  only after its quiet period without a file (default a minute). `nopacs reception
  list <tenant>` shows its step. A file the pipeline cannot take is in
  **quarantine** with its reason: `nopacs quarantine list <tenant>`, then `show
  --header`, `release` or `reject`.
- **Some images of a study are missing: where is my localizer?** A discard rule of
  the receiver may have dropped them as they arrived; the sender was told success.
  `nopacs route hits <tenant> <receiver>` counts what each rule dropped, with
  `--study PATIENT/STUDY` of one study, and `nopacs route get <tenant> <receiver>` shows
  the rules and why they were made. The files are not in the archive: activate a
  version without the rule, then have the sender send them again
  ([Drop files with a rule](../use/routing.md#drop-files-with-a-rule)). When no rule
  dropped any, `nopacs route explain <tenant> <receiver> --file F` says what the rules
  make of a file you have.
- **A reception failed.** `nopacs reception show` names the step; once the cause is
  mended, `nopacs reception retry`.

## A storage over TLS cannot be opened

An S3 storage reached with `https://` checks the server's certificate. When the
check fails, `nopacs storage test` names the fault `tls failed` (and exits 1),
and the server's log and a restore's dry run (`answers: NO: ...`) give the
reason, after `failed:`. None of the messages holds a
credential or a URL with its query; the wrong-name message names the
certificate's names and the one asked for.

| The message says | What it means, and what to do |
|---|---|
| `the storage's TLS certificate is not trusted (signed by an unknown authority)` | The certificate was issued by an authority this process does not trust, usually a private one. Name a file holding the authority's public certificate (PEM) in the server's environment as `SSL_CERT_FILE`; on Linux the system's directory of authorities (`/etc/ssl/certs`) is still read beside it. In a container, mount it read only and make it readable by the container's user (`chmod 444`); see [containerization](containerization.md#a-private-certificate-authority). On macOS the same case reads `is not trusted by this system`, and the authority goes in the system's keychain: `SSL_CERT_FILE` plays no part there, and the message does not name it. |
| the same, then `; SSL_CERT_FILE /ca/ca.crt cannot be read by user 65532: permission denied (read once per process; restart after changing it)` | `SSL_CERT_FILE` names a file this process cannot read, so it was skipped without a word and only the system's authorities were tried. The file is read once, the first time the process checks a certificate, so restart the server (or run the command again) after mending it. Here the file was copied in as root with mode 600 and the container runs as user 65532: `chmod 444 /ca/ca.crt` (it is a public certificate), or give it to that user. |
| the same, then `; SSL_CERT_FILE ... holds no PEM certificate (read once per process; restart after changing it)` | The file is readable but holds no certificate: a private key, a DER file or an empty file. Convert it with `openssl x509 -in ca.der -inform der -out ca.crt`. |
| `the storage's TLS certificate is for another name (it names s3.internal.example, not s3)` | The endpoint's host is not a name the certificate is for. Use the name the certificate gives in the endpoint, or issue a certificate for the endpoint's name. On a rehearsal network, the copy's certificate must be for the name the backup saved ([backup](backup.md#rehearse-a-restore-on-an-isolated-network)). |
| `the storage's TLS certificate expired at 2026-01-02T03:04:05Z` | Renew the server's certificate. `is not valid until ...` instead means this machine's clock is behind the certificate's start: check the clock. |
| `a certificate of the storage's TLS chain (an authority) expired at 2026-01-02T03:04:05Z` | An authority above the server's certificate is out of its dates; renewing the server's certificate alone does not mend it. Renew the authority (or move to its successor) and give the new one in `SSL_CERT_FILE` or the storage's bundle. |
| `the storage's TLS certificate is not valid for a server (its issuer or its uses do not allow it)` | The certificate's key usage or its issuer's constraints do not allow a server certificate for this name. Issue one with the server authentication usage. |
| `the storage did not answer in TLS (the endpoint may be plain http)` | The endpoint answers in plain HTTP. Use `http://` and list it with `plain-http` in `storage.s3-endpoints`, or turn TLS on at the server. |

A refused certificate is not retried: the same certificate would be refused
again, so the message comes at once.

## A file or directory cannot be read

A path a command or the server could not open names the path, the user id it
was opened as, and the system's reason: `secret: the key file
/keys/nopacs.key cannot be opened by user 65532: permission denied`, `backup:
the backup /backup/nopacs.backup cannot be opened by user 65532: permission
denied`. In a container that user is the image's (65532), not the one who
copied the file in: give the file to it (`chown 65532:65532`) or make it
readable. A key file and its directory must also belong to that user and be
private to it: `secret: the directory /keys is owned by uid 0, not by uid
65532 that nopacs runs as; give it to that user with: chown 65532 /keys`.

## Reads fail

- **`DATA_LOSS` (exit 10).** A stored file is missing or its bytes do not match the
  checksum recorded when it was archived. The message names the series. Mend it from
  another copy of the storage; nopacs never repairs it itself.
- **`RESOURCE_EXHAUSTED` (exit 7).** Too many reads are open (`read.per-caller`,
  `read.per-server`); try later, or raise the setting.
- **`NOT_FOUND` for a label that used to work.** A relabel moved it; the error's
  detail names the label it has now ([correcting](../use/correcting.md)).
- **A study link is refused (`401`).** Its holder is told nothing more. `nopacs study
  link show <tenant> <id>` says whether it expired or was revoked (a restore revokes
  every open link). One shown as open is refused while `study-link.enabled` is `false`
  for the tenant, while the key that made it may not read (revoked, suspended,
  expired, no grant, or a network rule the viewer's address does not pass), after the
  tenant was moved, and while its database cannot be reached: the
  installation's audit log has the reason of each refusal.

## When none of this explains it

Read the server's log (JSON lines on standard error; `--log-format text` for a
person). Every request has a line with its request id, the method and the code.
`/metrics` on the local socket shows the counts of requests by code
([metrics](../reference/metrics.md)). Do not paste a key, a database address or
anything from a patient's file into a report: none of them is needed to find the
request.

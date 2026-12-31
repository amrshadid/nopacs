# Backup, restore and moving a tenant

<!-- description: Back up a nopacs installation while it runs, restore it onto an empty directory, schedule backups, and move one tenant to another installation. -->

[Documentation index](../README.md) · [The command line](../use/command-line.md) · [Running nopacs](running.md) · [Correcting archived data](../use/correcting.md)

Three jobs share this page: a **backup** of a whole installation, a **restore**
of it onto an empty data directory (or the reconcile of databases a site
restored by its own point-in-time recovery), and the **move** of one tenant to
another installation. A backup is made either over the API while the server runs
(`nopacs backup create`, by an installation admin from any machine that reaches
the server) or on the machine itself with the server stopped (`nopacs-server
backup create`); both write the same file. A restore runs on the machine, with
the server stopped. A move starts on the running server and ends with the import
on the other machine, with that machine's server stopped. The rules are in the comments of
[`backup`](../../internal/backup/doc.go) and of the contract's
[`backup.proto`](../../api/proto/nopacs/v1/backup.proto) and
[`tenant.proto`](../../api/proto/nopacs/v1/tenant.proto).

## What a backup holds

A backup holds what the archive cannot make again from its storages:

- the master database: the tenants, the keys (stored hashed, as they always
  are), the grants, the installation's settings and its audit log;
- each tenant's database: its configuration (receivers, storages, senders,
  profiles), its jobs and receptions, its quarantine records, its corrections,
  and its sealed secrets.

It does not hold:

- **the catalog** (patients, studies, series, instances and the totals derived
  from them). A restore rebuilds it from the storages, so it can never be older
  than the bytes it points at;
- **the storages**: the DICOM files and the records beside them are not copied.
  Back them up with the tools of the place they live in (a disk's, a bucket's), or
  keep a second copy of them on a [replica storage](replicas.md).
  A restore expects to find them where they were;
- **the bytes in the incoming area** of the server's disk: files a sender was
  told were received but that were not archived yet, and the bytes of held
  quarantined files. Their records are in the backup; the bytes are not;
- **the TLS files** receivers and senders name, in each tenant's TLS directory
  (`tls/<tenant>/` in the data directory), nor the network listener's
  certificate and key named when the server starts. The configuration that names
  them comes back; the files are the site's credentials, kept with them;
- **the installation key file** (`key` in the data directory). The backup is
  encrypted under a key derived from it and holds no copy of it: keep the key
  file apart from the backups, or nothing can be restored;
- **what lives outside the data directory**: the server's flags and environment
  (`--listen`, `--master-env` and the database addresses it names, the service
  unit), the people's own API keys and contexts files (the backup holds only the
  keys' hashes), and an MCP gateway's `mcp-gateway.key` and approvals file
  ([MCP](../use/mcp.md)), whose loss signs every assistant out.

Each database is read as of one moment, its *recovery point*. Anything changed
after it is not in the backup.

To show later that a restore is whole, keep a manifest of the archive and the
audit seal's public key outside the installation as well
([Prove a restore is whole](#prove-a-restore-is-whole)).

## Make a backup while the server runs

```sh
nopacs backup create --out /backups/nopacs-2026-11-24.backup
nopacs backup create --out /backups/nopacs-2026-11-24.backup --json
```

It needs the admin role on the installation (`BackupService.CreateBackup`); an
operator, or a tenant's admin, is refused. The server goes on receiving and
serving meanwhile.

- **Where it is encrypted.** The server encrypts the file with the key derived
  from the installation key file, exactly as the offline command does, before a
  byte leaves it. The client never sees a key, and the file opens only with that
  key file.
- **The file.** It is written beside `--out` (mode 0600) and given its name only
  once the server's summary has come and the size and SHA-256 of what was
  written are the summary's. A backup cut short, by the network, the client or
  the server, leaves nothing; a file already at `--out` is never replaced (exit
  5). `--json` prints the summary: format, installation, time, size, SHA-256, key
  version, and each section with its recovery point.
- **Its moments.** The master database is read first, then each tenant's in turn,
  each in a read transaction of its own, so each section stands for its own
  moment, seconds apart from the others. A restore needs no more: each tenant is
  reconciled on its own from its own recovery point (its correction records
  newer than it applied, its catalog rebuilt from the storages as they are at
  the restore), every key comes back suspended, and a tenant created or removed
  while the backup ran makes it fail, so the master never names a tenant it holds
  no section for. The audit's sealing pass is paused for the whole backup: a
  pass that comes due is skipped, not waited for, and the first pass after the
  backup seals what was written meanwhile. So no database is read holding an
  anchor of a checkpoint another, read earlier, does not hold.
- **What it holds open.** A read transaction takes no lock: receptions,
  changes and the event feed go on while it is open, on SQLite and on Postgres
  alike. What it costs is space while it is open: SQLite's write-ahead log
  cannot be reset past it, and on Postgres the read transaction holds back
  vacuum for the **whole cluster** (every database on that server keeps the old
  row versions the backup may still read). The server sends the file as it
  reads it, at most 1 MiB held at a time, so a client that reads slowly makes
  the reads wait.
- **How long it may run.** A client that reads nothing for 5 minutes is cut off
  by the server's write stall bound. A client that reads slowly but steadily
  passes that bound at every write, so the whole backup is bounded by the
  installation's setting `backup.max-duration` (default `6h`, from `1m` to
  `7d`, read when each backup starts): past it the backup stops at its next
  row or write, the stream ends without its summary, answered resource
  exhausted naming the setting (exit 7), and the entry that ends it says
  `max_duration`. Until then it holds the read transaction, the pause of the
  sealing pass and the server's one place for a backup or an export. Change it
  with `nopacs setting set backup.max-duration 12h`.
- **A key revoked meanwhile.** The caller's key is checked again every 15
  seconds while the backup runs, and one that may no longer back up ends it,
  answered as a new request would be. While the server waits on a client that
  reads nothing, no byte leaves, and the stall bound ends it.
- **One at a time.** One backup or tenant export runs on a server at a time;
  another is answered resource exhausted (exit 7).
- **Whole or nothing.** A tenant that is not ready (unreachable, failed,
  upgrading) fails the backup, naming it. A moved or fenced tenant is backed up
  as it stands.
- **Audited.** One entry in the installation's log when the stream opens,
  written before anything is read (a backup whose entry cannot be written is
  refused, unavailable), and one when it ends, with the size, the SHA-256 and
  the tenants held, or with how it failed.

Check it with `nopacs-server backup verify FILE` on a machine that holds the key
file (below).

## Make a backup with the server stopped

The command takes the data directory's lock, so it refuses while a server runs
on it.

```sh
nopacs-server backup create --data-dir /var/lib/nopacs --out /backups/nopacs-2026-11-22.backup
```

The flags are `--out` (required) and `--master-env`, the name of an environment
variable holding the master database's address when it is not SQLite in the data
directory. The data directory is `--data-dir` or `NOPACS_DATA_DIR`.

- The file is written beside `--out` with mode 0600 and renamed over it only
  once it is whole, so a failed backup leaves nothing.
- A backup is of the whole installation or nothing: a tenant whose database does
  not answer fails it.
- The command prints the file's size and SHA-256, each database's recovery point
  with its count of tables and rows, and the key version.

**Encryption.** The file is encrypted with a key derived from the installation
key file (`key` in the data directory), so it opens only with that file, and the
sealed secrets inside it are useless without that file anyway. Keep a copy of
the key file **apart from** the backup: with the backup alone nothing can be read,
and with the backup but not the key file nothing can be restored. After [a rotation of the
key file](key-rotation.md), copy it again: the new file opens earlier backups too, the old
one opens none made since.

### Check a backup

```sh
nopacs-server backup verify /backups/nopacs-2026-11-22.backup --key-file /safe/nopacs.key
```

`verify` reads the file whole and checks what a restore checks before it writes
anything: every chunk authenticated with the key file, the layout and every
count, each section's SHA-256 against the footer, the end of the file, and that
each schema version is one this build restores. It writes nothing and may run
while the server runs. Without `--key-file` it uses the key file of the data
directory (`--data-dir` or `NOPACS_DATA_DIR`).

It prints what the backup holds and what a restore of it could not bring back:
per tenant, the files of unfinished receptions and the held quarantined files
whose bytes were in the incoming area. It does not read the storages, so it
cannot say what a restore will find there.

Check a backup after copying it, and now and then by restoring one on a spare
machine.

## Backup on a schedule

There are two ways: [the server makes the backups itself](#let-the-server-make-them),
into a directory on its own disks or [a bucket](#into-a-bucket), or [your own timer](#from-your-own-timer) asks for
them and writes them where it runs.

### Let the server make them

Name a directory, then how often. Both are settings of the installation, set by an
admin of the installation with a key that is not masked:

```sh
nopacs setting set backup.directory /var/backups/nopacs
nopacs setting set backup.interval 1d          # 0, the default, is never
nopacs setting set backup.time 02:00           # the time of day, in backup.zone
nopacs setting set backup.zone Europe/Paris    # UTC by default
nopacs setting set backup.keep 14              # whole backups kept of each kind; 7 by default
```

The directory is on the server's machine, not on yours: an absolute path apart from
the data directory, the key file and every storage and import root. The server makes
its last part when it is missing. In a container it is a volume of its own, writable
by the user the server runs as (65532 in the image).

Each backup is the same file `backup create` writes, named
`nopacs-<installation id>-<time>.backup`. It is written under a partial name, read
back and proven whole, and only then given its name. The newest `backup.keep` whole
ones of the schedule stay, and as many again of those [asked for](#make-one-now): the
two kinds are counted apart, and the newest whole one of either is never removed. An
older one is removed only once a newer one was proven whole, so a backup that fails
leaves the older ones as they are. One that fails is tried again up to three times, an
hour apart. One backup or export runs at a time: a scheduled backup that falls during
another waits for it.

The server removes only what is still the backup it recorded: the file is read again
first and compared with the SHA-256 on record. A file changed or put in a backup's
place is left where it is, and the log names it. So is one that a stop left under its
name and that is damaged, or cannot be read for an hour, at the next start: its run is
recorded failed, the log names the file at error level, and removing it is yours.

#### Into a bucket

The same backups can go to a bucket of an S3 object store in place of a directory. An
installation has one place for them, so a directory that is set is taken away first:

```sh
nopacs setting set backup.interval 0            # only when a directory is in use now
nopacs setting unset backup.directory
nopacs backup bucket set --endpoint https://s3.eu-central-1.amazonaws.com --region eu-central-1 \
  --bucket nopacs-backups --prefix site-a/ --access-key-id AKIAEXAMPLE \
  --credential-file /etc/nopacs/backup.s3 --test-only    # tests it, saves nothing
nopacs backup bucket set ...                    # the same without --test-only: saves it
nopacs setting set backup.interval 1d
```

The endpoint is one the setting `storage.s3-endpoints` lists, and the bucket exists: the
server makes none. The secret access key is read from a file or a variable, sealed with
the installation key, and never shown again; `nopacs backup bucket show` says only that
one is held. `test` tries the bucket as it stands, and `delete` stops using it and deletes
nothing in it. The program has the same under `backup bucket`.

The names, the record, the retries, `backup run` and `backup.keep` are those of a
directory. What differs:

- **It is made on the server's disk first.** A backup is written and proven in
  `backup-staging` in the data directory, then uploaded, so that disk needs room for one
  whole backup. A bucket has no rename: an upload from a proven file is what makes the
  object appear whole or not at all.
- **It is read back whole from the bucket** before it is recorded whole, and again before
  it is removed as an old one: a store that charges for reads or traffic out charges for
  both.
- **A store that does not answer is not a lost backup.** The run fails and is tried again; no
  backup on record is called missing or damaged for it. An upload it does not give back
  whole is read again, twice at most, before it is removed.
- **Nothing in the bucket is replaced.** The server looks whether the name is free, and asks
  the store to refuse the upload if something came to lie there since (`If-None-Match`). A
  store that does not know that condition has the look alone.
- **A backup the store will not let go is kept.** Where the store refuses the delete, the
  log says so once, and the server tries again after the next backup, one old backup
  at a time. On a bucket that keeps versions a removal leaves a delete marker, and the older version stays until
  the bucket's own rules remove it.

**Choose the bucket so that what ruins the archive cannot reach it:**

- in **another account or at another site** than the storages', so that one lost account or
  site does not take the images and the backups together. The bucket and prefix may not
  share a place with a tenant's storage, in either direction; the server refuses that when
  either is set. It cannot see that two endpoint names reach the same bucket;
- with **versioning or an object lock**, so that whoever holds the server's credentials cannot
  destroy the backups. Set a rule of the bucket that removes older versions after some time
  (past the lock's end), or they stay and are charged for;
- with **credentials for that prefix alone**: `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject`
  and `s3:AbortMultipartUpload` on its objects, `s3:ListBucket` and
  `s3:ListBucketMultipartUploads` on the bucket. Without the two rights on
  multipart uploads backups still work, but the parts of an upload cut short stay and are
  charged for, and the log says so;
- **never with the installation key file in it.** Whoever has the bucket would then have
  everything, and if it is lost, so is the key. Keep the key in a third place.

Do not move the backups to a storage class that must be recalled before it is read: the
server then cannot check an old one and never removes it.

#### See them

```sh
nopacs backup runs                  # the newest first: when, state, size, file, reason
nopacs backup runs --state failed
```

The terminal program has the same list under `backup runs` (press `/` and type it).
Each backup that ends also sends the event `backup-ended` to the installation's
[webhooks](../use/webhooks.md), with the run's id, state, times, size and, for one
that is not whole, the reason; it names no file and no directory. The metrics
`nopacs_last_backup_timestamp_seconds` and `nopacs_backup_failures_total`
([Signals](signals.md)) say when the last whole one began and how many were not made.

#### Make one now

```sh
nopacs backup run --wait            # exits 1 unless the file was proven whole
```

It needs `backup.directory` or a backup bucket, not `backup.interval`: it works while
nothing is scheduled. It is written, proven and recorded as a scheduled one is. The newest
`backup.keep` of those asked for are kept beside the schedule's own, so asking for
several never removes a scheduled one; the directory or bucket can hold twice `backup.keep`
files. It takes no time of the schedule: the next scheduled backup is made at its time all the same,
and one asked for that fails is not tried again.

#### Restore one, and keep the key elsewhere

The files restore as any backup does ([Restore](#restore)):

```sh
nopacs-server backup verify /var/backups/nopacs/nopacs-...backup --data-dir /var/lib/nopacs
nopacs-server backup restore /var/backups/nopacs/nopacs-...backup --key-file KEY --data-dir /new/dir
```

A backup in a bucket is fetched to a file first, with any S3 tool and credentials that may
read it; `nopacs backup runs --json` gives its name and its SHA-256:

```sh
aws s3 cp s3://nopacs-backups/site-a/nopacs-...backup /safe/nopacs-...backup
nopacs-server backup verify /safe/nopacs-...backup --key-file KEY
nopacs-server backup restore /safe/nopacs-...backup --key-file KEY --data-dir /new/dir
```

- **The key file is never beside the backup.** The server refuses a backup directory
  that holds it, and a backup opens with the key file alone: keep a copy of it
  somewhere else than the backups, or they open for nobody.
- **A backup on the server's disk is lost with that disk.** Name a directory on
  another machine or disk or [a bucket](#into-a-bucket), or copy the files off.
- **A restore, and a reconcile, leave no backups of their own**: `backup.interval`
  becomes `0`, and `backup.directory` or the backup bucket is removed from the
  configuration, its credentials with it. A copy that still named the place would, at its
  first backup, remove the backups of the installation it came from as its own old ones.
  Nothing in the directory or bucket is touched. The report names what was removed, and
  the last lines print the commands that set it again; the bucket's credentials you give
  yourself. Run them once the copy is the only one, or name another directory or bucket.
  Until then `nopacs backup run` is refused. A second run says that no place is set.
- **A data directory copied by hand** (a snapshot of the disk, a clone of the
  machine) is not a restore, and nothing stops its backups. Before the copy is
  served where it can reach the same directory or bucket, or at once after, run on it
  `nopacs setting set backup.interval 0`, then `nopacs setting unset backup.directory` or
  `nopacs backup bucket delete`, and ask it for no backup before.

### From your own timer

Something outside the server asks on a timer, with `nopacs backup create --out FILE`
(above). It never replaces a file, so each run needs a new name, and the date is the
usual one. On the server's machine it runs on the local socket as the user that runs
the server, which is the local operator and an admin, so it needs no key; give it
`--data-dir` (or `NOPACS_DATA_DIR`). Any other user, or any other machine, needs an
admin key (`--server`, `--key-file`, `--ca-file`).

A script, `/usr/local/bin/nopacs-backup.sh`, makes the file, checks it, and removes
files older than 14 days. It stops at the first failure, so a failed backup never
removes an older good one:

```sh
#!/bin/sh
set -eu
dir=/var/backups/nopacs
keep_days=14
file="$dir/nopacs-$(date -u +%Y-%m-%dT%H%M%SZ).backup"
nopacs backup create --data-dir /var/lib/nopacs --out "$file"
nopacs-server backup verify "$file" --data-dir /var/lib/nopacs
find "$dir" -name 'nopacs-*.backup' -mtime +"$keep_days" -delete
```

With systemd, a service and a timer, both in `/etc/systemd/system/`. The service runs as
the server's own user, so the socket accepts it; `Persistent=true` runs a backup missed
while the machine was off:

```ini
# nopacs-backup.service
[Unit]
Description=nopacs backup
After=nopacs.service

[Service]
Type=oneshot
User=nopacs
Group=nopacs
ExecStart=/usr/local/bin/nopacs-backup.sh
```

```ini
# nopacs-backup.timer
[Unit]
Description=nopacs backup, every night

[Timer]
OnCalendar=*-*-* 02:30:00
RandomizedDelaySec=10m
Persistent=true

[Install]
WantedBy=timers.target
```

```sh
sudo install -d -o nopacs -g nopacs -m 700 /var/backups/nopacs
sudo systemctl enable --now nopacs-backup.timer
systemctl list-timers nopacs-backup.timer          # the next run
sudo systemctl start nopacs-backup.service         # one now, to see it work
journalctl -u nopacs-backup.service                # what it printed
```

With cron, the same script, as the server's user (`sudo -u nopacs crontab -e`); cron
mails what a failed run prints:

```
30 2 * * *  /usr/local/bin/nopacs-backup.sh
```

**In a container.** The image has no shell and no `rm`, so the script above cannot run
inside it, and a file made inside the volume could not be removed from outside the
container by the image's tools. Take the backup over the API instead, from a timer on
the host, with an admin key in a file and the server's CA file if it has a private
one; the file is written on the host:

```sh
docker run --rm --user "$(id -u nopacs)" \
  -v /etc/nopacs/backup.key:/key:ro -v /etc/nopacs/ca.pem:/ca.pem:ro \
  -v /var/backups/nopacs:/backups \
  --entrypoint nopacs ghcr.io/amrshadid/nopacs:1.1.1 backup create \
  --server https://archive.example.org:8443 --key-file /key --ca-file /ca.pem \
  --out /backups/nopacs-$(date -u +%Y-%m-%dT%H%M%SZ).backup
```

Put that line in the script in place of the first two commands (verify then needs the
installation's key file: `docker cp nopacs:/var/lib/nopacs/key` to a safe place and
`nopacs-server backup verify FILE --key-file KEY`, on a machine with that file),
and run the script from the host's timer or cron as above. In Kubernetes the same is a
`CronJob` whose pod runs that image with `command: ["nopacs"]`, the same arguments, the
key and CA file mounted from a Secret, and a volume for `/backups`; a pod that cannot
write the volume, or a key without the admin role, fails the job, and the job's
failure is what to alert on. Run it with `concurrencyPolicy: Forbid`: the server
allows one backup at a time and answers another with exit 7.

**Where the files go.** Not on the disk of the server: a backup on the disk that fails
is lost with it. Copy each file to another machine or bucket as the script's last step
(`rsync`, `rclone`, or your site's backup system), and keep the installation's key file
in a third place: without it the backups open for nobody. Watch that the newest file is
recent (a check that its date is under 36 hours old, alerting if not); a timer that
stopped silently is the usual way to find out too late.

**Test the restore.** A backup is shown good only by a restore. Once, and after any
change of version or place, restore the newest file onto an empty data directory of a
spare machine with [`nopacs-server backup restore`](#restore) and look at what comes
up. `backup verify` shows the file is whole; it does not show the storages still
hold what the catalog needs. [Prove a restore is whole](#prove-a-restore-is-whole)
gives the steps and the checks, and why the spare machine must not reach the
live storages.

## Restore

> **Warning: a restore that can reach the live storages can harm the live
> installation.** It reads each storage where the backup names it. When the
> original storage is reachable at the restore, the restore takes its owner
> record over, and the live installation then serves nothing of that tenant
> (`State: fenced`) until it is taken back. A restored installation started
> later where it reaches an original storage is fenced instead, and writes
> nothing there, but serves nothing of that tenant either ([The original
> reachable later](#keep-the-restore-away-from-the-live-storages)). A rehearsal or a
> test restore is therefore safe only like this:
>
> 1. Copy the storages with their own tools (a directory's copy, a bucket's
>    versioned copy).
> 2. Restore on a machine that has no route to the originals ([Rehearse a
>    restore on an isolated network](#rehearse-a-restore-on-an-isolated-network)
>    is a complete example), or name every
>    copy at the restore with `--directory-root`, `--s3-endpoint` or
>    `--s3-bucket`; once one copy is named, a storage given none is refused
>    by name.
> 3. Keep the originals out of reach of the restored installation for as long
>    as it runs, after any restart too: the places named at the restore are
>    the ones it reads from then on.
> 4. Run the restore first with `--dry-run`, which writes nothing, and read
>    its output: for each storage, the place it would be read at ("was" names
>    the original), whether that place answers, the owner record found there,
>    and what the restore would do with it. It checks the file, the flags and
>    the storages, not the databases the restore loads, so the restore can
>    still refuse after it. Run the restore itself only when
>    no place listed is one a live installation writes; its own output lists
>    the places again.
>
> A replica and a primary with replicas are pointed at copies the same way,
> by a restore and by `--reconcile-only`. A restore that would take a storage
> a running server of the same installation still writes refuses: see
> [A running server's storages](#a-running-servers-storages). The run that shows each case, and
> the drill that proves a restore whole (counts, digests and the audit
> checkpoint), are in [Keep the restore away from the live
> storages](#keep-the-restore-away-from-the-live-storages) and [Prove a
> restore is whole](#prove-a-restore-is-whole).

A restore loads a backup into a data directory that is absent, empty, or holds
only the key file. The server must not run: the restore takes the same lock.

```sh
nopacs-server backup restore /backups/nopacs-2026-11-22.backup \
  --data-dir /var/lib/nopacs --key-file /safe/nopacs.key
```

The flags are `--key-file` (default: the data directory's), `--master-env` (the
variable holding the address of an *empty* database for the master, when it is
not SQLite in the data directory), `--scratch-schema` (the Postgres schema a
tenant on Postgres has its catalog rebuilt in; it must exist, and the tenant's
own database must be empty), `--take-over`, `--skip-object-check` (below),
`--dry-run` (below), and the three that point the restore at copies of the
storages
([Keep the restore away from the live storages](#keep-the-restore-away-from-the-live-storages)):

- `--directory-root NAME=PATH` gives the directory root `NAME` (one
  `storage.directory-roots` names) the absolute path of its copy;
- `--s3-endpoint URL=URL` moves an endpoint the installation lists in
  `storage.s3-endpoints`, and every S3 storage at it, to another;
- `--s3-bucket TENANT/STORAGE=BUCKET` gives one S3 storage another bucket;
- `--leave-storage TENANT/STORAGE` names a storage to read where the backup
  names it while the others are read at copies.

Each is repeatable and checked against the backup before anything is written:
a root, an endpoint, a tenant or a storage the backup does not hold is refused
(`the root fast, which the backup's installation does not name; its roots are:
main; nothing was written`), as is a replica or a primary with replicas, and
two S3 storages of a tenant left overlapping. Once any copy is named, every
storage of every tenant must be pointed at a copy or named with
`--leave-storage`; one left out is refused by name (`a restore onto copies
reads every storage at a copy, and these would be read, and their owner
records taken, where the backup names them: lab1/side. ...; nothing was
written`), so a storage forgotten is never read, and taken from the live
installation, by oversight. The new places are written into the restored
databases before any owner record or storage is read (an S3 storage's row as
its tenant's database loads, so a reception the backup holds unfinished on it
does not stop the restore), and the restored installation keeps them; the
report names each (`Storages read at the copies given, ...`, each endpoint as
stored, normalized) and so does the restore's audit entry. An endpoint refused
is never echoed: one written with user information would carry a credential.

### See what a restore would do: `--dry-run`

`--dry-run` opens the backup with the key file, checks it whole, and writes
nothing: no data directory is made, no database loaded, no owner record
written, and each storage is opened for reading only. It checks the file, the
flags and the storages as the restore does, with the restore's refusals and
exit status for those (a data directory that is not empty, a copy named for
one storage and none for another, a record naming another tenant): 0 when the
restore would proceed as far as those checks go.

It does not open the databases the restore would load, so a refusal that needs
one, or the lock, is met only by the restore itself: a Postgres master that is
not empty or does not answer, the data directory locked by another process (a
server still running), a tenant database that does not open, a setting the
master refuses. It reads each storage's row as the backup holds it, before the
restore brings the backup's schema up to this version.

```sh
nopacs-server backup restore /backups/nopacs.backup --data-dir /srv/test/nopacs \
  --key-file /safe/nopacs.key --directory-root archive=/srv/test/archive-copy --dry-run
```

```text
Dry run of a restore of installation mljydt5agiznztllupvezwpheu from a backup made at 2026-12-04T22:04:33Z. Nothing was written: no data
directory, no database, no owner record; each storage was opened for reading only.

Storages the restore would read at the copies given, not where the backup names them (and read there from now on):
  root archive: /srv/test/archive-copy (was /srv/archive)

Tenant lab1:
  storage main (directory)
    read at:      /srv/test/archive-copy/lab1
    was:          /srv/archive/lab1
    answers:      yes
    owner record: installation mljydt5agiznztllupvezwpheu, tenant d2x7k4qbn5mfwz3hcj6ruvteaa, generation 1
    the backup holds owner generation 1
    the restore would: take it over at owner generation 2

The restore would proceed: every storage marked "take it over" would have its owner record taken one
generation further at the place shown. Make sure no live installation still writes any of those places.
```

Each storage says what the restore would do with it: take it over at the
generation named; leave it as it is and its tenant fenced (its record names
another installation, with that record's words); or refuse, with the reason
(it does not answer, or its record names another tenant, a later generation,
or this installation without a MAC its key file makes). A refusal ends the
output with `The restore would REFUSE before writing anything`, then the
restore's own error. A place that is a live storage's, here or in a `was`
line you did not mean to read, is the place to stop.

What it does, in order:

1. **Checks the whole file** before writing anything: every chunk, every
   section's SHA-256, every schema version. A file that fails changes nothing.
2. **Loads each database** at its own schema version and brings it to this
   build's, then writes the places given by `--directory-root`,
   `--s3-endpoint` and `--s3-bucket` into it.
3. **Reads every storage's owner record** of every tenant, writing nothing
   ([When `--take-over` is needed](#when---take-over-is-needed)), and the
   liveness record beside each one it would take: one its server wrote as it
   stopped cleanly is taken at once; any other this installation wrote for
   the tenant, whatever its time, is watched for three minutes, and one
   renewed meanwhile refuses the restore ([A running server's
   storages](#a-running-servers-storages)). A tenant one
   of whose storages carries another installation's record (handed off by an
   export and imported there after the backup) is not reconciled: it is left
   *fenced* in the master, with the record's words as its reason, serving no
   data, its storages untouched, and the report names it; the other tenants are
   restored. Any other refusal stops the whole restore before any key is
   suspended or any storage taken: a storage refused after others were taken
   over would leave those taken from whoever writes them now.
4. **Suspends every key** (below).
5. **Reconciles each tenant with its storages**, one tenant at a time:
   - the owner record on each storage is taken one generation further, so no
     other installation still writing the storage goes unnoticed (see
     [Fenced](#fenced));
   - the correction records on the storages, which may be newer than the
     backup, are read. A record that does not verify under this key file for
     this tenant is treated as if it were not there, and reported. One that
     verifies is the tenant's own word, read by the same rule a rebuild reads a
     record with no row by. A record with no row in the backup becomes a
     correction as it says: a delete abandoned or undone shows its data; a
     delete committed, purging, purged, or still prepared (no one knows how it
     ended) holds its data hidden, left *unresolved* until an admin undoes or
     purges it, since no data is purged on a record's word; a relabel or a
     replace published is left unresolved, one prepared or abandoned is
     abandoned. A row the backup holds still prepared (the backup was taken
     before its request was answered) is moved to the state its record says,
     in the same way, and reported; left prepared, the server's start would
     roll it back against what the storages hold. A delete the backup holds
     committed whose record says undone is undone, its data shown: the record
     is written only once the undo has committed, and the delete kept would be
     purged after its grace. A delete whose row the backup holds prepared and
     whose record still says prepared (published and answered, its record's
     rewrite failed; or never published, which the record cannot tell apart)
     is taken as committed, its data hidden, and held unresolved until an admin
     undoes or purges it: shown, a withdrawn patient would be served again. A
     record of a purge over a row the backup holds committed leaves the row as
     it is, and is reported;
   - a delete of a patient made from its record holds, like the delete itself,
     data arriving under every label the patient had before a relabel, not only
     the label its record names, once every record (a relabel's among them) is
     read;
   - every delete the backup holds committed that the restore keeps is left
     *unresolved*, and none is purged until an admin confirms it: an undo made
     after the backup whose record was not rewritten looks the same as no
     undo, and a purge cannot be taken back. The report counts them. Review
     them with `nopacs correction list <tenant> --kind delete` and
     `nopacs correction show`; undo one that was undone with
     `nopacs correction undo`, and confirm one with `nopacs correction purge`,
     which purges it now (there is no way to confirm one and let its grace
     period run on);
   - a rebuild job the backup holds queued or running (one a server was working
     when the backup was made, whose worker is gone) is canceled, with the
     reason `canceled: ended by a restore or a reconcile`, and its shadow
     removed (its file beside a SQLite tenant's database, or its tables in the
     scratch schema), since the restore's own rebuild is refused while another
     is not ended;
   - the catalog is rebuilt from the storages; a delete made committed from its
     record then hides its data in the rebuilt catalog as its publish would, so
     an admin's undo shows it again and a purge removes all of it, the series'
     manifest and metadata included; a replace made committed from its record
     owns the revision it superseded, so its purge removes it;
   - a new event history begins, which tells every consumer of the feed to start
     again;
   - every object the rebuilt catalog names is asked for by its size on the
     storage its reads go to (a stat, or an S3 HEAD; not read; a replica's
     copy is not asked), as a scrub job of the tenant worked by the restore
     itself. An object missing, or not at the size that was archived, is
     recorded as a finding of that job (kind `missing` or `damaged`), which
     marks its instance damaged; the report counts them and names up to 20 by
     storage and series labels. An object its storage does not answer for (the
     storage does not open, or fails the stat) is counted *not answered* and
     its series named, with no finding; an instance the catalog counts that
     the check's job did not hold (archived on a clock ahead of this machine's)
     is counted *not reached*. In each case the restore still finishes (the
     installation is restored and may be served), the report never says all
     were checked, and the command then exits non-zero: `the restore finished
     and the installation may be served, but its check of every object's size
     found 2 wrong ...`. The bytes themselves, and every replica's copy, are a
     scrub's to read: the restore queues a scrub of every storage, which runs
     when the server starts (`read by scrub job restore-scrub-..., queued to
     run when the server starts`), so the server's schedule does not take the
     check, which read no byte, for the last scrub; none is queued when
     `scrub.interval` is `0` (run `nopacs job scrub <tenant>`).
     `--skip-object-check` leaves this check out, and the report says it was
     not made.
6. **Writes the installation's id last.** A restore stopped half way leaves a data
   directory the server refuses to start on, with a marker saying a restore was
   interrupted. Remove the contents of the data directory except the key file
   (and empty the Postgres schemas it filled), then run the restore again.

Then it prints what came back, and, per tenant, what is lost: configuration
changed after the recovery point (the storages show only what corrections did),
the receptions that were unfinished (the sender must send those files again),
the bytes of held quarantined files that were in the incoming area (their records
come back marked *incoming lost*), the events after the recovery point, and the
audit entries after it. The restore's own audit entry is in the master's log.
Under *external credentials to re-enter* it names, by file name only, each TLS
file a receiver or a sender names that the restored data directory lacks
(`sender peer: TLS certificate authorities ca.pem, TLS client certificate
client.pem, TLS private key client.key`): put each back in `tls/<tenant>/`
before that receiver or sender is used; without them a receiver does not listen
and a sender cannot connect. An import names them the same way.

A restore that stops prints instead, on standard error, that it did NOT finish
and what it had done: the tenants done before keep their lines, and the tenant
it stopped on says `STOPPED here; the reason follows this report. This tenant
is not reconciled.`, naming only the owner records it had already taken.

Start the server afterwards with `nopacs-server serve --data-dir /var/lib/nopacs`.

### Keys come back suspended

A key revoked, or a grant removed, after the backup would otherwise work again.
So **every key is suspended** by the restore: it is refused for remote callers
(the same answer as for a key that is no good), whatever its row said.

Review the keys, then reinstate those that should work, on the machine's local
socket, where commands need no key:

```sh
nopacs key list --data-dir /var/lib/nopacs          # each shows as suspended
nopacs key revoke <id> --yes --data-dir /var/lib/nopacs   # one that should stay ended
nopacs key reinstate <id> <id>... --data-dir /var/lib/nopacs
nopacs key reinstate --all --data-dir /var/lib/nopacs
```

`nopacs key reinstate` (`AccessService.ReinstateKeys`) clears the suspension of
the keys named, at most 1000 at a time, or of every suspended key with `--all`,
which prints only the count. A key named that is not suspended is left as it is
and said so. Each key reinstated has its own entry in the installation's audit
log, with the key's id as its object. Reinstating does not bring back a revoked
or expired key: it stays refused. Only the local operator may reinstate: a key
is answered permission denied whatever its grants, since every key may be
suspended and none may lift a suspension. Review which keys deserve it first:
that is the point of the suspension.

Rotating a key on the local socket (`nopacs key rotate <id>`) is the other way
back: the successor is shown once, holds the same grants, holder, networks and
client certificate, and is not suspended, while the old key stays refused. Use
it for a key whose secret may have leaked while the installation was down.

### Open links are ended

A [study link](../use/study-links.md) or a [download package's
link](../use/packages.md) is opened without a key, and one revoked after the
backup would otherwise open again. So the restore **revokes every link of both
kinds that the backup holds open**, in each tenant it brings back; a reconcile
(below) and a `tenant import` do the same. The report counts them for each tenant,
and so does the audit entry (`links_revoked`). An ended link is never opened
again: make new ones, with the keys you reinstated, for the people who still need
them. Links of one instance ([download links](../use/links.md)) are not kept in
the database and live for minutes; they end with the key they were made by.

### Naming rules with identifying labels are listed

A naming rule that puts a value identifying a person into labels as received,
such as a plain `{PatientID}`, is refused when it is set unless someone allows
it (`--allow-identifying-labels`). A restore brings rules back as they were
saved and judges none, so for each tenant the report lists the receivers whose
rule makes such labels: the receiver's own rule, or an archive rule of the rule
set it runs, with the placeholders and never a value. A reconcile (below) does
the same. Nothing is changed, since a rule may be meant.

Labels are never withheld: every key that lists the archive, a masked key's
too, reads them, and so do the logs, events, audit entries and webhooks. Once
the server runs, look at a rule and change it where it is not meant:

```sh
nopacs receiver show <tenant> <receiver>
nopacs receiver update <tenant> <receiver> --naming-patient 'pat-{#PatientIdentity}' \
  --naming-study 'stu-{#StudyInstanceUID}' --naming-series 'ser-{#SeriesInstanceUID}'
nopacs route get <tenant> <receiver>    # an archive rule's; a new version: nopacs route create
```

A new rule labels what arrives from then on; labels already made stay.

## Prove a restore is whole

A restore that ends with exit 0 says the databases came back, the catalog was
rebuilt from what the storages hold, and every object the catalog names is on
its storage at its recorded size. It does not say that every object the
archive held before is there with the same bytes, nor that the audit log goes
on from where it stood. This walkthrough shows both, on a spare machine,
against a manifest kept outside the installation. It was run as written on a
disposable installation with synthetic data (2 patients, 2 studies, 4 series,
12 instances); the outputs below are that run's, shortened.
[Rehearse a restore on an isolated network](#rehearse-a-restore-on-an-isolated-network)
does the same in containers, with PostgreSQL and an S3 server over TLS, from
the backup to every check.

### Before the backup: keep a manifest outside the installation

Make two keys for the check, a reader on the tenant (for the catalog and the
files) and an admin on the tenant (the least role that verifies and exports the
tenant's audit log); the installation's own log is read on the local socket.

```sh
nopacs key create --holder restore-check-reader --role reader --tenant lab1 --expires 7d --out /safe/reader.key
nopacs key create --holder restore-check-audit --role admin --tenant lab1 --expires 7d --out /safe/audit.key
```

Then, with `R="--server https://archive.example.org:8443 --key-file /safe/reader.key"`
and `A=` the same with `/safe/audit.key`, keep in `/safe` (not on the server):

```sh
# the catalog: counts, labels, UIDs, sizes and each series' manifest digest
nopacs catalog patients lab1 --json $R > /safe/before-patients.json
nopacs catalog studies lab1 --json $R > /safe/before-studies.json
nopacs catalog series lab1 --json $R > /safe/before-series.json
# every instance as the API serves it, with its SHA-256 (BagIt manifest)
nopacs dataset download lab1 --modality MR --out /safe/before-bag --layout bagit $R
# the key that checks the audit seal, and the newest checkpoints
nopacs audit public-key $R > /safe/audit-key-1.pem
nopacs audit checkpoints --tenant lab1 --limit 1 --json $A > /safe/before-cp-lab1.json
nopacs audit checkpoints --limit 1 --json --data-dir /var/lib/nopacs > /safe/before-cp-installation.json
nopacs audit export --tenant lab1 --out /safe/before-audit-lab1.jsonl $A
```

The download selects every series of the modality given; name the patients
instead (`lab1 PATIENT...`) or use `--refs-file` for a tenant with several
modalities. The digest is over the stored bytes as the API serves them, the
same representation both times. `audit export` prints the last digest to keep:

```text
Exported:    seq 1 to 77: 77 entries, 3 checkpoints (0 pruned)
Last digest: e81a37ad920f1d81333ce00881a4adc74dd92e48bb6e9c7e4a0aa8c3dbcb5d27 (keep it outside the installation, for audit verify --expect-digest)
```

The public key is derived from the key file and is never stored in a database,
so a copy kept in `/safe` is what an outsider checks the signatures with
([Running nopacs](running.md#check-that-the-audit-log-was-not-changed)).
Then make the backup and check it with the key file kept apart:

```sh
nopacs backup create --out /backups/nopacs.backup --data-dir /var/lib/nopacs
nopacs-server backup verify /backups/nopacs.backup --key-file /safe/nopacs.key
```

```text
The backup /backups/nopacs.backup of installation mljydt5agiznztllupvezwpheu, made at 2026-12-04T22:04:33Z, is whole: every chunk opened with the key file,
every line in its layout and every count right, each section's SHA-256 the footer's, nothing after the footer,
and every schema version one this nopacs restores. Nothing was written.
```

Copy the storages with their own tools at the same time (a directory's copy, a
bucket's versioned copy).

### Keep the restore away from the live storages

A restored installation reads its storages where the backup says they are: a
directory storage under the root its installation names (`storage.directory-roots`,
by absolute path), an S3 storage at its endpoint, bucket and prefix. Neither
can be pointed elsewhere once the server runs: a root that holds a storage
cannot be changed, and a storage's root and path cannot change once it holds a
file.

```text
$ nopacs setting set storage.directory-roots fast=/srv/archive-copy
nopacs: setting set: the root fast holds the storage main of the tenant lab1; move or remove the storage before the root is changed or removed
```

So **name the copies at the restore**. On a machine that can still reach the
originals, every storage must be given its copy, or the restore reads the
original; once one copy is named, a storage given none is refused by name
unless `--leave-storage` names it:

```sh
nopacs-server backup restore /backups/nopacs.backup --data-dir /srv/test/nopacs \
  --key-file /safe/nopacs.key --directory-root fast=/srv/test/archive-copy
```

```text
Storages read at the copies given, not where the databases named them (and read there from now on):
  root fast: /srv/test/archive-copy (was /srv/archive)
...
Tenant lab1:
  storage main taken over at owner generation 1
  correction records read: 0
  catalog rebuilt from the storages by job restoreaa45946e46939e00 (done)
  objects: all 12 the catalog names are on their storages at their recorded size (each asked by size
    on the storage its reads go to, not read; their bytes, and the replicas' copies, are read by scrub job
    restore-scrub-5f0c2a91d4e7b836, queued to run when the server starts)
```

For an S3 storage, `--s3-endpoint https://s3.example.org=https://s3-copy.example.org`
moves every storage at that endpoint to the copy's (the new endpoint takes the
old one's place in `storage.s3-endpoints`, with its flags), and
`--s3-bucket lab1/cloud=archive-copy` gives one storage the bucket of its copy;
the copy's credentials are the storage's own, so the copy must accept them.
The restore takes the owner records of the copies only. In the run, the
original installation's storage was byte for byte as before (one SHA-256 over
every file), and the original installation, started again, served the tenant
(`State: ready`, 2 patients).

A replica and a primary with replicas are pointed at copies the same way: the
copy holds the same objects, and the replica stays a replica of its primary.
With `--reconcile-only` the same flags move the S3 storages' rows in the
databases the site restored, all of one tenant's in one write judged on
where they end (two storages may swap buckets), after every owner record
and liveness record has been read at the copies and the reconcile's
marker written. What happens when a restore reads an
original, seen in the run:

- **The original reachable at the restore, no flag given, its server
  stopped.** (A running one refuses the restore: [A running server's
  storages](#a-running-servers-storages).) The restore reads it and takes its owner record one generation
  further (`storage main taken over at owner generation 1`). The original
  installation, started again, then serves nothing of the tenant: `State:
  fenced`, reason `the storage main's owner record is at generation 1, past
  the 0 this tenant's database holds: a restore or an import since took the
  storage over`. Bringing it back takes `nopacs-server backup restore
  --reconcile-only --take-over` on it (which suspends every key and rebuilds
  the catalog), then `nopacs tenant reclaim`.
- **The original reachable later.** A restored installation whose copy sat at
  the original's path, started later where that path reaches the original
  storage, is fenced, and the original storage is left as it was. When the
  original holds no owner record: `State: fenced`, reason `the storage main
  holds no owner record, and this tenant wrote one at generation 1: it is not
  the storage the tenant took over, ...`. When it holds a record of this same
  installation at generation G (it exported, or reclaimed, before the backup)
  and the restored database is at G+1 (the restore took the copy one
  generation past the backup's G): reason `the storage main's owner record is
  at generation 1, behind the 2 this tenant's database holds, and no write of
  generation 2 is pending: this is not the place the tenant took over ...`.
  When the live installation moved the original on after the backup (an
  export or a reclaim), so that the original and the restored copy are at the
  same generation: reason `the storage main's owner record is at generation
  2, the generation this tenant's database holds, but was written at ...`, since
  every record is written with the time the database records beside its
  generation, and a record of that generation written at another time is
  another copy's.
  A record behind the database is accepted only while the database marks a
  generation's write pending, which only an export, a reclaim or a storage
  switch stopped between its database write and its record's write leaves,
  and only when it is the very record that write was to replace: the database
  keeps that record's time beside the mark. The original one generation
  behind was written at another time, so it is fenced too. A write that an
  earlier version left unfinished has no such time: unless that write
  reached the storage after all, or is at generation 1, the storage's first,
  the tenant is fenced after the upgrade until `backup restore
  --reconcile-only --take-over` takes its storage back. A fenced tenant serves
  nothing, and the fence stays once its cause is gone: point the restored
  installation at its own copies (or take the storage back), then run
  `nopacs tenant reclaim <tenant>`. So
  restore onto copies with `--directory-root`, `--s3-endpoint` or
  `--s3-bucket` (the restored installation then reads the copies' own places
  from then on), check the places with `--dry-run` first, and keep the
  originals out of reach of the restored installation for as long as it
  runs.

### A running server's storages

An owner record cannot say whether the installation that wrote it still runs:
a backup restored on another host carries the same installation id and key
file, and the live storage's record agrees with the backup. So a running
server rewrites a second record on each storage of each tenant it serves,
`meta/.owner-alive.json`, once a minute, on a timer of its own: the
installation, the tenant, a run id drawn when the server started, a counter
that moves at each write, the time, and a MAC under the key file. A tenant
is renewed while its last check of the owner records let this installation
write and it is ready (or moved, still read); a fenced tenant's server
stops renewing it, and so does a server whose tenant database stops
answering, until it answers again. A server that stops cleanly (a stop
signal, once it has drained its requests) writes each record a last time,
marked stopped, within five seconds. A scrub leaves the key alone.

Before a restore (or `--reconcile-only`) takes a storage whose owner record
agrees with the database, without `--take-over`, it reads that record. One
marked stopped is taken at once: the last server stopped cleanly, and one
started again writes a running record, which its own check of the owner
records follows. Any other one this installation wrote for the tenant (the
last server crashed, was killed, or could not write its last record) is
read again three minutes later, whatever time it carries: only its bytes are compared, so the
clocks of the two hosts need not agree. A restore that finds one therefore
waits up to three minutes once, for all its storages together, and only
when the last server did not stop cleanly: three
renewal periods, so that a renewal made late by a slow storage or a busy
host is still seen. Changed, the record is a running server's, and the run
refuses before writing anything (a reconcile told to read copies reads the
records at the copies, its marker and settings not yet written):

```text
backup: the tenant lab cannot be reconciled with its storages: the storage main is written by a running
server of this installation: its liveness record (run 01K..., renewed at 2026-12-21T10:00:00Z) was renewed
again, at 2026-12-21T10:01:00Z, while the restore watched it for 180 seconds. ...
```

Unchanged, or absent, or not made under this key file, it is a stopped
server's, and the storage is taken as before. `--dry-run` lists the record
under `liveness:` and does not wait. `--take-over` skips the
watch: give it only when no server writes the storage.

What stays weak: a server that crashed or was killed less than three
minutes before the restore still looks live, and the restore refuses until
it is run again; a
server paused for longer than the watch (a suspended virtual machine), or
whose tenant database was down through it, looks stopped (the record is
advice; the owner record's generation stays the only fence, so the live
tenant is then fenced, as before). Each renewal is one small write per
storage per tenant per minute: on S3, 1,440 PUT requests a day per storage.

### Restore and check

```sh
nopacs-server backup restore /backups/nopacs.backup --data-dir /var/lib/nopacs --key-file /safe/nopacs.key
nopacs-server serve --data-dir /var/lib/nopacs --listen 0.0.0.0:8443 --tls-cert server.pem --tls-key key.pem
nopacs key list --data-dir /var/lib/nopacs                 # every key suspended
nopacs key reinstate <reader-id> <audit-id> --data-dir /var/lib/nopacs
```

Until reinstated, the check keys are refused (`the request carries no valid
key`, exit 3). Then, on the restored server, each check against what `/safe`
holds:

| Check | Command | Passes when |
|---|---|---|
| Counts and identifiers | `nopacs catalog patients\|studies\|series lab1 --json $R`, compared with the files kept | the patients, studies, series, instances, labels, UIDs, sizes and series manifest digests are the same |
| Every object, same bytes | `nopacs dataset download lab1 --modality MR --out /safe/after-bag --layout bagit $R`, then `diff <(sort /safe/before-bag/manifest-sha256.txt) <(sort /safe/after-bag/manifest-sha256.txt)` | the download exits 0 and the two manifests are equal |
| Bytes against the catalog | `nopacs job scrub lab1 --wait --data-dir /var/lib/nopacs` | it ends `done` with no finding (`nopacs job findings lab1`) |
| Audit continuity | `nopacs audit verify --tenant lab1 --expect-seq 77 --expect-digest e81a37ad... $A`, and with `--data-dir` for the installation's log and its own kept values | exit 0 and a `Status:` of `verified:` with a positive number of entries (`nothing verified yet` is not a pass: no entry was sealed, so nothing was checked) |
| Audit, outside the server | `nopacs audit export --tenant lab1 --out /safe/after-audit-lab1.jsonl $A`, then `python3 scripts/prove/audit_verify.py /safe/after-audit-lab1.jsonl --public-key 1=/safe/audit-key-1.pem --expect-seq 77 --expect-digest e81a37ad...` | `audit_verify: ok`, every signature checked by openssl with the key kept, not the one in the file |

`nopacs dataset check lab1 /safe/before-bag $R` answers whether the restored
catalog still serves each file of the kept bag (`12 present, 0 changed, 0
missing`); it asks the catalog and reads no storage, so it does not replace the
download or the scrub. The audit log of the restore goes on from the kept
checkpoint: every entry and checkpoint up to seq 77 is in the restored log
unchanged, and the entries after it are the restore's and the check's own.
Entries written after the backup's recovery point are gone, and a checkpoint
kept after the backup shows it (`audit_verify: ROLLED_BACK at seq 18: the last
sealed seq 18 is below the expected 27`, exit 1): hold the restored log to the
checkpoint kept at the backup, and read a later one as the measure of what was
lost.

### Where recovery stops, and how it shows

| Missing or wrong | What the operator sees |
|---|---|
| The key file absent | with no `--key-file` and no key file in a new data directory: `secret: the directory of the key file /var/lib/nopacs/key does not exist`, exit 4; nothing written |
| Another installation's key file | `backup verify` and `backup restore`: `the backup does not open: it was changed, cut short or extended, or it was made with another key file`, exit 2; nothing written |
| The backup cut short, or one byte changed | the same message, exit 2, from `backup verify` and from `backup restore` before it writes anything |
| The storage absent at its path | the restore loads the databases, then stops: `the tenant lab1 cannot be reconciled with its storages: the storage main cannot be opened: storage.directory.root: the directory of the root fast is not there on this server`, exit 5, no key suspended; the server then refuses the directory (`a restore was interrupted: remove the data directory's contents except the key file ... then run restore again`) |
| A root, endpoint, tenant or storage named by `--directory-root`, `--s3-endpoint`, `--s3-bucket` or `--leave-storage` that the backup does not hold | `--directory-root names the root slow, which the backup's installation does not name; its roots are: fast; nothing was written`, exit 2; the data directory is not made |
| A storage given no copy while another is | `a restore onto copies reads every storage at a copy, and these would be read, and their owner records taken, where the backup names them: lab1/side. ...; nothing was written`, exit 2; the data directory is not made |
| A storage that does not answer for some objects at the check | the restore finishes, the report counts them `NOT answered by their storage` and names their series; the command exits 5 with the installation restored |
| One object missing from the storage copy | the restore finishes, and the report names it (`objects: 12 checked, asked by size on the storage each one's reads go to; 1 MISSING from their storages, 0 NOT at their recorded size, 0 NOT answered by their storage, 0 the catalog counts NOT reached`, then `missing storage main, series PATIENT/STUDY/SERIES, finding sf-...`); the restore then fails with `the restore finished and the installation may be served, but its check of every object's size found 1 wrong`, exit 5. The installation is restored. The finding (kind `missing`) is in `nopacs job findings lab1` and marks the instance, so a download fails it (`the archive reported it missing or damaged on its storage`, exit 10) |
| One object cut short or extended in the storage copy | the same, `1 NOT at their recorded size`, a finding of kind `damaged` |
| One object altered in the storage copy, its size the same | not seen by the restore (exit 0): its check asks each object's size, not its bytes. The scrub ends `partial` (exit 11) with a finding of kind `damaged` naming the instance, and the download's digests differ |

Counts alone therefore do not prove a restore whole: the restore's own check
finds an object missing or of another size; one changed in place is found only
by the download's digests or by the scrub. `--skip-object-check` leaves the
restore's check out (`objects: NOT checked (--skip-object-check)` in the
report), for a storage too large to ask object by object before the server
starts; run the scrub then.

## Rehearse a restore on an isolated network

The surest rehearsal restores the backup where nothing can reach the live
storages: a second host, or containers on a network with no route out. The
copies then take the live names (the backup's PostgreSQL and S3 addresses
resolve to the copies), so no `--s3-endpoint` or `--directory-root` is
needed, and a mistake cannot touch the live installation. This section is one
complete example with Docker, every step in order. It was run as written on
one machine (an Apple silicon Mac, Docker 29 in Colima, `linux/arm64`), the
live site on a network of its own, with synthetic data: 2 patients, 4
studies, 8 series, 48 instances, an S3 storage over TLS with a private
authority, the master and the tenant on PostgreSQL. The outputs below are
that run's, shortened. `scripts/prove/restore-rehearsal.sh` (`make
prove-restore-rehearsal`) runs the same steps, the live site included, and
removes everything it made.

### What the rehearsal needs

| From the live site | How it reaches the rehearsal | Its acceptance |
|---|---|---|
| The server's version and image | The same image, pulled by digest or loaded from a saved copy (below) | `nopacs version` prints the same version and commit on both |
| The backup | Copied as a file: `nopacs backup create`, then `docker cp` or `scp` | `nopacs-server backup verify` on the rehearsal says `is whole`, and the file's SHA-256 is the one printed when it was made |
| The installation key file | Copied apart from the backup, by another way | The verify opens the file with it |
| Every bucket of every tenant the backup holds | A copy made with the S3 server's own tools (`mc mirror`, a replication, a versioned copy) | The copy's object count is the source's; the restore's check finds every object at its size |
| The S3 identities and their policies | An export of the S3 server's identities (`mc admin cluster iam export` on a MinIO-compatible server), or the same identities made again by hand. **The export holds every identity's secret key: treat it as a secret.** | The storage answers at the dry run with the credentials the backup holds |
| The PostgreSQL roles and their passwords | From your own secret store: the tenants' addresses in the backup keep their user and password | The restore loads every tenant's database |
| The CA's public certificate, when the S3 server's certificate is a private authority's | A copy of the public certificate only, never its key | The dry run says `answers: yes` |
| What the restore is judged against | Kept outside the installation before the backup ([Before the backup](#before-the-backup-keep-a-manifest-outside-the-installation)) | The checks below |

A full backup holds every tenant, and a restore reconciles every tenant's
storages: a storage it cannot open stops the whole restore before any key
is suspended or any storage is taken. Rehearsing one tenant of many therefore
needs the buckets (or directories) of all of them, each under the name the
backup saved. To move one tenant alone, use an [export and an
import](#moving-a-tenant-to-another-installation) instead.

### Record the images

Record the image ID and platform of every service image the rehearsal uses,
and keep an authorized copy of each: a registry may stop serving a pinned tag
or digest (a third-party S3 image did), and the rehearsal must be repeatable
with the same bytes.

```sh
for i in ghcr.io/amrshadid/nopacs:1.1.1 postgres:17 "$S3_IMAGE" alpine:3.20; do
  docker image inspect -f '{{.Id}} {{.Os}}/{{.Architecture}} {{index .RepoTags 0}}' "$i"
done
docker save -o rehearsal-images.tar ghcr.io/amrshadid/nopacs:1.1.1 postgres:17 "$S3_IMAGE" alpine:3.20
```

The run's images (the nopacs image was built from the checkout with `make
image`; use the released one in a real rehearsal):

```text
sha256:fb8c38a9d07431c753688671e5a4c31d3030077ea1c8dcbe65332623e07feb56 linux/arm64 nopacs:rehearsal
sha256:0d938e975177bef9f1f61f3f9dbcf2e0aa0a139568f66d3415ed8892eb97f6ac linux/arm64 postgres:17
sha256:c20d112390b9a9ce8c11b8af95ad35bcaa62f4759663c09c936cd8d2b511f329 linux/arm64 pgsty/silo@sha256:c20d1123...
sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc linux/arm64 alpine:3.20
```

On the rehearsal host, `docker load -i rehearsal-images.tar`, then run the
same `docker image inspect` and compare: the IDs must be the same, and the
platform the host's (an `amd64` image loaded on an `arm64` host runs under
emulation, if at all).

### On the live site, before the backup

Keep the manifest, the catalog and the newest audit checkpoints as
[Before the backup](#before-the-backup-keep-a-manifest-outside-the-installation)
says; here, on the server's local socket:

```sh
docker exec nopacs nopacs catalog series lab1 --all --json > keep/series.json
docker exec nopacs nopacs dataset download lab1 --receiver tree --layout bagit --out /tmp/before-bag
docker cp nopacs:/tmp/before-bag keep/before-bag
docker exec nopacs nopacs audit verify --tenant lab1       # Last checkpoint: seq ..., Its digest: ...
docker exec nopacs nopacs audit verify                     # the installation's log, the same two values
```

Keep the `Last checkpoint` seq and `Its digest` of each log. Then the
backup, the key file apart, the bucket's objects and the identities:

```sh
docker exec nopacs nopacs backup create --out /var/lib/nopacs/nopacs.backup
docker cp nopacs:/var/lib/nopacs/nopacs.backup transfer/backup/
docker cp nopacs:/var/lib/nopacs/key transfer/key/nopacs.key    # carried apart from the backup
mc mirror live/nopacs-lab1 transfer/nopacs-lab1                  # every bucket of every tenant
mc admin cluster iam export live                                 # s3-iam-info.zip: a secret
```

```text
Backup:       /var/lib/nopacs/nopacs.backup: 297.3 KiB, SHA-256 6420a1f2442815ffd9276de80b0c326d16ad14dc07effdd49fadf0980dc07572
Tenant lab1:  as of 2026-12-06 14:33:10 +00:00: 134 tables, 415 rows
```

### 1. An internal network, checked first

```sh
docker network create --internal rehearsal
docker network inspect -f '{{.Internal}} {{range .Containers}}{{.Name}} {{end}}' rehearsal
```

`--internal` gives the network no route out and no published port. Check
again once the services run: `true` and only the rehearsal's containers,
and `docker port NAME` empty for each.

```text
true rehearsal-s3 rehearsal-postgres
```

### 2. PostgreSQL under the saved name

The tenants' addresses in the backup name the host `postgres`, so the
service takes that alias. The master's database and each tenant's are
empty, each owned by the role its saved address logs in as, at the same
password; the scratch schema a tenant on PostgreSQL rebuilds its catalog in
is made in the tenant's database, owned by its role.

```sh
docker run -d --name rehearsal-postgres --network rehearsal --network-alias postgres \
  -e POSTGRES_PASSWORD="$(openssl rand -hex 16)" postgres:17
docker exec rehearsal-postgres pg_isready -U postgres -h 127.0.0.1     # again until it answers
docker exec -i rehearsal-postgres psql -v ON_ERROR_STOP=1 -U postgres <<SQL
CREATE ROLE nopacs LOGIN PASSWORD '$MASTER_PASSWORD';
CREATE DATABASE nopacs OWNER nopacs;
CREATE ROLE lab1 LOGIN PASSWORD '$LAB1_PASSWORD';
CREATE DATABASE lab1 OWNER lab1;
SQL
docker exec rehearsal-postgres psql -U lab1 -d lab1 -c 'CREATE SCHEMA rebuild'
```

### 3. The S3 server over TLS, with the copied bucket and identities

The storage's endpoint in the backup is `https://s3`, so the copy answers
the name `s3` on port 443 with a certificate for that name, issued by the
same private authority (`public.crt` and `private.key` in the volume
`rehearsal-s3-certs`). The example's server is MinIO-compatible, so its
own client copies the bucket in and imports the identities; `transfer` is a
volume holding the bucket's copy and the export.

```sh
docker run -d --name rehearsal-s3 --network rehearsal --network-alias s3 \
  -e MINIO_ROOT_USER=rehearsal-root -e MINIO_ROOT_PASSWORD="$COPY_ROOT_PASSWORD" \
  -v rehearsal-s3-certs:/certs:ro -v rehearsal-s3-data:/data "$S3_IMAGE" server /data --address :443 --certs-dir /certs
alias mc='docker run --rm --network rehearsal -w /transfer -e SSL_CERT_FILE=/ca/ca.crt \
  -e MC_HOST_s3=https://rehearsal-root:$COPY_ROOT_PASSWORD@s3 \
  -v rehearsal-ca:/ca:ro -v rehearsal-transfer:/transfer --entrypoint mc $S3_IMAGE'
mc mb s3/nopacs-lab1
mc mirror nopacs-lab1 s3/nopacs-lab1
mc admin cluster iam import s3 s3-iam-info.zip
```

The import brings back each identity with its policy: here `lab1-writer`,
which may use the bucket `nopacs-lab1` and no other. Then write a marker
that only the copy holds, so you can tell which server answers the name:

```sh
mc mb s3/rehearsal-marker
mc cp marker.txt s3/rehearsal-marker/marker.txt     # "the copy, made 2026-12-06T14:33:15Z"
```

### 4. The key, the authority and the backup, for user 65532

The image runs as user 65532. The key file and its directory must belong to
it and be private to it, and the CA's certificate, a public file, must be
readable by it; each goes on a volume of its own, mounted read only:

```sh
docker run --rm -v rehearsal-keys:/v alpine:3.20 sh -c \
  'chown -R 65532:65532 /v && chmod 0700 /v && chmod 0400 /v/nopacs.key'
docker run --rm -v rehearsal-ca:/v alpine:3.20 sh -c 'chown 0:0 /v/ca.crt && chmod 0444 /v/ca.crt'
docker run --rm -v rehearsal-backup:/v alpine:3.20 sh -c \
  'chown 65532:65532 /v/nopacs.backup && chmod 0400 /v/nopacs.backup'
```

(Each file was copied into its volume first, with `docker cp` into a
container that mounts it.) The restore's data directory is a new, empty
volume, `rehearsal-data`: mounted on `/var/lib/nopacs` it takes the image's
owner and mode. Every command below runs in a container of its own with
these mounts:

```sh
alias rehearse='docker run --rm --network rehearsal -e MASTER_DB -e SSL_CERT_FILE=/ca/ca.crt \
  -v rehearsal-ca:/ca:ro -v rehearsal-keys:/keys:ro -v rehearsal-backup:/backup:ro \
  -v rehearsal-data:/var/lib/nopacs ghcr.io/amrshadid/nopacs:1.1.1'
export MASTER_DB="postgres://nopacs:$MASTER_PASSWORD@postgres:5432/nopacs?sslmode=disable"
```

### 5. Verify, dry run, restore, serve

```sh
rehearse backup verify /backup/nopacs.backup --key-file /keys/nopacs.key
rehearse backup restore /backup/nopacs.backup --data-dir /var/lib/nopacs --key-file /keys/nopacs.key \
  --master-env MASTER_DB --scratch-schema rebuild --dry-run
```

```text
The backup /backup/nopacs.backup of installation mzfw4tqneqxspykcijn6zag4mq, made at 2026-12-06T14:33:10Z, is whole: ...
...
Tenant lab1:
  storage main (s3)
    read at:      https://s3, bucket nopacs-lab1
    answers:      yes
    owner record: none
    the backup holds owner generation none
    the restore would: take it over at owner generation 1

The restore would proceed: ...
```

The dry run prints the same endpoint and bucket as the live site would, since
the names are the same: the names alone do not prove which server answered.
The marker does, read through the same name from inside the network, and so
does the copy's owner record after the restore (below):

```sh
mc cat s3/rehearsal-marker/marker.txt       # the copy, made 2026-12-06T14:33:15Z
```

When the CA's certificate cannot be read by user 65532 (here `chmod 0400`,
still owned by root), the dry run says so instead of only that the storage
could not be reached:

```text
    answers:      NO: the storage main cannot be opened: opening the storage failed: the storage's TLS certificate is
      not trusted (signed by an unknown authority); SSL_CERT_FILE /ca/ca.crt cannot be read by user 65532: permission denied
      (read once per process; restart after changing it)
The restore would REFUSE before writing anything; the reason follows this report.
```

Make it readable again (`chmod 0444`), then restore and serve:

```sh
rehearse backup restore /backup/nopacs.backup --data-dir /var/lib/nopacs --key-file /keys/nopacs.key \
  --master-env MASTER_DB --scratch-schema rebuild
docker run -d --name rehearsal-nopacs --network rehearsal -e MASTER_DB -e SSL_CERT_FILE=/ca/ca.crt \
  -v rehearsal-ca:/ca:ro -v rehearsal-data:/var/lib/nopacs ghcr.io/amrshadid/nopacs:1.1.1 serve --master-env MASTER_DB
alias restored='docker exec rehearsal-nopacs nopacs'
```

```text
Tenant lab1:
  storage main taken over at owner generation 1
  correction records read: 0
  catalog rebuilt from the storages by job restore... (done)
  objects: all 48 the catalog names are on their storages at their recorded size (... read by scrub job
    restore-scrub-89c018c144a807b2, queued to run when the server starts)
```

The restore copied the key file into the data directory; the server, on the
same volume, needs no `--key-file`. The checks below run on its local socket,
where no key is needed (the keys came back suspended).

### 6. The checks

Each against what was kept on the live site:

| Check | Command | The run |
|---|---|---|
| The same version | `restored version`, and `nopacs version` on the live site | the same version and commit |
| The tenant ready, on PostgreSQL | `restored tenant list --json` | `lab1`: `TENANT_STATE_READY`, `DATABASE_TYPE_POSTGRES` |
| Every series the same | `restored catalog series lab1 --all --json > after.json`, then compare each series of `keep/series.json` by `patientLabel`, `studyLabel`, `label`, `seriesInstanceUid`, `instanceCount`, `sizeBytes` and `manifestSha256` (`scripts/prove/rehearsal.py series keep/series.json after.json` does it) | 8 of 8 the same |
| The scrub the restore queued | `restored job list lab1`, the job `restore-scrub-...`; `restored job findings lab1` | `done`, 48 instances read, 0 warned, 0 refused; no finding |
| Every object, same bytes | `restored dataset download lab1 --receiver tree --layout bagit --out /tmp/after-bag`, `docker cp` it out, then `diff <(sort keep/before-bag/manifest-sha256.txt) <(sort after-bag/manifest-sha256.txt)` | 48 files, 0 missing, 0 extra, 0 changed |
| One object per patient, byte for byte | `cmp keep/before-bag/data/PATIENT/.../X.dcm after-bag/data/PATIENT/.../X.dcm` for one file of each patient | equal for both patients |
| Audit continuity | `restored audit verify --tenant lab1 --expect-seq 15 --expect-digest HEX`, and `restored audit verify --expect-seq 12 --expect-digest HEX` for the installation's log, with the values kept | `Status: verified: 59 entries, 2 checkpoints` and `verified: 16 entries, 3 checkpoints`, exit 0 |
| Which server was written | `mc cat s3/nopacs-lab1/meta/.owner.json` on the copy; `mc stat` of the same object on the live server | the copy's record at generation 1, written at the restore; the live bucket holds none |

### 7. Remove everything

```sh
docker rm -f rehearsal-nopacs rehearsal-s3 rehearsal-postgres
docker volume rm rehearsal-data rehearsal-keys rehearsal-ca rehearsal-backup rehearsal-transfer \
  rehearsal-s3-certs rehearsal-s3-data
docker network rm rehearsal
```

Delete the copies of the key file and the identity export where they were
carried, as you would any secret.

## Reconcile a site's own point-in-time recovery

A site may bring its databases back by its own means instead of a backup file:
a Postgres point-in-time recovery to a moment, a copy of the SQLite files (taken
with the server stopped, or online with SQLite's backup API, such as the
`sqlite3` program's `.backup`), a snapshot of the volume. Such a copy is
older than the storages: a delete, a relabel or a replace made after it is on
the storages and not in the databases, and a key revoked after it works again.
Before the server starts on it, reconcile it:

```sh
nopacs-server backup restore --reconcile-only --data-dir /var/lib/nopacs
MASTER_DB='postgres://...' nopacs-server backup restore --reconcile-only \
  --data-dir /var/lib/nopacs --master-env MASTER_DB --scratch-schema rebuild
```

No backup file is read. The installation must be in place: the key file in the
data directory (or `--key-file`), the master where the data directory or
`--master-env` says, and each tenant's database at the address the master holds
for it. The flags are those of a restore, without the file, those that point
at copies included: `--directory-root` (a disk mounted elsewhere than before),
`--s3-endpoint` and `--s3-bucket` (a bucket copied, or the same objects behind
another endpoint), and `--leave-storage`. An S3 storage's row is moved in the
tenant's database by a write only a reconcile makes, which moves a storage
that holds files, a replica and a primary with replicas: the copy holds the
objects the restored catalog names. A reconcile given any of them first
reads every storage at its copy, writing nothing: a storage's owner record
refused there, or a liveness record a running server renews, stops it with
the installation as it was. Only then does it leave its marker and write
the new places, so a run stopped after that leaves a data directory the
server refuses until the reconcile is run again. Each object is checked by its size
after the rebuild as after a restore, with `--skip-object-check` to leave it
out.

It refuses, changing nothing. A copy it refused still has every key at work and its
[scheduled backups](#let-the-server-make-them) as they were, which would remove those
of the installation it was copied from: start no server on it until a reconcile has
finished. The refusal says so. It refuses:

- a data directory a server or a restore runs on (it takes the same lock), and
  one a restore was interrupted in;
- an empty database (a recovery that did not restore it, or a mistyped address:
  it never fills one);
- a master with no installation id, one whose key check the key file does not
  open, or one of another installation than the data directory's id file names,
  each before anything is migrated, so a mistyped address that reaches another
  installation's master leaves it as it was;
- a database made from another baseline schema than this build's;
- an owner record that refuses the reconcile, other than another
  installation's (below): every storage's record is read before anything is
  written, so no key is suspended and no storage taken.

Then it does what a restore does after loading a backup, by the same code:
each database is brought to this build's schema; **every key is suspended**
([as after a restore](#keys-come-back-suspended)); and each tenant is
reconciled with its storages: owner records taken one generation further
(`--take-over` as for a restore), the correction records read against the rows
by the same rules (a record with no row, made after the copy, becomes a
correction as it says, a delete held hidden and unresolved for an admin; a
delete whose row stayed prepared is taken as committed and held unresolved
until an admin acts), every delete the database holds committed held
unresolved, a rebuild left queued or running canceled, the catalog rebuilt from
the storages, and a new event history begun, so a consumer's cursor from before
is refused with `EVENT_HISTORY_CHANGED` and starts again.

A tenant one of whose storages carries an owner record naming **another
installation** (handed to it by an export after the copy, and imported there)
is not reconciled: that installation writes the storage now. The tenant is left
*fenced* (read only) in the master, with the record's words as its reason, its
storages untouched and its rows and catalog as the copy holds them; the report
names it, and the other tenants are reconciled. Run the reconcile again with
`--take-over` only if you know that installation's claim is stale.

There is no backup to say when the copy was taken: each database's *recovery
point* is the newest rows it holds, and the report prints, per tenant, its
newest correction and newest reception, then what is lost as a restore's report
does: configuration changed after the point, receptions unfinished at it, events
and audit entries after it. The incoming area is in place, so a held
quarantined file whose bytes are there, of the recorded size and SHA-256, stays
held and can still be released; one whose bytes are missing or different is
marked incoming lost. A file in the incoming area that no row names any more,
because its row was written after the copy, is the only copy of a file whose
sender was told it was kept: the server's next start takes it in again
([When the database lost the last rows](../use/receiving.md#when-the-database-lost-the-last-rows)).
The data directory's id file is written if it is missing.

A reconcile stopped half way leaves a marker the server refuses to start on, as
do `backup create` and `tenant import`. Run the reconcile again: each step reads
what the last one left, and the catalog is rebuilt whole again. If it says a
storage's owner record is ahead, the first run had taken it: run it with
`--take-over`.

### When `--take-over` is needed

On each storage a tenant writes there is an *owner record* naming the
installation, the tenant and a generation. Two installations must not write one
storage, so the restore refuses a storage whose record:

- names **another installation**: that installation took the storage over (a
  hand-off, or a restore of its own) and writes it now. The restore, and a
  reconcile in place, leave that tenant fenced and go on with the others. Leave
  the storage to it. Give `--take-over` only if you know its claim is stale:
  that installation is gone and will never write the storage again, since
  `--take-over` takes every storage, and the other installation's live tenant
  would be fenced in its turn;
- names another tenant, or this installation at a later generation than the
  backup (or the restored database) holds: a restore or a reconcile since took
  it over. Stop whatever else uses it, then run again with `--take-over` if the
  storage is yours to take back;
- names this installation, but is not the record its database wrote there: one
  at an earlier generation, or at the same one written at another time. This is
  another copy of the storage: the original that a restored installation
  reaches, which the live installation may still write, or a copy older than
  the backup. Point the storage at the right place. Give `--take-over` only if
  this is that place and nothing else writes it. Rarely it is the tenant's own
  record: when the write of the record failed twice in a row (an S3 storage that
  stopped answering) and the first one arrived after the second was tried, it
  cannot be told from a copy's, so the tenant is fenced with nothing
  lost, and the reason says that a write was not finished. If nothing else
  writes the storage, `--reconcile-only --take-over` and a reclaim end it.

It refuses in the same way a storage that holds **no owner record** where the
backup (or the restored database) says the tenant wrote one: the original of an
installation that never exported, reclaimed or restored the tenant has none, and
neither does a copy made without the `meta/` folder. Give `--take-over` only if
this is the place the tenant must write and nothing else writes it.

Do not use it to get past the refusal without knowing why it came.

`--take-over` writes the owner records; it does not change a tenant's state in
the master. A tenant that was *moved* (handed off by an export) or *fenced* at
the recovery point, restored or reconciled with `--take-over`, stays moved or
fenced and serves no data until `nopacs tenant reclaim <tenant>` takes it back,
which then passes, since its storages' owner records name this installation.

### How the owner record is written, and what an S3 storage must do

Every write of an owner record (a restore, a reconcile, an import, an export's
and a reclaim's advance, and a storage switch) is **conditional**: it reads the
record with its version, judges it, and writes the next generation only if the
record is still that version. Two installations that take one storage at the same
moment cannot both succeed: the later is refused, naming the installation that
got there first (`it now names installation NAME at generation N; ownership was
not taken`), and nothing is overwritten, even by a run given `--take-over`. A
directory storage does this with a lock among the processes of one host; an S3
storage with `If-Match` and `If-None-Match` on `PutObject`.

An S3 server must therefore **enforce** those two headers. The first time the
server is asked to write an owner record, nopacs checks it, once per opening of
the storage: it puts an object named `.blob-cas-probe-` and twelve hexadecimal
digits under the storage's prefix (a name no key can have, and no listing shows),
puts it again with `If-None-Match: *`, then with an `If-Match` that is not its
ETag; each of the last two must be refused (412). It then deletes the object. The
storage's access key therefore needs `PutObject` and `DeleteObject` there, as it
does for archiving. A server that accepts either write, or answers 501, does not
enforce the condition; any other failure (a timeout, a 5xx, a 409
`OperationAborted`) decides nothing, and the check is made again at the next
write.

On a server that does not enforce the condition nopacs **refuses to take the
owner record** rather than write it without the condition. The refusal reads:

```text
the conditional put failed: the server does not enforce If-Match; use an S3 server that enforces If-Match and If-None-Match on PutObject (and lets this storage's key put and delete objects)
```

(with `If-None-Match` in place of `If-Match` when that is the header it ignored,
and `does not implement conditional writes` for a 501). A storage switch onto
such a storage ends refused with the owner record not taken; a restore, an
import, a reconcile, an export and a reclaim fail with it and write nothing.
Reading and checking owner records still work. What to do: use an S3 server that
enforces conditional writes (Amazon S3 does; so do the servers the test suite
runs against), or give the tenant a directory storage for the step.

## Moving a tenant to another installation

A move takes a tenant, with its configuration and its record of corrections,
from one installation (the *source*) to another (the *target*), leaving the
storages where they are. Both installations keep their own key files: they never
meet.

```mermaid
stateDiagram-v2
    [*] --> ready
    ready --> moved: nopacs tenant export
    moved --> ready: export failed before its summary, or nopacs tenant reclaim
    moved --> fenced: the target imported it, and the source checks its storages
    ready --> fenced: another installation took a storage over
    fenced --> ready: nopacs tenant reclaim, once the storages name this installation again
    fenced --> [*]: the tenant is the target's now, so it is removed here
```

### On the source: export

Run by an installation admin, on any machine that reaches the server:

```sh
nopacs tenant export lab1 --out lab1.export --key-out lab1.key
```

Both files must be new; neither is ever written over one that is there. The
server then:

1. makes the tenant **moved**: its reads are served while the storages' owner
   records still name this installation, every change is refused
   (FAILED_PRECONDITION, reason `TENANT_MOVED`), and its receivers stop
   listening within 5 seconds, freeing their ports for the target: a modality
   that sends then is refused at connection, not asked to retry, and `nopacs
   receiver list` shows each receiver down with "the tenant was handed to
   another installation by an export";
2. **drains** it: the reception pipeline stops (what it holds is archived or
   left in the incoming area with its place kept) and the background work of
   corrections finishes the step it is at. The drain waits up to 90 seconds;
3. takes the **owner record** of each storage one generation further;
4. streams the tenant's database without its catalog, encrypted under a
   **transfer key** made at random for this export. Every sealed value in it is
   opened with this installation's key file and sealed again under that key;
5. sends the summary with the transfer key last. The command writes the key,
   once, to `--key-out` with mode 0600, then puts the export at `--out`.

An export is refused while a rebuild of the tenant runs, while a correction of
it is prepared, or while another export or backup runs on this server (one runs
at a time).

If the command fails **before the summary**, no key reached anyone, and the
server gives the tenant back (ready again), with an audit entry saying so. Once
the export is whole the tenant **stays moved**, whether or not the command saw the
end of it. If the key file cannot be written after that, the tenant is moved and
its key is lost: reclaim it and export again.

Stop the tenant's senders' work first if it must not be cut: a job's unit in
flight stops, with its place kept.

**Carry the files safely and apart.** The export is useless without the transfer
key and the key is useless without the export, so send them by different routes
and delete both from the source machine and from any place in between once the
import has succeeded. Anyone who holds both can read the tenant's secrets.

### On the target: import

The target's server must be stopped. Before it, make the target's key and the
storages ready:

- the target must **list the tenant's storages**: a directory storage's root,
  by the same root name, in `storage.directory-roots`, or an S3 storage's
  endpoint. The files stay where they are;
- keys and grants stay with the source. Give the target's own keys grants on the
  tenant afterwards.

```sh
nopacs-server tenant import lab1.export --transfer-key lab1.key --source-audit-key <fingerprint> --data-dir /var/lib/nopacs
```

The transfer key opens the file but says nothing of who made it. The source
signs the whole export with its newest audit key, and the import needs that
key's fingerprint, learned from the source itself: `nopacs tenant export`
prints it ("Signed with") and the import line carrying it, and on the source
`nopacs audit public-key | openssl pkey -pubin -outform DER | sha256sum` gives
the same value. A match proves the file is, row for row, what the source
exported; a file signed by another key, or changed after the export, is
refused before anything is written. `--unverified-source` imports without it,
checking the file only against itself; the import's audit entry and output say
so, and so does the hand-off's marker in the tenant's own audit log
(`source_verified` false, `source_key` empty; with the fingerprint, true and
the fingerprint). The export's audit entry
records `audit_to_seq`, `audit_digest`, `audit_key` and `section_sha256`, and
the import's entry records the same values from the source side.

The tenant's values of the settings an installation decides for its tenants
(`receiver.ports`, the quotas, `deid.pixel-limit` and every other setting only
an installation's admin sets) are dropped: where a tenant's data may go and what
it may hold is the importing installation's decision. Each is named in the
output and in the import's audit entry; set them again with `nopacs setting set
NAME VALUE --tenant NAME`. A setting this version does not know (one from a
later version) is dropped the same way, so it never takes effect unseen after an
upgrade. An export whose source installation id is not a valid id is refused
before anything is written.

The flags are `--transfer-key` (required), `--source-audit-key` (required
unless `--unverified-source`), `--unverified-source`, `--drop-unopened-values` (below), `--master-env`, `--db-env` (the
variable holding the address of an *empty* Postgres schema to load the tenant
into; without it the tenant is SQLite in the data directory), `--scratch-schema`
(for a Postgres tenant's catalog) and `--take-over`.

It reads and checks the whole file under the transfer key first; nothing is
written if that fails. Then:

- the tenant's database is loaded, and every sealed value is opened with the
  transfer key and **sealed again under the target's key file**, so labels,
  remapped UIDs and date shifts stay what they were. The tenant keeps its name
  and its id;
- each storage's owner record is written naming the target, **one generation
  past the export's**. The source, at its next check of the records (within 30
  seconds if it is running, at once when it starts), fences the tenant: it
  writes nothing beside the target and serves none of the tenant's data;
- every correction record and hold record is **written again under the target's
  key**, so a rebuild or restore here verifies them. The tenant's manifests need
  no rewrite: their seal comes from the tenant's own UID key, which moves with
  the export;
- the catalog is rebuilt from the storages and a new event history begins;
- the tenant is registered last, with an audit entry, so a tenant the server
  opens was taken over whole.

An export an earlier version made may hold sealed values its transfer key does
not open: those of webhooks, nodes, retrieves, commitment requests and worklist
steps were left under the source's key file, where nothing on the target could use
them. The import then names them and writes nothing. Bring the source to this
version, [take the tenant back](#take-a-tenant-back-reclaim) there and export it
again.

When the source cannot export again, give the import `--drop-unopened-values`. It
imports the tenant without those values, and nothing that held one runs without it:

| What lost its value | What the import does | How it is given again |
|---|---|---|
| A sender's credential | turns the sender off | `nopacs sender update TENANT NAME --credential-file FILE --enabled` |
| A node's credential | keeps the node and its sign-in; a retrieve from it is refused | `nopacs node update TENANT NAME --credential-file FILE` |
| A webhook's credential | pauses the webhook, as `credential left out`: a resume is refused until the credential is given again or removed | `nopacs webhook update TENANT NAME --credential-file FILE` (or `--no-credential`), then `nopacs webhook resume` |
| A webhook's secret | pauses the webhook and puts a secret nobody holds in its place | `nopacs webhook rotate TENANT NAME --overlap 0s`, then `nopacs webhook resume` |
| A retrieve's selection | cancels the retrieve | `nopacs node retrieve` with the studies |
| A commitment request | ends it as undelivered | the device asks again |
| A worklist step | removes the step | `nopacs worklist create TENANT --file STEP.json` |

A webhook that lost both is resumed only after both are given. A resume before its credential is
given again, or removed with `--no-credential`, or the webhook taken out of the FHIR server mode,
is refused (`FAILED_PRECONDITION`), so it never calls the FHIR server without one. The output names each value with its command, the import's
audit entry lists them, and the tenant's own log holds an entry for each. The tenant's naming, UID
and date secrets and the credentials of its storages are never left out: an export in which one of
them does not open is refused with the flag too.

If an earlier version already imported such an export, see
[when a value does not open](key-rotation.md#when-a-value-does-not-open).

A tenant of the same name or id on the target refuses the import. A storage whose
owner record names an installation other than the source, is at a later generation
than the export's, or is not the record the source wrote there, and one that holds
none where the source wrote one, are refused unless `--take-over` is given. Every
storage is judged before the first is taken. An import stopped half way leaves the
tenant's database, named in the message, and no tenant: remove that database and
run the import again, with `--take-over` if it says a storage names this
installation already, since the first run had taken it.

A tenant's manifests verify wherever the tenant's UID key is held: after a
restore with the same key file, and after an export and import into another
installation. A manifest's seal covers its series' metadata file as well: a rebuild or restore leaves out, and logs naming the file, a series whose metadata file is not the one its manifest was sealed beside.

Then start the target's server and give its keys grants on the tenant.

### Take a tenant back: reclaim

If no import followed, the source takes the tenant back:

```sh
nopacs tenant reclaim lab1 --data-dir /var/lib/nopacs
```

Only the **local operator** may run it, on the server's own socket: a key is
refused whatever its grants, because whoever runs the host knows whether the
import went ahead. It is refused while an export of the tenant is running. It
works only while the owner record on each storage still names this installation
and the generation the tenant holds; once another installation has imported, it
names that one and the tenant is not taken back.

Reclaim takes each owner record **one generation further** before the tenant
writes again. So the earlier export can no longer be imported: its generation is
older than the storages' now, and an import of it is refused unless `--take-over`
is given. Export again if the move is still wanted. A tenant already ready is
answered as it stands. Once the tenant is ready again its receivers start
listening within 5 seconds, unless the target has since taken their ports on
the same machine; then the receiver shows down with "the port is taken by
another program".

### Fenced

A tenant is *fenced* when the owner record on one of its storages names another
installation, another tenant, a later generation than the tenant's database
holds, or names this installation but does not verify under its key file; when
it is not the record the database says was written there (an earlier generation,
or the same one written at another time); or when there is none and the database
says the tenant wrote one. That means another installation has taken the storage
over (an import or a restore), or the storage is another copy than the one this
tenant writes. A fenced tenant **serves no
data and writes nothing**: every request into it, a read of its catalog,
metadata, files (download, DICOMweb, `ReadFiles`), settings, audit or events as
well as a change, is refused as FAILED_PRECONDITION with a message that begins
`TENANT_FENCED` and names the storage and the installation that owns it. Only
its state and reason stay visible (`nopacs tenant show`, `tenant list`,
`nopacs tenant status`). No other tenant is affected. Its receivers do not
listen: their ports are free, a modality is refused at connection, and each
receiver shows down with "the tenant is fenced: another installation owns one
of its storages", also when the server starts while the tenant is fenced.

Why reads stop too: once another installation owns the storage, a delete, a
relabel or a replace made there never reaches this installation's catalog.
Serving from it would keep handing out what the new owner withdrew (the files
stay on the storage until its purge, after the grace), to keys the new owner
cannot revoke.

A storage's name outlives the storage: the database keeps what it wrote for a
name after `storage delete`. An empty storage may be deleted and added again
under its name, or pointed elsewhere, all the same, at a place that holds
nothing. It may go back to the place it was at, with its owner record still there
(a bucket; a directory must be empty), only while no record was written elsewhere
since: once an export or a reclaim wrote one at its new place, or tried to, the
old place is refused, since the database no longer holds what tells it from
another copy's. A place that holds another installation's record, or another
copy's, or files and no record, or that cannot be read, is refused before
anything is saved, and the tenant goes on serving. A name that never had a record
is refused a place that holds one; a place with files and no record, or one that
does not answer yet, is taken.

A backup made while a storage's record waited to be written (a storage just
given an empty place, an export or a reclaim that could not write it) does not
take that storage from the installation it was made from: its restore is refused
the record written since, unless told `--take-over`.

The server checks the owner records when a tenant starts, every 30 seconds, and
before each purge, relabel and replace step. A fence is kept in the master
database, so a restart does not lift it, and the server never lifts it itself.

An operator sees it in `nopacs tenant show NAME` and `nopacs tenant list`: the
state is `fenced` and the reason names the storage and why. What to do:

- after a move you made, nothing: the tenant is the target's now. Remove it here
  when you are sure (`nopacs tenant delete NAME --yes` unregisters it; its
  database and files stay where they are; see "Using a deleted tenant's
  name again" below);
- if you did not expect it, find out which installation wrote the owner record
  before anything else writes that storage. `nopacs tenant reclaim` refuses a
  tenant whose record names another installation, so it cannot be used to
  override another installation's claim.

## What stays weak

- **The check is between writes, not a lock.** Two servers started against the
  same storages within one 30-second check of each other could both write until
  the next check. Taking an owner record is conditional (above), so two cannot
  both take it; a write that does not go through the owner record is not held
  to it.
- **The audit log is sealed again on the target.** The export verifies it where
  its key is and refuses a log that does not verify; the import keeps every entry
  and seals them under the target's key, so the target verifies the log with its
  own keys. The source's last checkpoint (seq and digest) is in the import's
  entry in the target's installation log.
- **Keys and grants do not travel.** The target needs its own keys and grants for
  the tenant.
- **The source serves reads with what it had until the import is seen.** On the
  old installation a moved tenant keeps the network rule
  (`access.tenant-networks`), keys and grants it had at the export, and serves
  reads to them while the storages' owner records still name it; tightening
  them on the new owner does not reach it, and the old installation cannot
  change the tenant's own rule any more. Once the import writes its own owner
  record, the source's next check (within 30 seconds; at once when it starts)
  fences the tenant and its reads stop; in that window, reads are still served
  from the catalog as it stood at the export. A stream already open (a
  `ReadFiles`, a download, a `Watch` of the tenant) is not cut by the fence.
  Revoke the old installation's keys for the tenant, or remove the tenant there
  (`nopacs tenant delete NAME --yes`), once the move is done.
- **Job units in flight** during a drain stop with their place kept; they are not
  finished. A sender's work that must not be cut should be stopped first.
- **Incoming bytes are not carried.** After a restore or a move, files a sender
  was told were received but not yet archived are gone, and the held quarantined
  files whose bytes were in the incoming area come back as records marked
  *incoming lost*. Senders must send them again.
- **The drain can fail.** If the tenant's pipeline does not stop within 90
  seconds the export fails and the tenant is given back; try again when it is
  quieter.
- **A backup's sections are moments apart.** Over the API each database is read
  in its own transaction, one after another; nothing a restore needs depends on
  one moment, but the report of what was lost is per tenant, each from its own
  point.
- **A slow client holds a read open.** A client that reads, however slowly, keeps
  the database it is reading in one transaction until that section is sent, up
  to `backup.max-duration`; only one that reads nothing for 5 minutes is cut
  off sooner. Meanwhile SQLite's log grows and Postgres's vacuum is held back
  across the cluster, and no export can run. Take a backup from a machine near
  the server.
- **No seal pass runs during a backup.** Passes that come due are skipped, so
  entries written during a long backup stay unsealed (removable without a
  trace) until the first pass after it.
- Restore and import are local commands by design.
- **A reconcile of a site's own copy knows no time.** Its recovery point is the
  newest rows each database holds; when the copy was taken is the site's to
  know. The incoming area is not part of the copy and may hold another
  moment's files: the start after it takes in the files no row names, and a
  file whose arrival is known only from a lost row (its caller, its path under
  an import's root) is taken in without it.
- **Storages are not part of a backup.** What a backup cannot bring back, the
  storages' own backups must.
- **A restore reads the storages where they were, unless told.** A storage not
  named by `--directory-root`, `--s3-endpoint` or `--s3-bucket` is read where
  the backup names it, and a test restore on a machine that reaches it takes it
  over and fences the live installation, unless that installation's server
  is running: its liveness record then refuses the restore, after a watch
  of up to three minutes (none when that server stopped cleanly). A server
  paused for longer than that is not seen
  ([Keep the restore away from the live storages](#keep-the-restore-away-from-the-live-storages)).
- **A restore asks each object its size, not its bytes.** An object missing or
  of another size is found and recorded; one changed in place at the same size
  restores with exit 0 and stays counted until a scrub, or a download checked
  against digests kept before, finds it. The check counts the instances held
  when it begins, as a scrub does: on a server whose clock runs behind the
  archive's, instances held "later" are not asked, and the report's count shows
  how many were.

## Bringing back a deleted tenant

Deleting a tenant (`nopacs tenant delete`) unregisters it and removes the
keys' grants on it, and nothing else: its database, its incoming area, its TLS
files and every file on its storages stay where they are. No command erases
them today: once you are sure the tenant is not wanted back, erase them by
hand with the storage's own tools (remove the storage's directory, or the
objects under its bucket's prefix), and remove the database file or schema and
the tenant's directories under `incoming/` and `tls/`.

While the database is there, `nopacs tenant restore` registers the tenant
again from it, under the id it had:

```sh
nopacs tenant restore lab1 --preview
nopacs tenant restore lab1 --yes
LAB2_DB='postgres://...' nopacs tenant restore lab2 --db-env LAB2_DB --yes
```

Its catalog, receivers, senders, settings, de-identification keys and its own
audit log come back whole, and nothing else of the installation changes.
Restoring the installation's backup would also bring the tenant back, but it
rolls back every tenant, key and setting made since the backup, and stops the
server while it runs; a restore of one tenant touches only that tenant.

Only an admin on the installation may restore a tenant. The server first
shows what it found, and writes nothing until every check passes:

- the tenant's id, read from the removal's entry in the installation's audit
  log: the newest removal of the name, or with `--tenant-id` an older one
  (the `tenant_id` detail of its entry in `nopacs audit list --method
  TenantService/DeleteTenant --json`), for a name removed more than once. A
  removal whose entry retention (`audit.retention`) has pruned, or one made
  by a version that did not record the id, cannot be restored this way: only
  the installation's backup brings that tenant back;
- the database and its schema version. A SQLite tenant's file is in the data
  directory; a Postgres tenant's address was not kept by the removal, so give
  it again (`--db-env` or `--db-file`), and it must name the same database
  the removal left. A schema this server does not know is refused;
- that the database is that tenant of this installation: its de-identification
  keys are sealed under the installation's key file and the tenant's id, so a
  database of another tenant, or of another installation, does not open and is
  refused;
- that the database is not an older copy. The removal's entry keeps where the
  tenant's database stood: its change mark, a count that every committed write
  that changes a row raises, whatever it changes (a DIMSE reception, a job's
  step and a setting alike, audited or not), and its own audit log's newest entry and latest
  checkpoint, with the installation's anchor of that log. A database whose
  mark is lower, whose log lacks that entry, or which lacks that checkpoint,
  is refused; so is one whose checkpoint does not verify under this
  installation's seal key, so a row written by hand to match is refused too.
  An older copy holds the same keys, and taking it back would undo every
  change made since, with the entries that recorded them, without a trace. A
  copy of exactly what the removal left is taken back, as it should be.

  What the mark proves is the same on both databases. It is kept in the
  tenant database's own rows and raised inside the transaction that commits
  the change (on SQLite a one-row table; on Postgres a one-row table plus a
  table with a row per change not yet folded into it), so it commits or
  rolls back with the change. Any consistent copy therefore holds the mark
  of exactly the changes it holds: on SQLite a copy of the file made with
  the server stopped, or by SQLite's own backup; on Postgres a `pg_dump`, a
  point-in-time recovery, or a snapshot of the volume. A copy taken before
  any change the removal saw holds a lower mark and is refused, even when
  the change wrote no audit entry and even when the change was still
  committing as the copy was taken. What it does not prove: that a copy
  whose mark reaches the removal's holds the same rows. A copy restored from
  an older backup and then written to (by another server opened on it) until
  its mark caught up, or one whose mark was raised by hand, passes the mark;
  the audit log's newest entry and signed checkpoint refuse it when its log
  differs, but a change that writes no audit entry made after the newest
  entry is covered by the mark alone. Nor does it judge a copy that is not
  consistent (database files copied while the server wrote to them), or the
  bytes in the storages, which the storage checks below cover. When
  the newest removal could not read the database (it did not answer), the
  check is made against the newest earlier removal of the same tenant that
  could, and the changes between the two are not covered. With no such
  removal it cannot be made at all. The preview says which (`Older copy` in
  `nopacs tenant restore --preview`, `copy_checked` and `copy_check` in the
  API), so make sure in that case that it is the database the removal left;
- each of the tenant's storages, whether it answers, and its owner record. A
  storage that does not answer, or whose owner record names another
  installation, tenant or generation, stops the restore.

It is refused while a tenant has the name. When every check passes, each
owner record is taken one generation further, as
[`nopacs tenant reclaim`](#take-a-tenant-back-reclaim) does, so an
export made before the removal is refused at its import; then the tenant is
registered, the master's anchor of its audit log is kept again as the removal
found it, and the entry is written in the installation's log. Should the
registration fail after the owner records were taken further, they stay one
generation further, which does no harm: the database holds the same
generation, so a later restore or reclaim goes on from there. An idempotency
key (`--idempotency-key`) makes a repeat answer the tenant restored first.

**Grant the keys again.** The removal took the keys' grants on the tenant with
it, and a restore does not bring them back: a grant names a key the
installation may have revoked or changed since, so giving it back is a
person's choice. The installation's log holds the grants given before:
`nopacs audit list --method AccessService/SetGrant` lists those set on their
own, and `--method AccessService/CreateKey` the keys made with a role on the
tenant (the `grants` detail). Grant each key that should keep its access with
`nopacs grant set KEY-ID --tenant NAME --role ROLE`.

The restored tenant's creation time is the time of its restore.

## Using a deleted tenant's name again

Deleting a tenant unregisters it and deletes nothing: its database, its
incoming area (`incoming/<name>`) and its TLS directory (`tls/<name>`) stay.
To bring the tenant itself back, see
[Bringing back a deleted tenant](#bringing-back-a-deleted-tenant). A
new tenant of the same name, or an import of one (`nopacs-server tenant
import`), is refused with TENANT_DATA_LEFT while any of those hold data. To
use the name again and keep the old data, move it aside: for SQLite the file
`tenants/<name>.db` with its `-wal` and `-shm` files; for Postgres its
tables, or give the new tenant another schema; and the two directories.
Never move aside a schema another tenant or the master uses. TLS files can
be moved back once the new tenant is made, to give it the old credentials on
purpose. An import refuses an export made by the same installation, and a
deleted tenant cannot be exported, so neither is a way back.

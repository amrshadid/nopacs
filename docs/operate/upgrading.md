# Upgrading

[Documentation index](../README.md) · [Running nopacs](running.md) · [Backup, restore and moving a tenant](backup.md) · [Troubleshooting](troubleshooting.md)

How to replace the two programs with a newer version's and keep the data, what
the new version does to the databases, and how to go back.

**An installation made by v1.0.0, or by a pre-release from v0.1.0-rc.1 on,
is upgraded by this version when its server starts.** Nothing is exported,
sent again or made again. Three checks build an older version from its tag,
make an installation with it and upgrade it, with the databases on SQLite and
on Postgres: from the stable release just before this one
(`make check-upgrade`), from v1.0.0, the first stable release
(`make check-upgrade-stable`), and from v0.1.0-rc.1, the first one published,
which takes the most migrations (`make check-upgrade-first`;
[the gates](../develop/gates.md)).
This page says what they showed.

## Upgrade

```mermaid
flowchart LR
    stop["Stop the server"] --> backup["Back up with the<br/>old program, and copy"]
    backup --> new["Replace both programs"]
    new --> start["Start: it migrates<br/>each database"]
    start --> look["Look at each tenant"]
```

1. **Stop the server** (`Ctrl-C`, or SIGTERM): it finishes the requests in
   flight and writes the audit entries it holds in memory.
2. **Make a backup with the old program**, and check it. Only the old program
   can restore it as it was:

   ```sh
   nopacs-server backup create --data-dir /var/lib/nopacs --out /backups/before-upgrade.backup
   nopacs-server backup verify /backups/before-upgrade.backup --data-dir /var/lib/nopacs
   ```

   With the master on Postgres, add `--master-env` to `backup create` as you
   give it to `serve`. Keep the key file (`key` in the data directory) apart
   from the backup, and keep the old programs.
3. **Copy the data directory too**, while the server is stopped. A backup does
   not hold the files waiting in `incoming`, a quarantined file's among them.
   Copy the Postgres databases with your own tools at the same moment, so the
   two belong together.
4. **Replace both programs.** They are built together and carry one version.
5. **Start the server** as before, with the same data directory, key file and
   flags.
6. **Look**: `nopacs version`, then `nopacs tenant list` and
   `nopacs tenant status <tenant>` for each. A tenant must say `ready`. Its
   `Search` line says what a search still waits for: after an upgrade from a
   version that kept no search row for each instance, the instance rows of
   the instances already archived are built by a search backfill, which the
   server queues by itself in the first seconds after the start. Until it
   ends, a search of instances (or with `has instance`) is refused and says
   so; `nopacs job list <tenant>` shows the backfill, and
   `nopacs job watch <tenant> <job>` follows it. A backfill that failed is
   not queued again until the next start; `nopacs search backfill <tenant>
   instance` queues one.

## What the start does

Each schema change is a **migration**: a numbered file applied once, in order,
forward only. The server applies those a database lacks, first to the master,
then to each tenant, under a lock, so two servers never migrate one database at
once. The files on the storages are not changed.

In the check, after an upgrade from v0.1.0-rc.1, on SQLite and on Postgres:

- every row of both databases was there, in every column it had, but for a few
  marks a start moves on by itself (of the clock, the last change and the last
  audit checkpoint);
- every stored file and the quarantined file had the same SHA-256, and that
  file was still held;
- the API key made before still worked, and a study read with it over DICOMweb
  was the one sent;
- new studies were received, and a de-identified patient seen before got the
  same label.

The check's installation is small: a few studies, one tenant, a directory
storage. It does not cover S3 storages, replicas, or an upgrade that skips a
release.

### A large tenant, or a busy database

A tenant has 10 seconds to open and answer a ping. Its migrations then run under
a bound of their own, 30 minutes, which `nopacs-server serve --migrate-timeout`
changes. While they run the tenant is `upgrading` (a request into it is refused
as such, not as unreachable) and the other tenants are served. A tenant whose
database does not answer is still `unreachable` and tried again about every 30
seconds.

A migration that passes its bound is rolled back whole and the tenant is
`failed`, with the reason that it did not finish within the migration timeout:
trying again at the same bound would end the same way. Raise the bound and
start the server again; the files that finished stay, so the next start goes on
from there. For scale: the migrations of a SQLite catalog of 38,000 series took
0.2 seconds on a laptop. On Postgres, a session of your own that holds a table
(an open transaction in `psql`, say) makes the migration wait; end it, and the
migration goes on, if its bound has not passed.

The migration that remakes the search indexes of a Postgres tenant holds the
`series_search` table while it runs, so a file received meanwhile waits for it.
Measured on an Apple silicon laptop (10 cores, 32 GB), on a tenant of 200,000 series
(no instances) whose search rows hold a value in every column, it took 2.9 seconds, so it is not split into
one migration for each index. The migration of the index of the rows archived as
received reads each of two catalog tables once, and builds an index of the rows
that hold the flag (none, in a tenant that archives nothing as received). On the
same laptop, on 200,000 series in 35,000 studies (no instances, one series in fifty
holding the flag), the two indexes took 0.04 seconds together.

## If it is interrupted

A server killed while it migrates (`kill -9`) leaves each database at a whole
version: each file is applied whole or not at all, and no row is lost. Start
the new server again and it applies the rest. The old program may already refuse
the databases (below), so go on with the new one.

## If a migration fails

| Which database | What happens |
|---|---|
| The master | The server does not start. It says `the master database cannot be migrated`, the migration's file and the reason. |
| A tenant | The server starts and serves the other tenants. This one is `failed`: `nopacs tenant show <tenant>` names the file and what the database itself said (for example `migration 0042_x.sql failed: no such table: y`), and nothing of the tenant is served. |

The migration that failed leaves nothing behind; those before it stay. Remove
the cause and start the new server again: it goes on from that file.

Whether the old program still opens the data depends on what was applied. From
v0.1.0-rc.1, when the master's migration fails nothing has changed, and the old
program serves as before. When a tenant's fails, the master has been migrated
already and the old program refuses: remove the cause, or go back as below.

## Go back to the old version

There is no migration backward. An older program refuses a database a newer one
has migrated, and changes nothing in it (exit 8):

```text
the database is at schema version 2 and this binary knows only up to 1; a newer binary has upgraded it
```

A patch release of the older line (a 1.0.x after 1.1.0) is such an older
program too: once an installation is upgraded to 1.1, a 1.0.x patch cannot be
put on it. Stay on the newer line, which carries the same fixes, or go back as
below first.

Stop the new server, put the old programs back, then take one of two ways.

**Put the copy back** (step 3 above): the data directory, and the Postgres
databases copied with it. The old server starts as it was before the upgrade,
with its keys and its quarantined files. Studies received since the upgrade stay
on the storages, but are not in the catalog.

**Or restore the backup** with the old program. The catalog is made again from
the storages, so it also holds the studies received since the upgrade:

```sh
mv /var/lib/nopacs /var/lib/nopacs.upgraded       # keep it: it holds the files of incoming
nopacs-server backup restore /backups/before-upgrade.backup \
  --data-dir /var/lib/nopacs --key-file /safe/nopacs.key
nopacs-server serve --data-dir /var/lib/nopacs    # with your usual flags
nopacs key list --data-dir /var/lib/nopacs
nopacs key reinstate <id> --data-dir /var/lib/nopacs
```

With Postgres, first make the databases again, empty, and in each tenant's a
schema for the rebuild (`CREATE SCHEMA rebuild`), then add
`--master-env MASTER_DB --scratch-schema rebuild` to the restore.

A restore costs more than a copy put back:

- every key is suspended until you reinstate it;
- a quarantined file's record comes back without its bytes, marked lost; they
  are in the data directory you moved away;
- audit entries, events and configuration written after the backup are gone.

Never run the upgraded installation and the one you went back to at the same
time: they write the same storages ([restore](backup.md#restore)).

## The key file

The installation's key file does not change in an upgrade. Keep it where you kept it.
A server started with another key file than the installation's refuses to start.

## Databases that are refused

A database whose first schema is not a release's, made by a build from source
before v0.1.0-rc.1, is refused and not changed:

```text
the database was made by an earlier development build (or is another kind of database): ...
a database made from another baseline schema is never migrated: make it again
```

Make a new installation and send its data again. A backup or a tenant export of
such a build is refused the same way.

# Runbook 08: Back up, and rehearse a restore

<!-- description: Back up a nopacs installation, copy its storages, and prove the backup by restoring it on a spare machine that cannot touch the live archive. -->

[Documentation index](../../README.md) · Before: [07 Daily checks](07-daily-checks.md) · Next: [09 Upgrade](09-upgrade.md) · [Backup and restore in full](../backup.md)

## Goal

A backup, and the proof that it works: the archive runs on a spare machine, and
every file there is the same as in the live archive. Do the rehearsal once before
you depend on the archive, then twice a year and after each upgrade.

## Before you start

- The archive needs **three** things to come back. One missing, and the other two
  are of little use:

  | Part | Holds | Copied by |
  |---|---|---|
  | The backup file | Settings, keys, records, the audit log | `nopacs backup create` |
  | The storages | The images | Your own tools: snapshots, `rsync`, the bucket's copy |
  | The key file | Opens the backup and every secret in it | You, once, in runbook 01 |

- A **spare machine**, here `spare.example.org`, with the same version of both
  programs, its own Postgres, and no scanner that sends to it.
- **The live storages must not be mounted on it.** A restore that reaches them
  takes them from the live archive ([why](../backup.md#restore)).

## Steps

**1. Make the backup.** The server keeps running. The second command opens the
whole file with the key file, and says whether it is whole:

```sh run
BACKUP=/var/backups/nopacs/nopacs-$(date -u +%Y-%m-%dT%H%M%SZ).backup
nopacs backup create --out "$BACKUP"
nopacs-server backup verify "$BACKUP" --key-file /safe/nopacs.key
```

Then let a timer do it every night: [the script and the unit
files](../backup.md#backup-on-a-schedule), or have the server make them itself
([how](../backup.md#let-the-server-make-them)). Keep the files on another machine, and
the key file in a third place.

**2. Write down what you expect**: a list of all files with their checksums,
through the API, as a reader sees them.

```sh run
nopacs search lab1 --all --refs > /safe/series.txt
rm -rf /safe/before
nopacs dataset download lab1 --refs-file /safe/series.txt --out /safe/before --layout bagit --quiet
```

For a large archive take a part: some patients of each month.

**3. Carry the three parts to the spare machine**, and the list. The slash at the
end of the first path counts:

```sh run
rsync -a /srv/archive/ spare.example.org:/srv/restore-copy/
rsync -a "$BACKUP" spare.example.org:/srv/last.backup
rsync -a /safe/nopacs.key spare.example.org:/safe/nopacs.key
rsync -a /safe/series.txt /safe/before spare.example.org:/safe/
```

**4. On the spare machine: empty databases.** Each tenant's also needs an empty
schema, here `rebuild`, where the restore makes the catalog again. The user and
the password are those of the live installation:

```sh run spare
sudo -u postgres psql -q <<'SQL'
CREATE ROLE nopacs LOGIN PASSWORD 'change-this-password';
CREATE DATABASE nopacs_master OWNER nopacs;
CREATE DATABASE nopacs_lab1 OWNER nopacs;
\connect nopacs_lab1
CREATE SCHEMA rebuild AUTHORIZATION nopacs;
SQL
export PGHOST=db2.example.org
export PGPORT=5432
export MASTER_DB='postgres://nopacs:change-this-password@/nopacs_master?sslmode=verify-full'
export NOPACS_DATA_DIR=/var/lib/nopacs
```

The address has no host, so it means the spare's own Postgres. **If your
addresses name a host**, that name must lead to the spare's Postgres on this
machine; otherwise the restore finds the live database, sees that it is not
empty, and refuses.

**5. See what the restore would do.** It writes nothing. `fast` is the name of
the root from runbook 03, and the copy takes its place:

```sh run spare
nopacs-server backup restore /srv/last.backup --master-env MASTER_DB --scratch-schema rebuild \
  --key-file /safe/nopacs.key --directory-root fast=/srv/restore-copy --dry-run
```

Read each `read at`: **every one must be a copy.** Only then go on.

**6. Restore, and start the server** with no network address, so that only this
machine reaches it:

```sh run spare
nopacs-server backup restore /srv/last.backup --master-env MASTER_DB --scratch-schema rebuild \
  --key-file /safe/nopacs.key --directory-root fast=/srv/restore-copy
nohup nopacs-server serve --master-env MASTER_DB > server.log 2>&1 &
REHEARSAL=$!
until nopacs health > /dev/null 2>&1; do sleep 1; done
nopacs tenant list
```

All keys are suspended after a restore, so that nobody uses the copy by mistake.
In a real disaster, read [what to do then](../backup.md#restore).

## Check it worked

On the spare machine, download the same list and compare it with the live
archive's. No difference means: every file came back, byte for byte.

```sh check spare
nopacs dataset download lab1 --refs-file /safe/series.txt --out /safe/after --layout bagit --quiet
diff <(sort /safe/before/manifest-sha256.txt) <(sort /safe/after/manifest-sha256.txt) && echo "the same files"
nopacs audit verify --tenant lab1
nopacs key list --json | jq -r '.keys[] | if .suspended then "suspended" else "works" end' | sort -u
```

```text
downloaded … 0 failed; BagIt bag written
the same files
Log:     the audit log of tenant lab1
Status:  verified: …
…
suspended
```

The live archive noticed nothing:

```sh check
nopacs tenant list
```

```text
NAME  DATABASE  STATE  CREATED
lab1  postgres  ready  …
```

## If it fails

| What you see | Cause and cure |
|---|---|
| `backup verify` cannot open the file | Another installation's key file, or a damaged copy. Try the copy of the key file you kept |
| The restore says a database is not empty | It reached the wrong Postgres, or a rehearsal before this one is still there |
| `a restore onto copies reads every storage at a copy` | A storage has no copy named. Copy it too, and name it: each `--directory-root`, `--s3-bucket` or `--s3-endpoint` |
| A file is missing after the restore | It was archived after the storages were copied, or the copy is not complete. Copy again |
| The live tenant is `fenced` | The restore reached the live storage. Stop the spare now, then [take the storage back](../backup.md#fenced) |

## Undo

Stop the rehearsal and remove everything on the spare machine. It holds a copy of
the whole archive and its key file.

```sh undo spare
kill "$REHEARSAL"
wait "$REHEARSAL" || true
sudo rm -r /var/lib/nopacs /srv/restore-copy /srv/last.backup /safe/nopacs.key /safe/before /safe/after /safe/series.txt
sudo -u postgres psql -q -c 'DROP DATABASE nopacs_master' -c 'DROP DATABASE nopacs_lab1' -c 'DROP ROLE nopacs'
```

```sh undo
rm -r /safe/before /safe/series.txt
```

Next: [09 Upgrade](09-upgrade.md). If the server is lost and must be replaced
within minutes, prepare [a standby](../standby.md).

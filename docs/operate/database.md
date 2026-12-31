# Choosing a database

[Documentation index](../README.md) · [Running nopacs](running.md) · [Backup, restore and moving a tenant](backup.md) · [Settings](settings.md)

nopacs keeps its records in two kinds of database, and each can be SQLite or
Postgres:

- the **master database**, one for the installation: tenants, keys (as hashes),
  grants, settings and the installation's audit log;
- a **tenant database** for each tenant: its storages, receivers, senders and
  profiles, its receptions, quarantine and jobs, the catalog of patients, studies
  and series, its events and its audit log.

The archived DICOM files are in none of them: they are in the tenant's storages
(a directory or an S3 bucket).

## The choice

| | SQLite | Postgres |
|---|---|---|
| For | development, tests and small single-site trials | **production** |
| Needs | nothing: it is in the program | a Postgres server you run and back up |
| Writers | one: a second process on the same file is safe for the data but may wait and fail as busy | many |
| Where | a local disk only (not a network file system) | anywhere the server can reach |
| A tenant is | one file in `<data-dir>/tenants/` | a database or schema of its own |
| Size | the ceiling has not been measured and published; a tenant of ten million instances has been tried and its file was about 2 GB | tried to ten million instances per tenant |

A process may hold only so many files open (`ulimit -n`), and a SQLite tenant holds two
for each connection it has open (its database and its write-ahead log). A tenant's
connections that stand unused for a minute are closed and opened again when the
tenant is next used. A quiet tenant looks for work at most every 90 seconds and is
woken at once by a file, or by a job made, resumed or poked, so a quiet SQLite tenant
holds about 9 files open (at most 11), and the extra connections of a burst are given
back; at start the server warns when every
tenant busy at once would pass the limit.

A Postgres tenant holds a pool of at most four connections, and gives them back when
they stand unused for a minute, down to one that it keeps. So a server with 30
Postgres tenants that nobody is using holds about 30 connections (measured: 31 after
a minute and a half, 61 right after all 30 were migrated), and one that all of them
use at once holds up to 120, plus the master's pool. Postgres allows 100
connections by default (`max_connections`), and a server that is told "too many
clients" is past it. Two ways to stay under it: raise `max_connections` on the
Postgres server (each connection is a process there, so a connection pooler such
as PgBouncer in front is the answer past a few hundred), or give the busy tenants
a smaller pool in their address, for example `?pool_max_conns=2` (never below 2:
a migration needs two). An address that expects more says so the same way
(`?pool_max_conns=16`); `pool_min_conns` and `pool_max_conn_idle_time` in the
address change the one kept and the minute.

SQLite is the default so that a first trial needs nothing. Anything that holds data
others depend on uses Postgres. Both pass the same contract tests on every change,
so no behavior is meant to differ; the drivers are chosen when a database is opened
and nothing else in the code knows which one it is talking to.

## How to choose each

```sh
# the master, in Postgres: an address in an environment variable, never an argument
MASTER_DB='postgres://...' nopacs-server init --data-dir /var/lib/nopacs --master-env MASTER_DB
MASTER_DB='postgres://...' nopacs-server serve --data-dir /var/lib/nopacs --master-env MASTER_DB

# a tenant, in Postgres
nopacs tenant create lab2 --db-env LAB2_DB
nopacs tenant create lab3 --db-file /etc/nopacs/lab3.dsn
```

Name the same `--master-env` every time you start the server, and for `backup` and
`restore`. A tenant's address is sealed with the installation's key file; the master's
is not stored at all, which is why the server must be told where it is each time.
The server refuses a master that is not the one the installation was made with (a
mistyped address to an empty database, or to another installation's), and changes
nothing.

A Postgres server set to log the parameters of statements (`log_statement`, or
`log_min_duration_statement`, with `log_parameter_max_length` not 0) writes to its own log what
nopacs never stores: among them the Study Instance UID given when a study is prepared.

Use TLS to the database (`sslmode=verify-full` in the address) when it is not on the
same host.

## Moving from SQLite to Postgres

There is no in-place conversion. The way across is a backup and a restore of the
installation, or a move of one tenant:

- `nopacs-server backup create`, then `nopacs-server backup restore --master-env VAR`
  into an empty Postgres database ([backup](backup.md)). A backup is made from either
  database in one logical format for both.
- for one tenant, `nopacs tenant export` and `nopacs-server tenant import --db-env VAR`
  loads it into an empty Postgres schema on the target.

**Tested:** a backup made on SQLite is restored onto Postgres, and one made on Postgres onto
SQLite, by the repository's tests, which compare the restored configuration and the rebuilt
catalog with what was backed up. The restore refuses a backup whose tables differ in any other
way from the target's. Still do it on a copy and read what the restore prints before you rely on
it: the tests use a small installation, not yours.

## What is not decided here

Postgres version support, sizing and tuning, and replication of the database are the
site's. nopacs needs a database that keeps what it was told to keep: take backups of it
as you do of any database (and, for a second host, [a replica](standby.md)), as well as the `backup` command, which holds the
configuration and not the catalog (which is rebuilt from the storages).

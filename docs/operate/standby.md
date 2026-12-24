# A standby server, started by hand

<!-- description: Keep a second host ready for a nopacs installation on Postgres, start it by hand when the first is lost, and know what is lost. -->

[Documentation index](../README.md) · [Choosing a database](database.md) · [Backup, restore and moving a tenant](backup.md) · [Replicas](replicas.md) · [Troubleshooting](troubleshooting.md)

How to keep a second host ready for an installation on Postgres, start it when
the first host is lost, and what is lost then.

> **A person decides.** nopacs does not notice that a host is lost and starts
> nothing by itself. Two servers must never work on one installation: **make
> sure the first server is dead, and stays dead, before you start the second**
> ([below](#the-first-server-comes-back)).

```mermaid
flowchart LR
    subgraph one["First host"]
        s1["nopacs-server"] --> a[("Postgres")]
    end
    subgraph two["Second host"]
        s2["nopacs-server<br/>(not running)"] -.-> b[("Postgres replica")]
    end
    a -- streams --> b
    s1 --> st[("Storage, and the<br/>incoming area")]
    s2 -.-> st
```

`make check-standby` ([the gates](../develop/gates.md)) does what this page
says and kills the first host in the middle of a send. The numbers here are
from that check.

## Prepare the second host

1. **A streaming replica of Postgres.** Follow the Postgres manual
   ([standby servers](https://www.postgresql.org/docs/current/warm-standby.html)).
   The replica must hold the master's database and every tenant's. A tenant on
   SQLite is a file on the first host, and is lost with it.
2. **The storages**, at the same path: a directory storage is a shared file
   system mounted at the path `storage.directory-roots` names. An S3 storage
   needs nothing.
3. **The same version of both programs**, with the same flags.
4. **A data directory of its own**, owned by the server's user, mode 0700, with
   these copied from the first host:

   | Copy | Without it |
   |---|---|
   | `key` | The server does not start. With another installation's key file it does not start either. |
   | `installation` | The server does not start: `has a key file but no installation id`. |
   | `tls/` | The server starts, but a receiver that uses TLS is down: `certificate file cannot be read`. |

   Copy them again after a key rotation or a new certificate. Copy nothing else.
   The certificate the server itself shows (`--tls-cert`) lives where you put it:
   copy it too. The key file opens every secret, so guard the copy like the first.
5. **Decide about the incoming area**, the folder `incoming` in the data
   directory ([what is lost](#what-is-lost)). To keep it, put it on a volume the
   second host can mount. Mount it on one host at a time.
6. **Do not let the server start by itself** on the second host
   (`systemctl disable nopacs`).

### Let each host find its own Postgres

A tenant's database address is kept sealed in the master, and no command
changes it. Write the addresses, the master's and each tenant's, **without a
host**, when you make the installation and its tenants:

```text
postgres://nopacs:PASSWORD@/nopacs_master?sslmode=verify-full
```

The server then takes the host and the port from its environment, so each
host names its own Postgres (with systemd, in `/etc/nopacs/environment`):

```sh
PGHOST=db1.example.org      # db2.example.org on the second host
PGPORT=5432
```

If your addresses already name a host, make that name mean the replica **on the
second host only**, in its `/etc/hosts`. Do not move the name for everyone: the
first server would follow it when it comes back, which is the
[worst case](#the-first-server-comes-back).

## When the first host is lost

1. **Make sure the first server is dead**: power it off, or cut its power at
   the rack. Keep it from starting at boot: a machine that comes back starts
   its services again.
2. **Mount the storages**, and the incoming area if you kept it, at
   `<data-dir>/incoming`.
3. **Promote the replica**: `SELECT pg_promote();` in `psql` on the second host.
   Started before this, the server refuses (`the master database cannot be
   migrated`) and changes nothing.
4. **Start the server** and look at each tenant: `nopacs tenant list`.
5. **Move the address** your modalities send to, and your users open, to the
   second host.
6. **Shut the first server out.** When `nopacs reception list <tenant>
   --in-progress` shows nothing, on the second host, for each tenant:

   ```sh
   nopacs tenant export lab1 --out /tmp/lab1.export --key-out /tmp/lab1.key
   nopacs tenant reclaim lab1
   rm /tmp/lab1.export /tmp/lab1.key
   ```

   The export is thrown away. What counts is that each storage's owner record
   now says a later generation than the first server's database holds, so that
   server finds its tenant [fenced](backup.md#fenced). The tenant is closed for
   the time the two commands take (under a second in the check; longer for a
   large tenant). `--data-dir` is needed as for any command run on the server's
   own machine.
7. **If the replica may have been behind**, compare the catalog with the
   storages, and replace it if it differs. `rebuild` is an empty schema you make
   in the tenant's database first (`CREATE SCHEMA rebuild`):

   ```sh
   nopacs job rebuild lab1 --mode compare --scratch-schema rebuild --wait
   nopacs job rebuild lab1 --mode replace --scratch-schema rebuild --wait
   ```
8. **Send again** what was lost (next section).

Then make a new replica, from an empty directory, on the first host. Never start
its old Postgres as it was.

## What is lost

A sender is told "success" as soon as the file is safe in the **incoming area**
of the first host. The file goes to the storage when its study has been quiet
for a while (the receiver's quiet period) and the steps after it are done. So
two things decide what is lost: the incoming area, and how far the replica was.

In the check, 10 files were archived before the kill, and about 90 more had been
acknowledged but not yet archived:

| Replication | Incoming area lost | Incoming area kept |
|---|---|---|
| **Synchronous** | all of the 90 | **none** |
| **Asynchronous**, replica in step | all of the 90 | none in the check, but nothing promises it |
| **Asynchronous**, replica some seconds behind | all of the 90 | none in the check: the server found the files its database did not know and took them in again |

Files already archived were on the storage, as sent, in every case. Synchronous
replication alone does not save the files in the incoming area.

**Finding what to send again.** With the replica in step, most of the lost files
are listed: `nopacs quarantine list <tenant> --quarantine-reason incoming-lost`
(77 to 88 of 90 in the check; the last moment's are not). With a replica that was
behind, none are. Ask the sender for everything it sent since shortly before
the loss: a file the archive already holds is not stored twice.

**A replica that was behind** also loses everything else written in that time:

- studies on the storage that the catalog does not show, until the rebuild of
  step 7;
- settings, keys and grants: a key revoked in that time works again, and a
  receiver has its old configuration. Check them before you let senders in.

**With the incoming area kept and the replica behind**, the server finds at its
start files that its database does not know. It takes each in again by its
receiver's rules, as they are in the database now, or holds it for a person
([what it does with them](../use/receiving.md#when-the-database-lost-the-last-rows)).
Check the receivers' de-identification before you start the server.

**Files in quarantine** keep their record. Their bytes are in the incoming area,
and are lost with it.

### Synchronous replication

`synchronous_standby_names` on the first Postgres makes each commit wait for the
replica. The price: while the replica is away, the archive waits too. In the
check, with the replica stopped, a sender got no answer for the 8 seconds it was
watched, and everything went through once the replica was back. Do not leave the
setting in the replica's own configuration, or it waits for a replica of its own
after you promote it.

The first Postgres keeps the setting when it comes back. With its replica
promoted, nothing streams from it, so each of its commits waits without end,
and a server started on it answers no request. Before you start anything on it
again, run `ALTER SYSTEM RESET synchronous_standby_names` and
`SELECT pg_reload_conf()` there. The check does so before it starts the first
server again.

## The time it takes

On a laptop (Apple silicon, 32 GiB of memory) that played both hosts, counted from the
kill, in two runs of six losses each:

| | Seconds |
|---|---|
| The replica takes writes | 0.3 to 1.7 |
| A study is read with the old key | 0.6 to 2.7 |
| A new study is received | 0.7 to 3.5 |

A script did every step at once, with one small tenant. A real takeover is as
long as it takes a person to notice, to make sure, and to move the address. A
server with many tenants, or many files waiting in the incoming area, takes
longer to start.

Keys work as before. A de-identified patient keeps the same label, also one first
seen while the replica was behind.

## The first server comes back

What the check saw when the first server was started again by mistake:

| When | What happens |
|---|---|
| With its own old Postgres, **after** step 6 | Its tenant is fenced. It serves nothing of it, and wrote nothing to the storage. |
| With its own old Postgres, **before** step 6 | **Nothing refuses it.** Both servers receive and write the same storage, each with its own catalog. |
| With the second host's Postgres (a name that moved) | **Nothing refuses it, and step 6 does not help**: the two are one installation. |

The liveness record each running server renews on its storages ([A running
server's storages](backup.md#a-running-servers-storages)) changes none of
this: only a restore, or a reconcile of a site's own recovery, reads it, and
neither runs in these steps.

- **Before step 6** it takes studies that the second server knows nothing of.
  Stop it, do step 6, then rebuild the catalog (step 7): in the check that
  brought in what the first server had archived. What it still held in its own
  incoming area has to be sent again.
- **On the same database** it takes over work whose files are on the other host.
  In the check, 10 files just sent to the second server were marked as lost by
  the first, though they were there. Stop the first server at once, copy the
  second's incoming area, and send again what `quarantine list` shows as
  `incoming lost`.

So: power off, no start at boot, and an address of its own for each host.

## What the check does not show

- Both hosts were one machine, and the programs were killed, not the power. It
  does not test a network file system, or a disk that loses its last writes.
- One tenant and a directory storage; no S3 storage, no
  [storage replica](replicas.md), no cloud database.
- Postgres was reached without TLS, on the machine itself.

# Rotating the installation key file

<!-- description: Replace the nopacs installation key file: every secret sealed again under a new version, what to do when it stops, and what it does not protect. -->

[Documentation index](../README.md) · [The security model](../concepts/security.md#secrets-at-rest) · [Encryption at rest](encryption-at-rest.md) · [Backup](backup.md)

The **installation key file** (`key` in the data directory) seals every secret the
installation keeps: the addresses of its databases with their passwords, the credentials
of storages, senders, nodes and webhooks, each tenant's naming, UID and date secrets, and
what a worklist step, a retrieve or a commitment request holds of a patient. A **rotation**
gives the file a new version of the key and seals all of them again under it.

Rotate when a site's rules ask for it, or when someone who could read the key file leaves.
When the file may have been seen by someone else, a rotation is one step of several:
read [what a rotation does not do](#what-a-rotation-does-not-do) first.

It is not the rotation of a person's or a program's API key, which is
`nopacs key rotate` ([security](../concepts/security.md)).

## The steps

1. **Make a backup** and check it ([backup](backup.md)). Keep a copy of the key file as
   it is now, apart from the backup.
2. **Stop the server.** Both commands take the data directory's lock and refuse while it runs.
3. **See where things stand.** It changes nothing:

   ```sh
   sudo -u nopacs nopacs-server key status --data-dir /var/lib/nopacs
   ```

   ```
   The key file holds version 1; version 1 seals.

   Sealed values by key version:
     the installation  version 1: 2
     tenant lab  version 1: 12
   ```

   A tenant whose database does not answer is named with the reason. Bring it back first if
   you can; a rotation leaves it otherwise.
4. **Rotate**, as the user the server runs as:

   ```sh
   sudo -u nopacs nopacs-server key rotate --data-dir /var/lib/nopacs
   ```

   With a master database on Postgres, give both commands the same `--master-env` as `serve`.
   It first opens every sealed value, and changes nothing if one does not open. Then it
   writes the new key file beside the old one and renames it into place, and seals the
   values again, each database in one transaction.
5. **Copy the key file to its safe place now.** The copy made before does not open what is
   sealed from now on.
6. **Start the server.**

In a container, stop the server's container and run the same command on its volumes:

```sh
docker run --rm -v nopacs-data:/var/lib/nopacs ghcr.io/amrshadid/nopacs \
  key rotate --data-dir /var/lib/nopacs
```

The command replaces the file, so the key file must be a file in the data directory:
a symbolic link is refused, and a file mounted on its own cannot be replaced.

## When it is stopped, or leaves a tenant

Whatever the moment it is stopped, the installation starts with its key file as it is: the
file holds both versions, and each value names the one that opens it. Run `key rotate` again:
it seals what is left under the older version and adds none. Only when it was stopped at its very
end, with every value already sealed again, does the next run add one more version; that does
no harm.

A tenant whose database does not answer, or is of another version of nopacs, is named and left
as it was, and the command exits with status 9 (status 9 wins over 11, below). Its secrets open as before. Bring the
database back and run `key rotate` again. Until then the command adds no further version,
since it cannot tell what that tenant's values are under.

### When it says that no version was added

`key rotate` adds no version while it finds values under an older one. That is so after a
rotation that was stopped or left a tenant, and also after the **restore of a backup older than
the last rotation**. It then seals those values under the version the file already holds, and says:

```
Finished the rotation to version 2, which the key file /var/lib/nopacs/key already held; no version was added.
New download links are signed with version 2. If someone may have seen the key file as it was,
run key rotate again now: it adds version 3, which that file does not hold.
```

If you are rotating because someone may have seen the key file, **this run did not replace what
they saw**. Run `key rotate` again now, before you start the server: every value is under the
newest version, so the second run adds one.

Such a run exits with **status 11**, not 0, so a script can tell it from a rotation that added a
version. With `--json` it prints one document instead of the text, its fields named as `nopacs
--json` names them, and exits 0 when it added a version and 11 when it did not:

```json
{
  "schemaVersion": 2,
  "addedVersion": false,
  "finishedEarlier": true,
  "version": 2,
  "resealed": 3,
  "keyFile": "/var/lib/nopacs/key",
  "valuesOlder": 0,
  "tenantsLeft": []
}
```

`version` is the version that seals from now on, `resealed` how many values were sealed again,
`valuesOlder` how many are still under an older version, and `tenantsLeft` the tenants the run
could not reach (then the exit status is 9). A rotation that fails, or leaves a tenant, writes its
error on standard error as one JSON line instead of the sentence, in the shape `nopacs --json`
gives its errors: `{"schemaVersion":2,"error":{"message":...,"exitCode":9,"code":"unavailable","reason":"UNAVAILABLE","domain":"nopacs"}}`.

## When a value does not open

The command then changes nothing. It prints the tenant and place of each value
(`tenant lab: sender credential web`) and what to do about each kind, and exits with
status 5. `key status` prints the same. The likely cause is a tenant imported from an export an earlier version made:
it left some values under the other installation's key file, so the server could not use them
either. Start the server, do this for each, then stop it and rotate.

**A tenant that is read only comes first.** One that was moved (handed off by an export) or
fenced (another installation owns a storage of it) refuses every change in the table, with
`TENANT_MOVED` or `TENANT_FENCED`, and the whole installation waits for it. The command names
such a tenant. Do one of these, on the server's machine:

- `nopacs tenant reclaim NAME`, when its storages are still this installation's
  ([take a tenant back](backup.md#take-a-tenant-back-reclaim)); then the table;
- `nopacs tenant delete NAME --yes`, when another installation has it now. It is only
  unregistered: its database and files stay, and the rotation no longer reads it.

| What is named | What to do |
|---|---|
| storage secret | `nopacs storage update TENANT NAME --access-key-id ID --credential-file FILE` |
| backup secret | `nopacs backup bucket set --access-key-id ID --credential-file FILE`, or `nopacs backup bucket delete` once `backup.interval` is 0 |
| sender credential | `nopacs sender update TENANT NAME --credential-file FILE`, or `nopacs sender delete` |
| node credential | `nopacs node update TENANT NAME --credential-file FILE`, or `nopacs node delete` |
| webhook credential | `nopacs webhook update TENANT NAME --credential-file FILE`, or `nopacs webhook delete` |
| webhook secret | `nopacs webhook rotate TENANT NAME --overlap 0s`, then give the receiver the new secret; or `nopacs webhook delete`. For a webhook of the installation, `@installation` stands for the tenant |
| retrieve selection | `nopacs job cancel TENANT JOB`, then ask for the studies again. The server may have ended the job by itself once started: then there is nothing to cancel |
| commitment request | Nothing: the running server ends it as undelivered when its report is due, or a day later when its receiver is disabled |
| worklist step | `nopacs worklist update TENANT STEP --file STEP.json`; or `nopacs worklist cancel`, and the step is removed once `worklist.keep` has passed (3 days unless set, at least 1 hour), as a step that ended is |
| tenant secret, tenant address | Nothing gives these again: bring back the key file that opens them, or restore a backup |

## What a rotation does not do

- **It protects what is sealed from now on.** Whoever had the old key file together with a
  copy of a database, or with a backup, can read every secret in that copy, whatever is
  rotated later. Answer that by changing the credentials where they are issued, then giving
  the archive the new ones:
  - the password of each Postgres database, the master's and the tenants'
  - the secret access key of each S3 storage
  - the secret access key of the backup bucket
  - the credential of each sender and each node
  - the secret of each webhook, and the credential of each FHIR server

  A tenant's naming, UID and date secrets cannot be changed without changing every label.
  Treat its labels, remapped UIDs and shifted dates as reversible by whoever has that copy.
- **It does not make the old versions worthless.** What one signs still verifies: the
  checkpoints of the audit log, and the correction, hold and owner records on the storages,
  were signed once and must verify for good. So whoever has the old file can still sign a
  record with it, where they can also write to the storage or the database. Watch the access
  to those. Over the network alone an old version opens nothing: see
  [what ends with a rotation](#what-ends-with-a-rotation).
- **It does not change how a masked key's dates are shifted.** The shift stays on the first
  version, because a second shift beside the first would give the dates away. Someone who has
  the old file and also sees what a masked key is shown can work out that key's shift.
- **It does not shorten the key file.** Every earlier version stays in it, and no command
  removes one. Do not remove a line by hand: audit checkpoints, records and backups name the
  version that made them.
- **It does not seal old backups again.** A backup opens with any key file that holds the
  version it was made under: the one kept beside it, or any later one.
- **It does not change what people see.** Labels, remapped UIDs, shifted dates, and the dates a
  masked key is shown stay the same.
- **It does not reach the assistants' gateway.** `nopacs mcp --listen` keeps a
  [key file of its own](../use/mcp.md), rotated by its own command:
  [the gateway's key file](#the-gateways-key-file).
- **The old bytes may stay on the disk for a while.** Postgres keeps replaced rows until
  `VACUUM`, and its log and any replica as long as they are kept.

## What ends with a rotation

What is short-lived and opens something is taken under the newest version only, so nobody can
make one with an old key file. These end at the rotation, whoever held them:

- **A [download link](../use/links.md)** made before it is refused. Links live 15 minutes at
  most; make a new one.
- **A key request not yet decided.** Its code ends: `nopacs key request status` shows none,
  and an approval is refused with the reason. The person asks again with `nopacs key request`.
  Decide the open requests (`nopacs key requests`) before you stop the server, or tell the
  people who wait.
- **A page token** of an ordered search. The list is begun again from its first page.
- **The confirmation of a preview**, of anything that is previewed before it is done: a
  [delete](../use/correcting.md), a batch of deletes, an edit, a move, a merge of patients, a
  decision on many quarantined files at once, a disposal, a recall from an archive tier and a
  switch to a replica. The confirmation is refused, nothing is done, and it is previewed again.

After the upgrade to the version that brought key rotation, a retrieve still running on a key file
that already held several versions is not recognized as the same when it is asked for again, so
its studies may be fetched twice.

A link to a whole study, an API key and a masked key stay as they are: none is made from the
key file.

## The gateway's key file

The HTTPS gateway for AI assistants (`nopacs mcp --listen`, [MCP](../use/mcp.md)) seals its
access tokens, refresh tokens, client ids and table of approvals with a key file of its own,
`mcp-gateway.key` beside the contexts file unless `--gateway-key-file` names another. It is in
the same format as the installation's and is rotated the same way, on the machine the gateway
runs on:

1. Stop the gateway. The command refuses while one holds the file's table of approvals.
2. Rotate:

   ```sh
   nopacs mcp rotate-key --gateway-key-file ~/nopacs/mcp-gateway.key
   ```

   It adds a version to the file, then seals the table of approvals again under it.
3. Start the gateway.

**Nobody is signed out.** The older versions stay in the file, so an access token (one hour), a
refresh token (30 days at most) or a client id issued before still opens until it expires. Every
one issued after the gateway starts again is sealed under the new version, and a refresh token
moves to it at its next refresh.

**A rotation does not answer a key file someone may have seen.** No version is ever retired: a
copy of the old file still opens the tokens issued before, and can make new ones the gateway
takes, for as long as the approval they name stands. For that case, **replace the file** instead:
stop the gateway, remove the file and its `.approvals` beside it, and start the gateway, which
makes a new file. Every assistant then signs in again.

A gateway started while a rotation runs is refused, before it reads the file. A rotation stopped
after the file took its new version is finished by the next run: it seals the table again, adds
no version and exits 11, as `nopacs-server key rotate` does (`"addedVersion": false,
"finishedEarlier": true` with `--json`).

## What is recorded

The installation's audit log holds an entry when a version is about to be added, with the two
version numbers, one for each change, and one at the end with how many values were sealed again and
how many tenants were left. Each tenant's own log holds one with its count. None holds a value.

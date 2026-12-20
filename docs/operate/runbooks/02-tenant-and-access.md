# Runbook 02: A tenant and access

<!-- description: Make a NoPACs tenant on Postgres, give a person a key with a role, save it as a context on their computer, and check what the key may do. -->

[Documentation index](../../README.md) · Before: [01 Install](01-install-for-production.md) · Next: [03 Attach a storage](03-attach-a-storage.md) · [The security model](../../concepts/security.md)

## Goal

A tenant (an archive of its own inside the installation) named `lab1`, with one
administrator and one reader, each with their own key.

## Before you start

- [Runbook 01](01-install-for-production.md) is done. Its step 6 set
  `NOPACS_DATA_DIR` and the database addresses in this terminal.
- An empty Postgres database for the tenant: runbook 01 made `nopacs_lab1`.
- The name of each person. **One key for one person or one program**: the audit
  log shows the holder's name, and you can revoke one without the others.

Which role?

| Role | May |
|---|---|
| reader | search, read, download |
| writer | also send files in |
| operator | also decide held files and run jobs |
| admin | also change the tenant's configuration |

## Steps

**1. Make the tenant.** `LAB1_DB` is the name of the variable with the address,
not the address.

```sh run
nopacs tenant create lab1 --db-env LAB1_DB
```

**2. Make a key for each person.** It is written to a file only you can read, and
is never shown again.

```sh run
mkdir -p /safe/keys
nopacs key create --holder "Alice Example, administrator" --role admin --tenant lab1 --expires 90d --out /safe/keys/alice.key
nopacs key create --holder "Bob Example, researcher" --role reader --tenant lab1 --expires 90d --out /safe/keys/bob.key
```

**3. Give each person their file** by a safe way: not by e-mail, not in a chat.
Delete your copy when they have it. People can also
[ask for a key themselves](../../start/connect.md), and then no key travels.

**4. On the person's computer**, save the server and the key under a short name.
The command asks the server first, and saves only a key that works:

```sh run user
nopacs context add lab1 --server https://archive.example.org:8443 --ca-file /etc/nopacs/ca.pem \
  --key-file /safe/keys/bob.key --tenant lab1
```

A key for an AI assistant, or for any service outside your site, must be a
**masked key** (`--masked`): [why](../../concepts/security.md#keys-for-ai-agents-masked-keys).

## Check it worked

The tenant is ready:

```sh check
nopacs tenant list
```

```text
NAME  DATABASE  STATE  CREATED
lab1  postgres  ready  …
```

On Bob's computer: his key reads, and may not change anything.

```sh check user
nopacs catalog patients lab1
nopacs setting set quota.bytes 1TiB --tenant lab1 || echo "refused, exit $?"
```

```text
no patients match
nopacs: 0 patients in all
nopacs: setting set: the key may not do this …
refused, exit 3
```

## If it fails

| What you see | Cause and cure |
|---|---|
| The tenant is `unreachable` | Its database does not answer. `nopacs tenant show lab1` has the reason; check the address, then wait half a minute |
| `LAB1_DB, which is not set or is empty` | This terminal did not read the file: step 6 of runbook 01 |
| `the request carries no valid key` | The key is wrong, has ended or was revoked. The answer is the same for all three: `nopacs key list` says which |
| `the key may not do this` | The key works, but has no such role there. `nopacs whoami` shows its roles |
| The key file is refused because others can read it | `chmod 600` the file |

## Undo

Take a person's access away. It works from the next request on:

```sh undo
nopacs context remove lab1
BOB=$(nopacs key list --json | jq -r '.keys[] | select(.holder | startswith("Bob")) | .id')
nopacs key revoke "$BOB" --yes
```

A tenant is removed with `nopacs tenant delete lab1`. It asks for the name again.
The files stay on the storage, and
[it can be brought back for a time](../backup.md#bringing-back-a-deleted-tenant).

Next: [03 Attach a storage](03-attach-a-storage.md).

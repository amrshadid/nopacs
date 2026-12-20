# Runbook 03: Attach a storage

<!-- description: Attach a directory or an S3 bucket to a NoPACs tenant as its storage, test that the server can write, read and remove in it, and check its state. -->

[Documentation index](../../README.md) · Before: [02 A tenant and access](02-tenant-and-access.md) · Next: [04 Test a profile](04-test-a-profile.md) · [Encryption at rest](../encryption-at-rest.md) · [Replicas](../replicas.md)

## Goal

The tenant `lab1` has a place for its image files: a directory of this server, or
a bucket of an S3 server.

## Before you start

- [Runbook 02](02-tenant-and-access.md) is done.
- **For a directory**: a disk that is encrypted, has room for the images, and is
  local or a network mount that is always there. The server's user must be able
  to write in it (`/srv/archive` of runbook 01).
- **For S3**: the bucket exists (the server never makes one), with an access key
  that may list, read, write and delete in it. Turn on the bucket's encryption.
- One tenant can have both. A storage's place cannot change once it holds files;
  [moving to another](../moving-off-a-storage.md) is possible.

## Steps

### A directory

**1. Say which folders storages may use.** Only an administrator of the
installation can, so a tenant's administrator cannot point the server at any
folder. `fast` is a name you choose.

```sh run
nopacs setting set storage.directory-roots fast=/srv/archive
```

**2. Attach it.** The files go to `/srv/archive/lab1/main`. The last flag writes
down that **you** know the disk is encrypted; leave it out if it is not.

```sh run
nopacs storage create lab1 main --type dir --root fast --path main --encrypted-at-rest-declared
```

### An S3 bucket

Do this instead, or as well. Here the S3 server is
`https://s3.example.org` and the bucket `nopacs-lab1`.

**1. Say which S3 servers may be used**, and put the secret key in a file only
the server's user can read:

```sh run
nopacs setting set storage.s3-endpoints "https://s3.example.org private-address"
( umask 077; printf '%s' 'change-this-secret' > /safe/lab1.s3 )
```

`private-address` is for a server inside your own network; leave it out for a
public one. Such a server also needs `--path-style` below.

**2. Try it first.** This writes, reads and removes a small object, and saves
nothing:

```sh run
nopacs storage create lab1 bucket --type s3 --endpoint https://s3.example.org --region us-east-1 \
  --bucket nopacs-lab1 --prefix archive/ --path-style --access-key-id lab1-access-key --credential-file /safe/lab1.s3 --test-only
```

**3. Attach it**, with the same line without the last word. The server keeps the
secret sealed, so delete the file after:

```sh run
nopacs storage create lab1 bucket --type s3 --endpoint https://s3.example.org --region us-east-1 \
  --bucket nopacs-lab1 --prefix archive/ --path-style --access-key-id lab1-access-key --credential-file /safe/lab1.s3
nopacs storage test lab1 bucket
rm /safe/lab1.s3
```

The next runbooks use the directory `main`. A storage that holds no file can be
removed at any time:

```sh run
nopacs storage delete lab1 bucket --yes
```

## Check it worked

The test writes a file, reads it back, compares it and removes it:

```sh check
nopacs storage test lab1 main
```

```text
STEP     OUTCOME  TOOK  FAULT
write    passed   …
read     passed   …
compare  passed   …
remove   passed   …
```

```sh check
nopacs storage status lab1
```

```text
STORAGE  TIER    REPLICA OF  USED  FREE  SWITCHING  ENCRYPTED  COVERAGE
main     online  -           0 B   …     no         declared   100%
```

## If it fails

| What you see | Cause and cure |
|---|---|
| `may not make the storage's directory under the root` | The folder is missing, or the server's user cannot write there: `sudo chown nopacs:nopacs` the folder. Under systemd, it must also be in the unit's `ReadWritePaths`. `setting set` does not look at the disk, so a wrong path shows only here |
| `lists no directory root named` | The name after `--root` is not one of `storage.directory-roots` |
| The certificate of an S3 server is not trusted | A private authority signed it. Name its file in `SSL_CERT_FILE` in `/etc/nopacs/environment`, and restart |
| `403` or `access denied` from an S3 server | The key lacks a right on the bucket, or the prefix is another one than its policy allows |
| The endpoint is refused | It is not written in `storage.s3-endpoints` exactly as in `--endpoint` |

More: [troubleshooting](../troubleshooting.md).

## Undo

A storage with no files: `nopacs storage delete lab1 main`. One that holds files
is not removed: [move the tenant to another storage](../moving-off-a-storage.md)
first.

Next: [04 Test a de-identification profile](04-test-a-profile.md).

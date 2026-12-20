# Runbook 09: Upgrade

<!-- description: Upgrade a NoPACs server to a new version with a backup and a copy made first, check that every file is still there, and go back if it is not. -->

[Documentation index](../../README.md) · Before: [08 Back up and restore](08-back-up-and-restore.md) · Next: [10 An identifier is found](10-identifier-found.md) · [Upgrading in full](../upgrading.md)

## Goal

The new version runs on the same data, and there is a way back for as long as you
want one.

## Before you start

- Read the new version's part of the
  [changelog](https://github.com/amrshadid/nopacs/blob/main/CHANGELOG.md).
- The two new programs are on the server, with their signature checked
  ([how](../../start/install.md)), here in `/srv/nopacs-new`.
- The folder `/srv/nopacs-before` does not exist yet, and there is free space for
  a second copy of the databases and the data directory. The images are not
  copied: an upgrade does not change them.
- Tell the people who use the archive. Scanners keep what they cannot send, if
  they are set to try again.

In the check of this page, the old version is v0.1.0-rc.1.

## Steps

**1. Write down what is there**, with the old version still running:

```sh run
nopacs-server version
nopacs tenant list
nopacs catalog studies lab1 --all --json | jq '.studies | length' > studies-before.txt
nopacs dataset download lab1 --modality CT --out ./before --layout bagit --quiet
```

**2. Wait until no study is on its way**, then stop the server:

```sh run
while nopacs reception list lab1 --in-progress --json | jq -e '.receptions | length > 0' > /dev/null; do sleep 2; done
sudo systemctl stop nopacs
```

**3. Back up with the old program**, and copy everything the upgrade changes: the
data directory, the databases and the old programs.

```sh run
mkdir -p /srv/nopacs-before
nopacs-server backup create --master-env MASTER_DB --out /srv/nopacs-before/before.backup
nopacs-server backup verify /srv/nopacs-before/before.backup --key-file /safe/nopacs.key
sudo cp -Rp /var/lib/nopacs /srv/nopacs-before/data
sudo cp -p /usr/local/bin/nopacs /usr/local/bin/nopacs-server /srv/nopacs-before/
sudo -u postgres psql -q -c 'CREATE DATABASE nopacs_master_before TEMPLATE nopacs_master OWNER nopacs' \
  -c 'CREATE DATABASE nopacs_lab1_before TEMPLATE nopacs_lab1 OWNER nopacs'
```

**4. Replace both programs, and start.** The server changes its databases to the
new version by itself:

```sh run
sudo install -m 0755 /srv/nopacs-new/nopacs /srv/nopacs-new/nopacs-server /usr/local/bin/
sudo systemctl start nopacs
until nopacs health > /dev/null 2>&1; do sleep 1; done
nopacs-server version
```

**5. Wait for each tenant.** A large one needs more time, and shows `unreachable`
until it is done:

```sh run
until nopacs tenant list | grep -Eq 'lab1 .* ready '; do sleep 2; done
nopacs tenant status lab1
```

## Check it worked

The same number of studies, and the files read through the new version are, byte
for byte, those read through the old one:

```sh check
nopacs catalog studies lab1 --all --json | jq '.studies | length' | diff studies-before.txt - && echo "the same studies"
nopacs dataset download lab1 --modality CT --out ./after --layout bagit --quiet
diff <(sort before/manifest-sha256.txt) <(sort after/manifest-sha256.txt) && echo "the same files"
nopacs audit verify --tenant lab1
```

```text
the same studies
downloaded … 0 failed; BagIt bag written
the same files
Log:     the audit log of tenant lab1
Status:  verified: …
…
```

Then send one study from a scanner, and open one in your viewer. Keep
`/srv/nopacs-before` and the copied databases until you are sure: a week, for
example.

## If it fails

| What you see | Cause and cure |
|---|---|
| The server does not start: `the master database cannot be migrated` | The message names the file and the reason. Nothing is half done. Remove the cause and start again, or go back |
| A tenant is `failed` | `nopacs tenant show lab1` names the reason. The other tenants work. Remove the cause and restart |
| A tenant stays `unreachable` | Its databases are large, or a session of your own in `psql` holds a table ([more](../upgrading.md#a-large-tenant-or-a-busy-database)) |
| `this binary knows only up to` | An old program met a new database: one of the two programs was not replaced |

## Undo

There is no way back inside the new version. Put back the copy of step 3. **What
arrived since the upgrade is then missing from the catalog**: its files stay on
the storage, and the scanner can send them again. Run this only once, and only
while the copy is there.

```sh undo
sudo systemctl stop nopacs
sudo mv /var/lib/nopacs /var/lib/nopacs.upgraded
sudo cp -Rp /srv/nopacs-before/data /var/lib/nopacs
sudo -u postgres psql -q -c 'ALTER DATABASE nopacs_master RENAME TO nopacs_master_upgraded' \
  -c 'ALTER DATABASE nopacs_master_before RENAME TO nopacs_master' \
  -c 'ALTER DATABASE nopacs_lab1 RENAME TO nopacs_lab1_upgraded' \
  -c 'ALTER DATABASE nopacs_lab1_before RENAME TO nopacs_lab1'
sudo install -m 0755 /srv/nopacs-before/nopacs /srv/nopacs-before/nopacs-server /usr/local/bin/
sudo systemctl start nopacs
until nopacs tenant list 2> /dev/null | grep -Eq 'lab1 .* ready '; do sleep 1; done
nopacs catalog studies lab1 --all --json | jq '.studies | length' | diff studies-before.txt -
```

Next: [10 An identifier is found after archiving](10-identifier-found.md).

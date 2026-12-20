# Runbook 01: Install for production

<!-- description: Install a nopacs server for production step by step: Postgres, the key file and its copy, TLS, a systemd service, and the check that it runs. -->

[Documentation index](../../README.md) · Next: [02 A tenant and access](02-tenant-and-access.md) · [Install](../../start/install.md) · [Running nopacs](../running.md)

## Goal

A nopacs server on Linux that keeps its records in Postgres, answers over TLS,
and starts again by itself after a reboot. About an hour of work.

## Before you start

- A Linux machine with systemd, and an account that may use `sudo`.
- A Postgres server (16 or 18 are the tested versions), here `db1.example.org`,
  that this machine reaches over TLS.
- The DNS name of the archive, here `archive.example.org`.
- An encrypted disk for `/var/lib/nopacs`, and one for the images, here
  `/srv/archive`.
- A safe place **on another machine** for the key file. This page writes it to
  `/safe`: a USB disk or a mounted vault, not a folder of this server.

In all the runbooks:

- Lines that begin with `sudo` are for your own account. The other lines are for
  the server's user: open a second terminal with `sudo -u nopacs bash`.
- Names such as `lab1`, `archive.example.org` and `change-this-password` are
  examples. Put your own.
- Every block was run by a script ([how](#how-this-page-was-checked)), except
  where the text says "by hand".

## Steps

**1. Put the two programs in place**, by hand: download them and check their
signature as [the install page](../../start/install.md) says, then

```sh by-hand
sudo install -m 0755 nopacs nopacs-server /usr/local/bin/
```

**2. Make the server's user**, by hand:

```sh by-hand
sudo useradd --system --home-dir /var/lib/nopacs --shell /usr/sbin/nologin nopacs
```

**3. Make the folders**: the data directory, the images, the backups and the
configuration.

```sh run
sudo install -d -o nopacs -g nopacs -m 0700 /var/lib/nopacs /var/backups/nopacs
sudo install -d -o nopacs -g nopacs -m 0750 /srv/archive
sudo install -d -o root -g nopacs -m 0750 /etc/nopacs
```

**4. Make the databases**: one for the installation, and one for each tenant.

```sh run
sudo -u postgres psql -q <<'SQL'
CREATE ROLE nopacs LOGIN PASSWORD 'change-this-password';
CREATE DATABASE nopacs_master OWNER nopacs;
CREATE DATABASE nopacs_lab1 OWNER nopacs;
SQL
```

**5. Write their addresses** in a file the service reads. The addresses have no
host: the host is in `PGHOST`, so that a
[standby server](../standby.md#let-each-host-find-its-own-postgres) or a
rehearsal can use another one.

```sh run
sudo tee /etc/nopacs/environment > /dev/null <<'ENV'
PGHOST=db1.example.org
PGPORT=5432
MASTER_DB=postgres://nopacs:change-this-password@/nopacs_master?sslmode=verify-full
LAB1_DB=postgres://nopacs:change-this-password@/nopacs_lab1?sslmode=verify-full
ENV
sudo install -o root -g nopacs -m 0640 /etc/nopacs/environment /etc/nopacs/environment.new
sudo mv /etc/nopacs/environment.new /etc/nopacs/environment
```

**6. Make the installation**, as the server's user. The first two lines tell each
new terminal where the installation is: the other runbooks need them too.

```sh run
set -a; . /etc/nopacs/environment; set +a
export NOPACS_DATA_DIR=/var/lib/nopacs
nopacs-server init --master-env MASTER_DB
```

**7. Copy the key file now.** It opens every secret and every backup. If it is
lost, nothing can bring them back.

```sh run
cp /var/lib/nopacs/key /safe/nopacs.key
chmod 600 /safe/nopacs.key
cmp /var/lib/nopacs/key /safe/nopacs.key
```

**8. Get a certificate** for the archive's name. In production, ask your site's
certificate authority, or a public one
([the three ways](../running.md#get-a-tls-certificate)). For a trial, make a
small authority of your own:

```sh run
mkdir -p /safe/ca
openssl ecparam -name prime256v1 -genkey -noout -out /safe/ca/ca-key.pem
openssl req -x509 -new -key /safe/ca/ca-key.pem -sha256 -days 3650 -subj "/CN=Example Site CA" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" -out /safe/ca/ca.pem
openssl ecparam -name prime256v1 -genkey -noout -out /safe/ca/key.pem
openssl req -new -key /safe/ca/key.pem -subj "/CN=archive.example.org" -out /safe/ca/server.csr
cat > /safe/ca/san.cnf <<'EXT'
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=DNS:archive.example.org,IP:192.0.2.10
EXT
openssl x509 -req -in /safe/ca/server.csr -CA /safe/ca/ca.pem -CAkey /safe/ca/ca-key.pem -CAcreateserial \
  -days 825 -sha256 -extfile /safe/ca/san.cnf -out /safe/ca/server.pem
```

```sh run
sudo install -o root -g nopacs -m 0640 /safe/ca/server.pem /etc/nopacs/cert.pem
sudo install -o root -g nopacs -m 0640 /safe/ca/key.pem /etc/nopacs/key.pem
sudo install -o root -g nopacs -m 0644 /safe/ca/ca.pem /etc/nopacs/ca.pem
```

**9. Make the service.** By hand, copy the unit file of
[the install page](../../start/install.md#run-it-as-a-service-on-linux) to
`/etc/systemd/system/nopacs.service`. It does not know your Postgres, so add
this file beside it and start:

```sh run
sudo mkdir -p /etc/systemd/system/nopacs.service.d
sudo tee /etc/systemd/system/nopacs.service.d/local.conf > /dev/null <<'UNIT'
[Service]
ExecStart=
ExecStart=/usr/local/bin/nopacs-server serve --data-dir /var/lib/nopacs \
    --master-env MASTER_DB \
    --listen 0.0.0.0:8443 --tls-cert /etc/nopacs/cert.pem --tls-key /etc/nopacs/key.pem
UNIT
sudo systemctl daemon-reload
sudo systemctl enable --now nopacs
```

The server needs a few seconds at its first start:

```sh run
until nopacs health > /dev/null 2>&1; do sleep 1; done
```

**10. Open the firewall**, by hand: port 8443 for people and programs, and later
the port of each receiver for the scanners. Nothing else.

## Check it worked

Over the network, as a user's computer does, with the authority's certificate:

```sh check
nopacs health --server https://archive.example.org:8443 --ca-file /etc/nopacs/ca.pem
sudo systemctl is-active nopacs
```

```text
serving
active
```

Restart the machine once and run it again.

## If it fails

| What you see | Cause and cure |
|---|---|
| `already holds an installation` at `init` | It was done before. Go on with step 7 |
| The service stops at once | `journalctl -u nopacs -n 20`. The last line says why: the database's address or password, the certificate, a folder it may not write |
| `the master database cannot be migrated` | The role does not own the database, or the address names another one |
| `its certificate is not trusted`, `signed by an unknown authority` | Give `--ca-file` the certificate of the authority that signed it |
| `its certificate is not trusted`, `not valid for the address used` | The name you typed is not in the certificate's `subjectAltName`. Make it again |
| `address already in use` | Another program has the port: `ss -ltnp` |
| The service starts only without the unit's protections | Remove them one by one to find which; the install page says what each one is for |

More: [troubleshooting](../troubleshooting.md).

## Undo

Nothing is archived yet, so this removes everything. **After the first study is
archived, never do it.** By hand:

```sh by-hand
sudo systemctl disable --now nopacs
sudo rm -r /etc/systemd/system/nopacs.service /etc/systemd/system/nopacs.service.d /etc/nopacs /var/lib/nopacs
sudo -u postgres psql -c 'DROP DATABASE nopacs_master' -c 'DROP DATABASE nopacs_lab1' -c 'DROP ROLE nopacs'
```

### How this page was checked

`make check-runbooks` takes the blocks of all the runbooks from these pages, runs
them in order on synthetic files, and compares what is printed with what the page
shows ([the gates](../../develop/gates.md)). It runs on one machine with other
ports and folders, without TLS to Postgres, and with small stand-ins for
`systemctl`, `sudo`, `psql` and `rsync`. So the service itself, the users and the firewall were
not part of it; `make check-install-systemd` runs the install page's unit under
a real systemd.

Next: [02 A tenant and access](02-tenant-and-access.md).

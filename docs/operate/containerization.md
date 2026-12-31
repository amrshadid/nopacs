# Containerization: running nopacs in a container

<!-- description: Run the nopacs server as a container: the image, volumes, the key file, TLS, health checks, Docker Compose and Kubernetes. -->

[Documentation index](../README.md) · [Running nopacs](running.md) · [Install](../start/install.md) · [Is the server up](health.md) · [Backup](backup.md) · [Upgrading](upgrading.md)

For someone who runs the server as a container. The image holds the two
programs, `nopacs-server` (the server) and `nopacs` (the command line), and
nothing else: no shell, no package manager. Everything in [Running
nopacs](running.md) applies; this page is how to do those steps when the server
is in a container.

The image is a plain OCI image, so any runtime that runs one can run it:
Docker, Podman, or an orchestrator such as Kubernetes. The commands on this
page are Docker's and Docker Compose's, the ones it was tried with. The same
needs hold on Kubernetes (one volume for `/var/lib/nopacs` that only one copy of
the server writes to, the key file kept apart, a Secret for the TLS files, a
Service for the API and each DICOM port), but no Kubernetes manifest is given
here yet: one is added when it has been run on a cluster.

The image is published as `ghcr.io/amrshadid/nopacs`, for `linux/amd64` and
`linux/arm64`, with each release, and from v1.0.0 on also on Docker Hub as
`docker.io/shadidamr/nopacs`: the same image, with the same tags and digest. The newest release, v1.2.0, is a stable release, and
a stable release's image has the tags `1.2.0`, `1.2`, `1` and `latest` (a
pre-release's image has its version tag only): pull `ghcr.io/amrshadid/nopacs:1.2.0`, and where this page
says `ghcr.io/amrshadid/nopacs` with no tag, add `:1.2.0`. To build the image from
a checkout instead, run `make image`, which tags it `nopacs:dev` (`make image
IMAGE=name:tag` changes the tag) and stamps the version; use that tag in place of
the published one. The image is built from `Dockerfile` in the repository, runs as the user
`nonroot` (id 65532), and carries OCI labels for its version, source and license.
A release's image also carries a signed build provenance and a software bill of
materials; see [Check what you pulled](#check-what-you-pulled).

## What a site needs

| Need | Why |
|---|---|
| A container runtime | Docker, Podman or anything that runs OCI images. The commands below are Docker's. |
| A volume for `/var/lib/nopacs` | The data directory: the databases, the key file, the incoming area and the local socket. The container's own files are thrown away with it; this is not. |
| A volume for each directory storage | The archived files. The image makes `/srv/archive` for the first one; more are mounted where you like and named in `storage.directory-roots`. |
| Files owned by, or readable by, user 65532 | The container runs as `nonroot` (id 65532): a storage's volume, a key directory and key file given with `--key-file`, a backup to restore, a CA file in `SSL_CERT_FILE` and the TLS files must be ones it may read (and the volumes ones it may write). A file copied in as root with mode 600 is refused with the path and the user named ([the key file](#the-key-file), [a private certificate authority](#a-private-certificate-authority)). |
| The installation key file, and a copy of it | It seals every secret the installation keeps (storage credentials, database passwords). Losing it loses them all. It is `/var/lib/nopacs/key` in the volume; [copy it out](#the-key-file) and keep the copy apart from the backups. |
| Ports | The API, `8443` by convention (the server listens on the network only when given `--listen`), and the DICOM ports of the receivers (the examples use `11112`; receivers of one tenant [can share a port](../use/receiving.md#several-receivers-on-one-port)). Publish only what you use. A port below 1024 needs `--cap-add NET_BIND_SERVICE`, or publish it onto a higher one (`-p 104:11112`). |
| A TLS certificate and key for the API | In a container the server's loopback is not reachable from outside, and the server serves the network without TLS only on loopback, so `--listen 0.0.0.0:8443` needs `--tls-cert` and `--tls-key`. A renewed certificate in the same files is picked up without a restart. [Get a TLS certificate](running.md#get-a-tls-certificate) says how to have one. |
| Postgres, for production | The master database and each tenant's can be SQLite files in the volume, which is enough to try nopacs. A site that keeps data uses [Postgres](database.md). |

## Run it, step by step

### 1. Make the installation

`init` runs once, in a container of its own that is removed afterward. It needs
no terminal and asks nothing.

```sh
docker volume create nopacs-data
docker volume create nopacs-archive
docker run --name nopacs-init -v nopacs-data:/var/lib/nopacs ghcr.io/amrshadid/nopacs init
```

It prints where the key file is; with `--json` after `init` it prints that place
and the rest of what it made as one JSON document, for a script. `init` refuses a volume that already holds an
installation, so a second run changes nothing. For a Postgres master database,
give the address in an environment variable of your choosing and name it:
`docker run ... -e MASTER_DB='postgres://...' IMAGE init --master-env MASTER_DB`
(an address is never an argument; `serve` gets the same `-e` and `--master-env`).

### The key file

The container above was named so the key can be copied out of it, then the
container removed. The volume keeps the key:

```sh
docker cp nopacs-init:/var/lib/nopacs/key ./nopacs-key
docker rm nopacs-init
chmod 600 ./nopacs-key        # then put it where the backups are not
```

The server reads the key from `/var/lib/nopacs/key` only; there is no setting
for another path. To keep the key outside the data volume, mount the copy over
it, read only:

```sh
-v /etc/nopacs/key:/var/lib/nopacs/key:ro
```

The container then reads a file the volume's backup never held.

Every file the container reads, it reads as user 65532, not as the person
who copied it in. A key file given with `--key-file` (to `backup verify` or
`backup restore`, which take it from any directory) must belong to that user
and be private to it, and so must its directory: the key file is refused
when another user owns it or its directory, when another user may open the
file, or when another user may change the directory. A key copied in as root is answered `secret: the directory
/keys is owned by uid 0, not by uid 65532 that nopacs runs as; give it to
that user with: chown 65532 /keys`. On a volume, as root:

```sh
docker run --rm -v nopacs-keys:/v alpine:3.20 sh -c \
  'chown -R 65532:65532 /v && chmod 0700 /v && chmod 0400 /v/nopacs.key'
```

### A private certificate authority

An S3 server whose certificate a private authority issued is trusted through
`SSL_CERT_FILE`, a PEM file of the authority's public certificate, named in
the server's environment; on Linux the image's own list of authorities is
still read beside it. Mount it read only, on a path of its own, readable by
user 65532 (it is a public certificate, so `chmod 444` is right):

```sh
-v nopacs-ca:/ca:ro -e SSL_CERT_FILE=/ca/ca.crt
```

The same file serves `backup restore`, its `--dry-run` and `storage test`,
which open the storages too. A file the container cannot read is skipped
without a word by the system's loader, and the storage then reads `the
storage's TLS certificate is not trusted (signed by an unknown authority);
SSL_CERT_FILE /ca/ca.crt cannot be read by user 65532: permission denied
(read once per process; restart after changing it)`
([troubleshooting](troubleshooting.md#a-storage-over-tls-cannot-be-opened)).
The file is read once, the first time the process checks a certificate:
restart the container after changing it.

### 2. Start the server

```sh
docker run -d --name nopacs \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --stop-timeout 150 --ulimit nofile=65536:65536 --restart unless-stopped \
  -v nopacs-data:/var/lib/nopacs \
  -v nopacs-archive:/srv/archive \
  -v /etc/nopacs/tls:/etc/nopacs:ro \
  -p 8443:8443 -p 11112:11112 \
  ghcr.io/amrshadid/nopacs serve --listen 0.0.0.0:8443 \
    --tls-cert /etc/nopacs/cert.pem --tls-key /etc/nopacs/key.pem
docker ps          # STATUS says (healthy) once the check passes
```

What the options are for:

| Option | Why |
|---|---|
| `--read-only`, `--cap-drop ALL`, `--security-opt no-new-privileges` | The server writes only to its volumes, needs no privilege, and cannot gain any. |
| `--stop-timeout 150` | A stop signal gives the work back: receivers and senders finish what they are on, within 90 seconds, after the 15 seconds requests in flight may run. Docker kills after 10 seconds unless told otherwise. |
| `--ulimit nofile=65536:65536` | Each SQLite tenant holds about 9 files open while it is served (at most 11); the default limit of many hosts is lower than a server with many tenants needs. |
| `-v ...:/etc/nopacs:ro` | The TLS files ([how to get them](running.md#get-a-tls-certificate)); the user in the container must be able to read the key (`chmod 644`, or the group). On a Mac, Docker runs in a virtual machine that sees only the folders it shares (colima and Docker Desktop share your home folder by default): a folder outside them is mounted empty, and the server stops with "the TLS certificate and key do not load". |

The health check is built in: `nopacs health` runs inside the container, asks the
server's health service on its local socket and sends no key. `docker ps` shows
`(health: starting)`, then `(healthy)`, and `(unhealthy)` when the server stops
answering. It says the process serves, not that a storage has room or a receiver
listens; [Is the server up](health.md) has the rest.

### 3. Make a tenant, a storage, a receiver and a key

Administration is the command line inside the container, over the local socket,
as the user that runs the server, with no key:

```sh
alias nopacs='docker exec nopacs nopacs'      # for this page
nopacs tenant create lab1
nopacs setting set storage.directory-roots fast=/srv/archive
nopacs setting set receiver.ports 11112 --tenant lab1
nopacs storage create lab1 main --type dir --root fast --path main
nopacs storage test lab1 main
nopacs profile create lab1 research --base annex-e/basic:2026d
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
    --allow-aet-from PRISMA1@10.20.0.0/24 --profile research@1 --enabled
nopacs key create --holder "operations"                  # shown once
nopacs grant set <key-id> --role admin --installation
```

A directory storage's root must exist before it is named, and the image has no
shell to make one: mount a volume where the root is. `/srv/archive` is made in
the image for that (owned by the container's user, so a volume mounted on it is
writable). A volume mounted on another path starts owned by root; make it owned
by user 65532 first, or the storage test fails with a permission error.

A receiver admits only the callers it lists, and it needs a de-identification
profile (here the standard's basic profile, which the server ships): without
`--profile` the server refuses to create it. For a trial with test data only,
`--any-caller` and `nopacs setting set receiver.allow-as-received true --tenant
lab1` let a sender in without a list; see [running](running.md#make-a-tenant-that-receives).
A study is archived once its receiver's quiet period (a minute by default) has
passed with no new file.

Send a study from outside with any DICOM sender:

```sh
storescu -aec NOPACS docker-host 11112 study/*.dcm
nopacs catalog studies lab1
```

### 4. Reach it from outside

Other computers use `nopacs` with a key: [the command line on another machine](../start/remote-cli.md).

The API is `https://HOST:8443`. A person or a program uses a key:

```sh
read -rs NOPACS_KEY && export NOPACS_KEY
nopacs whoami --server https://archive.example.org:8443 --ca-file ca.pem
```

`read -rs` asks for the key without showing it, so it never enters the shell's
history; a context (`nopacs context add --key-stdin`) keeps it in a private
file for later sessions.

`nopacs` also runs from a release's binary on any machine
([install](../start/install.md)); `docker exec` is the way for what must touch the
data directory.

## A site with Postgres: Docker Compose

A Compose file with the server and a Postgres, the master database in Postgres.
Put the files in one directory: `compose.yaml` below, a `tls/` directory with
`cert.pem` and `key.pem`, and `.env` with `POSTGRES_PASSWORD=` followed by a long
random password.

```yaml
services:
  postgres:
    image: postgres:17
    restart: unless-stopped
    environment:
      POSTGRES_USER: nopacs
      POSTGRES_DB: nopacs
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD:?set POSTGRES_PASSWORD in .env}
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U nopacs -d nopacs"]
      interval: 5s
      timeout: 5s
      retries: 10

  nopacs:
    image: ${NOPACS_IMAGE:-ghcr.io/amrshadid/nopacs:latest}
    restart: unless-stopped
    depends_on:
      postgres:
        condition: service_healthy
    environment:
      MASTER_DB: postgres://nopacs:${POSTGRES_PASSWORD}@postgres:5432/nopacs?sslmode=disable
    command:
      - serve
      - --master-env=MASTER_DB
      - --listen=0.0.0.0:8443
      - --tls-cert=/etc/nopacs/cert.pem
      - --tls-key=/etc/nopacs/key.pem
    ports:
      - "${API_PORT:-8443}:8443"
      - "${DICOM_PORT:-11112}:11112"
    volumes:
      - nopacs-data:/var/lib/nopacs
      - nopacs-archive:/srv/archive
      - ./tls:/etc/nopacs:ro
    read_only: true
    cap_drop: [ALL]
    security_opt:
      - no-new-privileges:true
    stop_grace_period: 150s

volumes:
  pgdata:
  nopacs-data:
  nopacs-archive:
```

```sh
docker compose up -d postgres
docker compose run --rm nopacs init --master-env MASTER_DB     # once; prints the key file's place
docker compose up -d nopacs
docker compose exec nopacs nopacs whoami
```

A tenant takes a database of its own: it never shares the master's. Make one
in the same Postgres and give its address to `tenant create` in the variable
of one command (the address is sealed with the key file and not kept in the
environment):

```sh
docker compose exec postgres createdb -U nopacs lab1
docker compose exec -e TENANT_DB="postgres://nopacs:$POSTGRES_PASSWORD@postgres:5432/lab1?sslmode=disable" \
    nopacs nopacs tenant create lab1 --db-env TENANT_DB
```

The rest is as in step 3. The password in `MASTER_DB` is in the container's
environment; for more than a trial keep it in a secret or the orchestrator's
own secret store and have it reach the variable. `sslmode=disable` is for a
Postgres on the Compose network only; a Postgres elsewhere is reached with TLS
([choosing a database](database.md)).

## Upgrade

A new image is a new tag; the data volume stays. Back up first
([backup](backup.md): `docker exec nopacs nopacs backup create`), then:

```sh
docker pull ghcr.io/amrshadid/nopacs:1.2.0
docker stop nopacs && docker rm nopacs
docker run -d --name nopacs ...        # the same command, the new tag
docker exec nopacs nopacs version
```

With Compose: change the tag and `docker compose up -d`. The server applies a
new version's database migrations when it starts ([upgrading](upgrading.md)),
and a database a newer build has migrated is refused by an older one, so
going back means restoring the backup, not starting the old tag. Pin a tag in
production; `latest` is the newest release that is not a pre-release.

## Back up

The volume holds the databases and the key; the storages hold the files. Keep
both, and the key file apart:

| What | How |
|---|---|
| The databases and the tenants' configuration | `docker exec nopacs nopacs backup create --out /var/lib/nopacs/nopacs.backup`, then `docker cp` it out, or run `nopacs backup create` from any machine that reaches the API with an admin key ([backup](backup.md)). |
| The archived files | The tools of the place they live in: a copy of the storage's volume, a bucket's, or a [replica storage](replicas.md). |
| The key file | `docker cp nopacs:/var/lib/nopacs/key .`, kept where the backups are not. |
| The TLS files and the Compose file | Your own; they are not in a backup. |

[Backup on a schedule](backup.md#backup-on-a-schedule) has the timer, the cron line and the container's form.

## Check what you pulled

A release's image is signed by the workflow that built it, and the workflow
scans it for known vulnerabilities before pushing it: a critical one that has a
fix stops the release. `gh attestation
verify oci://ghcr.io/amrshadid/nopacs:1.2.0 --repo amrshadid/nopacs` checks
that this digest was built from this repository by its release workflow;
`docker buildx imagetools inspect ghcr.io/amrshadid/nopacs:1.2.0` lists the two
architectures and the software bill of materials and provenance stored beside
each. `docker run --rm --entrypoint nopacs ghcr.io/amrshadid/nopacs:1.2.0 version`
prints the version and the commit it was built from.

## What is weak

- **No shell in the image**, by design: `docker exec nopacs sh` fails. The two
  programs are the whole of it. A storage's root cannot be made from inside, so
  mount a volume where it is to be.
- **No `/tmp` is needed.** The server keeps SQLite's temporary data in memory and makes no temporary file outside its data directory, so `--read-only` works without `--tmpfs`.
- **The key file has one place**, `/var/lib/nopacs/key`; a different place is a
  mount over it.
- **The signature and bill-of-materials commands above were not run against a
  published image**: they are written from what the release workflow makes, and
  the first release is the first image they can be run on.
- **The image was built and run here on one architecture** (`linux/arm64`, under
  Docker 29 on Colima); the other is built from the same source for the same
  base and was not run.

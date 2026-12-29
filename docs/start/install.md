# Install the two programs

<!-- description: Install the nopacs server and command line: release binaries, or build from source, then a systemd unit or a container image. -->

[Documentation index](../README.md) · [A first archive](first-archive.md) · [Running nopacs](../operate/running.md) · [Is the server up](../operate/health.md)

This page is for anyone who installs nopacs, whether to try it on a laptop or to
run it on a server. nopacs is two programs, built from one source and carrying one version:

- **`nopacs-server`** is the server. It holds the archive, receives DICOM, and
  answers the API. It also has the few commands that must touch the data
  directory while the server is stopped (`init`, `serve`, `backup`,
  `tenant import`). It runs on the machine that holds the data.
- **`nopacs`** is the command line, and, run with no arguments in a terminal,
  an interactive program. It is a client of the API and links no database or
  storage driver, so it can sit on an analyst's laptop with nothing of the
  archive on it.

Both are static programs with no libraries to install.

## What exists today

The newest release, v1.1.0, is a stable release: an installation
made with v0.1.0-rc.1 or v0.1.0-rc.2 is upgraded in place when this version's server starts
([upgrading](../operate/upgrading.md)). Make a backup first, as before any upgrade. There are three ways to install: download the programs, pull the container
image, or build from source.

## From a release binary

Each release on the [releases page](https://github.com/amrshadid/nopacs/releases)
carries the files `make build` makes, named for the program, the operating system
and the processor, with `.exe` on Windows, and a file `SHA256SUMS` that lists the
SHA-256 of each:

| Program | Files |
|---|---|
| `nopacs-server` | `nopacs-server-linux-amd64`, `nopacs-server-linux-arm64`, `nopacs-server-linux-386`, `nopacs-server-darwin-amd64`, `nopacs-server-darwin-arm64`, `nopacs-server-windows-amd64.exe` |
| `nopacs` | `nopacs-linux-amd64`, `nopacs-linux-arm64`, `nopacs-linux-386`, `nopacs-darwin-amd64`, `nopacs-darwin-arm64`, `nopacs-windows-amd64.exe` |

Download the two files for your system and `SHA256SUMS`, check them, rename them
`nopacs-server` and `nopacs`, make them executable (`chmod 755`) and put them on
the `PATH`:

```sh
# Linux (macOS: shasum -a 256 -c instead of sha256sum -c)
sha256sum -c SHA256SUMS --ignore-missing
chmod 755 nopacs-server-linux-amd64 nopacs-linux-amd64
sudo mv nopacs-server-linux-amd64 /usr/local/bin/nopacs-server
sudo mv nopacs-linux-amd64 /usr/local/bin/nopacs
nopacs version
nopacs-server version
```

The line of each file you downloaded must say `OK`; `FAILED` means the file is
not the one the release published, so delete it and download it again. The two
`version` lines are the same. The files are built by the release workflow, which
also records a signed statement of where they came from:
`gh attestation verify nopacs-linux-amd64 --repo amrshadid/nopacs` checks it.
`make build VERSION=v0.1.0` makes the same names in `bin/` from a checkout.

## Build

You need Go 1.26 or later and nothing else (no C compiler: the programs are pure Go).

```sh
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
bin/nopacs version
bin/nopacs-server version
```

The two `version` lines are the same. `make build VERSION=v0.1.0` builds both
for Linux (amd64, arm64 and 386), macOS (amd64 and arm64) and Windows (amd64), with the
version stamped in, into `bin/`.

Put the programs where your `PATH` finds them (`/usr/local/bin`, say).

## Where each goes

| Machine | Install | Why |
|---|---|---|
| The server's host | `nopacs-server`, and `nopacs` too if you want to run commands there | The server needs its data directory on a disk it owns. On the host, `nopacs` reaches the server on a local socket and needs no key. |
| An analyst's or an operator's computer | `nopacs` only | It reaches the server over the network with a key. See [the command line](../use/command-line.md#contexts) for naming several installations. |

Reaching the server from another computer, with a key and a context, is in [the command line on another machine](remote-cli.md).

## What the server needs

- **A data directory** that only the user who runs the server can open. `init`
  makes it private (mode 0700). It holds the key file, the master database, a
  SQLite database for each tenant, the incoming area (where a file waits until
  it is archived) and `run/`. Keep its path short: the local socket lives in
  `run/` and a Unix socket's path is limited to about a hundred characters, so
  a longer path makes every command fail with `connect: invalid argument`
  ([troubleshooting](../operate/troubleshooting.md)).
- **Room for the archive**, on a disk or in an S3 bucket the installation is
  told about. The archived files are not in the data directory.
- **A certificate and its key**, in PEM files, for the network listener. Without
  `--listen` the server answers only on its local socket; with `--listen` it
  serves TLS, and plain HTTP only on a loopback address.
- **Postgres**, for a production installation (see [choosing a
  database](../operate/database.md)). The first trial needs nothing: SQLite is
  in the program.

## Where the configuration lives

There is no configuration file. A running installation is configured in four
places, each for what it is for:

- **Flags of the programs**, for what the process needs before it can read its
  database: `--data-dir`, `--listen`, `--tls-cert`, `--tls-key`, `--master-env`,
  `--log-format`, `--log-level`, `--drain`. A flag beats its variable.
- **Environment variables** that stand in for a flag, such as `NOPACS_DATA_DIR`;
  every one is listed in [the environment reference](../reference/environment.md).
  A secret never goes in an argument: a database address or a credential is the
  *name* of a variable you set, which the flag points at (`--master-env`).
- **Settings stored in the database**, for everything else: where data and
  receivers may go, quotas, retention, limits. They change while the server
  runs, are audited, and are told apart by who may set them
  ([Settings](../operate/settings.md), [every setting](../reference/settings.md)).
  A backup holds them.
- **The key file**, `<data-dir>/key`, made by `init`. It seals every secret the
  installation keeps, so it is the one thing a backup of the databases cannot
  replace. **Keep a copy of it apart from the backups**: a backup of the
  databases without it restores nothing that was sealed, and one stored beside
  it gives whoever finds both every secret. Only the user who runs the server
  reads it. See [backup](../operate/backup.md).

## Run it as a service on Linux

A systemd unit keeps the server running as its own user, restarts it when it
fails, and gives it the time it needs to stop. Make the user and the data
directory, make the installation as that user, and give the TLS files to its
group:

```sh
sudo useradd --system --home-dir /var/lib/nopacs --shell /usr/sbin/nologin nopacs
sudo install -d -o nopacs -g nopacs -m 0700 /var/lib/nopacs
sudo -u nopacs nopacs-server init --data-dir /var/lib/nopacs     # prints where the key file is
sudo install -d -o root -g nopacs -m 0750 /etc/nopacs
sudo install -o root -g nopacs -m 0640 cert.pem key.pem /etc/nopacs/
sudo install -d -o nopacs -g nopacs -m 0750 /srv/archive         # a directory storage's root
```

`/etc/systemd/system/nopacs.service`:

```ini
[Unit]
Description=nopacs imaging archive server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=nopacs
Group=nopacs
ExecStart=/usr/local/bin/nopacs-server serve \
    --data-dir /var/lib/nopacs \
    --listen 0.0.0.0:8443 \
    --tls-cert /etc/nopacs/cert.pem \
    --tls-key /etc/nopacs/key.pem \
    --drain 15s
# Values for variables the server reads (a --master-env variable, say), one
# NAME=value per line, readable by root only. The dash lets it be absent.
EnvironmentFile=-/etc/nopacs/environment

# A stop signal makes the server refuse new requests, finish those in flight
# and write what it holds; a second signal exits at once, so none is sent.
KillSignal=SIGTERM
# The stop is bounded: the receivers and senders stop within 90 seconds, then
# --drain, 2 seconds of grace and up to 20 seconds of closing. With --drain 15s
# that is 127 seconds at most; the margin is for the machine being slow.
TimeoutStopSec=150
Restart=on-failure
RestartSec=5

# Each SQLite tenant holds about 9 files while served (at most 11).
LimitNOFILE=65536

# Files the server makes are for its user alone.
UMask=0077
# The data directory, made for the user by systemd if it is not there.
StateDirectory=nopacs
StateDirectoryMode=0700
# Everything else on the disk is read-only to the server; add each root a
# directory storage lies under (the setting storage.directory-roots).
ProtectSystem=strict
ReadWritePaths=/srv/archive
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
NoNewPrivileges=yes
# It listens on a port above 1023 and needs no privilege. For a receiver on a
# port below 1024 (DICOM's 104) replace the empty line with
# AmbientCapabilities=CAP_NET_BIND_SERVICE and
# CapabilityBoundingSet=CAP_NET_BIND_SERVICE.
CapabilityBoundingSet=
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now nopacs
systemctl status nopacs
sudo -u nopacs nopacs whoami --data-dir /var/lib/nopacs    # the local socket needs no key
```

Why each option is safe for this server, from what it writes and opens:

- **What it writes** is the data directory (the databases, the incoming area, the
  key check, `run/` with the socket and the lock) and the roots of directory
  storages. `StateDirectory` makes the first writable under
  `ProtectSystem=strict`; `ReadWritePaths` the second. A root left out of
  `ReadWritePaths` makes `storage create` fail with a permission error. A backup is
  written by the client, not by the server, so no backup path is needed here.
- **What it reads** outside those: its TLS files, `/etc` for the system's
  certificate authorities (an S3 or Postgres connection over TLS), and the
  directories the setting `import.roots` names. `ProtectHome=yes` hides
  `/home`: an import root under it needs `ProtectHome=read-only`.
- **Its network**: TCP for the listener, the receivers and the senders, and a
  Unix socket in `run/`; nothing else, so `RestrictAddressFamilies` names those.
  A receiver's or sender's TLS files are under `<data-dir>/tls/<tenant>/`.
- **No temporary files** outside the data directory (SQLite keeps its
  temporary data in memory), so `PrivateTmp` costs nothing. It does not load code or generate it at run time, so
  `MemoryDenyWriteExecute` holds for a static Go program.
- **The stop** is bounded by `TimeoutStopSec=150` (in Kubernetes,
  `terminationGracePeriodSeconds: 150`; in Docker, `--stop-timeout 150`). Measured
  on an Apple silicon Pro laptop with 30 tenants, a stop took 0.5 to 1.2 seconds; the limit is for
  work that is slow to give back.
- **The log** goes to the journal: `journalctl -u nopacs`, in JSON unless
  `--log-format text`.

`make check-install-systemd` runs this page under systemd on Debian 12, in a
container: `systemd-analyze verify` accepts the unit, and a study is sent and
read back. Other systems were not tried. If the server does not start on yours,
comment out the options after `UMask` to find which one is wrong for it. [Is the server up](../operate/health.md) says how to tell it
works.

## Run it in a container

The image `ghcr.io/amrshadid/nopacs` (`linux/amd64` and `linux/arm64`) holds the
two programs on a base with no shell, and runs the server as a user that is not
root. Pull the release's tag with `docker pull ghcr.io/amrshadid/nopacs:1.1.0` (a stable release's image
also has the tags `1.0`, `1` and `latest`; a pre-release has its version tag only),
and the commands below name the version tag. The same image, with the same
tags and digest, is on Docker Hub as `docker.io/shadidamr/nopacs`
(`docker pull shadidamr/nopacs:1.1.0`) from v1.0.0 on; either name works below. To build it
from a checkout instead, run `make image`, which tags it `nopacs:dev`, and use
that name in place of `ghcr.io/amrshadid/nopacs`. How to make the installation in
a volume, start the server, keep the key file outside the image, run the
commands with `docker exec`, use Docker Compose with Postgres, upgrade and back
up is in [Running nopacs in a container](../operate/containerization.md).

```sh
docker volume create nopacs-data
docker run --rm -v nopacs-data:/var/lib/nopacs ghcr.io/amrshadid/nopacs:1.1.0 init
docker run -d --name nopacs --stop-timeout 150 --ulimit nofile=65536:65536 \
  -v nopacs-data:/var/lib/nopacs ghcr.io/amrshadid/nopacs:1.1.0 serve
docker exec nopacs nopacs whoami        # the local socket, as the user in the container
```

## Check it

```sh
nopacs-server --help
nopacs --help
```

Every command both programs have, with its flags, is in [the command
reference](../reference/commands.md). Then make [a first archive](first-archive.md).
Once a server runs, [Is the server up](../operate/health.md) says how to ask it.

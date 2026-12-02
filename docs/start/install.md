# Install the two programs

[Documentation index](../README.md) · [A first archive](first-archive.md) · [Running NoPACs](../operate/running.md) · [Is the server up](../operate/health.md)

NoPACs is two programs, built from one source and carrying one version:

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

There is no release yet: you build the programs from a checkout of the source
(below). Nothing is published, so there is no download to fetch.

## From a release binary

When there is a release, each one will carry the files `make build` makes, named
for the program, the operating system and the processor, with `.exe` on
Windows:

| Program | Files |
|---|---|
| `nopacs-server` | `nopacs-server-linux-amd64`, `nopacs-server-linux-arm64`, `nopacs-server-linux-386`, `nopacs-server-darwin-arm64`, `nopacs-server-windows-amd64.exe` |
| `nopacs` | `nopacs-linux-amd64`, `nopacs-linux-arm64`, `nopacs-linux-386`, `nopacs-darwin-arm64`, `nopacs-windows-amd64.exe` |

Take the two files for your system, rename them `nopacs-server` and `nopacs`,
make them executable (`chmod 755`) and put them on the `PATH`, then run
`nopacs version` and `nopacs-server version`: the two lines are the same. Until
then `make build VERSION=v0.1.0` makes the same names in `bin/`.

## Build

You need Go 1.26 or later and nothing else (no C compiler: the programs are pure Go).

```sh
CGO_ENABLED=0 go build -o bin/ ./cmd/nopacs ./cmd/nopacs-server
bin/nopacs version
bin/nopacs-server version
```

The two `version` lines are the same. `make build VERSION=v0.1.0` builds both
for Linux (amd64, arm64 and 386), macOS (arm64) and Windows (amd64), with the
version stamped in, into `bin/`.

Put the programs where your `PATH` finds them (`/usr/local/bin`, say).

## Where each goes

| Machine | Install | Why |
|---|---|---|
| The server's host | `nopacs-server`, and `nopacs` too if you want to run commands there | The server needs its data directory on a disk it owns. On the host, `nopacs` reaches the server on a local socket and needs no key. |
| An analyst's or an operator's computer | `nopacs` only | It reaches the server over the network with a key. See [the command line](../use/command-line.md#contexts) for naming several installations. |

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
Description=NoPACs imaging archive server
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
- **No temporary files** outside the data directory, so `PrivateTmp` costs
  nothing. It does not load code or generate it at run time, so
  `MemoryDenyWriteExecute` holds for a static Go program.
- **The log** goes to the journal: `journalctl -u nopacs`, in JSON unless
  `--log-format text`.

This unit was written from reading the server, not run under systemd: this page
was written on a machine that has none, so `systemd-analyze verify
nopacs.service` was not run either. Run it, and `systemd-analyze security
nopacs.service`, before relying on it, and start with the options after
`UMask` commented out if the server does not start, to find which one is wrong
for your system. [Is the server up](../operate/health.md) says how to tell it
works.

## Run it in a container

There is no image published and no Dockerfile in the repository. This one builds
the two programs from a checkout of the source, with `CGO_ENABLED=0` as the
release is built, and runs the server as a user that is not root. Alpine is the
base because it brings the system's certificate authorities (for S3 and
Postgres over TLS) and a shell for `docker exec`.

```dockerfile
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/ ./cmd/nopacs ./cmd/nopacs-server

FROM alpine:3.20
RUN adduser -D -H -u 10001 nopacs \
 && install -d -o nopacs -g nopacs -m 0700 /var/lib/nopacs
COPY --from=build /out/nopacs /out/nopacs-server /usr/local/bin/
USER nopacs
ENV NOPACS_DATA_DIR=/var/lib/nopacs
VOLUME /var/lib/nopacs
EXPOSE 8443
HEALTHCHECK --interval=30s --timeout=10s --start-period=20s --retries=3 \
  CMD ["nopacs", "health"]
ENTRYPOINT ["nopacs-server"]
CMD ["serve"]
```

Add a `.dockerignore` that leaves out `.git`, `bin` and `clients/*/node_modules`.
With a release binary instead of the source, replace the build stage with
`ARG TARGETARCH` and
`COPY --chmod=0755 nopacs-linux-${TARGETARCH} /usr/local/bin/nopacs` and the same
for `nopacs-server` (the names are those of a release, above); the final stage
is the same.

```sh
docker build -t nopacs .
docker volume create nopacs-data
docker run --rm -v nopacs-data:/var/lib/nopacs nopacs init      # prints where the key file is
docker run -d --name nopacs --restart on-failure \
    -v nopacs-data:/var/lib/nopacs -v "$PWD/tls":/etc/nopacs:ro \
    -p 8443:8443 nopacs serve --listen 0.0.0.0:8443 \
    --tls-cert /etc/nopacs/cert.pem --tls-key /etc/nopacs/key.pem
docker ps                                  # STATUS says (healthy) once the check passes
docker exec nopacs nopacs whoami           # the local socket, as the user in the container
docker stop nopacs                         # SIGTERM; the server exits 0 once it is drained
```

- **The volume** `/var/lib/nopacs` is the data directory: the databases, the
  key file and the socket. It is the only place the server writes, so the
  container runs with `--read-only --cap-drop ALL --security-opt
  no-new-privileges`; give each directory storage its own volume and name its
  path in `storage.directory-roots`. Copy the key file out of the volume
  (`docker cp nopacs:/var/lib/nopacs/key .`) and keep it apart from the backups.
- **The user** is `nopacs`, id 10001, who owns the volume's directory (a new
  named volume takes the image's owner and mode; a bind mount must be made
  `chown 10001:10001` and `chmod 700` first).
- **The health check** runs `nopacs health` in the container: it asks the
  server's health service on its local socket (the data directory comes from
  `NOPACS_DATA_DIR`), sends no key, and exits 0 only when the server says it
  serves. The image needs no `curl` for it. `docker ps` shows
  `(health: starting)`, then `(healthy)`; a server that stops answering turns it
  `(unhealthy)`. The network health service
  ([Is the server up](../operate/health.md)) is for a monitor outside.
- **The stop** is a `SIGTERM` to the server, which is process 1, and
  `docker stop` waits ten seconds by default before it kills: give it
  `--time 150` (or `stop_grace_period: 150s` in Compose), as the systemd unit's
  `TimeoutStopSec` does.
- **A port below 1024** for a receiver (DICOM's 104) needs `--cap-add
  NET_BIND_SERVICE`, or a published port mapped onto a higher one inside
  (`-p 104:11112`).

This Dockerfile was built and run: the image built from the source with the
Go 1.26 Alpine image, and its final stage run with the same two programs as
`linux/arm64` files named as above, on Docker 29 with `init`, a TLS listener on
a published port and `--read-only --cap-drop ALL`. The container turned
`healthy`, the health service answered `SERVING` on the published port,
`nopacs whoami` answered as user 10001, and `docker stop` ended the server with
exit status 0. That run used `nopacs whoami` as the health check; the check
became `nopacs health` afterwards and was not run in a container. The command
itself was run against a real server ([Is the
server up](../operate/health.md#ask-it-with-the-command-line)).

## Check it

```sh
nopacs-server --help
nopacs --help
```

Every command both programs have, with its flags, is in [the command
reference](../reference/commands.md). Then make [a first archive](first-archive.md).
Once a server runs, [Is the server up](../operate/health.md) says how to ask it.

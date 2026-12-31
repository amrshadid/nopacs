# The command line on another machine

<!-- description: Use nopacs from your own computer against a remote nopacs server: install it, get a key, add a context, upload files and renew your key. -->

[Documentation index](../README.md) · [Install the two programs](install.md) · [Containerization](../operate/containerization.md) · [The command line](../use/command-line.md) · [The security model](../concepts/security.md)

The server runs on one machine, as a service or as the container
`ghcr.io/amrshadid/nopacs`, and the people who use the archive sit at other
machines. They do not log in to the server. They run `nopacs`, the command line,
on their own computer, and it talks to the server's API over the network with a
**key** the server's administrator made for them. This page is the way from
"I have a server" to "a colleague's laptop manages it". A person whose administrator
already runs the server wants the shorter walk-through for users:
[connect to an archive someone runs for you](connect.md).

```mermaid
flowchart LR
    subgraph server["The server's machine"]
        direction TB
        s["nopacs-server<br/>(a service, or the container)"]
        api["API port 8443<br/>TLS"]
        dicom["DICOM ports<br/>one per receiver, 11112 ..."]
        s --- api
        s --- dicom
    end
    subgraph laptop["A person's computer"]
        cli["nopacs + a context<br/>(server address, key file, CA file)"]
    end
    subgraph analyst["Another person's computer"]
        cli2["nopacs + a context"]
    end
    scanner["Scanner or PACS<br/>(DICOM sender)"]
    cli -- "HTTPS, Authorization: Bearer key" --> api
    cli2 -- "HTTPS, Authorization: Bearer key" --> api
    scanner -- "DICOM (C-STORE)" --> dicom
```

Two different doors lead into the server. **People and programs** use the API
port with a key. **Scanners and other DICOM systems** use a receiver's DICOM port
and are let in by their AE title and network address, not by a key
([a reception, end to end](../use/receiving.md)). `nopacs` never uses a DICOM
port, so a person at a laptop needs the API port only: even files are sent in
over it, through a STOW-RS receiver that lists the key
([uploading files from your computer](../use/uploading.md)).

## 1. Get `nopacs` on the machine

Only `nopacs` is needed on a person's computer. It links no database and no
storage driver and holds none of the server's data. `nopacs-server` stays on the
server's machine.

### A release binary

Each release carries one `nopacs` file for each system, named for the program, the
system and the processor, and a file `SHA256SUMS` that lists the SHA-256 of every
file of the release. The newest one, v1.2.0, is a stable release. You can also build
from a checkout ([install](install.md#build)).

| System | File |
|---|---|
| Linux, 64-bit Intel or AMD | `nopacs-linux-amd64` |
| Linux, 32-bit Intel or AMD | `nopacs-linux-386` |
| Linux, 64-bit ARM | `nopacs-linux-arm64` |
| macOS, Apple silicon | `nopacs-darwin-arm64` |
| macOS, Intel | `nopacs-darwin-amd64` |
| Windows, 64-bit | `nopacs-windows-amd64.exe` |

There is no file for a Mac with an Intel processor: build it there with Go, as
the next section shows.

Download the file for your system and `SHA256SUMS` from the release's page, check
the file, make it executable and put it on your `PATH`:

```sh
# Linux (macOS: shasum -a 256 -c instead of sha256sum -c)
sha256sum -c SHA256SUMS --ignore-missing
chmod 755 nopacs-linux-amd64
sudo mv nopacs-linux-amd64 /usr/local/bin/nopacs
nopacs version
```

`--ignore-missing` skips the lines of the files you did not download; the line of
the one you did must say `OK`. A line that says `FAILED` means the file is not
the one the release published: delete it and download it again. On Windows,
`CertUtil -hashfile nopacs-windows-amd64.exe SHA256` prints the sum to compare
with the line of `SHA256SUMS` by eye. `nopacs version` should say the same version
as the server's (`nopacs-server version`); `nopacs whoami` warns on standard error
when the two differ.

### With Go

A person who has Go 1.26 or later builds the program from the module and puts it
in Go's `bin` directory (`$(go env GOPATH)/bin`):

```sh
go install github.com/amrshadid/nopacs/cmd/nopacs@latest
nopacs version
```

The program is pure Go and needs no C compiler.

### From the image, with nothing installed

The container image holds both programs, so a machine with Docker and no other
install runs `nopacs` from it. The image's entry point is the server, so name the
program with `--entrypoint`. A one-off command needs no terminal:

```sh
export NOPACS_KEY=$(cat ~/.nopacs/lab1.key)
docker run --rm -e NOPACS_KEY -v ~/.nopacs/ca.pem:/ca.pem:ro \
  --entrypoint nopacs ghcr.io/amrshadid/nopacs:1.2.0 \
  --server https://archive.example.org:8443 --ca-file /ca.pem tenant list
```

`-e NOPACS_KEY` hands the container the variable of your shell without writing the
key into the command line, where every user of the machine could read it
([a secret is never an argument](../use/command-line.md#how-a-command-behaves)).

The interactive program, `nopacs` with no arguments, draws screens, so it needs a
terminal: add `-it`. To keep contexts between runs, keep the contexts file on the
host and run the container as your own user, because the file is read only when it
is private and yours, and the image's own user (`nonroot`, id 65532, home
`/home/nonroot`) is not you:

```sh
mkdir -p ~/.config/nopacs && chmod 700 ~/.config/nopacs
docker run --rm -it --user "$(id -u):$(id -g)" \
  -e NOPACS_CONFIG=/config/contexts.json \
  -v ~/.config/nopacs:/config \
  -v ~/.nopacs:/keys:ro \
  --entrypoint nopacs ghcr.io/amrshadid/nopacs
```

A context saves the paths it was made with, so make it with the same mounts it
will be used with (`--key-file /keys/lab1.key --ca-file /keys/ca.pem`). For daily
use an installed `nopacs` is simpler; the image is for a machine where you may not
install anything.

### On the server's own machine

On the machine that runs the server, `nopacs` reaches the server on its local
socket and needs no key: it acts as the operating system user that runs the server,
who is admin on the installation and on every tenant. For a service, run it as
that user with `--data-dir` (or `NOPACS_DATA_DIR`) set. For the container:

```sh
docker exec nopacs nopacs whoami      # one command
docker exec -it nopacs nopacs         # the interactive program
```

`-it` is only for the interactive program. The local socket is also how the first
key is made, which is the next part.

## 2. The administrator makes the person a key

An administrator, on the server's machine or with an admin key from another, makes a
key for each person, with the role they need. A person holds one key and is let
into each tenant by a grant on it ([the security model](../concepts/security.md#grants-and-roles)):

```sh
nopacs key create --holder "Dr Example" --role reader --tenant lab1 --expires 90d --out dr-example.key
```

`--out` saves the key in a new file that only you can read, on Windows too, and
refuses a file that is already there. Without it the key is printed once, alone
on standard output, for a script to capture. Either way, on standard error the
command names the key's id and says the key will not be shown again, because
the server keeps only a hash. Lose the file and the answer is a new
key, never the old one. More roles later are `nopacs grant set <key-id> --role
operator --tenant lab1` (and `nopacs grant list`, `grant unset`). A tenant's admin
may give `reader`, `writer` and `operator` on that tenant to a key that exists; only
an installation admin makes keys and gives `admin`
([what a tenant admin may grant](../concepts/security.md#what-a-tenant-admin-may-grant)).

Limits that belong to the key itself, set when it is made or later with `nopacs key
set`:

- `--network 10.20.0.0/16` (repeat for more): the key works only from these
  addresses. A request from anywhere else is refused as if the key did not exist.
- `--client-cert FILE` (or `--client-cert-sha256 HEX`): the key works only
  together with a TLS client certificate, so a copy of the key file alone is
  useless. The person then needs the certificate and its private key too.
- `--expires 30d`: the key stops by itself. `nopacs key extend <id> --by 30d` gives
  a person more time without a new key, and `nopacs key revoke <id>` ends it at once.

What the administrator hands over, and how:

| What | Why | How to hand it over |
|---|---|---|
| The key file (`dr-example.key`) | It is the person's identity: whoever holds it acts as them. | By a channel only the person reads: a password manager's share, an encrypted message, or in person. Never by plain e-mail or a chat channel. The server cannot show it again, so a leaked key is revoked and replaced. |
| The server's address | `https://archive.example.org:8443`, the API port. | Anything: it is not a secret. |
| The CA certificate (`ca.pem`) | Only if the server's TLS certificate is signed by the site's own authority; a certificate a public authority signed needs none. | Anything, but check what the person got: it is public, but a swapped one lets someone else pose as the server. Give its SHA-256 beside it, or hand it over with the key. |
| A client certificate and its private key | Only for a key made with `--client-cert`. | The private key like the key file; the certificate is public. |

The server needs a certificate and key to listen on the network, and the
person's computer must trust whoever signed it. A certificate from a public
authority (by ACME, such as Let's Encrypt) or from the site's own authority
that the computer already trusts needs nothing more. For a private authority,
the administrator gives the person its `ca.pem`, a public file and not a secret;
they save it as `~/.nopacs/ca.pem` and name it with `--ca-file`. How the
certificate and the CA file are made: [Get a TLS certificate](../operate/running.md#get-a-tls-certificate).

### Let people ask for their own key

Instead of making each key and handing it over, an installation can let a
person who holds no key ask for one, and have an administrator approve. It is
**off by default**. Turn it on for the tenants where people may ask, by name:

```sh
nopacs setting set key.request.tenants lab1,lab2
```

The change applies within about five seconds. While the list is empty, both
calls a person makes (asking, and following the request) answer exactly what
any call without a key gets, so an installation that does not use the feature
shows nothing new. A tenant that is not in the list, one that does not exist,
one that already holds as many waiting requests as allowed, and an address
outside the tenant's networks (`access.tenant-networks`) are all answered the
same way, after at least a quarter of a second, so the answer tells a stranger
nothing about which tenants exist. The bounds, with their defaults, are in
[settings](../reference/settings.md): `key.request.per-address` (5 requests an
address may make in an hour), `key.request.open-per-tenant` (20 waiting),
`key.request.open` (100 waiting in all) and `key.request.lifetime` (8 hours a
request waits).

The person runs `nopacs key request` ([their side](connect.md#ask-for-a-key-yourself)),
makes the secret on their own computer, and tells you a code such as `BCDF-GHJK`
by phone or in a chat you trust. The server never sees the secret, and neither
do you, the logs, the events or the audit log. Only an administrator of the
**installation** decides, with a key that is **not masked** (a tenant's admin is
not given a way around it, and a masked key is a tool, which a person must not
hand a decision to).

```sh
nopacs key requests
```

lists the requests waiting for you: id, tenant, role asked, whether it asks for a
masked key, the holder and the reason (both labeled as the asker's own claim,
which no one has checked), the address the server saw, and when the request
ends. The code is never listed: an approver who could read it from a list could
be talked into approving a look-alike request.

```sh
nopacs key approve q8Zp2QvXn5Rt --code BCDF-GHJK --role reader --expires 30d
```

shows the request again, asks for the code if `--code` is missing (on a
terminal), and then makes the key with one grant on the request's tenant. You
may give a lower role than the one asked, a shorter life (`--expires`; the
default is `key.default-lifetime`, and never longer than `key.max-lifetime`),
other networks (`--network`), a client certificate, or a different holder; never
a higher role. The key is then a key like any other: `key revoke`, `key extend`
and `key rotate` work on it. A wrong code is counted, and **five wrong codes
refuse the request**, so do not type a code you read from a ticket.

```sh
nopacs key refuse q8Zp2QvXn5Rt --reason "ask your lab manager for a reader key on lab2"
nopacs key refuse --all-pending --tenant lab1 --reason "requests are closed for now" --yes
```

The first refuses one request; the reason is shown to its asker, whose key file
and context are then removed. `--all-pending` refuses every waiting request
(those of `--tenant` when given): it is how a flood of requests is cleared. A
request nobody decides ends at its lifetime and gives no key. Decided and
ended requests leave the list an hour later; the audit log keeps the history.

**In the interactive program.** Choose Keys and press `p` for the pending key
requests (shown only to an installation administrator whose key is not masked).
`y` on a request approves it: you type the code, choose the role and the life
(the asker's choices are preset), and a summary says what will happen before
anything is made. `f` refuses the one request with a reason, and `F` refuses
every waiting one, or those of one tenant. The screens run the same commands
and show them above the keys.

**Do not approve an unmasked key for an AI agent.** A key that is not masked
sees original patient values; an AI agent or another outside service should be
asked for with `--masked`, and the approval prints, and the program shows, `this
key will see original patient values` for a request that is not. Approve such a
request only for a person. For a request that is not masked, `--masked` on
`key approve` (the choice "masked" in the program) makes the key masked anyway;
a masked request always gives a masked key.

Each request, refusal, wrong code and approval is an audit entry. A new request
is also told on the installation's event feed, the one `nopacs tenant watch
--installation` follows and the installation's webhooks deliver, as a
`KEY_CHANGED` event with the change `KEY_CHANGE_REQUESTED`: it carries the
request's id (the id the key will have), the tenant, the role, whether a masked
key is asked, and the request's audit entry, never the holder or the reason,
which a stranger wrote. The server's log has the same notice as `key.requested`.
An approval is told as the key's creation, as any new key is. None of them holds
the secret, its fingerprint or the code.

**A flood.** An address may make only `key.request.per-address` requests an
hour, but many addresses together can fill the waiting list
(`key.request.open`, `key.request.open-per-tenant`), and then a real asker is
answered as if requests were off until the list has room. Only requests are
denied this way: the server and every call with a key go on. Clear the list with
`nopacs key refuse --all-pending --reason TEXT`, or leave `key.request.tenants`
empty while it lasts ([what is weak](../concepts/security.md#what-is-weak)).

## 3. The person adds a context and checks it

On their own computer, with the key file where only they can read it (the file's mode is
`600`, owned by them: `nopacs` refuses a key file others can open):

```sh
chmod 600 ~/.nopacs/lab1.key
nopacs context add lab1 --server https://archive.example.org:8443 \
    --key-file ~/.nopacs/lab1.key --ca-file ~/.nopacs/ca.pem --tenant lab1
```

`context add` sends the key to the server first (a `WhoAmI` call) and saves the
context only when the server accepts it. It prints who the key is and what it is
granted, which is the first check that the whole path works: the address, the
certificate and the key.

```
Context:            lab1
Current:            yes
Server:             https://archive.example.org:8443
...
Caller:  key PudR6rhmUUgd (Dr Example)
Expires: 2027-01-03 17:11:10 +02:00

SCOPE        ROLE
tenant lab1  reader
```

![The answer of nopacs whoami over the network: the key's holder, when it expires, the server's build and one row for each grant](../images/screens/remote-whoami.svg)

The same check run for real against a server on this machine: `nopacs whoami --server` with the key in `NOPACS_KEY`. The picture's key, id and times are masked.

The context file holds the paths of the key and certificate files, never a key
([contexts](../use/command-line.md#contexts)). The first context saved is the current
one; with several, `nopacs context use NAME` switches, and `--context NAME` on one
command picks one for that command. The everyday checks:

```sh
nopacs whoami                  # who the server takes me to be, and what I may do
nopacs context list --check    # is each saved server up, and does it take my key
nopacs tenant list             # the tenants I may see
nopacs                         # the interactive program, on this context's server
```

`--tenant lab1` in `context add` is the default tenant: a command that needs a tenant
and is not given one uses it and says so on standard error. A command that deletes or
changes archived data never takes the default; it asks for the tenant by name.

If the server needs a TLS client certificate for the key, add `--tls-client-cert
client.pem --tls-client-key client-key.pem` to `context add`; they are saved as
paths too, and used only for this context's server.

On Windows, keep the key file in your profile (`%USERPROFILE%\.nopacs`): a file
there is yours alone, and `nopacs` refuses a key file that other users may open.
Save a key with `--out`, not with `>`: Windows PowerShell 5.1 writes `>` as
UTF-16 (which `nopacs` reads) and gives the file the folder's access, which may
not be private.

### When it does not work

| What you see | Exit | What it means | What to do |
|---|---|---|---|
| `its certificate is not trusted by this system (signed by an unknown authority)`, naming `--ca-file` | 5 | The server's certificate is signed by an authority this computer does not know. Nothing was sent: the key never left. | Add `--ca-file ca.pem` with the authority's certificate the administrator gave you. Trying again alone changes nothing. |
| `unauthenticated`, or `key refused` in `context list --check` | 3 | The key is unknown, wrong, expired, revoked or suspended, or it is limited to other networks or to a client certificate you did not present. The server says the same for all of these, on purpose. | Ask the administrator to check the key (`nopacs key show <id>`) and give you a new one. Then `nopacs context add NAME ... --replace`. |
| `permission denied` | 3 | The key is good and holds no role that allows this. `nopacs whoami` lists what it holds. | Ask for the role; see [by role](../use/by-role.md). |
| `down: ...` in `context list --check`, or `cannot reach the server ... connection refused` | 9 (1 for `context list --check`) | Nothing answers at the address: the server is stopped, the port is closed or filtered, or the address is wrong. | Check the address and port, then [whether the server is up](../operate/health.md#ask-it-with-the-command-line) from the same machine. |
| `do not know where the server is` | 2 | No `--server`, no context and no data directory was given. (`nopacs` alone on a terminal opens a screen that connects to a server and saves the context instead.) | `nopacs context add ...`, or `nopacs context use NAME`. |
| `the key file ... may be opened by other users` | 2 | The key file is readable by others, or is not yours. | `chmod 600` the file. The contexts file and its directory must be private too (`chmod 600`, `chmod 700`). |

Every exit status, and the meaning of each, is in
[the command line's list](../use/command-line.md#how-a-command-behaves) and in
[error kinds and codes](../reference/errors.md).

## Upload files from your computer

With a writer key, `nopacs upload lab1 ./study-folder` sends the DICOM files of a
folder through the tenant's STOW-RS receiver and reports what became of each one;
`--dry-run` shows the plan without sending. The whole page:
[uploading files](../use/uploading.md).

## Renew your key

A key that expires is replaced before it does, by the key itself: `key rotate`
makes a successor with the same grants, and the old key keeps working for a day
(`--overlap` says how long, at most 30 days), so nothing you run breaks between
the two. Give it the key's id (`nopacs whoami` shows it) and the file the key is
in:

```sh
nopacs key rotate k8Zp2QvXn5Rt --out ~/.nopacs/lab1.key
```

The file is replaced only once the new key is written whole beside it, so it
never holds half a key. Never write `> ~/.nopacs/lab1.key` for this: the shell
empties the file before `nopacs` reads the key in it, and the key is lost. A key
is rotated once; the next time, rotate its successor. A key that has already
expired cannot rotate itself: ask the administrator for a new one.

## What the network must allow

- **The API port** of the server (8443 by convention), over TCP, from the people's
  networks. It is the only port a person with `nopacs` needs. The server serves the
  network only when started with `--listen`, and over TLS with `--tls-cert` and
  `--tls-key`; without TLS it serves loopback addresses only, so a key never crosses
  a network in clear. In a container the port must also be published (`-p
  8443:8443`) ([containerization](../operate/containerization.md#2-start-the-server)).
- **A certificate** for the server's name that people's computers trust, or the site's
  authority's certificate handed to them (`--ca-file`). A name in the address that the
  certificate does not carry is refused.
- **Who may reach it.** Three layers, each closed by default where it can be: the
  network and firewall in front; the installation's settings `access.allowed-networks`
  and `access.denied-networks`, with `access.tenant-networks` for a tenant, and
  `access.failure-limit` that slows and then blocks a caller that keeps failing; and a
  key's own `--network` limit. Behind a reverse proxy, `access.trusted-proxies` says
  which proxy's forwarded address to believe ([networks and limits](../concepts/security.md#networks-and-limits)).
- **The DICOM ports** are not for people's computers: open each receiver's port, which
  receivers of one tenant may share, only to the scanners and systems that send, and list them on the receiver.

The server writes every request into the audit log with the key's id and the address
it came from, so an administrator can read what a laptop's key did
(`nopacs audit list --key-id ID`).

## Where next

[By role](../use/by-role.md) lists what each role does with the commands. The
[command line](../use/command-line.md) has every command, and the interactive program is
the same tasks as screens. A program, not a person, uses [the API](../api/overview.md) and
[its clients](../api/clients.md) with the same key.

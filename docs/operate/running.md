# Running nopacs

<!-- description: Install and operate a nopacs server: make an installation, get a TLS certificate, serve, make the first key, and run it as a service. -->

[Documentation index](../README.md) · [A first archive](../start/first-archive.md) · [The command line](../use/command-line.md) · [Settings](settings.md) · [Backup](backup.md) · [Is the server up](health.md)

For someone who installs and operates an installation. The commands are in
[the command line](../use/command-line.md); this page is the order to use them in and
what the server needs. `init` and `serve` are commands of `nopacs-server`, the
server's program; the rest of the commands are `nopacs`, the command line.

## Make an installation

```sh
nopacs-server init --data-dir /var/lib/nopacs
```

`init` makes the data directory, the **key file** (`key`) and the master
database (`master.db`, SQLite), and prints where the key file is. The key file
seals every secret the installation keeps; losing it loses them all, so copy it
somewhere only you can read. `init` refuses a directory that already holds an
installation. The data directory also holds `tenants/` (a SQLite file per tenant),
the incoming area, and `run/` (the local socket `nopacs.sock` and the lock that
keeps a second server away).

`init` asks nothing and never waits for a terminal, so a script, a container or a
provisioning tool runs it as it is. With `--json` it prints one JSON document
instead of the text: `schemaVersion`, `dataDir`, `keyFile` (the path, never the
key), `master` (`kind` is `sqlite` with its `path`, or `external` with the name of
the environment variable that holds the address, never the address) and
`serveCommand`. A script reads the key file's place from it, and the exit status
tells whether the installation was made:

```sh
nopacs-server init --data-dir /var/lib/nopacs --json
```

To keep the master database in Postgres instead, name an environment variable
that holds its address: `MASTER_DB='postgres://...' nopacs-server init --data-dir ...
--master-env MASTER_DB`, and pass the same `--master-env` to `serve`. An address
is never an argument.

## Run the server

```sh
nopacs-server serve --data-dir /var/lib/nopacs
nopacs-server serve --data-dir /var/lib/nopacs --listen 0.0.0.0:8443 --tls-cert cert.pem --tls-key key.pem
```

Without `--listen` the server answers only on the local socket. Its flags are
`--listen`, `--tls-cert` and `--tls-key` (a renewed certificate in the same files
is picked up without a restart), `--master-env`, `--log-format json|text`,
`--log-level`, the `--log-*` flags of [where the log goes](logging.md) (standard
error, a rotated file, syslog), and `--drain` (how long requests in flight may
run after a stop signal, 15 seconds by default). Every field and event of the
log is in the [log reference](../reference/log.md); metrics (`/metrics`) are
described in [obs](../../internal/obs/doc.go). Which changes need a restart is in
[Settings](settings.md#which-changes-take-effect-without-a-restart).

To keep it running, run it as a service: [a systemd unit](../start/install.md#run-it-as-a-service-on-linux) is in the install page, and
[a container image](containerization.md) has its own,
with where each kind of configuration lives (flags, environment, settings stored
in the database, and the key file, which a backup of the databases does not
replace). The stop signal gives the work back as described below, so a unit's
stop timeout must be longer than `--drain` plus the 90 seconds the receivers and
senders may take. To tell whether it is up, and that it takes your key, see [Is
the server up](health.md): the server answers the standard gRPC health service
on its network address with no key, `nopacs health` asks it (exit 0 only when
the server serves), and `nopacs context list --check` shows
each saved server as up, not serving, down or key refused.

The master database and each tenant's live in SQLite files in the data directory
or in Postgres. One process writes a SQLite database: the server's lock on its
data directory keeps a second server away, a second process on the same file
would be safe for the data but could wait for as long as the first keeps writing
and then fail as busy, and Postgres is the database for anything that needs
several writing processes.

## Get a TLS certificate

The API listens on the network only with a certificate and its private key
(`--tls-cert`, `--tls-key`, both PEM files), so every use beyond the same machine
needs them, and a client must trust whoever signed the certificate. There are three
ways to have one, from the most to the least work for your users.

**A public certificate.** If the server has a public DNS name and is reachable from the
internet on port 80 (or your DNS can be updated by a script, for a DNS challenge), an ACME authority such as Let's
Encrypt signs a certificate for free, with `certbot` or any ACME client. Clients then
trust it with no file to install. With `certbot certonly --standalone -d
archive.example.org` the files are `fullchain.pem` (give it to `--tls-cert`) and
`privkey.pem` (`--tls-key`) under `/etc/letsencrypt/live/archive.example.org/`. The
certificate must be readable by the user the server runs as, and a copy of a private
key is only as private as its mode: `0600`, or a group the server belongs to.

**The site's own authority.** A hospital or university usually has an internal CA and a
way to ask for a certificate for a name. Ask for one with the server's DNS name in its
subject alternative names, as a PEM chain (the server's certificate first, then the
intermediates) and a PEM key. Machines of the site already trust the CA; for others,
ask the site for its root certificate as a PEM file and give that as `--ca-file`.

**A private authority, for a trial.** Make a small CA once, and sign the server's
certificate with it. This is what to do for a test machine or a network with no
names to buy. It needs OpenSSL 1.1.1 or later (or LibreSSL 3.1 or later).

```sh
# 1. The authority: a key, and a certificate good for ten years.
openssl ecparam -name prime256v1 -genkey -noout -out ca-key.pem
openssl req -x509 -new -key ca-key.pem -sha256 -days 3650 -subj "/CN=Example Site CA" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out ca.pem

# 2. The server's key and a signing request.
openssl ecparam -name prime256v1 -genkey -noout -out key.pem
openssl req -new -key key.pem -subj "/CN=archive.example.org" -out server.csr

# 3. Sign it, naming every way clients will reach the server.
cat > san.cnf <<'EOF'
basicConstraints=CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=serverAuth
subjectAltName=DNS:archive.example.org,IP:192.0.2.10
EOF
openssl x509 -req -in server.csr -CA ca.pem -CAkey ca-key.pem -CAcreateserial \
  -days 825 -sha256 -extfile san.cnf -out server.pem
```

Put in `subjectAltName` each DNS name and each IP address a client will type in
`--server`: `DNS:` entries for names, `IP:` entries for addresses. A client checks the
name it connected to against this list, not the subject's `CN`, and refuses a
certificate whose list lacks it. Check the result before using it:

```sh
openssl verify -CAfile ca.pem server.pem            # server.pem: OK
openssl x509 -in server.pem -noout -text | grep -A1 "Alternative Name"
```

Then the files go to the right places:

| File | Goes to | Keep secret? |
|---|---|---|
| `server.pem` | the server: `--tls-cert server.pem` | No |
| `key.pem` | the server: `--tls-key key.pem` | **Yes**: mode `0600`, never sent to a client |
| `ca.pem` | every person and machine that connects: `nopacs context add ... --ca-file ca.pem`, or `--ca-file` / `NOPACS_CA_FILE` on a command | No: it is how clients know the server is yours |
| `ca-key.pem` | nowhere; keep it offline | **Yes**: whoever holds it can make certificates your clients trust |

```sh
nopacs-server serve --data-dir /var/lib/nopacs --listen 0.0.0.0:8443 \
  --tls-cert server.pem --tls-key key.pem
nopacs health --server https://archive.example.org:8443 --ca-file ca.pem
```

The commands above were run: the certificate verified against `ca.pem` and listed both
names in its subject alternative names, a server started with them answered `SERVING`
to `nopacs health --ca-file ca.pem` and to `curl --cacert ca.pem` on the health
endpoint ([health](health.md)), and `curl` without the CA file refused the certificate.

**Renewal.** A certificate ends (825 days above; 90 days for Let's Encrypt), and a server
whose certificate ended is refused by every client. The server reads the two files at
start (a pair that does not load stops it) and again, on a new connection, at most every
5 seconds: a certificate renewed in the same files is served from then on, with no restart
and no request lost, and a half-written or mismatched renewal is logged and the earlier
pair kept. So renew in place (certbot's timer does; `--deploy-hook` is not needed), or write both files
and rename them into place. Clients that trust a private authority keep trusting it
through renewals as long as `ca.pem` is not replaced; plan the CA's own renewal long
before its ten years, since every client needs the new `ca.pem`. A receiver's or
sender's TLS files are separate: they live in the tenant's TLS directory
([below](#send-to-another-archive)).

## The first key

On the local socket the commands need no key: they run as the user that runs the
server. Make the first key there and give it a role, then use it over the network:

```sh
nopacs key create --holder "operations" --data-dir /var/lib/nopacs      # shown once
nopacs grant set <key-id> --role admin --installation --data-dir /var/lib/nopacs
```

Save the key in a file only you can read, on the client, by pasting it at the prompt
(a key typed into a command line stays in the shell's history and in the process
list):

```sh
mkdir -p ~/.nopacs && chmod 700 ~/.nopacs
( umask 077; cat > ~/.nopacs/ops.key )      # paste the key, press Enter, then Ctrl-D
nopacs whoami --server https://archive.example.org:8443 --key-file ~/.nopacs/ops.key
```

`NOPACS_KEY="$(cat ~/.nopacs/ops.key)"` works too, for one command, and a
[context](#name-the-servers-and-keys-you-use) saves the file's name once. Over a
private authority's certificate, add `--ca-file`
([Get a TLS certificate](#get-a-tls-certificate)).

Keys, roles, the networks a key may come from, and the audit log are explained in
[the security model](../concepts/security.md), and in the comments of
[access](../../internal/access/doc.go). The roles are reader, writer, operator and
admin, on a tenant or on the installation.

### Name the servers and keys you use

A person who works with several installations, or with a key per tenant, saves
each as a context instead of repeating flags. `nopacs context add` sends the key
to the server first, saves only if the server accepts it, and prints who the key
is and what it is granted:

```sh
nopacs context add prod --server https://archive.example.org:8443 --key-file ~/.nopacs/prod.key --ca-file ~/.nopacs/ca.pem
nopacs context add lab1 --server https://archive.example.org:8443 --key-file ~/.nopacs/lab1.key --ca-file ~/.nopacs/ca.pem --tenant lab1
nopacs --context lab1 setting list        # the tenant lab1, from the context's default tenant
nopacs context use prod                   # the context commands use when none is named
```

The contexts are in a file only you can read, which holds the paths of the key
and certificate files and never a key; see
[Contexts](../use/command-line.md#contexts).

The program lists the keys too: from its home screen, enter on Keys.

![The key list in the program: each key's holder, status, roles, expiry and last use, with the selected key's card](../images/screens/keys.svg)

The keys: on the home screen, choose Keys and press enter. Enter on a key shows what can be done to it; `a` makes a new one.

### Check that the audit log was not changed

The program shows the log as well: on the home screen choose Audit log and press enter.

![The audit log in the program: each change with its outcome, who did it and the object, newest first](../images/screens/audit.svg)

The audit log: on the home screen, choose Audit log and press enter; enter on an entry says what it was.

Every request writes an entry to the audit log of its scope. The server seals
every log every `audit.seal-interval` (ten minutes) and once more when it
stops: each entry gets its seq, its place in a hash chain (SHA-256, FIPS
180-4), and each pass ends in a checkpoint signed with Ed25519 (RFC 8032) by a
key derived from the installation key file, never stored. The service is
`AuditSealService` ([audit_seal.proto](../../api/proto/nopacs/v1/audit_seal.proto)):
verify, checkpoints and export need the admin role on the log's scope; the
public key, any caller the server authenticates.

```sh
nopacs audit public-key > audit-key-1.pem      # keep it outside the installation
nopacs audit verify                            # the installation's log
nopacs audit verify --tenant lab1 --expect-seq 120344
nopacs audit checkpoints --limit 5
nopacs audit export --tenant lab1 --out lab1-audit.jsonl
nopacs audit export --tenant lab1 --format dicom --split lab1-audit-messages
python3 scripts/prove/audit_verify.py lab1-audit.jsonl --public-key 1=audit-key-1.pem
```

The first example, on a tenant's log sealed once with nothing written since:

```text
Log:             the audit log of tenant lab1
Status:          verified: 1 entry, 1 checkpoint
Checked:         1 entry, 1 checkpoint
Last checkpoint: seq 1 to 1, 2026-12-06 14:36:48 +02:00
Its digest:      f9a66cf3bcfbc912d1ef2ea0aee38c48da707d01935e0a2833d680669e5a3788
```

The second, on the installation's log with two entries written after the last
seal:

```text
Log:             the installation's audit log
Status:          verified: 9 entries, 2 checkpoints
Checked:         9 entries, 2 checkpoints
Unsealed:        2 (sealed at the next pass; no verification covers them)
Last checkpoint: seq 3 to 9, 2026-12-06 14:36:48 +02:00
Its digest:      1c306954fb9076adcc2dac4e3dcefe3b2549248ec9466b3f36bacfe77b8d9e5d
```

The `Status` line has three outcomes. `verified: N entries, M checkpoints`: that
much was recomputed and checked, and nothing was wrong. `nothing verified yet:
no entry is sealed`, with the count of entries that wait for the next seal: the
log has no checkpoint yet (a new tenant before its first pass), so no
verification covers anything; the command exits 0, because nothing is wrong, but
this is not a pass, and a check that needs a positive count says so with
`--expect-seq`. `NOT intact: P problems`, with the problems listed below and exit
1. The `Unsealed` line appears only when entries are waiting; they are covered by
no verification until the next seal.

`verify` recomputes the chain and checks each checkpoint's signature with the
public keys of the key file, the anchors the installation's log and each
tenant's keep of each other, and the values you kept outside the installation:
`--expect-seq` (the last sealed seq) and `--expect-digest` (a checkpoint's
digest, which `export` prints). A log with a problem is listed with each
problem's kind and seq, and the command exits 1. A log whose unsealed entries
waited more than two seal intervals is reported as stalled, with the time of the
oldest. One call of the server verifies at most a million entries or ten
thousand checkpoints, and stops early when less than two seconds of its
deadline are left; `verify` calls again from where each call stopped until the
range is done. `export` writes the log as JSON lines that hashlib and openssl
check without the server; `scripts/prove/audit_verify.py` is such a checker,
given the public key you kept, never the one in the file. With `--out` it
writes a new temporary beside the file, readable by its owner alone, and gives
it the file's name only when the export is whole, never replacing a file that
is there or that appeared meanwhile. What a seal cannot show:
someone who holds the key file and can write every database can seal a
rewritten log again, and a rollback of every database together is consistent;
only a public key, a seq or a digest kept outside the installation shows those.
The keys answered are this installation's: a tenant moved in from another
installation is not checked against the keys of the installation it came from
([backup](backup.md#what-stays-weak) says why), so `audit public-key
--installation` with another installation's id answers not found (exit 4). Keep
the source's public key before a tenant is moved.

`export --format dicom` writes the entries that have a DICOM audit message as
Audit Trail Messages ([PS3.15 A.5](https://dicom.nema.org/medical/dicom/current/output/chtml/part15/sect_A.5.html)),
the XML an IHE ATNA audit record repository takes: a read of instances, a
search, a retrieve, a job's transfer, a reception that ended, an import or
export, a deletion, a correction, a worklist step, a change of keys, grants,
networks or settings, a refusal, a use of the audit log, and the server's
start and stop. A read that named a study or a series by its stable id names
the study in its message as a read by labels does, from the labels the entry
records beside the id. Without `--out` it writes one message per line; `--out FILE`
writes the same lines to a new file as above, and `--split DIR` writes a file
for each message (`0000000001.xml`, in a new or empty directory, each file readable
by its owner alone). Each message names the sealed
entry it came from, by its seq and the digest of the checkpoint that covers
it, so the message can be traced back to a log that `verify` has checked. An
entry with no DICOM message (a webhook test, a monitor watch, a scrub request
and the like) is counted by method in the summary, never dropped without a
word. The default, `--format jsonl`, is unchanged. A message holds the
archive's identifiers only: the patient and study labels (the study's archived
Study Instance UID when the key that exports may read it), the key's id and
the name of its holder, a DICOM caller's AE titles, the network address. It
never holds an original identifier, a secret, a path of a disk or a value of a
query. The interactive program's Audit export screen offers the same format.

## Make a tenant that receives

The installation says where data and receivers may be; the tenant then uses them
(the same steps, as API calls, are in
[Receiving through the API](../api/reception-walkthrough.md)).

```sh
nopacs tenant create lab1
nopacs setting set storage.directory-roots fast=/srv/archive
nopacs setting set receiver.ports 11112 --tenant lab1
nopacs setting set receiver.allow-as-received true --tenant lab1   # test data only, see below
nopacs storage create lab1 main --type dir --root fast --path main
nopacs storage test lab1 main
nopacs receiver create lab1 scanner1 --storage main --port 11112 --aet NOPACS \
    --allow-aet-from PRISMA1@10.20.0.0/24 --enabled
```

A tenant on Postgres is made with `--db-env VAR` or `--db-file PATH`. An S3
storage is added with `--type s3` and an endpoint the setting
`storage.s3-endpoints` lists. A receiver admits only callers it lists; open to
everyone is something you write down (`--any-caller`). Several receivers of a
tenant can listen on one port, told apart by their AE titles, so one allotted port
and one firewall rule can be enough
([several receivers on one port](../use/receiving.md#several-receivers-on-one-port)).
A STOW-RS receiver
(`--type stow --allow-key ID`) takes HTTP requests from the keys it lists.

The program lists the tenant's receivers with their health (choose receivers on the
tenant's screen and press enter).

![A tenant's receivers in the program: name, port, AE title, storage and health, with the selected receiver's card](../images/screens/receivers.svg)

The receivers: on a tenant's screen, choose receivers and press enter.

From here: send a study ([a reception, end to end](../use/receiving.md)), look at what
was archived with `nopacs catalog patients lab1` and `nopacs dataset download`
([reading the archive](../use/reading.md)), and follow a tenant with the interactive
program (`nopacs`).

## Send to another archive

A tenant sends what it holds to a PACS or a DICOMweb service through a sender,
to a destination the installation lists ([Sending](../use/sending.md) has the steps):

```sh
nopacs setting set sender.destinations "pacs.lab.example ports=104"
nopacs sender create lab1 pacs --type dimse --host pacs.lab.example --port 104 \
    --called-aet ORTHANC --calling-aet NOPACS --enabled
nopacs sender test lab1 pacs
nopacs job create lab1 --sender pacs pat-0017 --wait
nopacs tenant status lab1
```

- **TLS files.** A sender's CA file, client certificate and key are named by
  file name only, and read from `<data-dir>/tls/<tenant>/`, the directory a
  receiver's TLS files are in, so a remote admin cannot point TLS at files
  nobody placed there. Put them there (readable by the server's user only)
  before naming them with `--tls-ca-file`, `--tls-certificate-file` and
  `--tls-private-key-file`.
- **A stop gives the work back.** At a stop signal each sender finishes the
  instance it is sending, records what the peer answered, and gives its unit
  back without spending an attempt; the next start takes it up from there,
  sending again at most one batch (64 instances) per unit. The senders are
  stopped with the receivers and the pipelines, before the API's requests are
  drained, within their own bound of 90 seconds: `--drain` bounds only the
  API's requests in flight, not the sends. A second signal exits at once, and
  a unit cut short is taken up again once its lease runs out.
- **Where to look.** `nopacs tenant status lab1` shows each sender's health and
  the jobs in progress; `nopacs tenant watch lab1 --type job-step --type sender-health`
  follows them as they change.

## What next

- Choose what each receiver does with what it receives, and make a profile:
  [de-identification](../concepts/deidentification.md) and
  [profiles](../use/profiles.md).
- Send each study to a storage by where it comes from:
  [routing](../use/routing.md).
- Import a directory of files that already exist: [importing](../use/importing.md).
- Back the installation up, and move a tenant: [backup](backup.md).
- When something does not work: [troubleshooting](troubleshooting.md).

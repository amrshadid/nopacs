# Is the server up

<!-- description: Check a nopacs server step by step: does it answer, does it take your key, is the archive healthy, and what is it doing. -->

[Documentation index](../README.md) · [Running nopacs](running.md) · [Troubleshooting](troubleshooting.md) · [Install](../start/install.md)

This page is for an operator who needs to know whether a nopacs server is up.
Four questions come one after another, and each has its own answer: does the
server answer at all, does it take my key, is the archive it serves healthy, and
what is it doing. This page asks them in that order. Every command below was run
against a real server started for this page (an installation made with
`nopacs-server init`, listening on `127.0.0.1:18443` with a self-signed
certificate, and on its local socket); the output is what it printed, with the
temporary directory it ran in shown as `/srv/demo`.

## What the health service says

The server serves the standard gRPC health service, `grpc.health.v1.Health`, as
the load balancers, orchestrators and monitoring tools of every ecosystem know
it. It answers one thing about the whole process:

| Answer | Meaning |
|---|---|
| `SERVING` | The server runs and takes requests. |
| `NOT_SERVING` | The server runs and takes none: a stop signal came and it is draining its requests. |
| No answer | Nothing listens, the network or its TLS failed, or this is not the server. A stopped server is this, not `NOT_SERVING`: its listeners close at the start of a stop, so a new connection is refused. |

What it does **not** say: that a tenant's database answers, that a storage has
room, that a receiver listens, or that a key works. It is `SERVING` as long as
the process can answer. For the archive, ask `nopacs tenant status`
([below](#is-the-archive-healthy)).

It needs **no key**, and it reveals only that one word: no version, no tenant,
no count. A request to it is not audited. A caller that sends a key anyway is
not refused, and the program's own clients never send one to it. Asked for a
service name it does not know it answers not found; the empty name is the whole
server.

## Ask it with the command line

`nopacs health` asks the health service and nothing else. It reads no key (not
`--key-file`, not `NOPACS_KEY`, not a context's key file) and presents no TLS
client certificate, so it works where no credential is held, and sends none to a
server not yet known to be the right one. The server is named as for any
command: `--data-dir` (the local socket), `--server`, `--context`,
`NOPACS_DATA_DIR` or `NOPACS_SERVER`; `--ca-file` names the authority of a
private certificate. It prints `serving` or `not serving`, and the exit code is
what a probe reads:

| Exit | Meaning |
|---|---|
| 0 | The server is serving. |
| 1 | The server answered `NOT_SERVING` (it prints `not serving`). |
| 2 | Wrong usage, such as naming no server. |
| 4 | The service named with `--service` is not one the server knows. |
| 5 | The server's certificate is not one the command trusts (give `--ca-file`). |
| 9 | Nothing answered: no socket, a refused connection, or not a nopacs server. One line on standard error says why. |

```sh
$ nopacs health --data-dir /srv/demo/data
serving
$ echo $?
0
$ nopacs health --server https://127.0.0.1:18443 --ca-file /srv/demo/cert.pem
serving
$ nopacs health --server https://127.0.0.1:18443 --ca-file /srv/demo/cert.pem --json
{
  "schemaVersion": 2,
  "status": "serving",
  "serving": true,
  "target": "https://127.0.0.1:18443"
}
```

Run with a key exported (`NOPACS_KEY=... nopacs health ...`) it answers the same
and the server sees no key. A certificate the program does not trust, the
service name the server does not know, and the server once it was stopped:

```sh
$ nopacs health --server https://127.0.0.1:18443
nopacs: health check: refusing to connect to https://127.0.0.1:18443: its certificate is not trusted by this system (signed by an unknown authority)
$ echo $?
5
$ nopacs health --data-dir /srv/demo/data --service nopacs.v1.Nope
nopacs: health check: unknown service nopacs.v1.Nope (request id lc6vy34eoxryhz2v)
$ echo $?
4
$ nopacs health --data-dir /srv/demo/data
nopacs: health check: cannot reach the server at /srv/demo/data/run/nopacs.sock: connect: no such file or directory
$ echo $?
9
$ nopacs health --server https://127.0.0.1:18443 --ca-file /srv/demo/cert.pem
nopacs: health check: cannot reach the server at https://127.0.0.1:18443: connect: connection refused
$ echo $?
9
```

The `not serving` line was not seen from the real server: it lasts only while
the server drains, and its listeners close at the start of a stop. The command's
tests (a server answering `NOT_SERVING`) show it, with exit 1.

## Ask it with curl

Over the network the Connect protocol takes a JSON body, so curl is enough
(`--cacert` for a certificate from a private authority):

```sh
$ curl -sS --cacert /srv/demo/cert.pem -X POST \
    -H 'Content-Type: application/json' -d '{}' \
    https://127.0.0.1:18443/grpc.health.v1.Health/Check
{"status":"SERVING"}
```

With `-w '%{http_code}'` the status is HTTP 200 when the server answers. A
service name the server does not know is 404:

```sh
$ curl -sS -w '\n%{http_code}\n' --cacert /srv/demo/cert.pem -X POST \
    -H 'Content-Type: application/json' -d '{"service":"nopacs.v1.Nope"}' \
    https://127.0.0.1:18443/grpc.health.v1.Health/Check
{"code":"not_found","message":"unknown service nopacs.v1.Nope","details":[{"type":"google.rpc.ErrorInfo","value":"CglOT1RfRk9VTkQSBm5vcGFjcw","debug":{"reason":"NOT_FOUND","domain":"nopacs"}}]}
404
```

On the server's own machine, the local socket takes the same call. The socket
speaks HTTP/2 without TLS, so curl needs `--http2-prior-knowledge`:

```sh
$ curl -sS --http2-prior-knowledge --unix-socket /srv/demo/data/run/nopacs.sock \
    -X POST -H 'Content-Type: application/json' -d '{}' \
    http://localhost/grpc.health.v1.Health/Check
{"status":"SERVING"}
```

Only the health service is open: the same request to anything else on the
network, `/metrics` for one, is refused without a key.

```sh
$ curl -sS -w '\n%{http_code}\n' --cacert /srv/demo/cert.pem https://127.0.0.1:18443/metrics
{"code":"unauthenticated","message":"the request carries no valid key","details":[{"type":"google.rpc.ErrorInfo","value":"Cg9VTkFVVEhFTlRJQ0FURUQSBm5vcGFjcw"}]}
401
```

## Ask it with a gRPC client

The server speaks gRPC as well as Connect, so any gRPC health client works. The
two clients of this repository have a call for it. Each can be made without a
key, in which case it can ask the health service and nothing else; the call
sends no key even when the client holds one, and returns whether the server
serves:

```python
with nopacs.Client("127.0.0.1:18443", root_certificates=ca) as client:
    client.health()          # True, False, or nopacs.Error when there is no answer
```

```ts
const nopacs = createNopacsClient({ baseUrl });
await nopacs.health();       // true, false, or a NopacsError when there is no answer
```

The Python example `clients/python/examples/health.py` and the TypeScript
`clients/typescript/examples/health.ts` make it a command. Run against the
server, and again after it was stopped:

```sh
$ NOPACS_SERVER=https://127.0.0.1:18443 NOPACS_CA_FILE=/srv/demo/cert.pem python3 health.py
serving
$ NOPACS_SERVER=https://127.0.0.1:18443 NOPACS_CA_FILE=/srv/demo/cert.pem python3 health.py
no answer from 127.0.0.1:18443: failed to connect to all addresses; last error: UNKNOWN: ipv4:127.0.0.1:18443: Failed to connect to remote host: Connection refused
```

The first exits 0, the second 2 (1 would be `NOT_SERVING`).

A bare gRPC call of the standard's method over TLS, made with `grpcio` and no
nopacs code, answers the two bytes of `HealthCheckResponse{status: SERVING}`:

```sh
$ python3 -c '
import grpc
ch = grpc.secure_channel("127.0.0.1:18443", grpc.ssl_channel_credentials(open("/srv/demo/cert.pem","rb").read()))
print(ch.unary_unary("/grpc.health.v1.Health/Check", request_serializer=lambda s: s, response_deserializer=lambda b: b)(b"", timeout=5))'
b'\x08\x01'
```

**`grpc_health_probe`** is the usual command for a monitor or a container. It
was not installed on the machine this page was written on, so this line was
**not run**; the flags are the tool's own for a TLS server:

```sh
grpc_health_probe -addr=archive.example.org:8443 -tls -tls-ca-cert=ca.pem
```

It exits 0 when the server is `SERVING` and non-zero otherwise.

## In Kubernetes and in a container

The native gRPC probe of Kubernetes (`grpc:` in a probe) makes an unencrypted
call, and the network listener of nopacs speaks TLS (plain HTTP only on a
loopback address), so that probe cannot reach it. Use an `exec` probe that asks
the server on its local socket from inside the container, with the program the
image already holds. `nopacs health` needs no key and no network, and it asks
only the health service, so it is lighter than a call that needs a key:

```yaml
livenessProbe:
  exec:
    command: ["nopacs", "health", "--data-dir", "/var/lib/nopacs"]
  periodSeconds: 30
  timeoutSeconds: 10
readinessProbe:
  exec:
    command: ["nopacs", "health", "--data-dir", "/var/lib/nopacs"]
  periodSeconds: 10
  timeoutSeconds: 10
```

This probe was **not run** in a cluster. The image's `HEALTHCHECK`, which is the
same command ([Running nopacs in a container](containerization.md)), was run in a
container: `docker ps` showed `(healthy)` once the server was up. The command
itself was run against a real server, on its local socket and over TLS, with the
outputs shown [above](#ask-it-with-the-command-line). A server that is draining
answers `not serving` with exit 1, so the probe fails as it should.

## Does the server take my key

`nopacs whoami` asks who the server takes the caller to be. Over the network it
needs a key; on the local socket it needs none and reports the local operator:

```sh
$ nopacs whoami --data-dir /srv/demo/data
Caller: local operator (user 502)
Access: admin on the installation and on every tenant
Server: v0.0.0-20261129111549-005f3ef85fcf+dirty (commit 005f3ef85fcf-dirty)

$ nopacs whoami --server https://127.0.0.1:18443 --ca-file /srv/demo/cert.pem --key-file /srv/demo/ops.key
Caller:  key W2VGuvJB3GPF (operations)
Expires: 2027-02-27 14:54:29 +02:00
Server:  v0.0.0-20261129111549-005f3ef85fcf+dirty (commit 005f3ef85fcf-dirty)

SCOPE         ROLE
installation  admin
```

When you keep several [contexts](../use/command-line.md#contexts), `nopacs
context list --check` asks every context's server both questions, the health
service first and without the key, then `whoami`, and shows one state each. Here
`prod` works, `old-laptop` holds a key that was revoked, and `backup-site` is an
address nothing listens on:

```sh
$ nopacs context list --check
   NAME         SERVER                   STATUS                                                                             KEY                        EXPIRES                    GRANTS              VERSION
   backup-site  https://127.0.0.1:1      down: cannot reach the server at https://127.0.0.1:1: connect: connection refused  -                          -                          -                   -
   old-laptop   https://127.0.0.1:18443  key refused: the request carries no valid key                                      -                          -                          -                   -
*  prod         https://127.0.0.1:18443  up                                                                                 W2VGuvJB3GPF (operations)  2027-02-27T14:54:29+02:00  installation admin  v0.0.0-20261129111549-005f3ef85fcf+dirty
nopacs: context list --check: 2 of 3 contexts are not up
$ echo $?
1
```

| State | What it means | What to do |
|---|---|---|
| `up` | The server serves and took the key. | Nothing. |
| `not serving` | The health service answered `NOT_SERVING`: a stop signal came and the server is draining. No key was sent to it. | Wait a moment, then check again; it is rarely seen, because the listeners close at once. |
| `down: <reason>` | No answer to the health service: nothing listens, the connection or its certificate failed, the address is not a nopacs server (`the server has no health service`), or something in front of it refused the call (`the server refused the health call: ...`). | Is the server running (`systemctl status nopacs`)? Is the address right? Is `--ca-file` the authority that made the certificate? |
| `key refused: <reason>` | The server serves and did not take the key: unknown, expired, revoked, or used from a network it is not limited to; or the key file or the TLS client certificate file cannot be read, or the key file is not private. The health call carries no client certificate (the server asks for one on a connection but requires none), so an unreadable certificate file shows here, after the server was found serving. | Make a new key and `nopacs context add --replace`, or fix the file the reason names. |

Both questions share one deadline, 5 seconds for a context (`--timeout` changes
it), so a server that does not answer costs five seconds, not ten. The command
exits 1 when any context is not `up`. With `--json` each context
carries `state` (`up`, `not_serving`, `down`, `key_refused`) beside its other
fields. The interactive program's contexts screen shows the same states (on the home screen, choose contexts and press enter).

When the server is stopped, every context that pointed at it says so:

```sh
$ nopacs whoami --data-dir /srv/demo/data
nopacs: whoami: cannot reach the server at /srv/demo/data/run/nopacs.sock: connect: no such file or directory
```

## Is the archive healthy

The health service says the process answers. `nopacs tenant status <tenant>`
says how the tenant's part of the archive stands, in one call: whether its
database answers, what the catalog holds, the receptions and jobs in progress,
each receiver with its health, each storage with its space, and each sender.
It needs the reader role on the tenant.

```sh
$ nopacs tenant status lab1 --data-dir /srv/demo/data
Tenant:      lab1
Database:    ready since 2026-11-29 14:54:29 +02:00
Catalog:     0 patients, 0 studies, 0 series, 0 instances
Receptions:  none in progress
Jobs:        none in progress
Quarantined: 0 files, 0 B
Incoming:    0 B
Quota:       0 B of no bound, 0 instances of no bound (under)

RECEIVER  HEALTH  CALLERS
scanner1  up      listed

STORAGE  USED  FREE       CAPACITY  NEARLY FULL
main     0 B   252.4 GiB  -         no

no sender
```

A tenant whose database does not answer shows that line instead of counts, while
the receivers and senders, which the server holds in memory, are still shown.
`nopacs tenant watch <tenant>` follows the changes as they happen
([Running nopacs](running.md#make-a-tenant-that-receives)).

## What it is doing

`GET /metrics` is the server's counters in the Prometheus text format
([metrics](../reference/metrics.md)). On the local socket it needs no key and a
scrape writes no audit entry; on the network it needs a key with a grant on the
installation. Two lines worth reading first, requests in flight and tenants by
state, and the request counter's help (`nopacs_requests_in_flight` is 1 because
this request is itself one):

```sh
$ curl -sS --http2-prior-knowledge --unix-socket /srv/demo/data/run/nopacs.sock http://localhost/metrics \
    | grep -E '^(nopacs_tenants|nopacs_requests_in_flight|# HELP nopacs_requests_total)'
# HELP nopacs_requests_total Requests answered, by method and API code.
nopacs_requests_in_flight 1
nopacs_tenants{state="ready"} 1
```

## When it does not answer

- **`connection refused`, or no socket.** The server is not running, or runs on
  another data directory or address. Look at its log (`journalctl -u nopacs`,
  `docker logs`); a server that failed to start says why on its first lines.
- **A certificate is refused.** Give the client the authority that made it
  (`--ca-file`, `-tls-ca-cert`, `--cacert`), and use the name or address the
  certificate was made for.
- **`NOT_SERVING` for long.** The server was told to stop and is draining its
  requests (`--drain`, 15 seconds by default). Give it the time; the stop is
  bounded.
- **Serving, but a command is refused.** That is the key, not the server:
  [troubleshooting](troubleshooting.md#refused-exit-3).
- **Serving, but data does not arrive.** Ask the tenant:
  `nopacs tenant status`, then [a reception, end to end](../use/receiving.md).

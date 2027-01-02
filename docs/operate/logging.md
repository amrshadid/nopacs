# Where the server's log goes

<!-- description: Where nopacs-server writes its log: standard error, a rotated owner-only file, or syslog over TLS. Flags, variables, bounds and failures. -->

[Documentation index](../README.md) · [Running nopacs](running.md) · [Is the server up](health.md) · [Troubleshooting](troubleshooting.md) · [Environment variables](../reference/environment.md)

`nopacs-server serve` writes an operational log: what the server itself did and
why something failed (a storage that timed out, a receiver that paused, a
certificate that did not load). It is not the audit log, which records who did
what and lives in the database; the audit log is never sent to a log
destination. Each line is one JSON object (or `key=value` text with
`--log-format text`) and carries identifiers of the archive, never a patient's
name or an original identifier. The DICOM library's own warnings join the
same log, under one message with the library's words in the field
`library_text` ([the log's reference](../reference/log.md)). A line a part
of the server writes through Go's default structured logger joins it too, with
its own message and fields.

By default the log goes to **standard error**, as before: a container runtime
or a service manager collects it there. Two more destinations need no helper
program, so a server started by a person on their own computer can keep its log
without Docker or systemd. Any of the three can be used together.

| Destination | What it is |
|---|---|
| `stderr` | Standard error, written at once. The default, and the last record when everything else fails. |
| `file` | A file the server writes and rotates itself, readable only by its owner. |
| `syslog` | A syslog server, over TLS (default), TCP or UDP. |

## Choose the destinations

`--log-output` takes a comma list. On your own computer, keep the log in a file
and see it at the terminal too:

```
nopacs-server serve --data-dir ~/nopacs --log-output stderr,file
```

Only to a file, so nothing is printed:

```
nopacs-server serve --data-dir ~/nopacs --log-output file
```

Every `--log-*` flag has a variable of the same name in capitals
(`--log-file-max-size` is `NOPACS_LOG_FILE_MAX_SIZE`); a flag given on the
command line wins over its variable. The variables are listed in
[Environment variables](../reference/environment.md). A wrong value, or a
setting for a destination that `--log-output` does not name (for example
`--log-file` without `file`), stops the start with the reason.

| Flag | Default | Meaning |
|---|---|---|
| `--log-output` | `stderr` | The destinations: `stderr`, `file`, `syslog`, separated by commas. |
| `--log-format` | `json` | `json` or `text`. |
| `--log-level` | `info` | `debug`, `info`, `warn` or `error`. |
| `--log-file` | `<data-dir>/logs/nopacs-server.log` | The log file. |
| `--log-file-max-size` | `64` | The size in MiB at which the file is rotated. |
| `--log-file-keep` | `8` | How many rotated files are kept. |
| `--log-syslog-address` | none | `HOST:PORT` of the syslog server; required with `syslog`. |
| `--log-syslog-transport` | `tls` | `tls`, `tcp` or `udp`. |
| `--log-syslog-ca` | system roots | The PEM file of the authorities that signed the server's certificate. |
| `--log-syslog-facility` | `local0` | The facility of every message, such as `daemon`, `authpriv` or `local0` to `local7`. |

Each request the server answers is a line, `request`, at `info`. A read a screen
repeats on a timer ([Repeated reads](../concepts/security.md#audit-and-sealing)) has its line at
`info` the first time and at `debug` while the audit log only counts it; one that is
refused or fails, or that takes a second or more, is never written at `debug`.

## The log file

The folder is made with mode `0700` and the file with mode `0600`, so only the
user that runs the server reads it. A server whose log file already exists with
a mode that lets others read it **does not start**; the message gives the
command that fixes it:

```
nopacs-server: serve: the log cannot be opened: the log file /srv/logs/nopacs-server.log can be read by other users (mode 0644); restrict it first with: chmod 600 /srv/logs/nopacs-server.log
```

A link or a device in place of the file is refused too, and so is a folder
that group or others can write or that another user owns (the message gives
the `chmod 700` or `chown` that fixes it), and a rotated file that others can
read. The file is opened without following a link and checked again after
every rotation, so a file another user plants in the folder is never written
to; the line is counted as dropped. When the next line
would take the file past `--log-file-max-size`, the file is renamed `.1`, the
earlier `.1` becomes `.2`, and so on; the file after the last of
`--log-file-keep` is removed. Rotated files keep mode `0600`. A restart appends
to the file that is there. Give each server its own file: two servers that
share one would rotate it under each other. To keep nothing but the current file, give
`--log-file-keep 0`.

Here is the folder after two runs of a server that started with a nearly full
file (`--log-file-max-size 1 --log-file-keep 2`); each run rotated it once:

```
drwx------  5 nopacs     nopacs      160 Dec 12 18:50 logs
-rw-------  1 nopacs     nopacs      854 Dec 12 18:50 nopacs-server.log
-rw-------  1 nopacs     nopacs  1048376 Dec 12 18:50 nopacs-server.log.1
-rw-------  1 nopacs     nopacs  1048376 Dec 12 18:49 nopacs-server.log.2
```

## Syslog

With `syslog` each line is sent as one message of RFC 5424:
`<PRI>1 TIMESTAMP HOSTNAME nopacs-server PROCID - - MSG`, where `MSG` is the
JSON line. The priority is the facility times 8 plus a severity from the level:
`debug` 7, `info` 6, `warn` 4, `error` 3. Over TLS and TCP each message is
preceded by its length in octets and a space (RFC 5425 4.3, RFC 6587 3.4.1), so
a message that holds a line feed stays whole; over UDP each message is one
datagram (RFC 5426), cut to 8192 octets when it is longer (RFC 5426 3.2), so
one long line does not stop the others. Over TCP and TLS the server notices a
collector that closed the connection before it writes the next line, and
connects again, so no line is lost to a closed connection. The default port is 6514 for TLS (RFC 5425 4.1) and 514
for TCP and UDP.

```
nopacs-server serve --data-dir /var/lib/nopacs --log-output stderr,syslog \
  --log-syslog-address logs.example.org --log-syslog-ca /etc/nopacs/log-ca.pem
```

A message as a collector received it:

```
<134>1 2026-12-12T16:49:58.532319Z host.example.org nopacs-server 18385 - - {"time":"2026-12-12T18:49:58.532319+02:00","level":"INFO","msg":"server: listening on the local socket", ...}
```

Over TLS the server checks the collector's certificate against
`--log-syslog-ca`, or the system's authorities when it is not given, and the
host name of the address must be one the certificate names. The server does not
present a certificate of its own. Use `tcp` or `udp` only on a network you
trust: they carry the log unprotected. A collector that is down when the server
starts does not stop the start; the server connects when it has a line to send
and, after a failure, waits one second before trying again, then two, doubling
to a minute.

## When a destination cannot keep up

The log never slows the server. The file and syslog destinations take lines
through a queue of at most 8192 lines or 8 MiB each. When the queue is full,
the disk is full, or the syslog server is unreachable, the line is dropped and
counted, never waited for. Standard error is written at once and is never
queued.

- `nopacs_log_lines_dropped_total{destination="file"}` and
  `{destination="syslog"}` on `/metrics` count the lines each destination
  dropped; one that is not in use stays at 0.
- The next line a destination takes after a loss is preceded by one line,
  `log: lines were dropped`, with `destination` and the number `dropped` since
  the last such line, so a reader of the file sees where it is incomplete.
- At a stop the server writes what the queues hold, for at most two seconds.
  What it could not write is said on standard error: `log: the log was not
  written whole at the stop (file: 3 lines were not written)`.

A stop by a second signal exits at once and does not flush the queues.

## Which destination for which way of running

| You run it | Use |
|---|---|
| In a container | The default, `stderr`: the runtime collects it. |
| As a service under a service manager | The default; the manager keeps it. Add `syslog` to send it to a collector too. |
| By hand on your own computer | `--log-output stderr,file`, or set `NOPACS_LOG_OUTPUT=stderr,file` in the shell that starts it. |
| For a security tool that reads syslog | Add `syslog` with TLS and the authority that signed the collector's certificate. |

The default is `stderr` for every way of running, because a program cannot tell
reliably whether a person or a supervisor started it.

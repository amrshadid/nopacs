# What to watch, and when to act

<!-- description: The signals of a nopacs archive with their thresholds: the command or metric for each, what the number means, and what to do when it is passed. -->

[Documentation index](../README.md) · [Is the server up](health.md) · [Daily checks](runbooks/07-daily-checks.md) · [Metrics](../reference/metrics.md) · [Settings](settings.md) · [Troubleshooting](troubleshooting.md)

For an administrator who sets up monitoring. nopacs sends no e-mail and calls
nobody: it warns in its status, its log, its events and its metrics, and
**something of yours must look**. Set up an alert for the first table. The second
can wait for the [daily checks](runbooks/07-daily-checks.md).

The thresholds marked "setting" are defaults you can change. The others are a
starting point, not a measured truth: change them when they ring for nothing.

## Alert on these

| Signal | Alert when | Look with | What to do |
|---|---|---|---|
| **The server answers** | `nopacs health` does not exit 0, twice in a row | `nopacs health` (1: it is stopping; 9: nobody answers) | Read the log's last lines, then [start it](health.md#when-it-does-not-answer) |
| **Every tenant is ready** | `nopacs_tenants` has a state other than `ready` above 0 for 5 minutes | `nopacs tenant list`, then `nopacs tenant show <tenant>` for the reason | `unreachable`: its database or network. `failed`: [a migration](upgrading.md#if-a-migration-fails). `fenced`: [another installation took its storage](backup.md#fenced) |
| **Receivers take files** | A receiver that should run is not `up` | `nopacs tenant status <tenant>` | Free the disk, the port or the certificate it names |
| **Free space** on the data directory and on each storage | Less than twice `storage.reserve` is free (setting: the larger of 10% and 10 GiB) | `df`, or your host's monitoring: there is no metric for it | Add space. **At the reserve, receivers turn senders away** |
| **The last good backup** | The newest file is older than 36 hours | The date of the file, where you copy it | Run it by hand and read the error ([backup](runbooks/08-back-up-and-restore.md)) |
| **A damaged or missing file** | Any finding | `nopacs job findings <tenant>` | [Repair from a replica](replicas.md), or send the file again. Look at the disk |
| **Audit entries lost** | `nopacs_audit_entries_dropped_records_total`, `_dropped_refusals_total`, `_dropped_writes_total` or `nopacs_audit_entries_failed_total` grows | `/metrics` | The database of the log is too slow or away. Find which, and note the time: entries of that time are missing |
| **The audit log is not sealed** | `nopacs_audit_unsealed_oldest_age_seconds` above 1200 (two times `audit.seal-interval`, 10 minutes), or any `nopacs_audit_seal_failures_*_total` grows | `nopacs audit verify` | Read what it names. `NOT intact` is a security event: keep everything as it is and call the person responsible |
| **A certificate ends** | Less than 14 days left | `openssl x509 -enddate -noout -in cert.pem` | [Renew it](running.md#get-a-tls-certificate) in the same file: no restart. Receivers and senders have their own files |

## Look at these each day

| Signal | Act when | Look with | What to do |
|---|---|---|---|
| **Quarantine grows** | `nopacs_quarantine_oldest_seconds` above 2592000 (30 days, setting `quarantine.warn-age`), or more files than a person decides in a day | `nopacs quarantine list <tenant> --state held` | One reason many times is a rule to change, not many files to release. These are [originals](../concepts/originals.md) |
| **A reception that does not end** | `failed`, or in progress for hours | `nopacs reception list <tenant> --step failed` | Remove the cause, then `nopacs reception retry` |
| **A send job with failures** | Any | `nopacs job list <tenant>`, `nopacs job failures <tenant> <id>` | The other side's answer is there. Then `nopacs job retry` |
| **A quota** | `nopacs_quota_state` is 1 (past `quota.warn`, 90%); at 2 receivers refuse files | `nopacs tenant status <tenant>` | Raise `quota.bytes`, or dispose of data |
| **A replica is behind** | `nopacs_replica_lag_seconds` above 3600 (setting `replica.lag-alert`) | `nopacs replica list <tenant>` | [What slows a replica](replicas.md) |
| **Scrubs do not keep up** | `nopacs_scrub_overdue_objects` above 0 for longer than one scrub takes | `nopacs storage status <tenant>` | Raise `scrub.rate` or `scrub.interval` ([the arithmetic](scrub-coverage.md#the-arithmetic)) |
| **Log lines lost** | `nopacs_log_lines_dropped_total` grows | `/metrics` | The log server is slow or away ([logging](logging.md)) |
| **Keys that end soon** | Within 7 days (setting `key.expiry-warning`) | `nopacs tenant status <tenant>`, `nopacs key list` | `nopacs key extend`, or let it end |
| **Refused requests** | `nopacs_requests_total` with code `unauthenticated` or `permission_denied` rises far above its usual | `nopacs audit list --outcome refused --since 24h` | One address, many keys: somebody tries. One key: a program with an old key |

## Read the metrics

`/metrics` is in the Prometheus text format. On the server's machine, as the
server's user, it needs no key:

```sh
curl -sS --http2-prior-knowledge --unix-socket /var/lib/nopacs/run/nopacs.sock http://localhost/metrics
```

Over the network it needs a key with a role on the installation. Make a key only
for this, with the reader role:

```sh
nopacs key create --holder "monitoring" --installation-role reader --out monitoring.key
```

```yaml
# prometheus.yml
scrape_configs:
  - job_name: nopacs
    scheme: https
    authorization:
      credentials_file: /etc/prometheus/nopacs.key
    tls_config:
      ca_file: /etc/prometheus/nopacs-ca.pem
    static_configs:
      - targets: ["archive.example.org:8443"]
```

Three alert rules to begin with:

```yaml
groups:
  - name: nopacs
    rules:
      - alert: NopacsDown
        expr: up{job="nopacs"} == 0
        for: 2m
      - alert: NopacsTenantNotReady
        expr: sum by (state) (nopacs_tenants{state!="ready"}) > 0
        for: 5m
      - alert: NopacsAuditLogNotSealed
        expr: nopacs_audit_unsealed_oldest_age_seconds > 1200
        for: 5m
```

These two files were written from the metrics' names and not loaded into a
Prometheus server. A counter starts again at 0 when the server restarts: use
`increase()`, not the value.

## Without a metrics server

A script on a timer is enough for a small site. Each of these exits with a status
other than 0 when something is wrong:

```sh
nopacs health
nopacs audit verify
find /var/backups/nopacs -name 'nopacs-*.backup' -mmin -2160 | grep -q .     # one younger than 36 hours
```

`nopacs tenant status` and `nopacs job findings` print what they find and exit
0: read them, or use `--json` and test the fields.

## What is not shown

- There is no metric for free space, for the age of the newest backup or for the
  days left of a certificate. Watch them from outside.
- Metrics by tenant carry the tenant's name. Do not name a tenant after a
  patient.
- `health` says the process answers. It does not say that a storage or a
  database does.

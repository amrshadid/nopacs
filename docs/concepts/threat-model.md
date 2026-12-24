# The threat model

<!-- description: What nopacs protects, from whom, at which boundaries, and for each STRIDE threat the control that answers it and the test that shows it. -->

[Documentation index](../README.md) · [The security model](security.md) · [Where original data is kept](originals.md) · [What proves each claim](../reference/evidence.md) · [AI assistants over MCP](../use/mcp.md)

This page is for whoever decides whether nopacs may hold their images, and for whoever
reviews it. It names what is worth protecting, who may want it, where a request crosses
from one party's hands to another's, and, for each threat, what nopacs does about it and
which test or proof shows that it does. The categories are STRIDE's: spoofing, tampering,
repudiation, information disclosure, denial of service and elevation of privilege. What is
not answered is said in [what this model leaves to the site](#what-this-model-leaves-to-the-site)
and in [what is weak](security.md#what-is-weak).

A link to a test opens its file in the source tree; the test's name says what it guards. A
`make` target is a proof against a tool that is not nopacs ([the gates](../develop/gates.md)).

## What is protected

| Asset | Where it is | Why it matters |
|---|---|---|
| The images and their values, above all what was **archived as received** (before de-identification) | the storages; the catalog in each tenant's database | a patient's identity and health |
| The labels, remapped UIDs and shifted dates of de-identified data | the catalog; the files | they are reversible by whoever holds the tenant's naming, UID and date secrets |
| The **installation key file** (`key`) | the data directory | it opens every secret below, and signs the audit checkpoints and the records on the storages |
| The secrets it seals: database addresses and passwords, storage, sender, node and webhook credentials, each tenant's naming, UID and date secrets | the master and tenant databases | each opens something outside nopacs, or reverses de-identification |
| API keys | held by people and programs; stored as SHA-256 digests | a key is what a request is judged by |
| The audit log | the master and each tenant's database, sealed by signed checkpoints | it is what an institution shows of who did what |
| The gateway's tokens for AI assistants, and its key file | the machine the gateway runs on | a token acts as the masked key it was issued for |

## Who acts

| Actor | Trusted with |
|---|---|
| The **local operator**: a user of the machine the server runs on, on its local socket | everything: holds the data directory, the key file and the databases |
| An **admin** key, of the installation or of a tenant | the configuration within its grant |
| A **reader** or **writer** key | the data of the tenants it is granted |
| A **masked key**, the kind an AI assistant or an outside service holds | de-identified data only: never a value archived as received, never an original identifier ([masked keys](security.md#keys-for-ai-agents-masked-keys)) |
| A **DIMSE caller**: a scanner, a PACS or a workstation, known by its AE title and address | what its receiver lists it for: to store, and only with a Query/Retrieve block, to read |
| A **study link**'s holder | one study, through one route, until the link ends ([links](../use/links.md)) |
| An outside **attacker** on the network | nothing |
| Whoever obtains a **copy**: of a backup, a database, the key file, a storage | nothing; each copy is sealed or must be kept apart |

## Trust boundaries

1. **The API** (Connect, gRPC and JSON over HTTPS): every request carries a key, checked on
   every request with no cache; the local socket is the one place without a key, and its
   caller is read from the kernel.
2. **DIMSE** (C-STORE, C-FIND, C-MOVE, C-GET, Storage Commitment, worklist, MPPS): a
   caller holds no key; a receiver admits only the AE titles and addresses it lists.
3. **DICOMweb** (STOW-RS, QIDO-RS, WADO-RS): the same keys as the API.
4. **MCP**: `nopacs mcp` on a person's computer, or its HTTPS gateway; the assistant's
   provider sees what the tools answer, so only a masked key is served
   ([what masking protects](../use/mcp.md#what-masking-protects-and-what-it-does-not)).
5. **The storages**: a directory or an S3 bucket the site also reaches; nopacs trusts no
   byte it reads back without its checksum.
6. **The databases**: SQLite in the data directory or Postgres on the network; whoever
   can write one can write what it holds, but not what is sealed in it.
7. **The key file**: whoever holds it and a copy of a database holds that copy's secrets.

## Spoofing

| Threat | Control | Shown by |
|---|---|---|
| A request with a guessed, revoked or expired key | each key's secret compared in constant time against its stored digest, its state read on every request; every failure answered alike | [check_test.go](../../internal/access/check_test.go) (`TestCheckTable`, `TestDeniedSamePath`), [authenticate_test.go](../../internal/access/authenticate_test.go) |
| A key used from where it should not be | a key's networks and client certificate rule; the installation's allowed and denied networks | [rules_test.go](../../internal/access/rules_test.go) (`TestKeyNetworks`, `TestKeyClientCert`) |
| A DIMSE caller pretending to be a listed device | a receiver admits only the AE titles and addresses it lists; TLS with client certificates where the device has one | [access_test.go](../../internal/receive/dimse/access_test.go) (`TestTheAccessPolicyNeverRefusesAListedCaller`, `TestTheAccessPolicyClosesWhatTheListenerMisses`), `make prove-reception` |
| A STOW-RS request under another receiver's key | each key is bound to the receivers it may store through | [stow_test.go](../../internal/api/stow_test.go) (`TestSTOWTakesOnlyTheKeysItLists`) |
| A process that claims the local operator | the local socket's caller is read from the kernel's peer credentials, never from the request | [peer_test.go](../../internal/server/peer_test.go) |
| A forged sign-in at the assistants' gateway | OAuth 2.1 with PKCE, redirect URIs the operator lists, an approval page that cannot be framed, tokens sealed under the gateway's own key | [gateway_test.go](../../internal/cli/mcpgate/gateway_test.go) (`TestTheWholeFlow`), [refusals_test.go](../../internal/cli/mcpgate/refusals_test.go) |

## Tampering

| Threat | Control | Shown by |
|---|---|---|
| A file changed on a storage | every file's SHA-256 is in the catalog, checked on every read and by scrubs; a damaged copy is never served as good | [readdamage_test.go](../../internal/checkedread/readdamage_test.go), `make prove-whole` |
| A path that leads out of a storage | every name used in a path is checked before it reaches a storage | [pathname_test.go](../../internal/core/pathname/pathname_test.go), [dir_test.go](../../internal/blob/dir/dir_test.go) (`TestOpenRefuses`) |
| An entry of the audit log changed, removed, or the log rolled back | a hash chain sealed by checkpoints signed with a key derived from the key file; each log keeps the other's last checkpoint | [forgery_test.go](../../internal/auditseal/forgery_test.go), `nopacs audit verify` ([checking the log](../operate/running.md#check-that-the-audit-log-was-not-changed)) |
| A storage taken over by another installation, or a copy of it written | owner records signed per storage, checked at every restore, import and reconcile | [trust_test.go](../../internal/backup/trust_test.go), [backup](../operate/backup.md#when---take-over-is-needed) |
| A received file whose de-identification failed reaching the archive | the check after de-identification fails closed: a removed value found again holds the file in quarantine | [check_test.go](../../internal/deid/check/check_test.go), `make prove-deid` |

## Repudiation

| Threat | Control | Shown by |
|---|---|---|
| A change nobody owns | a change and its audit entry are written in one transaction, with the key, the address and the request id | [audit_test.go](../../internal/access/audit_test.go), [the audit](security.md#audit-and-sealing) |
| A refusal or a read that leaves no trace | each is recorded in batches; under overload one is dropped and counted, never silently | `nopacs_audit_entries_dropped_*` in [the metrics](../reference/metrics.md) |
| An assistant's run that cannot be told apart in the log | the caller may name its run (`Nopacs-Client-Run`, `nopacs mcp --client-run`), shown by `nopacs audit list`. It is the caller's claim: it is never used to judge anything, and proves nothing of who made the request; the key does | [clientrun_test.go](../../internal/access/clientrun_test.go), [client_run_test.go](../../internal/servecmd/client_run_test.go) |
| An outside reviewer who will not read nopacs' own format | the log in DICOM's audit message format (PS3.15 A.5), checked against the standard's schema | `make check-audit-dicom` |

## Information disclosure

| Threat | Control | Shown by |
|---|---|---|
| A masked key, or the assistant behind it, reading an original value | refused before any byte: originals, identifying searches, destinations, bulk exports; a value archived as received is withheld from its answers, and so are the counts that would give it away | [masked_test.go](../../internal/access/masked_test.go), [search_withheld_test.go](../../internal/api/search_withheld_test.go), [monitor_masked_test.go](../../internal/api/monitor_masked_test.go), `make check-mcp` |
| A secret in a log, an error, an event or an answer | one type holds a plaintext secret and cannot be printed; every field of the contract is reviewed for secrets | [leak_test.go](../../internal/access/leak_test.go) (`TestNoSecretAnywhere`), [the command line's leak test](../../internal/leaktest/cli_test.go) |
| A copy of a database read | its secrets are sealed with AES-256-GCM under the key file, each bound to its row | [seal_test.go](../../internal/secret/seal_test.go), [secrets at rest](security.md#secrets-at-rest) |
| A key file read by someone | rotation seals every secret again under a new version; what it does not undo is written down | [rotate_test.go](../../internal/secret/rotate_test.go), [rotating the key file](../operate/key-rotation.md#what-a-rotation-does-not-do) |
| A webhook's credential sent where it was not given, or a webhook calling its server with none | a new URL must give the credential again; a webhook whose credential an import left out is held until it is given | [held_test.go](../../internal/webhook/held_test.go), [import](../operate/backup.md) |
| What the assistant's provider sees | only what a masked key reads, and the de-identification profile's own limits | [what masking protects](../use/mcp.md#what-masking-protects-and-what-it-does-not) |

## Denial of service

| Threat | Control | Shown by |
|---|---|---|
| Too many connections or requests | bounded connections per listener, a deadline on every request, a stall bound on every response | [connlimit_test.go](../../internal/server/connlimit_test.go), [hardening_test.go](../../internal/server/hardening_test.go) |
| A caller that keeps guessing keys | failures counted per address, then slowed and blocked | [rules_test.go](../../internal/access/rules_test.go), [networks and limits](security.md#networks-and-limits) |
| An upload that fills the memory or the disk | the parts of a request, their headers and sizes are bounded; a tenant's quota answers 507 | [limits_test.go](../../internal/receive/stow/limits_test.go), [quota_test.go](../../internal/receive/stow/quota_test.go) |
| A file built to make the parser or the check run long | every value read under a bound; a file that passes one is held, never passed | [bounds_test.go](../../internal/deid/check/bounds_test.go), the fuzz tests (`make fuzz`) |
| Junk sent to the gateway on the way to the archive | a bearer that is not a token or a key's form never reaches the archive; refusals are budgeted | [guard_test.go](../../internal/cli/mcpgate/guard_test.go) (`TestJunkBearersNeverReachTheArchive`, `TestRefusalBudget`) |

## Elevation of privilege

| Threat | Control | Shown by |
|---|---|---|
| A key acting outside its grant | roles per tenant, read on every request; a missing tenant answered as a missing grant | [check_test.go](../../internal/access/check_test.go) |
| A tenant admin granting more than it holds | what a tenant admin may grant is bounded by its own role and the tenant | [keygrants_test.go](../../internal/access/keygrants_test.go), [what a tenant admin may grant](security.md#what-a-tenant-admin-may-grant) |
| A masked key making an unmasked one, or loosening the mask | refused, and the refusal recorded | [masked_test.go](../../internal/access/masked_test.go) |
| A request path that skips the check | every route is in one table with its requirement; a route without one is refused | [front_test.go](../../internal/server/front_test.go), the contract's table (`go test ./internal/testkit/servertest`) |

## What this model leaves to the site

- **The machine and the local operator.** Whoever holds the server's account, or the key
  file with the databases, holds everything. Keep the key file apart from the backups.
- **The storage's own encryption.** nopacs does not encrypt image data: the disk or the S3
  server does ([encryption at rest](../operate/encryption-at-rest.md)).
- **The network in front of it.** TLS is the server's; a proxy in front must be exactly
  the one `access.trusted-proxies` names.
- **The devices that send.** A DIMSE caller is known by its AE title and address, which a
  device on the same network can copy unless TLS with client certificates is used.
- **De-identification's limits**, per kind of image ([its support](../reference/deidentification-support.md)).
- **The assistant's provider**, which sees what a masked key reads
  ([MCP](../use/mcp.md#what-masking-protects-and-what-it-does-not)).

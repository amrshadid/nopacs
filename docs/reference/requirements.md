# HIPAA and GDPR: technical requirements and features

<!-- description: Technical requirements of HIPAA and GDPR, the nopacs feature that helps you meet each, the command that checks it, and what stays with your site. -->

[Documentation index](../README.md) · [The security model](../concepts/security.md) · [De-identification by kind of image](deidentification-support.md) · [Where originals can be](../concepts/originals.md) · [Security policy](../../SECURITY.md)

For the person who prepares a site's risk analysis. Each table gives a technical
requirement, what nopacs has for it, and how to check that it works.

> **This is not legal advice, and no claim that a site meets a law.** Software
> cannot meet these laws by itself: contracts, training, physical security,
> your configuration and your decisions are part of it. Your privacy officer
> decides.

The commands that begin with `make` run from the source tree, on synthetic or
public files ([the gates](../develop/gates.md)). The others run on your own
installation.

## HIPAA Security Rule, technical safeguards (45 CFR 164.312)

| Requirement | What nopacs has | How to check it |
|---|---|---|
| Access control, 164.312(a)(1) | No request is served without a valid key, and a key sees only the tenants it has a grant on ([roles](../concepts/security.md#grants-and-roles)) | `make prove` calls every method without a key, and with wrong, expired and revoked ones. On your site: `nopacs key list` |
| Unique user identification, (a)(2)(i) | Each key has an id and the name of its holder. **You** must give each person their own key | `nopacs key list`; `nopacs audit list` shows the key of each request |
| Emergency access, (a)(2)(ii) | The local operator: the system user that runs the server needs no key on the server's own machine | `sudo -u nopacs nopacs whoami --data-dir /var/lib/nopacs` |
| Automatic logoff, (a)(2)(iii) | Keys expire (90 days unless you say otherwise) and can be revoked at once. There is no idle time-out: the workstation must lock itself | `nopacs key list` shows each expiry |
| Encryption at rest, (a)(2)(iv) | Secrets, backups and tenant exports are encrypted. **Images and databases are not**: use an encrypted disk or bucket ([encryption at rest](../operate/encryption-at-rest.md)) | `make check-seal`, `make check-backup-cipher`; `nopacs storage status <tenant>` shows what each storage says |
| Audit controls, 164.312(b) | Every request is logged; a change and its entry are written together. The log is sealed in signed steps, so a later change of it shows. Entries of reads can be dropped under heavy load, and are then counted ([audit](../concepts/security.md#audit-and-sealing)) | `nopacs audit verify`; `make prove` compares every request with the log |
| Integrity, 164.312(c)(1) and (c)(2) | Each file's SHA-256 is checked at every read, and again by the regular scrub | `nopacs job scrub <tenant> --wait`; `make prove-whole` damages files and looks at what is found |
| Authentication, 164.312(d) | A key is a random secret, stored only as its SHA-256; a key can be bound to networks and to a client certificate. A DICOM caller is known by its AE title, which anyone can write: add its address, or TLS with client certificates | `make prove`; [who a receiver admits](../use/receiving.md#who-a-receiver-admits) |
| Transmission security, 164.312(e)(1) | TLS for the API (without it the server listens only on the machine itself) and for each receiver and sender. Plain DICOM is possible, and then not encrypted | `make prove`; `nopacs receiver show <tenant> <name>` |

## HIPAA: de-identification, backup, retention

| Requirement | What nopacs has | How to check it |
|---|---|---|
| Removing identifiers, 164.514(b)(2) ("Safe Harbor") | The profiles of DICOM PS3.15 Annex E, applied on arrival and checked after. The two lists are not the same: **compare your profile with the 18 identifiers**, dates and places above all. Faces are removed only where you turn it on | `make prove-deid`, `make prove-kinds`, `make check-deface`; `nopacs profile try` on your own files; [limits by kind](deidentification-support.md) |
| Expert determination, 164.514(b)(1) | Nothing: it is a person's work. The record in each file names the profile and its options | `nopacs series show <tenant> <patient/study/series> --metadata` |
| Re-identification codes, 164.514(c) | Codes are keyed hashes or come from your own table. The key stays sealed on the server, and no command turns a code back | [finding a patient from an identifier](../use/profiles.md#find-a-patient-from-its-identifier-and-fill-lookup-tables) |
| Minimum necessary, 164.502(b) | Roles per tenant; one study for an outside person ([study links](../use/study-links.md)); masked keys for outside services | `make check-study-link`, `make check-mcp` |
| Contingency plan, 164.308(a)(7) | Encrypted backups, a restore that checks every object's size, a standby server started by hand | [The backup runbook](../operate/runbooks/08-back-up-and-restore.md); `make prove-restore-rehearsal`, `make check-standby` |
| Disposal, 164.310(d)(2)(i) | A delete with a reason, a grace period and a purge that records what each storage said it did. **Backups, disks you retire and copies already sent are yours to clear** | `make prove-whole`; `nopacs correction show` |
| Keeping records six years, 164.316(b)(2)(i) | The audit log is kept for ever unless you set `audit.retention`, and can be exported and checked without the server | `nopacs setting get audit.retention`; `make check-auditchain` |

## GDPR

| Requirement | What nopacs has | How to check it |
|---|---|---|
| Pseudonymisation, Articles 4(5) and 32(1)(a) | De-identification on arrival, with the keys sealed apart from the data. **Data that can be linked back is still personal data** | `make prove-deid` |
| Data minimisation, Article 5(1)(c), and by design and by default, Article 25 | A receiver accepts nobody until you list the callers. Keeping files as received must be allowed per tenant by an administrator of the installation | `nopacs setting get receiver.allow-as-received --tenant <tenant>` |
| Accuracy, Articles 5(1)(d) and 16 | Corrections that keep the reason and the earlier state for a time ([correcting](../use/correcting.md)) | `nopacs correction list <tenant>` |
| Storage limitation, Article 5(1)(e) | Retention rules say when data is due; a person disposes of it, unless the rule does it. Nothing ends the quarantine by itself | `nopacs retention due <tenant>`; `make test-interrupt` covers a disposal that is cut short |
| Right of access and to portability, Articles 15 and 20 | Find the person from the identifier your site holds; download the files as DICOM | `nopacs deid code`, `nopacs dataset download` |
| Right to erasure, Article 17 | Delete and purge on every copy the archive knows; a later arrival of the same data is held. Backups keep the records until you remove them | [The runbook](../operate/runbooks/10-identifier-found.md); `make prove-whole` |
| Records of processing, Article 30 | The audit log, and the profile version kept with each study. The record itself is a document your site writes | `nopacs audit export` |
| Security, Article 32(1)(b) to (d) | The safeguards above, the scrub, backups, and tests you can run again | [The daily checks](../operate/runbooks/07-daily-checks.md) |
| Telling of a breach, Articles 33 and 34 | The log says which key read which patient, study or series. A DICOMweb search names no object | `nopacs audit list --tenant <tenant> --object <patient>` |

## What stays with your site

- Encrypt the disks, the buckets and the Postgres server, and its connections.
- One key for each person, and a revoke on the day they leave.
- Agreements with everyone who receives data, the vendor of an AI assistant
  included.
- Decide what "de-identified" must mean for your data, and review samples.
- Keep the key file apart from the backups.
- Keep the audit log's public key and one digest outside the installation:
  without them, someone who holds everything can write a new log.

nopacs has no certification of any kind, and is not a cleared medical device.

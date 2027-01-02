# What nopacs claims, and what proves it

<!-- description: Each claim nopacs makes, the command that proves it against a tool that is not nopacs, when that command runs, and what nothing has proven yet. -->

[Documentation index](../README.md) · [DICOM Conformance Statement](../../CONFORMANCE.md) · [With other products](compatibility.md) · [Measured speeds](service-levels.md) · [HIPAA and GDPR](requirements.md) · [The gates](../develop/gates.md)

For people who decide whether to trust nopacs: a claim is worth what tests it.
Each row names a command you can run yourself from the source tree, with public
or synthetic files. [The gates](../develop/gates.md) say what each one does and
needs.

"When" has three values:

- **Change**: on GitHub, before or right after a change reaches `develop`.
- **Release**: on GitHub, all on one commit, in the workflow *Release proof*
  that runs on the pull request of a release. Its report lists every result.
- **By hand**: on a person's machine, when a change touches it. GitHub has no
  place for it, so nothing repeats it by itself.

## Receiving and keeping

| Claim | Proof | Judged by | When |
|---|---|---|---|
| A file the sender was told was received is not lost when the server is killed, at any step | `make prove-reception` | dcmtk, pynetdicom, pydicom, sqlite3 | Change |
| What is archived as received is the same file, byte for byte | `make prove-reception`, `make prove-import` | SHA-256, pydicom | Change; release |
| What cannot be archived is held with its reason, never dropped | `make prove-reception`, `make prove-deid` | dcmtk, sqlite3 | Change; release |
| A damaged, missing or extra file is found, and a damaged one is never served as good | `make prove-whole` | SHA-256, curl | Release |
| A delete, a new label or a replaced file leaves one true state, though the server is killed at any step of it | `make prove-interrupt`, `make test-interrupt` | curl, pydicom, sqlite3 | Release; change |
| A backup restores: every file and record the same, every key suspended | `make prove-restore-rehearsal`, `make prove-whole` | SHA-256, psql | Release |
| A second server takes over when the first host is lost, with no received file lost **if it can reach the incoming directory** | `make check-standby` | two Postgres servers, SHA-256 | Release |
| An installation of v0.1.0-rc.1 is upgraded in place | `make check-upgrade` | sqlite3, psql, SHA-256, pydicom | Release |

## Identity

| Claim | Proof | Judged by | When |
|---|---|---|---|
| De-identification removes what its profile names, and a file in which a removed value is found again is held | `make prove-deid`, `make check-deid` | pydicom, dcmtk, a search of the bytes | Release |
| The same for each kind of image, with [its limits](deidentification-support.md) | `make prove-kinds` | pydicom, highdicom, dcmtk, ffprobe | Release |
| Faces are removed from head MR and CT, and the brain is kept; **check a sample from each scanner** | `make check-deface` | an independent measure on public scans | By hand |
| A masked key never reads an original value | `make check-mcp`, and tests that plant identifiers and search every answer | an MCP client | Release; change |
| Stored secrets and backups are encrypted in a published form | `make check-seal`, `make check-backup-cipher` | Python's cryptography | Change; release |
| The audit log in DICOM's format follows the schema of PS3.15 | `make check-audit-dicom` | jing, xmllint | Release |
| A later change of the audit log shows | `make check-auditchain` | a verifier that shares no code with nopacs | Release |

## Serving

| Claim | Proof | Judged by | When |
|---|---|---|---|
| No request is served without a valid key that has the grant | `make prove` | curl, grpcurl, Python | Change |
| DICOMweb: search, retrieve, store | `make check-dicomweb`, `make check-stow`, `make check-search-dicomweb` | dicomweb-client, pydicom | Release |
| Query and retrieve, worklist, MPPS, storage commitment | `make check-qr`, `make check-worklist`, `make check-commitment` | dcmtk, pynetdicom | Release |
| It works beside dcmtk, pynetdicom, Orthanc and dcm4chee, with [the differences listed](compatibility.md) | `make check-compatibility` | those products, pydicom | Release |
| Conversion to another transfer syntax loses nothing | `make check-transcode` | pydicom, dcmtk | Release |
| What is sent on arrives whole, though the server is killed midway | `make prove-sending` | Orthanc, pydicom | Release |
| Packages, snapshots and download links hold the files they say | `make prove-downloads`, `make check-download-package`, `make check-links` | tar, unzip, bagit, curl | Release |
| Webhooks are signed by Standard Webhooks; FHIR notifications are valid | `make check-webhook-signature`, `make check-fhir` | the reference library, a FHIR validator | Release |
| Studies open in the OHIF viewer, and its study list finds a patient typed in any order | `make prove-viewer` | OHIF in a browser, pydicom | Release |

## Installing and using

| Claim | Proof | Judged by | When |
|---|---|---|---|
| The [runbooks](../README.md#runbooks) work as written | `make check-runbooks` | the output shown on each page | Release |
| The container and systemd pages work from a clean machine | `make check-install-container`, `make check-install-systemd` | dcmtk, pydicom | By hand |
| The Python and TypeScript clients work with the server of their version | `make client-python-test`, `make client-ts-test` | their own runtimes | Change |
| It runs on Linux, macOS and Windows | the tests on each, `make prove` on Linux | - | Change |
| No known vulnerability is reachable, and no license is outside the list | `make vuln`, `make check-licenses` | govulncheck | Change |

## Not proven

- **Days of steady work.** The longest runs last hours. No test has kept a
  server busy for days.
- **Speed at a site**: [what was measured and what was not](service-levels.md).
- **Real scanners.** The files are from many makers, but public: no test has
  connected a device.
- **Amazon S3 and network file systems.** The S3 tests use two other servers.
- **Use by hospitals.** There is no certification, and nopacs is not a cleared
  medical device.

If a claim elsewhere in the documentation has no row here and no test beside
it, [tell us](https://github.com/amrshadid/nopacs/issues).

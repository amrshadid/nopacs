# Security policy

<!-- description: How to report a security problem in nopacs privately, which versions get fixes, and what the project does with a report. -->

This page is for security researchers and for sites that run nopacs: it says how
to report a vulnerability and what happens next. nopacs is a medical imaging
archive and is not a cleared medical device; a site that uses it in clinical
care is responsible for its own validation. It is built to meet the technical measures of
HIPAA and GDPR (keys, grants, an audit log, de-identification, encryption of
secrets at rest), and it makes no legal claim of compliance: that stays with
the site that runs it.

## Report a vulnerability

Use GitHub's private vulnerability reporting. It is the one channel:

<https://github.com/amrshadid/nopacs/security/advisories/new>

The form is visible only to you and the maintainers and needs no email address
from either side. It is the same mechanism used to publish the advisory.

Never report a vulnerability in a public issue, a pull request, a discussion or
a comment: that tells everyone before there is a fix.

A good report says what you did, what you expected and what happened, the
version or commit, the database and storage drivers, and the smallest
steps that reproduce it.

**A report never carries real patient data.** No real patient file, identifier,
name or screenshot of one, in the text or in an attachment. Reproduce with
synthetic files or files from a public corpus (for example the test files that
ship with pydicom). If the only way to show a problem is real data, say so
without attaching it.

## In scope

- The server's boundary: the API, DICOMweb, the receivers and senders, the
  local socket, TLS, and anything that lets a caller without a key or a grant
  read or change data.
- Keys and grants: a key that works when it should not, a grant that reaches
  another tenant, a key shown or stored in the clear, a masked key that
  reaches identified data.
- De-identification that lets an identifier through: a value a profile
  removes that is still in an archived file, a log, an event or an answer.
- The receivers (DICOM and STOW-RS) and the senders: a caller a receiver does
  not list that gets in, a file archived that should have been quarantined.
- Path handling: an identifier or a name that escapes the storage's
  directory or bucket prefix.
- Secrets at rest: a storage credential, a database password or a
  de-identification secret readable without the installation key file.
- The audit log: a change or a read that leaves no entry, or an entry that can
  be altered without detection.

The threat model (assets, actors, trust boundaries, and each STRIDE threat
with its control and its test) is in
[docs/concepts/threat-model.md](docs/concepts/threat-model.md).

## Out of scope

- Problems that need a person who already holds an administrator key, or
  access to the machine, the key file or the data directory, to do what that
  access already allows.
- Missing hardening on a machine nopacs does not control: the operating
  system, the database server, the bucket's own policy, the network.
- Denial of service by a caller that holds a valid key and sends more than
  the machine can take, unless a small request makes the server stop.
- Vulnerabilities in a dependency that nopacs does not reach; report those to
  the dependency.
- Reports from automated scanners with no demonstrated effect, and findings
  about test data or the documentation's examples.
- A site's own configuration: a receiver opened to all callers by a person
  who wrote that down.

## Supported versions

A fix is made for the newest release, and for nothing older: a site that runs an
older release is asked to move to the newest, whose upgrade notes are in
[Upgrading](docs/operate/upgrading.md). The newest release is the stable
`v1.2.0`. The
`develop` branch always carries the newest fixes before they are released.

| Version | Gets security fixes |
|---|---|
| The newest release (`v1.2.0`) | Yes |
| The `develop` branch | Yes, first |
| The 1.1 line (`v1.1.x`) | A critical or high problem only, until 2027-06-30, as a patch of that line ([what gets fixes](docs/reference/support-policy.md#what-gets-fixes)) |
| The 1.0 line (`v1.0.x`) | A critical or high problem only, until 2027-06-29, as a patch of that line ([what gets fixes](docs/reference/support-policy.md#what-gets-fixes)) |
| Any older release | No: move to the newest |

When a newer stable release is out, the stable release before it still gets
fixes for a critical or high problem for six months after the newer one is
released, as a patch of its own line; this page names the line and the date.

## What happens after a report, and when

nopacs is maintained by a small team. The times below are targets that the
project aims to meet and states in public; they are not a contract, and a
report that needs more time is told so.

| Step | Target, counted from the report |
|---|---|
| We acknowledge the report | 3 working days |
| We say whether we accept it, and how we rate it (critical, high, medium or low), or ask you for more detail | 10 working days |
| A fix for a critical or high problem is on `develop` and released | 30 days |
| A fix for a medium or low problem is released | with a release within 90 days |
| We publish the security advisory, with the fix | when the fix is released |

After that:

1. We tell you before the advisory is public, and agree its date with you when
   you ask for one; a problem already used against people is published at once.
2. The advisory describes the problem, the releases it touches and the fix, and
   credits you if you want, under the name you give.
3. A report that is not accepted is answered with the reason.

Please keep the report private until the advisory is published. The release
notes and the changelog name a security fix only after the advisory is out.

## Check what you download

A release's program files and its container image carry a signed statement of
where they were built. Releases after `v0.1.0-rc.1` also carry a software bill
of materials for each program file. How to check them is in the notes of each release and in
[the install page](docs/start/install.md).

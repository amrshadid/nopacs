# Security policy

<!-- description: How to report a security problem in NoPACs privately, which versions get fixes, and what the project does with a report. -->

This page is for security researchers and for sites that run NoPACs: it says how
to report a vulnerability and what happens next. NoPACs is a medical imaging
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

## Out of scope

- Problems that need a person who already holds an administrator key, or
  access to the machine, the key file or the data directory, to do what that
  access already allows.
- Missing hardening on a machine NoPACs does not control: the operating
  system, the database server, the bucket's own policy, the network.
- Denial of service by a caller that holds a valid key and sends more than
  the machine can take, unless a small request makes the server stop.
- Vulnerabilities in a dependency that NoPACs does not reach; report those to
  the dependency.
- Reports from automated scanners with no demonstrated effect, and findings
  about test data or the documentation's examples.
- A site's own configuration: a receiver opened to all callers by a person
  who wrote that down.

## Supported versions

Until the first release, only the `develop` branch is supported. After it, the
latest release is.

## What happens after a report

All of this is best effort: NoPACs is maintained by a small team and we make
no promise of times.

1. We acknowledge the report.
2. We assess it and may ask you for more detail.
3. We fix it on `develop` and prepare a release.
4. We publish a security advisory that describes the problem and the fix.
5. We credit you in the advisory if you want, under the name you give.

Please keep the report private until the advisory is published.

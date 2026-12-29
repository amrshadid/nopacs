// SPDX-License-Identifier: Apache-2.0

// Package upload is a person's upload of DICOM files from their own
// machine to a tenant: the work the command ("nopacs upload") and the
// interactive program's upload flow share, with plain types and no
// printing, so the two front-ends show the same plan, send the same way
// and tell the same outcome.
//
// The way in is the tenant's STOW-RS service (PS3.18 10.5) through a
// receiver that lists the caller's key, not a method of its own: the
// reception pipeline, its checks, de-identification, quarantine, the
// handling of an instance received twice and the audit already serve such
// a receiver, so an upload is one more sender to it. go-dicom's DICOMweb
// client writes each request and reads its answer (PS3.18 10.5.3); this
// package neither parses nor writes DICOM itself.
//
// An upload has five steps, each a function here:
//
//   - Scan walks the paths (a .zip, .tar, .tar.gz or .tgz among them read
//     as an archive, never copied out) and reads each file's header only (the
//     reception pipeline's own header reader, internal/receive/header),
//     groups the files by Study Instance UID and lists each file it skips
//     with its reason. Nothing is sent.
//   - Receivers and Choose find the STOW-RS receiver that takes the key.
//   - Send sends each study in requests bounded by the receiver's request
//     bound and a part count, two at once, streamed from disk, waiting
//     out a 429 or 503 by its Retry-After (a 503 whose reason is a disk below
//     its free-space reserve ends the send at once: it does not clear by
//     itself) and sending a request again
//     after a lost connection: an identical instance received twice is a
//     duplicate the pipeline ignores, so a repeat is safe.
//   - Follow follows the receptions the upload made until each settles.
//   - Build puts the plan, the answers and the receptions into one Report.
//
// # What it must never do
//
// It must never read a patient's name or ID out of a file, nor put one in
// a plan, a progress event or a report; never send a local path to the
// server (paths stay on the person's screen and in the file they name);
// never hold a file whole in memory; and never trust a file to be well
// formed: every file is hostile input, read within a bound.
package upload

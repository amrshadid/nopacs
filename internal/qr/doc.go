// SPDX-License-Identifier: Apache-2.0

// Package qr answers the Query/Retrieve service of PS3.4 Annex C for one
// DIMSE receiver of a tenant: C-FIND over the tenant's catalog and search
// tables, and the plan and the sending of a C-MOVE or C-GET from the
// archived bytes. The receiver's listener (package receive/dimse) speaks
// the protocol through the DICOM library and hands each request here; this
// package decides what matches, what is sent, and what is recorded.
//
// # What it guarantees
//
//   - Closed apart from storing. A request from a caller the receiver's
//     Query/Retrieve block does not list is refused before anything is
//     read (Unable to process, with the Error Comment "not permitted").
//   - Hierarchical matching (PS3.4 C.4.1.3.1.1) unless the association agreed
//     otherwise, by the library's one reading of the hierarchy
//     (matching.CheckHierarchyWith): a key of a level below the one asked,
//     or a unique key above it given as a list or a wildcard, is refused
//     A900; a C-FIND without the unique key of a level above is refused
//     Unable to process with an Error Comment. A C-FIND key of a level
//     above, which viewers send, is matched against and answered from that
//     level (viewer.go). A retrieve's identifier is checked strictly.
//   - More only where agreed (PS3.4 C.5.1.1; agreed.go): a C-FIND whose
//     association agreed to relational queries holds keys of any level, one
//     agreed to combined date and time matching matches the two ranges as
//     one period, and one agreed to fuzzy matching matches names by their
//     beginnings. The search then narrows the rows by what it is sure of,
//     and the library's matcher decides on each.
//   - One reading of C.2.2.2. Each key's value is read by the leaf builder
//     a QIDO-RS search uses (query.FromCFind), compiled to SQL over the
//     search tables where an index serves it; every row the database
//     answers is matched again, key by key, by the library's matcher, so a
//     text key the SQL only narrows is decided on the row. A key on a date,
//     time or number column is decided by the search's exact comparison by
//     value, as a QIDO-RS search decides it, and the image level's keys by
//     the same comparisons over the row's values. An optional key no column
//     holds is not matched, is answered empty, and each match is sent with
//     the pending status FF01 (C.4.1.1.4).
//   - Archived values only. An answer holds the values the archive holds,
//     after de-identification, and the archived (remapped) UIDs; Patient ID
//     is the patient's label, as a QIDO-RS search answers it. No answer and
//     no retrieve reaches an original value: a query by an original matches
//     nothing. Without the block's allow_identified, nothing archived as
//     received is answered or sent.
//   - Bytes as archived. A retrieve sends each instance's data set as
//     stored, read through checked reads (length and SHA-256 compared as it
//     is read, a replica in step when the primary cannot serve it), in the
//     transfer syntax it is stored in when its peer accepted a context of
//     it. For a peer that did not (a viewer that takes only uncompressed
//     syntaxes), the library decodes or re-encodes the instance, losslessly,
//     on the best context the peer accepted for its class; the archive's
//     copy is never changed. Such an instance is read whole into memory,
//     one at a time, each held to transcode.max-bytes (its stored bytes and
//     its pixels decoded): one past it fails alone, in a C-MOVE as in a
//     C-GET, and the rest are sent (PS3.4 C.4.2.1.5). The library marks an
//     instance it decoded from a lossy syntax as lossy (PS3.3 C.7.6.1.1.5).
//     One in a syntax the library does not decode (a video syntax, or JPEG XL
//     using a coding feature it refuses) fails alone, as does one its peer took no context of its class for.
//   - Counted as the peer answered. An instance counts sent when the peer
//     answered its C-STORE Success, warned on a warning, refused otherwise,
//     each failure with a fixed phrase saying why, so a job agrees with the
//     Failed SOP Instance UID List its requestor is sent.
//   - A series' metadata file is a guide, not a source of bytes. A plan
//     reads each instance's class and syntax from it, and an answer its
//     person names; it is read through the same checked reads, but checked
//     against the digest the catalog keeps only where that costs no extra
//     read (a storage's own SHA-256, a replica read whole). The primary's
//     bytes are not hashed: a reception into the series writes its next file
//     there before it commits, so a file newer than the digest is not
//     damage. A wrong line sends nothing wrong: each instance's own bytes
//     are checked, and an instance whose file meta information names
//     another class or syntax than its line fails alone.
//   - Bounded. A key's values are held to the condition language's bounds
//     before any is matched, whoever matches it (bounds.go). A C-FIND
//     answers at most qr.max-matches, reads at most examineFactor times as
//     many rows, and then ends A700 asking to narrow the query; a canceled
//     one ends at the row it has reached. A retrieve plans at most as many
//     instances; at most qr.max-retrieves retrieves of a receiver run at
//     once, one past it refused A702; every read takes one of the server's
//     read slots.
//   - Recorded. A C-MOVE or C-GET is a job of kind qr_move or qr_get with
//     its counts and failures, ended with its audit entry in the same
//     transaction; a C-FIND, and a retrieve refused before it sent
//     anything, is a read whose entry is written in batches and may be
//     dropped under load. An entry names the receiver, the caller's AE
//     title and address, the level and the key tags, never a key's value.
//
// # What it must never do
//
// It must never put an AE title, an address, a UID or a value of a file in
// a log line (they go to the job's row and the audit entry, which are the
// archive's records of who read what), answer a value the catalog does not
// hold as archived, or send a byte that was not read through a checked read.
package qr

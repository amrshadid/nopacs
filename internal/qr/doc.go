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
//   - Hierarchical matching only (PS3.4 C.4.1.2.2): an identifier that does
//     not hold the unique keys of the levels above its own, or holds a key
//     of a level below, is refused A900 by the library's one reading of the
//     hierarchy (matching.CheckHierarchy). Relational queries are not
//     negotiated.
//   - One reading of C.2.2.2. Each key's value is read by the leaf builder
//     a QIDO-RS search uses (query.FromCFind), compiled to SQL over the
//     search tables where an index serves it; every row the database
//     answers is matched again, key by key, by the library's matcher, so a
//     text key the SQL only narrows is decided on the row. A key on a date,
//     time or number column is decided by the search's exact comparison by
//     value, as a QIDO-RS search decides it, and the image level's keys by
//     the same comparisons over the row's values. An optional key no column
//     holds is not matched, is answered empty, and each match is sent with
//     the pending status FF01 (C.2.2.1.2).
//   - Archived values only. An answer holds the values the archive holds,
//     after de-identification, and the archived (remapped) UIDs; Patient ID
//     is the subject's label, as a QIDO-RS search answers it. No answer and
//     no retrieve reaches an original value: a query by an original matches
//     nothing. Without the block's allow_identified, nothing archived as
//     received is answered or sent.
//   - Bytes as archived. A retrieve sends each instance's data set as
//     stored, read through checked reads (length and SHA-256 compared as it
//     is read, a replica in step when the primary cannot serve it), in the
//     transfer syntax it is stored in, and transcodes nothing: an instance
//     its peer took no context for fails alone.
//   - A scan's metadata file is a guide, not a source of bytes. A plan
//     reads each instance's class and syntax from it, and an answer its
//     person names; it is read through the same checked reads, but checked
//     against the digest the catalog keeps only where that costs no extra
//     read (a storage's own SHA-256, a replica read whole). The primary's
//     bytes are not hashed: a reception into the scan writes its next file
//     there before it commits, so a file newer than the digest is not
//     damage. A wrong line sends nothing wrong: each instance's own bytes
//     are checked, and an instance whose file meta information names
//     another class or syntax than its line fails alone.
//   - Bounded. A C-FIND answers at most qr.max-matches and then ends A700
//     asking to narrow the query; a retrieve plans at most as many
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

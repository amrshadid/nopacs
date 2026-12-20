// SPDX-License-Identifier: Apache-2.0

// Package searchfill is the search backfill job (kind
// tenant.JobSearchBackfill): it fills the search tables' columns of an
// attribute added after series were archived, for the series already held.
//
// A series' search row is read from the first line of its metadata file, the
// instance with the lowest SOP Instance UID, as the archive step reads it
// (search.ExtractJSON), so a backfilled row is the row an archive of the
// same files makes. The job reads a page of series in order of id, reads each
// series' metadata outside the database, and writes the page and the place it
// reached in one transaction (tenant.SearchBackfills.ApplySearchBackfill):
// a restart goes on after the last page written, a page written by another
// runner is refused, and a row written by an archive step meanwhile is never
// overwritten by an older read (the write changes a row only when its source
// is the file the metadata holds first, or a higher one). When no series lies
// past the place, the job ends: the attributes become ready to search and
// the table is analyzed, in one transaction.
//
// A metadata file omits a data set too long for a line (sidecar.MaxDataset);
// the series' values are then read from the instance's own file, within the
// header limit. An instance's own row holds the catalog's columns only for
// such a line, as the archive step writes it.
//
// A series whose metadata is missing or not in its form, or whose values are
// in a file that is missing, damaged, not online or of a header past the
// limit, is skipped and counted; the job then ends partial, and the series
// keeps no value for the attribute, as a series whose file holds none. A
// storage that does not answer is not a skip: the pass stops with the error,
// and the next pass goes on from the same place.
//
// A tenant's extra attribute (tenant.SearchExtras) is filled by the same job:
// the job covers its keyword, each series is read the same way, and a page
// writes only that attribute's rows (search.Row.WithExtras), so the built-in
// row is left as the archive wrote it. Its removal is a job of the same kind
// that reads no storage: each pass deletes the attribute's rows in pages
// until none is left, then the attribute, whose number is then free.
package searchfill

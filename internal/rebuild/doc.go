// SPDX-License-Identifier: Apache-2.0

// Package rebuild runs a tenant's rebuild jobs: the catalog made again from
// what the tenant's storages hold, with no help from the catalog it
// compares with or replaces.
//
// A rebuild reads, on each storage in order of name, the correction records
// under meta/.corrections/ first (layout.CorrectionsPrefix, package
// record), then lists meta/ and reads each series' manifest (package
// manifest) and metadata (package sidecar, version 3: the series' header and
// each instance's line); it opens no DICOM file. What it reads goes into a
// shadow catalog, series by series, each write fenced by the job's unit and
// moving the build's cursor in the same transaction
// (tenant.Rebuilding.RebuildSeries), so a crash or a lost lease goes on from
// the last series written and never touches the catalog in use. Once every
// storage is read, a compare counts every difference from the catalog in
// use and drops the shadow; a replace makes the shadow the catalog in use
// in one transaction (tenant.Rebuilding.ActivateCatalog).
//
// What a rebuild leaves out it counts, never guesses:
//
//   - a series a delete's correction record names, and the instances an
//     instance delete names (tenant.TallyLeftOutDeleted). With no
//     Config.Decide a record is applied as its state says, a delete still
//     prepared as committed: a delete is fail-closed, since showing
//     withdrawn data is the worse error. The server's rebuilds and a
//     restore's apply each record as the correction's row says (ByRow):
//     a delete prepared, undone or abandoned there hides nothing, whatever
//     its record says, and a record with no row is read as its verified
//     record says, by the rule a restore adopts it by
//     (record.Correction.Alone). A delete applied is tallied unresolved
//     (tenant.TallyUnresolvedCorrection) unless a row confirms it: with a
//     Config.Decide the tenant's database is asked, so only a record no row
//     answers counts; without one every delete applied counts. A relabel's record hides the tree its state
//     says is not the archive's (the old labels once published, the new
//     ones before), so the two trees a relabel leaves during its grace are
//     never both cataloged;
//   - a series whose metadata names a profile version the tenant does not
//     have (tenant.TallyLeftOutProfileUnknown), never cataloged as
//     archived as received;
//   - a series whose manifest or metadata cannot be read, is of a form older
//     than version 3, or says another thing than the other
//     (tenant.TallyLeftOutUnreadable);
//   - a series the shadow cannot hold beside one already in it: its labels
//     held by another (tenant.TallyLeftOutLabelConflict), its series or an
//     instance held by a series of another storage
//     (tenant.TallySeriesOnTwoStorages).
//
// It reads each storage's hold records under meta/.holds/ too (package
// holds): those refused, whose MAC does not verify or that are not in their
// form, are tallied (tenant.TallyUnauthenticatedHold) and make no hold; once
// a replace's shadow is the catalog in use, each hold found active with no
// row is made an active hold again (Config.LeaveHolds), so a catalog made
// again after its database was lost holds what it held.
//
// A correction record that cannot be read stops the build: what it would
// hide cannot be known, and a rebuild that showed it anyway would undo a
// withdrawal. A storage that does not answer fails the unit's attempt,
// which is tried again; a record the storage answers with bytes not in the
// record's form, or an object under meta/.corrections/ that is not a
// record, ends the job failed with a reason naming it, since no later
// attempt reads it otherwise.
//
// Each series' manifest must carry the seal the archive commits it with
// (record.SealManifest): one with none, or one that does not verify for
// the tenant under its manifest key (derived from the tenant's UID key, so
// a tenant exported to another installation verifies there too), was
// edited on the storage or not written for this tenant, and its series is
// left out
// (tenant.TallyLeftOutUnreadable) rather than cataloged as the storage now
// says.
//
// Nothing is written to a storage: every storage a unit holds is typed as
// Storage, which reads and lists only. Of a series it reads its manifest and
// its metadata file, and the header of one instance's file when the metadata
// file omitted, for its length, the data set the series' search values are
// read from.
package rebuild

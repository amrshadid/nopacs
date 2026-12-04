// SPDX-License-Identifier: Apache-2.0

// Package layout is the one place that builds and parses the keys of a
// tenant's storage. No storage driver and no handler builds a key from a
// label itself, so a label reaches a storage only after this package has
// validated it.
//
// A storage holds two trees:
//
//	data/<patient>/<study>/<series>/<SOP Instance UID>.dcm   one DICOM file per instance
//	meta/<patient>/<study>/<series>/manifest.json            every file of the series
//	meta/<patient>/<study>/<series>/metadata.json            every instance's header
//
// An instance replaced by corrected bytes keeps its first revision's key and
// takes a new key for each later revision, <SOP Instance UID>.r<n>.dcm from
// n = 2: a key is written once, so a reader that opened the old key finishes
// on the old bytes. Three records live under meta/ outside the series' trees,
// where no label can lead (a label never starts with a dot):
// meta/.corrections/<operation id>.json, one per correction,
// meta/.holds/<hold id>.json, one per hold, and meta/.owner.json, the
// installation that may write the tenant's objects.
//
// The two trees are apart so every manifest of a storage can be found by
// listing meta/ alone, without paging past the instance files, which
// outnumber manifests by the number of instances in a series; and a person
// can still read data/ as a tree of DICOM files that any tool opens.
//
// It is a package of its own, apart from the manifest that lists keys and
// the storage drivers that hold them, because both sides must agree on one
// form and the reverse (a key parsed back into its labels, as a listing or
// a rebuild of the catalog does) must refuse anything that form cannot
// produce. Parse refuses every key that does not build back to itself, byte
// for byte, so a key with a doubled slash, a different case of ".dcm", or a
// label that would not pass today is never taken as one of the archive's.
//
// # What this package must never do
//
// It must never do I/O, read the clock, or import anything of NoPACs'
// outside the core (.golangci.yml, depguard "core"). It must never return a
// key for parts it has not validated.
package layout

// SPDX-License-Identifier: Apache-2.0

// Package retrieve runs a retrieve job: whole studies pulled in from one of
// a tenant's nodes, one unit per study, at most the node's max associations
// at once.
//
// Each study is asked of the node by the job's method: a C-MOVE (PS3.4
// C.4.2) whose destination is the AE title of the tenant's DIMSE receiver,
// which the node opens an association to; a C-GET (C.4.3), whose
// sub-operations come back on the job's own association; or a WADO-RS
// retrieve (PS3.18 10.4) of a DICOMweb node. The files of a C-GET and of a
// WADO-RS retrieve are handed to the tenant's receiver of type job
// (receive.Pipeline.AcceptTransfer). Every file therefore passes the
// receiver's ordinary pipeline: its routing, its de-identification
// profile, its quarantine and its checksums.
//
// What arrived is counted without a map of originals: the receiver archives
// a study under the keyed remapping of its original Study Instance UID
// (the HMAC under the tenant's UID key, engine.RemapUID, when it
// de-identifies; the original when it archives as received), which the
// job computes itself (receive.Pipeline.TransferRow), so it finds the
// receptions of that study at its receiver that opened after its retrieve
// began, waits until they ended, and records their counts: received,
// archived, duplicate, quarantined by reason. With verification, the node
// is asked for each study's instances and every one the catalog does not
// hold is listed by its archived UID.
//
// The original Study Instance UIDs the job asks for are sealed with the
// installation key in the job's row, opened only here, and deleted in the
// transaction that ends the job. A restart goes on from the studies'
// saved states; a study a stop cut short while it was being retrieved is
// asked of the node again, and what arrives twice is counted duplicate.
package retrieve

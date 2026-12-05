// SPDX-License-Identifier: Apache-2.0

// Package worklist answers the Modality Worklist (PS3.4 Annex K) and the
// Modality Performed Procedure Step (PS3.4 Annex F) services of one DIMSE
// receiver of a tenant, as SCP: a modality asks for the procedure steps
// scheduled on it by C-FIND, and reports what it performed by N-CREATE and
// N-SET. The receiver's listener (package receive/dimse) speaks the protocol
// through the DICOM library and hands each request here; this package
// decides who is answered what, and records it. It also reads the steps a
// platform gives through the API (ParseStep).
//
// # What a step holds, and who sees it
//
// A step is an order's values as the ordering system holds them: the
// patient's name and identifiers, the accession number, the physicians.
// They are never de-identified, since the modality writes them into the
// images it makes (IHE RAD TF-2 4.8). So a step is kept in the tenant's
// database as one sealed value (its DICOM JSON, sealed with the
// installation key under a context naming the tenant and the step), beside
// the few columns a query is prefiltered by in the clear: status, modality,
// scheduled stations, scheduled start, and two keyed hashes of its study
// that an arrival is joined by. A step is answered to the callers a
// receiver's worklist block lists (each by an address range or a client
// certificate), and of those only the steps of the stations each caller's
// rule names: a step with no station only to a caller that sees every
// station. Through the API its values are read by an operator alone, and
// never by a masked key. No log, event, audit entry or error carries a
// value of it.
//
// # Matching
//
// One response per step (PS3.4 K.6.1.2.1). The required keys of Table K.6-1
// are matched: Scheduled Station AE Title, Modality and Patient ID by
// single value alone (a "*" in them is a character), Patient's Name and
// Scheduled Performing Physician's Name with wildcards and without regard
// to case, a space in the key matching a space or the component separator
// "^" of the stored name (an addition to the wildcards of C.2.2.2.4, so a name
// typed as "john smith" finds "JOHN^SMITH"; a name of more than six spaces is
// refused), and the
// Scheduled Procedure Step Start Date and Time as one period when both are
// ranges (Table K.6-1). Of the optional keys these are matched: SPS ID,
// Station Name, SPS Location, SPS Status, Accession Number and Requested
// Procedure ID (both single value, IHE RAD TF-2 Table 4.5-3, Note 1) and
// Study Instance UID; every other key is returned, not matched (PS3.4
// K.2.2.1.1.2). An empty item of the SPS Sequence asks for the whole item
// (C.2.2.2.6). Answers are written in worklist.charset, in UTF-8 when the
// set cannot hold a value.
//
// # MPPS, joined to the study
//
// An MPPS names its study by Study Instance UID and its instances by
// Series and SOP Instance UID, as the modality wrote them. Each is mapped
// to the UID the receiver archives under (the keyed remapping at a
// receiver that de-identifies, the UID itself otherwise), so the MPPS
// joins the catalog without a table of originals, and nothing of its data
// set is kept but those archived UIDs, its status, modality and
// discontinuation reason: no patient value, no operator, no date (a date
// shift would leak the exam date). Images and their MPPS must come through
// receivers of the same kind. The step the MPPS performs (same study, same
// SPS ID) follows its status. A completed MPPS's study is complete when
// every instance it names is archived, a duplicate of one held, or
// quarantined: then one study_completed is written per study it names.
package worklist

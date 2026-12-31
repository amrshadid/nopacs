// SPDX-License-Identifier: Apache-2.0

package reception

// The audit entry a tenant's log gets for the files a receiver's discard rule
// dropped, one for each rule of a batch, and the names of its details besides
// AuditDetailReceiver.
const (
	// AuditMethodDropped is the method of the entry.
	AuditMethodDropped = "reception.files_dropped"
	// AuditDetailRule is the rule that dropped them.
	AuditDetailRule = "rule"
	// AuditDetailFiles is how many files were dropped.
	AuditDetailFiles = "files"
	// AuditDetailBytes is their size together.
	AuditDetailBytes = "bytes"
	// AuditDetailStudies is how many studies they are of.
	AuditDetailStudies = "studies"
)

// The audit entry a tenant's log gets once for each reception that reached an
// end: its method, and the names of the details it carries. The pipeline
// writes it and the export to DICOM's audit message format reads it, so both
// name it the same way.
const (
	// AuditMethodEnded is the method of the entry: the reception reached
	// done, quarantined or failed.
	AuditMethodEnded = "reception.ended"
	// AuditDetailReception is the reception's id.
	AuditDetailReception = "reception"
	// AuditDetailReceiver is the receiver the files arrived at.
	AuditDetailReceiver = "receiver"
	// AuditDetailState is where the reception ended: done, quarantined or
	// failed.
	AuditDetailState = "state"
	// AuditDetailReceived is how many files arrived.
	AuditDetailReceived = "received"
	// AuditDetailArchived is how many were archived.
	AuditDetailArchived = "archived"
	// AuditDetailHeld is how many were held in quarantine.
	AuditDetailHeld = "held"
	// AuditDetailDuplicate is how many were ignored as files the tenant
	// already held.
	AuditDetailDuplicate = "duplicate"
	// AuditDetailCallingAE is the calling AE titles of the associations that
	// brought the files, joined by commas.
	AuditDetailCallingAE = "calling_ae"
	// AuditDetailKeyIDs is the ids of the keys whose requests brought the
	// files, joined by commas.
	AuditDetailKeyIDs = "key_ids"
)

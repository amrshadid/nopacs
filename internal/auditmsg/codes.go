// SPDX-License-Identifier: Apache-2.0

package auditmsg

// The Audit Event IDs of PS3.15 A.5.3 (PS3.16 CID 400) the converter writes.
var (
	evApplicationActivity = dcm("110100", "Application Activity")
	evAuditLogUsed        = dcm("110101", "Audit Log Used")
	evBeginTransferring   = dcm("110102", "Begin Transferring DICOM Instances")
	evInstancesAccessed   = dcm("110103", "DICOM Instances Accessed")
	evInstancesTransfer   = dcm("110104", "DICOM Instances Transferred")
	evStudyDeleted        = dcm("110105", "DICOM Study Deleted")
	evExport              = dcm("110106", "Export")
	evImport              = dcm("110107", "Import")
	evPatientRecord       = dcm("110110", "Patient Record")
	evProcedureRecord     = dcm("110111", "Procedure Record")
	evQuery               = dcm("110112", "Query")
	evSecurityAlert       = dcm("110113", "Security Alert")
	evUserAuthentication  = dcm("110114", "User Authentication")
)

// The Event Type Codes (PS3.16 CID 401 and CID 403) the converter writes.
var (
	etApplicationStart = dcm("110120", "Application Start")
	etApplicationStop  = dcm("110121", "Application Stop")
	etLogin            = dcm("110122", "Login")
	etNodeAuth         = dcm("110126", "Node Authentication")
	etNetworkConfig    = dcm("110128", "Network Configuration")
	etSecurityConfig   = dcm("110129", "Security Configuration")
	etSoftwareConfig   = dcm("110131", "Software Configuration")
	etRestrictedUse    = dcm("110132", "Use of Restricted Function")
	etSecurityRoles    = dcm("110136", "Security Roles Changed")
	etUserSecurityAttr = dcm("110137", "User security Attributes Changed")
)

// The Active Participant Role ID Codes (PS3.16 CID 402) the converter writes.
var (
	roleApplication = dcm("110150", "Application")
	roleDestination = dcm("110152", "Destination Role ID")
	roleSource      = dcm("110153", "Source Role ID")
)

// The Participant Object ID Type Codes the converter writes.
var (
	idPatient   = rfc3881("2", "Patient Number")
	idURI       = rfc3881("12", "URI")
	idStudyUID  = dcm("110180", "Study Instance UID")
	idNodeID    = dcm("110182", "Node ID")
	idStudyName = local("study-label", "Study label in the archive")
	idEntry     = local("audit-entry", "NoPACs audit entry")
	idKeys      = local("query-keys", "Key tags of a query, never their values")
	idObject    = local("object", "Object a NoPACs request acted on")
	// The stable ids a batched read names its rows by: not the labels, so
	// not Patient Number or Study label.
	idPatientRef = local("patient-id", "Patient's stable id in the archive")
	idStudyRef   = local("study-id", "Study's stable id in the archive")
	idKey        = local("key-id", "NoPACs key id")
	idStep       = local("worklist-step", "Worklist step")
)

// Event action codes (PS3.15 A.5.1.1).
const (
	actCreate  = "C"
	actRead    = "R"
	actUpdate  = "U"
	actDelete  = "D"
	actExecute = "E"
)

// Event outcome indicators (PS3.15 A.5.1.1): nominal success, minor failure
// for a request refused, serious failure for one that failed.
const (
	outcomeDone    = "0"
	outcomeRefused = "4"
	outcomeFailed  = "8"
)

// The methods the server writes entries under for itself, which the
// converter maps (the API's own methods are named as the API names them).
const (
	// MethodServerStarted is the entry written when the server's listeners
	// are open.
	MethodServerStarted = "server/started"
	// MethodServerStopped is the entry written when the server begins to
	// stop, while its databases are still open.
	MethodServerStopped = "server/stopped"
)

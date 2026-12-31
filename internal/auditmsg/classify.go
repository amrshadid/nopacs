// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/reception"
)

// class says which DICOM audit message an entry becomes (PS3.15 A.5.3).
type class int

const (
	// classAccessed is DICOM Instances Accessed (A.5.3.6): a read, an edit or
	// a deletion of instances of a study.
	classAccessed class = iota + 1
	// classQuery is Query (A.5.3.10).
	classQuery
	// classTransferEnd is DICOM Instances Transferred (A.5.3.7) at a job's end.
	classTransferEnd
	// classTransferBegin is Begin Transferring DICOM Instances (A.5.3.3).
	classTransferBegin
	// classReceptionEnded is DICOM Instances Transferred, Create, for a
	// reception that reached an end.
	classReceptionEnded
	// classImport is Data Import (A.5.3.5).
	classImport
	// classExport is Data Export (A.5.3.4).
	classExport
	// classRemoval is DICOM Study Deleted (A.5.3.8) for a study, Patient
	// Record (A.5.3.14) for a patient, DICOM Instances Accessed for less.
	classRemoval
	// classEdit is DICOM Instances Accessed, Update, or Patient Record,
	// Update, for a patient.
	classEdit
	// classProcedure is Procedure Record (A.5.3.15).
	classProcedure
	// classAlert is Security Alert (A.5.3.11).
	classAlert
	// classAuditUsed is Audit Log Used (A.5.3.2).
	classAuditUsed
	// classAppStart and classAppStop are Application Activity (A.5.3.1).
	classAppStart
	classAppStop
	// classStored is DICOM Instances Transferred, Create, for a STOW-RS
	// request, its key the source with its address.
	classStored
	// classGathered is DICOM Instances Accessed, Update, for a held part of
	// a series the server released to be defaced with the rest of it.
	classGathered
)

// rule is how one method maps.
type rule struct {
	class  class
	action string
	// alert is the Event Type Code of a classAlert.
	alert codedValue
	// fromTarget says the entry names its patient, study and series in the
	// detail "target" (a correction or a job), not in its object.
	fromTarget bool
	// nodeQuery says nopacs is the one asking, of a node.
	nodeQuery bool
	// reads is the level, "patient" or "study", of the rows a batched read
	// names in its details, each a participant object of its message.
	reads string
}

// rules maps the methods an export carries, by the short name output.Method
// gives. A method not here, or listed in none of classify's cases, has no
// DICOM message and is counted.
var rules = map[string]rule{
	// Reads: DICOM Instances Accessed, Read.
	"DataService/ReadFiles":                 {class: classAccessed, action: actRead},
	"MetadataService/GetSeriesMetadata":     {class: classAccessed, action: actRead},
	"MetadataService/GetInstanceMetadata":   {class: classAccessed, action: actRead},
	"CatalogService/GetPatient":             {class: classAccessed, action: actRead},
	"CatalogService/GetStudy":               {class: classAccessed, action: actRead},
	"CatalogService/GetSeries":              {class: classAccessed, action: actRead},
	routeDownload:                           {class: classAccessed, action: actRead},
	routeExport:                             {class: classAccessed, action: actRead},
	"CatalogService/ListPatients":           {class: classQuery, action: actExecute},
	"CatalogService/ListStudies":            {class: classQuery, action: actExecute},
	"CatalogService/ListSeries":             {class: classQuery, action: actExecute},
	"CatalogService/BatchGetPatients":       {class: classQuery, action: actExecute, reads: "patient"},
	"CatalogService/BatchGetStudies":        {class: classQuery, action: actExecute, reads: "study"},
	"SearchService/Search":                  {class: classQuery, action: actExecute},
	"dimse.CFind":                           {class: classQuery, action: actExecute},
	"NodeService/Query":                     {class: classQuery, action: actExecute, nodeQuery: true},
	"dimse.CMove":                           {class: classTransferEnd, action: actRead},
	"dimse.CGet":                            {class: classTransferEnd, action: actRead},
	"TransferService/CreateTransfer":        {class: classTransferBegin, action: actExecute},
	reception.AuditMethodEnded:              {class: classReceptionEnded, action: actCreate},
	routeStore:                              {class: classStored, action: actCreate},
	methodDefaceGathered:                    {class: classGathered, action: actUpdate},
	"NodeService/Retrieve":                  {class: classImport, action: actCreate},
	"BackupService/ExportTenant":            {class: classExport, action: actRead},
	"BackupService/CreateBackup":            {class: classExport, action: actRead},
	"BackupService/RunBackup":               {class: classExport, action: actRead},
	"backup.schedule":                       {class: classExport, action: actRead},
	"CorrectionService/Delete":              {class: classRemoval, action: actDelete, fromTarget: true},
	"correction.delete_batch":               {class: classRemoval, action: actDelete, fromTarget: true},
	"CorrectionService/PurgeCorrection":     {class: classRemoval, action: actDelete, fromTarget: true},
	"retention.dispose":                     {class: classRemoval, action: actDelete, fromTarget: true},
	"RetentionService/Dispose":              {class: classRemoval, action: actDelete, fromTarget: true},
	"CorrectionService/Relabel":             {class: classEdit, action: actUpdate, fromTarget: true},
	"CorrectionService/Replace":             {class: classEdit, action: actUpdate, fromTarget: true},
	"CorrectionService/Edit":                {class: classEdit, action: actUpdate, fromTarget: true},
	"CorrectionService/Move":                {class: classEdit, action: actUpdate, fromTarget: true},
	"CorrectionService/Merge":               {class: classEdit, action: actUpdate, fromTarget: true},
	"CorrectionService/UndoCorrection":      {class: classEdit, action: actUpdate, fromTarget: true},
	"WorklistService/CreateStep":            {class: classProcedure, action: actCreate},
	"WorklistService/UpdateStep":            {class: classProcedure, action: actUpdate},
	"WorklistService/CancelStep":            {class: classProcedure, action: actUpdate},
	"dimse.NCreate":                         {class: classProcedure, action: actCreate},
	"dimse.NSet":                            {class: classProcedure, action: actUpdate},
	"AccessService/CreateKey":               {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/RevokeKey":               {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/RotateKey":               {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/ExtendKey":               {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/ReinstateKeys":           {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/SetKeyRules":             {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/ApproveKeyRequest":       {class: classAlert, action: actExecute, alert: etUserSecurityAttr},
	"AccessService/LiftBlock":               {class: classAlert, action: actExecute, alert: etSecurityConfig},
	"AccessService/SetGrant":                {class: classAlert, action: actExecute, alert: etSecurityRoles},
	"AccessService/UnsetGrant":              {class: classAlert, action: actExecute, alert: etSecurityRoles},
	"ReceiverService/CreateReceiver":        {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"ReceiverService/UpdateReceiver":        {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"ReceiverService/DeleteReceiver":        {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"SenderService/CreateSender":            {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"SenderService/UpdateSender":            {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"SenderService/DeleteSender":            {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"NodeService/CreateNode":                {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"NodeService/UpdateNode":                {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"NodeService/DeleteNode":                {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"WebhookService/CreateWebhook":          {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"WebhookService/UpdateWebhook":          {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"WebhookService/DeleteWebhook":          {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"WebhookService/RotateWebhookSecret":    {class: classAlert, action: actExecute, alert: etNetworkConfig},
	"StorageService/CreateStorage":          {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"StorageService/UpdateStorage":          {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"StorageService/DeleteStorage":          {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"BackupService/SetBackupBucket":         {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"BackupService/DeleteBackupBucket":      {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"SettingsService/SetSetting":            {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"SettingsService/UnsetSetting":          {class: classAlert, action: actExecute, alert: etSoftwareConfig},
	"AuditService/ListAuditEntries":         {class: classAuditUsed, action: actRead},
	"AuditSealService/VerifyAudit":          {class: classAuditUsed, action: actRead},
	"AuditSealService/ExportAudit":          {class: classAuditUsed, action: actRead},
	"AuditSealService/ListAuditCheckpoints": {class: classAuditUsed, action: actRead},
	MethodServerStarted:                     {class: classAppStart, action: actExecute},
	MethodServerStopped:                     {class: classAppStop, action: actExecute},
}

// The routes the server records for HTTP requests, by their pattern.
const (
	routeDownload = "GET /tenants/{tenant}/instances/{patient}/{study}/{series}/{instance}"
	routeExport   = "GET /tenants/{tenant}/export"
	routeWeb      = "GET /tenants/{tenant}/dicom-web/{rest...}"
	routeLinkWeb  = "GET /study-links/{tenant}/{token}/dicom-web/{rest...}"
	routeURI      = "GET /tenants/{tenant}/wado"
	routeLinkURI  = "GET /study-links/{tenant}/{token}/wado"
	routeStore    = "POST /tenants/{tenant}/dicom-web/{rest...}"
)

// methodDefaceGathered is the method of the entry the reception pipeline
// writes when it releases a held part of a series into the reception of the
// rest of it, so the series is defaced as one volume.
const methodDefaceGathered = "reception.deface_gathered"

// securitySettings are the prefixes of the settings whose change is a change
// of security configuration: who may reach the server, and the audit itself.
var securitySettings = []string{"access.", "audit.", "key.", "download.", "study-link.", "cors."}

// classify returns the rule an entry maps by, and false when it has none. The
// shape of a DICOMweb request tells a search from a read; a job's kind, a
// job's (jobKinds).
func classify(method string, e *v1.AuditEntry) (rule, bool) {
	switch method {
	case routeWeb, routeLinkWeb, routeURI, routeLinkURI:
		if isCollection(e.GetDetails()["resource"]) {
			return rule{class: classQuery, action: actExecute}, true
		}
		return rule{class: classAccessed, action: actRead}, true
	case "JobService/CreateJob":
		r, ok := jobKinds[e.GetDetails()["kind"]]
		return r, ok
	case "SettingsService/SetSetting", "SettingsService/UnsetSetting":
		for _, p := range securitySettings {
			if strings.HasPrefix(e.GetObject(), p) {
				return rule{class: classAlert, action: actExecute, alert: etSecurityConfig}, true
			}
		}
	}
	r, ok := rules[method]
	return r, ok
}

// jobKinds maps a job's kind, as a CreateJob entry's detail "kind" names it,
// to its message. A send, alone or in a batch, begins a transfer (A.5.3.3); an
// import job brings files in from a directory (Data Import, A.5.3.5). A
// de-identification check, a scrub and a rebuild read or judge what the
// archive holds for its own upkeep, name no one study and move nothing out,
// so they have no message, as a request that changes nothing of a patient's
// data has none.
var jobKinds = map[string]rule{
	"send":       {class: classTransferBegin, action: actExecute, fromTarget: true},
	"send_batch": {class: classTransferBegin, action: actExecute, fromTarget: true},
	"import":     {class: classImport, action: actCreate},
}

// isCollection reports whether a DICOMweb resource shape (dicomweb.ShapeOf)
// names a collection, which a search answers, rather than one resource.
func isCollection(shape string) bool {
	i := strings.LastIndex(shape, "/")
	switch shape[i+1:] {
	case "studies", "series", "instances":
		return true
	}
	return false
}

// shortMethod returns the method as the audit list shows it: an API
// procedure without its package, "TenantService/CreateTenant".
func shortMethod(m string) string { return strings.TrimPrefix(m, "/nopacs.v1.") }

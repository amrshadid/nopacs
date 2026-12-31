// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file says what an audit entry's method did, in plain words, and
// whether it read or changed something. The server audits every call, reads
// included (a status read on a timer writes an entry every few seconds), so
// the log is told apart by kind before a person can find the changes in it.

// methodWords is what one audited method did, and whether it only reads.
type methodWords struct {
	words string
	read  bool
}

// auditMethods are the methods an audit entry names, keyed as output.Method
// writes them: the API's procedures without their package, the HTTP routes by
// their pattern, and the steps the server takes by itself by their own names.
// A method not here is shown by its raw name and counted as a change, so a new
// method is never hidden from the list of changes by mistake.
//
// A method is a read when it changes nothing a person or the archive keeps;
// the API marks most of them NO_SIDE_EFFECTS, and a test holds the two to
// agree but for the exceptions it names.
var auditMethods = map[string]methodWords{
	// Keys and grants.
	"AccessService/CreateKey":         {"made a key", false},
	"AccessService/GetKey":            {"read a key", true},
	"AccessService/ListKeys":          {"listed the keys", true},
	"AccessService/RevokeKey":         {"revoked a key", false},
	"AccessService/SetGrant":          {"gave a key a role", false},
	"AccessService/ListGrants":        {"listed grants", true},
	"AccessService/UnsetGrant":        {"took a role from a key", false},
	"AccessService/WhoAmI":            {"asked who is calling", true},
	"AccessService/RotateKey":         {"renewed a key", false},
	"AccessService/ExtendKey":         {"extended a key's expiry", false},
	"AccessService/RequestKey":        {"asked for a key", false},
	"AccessService/KeyRequestStatus":  {"checked a key request", false},
	"AccessService/ListKeyRequests":   {"listed key requests", true},
	"AccessService/ApproveKeyRequest": {"approved a key request", false},
	"AccessService/RefuseKeyRequest":  {"refused a key request", false},
	"AccessService/ListBlocks":        {"listed the blocks of failed calls", true},
	"AccessService/LiftBlock":         {"lifted a block of failed calls", false},
	"AccessService/SetKeyRules":       {"changed a key's network rules", false},
	"AccessService/ReinstateKeys":     {"reinstated keys after a restore", false},
	"AuditService/ListAuditEntries":   {"read the audit log", true},

	// The audit log's seal.
	"AuditSealService/VerifyAudit":          {"verified the audit seal", true},
	"AuditSealService/ListAuditCheckpoints": {"listed the audit checkpoints", true},
	"AuditSealService/ExportAudit":          {"exported the audit log", true},
	"AuditSealService/GetAuditPublicKey":    {"read the audit public key", true},

	// Backup and export.
	"BackupService/CreateBackup":       {"made a backup", false},
	"BackupService/RunBackup":          {"began a backup", false},
	"BackupService/ListBackupRuns":     {"listed the backups", true},
	"BackupService/GetBackupBucket":    {"read the backup bucket", true},
	"BackupService/SetBackupBucket":    {"set the backup bucket", false},
	"BackupService/DeleteBackupBucket": {"removed the backup bucket", false},
	"BackupService/ExportTenant":       {"exported a tenant", false},

	// The catalog and its files.
	"CatalogService/ListPatients":         {"listed patients", true},
	"CatalogService/GetPatient":           {"read a patient", true},
	"CatalogService/ListStudies":          {"listed studies", true},
	"CatalogService/GetStudy":             {"read a study", true},
	"CatalogService/BatchGetPatients":     {"read patients by id", true},
	"CatalogService/BatchGetStudies":      {"read studies by id", true},
	"CatalogService/ListSeries":           {"listed series", true},
	"CatalogService/GetSeries":            {"read a series", true},
	"DataService/ReadFiles":               {"read files", true},
	"DataService/MakeLinks":               {"made download links", false},
	"DownloadService/CreatePackage":       {"made a download package", false},
	"DownloadService/PlanPackage":         {"planned a download package", true},
	"DownloadService/GetPackage":          {"looked at a download package", true},
	"DownloadService/ListPackages":        {"listed download packages", true},
	"DownloadService/RevokePackage":       {"revoked a download package", false},
	"DatasetService/CreateDataset":        {"made a dataset snapshot", false},
	"DatasetService/GetDataset":           {"looked at a dataset snapshot", true},
	"DatasetService/ListDatasets":         {"listed dataset snapshots", true},
	"DatasetService/ListDatasetMembers":   {"listed a snapshot's instances", true},
	"DatasetService/ResolveDataset":       {"asked what became of a snapshot's instances", true},
	"DatasetService/DeleteDataset":        {"deleted a dataset snapshot", false},
	"StudyLinkService/CreateStudyLink":    {"made a study link", false},
	"StudyLinkService/GetStudyLink":       {"looked at a study link", true},
	"StudyLinkService/ListStudyLinks":     {"listed study links", true},
	"StudyLinkService/RevokeStudyLink":    {"revoked a study link", false},
	"MetadataService/GetSeriesMetadata":   {"read a series' header", true},
	"MetadataService/GetInstanceMetadata": {"read an instance's header", true},
	"SearchService/Search":                {"searched", true},
	"SearchService/ListSearchAttributes":  {"listed the search attributes", true},
	"SearchService/BackfillAttribute":     {"filled a search attribute", false},
	"SearchService/AddSearchAttribute":    {"added a search attribute", false},
	"SearchService/RemoveSearchAttribute": {"removed a search attribute", false},
	"SearchService/SaveSearch":            {"saved a search", false},
	"SearchService/GetSavedSearch":        {"read a saved search", true},
	"SearchService/ListSavedSearches":     {"listed the saved searches", true},
	"SearchService/DeleteSavedSearch":     {"removed a saved search", false},
	"TopicService/AddTopics":              {"added topics", false},
	"TopicService/RemoveTopics":           {"removed topics", false},
	"TopicService/ChangeTopicsBySearch":   {"changed topics by search", false},
	"TopicService/GetTopics":              {"read the topics", true},
	"TopicService/ListTopicNames":         {"listed the topic names", true},
	"RejectionService/ListRejections":     {"listed the rejection notes", true},
	"RejectionService/GetRejection":       {"read a rejection note", true},
	"RejectionService/UndoRejection":      {"undid a rejection note", false},

	// Corrections.
	"CorrectionService/Delete":                 {"deleted data", false},
	"CorrectionService/DeleteBatch":            {"deleted data in a batch", false},
	"CorrectionService/ListDeleteBatchTargets": {"listed a batch delete's targets", true},
	"CorrectionService/Relabel":                {"relabeled data", false},
	"CorrectionService/Replace":                {"replaced data", false},
	"CorrectionService/Edit":                   {"edited header values", false},
	"CorrectionService/Move":                   {"moved data", false},
	"CorrectionService/Merge":                  {"merged data", false},
	"CorrectionService/ListCorrections":        {"listed corrections", true},
	"CorrectionService/GetCorrection":          {"read a correction", true},
	"CorrectionService/UndoCorrection":         {"undid a correction", false},
	"CorrectionService/PurgeCorrection":        {"purged a correction", false},
	"CorrectionService/AllowArrivals":          {"allowed arrivals again", false},
	"CorrectionService/ListScrubFindings":      {"listed scrub findings", true},
	"CorrectionService/ResolveInstances":       {"looked up instances", true},

	// De-identification.
	"DeidService/Code":                    {"coded a value", false},
	"DeidService/ImportLookupCodes":       {"imported lookup codes", false},
	"DeidService/ListLookupTables":        {"listed lookup tables", true},
	"DeidService/GetCoverage":             {"read the de-identification coverage", true},
	"DeidService/RefreshCoverage":         {"refreshed the de-identification coverage", false},
	"DeidService/CreatePixelTemplates":    {"added pixel templates", false},
	"DeidService/DeletePixelTemplate":     {"removed a pixel template", false},
	"DeidService/UpdatePixelTemplate":     {"changed a pixel template", false},
	"DeidService/ListPixelTemplates":      {"listed pixel templates", true},
	"ProfileService/CreateProfileVersion": {"made a profile version", false},
	"ProfileService/GetProfileVersion":    {"read a profile version", true},
	"ProfileService/ListProfiles":         {"listed profiles", true},
	"ProfileService/ListProfileVersions":  {"listed profile versions", true},
	"ProfileService/ValidateProfile":      {"checked a profile", true},
	"ProfileService/ListProfileBases":     {"listed profile bases", true},
	"ProfileService/TryProfile":           {"tried a profile", true},
	"ProfileService/ExplainProfile":       {"explained a profile", true},
	"ProfileService/DiffProfileVersions":  {"compared profile versions", true},
	"ProfileService/DescribeProfile":      {"described a profile", true},

	// Jobs.
	"JobService/CreateJob":       {"started a job", false},
	"JobService/GetJob":          {"read a job", true},
	"JobService/ListJobs":        {"listed jobs", true},
	"JobService/CancelJob":       {"canceled a job", false},
	"JobService/PauseJob":        {"paused a job", false},
	"JobService/ResumeJob":       {"resumed a job", false},
	"JobService/RetryJob":        {"retried a job", false},
	"JobService/ListJobFailures": {"listed a job's failures", true},
	"JobService/ListImportFiles": {"listed an import's files", true},
	"JobService/ListImportUnits": {"listed an import's units", true},

	// Status.
	"MonitorService/GetStatus": {"read the status", true},
	"MonitorService/Watch":     {"followed the events", true},

	// Quarantine and receptions.
	"QuarantineService/ListQuarantinedFiles":   {"listed held files", true},
	"QuarantineService/GetQuarantinedFile":     {"read a held file", true},
	"QuarantineService/ReleaseQuarantinedFile": {"released a held file", false},
	"QuarantineService/RejectQuarantinedFile":  {"rejected a held file", false},
	"QuarantineService/DecideQuarantinedFiles": {"decided held files at once", false},
	"ReceptionService/ListReceptions":          {"listed receptions", true},
	"ReceptionService/GetReception":            {"read a reception", true},
	"ReceptionService/GetStudyIngest":          {"read a study's arrival", true},
	"ReceptionService/RetryReception":          {"retried a reception", false},
	"ReceptionService/DiscardReception":        {"discarded a reception", false},

	// Receivers, senders and routes.
	"ReceiverService/CreateReceiver":     {"added a receiver", false},
	"ReceiverService/GetReceiver":        {"read a receiver", true},
	"ReceiverService/ListReceivers":      {"listed receivers", true},
	"ReceiverService/UpdateReceiver":     {"changed a receiver", false},
	"ReceiverService/DeleteReceiver":     {"removed a receiver", false},
	"ReceiverService/TryReceiverProfile": {"tried a receiver's profile", false},
	"ReceiverService/TestNaming":         {"tested a naming rule", true},
	"ReceiverService/ListNamingPresets":  {"listed the naming presets", true},
	"SenderService/CreateSender":         {"added a sender", false},
	"SenderService/GetSender":            {"read a sender", true},
	"SenderService/ListSenders":          {"listed senders", true},
	"SenderService/UpdateSender":         {"changed a sender", false},
	"SenderService/DeleteSender":         {"removed a sender", false},
	"SenderService/TestSender":           {"tested a sender", false},
	"RouteService/CreateRuleSet":         {"made a route rule set", false},
	"RouteService/GetRuleSet":            {"read a route rule set", true},
	"RouteService/ListRuleSets":          {"listed route rule sets", true},
	"RouteService/ActivateRuleSet":       {"activated a route rule set", false},
	"RouteService/ExplainRoute":          {"explained a route", true},
	"RouteService/DryRunRoutes":          {"tried the routes", true},
	"RouteService/GetRouteHits":          {"read the route hits", true},

	// Storage, replicas and transfers.
	"StorageService/CreateStorage":          {"added a storage", false},
	"StorageService/GetStorage":             {"read a storage", true},
	"StorageService/ListStorages":           {"listed storages", true},
	"StorageService/UpdateStorage":          {"changed a storage", false},
	"StorageService/DeleteStorage":          {"removed a storage", false},
	"StorageService/TestStorage":            {"tested a storage", false},
	"ReplicaService/ListReplicas":           {"listed replicas", true},
	"ReplicaService/AttachReplica":          {"attached a replica", false},
	"ReplicaService/DetachReplica":          {"detached a replica", false},
	"ReplicaService/BackfillReplica":        {"filled a replica", false},
	"ReplicaService/Repair":                 {"started a repair", false},
	"ReplicaService/Recall":                 {"recalled data from the archive tier", false},
	"ReplicaService/SwitchStorage":          {"switched a storage", false},
	"ReplicaService/VerifySample":           {"verified a sample", true},
	"TransferService/CreateTransfer":        {"started a transfer", false},
	"TransferService/GetTransfer":           {"read a transfer", true},
	"TransferService/ListTransfers":         {"listed transfers", true},
	"TransferService/GetTransferProvenance": {"read where instances came from", true},

	// Retention and holds.
	"RetentionService/CreateRetentionRule": {"added a retention rule", false},
	"RetentionService/GetRetentionRule":    {"read a retention rule", true},
	"RetentionService/ListRetentionRules":  {"listed retention rules", true},
	"RetentionService/UpdateRetentionRule": {"changed a retention rule", false},
	"RetentionService/DeleteRetentionRule": {"removed a retention rule", false},
	"RetentionService/ListDueStudies":      {"listed studies due", true},
	"RetentionService/Dispose":             {"disposed of studies", false},
	"RetentionService/ConfirmClock":        {"confirmed the clock", false},
	"RetentionService/PlaceHold":           {"placed a hold", false},
	"RetentionService/ReleaseHold":         {"released a hold", false},
	"RetentionService/GetHold":             {"read a hold", true},
	"RetentionService/ListHolds":           {"listed holds", true},

	// Settings and tenants.
	"SettingsService/GetSetting":             {"read a setting", true},
	"SettingsService/SetSetting":             {"set a setting", false},
	"SettingsService/UnsetSetting":           {"unset a setting", false},
	"SettingsService/ListSettings":           {"listed settings", true},
	"SettingsService/ListSettingDefinitions": {"listed what each setting is", true},
	"TenantService/CreateTenant":             {"made a tenant", false},
	"TenantService/GetTenant":                {"read a tenant", true},
	"TenantService/ListTenants":              {"listed tenants", true},
	"TenantService/DeleteTenant":             {"removed a tenant", false},
	"TenantService/ReclaimTenant":            {"reclaimed a tenant", false},
	"TenantService/RestoreTenant":            {"restored a removed tenant", false},

	// Webhooks.
	"WebhookService/CreateWebhook":         {"made a webhook", false},
	"WebhookService/GetWebhook":            {"read a webhook", true},
	"WebhookService/ListWebhooks":          {"listed webhooks", true},
	"WebhookService/UpdateWebhook":         {"changed a webhook", false},
	"WebhookService/DeleteWebhook":         {"deleted a webhook", false},
	"WebhookService/RotateWebhookSecret":   {"renewed a webhook's secret", false},
	"WebhookService/PauseWebhook":          {"paused a webhook", false},
	"WebhookService/ResumeWebhook":         {"resumed a webhook", false},
	"WebhookService/SkipWebhookEvent":      {"skipped a webhook event", false},
	"WebhookService/TestWebhook":           {"tested a webhook", false},
	"WebhookService/ListWebhookDeliveries": {"read a webhook's deliveries", true},

	// Nodes, their queries and retrieves.
	"NodeService/CreateNode":  {"added a node", false},
	"NodeService/GetNode":     {"read a node", true},
	"NodeService/ListNodes":   {"listed nodes", true},
	"NodeService/UpdateNode":  {"changed a node", false},
	"NodeService/DeleteNode":  {"removed a node", false},
	"NodeService/EchoNode":    {"tried a node", false},
	"NodeService/Query":       {"queried a node", true},
	"NodeService/Retrieve":    {"started a retrieve from a node", false},
	"JobService/GetJobReport": {"read a job's report", true},

	// The worklist, whose values never reach the log: the step's id and its
	// modality only.
	"WorklistService/CreateStep": {"scheduled a worklist step", false},
	"WorklistService/UpdateStep": {"changed a worklist step", false},
	"WorklistService/CancelStep": {"canceled a worklist step", false},
	"WorklistService/GetStep":    {"read a worklist step's values", true},
	"WorklistService/ListSteps":  {"listed the worklist", true},

	// The patients and studies prepared before their files arrive: the
	// record's id, never a label or a UID.
	"PreparedService/CreatePreparedPatient": {"prepared a patient before its files arrive", false},
	"PreparedService/CreatePreparedStudy":   {"prepared a study before its files arrive", false},
	"PreparedService/GetPreparedPatient":    {"read a prepared patient", true},
	"PreparedService/GetPreparedStudy":      {"read a prepared study", true},
	"PreparedService/ListPreparedPatients":  {"listed the prepared patients", true},
	"PreparedService/ListPreparedStudies":   {"listed the prepared studies", true},
	"PreparedService/UpdatePreparedPatient": {"changed a prepared patient", false},
	"PreparedService/UpdatePreparedStudy":   {"changed a prepared study", false},
	"PreparedService/RemovePreparedPatient": {"removed a prepared patient", false},
	"PreparedService/RemovePreparedStudy":   {"removed a prepared study", false},

	// HTTP routes, by their pattern.
	"GET /metrics": {"read the metrics", true},
	"GET /tenants/{tenant}/instances/{patient}/{study}/{series}/{instance}": {"downloaded a file", true},
	"GET /tenants/{tenant}/export":                                          {"exported files", true},
	"GET /tenants/{tenant}/dicom-web/{rest...}":                             {"read by DICOMweb", true},
	"GET /study-links/{tenant}/{token}/dicom-web/{rest...}":                 {"read by a study link", true},
	"GET /tenants/{tenant}/wado":                                            {"read by WADO-URI", true},
	"GET /study-links/{tenant}/{token}/wado":                                {"read by a study link (WADO-URI)", true},
	"POST /tenants/{tenant}/dicom-web/{rest...}":                            {"stored by DICOMweb (STOW-RS)", false},

	// What a DICOM peer asked of a receiver: a query (Query/Retrieve or the
	// worklist), a retrieve, an MPPS report (PS3.4 Annex F), a storage
	// commitment (Annex J) and its report, and an association refused.
	"dimse.CFind":        {"searched by DICOM (C-FIND: Query/Retrieve or worklist)", true},
	"dimse.CMove":        {"sent by DICOM (C-MOVE)", true},
	"dimse.CGet":         {"sent by DICOM (C-GET)", true},
	"dimse.NCreate":      {"took a modality's MPPS (N-CREATE)", false},
	"dimse.NSet":         {"took a change of a modality's MPPS (N-SET)", false},
	"dimse.NAction":      {"took a storage commitment request (N-ACTION)", false},
	"dimse.NEventReport": {"reported a storage commitment (N-EVENT-REPORT)", false},
	"dimse.Associate":    {"asked for a DICOM association", true},
	// A rejection note (IHE IOCM) a receiver took, applied or ignored.
	"dimse.Rejection": {"took a rejection note by DICOM", false},
	"stow.Rejection":  {"took a rejection note by DICOMweb", false},

	// Steps the server takes by itself.
	"scrub.schedule":                         {"scheduled a scrub", false},
	"backup.schedule":                        {"made a scheduled backup", false},
	"backup.remove":                          {"removed an old scheduled backup", false},
	"backup.found":                           {"found a missing scheduled backup again", false},
	"reception.ended":                        {"finished receiving a study", false},
	"reception.files_dropped":                {"dropped files by a discard rule", false},
	"server/started":                         {"started serving", false},
	"server/stopped":                         {"began to stop serving", false},
	"scrub.request":                          {"asked for a scrub", false},
	"correction.profile_rerun":               {"re-ran a profile", false},
	"correction.delete_batch":                {"deleted data in a batch", false},
	"correction.rejection":                   {"deleted data a rejection note named", false},
	"correction.rejection_withdrawn":         {"undid a delete of a withdrawn rejection note", false},
	"correction.rejection_narrowed":          {"narrowed a rejection's delete of a series to its last instance", false},
	"transfer.delete_source":                 {"deleted a transfer's source", false},
	"send.masked_stopped":                    {"stopped a masked key's send to a sender no longer allowed", false},
	"retention.dispose":                      {"disposed of a study (retention)", false},
	"hold.adopt":                             {"adopted a hold", false},
	"storage.switch":                         {"switched a storage", false},
	"repair.object":                          {"repaired an object", false},
	"repair.automatic":                       {"started a repair on its own", false},
	"search.backfill_automatic":              {"started a search backfill on its own, after an upgrade", false},
	"prepared.end":                           {"ended a prepared patient or study that was not filled", false},
	"AuditRetention":                         {"pruned the audit log (retention)", false},
	"access.AuditWriter":                     {"dropped audit entries under load", false},
	"nopacs init":                            {"set the installation up", false},
	"nopacs tenant import":                   {"imported a tenant", false},
	"nopacs-server key rotate":               {"rotated the installation key file", false},
	"nopacs backup restore":                  {"restored a backup", false},
	"nopacs backup restore --reconcile-only": {"reconciled after a restore", false},
	"nopacs.registry/CreateTenantStarted":    {"began making a tenant", false},
	"nopacs.registry/CreateTenantDiscarded":  {"removed what a failed tenant creation left", false},
	"nopacs.registry/SetTenantState":         {"changed a tenant's state", false},
}

// methodOf is what an entry's method did: its words from the table, or its
// raw name, counted as a change, when the table does not know it.
func methodOf(raw string) methodWords {
	name := output.Method(raw)
	if w, ok := auditMethods[name]; ok {
		return w
	}
	if name == "" {
		return methodWords{words: "an unnamed call"}
	}
	return methodWords{words: name}
}

// auditKind words what an entry was: a read, a change, or a refusal of one.
func auditKind(e *v1.AuditEntry) string {
	what := "a change"
	if methodOf(e.GetMethod()).read {
		what = "a read"
	}
	if e.GetOutcome() == v1.AuditOutcome_AUDIT_OUTCOME_REFUSED {
		return "a refusal of " + what
	}
	return what
}

// outcomeMeaning says in a sentence what an outcome means for what was asked.
func outcomeMeaning(o v1.AuditOutcome) string {
	switch o {
	case v1.AuditOutcome_AUDIT_OUTCOME_DONE:
		return "the server did what was asked"
	case v1.AuditOutcome_AUDIT_OUTCOME_REFUSED:
		return "the server refused it before doing anything"
	case v1.AuditOutcome_AUDIT_OUTCOME_FAILED:
		return "the server tried and did not finish"
	}
	return ""
}

// serverUser is the local user the server records for a step it takes by
// itself.
const serverUser = "server"

// whoShort names who made a request for a list's cell: the key's holder when
// it is known, else its id; "the server" for a step it took by itself; the
// local operator's user; "no caller" when the request carried neither, as a
// call refused before it was authenticated does.
func whoShort(e *v1.AuditEntry, names map[string]string) string {
	switch {
	case e.GetKeyId() != "":
		if n := strings.TrimSpace(names[e.GetKeyId()]); n != "" {
			return n
		}
		return e.GetKeyId()
	case e.GetLocalUserId() == serverUser:
		return "the server"
	case e.GetLocalUserId() != "":
		return "user " + e.GetLocalUserId()
	}
	return "no caller"
}

// SPDX-License-Identifier: Apache-2.0

// Package api_test checks rules of the API contract that buf lint cannot
// express, by reading the descriptors compiled into the generated Go code.
package api_test

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	// Imported for its side effect: it registers the nopacs.v1 files in
	// protoregistry.GlobalFiles.
	_ "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The package whose messages are checked.
const contractPackage = "nopacs.v1"

// secretFields are the only fields through which a secret crosses the API: a
// secret never appears in an API answer, except a key's secret once, when it
// is made, so that a log or a client's history cannot leak one. Each must be
// marked debug_redact, which the server's redactor reads, and no other field
// may be.
var secretFields = []string{
	"nopacs.v1.CreateKeyResponse.secret",
	"nopacs.v1.CreateTenantRequest.database_address",
	// The address of a removed Postgres tenant's database, given again to
	// restore it: it holds the database password as a create's does.
	"nopacs.v1.RestoreTenantRequest.database_address",
	"nopacs.v1.RotateKeyResponse.secret",
	"nopacs.v1.S3Storage.secret_access_key",
	"nopacs.v1.StowSender.credential",
	"nopacs.v1.TenantExportSummary.transfer_key",
	"nopacs.v1.CreateWebhookResponse.secret",
	"nopacs.v1.RotateWebhookSecretResponse.secret",
	"nopacs.v1.DicomwebNode.credential",
	// A FHIR server's bearer credential, sent in with a webhook.
	"nopacs.v1.Webhook.credential",
	"nopacs.v1.CreateWebhookRequest.credential",
	// A download link fetches an instance with no key until it ends.
	"nopacs.v1.DownloadLink.url",
	// A download package's link and its token are shown once, when the
	// package is made, and fetch the package with no key until it ends.
	"nopacs.v1.CreatePackageResponse.token",
	"nopacs.v1.PackagePart.url",
	// A study link's token, and the DICOMweb root whose path holds it, open
	// a study with no key until the link ends; both are shown once.
	"nopacs.v1.CreateStudyLinkResponse.token",
	"nopacs.v1.CreateStudyLinkResponse.link_path",
	// A key request's code ties the request to the person who reads it out
	// to the admin; it is told only to the asker and typed only by the
	// admin. The hash of the asker's secret is kept by the server, but no
	// log, event or audit entry may hold it either.
	"nopacs.v1.RequestKeyRequest.hash",
	"nopacs.v1.RequestKeyResponse.code",
	"nopacs.v1.KeyRequestStatusResponse.code",
	"nopacs.v1.ApproveKeyRequestRequest.code",
}

// patientDataFields are the fields through which a file's values cross the
// API in a trial run of a profile, a route explanation or an edit preview:
// the caller's own data (a file it sent, or a held file it may read),
// answered only to it; the values an edit gives, the values a route
// comparison saw and the values of a search facet, read from archived
// files; the terms of a profile's text lists, which may be names, and
// their checksum; the issuer of a Patient ID, whose fields identify the
// population a patient belongs to; and the paths of an
// import under its root and an import's inline map, since a folder or file
// name in a tree a site kept, or a patient's label in its map, can be a
// patient's name, and the contract answers them only to an operator. Each must be marked debug_redact, so the server's redactor
// removes them before anything is logged, as it removes a secret.
var patientDataFields = []string{
	"nopacs.v1.TrialElement.after",
	"nopacs.v1.TrialElement.before",
	"nopacs.v1.TrialFile.content",
	"nopacs.v1.TrialFile.name",
	"nopacs.v1.CodeRequest.value",
	"nopacs.v1.LookupEntry.value",
	"nopacs.v1.TrialResult.name",
	"nopacs.v1.ImportReceiver.map_file",
	"nopacs.v1.ImportJob.path",
	"nopacs.v1.ImportJob.map_file",
	"nopacs.v1.ImportJob.map_csv",
	"nopacs.v1.ImportFile.path",
	"nopacs.v1.ImportUnit.folder",
	"nopacs.v1.QuarantinedFile.import_path",
	"nopacs.v1.TextList.terms",
	"nopacs.v1.TextListSummary.sha256",
	"nopacs.v1.EditChange.value",
	"nopacs.v1.SearchRequest.query",
	// A saved search's condition is a search's, kept; its description is a
	// person's free text, which may name a patient.
	"nopacs.v1.SavedSearch.query",
	"nopacs.v1.SavedSearch.description",
	"nopacs.v1.SaveSearchRequest.query",
	"nopacs.v1.SaveSearchRequest.description",
	"nopacs.v1.SendBatchJob.query",
	// A change of topics by search's condition, as a batch send's.
	"nopacs.v1.ChangeTopicsBySearchRequest.query",
	"nopacs.v1.TopicsBatchJob.query",
	"nopacs.v1.EditPreviewAttribute.old_value",
	"nopacs.v1.EditPreviewAttribute.new_value",
	"nopacs.v1.PatientIDIssuer.issuer",
	"nopacs.v1.PatientIDIssuer.universal_entity_id",
	"nopacs.v1.PatientIDIssuer.universal_entity_id_type",
	"nopacs.v1.PatientIDIssuer.identifier_type_code",
	"nopacs.v1.IssuerDesignator.local_namespace_entity_id",
	"nopacs.v1.IssuerDesignator.universal_entity_id",
	"nopacs.v1.IssuerDesignator.universal_entity_id_type",
	"nopacs.v1.IssuerCode.code_value",
	"nopacs.v1.IssuerCode.coding_scheme_designator",
	"nopacs.v1.IssuerCode.long_code_value",
	"nopacs.v1.IssuerCode.urn_code_value",
	"nopacs.v1.ExplainRouteRequest.file",
	"nopacs.v1.DecidingComparison.values",
	// A test of a naming rule names the caller's own sample values, and
	// answers the labels and parts made of them.
	"nopacs.v1.NamingSample.values",
	"nopacs.v1.NamingResult.patient_label",
	"nopacs.v1.NamingResult.study_label",
	"nopacs.v1.NamingResult.series_label",
	"nopacs.v1.NamingResult.parts",
	"nopacs.v1.FacetValue.value",
	// A node's answers are original values, and a query's condition and a
	// retrieve's selection name what the caller already holds of a patient:
	// answered to an operator only, never logged or recorded.
	"nopacs.v1.QueryRequest.condition",
	"nopacs.v1.QueryAttribute.value",
	"nopacs.v1.RetrieveRequest.study_instance_uids",
	"nopacs.v1.RetrieveRequest.condition",
	// A worklist step is an order's values as its system holds them,
	// never de-identified: written by a writer, answered to an operator
	// only, never logged or recorded.
	"nopacs.v1.WorklistStep.attributes",
	"nopacs.v1.WorklistStep.study_instance_uid",
	"nopacs.v1.WorklistStep.scheduled_start_date",
	"nopacs.v1.WorklistStep.scheduled_start_time",
	"nopacs.v1.CreateStepRequest.attributes",
	"nopacs.v1.CreateStepResponse.study_instance_uid",
	"nopacs.v1.UpdateStepRequest.attributes",
	// A prepared study's own UID is what its files will carry, before any
	// de-identification: kept as digests, answered to its maker alone and
	// only when the server made it, never logged or recorded.
	"nopacs.v1.CreatePreparedStudyRequest.study_instance_uid",
	"nopacs.v1.CreatePreparedStudyResponse.study_instance_uid",
}

// textFields lists every field of the contract that carries free text: each
// string or bytes field, and each map with string or bytes keys or values.
// A secret can only travel in such a field. A field added to the contract
// that is not listed here fails the test, so adding one is a deliberate act:
// whoever lists it has decided it carries no secret, or that it is one of
// secretFields.
var textFields = []string{
	// scope.proto
	"nopacs.v1.Scope.tenant",

	// access.proto
	"nopacs.v1.Key.id",
	"nopacs.v1.Key.holder",
	"nopacs.v1.Grant.key_id",
	"nopacs.v1.LocalOperator.user_id",
	"nopacs.v1.CreateKeyRequest.holder",
	"nopacs.v1.CreateKeyRequest.idempotency_key",
	"nopacs.v1.CreateKeyResponse.secret",
	"nopacs.v1.GetKeyRequest.id",
	"nopacs.v1.ListKeysRequest.page_token",
	"nopacs.v1.ListKeysRequest.id_prefix",
	"nopacs.v1.ListKeysResponse.next_page_token",
	"nopacs.v1.RevokeKeyRequest.id",
	"nopacs.v1.SetGrantRequest.key_id",
	"nopacs.v1.ListGrantsRequest.key_id",
	"nopacs.v1.ListGrantsRequest.page_token",
	"nopacs.v1.ListGrantsResponse.next_page_token",
	"nopacs.v1.UnsetGrantRequest.key_id",
	"nopacs.v1.Key.networks",
	"nopacs.v1.Key.client_cert_sha256",
	"nopacs.v1.Key.last_use_address",
	"nopacs.v1.Key.successor_id",
	"nopacs.v1.CreateKeyRequest.networks",
	"nopacs.v1.CreateKeyRequest.client_cert_sha256",
	"nopacs.v1.RotateKeyRequest.id",
	"nopacs.v1.RotateKeyResponse.secret",
	"nopacs.v1.ExtendKeyRequest.id",
	"nopacs.v1.SetKeyRulesRequest.id",
	"nopacs.v1.SetKeyRulesRequest.networks",
	"nopacs.v1.SetKeyRulesRequest.client_cert_sha256",
	// A block of failed calls names an address or a key's id, never the
	// key itself: the id is read as KeyObject reads it, so a whole key
	// sent in its place is refused and never repeated.
	"nopacs.v1.Block.address",
	"nopacs.v1.Block.key_id",
	"nopacs.v1.LiftBlockRequest.address",
	"nopacs.v1.LiftBlockRequest.key_id",
	// A key request as an admin lists it and as its asker writes it: ids,
	// a tenant's name, an address, a page token, a refusal's reason, and
	// what the asker claims of itself (holder, justification), never its
	// secret, which never leaves the asker, nor the code.
	"nopacs.v1.KeyRequest.id",
	"nopacs.v1.KeyRequest.tenant",
	"nopacs.v1.KeyRequest.holder",
	"nopacs.v1.KeyRequest.justification",
	"nopacs.v1.KeyRequest.address",
	"nopacs.v1.KeyRequest.decided_by",
	"nopacs.v1.KeyRequest.reason",
	"nopacs.v1.RequestKeyRequest.tenant",
	"nopacs.v1.RequestKeyRequest.holder",
	"nopacs.v1.RequestKeyRequest.justification",
	"nopacs.v1.RequestKeyRequest.hash",
	"nopacs.v1.RequestKeyResponse.id",
	"nopacs.v1.RequestKeyResponse.code",
	"nopacs.v1.KeyRequestStatusResponse.code",
	"nopacs.v1.KeyRequestStatusResponse.tenant",
	"nopacs.v1.KeyRequestStatusResponse.reason",
	"nopacs.v1.ListKeyRequestsRequest.tenant",
	"nopacs.v1.ListKeyRequestsRequest.page_token",
	"nopacs.v1.ListKeyRequestsResponse.next_page_token",
	"nopacs.v1.ApproveKeyRequestRequest.id",
	"nopacs.v1.ApproveKeyRequestRequest.code",
	"nopacs.v1.ApproveKeyRequestRequest.holder",
	"nopacs.v1.ApproveKeyRequestRequest.networks",
	"nopacs.v1.ApproveKeyRequestRequest.client_cert_sha256",
	"nopacs.v1.RefuseKeyRequestRequest.id",
	"nopacs.v1.RefuseKeyRequestRequest.tenant",
	"nopacs.v1.RefuseKeyRequestRequest.reason",

	// audit.proto
	"nopacs.v1.AuditEntry.id",
	"nopacs.v1.AuditEntry.key_id",
	"nopacs.v1.AuditEntry.local_user_id",
	"nopacs.v1.AuditEntry.client_address",
	"nopacs.v1.AuditEntry.method",
	"nopacs.v1.AuditEntry.tenant",
	"nopacs.v1.AuditEntry.object",
	"nopacs.v1.AuditEntry.request_id",
	"nopacs.v1.AuditEntry.details",
	"nopacs.v1.AuditEntry.reason",
	"nopacs.v1.AuditEntry.client_run",
	"nopacs.v1.ListAuditEntriesRequest.key_id",
	"nopacs.v1.ListAuditEntriesRequest.page_token",
	"nopacs.v1.ListAuditEntriesRequest.request_id",
	// A label path of the archive and a method's name, both checked
	// against their rules before use.
	"nopacs.v1.ListAuditEntriesRequest.object_prefix",
	"nopacs.v1.ListAuditEntriesRequest.method",
	"nopacs.v1.ListAuditEntriesResponse.next_page_token",

	// settings.proto
	"nopacs.v1.Setting.name",
	"nopacs.v1.Setting.value",
	// A definition is the server's own catalog; its values are a setting's,
	// which never holds a password or a key, and the paths of the secret
	// ones are shown as GetSetting shows them.
	"nopacs.v1.SettingDefinition.name",
	"nopacs.v1.SettingDefinition.default_value",
	"nopacs.v1.SettingDefinition.minimum",
	"nopacs.v1.SettingDefinition.maximum",
	"nopacs.v1.SettingDefinition.choices",
	"nopacs.v1.SettingDefinition.off_value",
	"nopacs.v1.SettingDefinition.off_meaning",
	"nopacs.v1.SettingDefinition.meaning",
	"nopacs.v1.SettingDefinition.installation_value",
	"nopacs.v1.SettingDefinition.tenant_value",
	"nopacs.v1.GetSettingRequest.name",
	"nopacs.v1.UnsetSettingRequest.name",
	"nopacs.v1.ListSettingsRequest.page_token",
	"nopacs.v1.ListSettingsResponse.next_page_token",

	// tenant.proto
	"nopacs.v1.Tenant.name",
	"nopacs.v1.Tenant.state_reason",
	"nopacs.v1.GetTenantResponse.server_public_url",
	"nopacs.v1.CreateTenantRequest.name",
	"nopacs.v1.CreateTenantRequest.database_address",
	"nopacs.v1.GetTenantRequest.name",
	"nopacs.v1.ListTenantsRequest.page_token",
	"nopacs.v1.ListTenantsResponse.next_page_token",
	"nopacs.v1.DeleteTenantRequest.name",
	"nopacs.v1.DeleteTenantRequest.confirm_name",
	"nopacs.v1.RestoreTenantRequest.name",
	// A tenant id, as a removal's entry records it.
	"nopacs.v1.RestoreTenantRequest.tenant_id",
	"nopacs.v1.RestoreTenantRequest.database_address",
	// What a restore found: the id, the database's location as a tenant's
	// data_location shows it (a path or a schema, never an address), and
	// each storage's name and the problem the owner check named, which
	// holds no credential.
	"nopacs.v1.TenantRestoreFound.tenant_id",
	"nopacs.v1.TenantRestoreFound.data_location",
	// What the check of an older copy covered, in the server's words, with
	// at most the times of the removals it used.
	"nopacs.v1.TenantRestoreFound.copy_check",
	"nopacs.v1.TenantRestoreStorage.name",
	"nopacs.v1.TenantRestoreStorage.problem",
	"nopacs.v1.DeleteTenantResponse.data_location",

	// quarantine.proto
	"nopacs.v1.Caller.calling_ae_title",
	"nopacs.v1.Caller.called_ae_title",
	"nopacs.v1.Caller.address",
	"nopacs.v1.QuarantinedFile.id",
	"nopacs.v1.QuarantinedFile.details",
	"nopacs.v1.QuarantinedFile.receiver",
	"nopacs.v1.QuarantinedFile.reception",
	"nopacs.v1.QuarantinedFile.sha256",
	"nopacs.v1.QuarantinedFile.kept_sha256",
	"nopacs.v1.QuarantinedFile.sop_class_uid",
	"nopacs.v1.QuarantinedFile.sop_instance_uid",
	"nopacs.v1.QuarantinedFile.study_instance_uid",
	"nopacs.v1.QuarantinedFile.series_instance_uid",
	"nopacs.v1.QuarantinedFile.transfer_syntax_uid",
	"nopacs.v1.QuarantinedFile.release_reception",
	"nopacs.v1.QuarantinedFile.reject_reason",
	"nopacs.v1.QuarantinedFile.release_reason",
	"nopacs.v1.QuarantinedFile.released_from",
	"nopacs.v1.QuarantinedFile.release_receiver",
	"nopacs.v1.ListQuarantinedFilesRequest.tenant",
	"nopacs.v1.ListQuarantinedFilesRequest.receiver",
	"nopacs.v1.ListQuarantinedFilesRequest.reception",
	"nopacs.v1.ListQuarantinedFilesRequest.page_token",
	"nopacs.v1.ListQuarantinedFilesRequest.study_instance_uid",
	"nopacs.v1.ListQuarantinedFilesRequest.sop_instance_uid",
	// A held file's cause (a fixed word of the server's) and its device:
	// a device's values, folded, never a person's.
	"nopacs.v1.ListQuarantinedFilesRequest.cause",
	"nopacs.v1.ListQuarantinedFilesRequest.device_manufacturer",
	"nopacs.v1.ListQuarantinedFilesRequest.device_model",
	"nopacs.v1.ListQuarantinedFilesRequest.device_station",
	"nopacs.v1.QuarantinedFile.device_manufacturer",
	"nopacs.v1.QuarantinedFile.device_model",
	"nopacs.v1.QuarantinedFile.device_station",
	"nopacs.v1.ListQuarantinedFilesResponse.next_page_token",
	"nopacs.v1.GetQuarantinedFileRequest.tenant",
	"nopacs.v1.GetQuarantinedFileRequest.id",
	"nopacs.v1.GetQuarantinedFileResponse.header_json",
	"nopacs.v1.ReleaseQuarantinedFileRequest.tenant",
	"nopacs.v1.ReleaseQuarantinedFileRequest.id",
	"nopacs.v1.ReleaseQuarantinedFileRequest.receiver",
	"nopacs.v1.RejectQuarantinedFileRequest.tenant",
	"nopacs.v1.RejectQuarantinedFileRequest.id",
	"nopacs.v1.RejectQuarantinedFileRequest.reason",
	// A decision on many held files: the person's reason, the keyed digest
	// of a preview (a MAC, no secret), ids and the server's fixed phrases.
	"nopacs.v1.DecideQuarantinedFilesRequest.tenant",
	"nopacs.v1.DecideQuarantinedFilesRequest.reason",
	"nopacs.v1.DecideQuarantinedFilesRequest.confirm",
	"nopacs.v1.DecideQuarantinedFilesResponse.confirm",
	"nopacs.v1.QuarantineDecideFailure.id",
	"nopacs.v1.QuarantineDecideFailure.message",
	"nopacs.v1.ReleaseQuarantinedFileRequest.reason",

	// reception.proto
	"nopacs.v1.Reception.id",
	"nopacs.v1.Reception.receiver",
	"nopacs.v1.Reception.study_instance_uid",
	"nopacs.v1.Reception.patient_label",
	"nopacs.v1.Reception.study_label",
	"nopacs.v1.Reception.storage",
	"nopacs.v1.Reception.failure",
	"nopacs.v1.Reception.calling_ae_titles",
	"nopacs.v1.Reception.retry_of",
	"nopacs.v1.Reception.retry_reception",
	"nopacs.v1.Reception.discard_reason",
	"nopacs.v1.Reception.key_ids",
	"nopacs.v1.ReceptionSeries.label",
	"nopacs.v1.ReceptionSeries.series_instance_uid",
	"nopacs.v1.ReceptionArrival.id",
	"nopacs.v1.ListReceptionsRequest.tenant",
	"nopacs.v1.ListReceptionsRequest.key_id",
	"nopacs.v1.ListReceptionsRequest.receiver",
	"nopacs.v1.ListReceptionsRequest.study_instance_uid",
	"nopacs.v1.ListReceptionsRequest.page_token",
	"nopacs.v1.ListReceptionsResponse.next_page_token",
	"nopacs.v1.GetReceptionRequest.tenant",
	"nopacs.v1.GetReceptionRequest.id",
	"nopacs.v1.IngestSeries.id",
	"nopacs.v1.IngestSeries.label",
	"nopacs.v1.IngestSummary.profile",
	"nopacs.v1.StudyArrival.reception",
	"nopacs.v1.StudyArrival.receiver",
	"nopacs.v1.StudyArrival.failure",
	"nopacs.v1.StudyArrival.retry_of",
	"nopacs.v1.GetStudyIngestRequest.tenant",
	"nopacs.v1.GetStudyIngestRequest.patient_label",
	"nopacs.v1.GetStudyIngestRequest.study_label",
	"nopacs.v1.RetryReceptionRequest.tenant",
	"nopacs.v1.RetryReceptionRequest.id",
	"nopacs.v1.RetryReceptionRequest.receiver",
	"nopacs.v1.DiscardReceptionRequest.tenant",
	"nopacs.v1.DiscardReceptionRequest.id",
	"nopacs.v1.DiscardReceptionRequest.reason",

	// receiver.proto
	"nopacs.v1.Receiver.name",
	"nopacs.v1.Receiver.storage",
	"nopacs.v1.DimseReceiver.bind_address",
	"nopacs.v1.DimseReceiver.ae_title",
	"nopacs.v1.DimseReceiver.sop_classes",
	"nopacs.v1.DimseReceiver.transfer_syntaxes",
	"nopacs.v1.StowReceiver.key_ids",
	"nopacs.v1.CallerRule.calling_ae_title",
	"nopacs.v1.CallerRule.address_range",
	// A certificate's digest, which proves nothing to whoever reads it:
	// the private key stays with the caller.
	"nopacs.v1.CallerRule.certificate_sha256",
	"nopacs.v1.ReceiverTls.certificate_file",
	"nopacs.v1.ReceiverTls.private_key_file",
	"nopacs.v1.ReceiverTls.client_ca_file",
	"nopacs.v1.NamingRule.patient",
	"nopacs.v1.NamingRule.study",
	"nopacs.v1.NamingRule.series",
	"nopacs.v1.NamingRule.preset",
	// An extractor's attribute and pattern, a preset's name and sentence:
	// what a person writes into a rule, never a file's value.
	"nopacs.v1.NamingExtractor.attribute",
	"nopacs.v1.NamingExtractor.pattern",
	"nopacs.v1.NamingPreset.name",
	"nopacs.v1.NamingPreset.description",
	"nopacs.v1.ListNamingPresetsRequest.tenant",
	"nopacs.v1.TestNamingRequest.tenant",
	"nopacs.v1.TestNamingRequest.receiver",
	"nopacs.v1.NamingSample.values",
	"nopacs.v1.NamingResult.patient_label",
	"nopacs.v1.NamingResult.study_label",
	"nopacs.v1.NamingResult.series_label",
	// The label, keyword and fixed fault word a quarantine record names.
	"nopacs.v1.NamingResult.fault_label",
	"nopacs.v1.NamingResult.fault_attribute",
	"nopacs.v1.NamingResult.fault",
	"nopacs.v1.NamingResult.parts",
	"nopacs.v1.NamingFault.field",
	"nopacs.v1.NamingFault.fault",
	"nopacs.v1.NamingFault.fix",
	"nopacs.v1.ReceiverHealth.detail",
	// A refused caller's own AE title and host: what it sent, no secret.
	"nopacs.v1.RefusedCaller.calling_ae_title",
	"nopacs.v1.RefusedCaller.address",
	"nopacs.v1.RefusedCaller.service",
	"nopacs.v1.CreateReceiverRequest.tenant",
	"nopacs.v1.GetReceiverRequest.tenant",
	"nopacs.v1.GetReceiverRequest.name",
	"nopacs.v1.ListReceiversRequest.tenant",
	"nopacs.v1.ListReceiversRequest.page_token",
	"nopacs.v1.ListReceiversResponse.next_page_token",
	"nopacs.v1.UpdateReceiverRequest.tenant",
	"nopacs.v1.DeleteReceiverRequest.tenant",
	"nopacs.v1.DeleteReceiverRequest.name",

	// monitor.proto
	"nopacs.v1.StorageStatus.storage",
	"nopacs.v1.ReceiverStatus.receiver",
	"nopacs.v1.TenantStatus.tenant",
	"nopacs.v1.TenantStatus.event_cursor",
	"nopacs.v1.GetStatusRequest.page_token",
	"nopacs.v1.GetStatusResponse.next_page_token",
	"nopacs.v1.AssociationFailed.receiver",
	"nopacs.v1.AssociationFailed.sop_classes",
	"nopacs.v1.QrRefused.receiver",
	"nopacs.v1.CommitmentRequested.receiver",
	"nopacs.v1.CommitmentRequested.commitment",
	"nopacs.v1.CommitmentRequested.sender",
	"nopacs.v1.CommitmentAnswered.receiver",
	"nopacs.v1.CommitmentAnswered.commitment",
	"nopacs.v1.CommitmentAnswered.sender",
	"nopacs.v1.CommitmentRefused.receiver",
	"nopacs.v1.ReceptionStepReached.reception",
	"nopacs.v1.ReceptionStepReached.receiver",
	"nopacs.v1.ReceptionStepReached.patient_label",
	"nopacs.v1.ReceptionStepReached.study_label",
	"nopacs.v1.ReceptionStepReached.retry_of",
	"nopacs.v1.ReceptionProgressed.reception",
	"nopacs.v1.ReceptionProgressed.receiver",
	"nopacs.v1.StudySettled.reception",
	"nopacs.v1.StudySettled.receiver",
	"nopacs.v1.StudySettled.patient_label",
	"nopacs.v1.StudySettled.study_label",
	"nopacs.v1.StudySettled.retry_of",
	"nopacs.v1.FileQuarantined.file",
	"nopacs.v1.FileQuarantined.reception",
	"nopacs.v1.FileQuarantined.receiver",
	"nopacs.v1.QuarantineDecided.file",
	"nopacs.v1.QuarantineDecided.release_reception",
	"nopacs.v1.ReceiverHealthChanged.receiver",
	"nopacs.v1.StorageSpaceChanged.storage",
	"nopacs.v1.FramesAdded.patient_label",
	"nopacs.v1.FramesAdded.study_label",
	"nopacs.v1.FramesAdded.series_label",
	"nopacs.v1.Event.cursor",
	"nopacs.v1.Event.tenant",
	"nopacs.v1.WatchKeepAlive.cursor",
	"nopacs.v1.WatchKeepAlive.tenant_cursors",
	"nopacs.v1.WatchKeepAlive.unanswered_tenants",
	"nopacs.v1.WatchRequest.cursor",
	"nopacs.v1.WatchRequest.tenant_cursors",

	// storage.proto
	"nopacs.v1.Storage.name",
	"nopacs.v1.StorageUses.receivers",
	"nopacs.v1.StorageUses.routing_receivers",
	"nopacs.v1.StorageUses.replicas",
	"nopacs.v1.DirectoryStorage.root",
	"nopacs.v1.DirectoryStorage.path",
	"nopacs.v1.S3Storage.endpoint",
	"nopacs.v1.S3Storage.region",
	"nopacs.v1.S3Storage.bucket",
	"nopacs.v1.S3Storage.prefix",
	"nopacs.v1.S3Storage.access_key_id",
	"nopacs.v1.S3Storage.secret_access_key",
	"nopacs.v1.CreateStorageRequest.tenant",
	"nopacs.v1.GetStorageRequest.tenant",
	"nopacs.v1.GetStorageRequest.name",
	"nopacs.v1.ListStoragesRequest.tenant",
	"nopacs.v1.ListStoragesRequest.page_token",
	"nopacs.v1.ListStoragesResponse.next_page_token",
	"nopacs.v1.UpdateStorageRequest.tenant",
	"nopacs.v1.DeleteStorageRequest.tenant",
	"nopacs.v1.DeleteStorageRequest.name",
	"nopacs.v1.TestStorageRequest.tenant",
	"nopacs.v1.TestStorageRequest.name",

	// The stable ids of patients, studies and series, wherever a message
	// answers or takes one: random (a kind prefix and 16 characters of
	// base32), never a value of the data, so they carry no secret.
	"nopacs.v1.SeriesMarker.series_id",
	"nopacs.v1.SeriesMarker.study_id",
	"nopacs.v1.SeriesMarker.patient_id",
	"nopacs.v1.CatalogChanged.series_id",
	"nopacs.v1.CatalogChanged.study_id",
	"nopacs.v1.CatalogChanged.patient_id",
	"nopacs.v1.CorrectionTarget.id",
	"nopacs.v1.CreateTransferRequest.id",
	"nopacs.v1.DeidJob.id",
	"nopacs.v1.FramesAdded.series_id",
	"nopacs.v1.FramesAdded.study_id",
	"nopacs.v1.FramesAdded.patient_id",
	"nopacs.v1.GetInstanceMetadataRequest.id",
	"nopacs.v1.GetSeriesMetadataRequest.id",
	"nopacs.v1.GetSeriesRequest.id",
	"nopacs.v1.GetStudyIngestRequest.id",
	"nopacs.v1.GetStudyRequest.id",
	"nopacs.v1.GetPatientRequest.id",
	"nopacs.v1.HoldTarget.id",
	"nopacs.v1.ListHoldsRequest.patient_id",
	"nopacs.v1.ListSeriesRequest.study_id",
	"nopacs.v1.ListSeriesRequest.patient_id",
	"nopacs.v1.ListStudiesRequest.patient_id",
	"nopacs.v1.MakeLinksRequest.id",
	"nopacs.v1.MergeRequest.id",
	"nopacs.v1.MergeRequest.into_patient_id",
	"nopacs.v1.MoveRequest.id",
	"nopacs.v1.MoveRequest.to_patient_id",
	"nopacs.v1.MppsChanged.study_id",
	"nopacs.v1.MppsChanged.patient_id",
	"nopacs.v1.ReadFilesRequest.id",
	"nopacs.v1.RecallRequest.id",
	"nopacs.v1.ReceptionStepReached.study_id",
	"nopacs.v1.ReceptionStepReached.patient_id",
	"nopacs.v1.RetentionDue.study_id",
	"nopacs.v1.RetentionDue.patient_id",
	"nopacs.v1.Series.id",
	"nopacs.v1.Series.study_id",
	"nopacs.v1.Series.patient_id",
	"nopacs.v1.SearchInstance.series_id",
	"nopacs.v1.SearchInstance.study_id",
	"nopacs.v1.SearchInstance.patient_id",
	"nopacs.v1.ScrubFindingChanged.series_id",
	"nopacs.v1.ScrubFindingChanged.study_id",
	"nopacs.v1.ScrubFindingChanged.patient_id",
	"nopacs.v1.SendJob.id",
	"nopacs.v1.SendTarget.id",
	"nopacs.v1.Study.id",
	"nopacs.v1.Study.patient_id",
	"nopacs.v1.StudyCompleted.study_id",
	"nopacs.v1.StudyCompleted.patient_id",
	"nopacs.v1.StudyMoved.from_patient_id",
	"nopacs.v1.StudyMoved.study_id",
	"nopacs.v1.StudyMoved.to_patient_id",
	"nopacs.v1.StudySettled.study_id",
	"nopacs.v1.StudySettled.patient_id",
	"nopacs.v1.Patient.id",
	"nopacs.v1.PatientMerged.from_patient_id",
	"nopacs.v1.PatientMerged.to_patient_id",

	// catalog.proto
	"nopacs.v1.Patient.label",
	"nopacs.v1.Study.patient_label",
	"nopacs.v1.Study.label",
	"nopacs.v1.Study.study_instance_uid",
	"nopacs.v1.Study.study_date",
	"nopacs.v1.Study.modalities",
	"nopacs.v1.Study.storage",
	"nopacs.v1.Study.receiver",
	"nopacs.v1.Study.study_description",
	"nopacs.v1.Series.patient_label",
	"nopacs.v1.Series.study_label",
	"nopacs.v1.Series.label",
	"nopacs.v1.Series.series_instance_uid",
	"nopacs.v1.Series.modality",
	"nopacs.v1.Series.series_description",
	"nopacs.v1.Series.storage",
	"nopacs.v1.Series.manifest_sha256",
	"nopacs.v1.Series.receiver",
	"nopacs.v1.Series.protocol_name",
	"nopacs.v1.Series.body_part_examined",
	"nopacs.v1.Series.manufacturer",
	"nopacs.v1.Series.image_type",
	"nopacs.v1.MaskNotice.changes",
	"nopacs.v1.MaskNotice.kept",
	"nopacs.v1.MaskNotice.text",
	"nopacs.v1.SearchInstance.patient_label",
	"nopacs.v1.SearchInstance.study_label",
	"nopacs.v1.SearchInstance.series_label",
	"nopacs.v1.SearchInstance.series_instance_uid",
	"nopacs.v1.SearchInstance.sop_instance_uid",
	"nopacs.v1.SearchInstance.sop_class_uid",
	"nopacs.v1.ListPatientsRequest.tenant",
	"nopacs.v1.ListPatientsRequest.label_prefix",
	"nopacs.v1.ListPatientsRequest.page_token",
	"nopacs.v1.ListPatientsResponse.next_page_token",
	"nopacs.v1.GetPatientRequest.tenant",
	"nopacs.v1.GetPatientRequest.patient_label",
	"nopacs.v1.ListStudiesRequest.tenant",
	"nopacs.v1.ListStudiesRequest.patient_label",
	"nopacs.v1.ListStudiesRequest.label_prefix",
	"nopacs.v1.ListStudiesRequest.study_date_start",
	"nopacs.v1.ListStudiesRequest.study_date_end",
	"nopacs.v1.ListStudiesRequest.modality",
	"nopacs.v1.ListStudiesRequest.receiver",
	"nopacs.v1.ListStudiesRequest.page_token",
	"nopacs.v1.ListStudiesResponse.next_page_token",
	"nopacs.v1.GetStudyRequest.tenant",
	"nopacs.v1.GetStudyRequest.patient_label",
	"nopacs.v1.GetStudyRequest.study_label",
	"nopacs.v1.ListSeriesRequest.tenant",
	"nopacs.v1.ListSeriesRequest.patient_label",
	"nopacs.v1.ListSeriesRequest.study_label",
	"nopacs.v1.ListSeriesRequest.label_prefix",
	"nopacs.v1.ListSeriesRequest.modality",
	"nopacs.v1.ListSeriesRequest.series_description_prefix",
	"nopacs.v1.ListSeriesRequest.receiver",
	"nopacs.v1.ListSeriesRequest.page_token",
	"nopacs.v1.ListSeriesResponse.next_page_token",
	"nopacs.v1.GetSeriesRequest.tenant",
	"nopacs.v1.GetSeriesRequest.patient_label",
	"nopacs.v1.GetSeriesRequest.study_label",
	"nopacs.v1.GetSeriesRequest.series_label",
	"nopacs.v1.BatchGetPatientsRequest.tenant",
	"nopacs.v1.BatchGetPatientsRequest.ids",
	"nopacs.v1.BatchGetStudiesRequest.tenant",
	"nopacs.v1.BatchGetStudiesRequest.ids",

	// metadata.proto
	"nopacs.v1.InstanceMetadata.instance_id",
	"nopacs.v1.InstanceMetadata.sop_instance_uid",
	"nopacs.v1.InstanceMetadata.dicom_json",
	"nopacs.v1.InstanceMetadata.transfer_syntax_uid",
	"nopacs.v1.GetSeriesMetadataRequest.tenant",
	"nopacs.v1.GetSeriesMetadataRequest.patient_label",
	"nopacs.v1.GetSeriesMetadataRequest.study_label",
	"nopacs.v1.GetSeriesMetadataRequest.series_label",
	"nopacs.v1.GetSeriesMetadataRequest.page_token",
	"nopacs.v1.GetSeriesMetadataResponse.next_page_token",
	"nopacs.v1.GetSeriesMetadataResponse.manifest_sha256",
	"nopacs.v1.GetInstanceMetadataRequest.tenant",
	"nopacs.v1.GetInstanceMetadataRequest.patient_label",
	"nopacs.v1.GetInstanceMetadataRequest.study_label",
	"nopacs.v1.GetInstanceMetadataRequest.series_label",
	"nopacs.v1.GetInstanceMetadataRequest.instance_id",

	// data.proto
	"nopacs.v1.SeriesMarker.patient_label",
	"nopacs.v1.SeriesMarker.study_label",
	"nopacs.v1.SeriesMarker.series_label",
	"nopacs.v1.SeriesMarker.manifest_sha256",
	"nopacs.v1.ArchivedFile.instance_id",
	"nopacs.v1.ReadPosition.study_label",
	"nopacs.v1.ReadPosition.series_label",
	"nopacs.v1.ReadPosition.instance_id",
	"nopacs.v1.ReadFilesRequest.instance_id",
	"nopacs.v1.ArchivedFile.key",
	"nopacs.v1.ArchivedFile.sha256",
	"nopacs.v1.ArchivedFile.sop_instance_uid",
	"nopacs.v1.ArchivedFile.patient_label",
	"nopacs.v1.ArchivedFile.study_label",
	"nopacs.v1.ArchivedFile.series_label",
	"nopacs.v1.FileChunk.data",
	"nopacs.v1.ReadFilesRequest.tenant",
	"nopacs.v1.ReadFilesRequest.patient_label",
	"nopacs.v1.ReadFilesRequest.study_label",
	"nopacs.v1.ReadFilesRequest.series_label",
	"nopacs.v1.MakeLinksRequest.tenant",
	"nopacs.v1.MakeLinksRequest.patient_label",
	"nopacs.v1.MakeLinksRequest.study_label",
	"nopacs.v1.MakeLinksRequest.series_label",
	"nopacs.v1.MakeLinksRequest.instance_id",
	"nopacs.v1.MakeLinksRequest.page_token",
	"nopacs.v1.DownloadLink.instance_id",
	"nopacs.v1.DownloadLink.url",
	"nopacs.v1.DownloadLink.sha256",
	"nopacs.v1.MakeLinksResponse.next_page_token",

	// download.proto: a package's references, its search and its path template
	// are the caller's own words about data it may read, kept as a request
	// and shown to it; no field holds a secret but the token and the link,
	// marked above, and an audit entry keeps their count and shape only.
	"nopacs.v1.CreatePackageRequest.tenant",
	"nopacs.v1.CreatePackageRequest.references",
	"nopacs.v1.CreatePackageRequest.exclude",
	"nopacs.v1.CreatePackageRequest.search",
	"nopacs.v1.CreatePackageRequest.dataset",
	"nopacs.v1.CreatePackageRequest.path_template",
	"nopacs.v1.CreatePackageRequest.description",
	"nopacs.v1.CreatePackageRequest.transfer_syntax",
	"nopacs.v1.PlanPackageRequest.tenant",
	"nopacs.v1.PlanPackageRequest.references",
	"nopacs.v1.PlanPackageRequest.exclude",
	"nopacs.v1.PlanPackageRequest.search",
	"nopacs.v1.PlanPackageRequest.dataset",
	"nopacs.v1.PlanPackageRequest.path_template",
	"nopacs.v1.PlanPackageRequest.description",
	"nopacs.v1.PlanPackageRequest.transfer_syntax",
	"nopacs.v1.PackageLeftOut.reference",
	"nopacs.v1.PackageLeftOut.reason",
	"nopacs.v1.DownloadChanged.package_id",
	"nopacs.v1.DownloadPackage.id",
	"nopacs.v1.DownloadPackage.path_template",
	"nopacs.v1.DownloadPackage.description",
	"nopacs.v1.DownloadPackage.gone_reason",
	"nopacs.v1.DownloadPackage.key_id",
	"nopacs.v1.PackagePart.url",
	"nopacs.v1.CreatePackageResponse.token",
	"nopacs.v1.GetPackageRequest.tenant",
	"nopacs.v1.GetPackageRequest.id",
	"nopacs.v1.ListPackagesRequest.tenant",
	"nopacs.v1.ListPackagesRequest.key_id",
	"nopacs.v1.ListPackagesRequest.page_token",
	"nopacs.v1.ListPackagesResponse.next_page_token",
	"nopacs.v1.RevokePackageRequest.tenant",
	"nopacs.v1.RevokePackageRequest.id",

	// study_link.proto: a link is named by its id, its study by the archive's
	// labels, stable id and Study Instance UID, as every read of the catalog
	// answers them; the token and the path that holds it are marked above.
	"nopacs.v1.CreateStudyLinkRequest.tenant",
	"nopacs.v1.CreateStudyLinkRequest.study",
	"nopacs.v1.CreateStudyLinkRequest.study_uid",
	"nopacs.v1.CreateStudyLinkRequest.description",
	"nopacs.v1.StudyLink.id",
	"nopacs.v1.StudyLink.study",
	"nopacs.v1.StudyLink.study_uid",
	"nopacs.v1.StudyLink.study_id",
	"nopacs.v1.StudyLink.description",
	"nopacs.v1.StudyLink.key_id",
	"nopacs.v1.CreateStudyLinkResponse.token",
	"nopacs.v1.CreateStudyLinkResponse.link_path",
	"nopacs.v1.CreateStudyLinkResponse.tenant_path",
	"nopacs.v1.GetStudyLinkRequest.tenant",
	"nopacs.v1.GetStudyLinkRequest.id",
	"nopacs.v1.ListStudyLinksRequest.tenant",
	"nopacs.v1.ListStudyLinksRequest.key_id",
	"nopacs.v1.ListStudyLinksRequest.study",
	"nopacs.v1.ListStudyLinksRequest.page_token",
	"nopacs.v1.ListStudyLinksResponse.next_page_token",
	"nopacs.v1.RevokeStudyLinkRequest.tenant",
	"nopacs.v1.RevokeStudyLinkRequest.id",
	"nopacs.v1.StudyLinkChanged.link_id",

	// dataset.proto: a snapshot is named by its id; its members by the UIDs,
	// the patient's stable id and the checksums every read of the catalog
	// answers the same caller; its description is a person's words, withheld
	// from a masked key that may not read all of it.
	"nopacs.v1.CreateDatasetRequest.tenant",
	"nopacs.v1.CreateDatasetRequest.description",
	"nopacs.v1.CreateDatasetRequest.search",
	"nopacs.v1.CreateDatasetRequest.uids",
	"nopacs.v1.Dataset.id",
	"nopacs.v1.Dataset.description",
	"nopacs.v1.Dataset.digest",
	"nopacs.v1.Dataset.key_id",
	"nopacs.v1.DatasetMember.sop_instance_uid",
	"nopacs.v1.DatasetMember.series_uid",
	"nopacs.v1.DatasetMember.study_uid",
	"nopacs.v1.DatasetMember.patient_id",
	"nopacs.v1.DatasetMember.sha256",
	"nopacs.v1.DatasetMember.profile",
	"nopacs.v1.GetDatasetRequest.tenant",
	"nopacs.v1.GetDatasetRequest.id",
	"nopacs.v1.ListDatasetsRequest.tenant",
	"nopacs.v1.ListDatasetsRequest.page_token",
	"nopacs.v1.ListDatasetsResponse.next_page_token",
	"nopacs.v1.ListDatasetMembersRequest.tenant",
	"nopacs.v1.ListDatasetMembersRequest.id",
	"nopacs.v1.ListDatasetMembersRequest.page_token",
	"nopacs.v1.ListDatasetMembersResponse.next_page_token",
	"nopacs.v1.ResolveDatasetRequest.tenant",
	"nopacs.v1.ResolveDatasetRequest.id",
	"nopacs.v1.ResolveDatasetRequest.page_token",
	"nopacs.v1.ResolvedDatasetMember.correction",
	"nopacs.v1.ResolvedDatasetMember.detail",
	"nopacs.v1.ResolveDatasetResponse.next_page_token",
	"nopacs.v1.DeleteDatasetRequest.tenant",
	"nopacs.v1.DeleteDatasetRequest.id",

	// profile.proto: a profile is configuration a person writes; no field
	// carries a secret or a value read from a file.
	"nopacs.v1.ProfileVersionRef.name",
	"nopacs.v1.ProfileDocument.bases",
	"nopacs.v1.ProfileDocument.description",
	"nopacs.v1.ProfileRule.name",
	"nopacs.v1.ProfileRule.reason",
	"nopacs.v1.ProfileSelector.tag",
	"nopacs.v1.ProfileSelector.keyword",
	"nopacs.v1.ProfileSelector.group",
	"nopacs.v1.ProfileSelector.vr",
	"nopacs.v1.ProfileSelector.path",
	"nopacs.v1.CodeRequest.value",
	"nopacs.v1.LookupEntry.value",
	"nopacs.v1.CodeRequest.tenant",
	"nopacs.v1.CodeRequest.attribute",
	"nopacs.v1.CodeResponse.attribute",
	"nopacs.v1.CodeResponse.code",
	"nopacs.v1.PatientLabelCode.receiver",
	"nopacs.v1.PatientLabelCode.patient_label",
	"nopacs.v1.LookupTableCode.table",
	"nopacs.v1.LookupTableCode.code",
	"nopacs.v1.ImportLookupCodesRequest.tenant",
	"nopacs.v1.ImportLookupCodesRequest.table",
	"nopacs.v1.LookupEntry.code",
	"nopacs.v1.ImportLookupCodesResponse.table",
	"nopacs.v1.ListLookupTablesRequest.tenant",
	"nopacs.v1.ListLookupTablesRequest.page_token",
	"nopacs.v1.ListLookupTablesResponse.next_page_token",
	"nopacs.v1.LookupTable.name",
	"nopacs.v1.DescribeProfileRequest.tenant",
	"nopacs.v1.DescribeProfileResponse.checksum",
	"nopacs.v1.DescribeProfileResponse.notes",
	"nopacs.v1.ProfileClassEffect.action",
	"nopacs.v1.ProfileClassEffect.elements",
	"nopacs.v1.ProfileMethod.withheld",
	"nopacs.v1.ProfileMethod.method_values",
	"nopacs.v1.ProfileMethod.identity_removed",
	"nopacs.v1.ProfileMethod.temporal_modified",
	"nopacs.v1.MethodCode.value",
	"nopacs.v1.MethodCode.scheme",
	"nopacs.v1.MethodCode.meaning",
	"nopacs.v1.DeidJob.profile",
	"nopacs.v1.DeidJob.patient_label",
	"nopacs.v1.DeidJob.study_label",
	"nopacs.v1.DeidJob.series_label",
	"nopacs.v1.JobTally.key",
	"nopacs.v1.ValuePatternSelector.pattern",
	"nopacs.v1.ValuePatternSelector.vr",
	"nopacs.v1.RedactAction.pattern",
	"nopacs.v1.RedactAction.replacement",
	"nopacs.v1.PrivateElement.creator",
	"nopacs.v1.PrivateElement.group",
	"nopacs.v1.PrivateElement.element",
	"nopacs.v1.ContentItemSelector.scheme",
	"nopacs.v1.ContentItemSelector.value",
	"nopacs.v1.ContentItemSelector.value_type",
	"nopacs.v1.ProfileCondition.equals",
	"nopacs.v1.ProfileCondition.prefix",
	"nopacs.v1.ProfileCondition.pattern",
	"nopacs.v1.ReplaceAction.constant",
	"nopacs.v1.ReplaceAction.template",
	"nopacs.v1.SetAction.constant",
	"nopacs.v1.SetAction.template",
	"nopacs.v1.LookupAction.table",
	"nopacs.v1.PixelRule.name",
	"nopacs.v1.PixelRule.reason",
	"nopacs.v1.ExpandedProfile.bases",
	"nopacs.v1.ExpandedRule.origin",
	"nopacs.v1.ExpandedRule.vrs",
	"nopacs.v1.ExpandedPixelRule.origin",
	"nopacs.v1.ProfileVersion.name",
	"nopacs.v1.ProfileVersion.checksum",
	"nopacs.v1.ProfileVersion.created_by_key_id",
	"nopacs.v1.ProfileVersion.note",
	"nopacs.v1.ProfileSummary.name",
	"nopacs.v1.ProfileProblem.rule_name",
	"nopacs.v1.ProfileProblem.field",
	"nopacs.v1.ProfileProblem.code",
	"nopacs.v1.ProfileProblem.message",
	"nopacs.v1.ProfileBase.name",
	"nopacs.v1.ProfileBase.unavailable_reason",
	"nopacs.v1.ProfileBase.description",
	"nopacs.v1.CreateProfileVersionRequest.tenant",
	"nopacs.v1.CreateProfileVersionRequest.name",
	"nopacs.v1.CreateProfileVersionRequest.note",
	"nopacs.v1.GetProfileVersionRequest.tenant",
	"nopacs.v1.GetProfileVersionRequest.name",
	"nopacs.v1.ListProfilesRequest.tenant",
	"nopacs.v1.ListProfilesRequest.page_token",
	"nopacs.v1.ListProfilesResponse.next_page_token",
	"nopacs.v1.ListProfileVersionsRequest.tenant",
	"nopacs.v1.ListProfileVersionsRequest.name",
	"nopacs.v1.ListProfileVersionsRequest.page_token",
	"nopacs.v1.ListProfileVersionsResponse.next_page_token",
	"nopacs.v1.ValidateProfileRequest.tenant",
	"nopacs.v1.ValidateProfileResponse.checksum",

	// profile.proto, trial runs and explanations: a file a caller sends,
	// its name, and the values before and after are the caller's own data,
	// listed in patientDataFields too; the rest is a profile's words and
	// the server's.
	"nopacs.v1.ProfileVersionName.name",
	"nopacs.v1.TrialFile.name",
	"nopacs.v1.TrialFile.content",
	"nopacs.v1.TrialReception.receiver",
	"nopacs.v1.TrialReception.calling_ae_title",
	"nopacs.v1.TrialReception.called_ae_title",
	"nopacs.v1.TryProfileRequest.tenant",
	"nopacs.v1.TryProfileRequest.quarantine_records",
	"nopacs.v1.TryProfileResponse.checksum",
	"nopacs.v1.TryProfileResponse.reception_refusal",
	"nopacs.v1.TrialResult.name",
	"nopacs.v1.TrialResult.quarantine_record",
	"nopacs.v1.TrialResult.reason",
	"nopacs.v1.TrialResult.cause",
	"nopacs.v1.TrialResult.path",
	"nopacs.v1.TrialResult.rule",
	"nopacs.v1.TrialResult.receiver",
	"nopacs.v1.TrialElement.path",
	"nopacs.v1.TrialElement.keyword",
	"nopacs.v1.TrialElement.vr",
	"nopacs.v1.TrialElement.action",
	"nopacs.v1.TrialElement.rule_name",
	"nopacs.v1.TrialElement.origin",
	"nopacs.v1.TrialElement.reason",
	"nopacs.v1.TrialElement.before",
	"nopacs.v1.TrialElement.after",
	// A file's pixel work: fixed words (risk cause, action, JPEG marker
	// names) and a profile's rule and base names, never a file's value.
	"nopacs.v1.TrialPixels.risk_cause",
	"nopacs.v1.TrialPixels.rule",
	"nopacs.v1.TrialPixels.origin",
	"nopacs.v1.TrialPixels.action",
	"nopacs.v1.TrialPixels.segments_removed",
	// An overlay group cleared: four hexadecimal digits of a group number.
	"nopacs.v1.TrialOverlayCleared.group",
	"nopacs.v1.TrialCount.key",
	"nopacs.v1.ExplainProfileRequest.tenant",
	"nopacs.v1.ExplainProfileRequest.quarantine_record",
	"nopacs.v1.ExplainProfileResponse.checksum",
	"nopacs.v1.ExplainProfileResponse.refusal",
	"nopacs.v1.ExplainProfileResponse.refusal_path",
	"nopacs.v1.ExplainedElement.path",
	"nopacs.v1.ExplainedElement.keyword",
	"nopacs.v1.ExplainedElement.vr",
	"nopacs.v1.ExplainedElement.action",
	"nopacs.v1.ExplainedElement.rule_name",
	"nopacs.v1.ExplainedElement.origin",
	"nopacs.v1.ExplainedElement.reason",
	"nopacs.v1.ExplainedElement.selected_by",
	"nopacs.v1.ExplainedCandidate.rule_name",
	"nopacs.v1.ExplainedCandidate.origin",
	"nopacs.v1.ExplainedCandidate.selected_by",
	"nopacs.v1.ExplainedCandidate.why_not",
	"nopacs.v1.DiffProfileVersionsRequest.tenant",
	"nopacs.v1.DiffProfileVersionsRequest.name",
	"nopacs.v1.DiffProfileVersionsRequest.to_name",
	"nopacs.v1.DiffProfileVersionsResponse.bases_added",
	"nopacs.v1.DiffProfileVersionsResponse.bases_removed",
	"nopacs.v1.ProfileRuleChange.origin",

	// sender.proto: a sender's configuration is what a person writes; the
	// credential is the one secret, listed in secretFields too.
	"nopacs.v1.Sender.name",
	"nopacs.v1.DimseSender.host",
	"nopacs.v1.DimseSender.called_ae_title",
	"nopacs.v1.DimseSender.calling_ae_title",
	"nopacs.v1.StowSender.url",
	"nopacs.v1.StowSender.username",
	"nopacs.v1.StowSender.header_name",
	"nopacs.v1.StowSender.credential",
	// Transfer syntax UIDs, checked as UIDs: no secret.
	"nopacs.v1.StowSender.accepted_syntaxes",
	"nopacs.v1.SenderTls.ca_file",
	"nopacs.v1.SenderTls.certificate_file",
	"nopacs.v1.SenderTls.private_key_file",
	"nopacs.v1.SenderTls.server_name",
	"nopacs.v1.SenderHealth.detail",
	"nopacs.v1.SenderTestResult.detail",
	"nopacs.v1.CreateSenderRequest.tenant",
	"nopacs.v1.GetSenderRequest.tenant",
	"nopacs.v1.GetSenderRequest.name",
	"nopacs.v1.ListSendersRequest.tenant",
	"nopacs.v1.ListSendersRequest.page_token",
	"nopacs.v1.ListSendersResponse.next_page_token",
	"nopacs.v1.UpdateSenderRequest.tenant",
	"nopacs.v1.DeleteSenderRequest.tenant",
	"nopacs.v1.DeleteSenderRequest.name",
	"nopacs.v1.TestSenderRequest.tenant",
	"nopacs.v1.TestSenderRequest.name",

	// job.proto: ids, labels, fixed phrases and the UIDs of a SOP class and
	// a transfer syntax, which name kinds of object, not a person.
	"nopacs.v1.SendJob.sender",
	"nopacs.v1.SendJob.patient_label",
	"nopacs.v1.SendJob.study_label",
	"nopacs.v1.SendJob.series_label",
	"nopacs.v1.SendJob.reception",
	"nopacs.v1.SendJob.receiver",
	"nopacs.v1.SendTarget.patient_label",
	"nopacs.v1.SendTarget.study_label",
	"nopacs.v1.SendTarget.series_label",
	"nopacs.v1.SendBatchJob.sender",
	"nopacs.v1.SendBatchJob.level",
	// A batch's condition, as a search's: its literals may be what a
	// person typed, so it is redacted and listed in patientDataFields.
	"nopacs.v1.SendBatchJob.query",
	"nopacs.v1.Job.id",
	"nopacs.v1.Job.reason",
	"nopacs.v1.Job.created_by_key_id",
	"nopacs.v1.Job.retry_of",
	"nopacs.v1.Job.retry_job",
	"nopacs.v1.JobFailure.instance_id",
	"nopacs.v1.JobFailure.patient_label",
	"nopacs.v1.JobFailure.study_label",
	"nopacs.v1.JobFailure.series_label",
	"nopacs.v1.JobFailure.sop_class_uid",
	"nopacs.v1.JobFailure.transfer_syntax_uid",
	"nopacs.v1.JobFailure.detail",
	"nopacs.v1.CreateJobRequest.tenant",
	"nopacs.v1.CreateJobRequest.idempotency_key",
	// A caller's own id for a retry, under the same rule as CreateJob's.
	"nopacs.v1.CreateStepRequest.idempotency_key",
	"nopacs.v1.GetJobRequest.tenant",
	"nopacs.v1.GetJobRequest.id",
	"nopacs.v1.ListJobsRequest.tenant",
	"nopacs.v1.ListJobsRequest.sender",
	"nopacs.v1.ListJobsRequest.page_token",
	"nopacs.v1.ListJobsResponse.next_page_token",
	"nopacs.v1.CancelJobRequest.tenant",
	"nopacs.v1.CancelJobRequest.id",
	"nopacs.v1.RetryJobRequest.tenant",
	"nopacs.v1.RetryJobRequest.id",
	"nopacs.v1.ListJobFailuresRequest.tenant",
	"nopacs.v1.ListJobFailuresRequest.id",
	"nopacs.v1.ListJobFailuresRequest.page_token",
	"nopacs.v1.ListJobFailuresResponse.next_page_token",

	// receiver.proto: the senders a receiver forwards to, by name.
	"nopacs.v1.Receiver.forward_to",

	// receiver.proto and quarantine.proto: a receiver's routes name a
	// route, a storage and senders; a release names a storage. The
	// conditions' texts are ProfileCondition's, listed with profile.proto.
	"nopacs.v1.Route.name",
	"nopacs.v1.Route.storage",
	"nopacs.v1.RouteForwardTo.senders",
	"nopacs.v1.ReleaseQuarantinedFileRequest.storage",
	"nopacs.v1.QuarantinedFile.release_storage",
	"nopacs.v1.TrialResult.route",

	// monitor.proto: the events and status of jobs and senders carry ids,
	// names and fixed phrases.
	"nopacs.v1.SenderStatus.sender",
	"nopacs.v1.JobStepReached.job",
	"nopacs.v1.JobStepReached.sender",
	"nopacs.v1.JobStepReached.receiver",
	"nopacs.v1.JobStepReached.reception",
	"nopacs.v1.JobStepReached.retry_of",
	"nopacs.v1.JobStepReached.reason",
	"nopacs.v1.JobProgressed.job",
	"nopacs.v1.JobProgressed.sender",
	"nopacs.v1.SenderHealthChanged.sender",

	// job.proto, scrub and rebuild jobs: a storage's name and a schema's
	// name, written by a person.
	"nopacs.v1.ScrubJob.storage",
	"nopacs.v1.RebuildJob.scratch_schema",

	// correction.proto: labels, ids, keys, lowercase hexadecimal checksums,
	// names, fixed phrases and a person's reason, which the contract says
	// never holds a value read from a file. An instance id and a key hold
	// a SOP Instance UID as received, as they do in data.proto.
	"nopacs.v1.CorrectionTarget.patient_label",
	"nopacs.v1.CorrectionTarget.study_label",
	"nopacs.v1.CorrectionTarget.series_label",
	"nopacs.v1.CorrectionTarget.instance_id",
	"nopacs.v1.PeerCopy.sender",
	"nopacs.v1.DeletePreview.storages",
	"nopacs.v1.DeletePreview.jobs",
	"nopacs.v1.DeletePreview.confirm",
	"nopacs.v1.DeletePreview.held_after_purge",
	"nopacs.v1.DeletePreview.blocked_by_corrections",
	"nopacs.v1.HeldValue.value",
	"nopacs.v1.Correction.id",
	"nopacs.v1.Correction.to_label",
	"nopacs.v1.Correction.quarantined_file",
	"nopacs.v1.Correction.reason",
	"nopacs.v1.Correction.created_by_key_id",
	"nopacs.v1.Correction.state_reason",
	"nopacs.v1.Correction.old_sha256",
	"nopacs.v1.Correction.new_sha256",
	"nopacs.v1.Correction.undo_reason",
	"nopacs.v1.DeleteRequest.tenant",
	"nopacs.v1.DeleteRequest.reason",
	"nopacs.v1.DeleteRequest.confirm",
	"nopacs.v1.RelabelRequest.tenant",
	"nopacs.v1.RelabelRequest.to_label",
	"nopacs.v1.RelabelRequest.reason",
	"nopacs.v1.ReplaceRequest.tenant",
	"nopacs.v1.ReplaceRequest.quarantined_file",
	"nopacs.v1.ReplaceRequest.reason",
	"nopacs.v1.ListCorrectionsRequest.tenant",
	"nopacs.v1.ListCorrectionsRequest.page_token",
	"nopacs.v1.ListCorrectionsResponse.next_page_token",
	"nopacs.v1.GetCorrectionRequest.tenant",
	"nopacs.v1.GetCorrectionRequest.id",
	"nopacs.v1.UndoCorrectionRequest.tenant",
	"nopacs.v1.UndoCorrectionRequest.id",
	"nopacs.v1.UndoCorrectionRequest.reason",
	"nopacs.v1.PurgeCorrectionRequest.tenant",
	"nopacs.v1.PurgeCorrectionRequest.id",
	"nopacs.v1.AllowArrivalsRequest.tenant",
	"nopacs.v1.AllowArrivalsRequest.id",
	"nopacs.v1.AllowArrivalsRequest.reason",
	"nopacs.v1.ScrubFinding.id",
	"nopacs.v1.ScrubFinding.storage",
	"nopacs.v1.ScrubFinding.key",
	"nopacs.v1.ScrubFinding.patient_label",
	"nopacs.v1.ScrubFinding.study_label",
	"nopacs.v1.ScrubFinding.series_label",
	"nopacs.v1.ScrubFinding.instance_id",
	"nopacs.v1.ScrubFinding.expected_sha256",
	"nopacs.v1.ScrubFinding.found_sha256",
	"nopacs.v1.ScrubFinding.job",
	"nopacs.v1.ScrubFinding.clear_job",
	"nopacs.v1.ListScrubFindingsRequest.tenant",
	"nopacs.v1.ListScrubFindingsRequest.storage",
	"nopacs.v1.ListScrubFindingsRequest.page_token",
	"nopacs.v1.ListScrubFindingsResponse.next_page_token",
	"nopacs.v1.StorageDisposition.storage",
	"nopacs.v1.StoragePurge.storage",
	"nopacs.v1.StoragePurge.why",
	"nopacs.v1.InstanceRef.instance_id",
	"nopacs.v1.ResolvedInstance.sha256",
	"nopacs.v1.ResolvedInstance.correction",
	"nopacs.v1.ResolvedInstance.patient_label",
	"nopacs.v1.ResolvedInstance.study_label",
	"nopacs.v1.ResolvedInstance.series_label",
	"nopacs.v1.ResolveInstancesRequest.tenant",

	// audit_seal.proto: digests, signatures, public keys and the encoded
	// form of entries that AuditService already answers; nothing here is a
	// secret, since a public key checks a signature and cannot make one.
	"nopacs.v1.AuditCheckpoint.tenant",
	"nopacs.v1.AuditCheckpoint.head",
	"nopacs.v1.AuditCheckpoint.previous_digest",
	"nopacs.v1.AuditCheckpoint.digest",
	"nopacs.v1.AuditCheckpoint.signature",
	"nopacs.v1.AuditCheckpoint.signed_text",
	"nopacs.v1.AuditPublicKey.public_key",
	"nopacs.v1.AuditPublicKey.public_key_pem",
	"nopacs.v1.AuditVerifyProblem.detail",
	"nopacs.v1.ListAuditCheckpointsRequest.page_token",
	"nopacs.v1.ListAuditCheckpointsResponse.next_page_token",
	"nopacs.v1.AuditExportHeader.installation_id",
	"nopacs.v1.AuditExportHeader.tenant",
	"nopacs.v1.AuditExportHeader.chain_before",
	"nopacs.v1.SealedAuditEntry.encoded",
	"nopacs.v1.SealedAuditEntry.chain",
	"nopacs.v1.GetAuditPublicKeyResponse.installation_id",
	"nopacs.v1.AuditSealStatus.last_digest",
	"nopacs.v1.VerifyAuditRequest.expected_checkpoint_digest",
	"nopacs.v1.AuditCheckpoint.installation_id",
	"nopacs.v1.AuditCheckpoint.log",
	"nopacs.v1.AuditPublicKey.installation_id",
	"nopacs.v1.AuditAnchor.log",
	"nopacs.v1.AuditAnchor.digest",
	"nopacs.v1.AuditExportHeader.log",

	// backup.proto: the encrypted bytes of a backup or an export (useless
	// without the installation key file or the transfer key), names,
	// formats and checksums. The transfer key is the one secret, listed in
	// secretFields too.
	"nopacs.v1.BackupSection.tenant",
	"nopacs.v1.BackupSection.sha256",
	"nopacs.v1.BackupSummary.format",
	"nopacs.v1.BackupSummary.installation_id",
	"nopacs.v1.BackupSummary.sha256",
	"nopacs.v1.CreateBackupResponse.data",
	"nopacs.v1.ExportTenantRequest.tenant",
	"nopacs.v1.TenantExportSummary.transfer_key",
	"nopacs.v1.ExportTenantResponse.data",
	"nopacs.v1.StorageOwner.storage",
	"nopacs.v1.BackupSection.event_history",
	// backup.proto and monitor.proto, the backups into the server's
	// directory: ids, a page token, the directory the setting
	// backup.directory holds (an administrator's alone), the file's name of
	// the installation's id and a time, its checksum, and a fixed phrase
	// for why a run is not whole, which names no path.
	"nopacs.v1.BackupRun.id",
	"nopacs.v1.BackupRun.directory",
	"nopacs.v1.BackupRun.file",
	"nopacs.v1.BackupRun.sha256",
	"nopacs.v1.BackupRun.reason",
	"nopacs.v1.ListBackupRunsRequest.page_token",
	"nopacs.v1.ListBackupRunsResponse.next_page_token",
	"nopacs.v1.BackupEnded.run",
	"nopacs.v1.BackupEnded.reason",
	"nopacs.v1.BackupSection.last_correction",
	"nopacs.v1.BackupSection.last_reception",
	"nopacs.v1.ReclaimTenantRequest.name",
	"nopacs.v1.ReinstateKeysRequest.key_ids",

	// monitor.proto: a tenant's scrub and seal status and the events of
	// scrubs and corrections carry ids, names, labels and digests.
	"nopacs.v1.ScrubSummary.job",
	"nopacs.v1.ScrubFindingChanged.finding",
	"nopacs.v1.ScrubFindingChanged.storage",
	"nopacs.v1.ScrubFindingChanged.patient_label",
	"nopacs.v1.ScrubFindingChanged.study_label",
	"nopacs.v1.ScrubFindingChanged.series_label",
	"nopacs.v1.ScrubFindingChanged.job",
	"nopacs.v1.CatalogChanged.correction",
	"nopacs.v1.CatalogChanged.patient_label",
	"nopacs.v1.CatalogChanged.study_label",
	"nopacs.v1.CatalogChanged.series_label",
	"nopacs.v1.CatalogChanged.to_label",
	"nopacs.v1.CatalogRebuilt.job",
	"nopacs.v1.TenantStatus.event_history",
	"nopacs.v1.WatchKeepAlive.event_history",
	"nopacs.v1.WatchKeepAlive.tenant_event_histories",

	// receiver.proto, job.proto and quarantine.proto, importing a
	// directory: names, ids, a pattern a person writes and fixed phrases;
	// and paths under an import root, which can hold a patient's name and
	// are listed in patientDataFields too.
	"nopacs.v1.ImportReceiver.root",
	"nopacs.v1.ImportReceiver.path_pattern",
	"nopacs.v1.ImportReceiver.map_file",
	"nopacs.v1.ImportReceiver.map_key_columns",
	"nopacs.v1.ImportReceiver.map_value_column",
	"nopacs.v1.ImportReceiver.map_key_parts",
	"nopacs.v1.ImportReceiver.map_gives",
	"nopacs.v1.ImportJob.map_key_columns",
	"nopacs.v1.ImportJob.map_value_column",
	"nopacs.v1.ImportJob.map_key_parts",
	"nopacs.v1.ImportJob.map_gives",
	"nopacs.v1.ImportJob.receiver",
	"nopacs.v1.ImportJob.path",
	"nopacs.v1.ImportJob.map_file",
	"nopacs.v1.ImportJob.map_csv",
	"nopacs.v1.ImportFile.path",
	"nopacs.v1.ImportFile.quarantined_file",
	"nopacs.v1.ImportFile.reception",
	"nopacs.v1.ImportFile.unit",
	"nopacs.v1.ImportFile.detail",
	"nopacs.v1.ImportUnit.id",
	"nopacs.v1.ImportUnit.folder",
	"nopacs.v1.ImportUnit.reason",
	"nopacs.v1.ListImportFilesRequest.tenant",
	"nopacs.v1.ListImportFilesRequest.id",
	"nopacs.v1.ListImportFilesRequest.unit",
	"nopacs.v1.ListImportFilesRequest.page_token",
	"nopacs.v1.ListImportFilesResponse.next_page_token",
	"nopacs.v1.ListImportUnitsRequest.tenant",
	"nopacs.v1.ListImportUnitsRequest.id",
	"nopacs.v1.ListImportUnitsRequest.page_token",
	"nopacs.v1.ListImportUnitsResponse.next_page_token",
	"nopacs.v1.QuarantinedFile.import_job",
	"nopacs.v1.QuarantinedFile.import_path",

	// storage.proto, replica.proto, job.proto and monitor.proto, replicas
	// and recalls: names of storages and receivers, ids, labels, fixed
	// phrases and lowercase hexadecimal checksums. A sampled object's key
	// and instance id hold a SOP Instance UID as received, as they do in
	// data.proto.
	"nopacs.v1.Storage.replica_of",
	"nopacs.v1.ReplicaStatus.replica",
	"nopacs.v1.ReplicaStatus.primary",
	"nopacs.v1.ReplicaStatus.backfill_job",
	"nopacs.v1.ListReplicasRequest.tenant",
	"nopacs.v1.ListReplicasRequest.primary",
	"nopacs.v1.ListReplicasRequest.page_token",
	"nopacs.v1.ListReplicasResponse.next_page_token",
	"nopacs.v1.AttachReplicaRequest.tenant",
	"nopacs.v1.AttachReplicaRequest.replica",
	"nopacs.v1.AttachReplicaRequest.primary",
	"nopacs.v1.DetachReplicaRequest.tenant",
	"nopacs.v1.DetachReplicaRequest.replica",
	"nopacs.v1.BackfillReplicaRequest.tenant",
	"nopacs.v1.BackfillReplicaRequest.replica",
	"nopacs.v1.RepairRequest.tenant",
	"nopacs.v1.RepairRequest.storage",
	"nopacs.v1.RepairRequest.from",
	"nopacs.v1.RepairRequest.findings",
	"nopacs.v1.RecallRequest.tenant",
	"nopacs.v1.RecallRequest.patient_label",
	"nopacs.v1.RecallRequest.study_label",
	"nopacs.v1.RecallRequest.series_label",
	"nopacs.v1.RecallRequest.storage",
	"nopacs.v1.RecallResponse.storages",
	"nopacs.v1.SwitchStorageRequest.tenant",
	"nopacs.v1.SwitchStorageRequest.primary",
	"nopacs.v1.SwitchStorageRequest.replica",
	"nopacs.v1.SwitchStorageResponse.blockers",
	"nopacs.v1.SwitchStorageResponse.receivers",
	"nopacs.v1.VerifySampleRequest.tenant",
	"nopacs.v1.VerifySampleRequest.storage",
	"nopacs.v1.SampledObject.key",
	"nopacs.v1.SampledObject.sha256",
	"nopacs.v1.SampledObject.instance_id",
	"nopacs.v1.SampledObject.patient_label",
	"nopacs.v1.SampledObject.study_label",
	"nopacs.v1.SampledObject.series_label",
	"nopacs.v1.RebuildJob.from_storage",
	"nopacs.v1.ReplicateJob.replica",
	"nopacs.v1.ReplicateJob.primary",
	"nopacs.v1.RepairJob.storage",
	"nopacs.v1.RepairJob.from",
	"nopacs.v1.RepairJob.findings",
	"nopacs.v1.StorageStatus.replica_of",
	"nopacs.v1.ReplicaBehind.replica",
	"nopacs.v1.ReplicaBehind.primary",
	"nopacs.v1.StorageSwitched.primary",
	"nopacs.v1.StorageSwitched.replica",

	// correction.proto, every copy and retention: storage, rule and hold
	// names and ids, and a person's reason for an override, which the
	// contract says never holds a value read from a file.
	"nopacs.v1.StorageDisposition.replica_of",
	"nopacs.v1.StoragePurge.replica_of",
	"nopacs.v1.DeletePreview.holds",
	"nopacs.v1.Correction.retention_rule",
	"nopacs.v1.Correction.override_reason",
	"nopacs.v1.DeleteRequest.override_reason",
	"nopacs.v1.ScrubFinding.replica_of",
	"nopacs.v1.ScrubFinding.repair_job",

	// retention.proto and monitor.proto, retention and holds: names of
	// rules, receivers, routes and storages, labels, ids, fixed phrases, a
	// confirm token (a digest) and a person's reasons, which the contract
	// says never hold a value read from a file.
	"nopacs.v1.RetentionSelector.receiver",
	"nopacs.v1.RetentionSelector.route",
	"nopacs.v1.RetentionSelector.storage",
	"nopacs.v1.RetentionRule.name",
	"nopacs.v1.DueStudy.patient_label",
	"nopacs.v1.DueStudy.study_label",
	"nopacs.v1.DueStudy.rule",
	"nopacs.v1.RetentionStudyChange.patient_label",
	"nopacs.v1.RetentionStudyChange.study_label",
	"nopacs.v1.RetentionStudyChange.rule",
	"nopacs.v1.ChosenStudy.patient_label",
	"nopacs.v1.ChosenStudy.study_label",
	"nopacs.v1.ChosenStudy.id",
	"nopacs.v1.RetentionStatus.pause_reason",
	"nopacs.v1.HoldTarget.patient_label",
	"nopacs.v1.HoldTarget.study_label",
	"nopacs.v1.HoldTarget.series_label",
	"nopacs.v1.Hold.id",
	"nopacs.v1.Hold.reason",
	"nopacs.v1.Hold.placed_by_key_id",
	"nopacs.v1.Hold.release_reason",
	"nopacs.v1.Hold.released_by_key_id",
	"nopacs.v1.Hold.storages",
	"nopacs.v1.CreateRetentionRuleRequest.tenant",
	"nopacs.v1.GetRetentionRuleRequest.tenant",
	"nopacs.v1.GetRetentionRuleRequest.name",
	"nopacs.v1.ListRetentionRulesRequest.tenant",
	"nopacs.v1.ListRetentionRulesRequest.page_token",
	"nopacs.v1.ListRetentionRulesResponse.next_page_token",
	"nopacs.v1.UpdateRetentionRuleRequest.tenant",
	"nopacs.v1.DeleteRetentionRuleRequest.tenant",
	"nopacs.v1.DeleteRetentionRuleRequest.name",
	"nopacs.v1.ListDueStudiesRequest.tenant",
	"nopacs.v1.ListDueStudiesRequest.rule",
	"nopacs.v1.ListDueStudiesRequest.page_token",
	"nopacs.v1.ListDueStudiesResponse.next_page_token",
	"nopacs.v1.DisposeRequest.tenant",
	"nopacs.v1.DisposeRequest.rule",
	"nopacs.v1.DisposeRequest.reason",
	"nopacs.v1.DisposeRequest.confirm",
	"nopacs.v1.DisposalPreview.rule",
	"nopacs.v1.DisposalPreview.confirm",
	"nopacs.v1.ConfirmClockRequest.reason",
	"nopacs.v1.ConfirmClockResponse.tenants",
	"nopacs.v1.Hold.storages_pending",
	"nopacs.v1.DisposeJob.rule",
	"nopacs.v1.DisposeJob.reason",
	"nopacs.v1.Correction.job",
	"nopacs.v1.Correction.copies_abandoned",
	"nopacs.v1.DetachReplicaRequest.abandon_reason",
	"nopacs.v1.RecallRequest.confirm",
	"nopacs.v1.RecallResponse.confirm",
	"nopacs.v1.SwitchStorageRequest.confirm",
	"nopacs.v1.SwitchStorageRequest.skip_reason",
	"nopacs.v1.SwitchStorageResponse.confirm",
	"nopacs.v1.StorageSwitched.refusal",
	"nopacs.v1.PlaceHoldRequest.tenant",
	"nopacs.v1.PlaceHoldRequest.reason",
	"nopacs.v1.ReleaseHoldRequest.tenant",
	"nopacs.v1.ReleaseHoldRequest.id",
	"nopacs.v1.ReleaseHoldRequest.reason",
	"nopacs.v1.GetHoldRequest.tenant",
	"nopacs.v1.GetHoldRequest.id",
	"nopacs.v1.ListHoldsRequest.tenant",
	"nopacs.v1.ListHoldsRequest.patient_label",
	"nopacs.v1.ListHoldsRequest.page_token",
	"nopacs.v1.ListHoldsResponse.next_page_token",
	"nopacs.v1.HoldChanged.hold",
	"nopacs.v1.HoldChanged.patient_label",
	"nopacs.v1.HoldChanged.study_label",
	"nopacs.v1.HoldChanged.series_label",

	// access.proto, the server's version and commit and a key's tenant:
	// fixed words and names.
	"nopacs.v1.ListKeysRequest.tenant",
	"nopacs.v1.WhoAmIResponse.server_version",
	"nopacs.v1.WhoAmIResponse.server_commit",

	// profile.proto, text lists, a trial run's receiver and the effective
	// profile of a receiver: names, checksums, fixed words and a profile's
	// own rule names, never a value read from a file. The terms of a list
	// and its checksum are listed in patientDataFields too, since a term may
	// be a person's name and a short list's checksum can be found by
	// hashing guesses.
	"nopacs.v1.TextList.name",
	"nopacs.v1.TextList.terms",
	"nopacs.v1.TextListSummary.name",
	"nopacs.v1.TextListSummary.sha256",
	"nopacs.v1.CleanAction.lists",
	"nopacs.v1.RedactAction.lists",
	"nopacs.v1.TextListChange.name",
	"nopacs.v1.DescribeProfileRequest.effective_receiver",
	"nopacs.v1.EffectiveElement.what",
	"nopacs.v1.EffectiveElement.action",
	"nopacs.v1.EffectiveElement.layer",
	"nopacs.v1.EffectiveElement.layer_profile",
	"nopacs.v1.EffectiveElement.rule_name",
	"nopacs.v1.EffectiveElement.origin",

	// receiver.proto, a receiver's namespace, the reasons a person gives for
	// forcing a profile, the receiver and profile a trial run names, and the
	// elements a profile version would change: names, tags, fixed words and a
	// person's reason, which the contract says never holds a value read from
	// a file.
	"nopacs.v1.Receiver.namespace",
	"nopacs.v1.UpdateReceiverRequest.force_reason",
	"nopacs.v1.TryReceiverProfileRequest.tenant",
	"nopacs.v1.TryReceiverProfileRequest.receiver",
	"nopacs.v1.TryReceiverProfileRequest.profile",
	"nopacs.v1.TryReceiverProfileResponse.profile",
	"nopacs.v1.ChangeElement.tag",
	"nopacs.v1.ChangeElement.action",
	"nopacs.v1.ChangeHold.reason",

	// job.proto, the reasons of de-identification and deletion jobs, the
	// attribute keywords a search backfill fills, and the ids of a job
	// that is paused or resumed.
	"nopacs.v1.DeidJob.reason",
	"nopacs.v1.DeleteBatchJob.reason",
	"nopacs.v1.SearchBackfillJob.fields",
	// A retrieve a receiver answered: its receiver, the requestor's AE title
	// and address, the sender it sent to and the level asked; and the
	// senders a receiver's Query/Retrieve block names.
	"nopacs.v1.QueryRetrieveJob.receiver",
	"nopacs.v1.QueryRetrieveJob.calling_ae_title",
	"nopacs.v1.QueryRetrieveJob.address",
	"nopacs.v1.QueryRetrieveJob.destination",
	"nopacs.v1.QueryRetrieveJob.level",
	"nopacs.v1.QueryRetrieve.destinations",
	"nopacs.v1.StorageCommitment.destinations",
	"nopacs.v1.PauseJobRequest.tenant",
	"nopacs.v1.PauseJobRequest.id",
	"nopacs.v1.ResumeJobRequest.tenant",
	"nopacs.v1.ResumeJobRequest.id",

	// correction.proto, edits, moves, merges and batch deletes: tenant, label,
	// storage, replica, hold and sender names, ids, confirm tokens (digests),
	// attribute keywords and tags, fixed phrases and a person's reason, which
	// the contract says never holds a value read from a file. An instance id
	// holds a SOP Instance UID as received, as it does in data.proto. The
	// value an edit gives an attribute and the values before and after are
	// data of a file, listed in patientDataFields too.
	"nopacs.v1.Correction.identity_rewrite_refused",
	"nopacs.v1.DeleteBatchRequest.tenant",
	"nopacs.v1.DeleteBatchRequest.reason",
	"nopacs.v1.DeleteBatchRequest.confirm",
	"nopacs.v1.DeleteBatchItem.storages",
	"nopacs.v1.DeleteBatchItem.replicas",
	"nopacs.v1.DeleteBatchItem.holds",
	"nopacs.v1.DeleteBatchItem.sent_to",
	"nopacs.v1.DeleteBatchPreview.confirm",
	"nopacs.v1.DeleteBatchTarget.correction_id",
	"nopacs.v1.ListDeleteBatchTargetsRequest.tenant",
	"nopacs.v1.ListDeleteBatchTargetsRequest.job_id",
	"nopacs.v1.ListDeleteBatchTargetsRequest.page_token",
	"nopacs.v1.ListDeleteBatchTargetsResponse.next_page_token",
	"nopacs.v1.EditChange.attribute",
	"nopacs.v1.EditChange.value",
	"nopacs.v1.EditRequest.tenant",
	"nopacs.v1.EditRequest.reason",
	"nopacs.v1.EditRequest.confirm",
	"nopacs.v1.EditPreviewAttribute.attribute",
	"nopacs.v1.EditPreviewAttribute.old_value",
	"nopacs.v1.EditPreviewAttribute.new_value",
	"nopacs.v1.EditPreviewInstance.patient_label",
	"nopacs.v1.EditPreviewInstance.study_label",
	"nopacs.v1.EditPreviewInstance.series_label",
	"nopacs.v1.EditPreviewInstance.instance_id",
	"nopacs.v1.EditPreview.storages",
	"nopacs.v1.EditPreview.confirm",
	"nopacs.v1.EditPreview.warnings",
	"nopacs.v1.MoveRequest.tenant",
	"nopacs.v1.MoveRequest.patient_label",
	"nopacs.v1.MoveRequest.study_label",
	"nopacs.v1.MoveRequest.to_patient_label",
	"nopacs.v1.MoveRequest.reason",
	"nopacs.v1.MoveRequest.confirm",
	"nopacs.v1.MergeRequest.tenant",
	"nopacs.v1.MergeRequest.patient_label",
	"nopacs.v1.MergeRequest.into_patient_label",
	"nopacs.v1.MergeRequest.reason",
	"nopacs.v1.MergeRequest.confirm",
	"nopacs.v1.MovePreview.studies",
	"nopacs.v1.MovePreview.storages",
	"nopacs.v1.MovePreview.holds",
	"nopacs.v1.MovePreview.clashes",
	"nopacs.v1.MovePreview.confirm",

	// deid.proto, pixel templates, the coverage report, lookups and the
	// issuer of a Patient ID: a device's manufacturer, model and SOP class
	// as a person writes them, names, namespaces, tags, VRs and a private
	// creator (answered only when it is printable ASCII of at most 64 bytes
	// and holds neither a removed value nor a term of a text list). The
	// issuer fields are an identity's own values as a file holds them, so
	// they are listed in patientDataFields too.
	"nopacs.v1.PixelTemplate.manufacturer",
	"nopacs.v1.PixelTemplate.model",
	"nopacs.v1.PixelTemplate.sop_class",
	// A trial's candidate or matched template: the same device's facts.
	"nopacs.v1.TrialPixelTemplate.manufacturer",
	"nopacs.v1.TrialPixelTemplate.model",
	"nopacs.v1.TrialPixelTemplate.sop_class",
	"nopacs.v1.TrialPixelTemplate.station",
	"nopacs.v1.PixelTemplate.station",
	"nopacs.v1.UpdatePixelTemplateRequest.tenant",
	// Where templates are in force: receivers' names, set by a person.
	"nopacs.v1.PixelTemplateUse.receivers",
	"nopacs.v1.CreatePixelTemplatesRequest.tenant",
	"nopacs.v1.DeletePixelTemplateRequest.tenant",
	"nopacs.v1.DeletePixelTemplateRequest.manufacturer",
	"nopacs.v1.DeletePixelTemplateRequest.model",
	"nopacs.v1.DeletePixelTemplateRequest.sop_class",
	"nopacs.v1.DeletePixelTemplateRequest.station",
	"nopacs.v1.ListPixelTemplatesRequest.tenant",
	"nopacs.v1.ListPixelTemplatesRequest.page_token",
	"nopacs.v1.ListPixelTemplatesResponse.next_page_token",
	"nopacs.v1.GetCoverageRequest.tenant",
	"nopacs.v1.GetCoverageRequest.page_token",
	"nopacs.v1.GetCoverageResponse.next_page_token",
	"nopacs.v1.CoverageReport.job_id",
	"nopacs.v1.CoverageElement.tag",
	"nopacs.v1.CoverageElement.private_creator",
	"nopacs.v1.CoverageElement.vr",
	"nopacs.v1.RefreshCoverageRequest.tenant",
	"nopacs.v1.CodeRequest.namespace",
	"nopacs.v1.PatientIDIssuer.issuer",
	"nopacs.v1.PatientIDIssuer.universal_entity_id",
	"nopacs.v1.PatientIDIssuer.universal_entity_id_type",
	"nopacs.v1.PatientIDIssuer.identifier_type_code",
	"nopacs.v1.IssuerDesignator.local_namespace_entity_id",
	"nopacs.v1.IssuerDesignator.universal_entity_id",
	"nopacs.v1.IssuerDesignator.universal_entity_id_type",
	"nopacs.v1.IssuerCode.code_value",
	"nopacs.v1.IssuerCode.coding_scheme_designator",
	"nopacs.v1.IssuerCode.long_code_value",
	"nopacs.v1.IssuerCode.urn_code_value",
	"nopacs.v1.LookupEntry.namespace",

	// retention.proto, the reason a person gives for a clock confirmation.
	"nopacs.v1.ConfirmClockResponse.tenants_refused",

	// monitor.proto, storage status, the events of sender and move
	// changes and a refused clock confirmation: names, ids, labels and fixed
	// phrases.
	"nopacs.v1.StorageStatus.encryption_algorithm",
	"nopacs.v1.SenderAllowIdentifiedChanged.sender",
	"nopacs.v1.StudyMoved.correction",
	"nopacs.v1.StudyMoved.from_patient_label",
	"nopacs.v1.StudyMoved.to_patient_label",
	"nopacs.v1.StudyMoved.study_label",
	"nopacs.v1.PatientMerged.correction",
	"nopacs.v1.PatientMerged.from_patient_label",
	"nopacs.v1.PatientMerged.to_patient_label",

	// route.proto, rule sets, rules, explanations and dry runs: tenant,
	// receiver, rule, storage and sender names, labels of the archive, ids,
	// conditions a person writes (configuration, answered as written as a
	// profile's rules are; their literals are the author's own text, and
	// identifiers are kept out of them by instruction, not by the server),
	// a calling and called AE title as the request
	// gives it, tags, VRs, fixed phrases and a person's reason, never a value
	// read from a file. A file sent to be explained and the values a
	// comparison saw are data of a file, listed in patientDataFields too.
	"nopacs.v1.RuleSet.receiver",
	"nopacs.v1.RuleSet.comment",
	"nopacs.v1.RuleSet.created_by_key",
	"nopacs.v1.ArchiveRule.name",
	"nopacs.v1.ArchiveRule.when",
	"nopacs.v1.ArchiveRule.storage",
	"nopacs.v1.ForwardRule.name",
	"nopacs.v1.ForwardRule.when",
	"nopacs.v1.ForwardRule.series",
	"nopacs.v1.ForwardRule.senders",
	"nopacs.v1.CreateRuleSetRequest.tenant",
	"nopacs.v1.CreateRuleSetRequest.receiver",
	"nopacs.v1.CreateRuleSetRequest.force_reason",
	"nopacs.v1.GetRuleSetRequest.tenant",
	"nopacs.v1.GetRuleSetRequest.receiver",
	"nopacs.v1.ListRuleSetsRequest.tenant",
	"nopacs.v1.ListRuleSetsRequest.receiver",
	"nopacs.v1.ListRuleSetsRequest.page_token",
	"nopacs.v1.ListRuleSetsResponse.next_page_token",
	"nopacs.v1.ActivateRuleSetRequest.tenant",
	"nopacs.v1.ActivateRuleSetRequest.receiver",
	"nopacs.v1.ActivateRuleSetRequest.force_reason",
	"nopacs.v1.ExplainRouteRequest.tenant",
	"nopacs.v1.ExplainRouteRequest.receiver",
	"nopacs.v1.ExplainRouteRequest.file",
	"nopacs.v1.ExplainRouteRequest.calling_ae_title",
	"nopacs.v1.ExplainRouteRequest.called_ae_title",
	"nopacs.v1.RouteInstance.patient_label",
	"nopacs.v1.RouteInstance.study_label",
	"nopacs.v1.RouteInstance.series_label",
	"nopacs.v1.RouteInstance.instance_id",
	"nopacs.v1.RouteDecision.archive_rule",
	"nopacs.v1.RouteDecision.storage",
	"nopacs.v1.RouteDecision.unrouted",
	"nopacs.v1.RouteDecision.forward_rules",
	"nopacs.v1.RouteDecision.forward_unknown",
	"nopacs.v1.RuleResult.rule",
	"nopacs.v1.RuleResult.unusable",
	"nopacs.v1.DecidingComparison.comparison",
	"nopacs.v1.DecidingComparison.field",
	"nopacs.v1.DecidingComparison.tag",
	"nopacs.v1.DecidingComparison.vr",
	"nopacs.v1.DecidingComparison.values",
	"nopacs.v1.DryRunRoutesRequest.tenant",
	"nopacs.v1.DryRunRoutesRequest.receiver",
	"nopacs.v1.DryRunStudy.patient_label",
	"nopacs.v1.DryRunStudy.study_label",
	"nopacs.v1.DryRunStudy.recorded_archive_rule",
	"nopacs.v1.DryRunStudy.recorded_forward_rules",
	"nopacs.v1.DryRunStudy.archive_rule",
	"nopacs.v1.DryRunStudy.forward_rules",
	"nopacs.v1.DryRunStudy.forward_unknown",
	"nopacs.v1.DryRunStudy.unreadable",
	"nopacs.v1.GetRouteHitsRequest.tenant",
	"nopacs.v1.GetRouteHitsRequest.receiver",
	"nopacs.v1.RouteHit.rule",

	// search.proto, a search's tenant, page tokens and facet field, and the
	// attributes the search tables hold, by keyword. A facet's values are
	// read from archived files, and a search's condition is whatever a person
	// typed at that moment (a Patient's name or ID may be its literal; the
	// audit keeps only the fields it compares), so both are listed in
	// patientDataFields too.
	"nopacs.v1.BackfillAttributeRequest.tenant",
	"nopacs.v1.BackfillAttributeRequest.attribute",
	// An extra attribute is named by a DICOM keyword or tag, which the server
	// checks against the data dictionary; its state is one of three words.
	"nopacs.v1.AddSearchAttributeRequest.tenant",
	"nopacs.v1.AddSearchAttributeRequest.attribute",
	"nopacs.v1.RemoveSearchAttributeRequest.tenant",
	"nopacs.v1.RemoveSearchAttributeRequest.attribute",
	"nopacs.v1.SearchAttribute.state",
	"nopacs.v1.SearchRequest.tenant",
	"nopacs.v1.SearchRequest.query",
	"nopacs.v1.SearchRequest.page_token",
	"nopacs.v1.SearchRequest.facet",
	"nopacs.v1.SearchRequest.saved_search",
	"nopacs.v1.SearchOrder.field",
	// A saved search: its name (the label alphabet in lower case), its
	// condition and description (in patientDataFields too), its owner's key
	// id and holder, the tenant and page tokens of its methods, and its etag.
	"nopacs.v1.SavedSearch.name",
	"nopacs.v1.SavedSearch.query",
	"nopacs.v1.SavedSearch.description",
	"nopacs.v1.SavedSearch.owner_key_id",
	"nopacs.v1.SavedSearch.owner_holder",
	"nopacs.v1.SavedSearch.etag",
	"nopacs.v1.SaveSearchRequest.tenant",
	"nopacs.v1.SaveSearchRequest.name",
	"nopacs.v1.SaveSearchRequest.query",
	"nopacs.v1.SaveSearchRequest.description",
	"nopacs.v1.SaveSearchRequest.etag",
	"nopacs.v1.GetSavedSearchRequest.tenant",
	"nopacs.v1.GetSavedSearchRequest.name",
	"nopacs.v1.ListSavedSearchesRequest.tenant",
	"nopacs.v1.ListSavedSearchesRequest.page_token",
	"nopacs.v1.ListSavedSearchesResponse.next_page_token",
	"nopacs.v1.DeleteSavedSearchRequest.tenant",
	"nopacs.v1.DeleteSavedSearchRequest.name",
	"nopacs.v1.DeleteSavedSearchRequest.etag",
	"nopacs.v1.SearchResponse.next_page_token",
	"nopacs.v1.FacetValue.value",
	"nopacs.v1.ListSearchAttributesRequest.tenant",
	"nopacs.v1.SearchAttribute.field",
	"nopacs.v1.SearchAttribute.description",
	"nopacs.v1.SearchAttribute.kind",
	"nopacs.v1.SearchAttribute.example",
	"nopacs.v1.SearchAttribute.aliases",
	"nopacs.v1.SearchAttribute.alias_level",
	"nopacs.v1.SearchCatalogField.field",
	"nopacs.v1.SearchCatalogField.level",
	"nopacs.v1.SearchCatalogField.description",
	"nopacs.v1.SearchCatalogField.kind",
	"nopacs.v1.SearchCatalogField.example",
	"nopacs.v1.SearchCatalogField.aliases",

	// transfer.proto, transfers between tenants: tenant, receiver and label
	// names, ids and a person's reason, which the contract says never holds
	// a value read from a file.
	"nopacs.v1.Transfer.patient_label",
	"nopacs.v1.Transfer.study_label",
	"nopacs.v1.Transfer.target_tenant",
	"nopacs.v1.Transfer.receiver",
	"nopacs.v1.Transfer.reason",
	"nopacs.v1.Transfer.delete_correction_id",
	"nopacs.v1.TransferPreview.receiver",
	"nopacs.v1.CreateTransferRequest.tenant",
	"nopacs.v1.CreateTransferRequest.patient_label",
	"nopacs.v1.CreateTransferRequest.study_label",
	"nopacs.v1.CreateTransferRequest.target_tenant",
	"nopacs.v1.CreateTransferRequest.receiver",
	"nopacs.v1.CreateTransferRequest.reason",
	"nopacs.v1.CreateTransferRequest.idempotency_key",
	"nopacs.v1.GetTransferRequest.tenant",
	"nopacs.v1.GetTransferRequest.id",
	"nopacs.v1.ListTransfersRequest.tenant",
	"nopacs.v1.ListTransfersRequest.page_token",
	"nopacs.v1.ListTransfersResponse.next_page_token",
	"nopacs.v1.GetTransferProvenanceRequest.tenant",
	"nopacs.v1.GetTransferProvenanceRequest.sop_instance_uids",
	"nopacs.v1.InstanceProvenance.sop_instance_uid",
	"nopacs.v1.InstanceProvenance.source_tenant_id",
	"nopacs.v1.InstanceProvenance.patient_label",
	"nopacs.v1.InstanceProvenance.study_label",
	"nopacs.v1.InstanceProvenance.series_label",
	"nopacs.v1.InstanceProvenance.job_id",

	// webhook.proto, and its event in monitor.proto. A webhook's URL is
	// where a person points the archive's events, shown to a reader; the
	// secret is answered once and listed in secretFields too.
	"nopacs.v1.WebhookHealthChanged.webhook",
	"nopacs.v1.Webhook.name",
	"nopacs.v1.Webhook.url",
	"nopacs.v1.Webhook.history",
	"nopacs.v1.Webhook.cursor",
	"nopacs.v1.Webhook.last_phrase",
	"nopacs.v1.Webhook.credential",
	"nopacs.v1.CreateWebhookRequest.tenant",
	"nopacs.v1.CreateWebhookRequest.name",
	"nopacs.v1.CreateWebhookRequest.url",
	"nopacs.v1.CreateWebhookRequest.credential",
	"nopacs.v1.CreateWebhookResponse.secret",
	"nopacs.v1.GetWebhookRequest.tenant",
	"nopacs.v1.GetWebhookRequest.name",
	"nopacs.v1.ListWebhooksRequest.tenant",
	"nopacs.v1.ListWebhooksRequest.page_token",
	"nopacs.v1.ListWebhooksResponse.next_page_token",
	"nopacs.v1.UpdateWebhookRequest.tenant",
	"nopacs.v1.DeleteWebhookRequest.tenant",
	"nopacs.v1.DeleteWebhookRequest.name",
	"nopacs.v1.RotateWebhookSecretRequest.tenant",
	"nopacs.v1.RotateWebhookSecretRequest.name",
	"nopacs.v1.RotateWebhookSecretResponse.secret",
	"nopacs.v1.PauseWebhookRequest.tenant",
	"nopacs.v1.PauseWebhookRequest.name",
	"nopacs.v1.ResumeWebhookRequest.tenant",
	"nopacs.v1.ResumeWebhookRequest.name",
	"nopacs.v1.SkipWebhookEventRequest.tenant",
	"nopacs.v1.SkipWebhookEventRequest.name",
	"nopacs.v1.SkipWebhookEventRequest.cursor",
	"nopacs.v1.SkipWebhookEventResponse.skipped_cursor",
	"nopacs.v1.TestWebhookRequest.tenant",
	"nopacs.v1.TestWebhookRequest.name",
	"nopacs.v1.TestWebhookResponse.phrase",
	"nopacs.v1.TestWebhookResponse.webhook_id",
	"nopacs.v1.WebhookDelivery.phrase",
	"nopacs.v1.WebhookDelivery.event_cursor",
	"nopacs.v1.WebhookDelivery.webhook_id",
	"nopacs.v1.ListWebhookDeliveriesRequest.tenant",
	"nopacs.v1.ListWebhookDeliveriesRequest.name",
	"nopacs.v1.ListWebhookDeliveriesRequest.page_token",
	"nopacs.v1.ListWebhookDeliveriesResponse.next_page_token",
	"nopacs.v1.RetentionDue.patient_label",
	"nopacs.v1.RetentionDue.study_label",
	"nopacs.v1.RetentionDue.rule",
	// catalog.proto Defacing: a fixed reason word and the method's name and
	// version: no secret, no file value.
	"nopacs.v1.Defacing.reason",
	"nopacs.v1.Defacing.method",
	// rejection.proto: the tenant, ids the server makes, the archive's labels
	// and UIDs (mapped at a de-identifying receiver), a caller's AE title,
	// key id, address or certificate digest, a person's undo reason and fixed
	// phrases: no secret, no original value.
	"nopacs.v1.Correction.rejection_id",
	"nopacs.v1.GetRejectionRequest.id",
	"nopacs.v1.GetRejectionRequest.page_token",
	"nopacs.v1.GetRejectionRequest.tenant",
	"nopacs.v1.GetRejectionResponse.next_page_token",
	"nopacs.v1.ListRejectionsRequest.page_token",
	"nopacs.v1.ListRejectionsRequest.tenant",
	"nopacs.v1.ListRejectionsResponse.next_page_token",
	"nopacs.v1.Rejection.caller_address",
	"nopacs.v1.Rejection.caller_ae_title",
	"nopacs.v1.Rejection.caller_certificate_sha256",
	"nopacs.v1.Rejection.caller_key_id",
	"nopacs.v1.Rejection.correction_ids",
	"nopacs.v1.Rejection.id",
	"nopacs.v1.Rejection.ignored_reason",
	"nopacs.v1.Rejection.note_instance_uid",
	"nopacs.v1.Rejection.receiver",
	"nopacs.v1.RejectionChanged.ignored_reason",
	"nopacs.v1.RejectionChanged.receiver",
	"nopacs.v1.RejectionChanged.rejection_id",
	"nopacs.v1.RejectionChanged.study_label",
	"nopacs.v1.RejectionJob.rejection_id",
	"nopacs.v1.RejectionPolicy.callers",
	"nopacs.v1.RejectionTarget.correction_id",
	"nopacs.v1.RejectionTarget.level",
	"nopacs.v1.RejectionTarget.patient_label",
	"nopacs.v1.RejectionTarget.series_label",
	"nopacs.v1.RejectionTarget.study_label",
	"nopacs.v1.RejectionTarget.uid",
	"nopacs.v1.UndoRejectionRequest.id",
	"nopacs.v1.UndoRejectionRequest.reason",
	"nopacs.v1.UndoRejectionRequest.tenant",
	// topic.proto: the tenant, a row's labels and stable ids, topic names
	// (1 to 64 of a-z, 0-9, ".", "_" and "-", so no free text), the key id
	// that added one, and page tokens; the topics_changed event carries the
	// same labels, ids and names.
	"nopacs.v1.TopicTarget.patient_label",
	"nopacs.v1.TopicTarget.study_label",
	"nopacs.v1.TopicTarget.series_label",
	"nopacs.v1.TopicEntry.topic",
	"nopacs.v1.TopicEntry.added_by_key_id",
	"nopacs.v1.RowTopics.patient_id",
	"nopacs.v1.RowTopics.study_id",
	"nopacs.v1.RowTopics.series_id",
	"nopacs.v1.AddTopicsRequest.tenant",
	"nopacs.v1.AddTopicsRequest.topics",
	"nopacs.v1.AddTopicsResponse.added",
	"nopacs.v1.RemoveTopicsRequest.tenant",
	"nopacs.v1.RemoveTopicsRequest.topics",
	"nopacs.v1.RemoveTopicsResponse.removed",
	"nopacs.v1.GetTopicsRequest.tenant",
	"nopacs.v1.ListTopicNamesRequest.tenant",
	"nopacs.v1.ListTopicNamesRequest.page_token",
	"nopacs.v1.ListTopicNamesResponse.next_page_token",
	"nopacs.v1.TopicName.topic",
	"nopacs.v1.TopicsChanged.patient_label",
	"nopacs.v1.TopicsChanged.study_label",
	"nopacs.v1.TopicsChanged.series_label",
	"nopacs.v1.TopicsChanged.patient_id",
	"nopacs.v1.TopicsChanged.study_id",
	"nopacs.v1.TopicsChanged.series_id",
	"nopacs.v1.TopicsChanged.added",
	"nopacs.v1.TopicsChanged.removed",
	// A change of topics by search: the tenant, the level word, topic names
	// and a search's condition, whose literals may be what a person typed,
	// so it is redacted and listed in patientDataFields too, as a search's
	// is; the rows a search answers carry their topic names.
	"nopacs.v1.ChangeTopicsBySearchRequest.tenant",
	"nopacs.v1.ChangeTopicsBySearchRequest.query",
	"nopacs.v1.ChangeTopicsBySearchRequest.add",
	"nopacs.v1.ChangeTopicsBySearchRequest.remove",
	"nopacs.v1.TopicsBatchJob.level",
	"nopacs.v1.TopicsBatchJob.query",
	"nopacs.v1.TopicsBatchJob.add",
	"nopacs.v1.TopicsBatchJob.remove",
	"nopacs.v1.Patient.topics",
	"nopacs.v1.Study.topics",
	"nopacs.v1.Series.topics",
	// The installation's feed: ids of keys, tenants and audit entries,
	// names of configurations and of the fields a change named; never a
	// key's value or what a field holds.
	"nopacs.v1.KeyChanged.key",
	"nopacs.v1.KeyChanged.successor",
	"nopacs.v1.KeyChanged.actor_key",
	"nopacs.v1.KeyChanged.audit_entry",
	"nopacs.v1.KeyChanged.tenant",
	"nopacs.v1.GrantChanged.key",
	"nopacs.v1.GrantChanged.tenant",
	"nopacs.v1.GrantChanged.tenant_id",
	"nopacs.v1.GrantChanged.actor_key",
	"nopacs.v1.GrantChanged.audit_entry",
	"nopacs.v1.TenantChanged.tenant",
	"nopacs.v1.TenantChanged.tenant_id",
	"nopacs.v1.TenantChanged.actor_key",
	"nopacs.v1.TenantChanged.audit_entry",
	"nopacs.v1.ConfigChanged.name",
	"nopacs.v1.ConfigChanged.fields",
	"nopacs.v1.ConfigChanged.actor_key",
	"nopacs.v1.ConfigChanged.audit_entry",
	// node.proto and a job's report in job.proto. A node's configuration
	// is labels, a host or URL and AE titles; its credential is a secret
	// (secretFields); a query's condition and answers and a retrieve's
	// selection are original values (patientDataFields); a report names
	// archived UIDs and labels only, and its words are the server's.
	"nopacs.v1.GetJobReportRequest.tenant",
	"nopacs.v1.GetJobReportRequest.id",
	"nopacs.v1.GetJobReportRequest.page_token",
	"nopacs.v1.GetJobReportResponse.next_page_token",
	"nopacs.v1.RetrieveJob.node",
	"nopacs.v1.RetrieveJob.receiver",
	"nopacs.v1.RetrieveJob.reason",
	"nopacs.v1.SentRevision.sop_instance_uid",
	"nopacs.v1.RetrieveStudyReport.archived_study_instance_uid",
	"nopacs.v1.RetrieveStudyReport.patient_label",
	"nopacs.v1.RetrieveStudyReport.study_label",
	"nopacs.v1.RetrieveStudyReport.missing_instance_uids",
	"nopacs.v1.RetrieveStudyReport.detail",
	"nopacs.v1.Node.name",
	"nopacs.v1.Node.receiver",
	"nopacs.v1.Node.pull_time_zone",
	"nopacs.v1.PullWindow.start",
	"nopacs.v1.PullWindow.end",
	"nopacs.v1.DimseNode.host",
	"nopacs.v1.DimseNode.called_ae_title",
	"nopacs.v1.DimseNode.calling_ae_title",
	"nopacs.v1.DimseNode.store_ae_title",
	"nopacs.v1.DicomwebNode.url",
	"nopacs.v1.DicomwebNode.username",
	"nopacs.v1.DicomwebNode.header_name",
	"nopacs.v1.DicomwebNode.credential",
	"nopacs.v1.CreateNodeRequest.tenant",
	"nopacs.v1.CreateNodeResponse.warnings",
	"nopacs.v1.GetNodeRequest.tenant",
	"nopacs.v1.GetNodeRequest.name",
	"nopacs.v1.ListNodesRequest.tenant",
	"nopacs.v1.ListNodesRequest.page_token",
	"nopacs.v1.ListNodesResponse.next_page_token",
	"nopacs.v1.UpdateNodeRequest.tenant",
	"nopacs.v1.UpdateNodeResponse.warnings",
	"nopacs.v1.DeleteNodeRequest.tenant",
	"nopacs.v1.DeleteNodeRequest.name",
	"nopacs.v1.EchoNodeRequest.tenant",
	"nopacs.v1.EchoNodeRequest.name",
	"nopacs.v1.EchoNodeResponse.phrase",
	// A node's try before it is saved, and a receiver's checks: the
	// server's fixed phrases, never the peer's words, a path or a file.
	"nopacs.v1.NodeTestResult.phrase",
	"nopacs.v1.ReceiverCheck.detail",
	"nopacs.v1.QueryRequest.tenant",
	"nopacs.v1.QueryRequest.node",
	"nopacs.v1.QueryRequest.condition",
	"nopacs.v1.QueryRequest.fields",
	"nopacs.v1.QueryAttribute.tag",
	"nopacs.v1.QueryAttribute.keyword",
	"nopacs.v1.QueryAttribute.value",
	"nopacs.v1.RetrieveRequest.tenant",
	"nopacs.v1.RetrieveRequest.node",
	"nopacs.v1.RetrieveRequest.study_instance_uids",
	"nopacs.v1.RetrieveRequest.condition",
	"nopacs.v1.RetrieveRequest.reason",
	"nopacs.v1.RetrieveRequest.idempotency_key",

	// worklist.proto, the receiver's worklist block in receiver.proto and
	// the worklist's events in monitor.proto. A step's values are
	// patientDataFields; its id, modality and stations, and an event's
	// labels and codes, are the archive's own words.
	"nopacs.v1.WorklistStep.id",
	"nopacs.v1.WorklistStep.modality",
	"nopacs.v1.WorklistStep.station_ae_titles",
	"nopacs.v1.WorklistStep.attributes",
	"nopacs.v1.WorklistStep.study_instance_uid",
	"nopacs.v1.WorklistStep.scheduled_start_date",
	"nopacs.v1.WorklistStep.scheduled_start_time",
	"nopacs.v1.CreateStepRequest.tenant",
	"nopacs.v1.CreateStepRequest.attributes",
	"nopacs.v1.CreateStepResponse.study_instance_uid",
	"nopacs.v1.UpdateStepRequest.tenant",
	"nopacs.v1.UpdateStepRequest.id",
	"nopacs.v1.UpdateStepRequest.attributes",
	"nopacs.v1.CancelStepRequest.tenant",
	"nopacs.v1.CancelStepRequest.id",
	"nopacs.v1.GetStepRequest.tenant",
	"nopacs.v1.GetStepRequest.id",
	"nopacs.v1.ListStepsRequest.tenant",
	"nopacs.v1.ListStepsRequest.page_token",
	"nopacs.v1.ListStepsRequest.study_instance_uid",
	"nopacs.v1.ListStepsResponse.next_page_token",
	"nopacs.v1.WorklistCaller.stations",
	"nopacs.v1.WorklistStepChanged.step",
	"nopacs.v1.WorklistStepChanged.modality",
	"nopacs.v1.WorklistStepChanged.stations",
	"nopacs.v1.WorklistStepRemoved.step",
	"nopacs.v1.WorklistRefused.receiver",
	"nopacs.v1.MppsChanged.receiver",
	"nopacs.v1.MppsChanged.mpps",
	"nopacs.v1.MppsChanged.modality",
	"nopacs.v1.MppsChanged.step",
	"nopacs.v1.MppsChanged.patient_label",
	"nopacs.v1.MppsChanged.study_label",
	"nopacs.v1.MppsChanged.reason_code",
	"nopacs.v1.StudyCompleted.receiver",
	"nopacs.v1.StudyCompleted.mpps",
	"nopacs.v1.StudyCompleted.patient_label",
	"nopacs.v1.StudyCompleted.study_label",

	// prepared.proto and its events. The Study Instance UIDs are
	// patientDataFields; the labels are what a caller chose, which the
	// contract asks to keep free of a patient's values, and a reason is a
	// person's words for the log.
	"nopacs.v1.PreparedPatient.id",
	"nopacs.v1.PreparedPatient.label",
	"nopacs.v1.PreparedPatient.etag",
	"nopacs.v1.PreparedStudy.id",
	"nopacs.v1.PreparedStudy.patient_id",
	"nopacs.v1.PreparedStudy.patient_label",
	"nopacs.v1.PreparedStudy.study_label",
	"nopacs.v1.PreparedStudy.etag",
	"nopacs.v1.CreatePreparedPatientRequest.tenant",
	"nopacs.v1.CreatePreparedPatientRequest.label",
	"nopacs.v1.CreatePreparedPatientRequest.idempotency_key",
	"nopacs.v1.CreatePreparedStudyRequest.tenant",
	"nopacs.v1.CreatePreparedStudyRequest.patient_label",
	"nopacs.v1.CreatePreparedStudyRequest.study_label",
	"nopacs.v1.CreatePreparedStudyRequest.study_instance_uid",
	"nopacs.v1.CreatePreparedStudyRequest.idempotency_key",
	"nopacs.v1.CreatePreparedStudyResponse.study_instance_uid",
	"nopacs.v1.GetPreparedPatientRequest.tenant",
	"nopacs.v1.GetPreparedPatientRequest.id",
	"nopacs.v1.GetPreparedStudyRequest.tenant",
	"nopacs.v1.GetPreparedStudyRequest.id",
	"nopacs.v1.ListPreparedPatientsRequest.tenant",
	"nopacs.v1.ListPreparedPatientsRequest.patient_label",
	"nopacs.v1.ListPreparedPatientsRequest.page_token",
	"nopacs.v1.ListPreparedPatientsResponse.next_page_token",
	"nopacs.v1.ListPreparedStudiesRequest.tenant",
	"nopacs.v1.ListPreparedStudiesRequest.patient_label",
	"nopacs.v1.ListPreparedStudiesRequest.page_token",
	"nopacs.v1.ListPreparedStudiesResponse.next_page_token",
	"nopacs.v1.UpdatePreparedPatientRequest.tenant",
	"nopacs.v1.UpdatePreparedPatientRequest.id",
	"nopacs.v1.UpdatePreparedPatientRequest.label",
	"nopacs.v1.UpdatePreparedPatientRequest.etag",
	"nopacs.v1.UpdatePreparedStudyRequest.tenant",
	"nopacs.v1.UpdatePreparedStudyRequest.id",
	"nopacs.v1.UpdatePreparedStudyRequest.study_label",
	"nopacs.v1.UpdatePreparedStudyRequest.etag",
	"nopacs.v1.RemovePreparedPatientRequest.tenant",
	"nopacs.v1.RemovePreparedPatientRequest.id",
	"nopacs.v1.RemovePreparedPatientRequest.reason",
	"nopacs.v1.RemovePreparedStudyRequest.tenant",
	"nopacs.v1.RemovePreparedStudyRequest.id",
	"nopacs.v1.RemovePreparedStudyRequest.reason",
	"nopacs.v1.PreparedRecordChanged.patient_id",
	"nopacs.v1.PreparedRecordChanged.study_id",
	"nopacs.v1.PreparedRecordChanged.patient_label",
	"nopacs.v1.PreparedRecordChanged.study_label",

	// The idempotency key a client chooses for a create, which its rule
	// keeps to A-Z, a-z, 0-9 and ". _ : -", and the etag the server answers
	// for a resource that changes: an opaque word each, never a secret.
	"nopacs.v1.CreateStorageRequest.idempotency_key",
	"nopacs.v1.CreateReceiverRequest.idempotency_key",
	"nopacs.v1.CreateSenderRequest.idempotency_key",
	"nopacs.v1.CreateNodeRequest.idempotency_key",
	"nopacs.v1.CreateWebhookRequest.idempotency_key",
	"nopacs.v1.CreateRuleSetRequest.idempotency_key",
	"nopacs.v1.CreateRetentionRuleRequest.idempotency_key",
	"nopacs.v1.PlaceHoldRequest.idempotency_key",
	"nopacs.v1.CreateTenantRequest.idempotency_key",
	"nopacs.v1.RestoreTenantRequest.idempotency_key",
	"nopacs.v1.CreatePixelTemplatesRequest.idempotency_key",
	"nopacs.v1.CreateDatasetRequest.idempotency_key",
	"nopacs.v1.Storage.etag",
	"nopacs.v1.UpdateStorageRequest.etag",
	"nopacs.v1.Receiver.etag",
	"nopacs.v1.UpdateReceiverRequest.etag",
	"nopacs.v1.Sender.etag",
	"nopacs.v1.UpdateSenderRequest.etag",
	"nopacs.v1.Node.etag",
	"nopacs.v1.UpdateNodeRequest.etag",
	"nopacs.v1.Webhook.etag",
	"nopacs.v1.UpdateWebhookRequest.etag",
	"nopacs.v1.RetentionRule.etag",
	"nopacs.v1.UpdateRetentionRuleRequest.etag",
	"nopacs.v1.PixelTemplate.etag",
	"nopacs.v1.UpdatePixelTemplateRequest.etag",
	"nopacs.v1.UpdatePixelTemplateResponse.etag",
	"nopacs.v1.WorklistStep.etag",
	"nopacs.v1.UpdateStepRequest.etag",
}

// TestOnlyTheNamedFieldsCarrySecrets guards where secrets may cross the
// contract: exactly the named fields (secrets, and a trial run's values) are
// marked debug_redact, and every
// field that can carry text is on the reviewed list. A text field added
// without being listed, a secret field that loses its mark, or another field
// that gains one fails here rather than in a review.
func TestOnlyTheNamedFieldsCarrySecrets(t *testing.T) {
	fields := contractFields(t)

	// A walk that found nothing would pass the checks below for no reason.
	if len(fields) < 50 {
		t.Fatalf("found %d fields in %s, want at least 50: is the generated code registered?", len(fields), contractPackage)
	}

	var redacted, text []string
	for _, field := range fields {
		name := string(field.FullName())
		opts, _ := field.Options().(*descriptorpb.FieldOptions)
		if opts.GetDebugRedact() {
			redacted = append(redacted, name)
		}
		if carriesText(field) {
			text = append(text, name)
			if !slices.Contains(textFields, name) {
				t.Errorf("%s carries text and is not in textFields: list it once it is known to carry no secret", name)
			}
		}
	}

	slices.Sort(redacted)
	marked := slices.Concat(secretFields, patientDataFields)
	slices.Sort(marked)
	if !slices.Equal(redacted, marked) {
		t.Errorf("fields marked debug_redact = %q, want exactly %q", redacted, marked)
	}

	// An entry for a field that no longer exists or no longer carries text
	// would let the list drift from the contract it reviews.
	for _, name := range textFields {
		if !slices.Contains(text, name) {
			t.Errorf("textFields lists %s, which is not a text field of the contract", name)
		}
	}
}

// carriesText reports whether a field can hold free text: a string or bytes
// field, repeated or not, or a map whose keys or values are strings or bytes.
func carriesText(field protoreflect.FieldDescriptor) bool {
	if field.IsMap() {
		return isText(field.MapKey()) || isText(field.MapValue())
	}
	return isText(field)
}

// isText reports whether a field's values are strings or bytes.
func isText(field protoreflect.FieldDescriptor) bool {
	return field.Kind() == protoreflect.StringKind || field.Kind() == protoreflect.BytesKind
}

// contractFields answers every field of every message in the files of
// contractPackage, nested messages included. The entries of a map are
// reached through the map field itself, so their synthetic messages are
// skipped.
func contractFields(t *testing.T) []protoreflect.FieldDescriptor {
	t.Helper()
	var fields []protoreflect.FieldDescriptor
	var walk func(protoreflect.MessageDescriptors)
	walk = func(ms protoreflect.MessageDescriptors) {
		for i := range ms.Len() {
			m := ms.Get(i)
			if m.IsMapEntry() {
				continue
			}
			for j := range m.Fields().Len() {
				fields = append(fields, m.Fields().Get(j))
			}
			walk(m.Messages())
		}
	}
	files := 0
	protoregistry.GlobalFiles.RangeFilesByPackage(contractPackage, func(f protoreflect.FileDescriptor) bool {
		files++
		walk(f.Messages())
		return true
	})
	if files == 0 {
		t.Fatalf("no files of package %s are registered", contractPackage)
	}
	return fields
}

// TestEveryReadIsMarkedSo guards that a method named Get, List or Count
// carries idempotency_level NO_SIDE_EFFECTS: one without it is written in the
// audit log as a change and refused on a read-only tenant, as the two reads
// of transfers once were.
func TestEveryReadIsMarkedSo(t *testing.T) {
	reads := 0
	protoregistry.GlobalFiles.RangeFilesByPackage(contractPackage, func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			methods := f.Services().Get(i).Methods()
			for j := range methods.Len() {
				m := methods.Get(j)
				name := string(m.Name())
				if !strings.HasPrefix(name, "Get") && !strings.HasPrefix(name, "List") && !strings.HasPrefix(name, "Count") {
					continue
				}
				reads++
				opts, _ := m.Options().(*descriptorpb.MethodOptions)
				if opts.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
					t.Errorf("%s reads and is not marked NO_SIDE_EFFECTS", m.FullName())
				}
			}
		}
		return true
	})
	if reads < 50 {
		t.Fatalf("found %d reads, want at least 50: is the generated code registered?", reads)
	}
}

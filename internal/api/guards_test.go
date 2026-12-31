// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/registry"
)

// everyMethod returns one call of each method of the services, each with a
// request the local operator may make on the fixture.
func everyMethod(f *fixture) map[string]func(clients) outcome {
	m := map[string]func(clients) outcome{
		"CreateKey":        createKey(&v1.CreateKeyRequest{Holder: "a"}),
		"GetKey":           func(c clients) outcome { return call(c.access.GetKey, &v1.GetKeyRequest{Id: f.noGrantID}) },
		"ListKeys":         func(c clients) outcome { return call(c.access.ListKeys, &v1.ListKeysRequest{}) },
		"ListProfileBases": func(c clients) outcome { return call(c.profiles.ListProfileBases, &v1.ListProfileBasesRequest{}) },
		"RevokeKey":        func(c clients) outcome { return call(c.access.RevokeKey, &v1.RevokeKeyRequest{Id: f.noGrantID}) },
		"SetGrant": func(c clients) outcome {
			return call(c.access.SetGrant, &v1.SetGrantRequest{KeyId: f.noGrantID, Scope: installation(), Role: v1.Role_ROLE_READER})
		},
		"ListGrants": func(c clients) outcome {
			return call(c.access.ListGrants, &v1.ListGrantsRequest{Filter: &v1.ListGrantsRequest_Scope{Scope: installation()}})
		},
		"UnsetGrant": func(c clients) outcome {
			return call(c.access.UnsetGrant, &v1.UnsetGrantRequest{KeyId: f.lab1ReaderID, Scope: tenantScope("lab1")})
		},
		"WhoAmI":    func(c clients) outcome { return call(c.access.WhoAmI, &v1.WhoAmIRequest{}) },
		"RotateKey": func(c clients) outcome { return call(c.access.RotateKey, &v1.RotateKeyRequest{Id: f.noGrantID}) },
		"ExtendKey": func(c clients) outcome {
			return call(c.access.ExtendKey, &v1.ExtendKeyRequest{Id: f.noGrantID, ExpireTime: timestamppb.New(time.Now().Add(24 * time.Hour))})
		},
		"SetKeyRules": func(c clients) outcome { return call(c.access.SetKeyRules, &v1.SetKeyRulesRequest{Id: f.noGrantID}) },
		"ReinstateKeys": func(c clients) outcome {
			return call(c.access.ReinstateKeys, &v1.ReinstateKeysRequest{KeyIds: []string{f.noGrantID}})
		},
		"ListKeyRequests": func(c clients) outcome {
			return call(c.access.ListKeyRequests, &v1.ListKeyRequestsRequest{})
		},
		"ApproveKeyRequest": func(c clients) outcome {
			return call(c.access.ApproveKeyRequest, &v1.ApproveKeyRequestRequest{Id: f.noGrantID, Code: "BBBB-BBBB"})
		},
		"RefuseKeyRequest": func(c clients) outcome {
			return call(c.access.RefuseKeyRequest, &v1.RefuseKeyRequestRequest{Id: f.noGrantID, Reason: "r"})
		},
		"ListBlocks": func(c clients) outcome { return call(c.access.ListBlocks, &v1.ListBlocksRequest{}) },
		"LiftBlock": func(c clients) outcome {
			return call(c.access.LiftBlock, &v1.LiftBlockRequest{Address: "203.0.113.7"})
		},
		"CreateTenant": createTenant("lab9", sqliteType, ""),
		"GetTenant":    func(c clients) outcome { return call(c.tenants.GetTenant, &v1.GetTenantRequest{Name: "lab1"}) },
		"ListTenants":  func(c clients) outcome { return call(c.tenants.ListTenants, &v1.ListTenantsRequest{}) },
		"DeleteTenant": func(c clients) outcome {
			return call(c.tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "lab1", ConfirmName: "lab1"})
		},
		"GetSetting": getSetting(testRetention, tenantScope("lab1")),
		"SetSetting": setSetting(testRetention, tenantScope("lab1"), "1d"),
		"UnsetSetting": func(c clients) outcome {
			return call(c.settings.UnsetSetting, &v1.UnsetSettingRequest{Name: testRetention, Scope: tenantScope("lab1")})
		},
		"ListSettings": func(c clients) outcome {
			return call(c.settings.ListSettings, &v1.ListSettingsRequest{Scope: installation()})
		},
		"ListSettingDefinitions": func(c clients) outcome {
			return call(c.settings.ListSettingDefinitions, &v1.ListSettingDefinitionsRequest{Scope: installation()})
		},
		"ListAuditEntries": func(c clients) outcome {
			return call(c.audit.ListAuditEntries, &v1.ListAuditEntriesRequest{Scope: installation()})
		},
		"VerifyAudit": func(c clients) outcome {
			return call(c.auditSeal.VerifyAudit, &v1.VerifyAuditRequest{Scope: installation()})
		},
		"ListAuditCheckpoints": func(c clients) outcome {
			return call(c.auditSeal.ListAuditCheckpoints, &v1.ListAuditCheckpointsRequest{Scope: installation()})
		},
		"ExportAudit": func(c clients) outcome { return exportOnce(c, &v1.ExportAuditRequest{Scope: installation()}) },
		"GetAuditPublicKey": func(c clients) outcome {
			return call(c.auditSeal.GetAuditPublicKey, &v1.GetAuditPublicKeyRequest{})
		},
		"ExportTenant": func(c clients) outcome {
			x := export(c, "lab1")
			return outcome{err: x.err, requestID: x.requestID}
		},
		"CreateBackup": func(c clients) outcome { return createBackup(c).outcome() },
		"RunBackup":    runBackup,
		"ListBackupRuns": func(c clients) outcome {
			return call(c.backups.ListBackupRuns, &v1.ListBackupRunsRequest{})
		},
		"GetBackupBucket": getBackupBucket,
		"SetBackupBucket": func(c clients) outcome {
			return call(c.backups.SetBackupBucket, &v1.SetBackupBucketRequest{})
		},
		"DeleteBackupBucket": deleteBackupBucket,
		"CreatePackage": func(c clients) outcome {
			return call(c.downloads.CreatePackage, &v1.CreatePackageRequest{Tenant: "lab1", References: []string{"nothere"}})
		},
		"PlanPackage": func(c clients) outcome {
			return call(c.downloads.PlanPackage, &v1.PlanPackageRequest{Tenant: "lab1", References: []string{"nothere"}})
		},
		"GetPackage": func(c clients) outcome {
			return call(c.downloads.GetPackage, &v1.GetPackageRequest{Tenant: "lab1", Id: "nopackage"})
		},
		"ListPackages": func(c clients) outcome {
			return call(c.downloads.ListPackages, &v1.ListPackagesRequest{Tenant: "lab1"})
		},
		"RevokePackage": func(c clients) outcome {
			return call(c.downloads.RevokePackage, &v1.RevokePackageRequest{Tenant: "lab1", Id: "nopackage"})
		},
		"CreateStudyLink": func(c clients) outcome {
			return call(c.studyLinks.CreateStudyLink, &v1.CreateStudyLinkRequest{Tenant: "lab1", Study: "not/here"})
		},
		"GetStudyLink": func(c clients) outcome {
			return call(c.studyLinks.GetStudyLink, &v1.GetStudyLinkRequest{Tenant: "lab1", Id: "nolink"})
		},
		"ListStudyLinks": func(c clients) outcome {
			return call(c.studyLinks.ListStudyLinks, &v1.ListStudyLinksRequest{Tenant: "lab1"})
		},
		"RevokeStudyLink": func(c clients) outcome {
			return call(c.studyLinks.RevokeStudyLink, &v1.RevokeStudyLinkRequest{Tenant: "lab1", Id: "nolink"})
		},
		"CreateDataset": func(c clients) outcome {
			return call(c.datasets.CreateDataset, &v1.CreateDatasetRequest{Tenant: "lab1", Uids: []string{"2.25.1"}})
		},
		"GetDataset": func(c clients) outcome {
			return call(c.datasets.GetDataset, &v1.GetDatasetRequest{Tenant: "lab1", Id: "nodataset"})
		},
		"ListDatasets": func(c clients) outcome {
			return call(c.datasets.ListDatasets, &v1.ListDatasetsRequest{Tenant: "lab1"})
		},
		"ListDatasetMembers": func(c clients) outcome {
			return call(c.datasets.ListDatasetMembers, &v1.ListDatasetMembersRequest{Tenant: "lab1", Id: "nodataset"})
		},
		"ResolveDataset": func(c clients) outcome {
			return call(c.datasets.ResolveDataset, &v1.ResolveDatasetRequest{Tenant: "lab1", Id: "nodataset"})
		},
		"DeleteDataset": func(c clients) outcome {
			return call(c.datasets.DeleteDataset, &v1.DeleteDatasetRequest{Tenant: "lab1", Id: "nodataset"})
		},
		"ReclaimTenant": func(c clients) outcome {
			return call(c.tenants.ReclaimTenant, &v1.ReclaimTenantRequest{Name: "lab1"})
		},
		"RestoreTenant": func(c clients) outcome {
			return call(c.tenants.RestoreTenant, &v1.RestoreTenantRequest{Name: "lab1"})
		},
	}
	for name, call := range tenantMethods("lab1") {
		m[name] = call
	}
	return m
}

// tenantMethods returns one call of each method of the four services that
// act inside one tenant, into the tenant named name.
func tenantMethods(name string) map[string]func(clients) outcome {
	return map[string]func(clients) outcome{
		"CreateStorage": createStorage(name, dirStorage("main", "fast", "mri")),
		"GetStorage": func(c clients) outcome {
			return call(c.storages.GetStorage, &v1.GetStorageRequest{Tenant: name, Name: "main"})
		},
		"ListStorages": func(c clients) outcome {
			return call(c.storages.ListStorages, &v1.ListStoragesRequest{Tenant: name})
		},
		"UpdateStorage": func(c clients) outcome {
			return call(c.storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: name, Storage: &v1.Storage{Name: "main"}, UpdateMask: mask("capacity_bytes")})
		},
		"DeleteStorage": func(c clients) outcome {
			return call(c.storages.DeleteStorage, &v1.DeleteStorageRequest{Tenant: name, Name: "main"})
		},
		"TestStorage": func(c clients) outcome {
			return call(c.storages.TestStorage, &v1.TestStorageRequest{Tenant: name, Name: "main"})
		},
		"CreateReceiver": createReceiver(name, dimseReceiver("scanner1", "main", 11112)),
		"GetReceiver": func(c clients) outcome {
			return call(c.receivers.GetReceiver, &v1.GetReceiverRequest{Tenant: name, Name: "scanner1"})
		},
		"ListReceivers": func(c clients) outcome {
			return call(c.receivers.ListReceivers, &v1.ListReceiversRequest{Tenant: name})
		},
		"UpdateReceiver": func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: name, Receiver: &v1.Receiver{Name: "scanner1", Enabled: true}, UpdateMask: mask("enabled")})
		},
		"DeleteReceiver": func(c clients) outcome {
			return call(c.receivers.DeleteReceiver, &v1.DeleteReceiverRequest{Tenant: name, Name: "scanner1"})
		},
		"TestNaming": func(c clients) outcome {
			return call(c.receivers.TestNaming, &v1.TestNamingRequest{Tenant: name, Receiver: "scanner1", Samples: []*v1.NamingSample{{}}})
		},
		"ListNamingPresets": func(c clients) outcome {
			return call(c.receivers.ListNamingPresets, &v1.ListNamingPresetsRequest{Tenant: name})
		},
		"TryReceiverProfile": func(c clients) outcome {
			return call(c.receivers.TryReceiverProfile, &v1.TryReceiverProfileRequest{Tenant: name, Receiver: "scanner1", Profile: "research", ProfileVersion: 1})
		},
		"ListReceptions": func(c clients) outcome {
			return call(c.receptions.ListReceptions, &v1.ListReceptionsRequest{Tenant: name})
		},
		"GetReception": func(c clients) outcome {
			return call(c.receptions.GetReception, &v1.GetReceptionRequest{Tenant: name, Id: "r1"})
		},
		"RetryReception": func(c clients) outcome {
			return call(c.receptions.RetryReception, &v1.RetryReceptionRequest{Tenant: name, Id: "r1"})
		},
		"DiscardReception": func(c clients) outcome {
			return call(c.receptions.DiscardReception, &v1.DiscardReceptionRequest{Tenant: name, Id: "r1", Reason: "x"})
		},
		"GetSeriesMetadata": func(c clients) outcome {
			return call(c.metadata.GetSeriesMetadata, &v1.GetSeriesMetadataRequest{Tenant: name, PatientLabel: "S1", StudyLabel: "E1", SeriesLabel: "T1"})
		},
		"GetInstanceMetadata": func(c clients) outcome {
			return call(c.metadata.GetInstanceMetadata, &v1.GetInstanceMetadataRequest{Tenant: name, PatientLabel: "S1", StudyLabel: "E1", SeriesLabel: "T1", InstanceId: "2.25.1"})
		},
		"ReadFiles": func(c clients) outcome {
			return readFilesOnce(c, &v1.ReadFilesRequest{Tenant: name, PatientLabel: "S1", StudyLabel: "E1", SeriesLabel: "T1"})
		},
		"ListPatients": func(c clients) outcome { return call(c.catalog.ListPatients, &v1.ListPatientsRequest{Tenant: name}) },
		"GetPatient": func(c clients) outcome {
			return call(c.catalog.GetPatient, &v1.GetPatientRequest{Tenant: name, PatientLabel: "S1"})
		},
		"ListStudies": func(c clients) outcome { return call(c.catalog.ListStudies, &v1.ListStudiesRequest{Tenant: name}) },
		"BatchGetPatients": func(c clients) outcome {
			return call(c.catalog.BatchGetPatients, &v1.BatchGetPatientsRequest{Tenant: name})
		},
		"BatchGetStudies": func(c clients) outcome {
			return call(c.catalog.BatchGetStudies, &v1.BatchGetStudiesRequest{Tenant: name})
		},
		"GetStudy": func(c clients) outcome {
			return call(c.catalog.GetStudy, &v1.GetStudyRequest{Tenant: name, PatientLabel: "S1", StudyLabel: "E1"})
		},
		"ListSeries": func(c clients) outcome { return call(c.catalog.ListSeries, &v1.ListSeriesRequest{Tenant: name}) },
		"GetSeries": func(c clients) outcome {
			return call(c.catalog.GetSeries, &v1.GetSeriesRequest{Tenant: name, PatientLabel: "S1", StudyLabel: "E1", SeriesLabel: "T1"})
		},
		"ListQuarantinedFiles": func(c clients) outcome {
			return call(c.quarantine.ListQuarantinedFiles, &v1.ListQuarantinedFilesRequest{Tenant: name})
		},
		"GetQuarantinedFile": func(c clients) outcome {
			return call(c.quarantine.GetQuarantinedFile, &v1.GetQuarantinedFileRequest{Tenant: name, Id: "q1"})
		},
		"ReleaseQuarantinedFile": func(c clients) outcome {
			return call(c.quarantine.ReleaseQuarantinedFile, &v1.ReleaseQuarantinedFileRequest{Tenant: name, Id: "q1", Mode: v1.ReleaseMode_RELEASE_MODE_AS_IS})
		},
		"RejectQuarantinedFile": func(c clients) outcome {
			return call(c.quarantine.RejectQuarantinedFile, &v1.RejectQuarantinedFileRequest{Tenant: name, Id: "q1", Reason: "x"})
		},
		"GetStatus": func(c clients) outcome {
			return call(c.monitor.GetStatus, &v1.GetStatusRequest{Scope: tenantScope(name)})
		},
		"CreateSender": func(c clients) outcome {
			return call(c.senders.CreateSender, &v1.CreateSenderRequest{Tenant: name, Sender: dimseTo("pacs", "pacs.lab.example", 104)})
		},
		"GetSender": func(c clients) outcome {
			return call(c.senders.GetSender, &v1.GetSenderRequest{Tenant: name, Name: "pacs"})
		},
		"ListSenders": func(c clients) outcome { return call(c.senders.ListSenders, &v1.ListSendersRequest{Tenant: name}) },
		"UpdateSender": func(c clients) outcome {
			return call(c.senders.UpdateSender, &v1.UpdateSenderRequest{Tenant: name, Sender: &v1.Sender{Name: "pacs"}, UpdateMask: mask("enabled")})
		},
		"DeleteSender": func(c clients) outcome {
			return call(c.senders.DeleteSender, &v1.DeleteSenderRequest{Tenant: name, Name: "pacs"})
		},
		"TestSender": func(c clients) outcome {
			return call(c.senders.TestSender, &v1.TestSenderRequest{Tenant: name, Name: "pacs"})
		},
		"CreateJob": func(c clients) outcome {
			return call(c.jobs.CreateJob, &v1.CreateJobRequest{Tenant: name, Kind: &v1.CreateJobRequest_Send{Send: target("pacs", "S1")}})
		},
		"GetJob":    func(c clients) outcome { return call(c.jobs.GetJob, &v1.GetJobRequest{Tenant: name, Id: "j1"}) },
		"ListJobs":  func(c clients) outcome { return call(c.jobs.ListJobs, &v1.ListJobsRequest{Tenant: name}) },
		"CancelJob": func(c clients) outcome { return call(c.jobs.CancelJob, &v1.CancelJobRequest{Tenant: name, Id: "j1"}) },
		"PauseJob":  func(c clients) outcome { return call(c.jobs.PauseJob, &v1.PauseJobRequest{Tenant: name, Id: "j1"}) },
		"ResumeJob": func(c clients) outcome { return call(c.jobs.ResumeJob, &v1.ResumeJobRequest{Tenant: name, Id: "j1"}) },
		"RetryJob":  func(c clients) outcome { return call(c.jobs.RetryJob, &v1.RetryJobRequest{Tenant: name, Id: "j1"}) },
		"ListImportFiles": func(c clients) outcome {
			return call(c.jobs.ListImportFiles, &v1.ListImportFilesRequest{Tenant: name, Id: "j1"})
		},
		"ListImportUnits": func(c clients) outcome {
			return call(c.jobs.ListImportUnits, &v1.ListImportUnitsRequest{Tenant: name, Id: "j1"})
		},
		"ListJobFailures": func(c clients) outcome {
			return call(c.jobs.ListJobFailures, &v1.ListJobFailuresRequest{Tenant: name, Id: "j1"})
		},
		"Watch": func(c clients) outcome { return watchOnce(c, &v1.WatchRequest{Scope: tenantScope(name)}) },
		"CreateProfileVersion": func(c clients) outcome {
			return call(c.profiles.CreateProfileVersion, &v1.CreateProfileVersionRequest{Tenant: name, Name: "research", Document: &v1.ProfileDocument{}})
		},
		"GetProfileVersion": func(c clients) outcome {
			return call(c.profiles.GetProfileVersion, &v1.GetProfileVersionRequest{Tenant: name, Name: "research"})
		},
		"ListProfiles": func(c clients) outcome { return call(c.profiles.ListProfiles, &v1.ListProfilesRequest{Tenant: name}) },
		"ListProfileVersions": func(c clients) outcome {
			return call(c.profiles.ListProfileVersions, &v1.ListProfileVersionsRequest{Tenant: name, Name: "research"})
		},
		"ValidateProfile": func(c clients) outcome {
			return call(c.profiles.ValidateProfile, &v1.ValidateProfileRequest{Tenant: name, Document: &v1.ProfileDocument{}})
		},
		"TryProfile": func(c clients) outcome {
			return call(c.profiles.TryProfile, &v1.TryProfileRequest{Tenant: name, Profile: &v1.TrialProfile{Kind: &v1.TrialProfile_Document{Document: &v1.ProfileDocument{}}}})
		},
		"ExplainProfile": func(c clients) outcome {
			return call(c.profiles.ExplainProfile, &v1.ExplainProfileRequest{Tenant: name, Profile: &v1.TrialProfile{Kind: &v1.TrialProfile_Document{Document: &v1.ProfileDocument{}}}})
		},
		"DiffProfileVersions": func(c clients) outcome {
			return call(c.profiles.DiffProfileVersions, &v1.DiffProfileVersionsRequest{Tenant: name, Name: "research"})
		},
		"DescribeProfile": func(c clients) outcome {
			return call(c.profiles.DescribeProfile, &v1.DescribeProfileRequest{Tenant: name, Profile: &v1.TrialProfile{Kind: &v1.TrialProfile_Document{Document: &v1.ProfileDocument{}}}})
		},
		"Code": func(c clients) outcome {
			return call(c.deid.Code, &v1.CodeRequest{Tenant: name, Value: "ID-1"})
		},
		"ImportLookupCodes": func(c clients) outcome {
			return call(c.deid.ImportLookupCodes, &v1.ImportLookupCodesRequest{Tenant: name, Table: "t", Entries: []*v1.LookupEntry{{Value: "a", Code: "A"}}})
		},
		"ListLookupTables": func(c clients) outcome {
			return call(c.deid.ListLookupTables, &v1.ListLookupTablesRequest{Tenant: name})
		},
		"Search": func(c clients) outcome {
			return call(c.search.Search, &v1.SearchRequest{Tenant: name})
		},
		"ListSearchAttributes": func(c clients) outcome {
			return call(c.search.ListSearchAttributes, &v1.ListSearchAttributesRequest{Tenant: name})
		},
		"GetStudyIngest": func(c clients) outcome {
			return call(c.receptions.GetStudyIngest, &v1.GetStudyIngestRequest{Tenant: name, PatientLabel: "pat-1", StudyLabel: "stu-1"})
		},
		"CreateWebhook": func(c clients) outcome {
			return call(c.webhooks.CreateWebhook, &v1.CreateWebhookRequest{Tenant: name, Name: "w", Url: "https://hooks.example.org/in"})
		},
		"GetWebhook": func(c clients) outcome {
			return call(c.webhooks.GetWebhook, &v1.GetWebhookRequest{Tenant: name, Name: "w"})
		},
		"ListWebhooks": func(c clients) outcome {
			return call(c.webhooks.ListWebhooks, &v1.ListWebhooksRequest{Tenant: name})
		},
		"UpdateWebhook": func(c clients) outcome {
			return call(c.webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: name, Webhook: &v1.Webhook{Name: "w"}})
		},
		"DeleteWebhook": func(c clients) outcome {
			return call(c.webhooks.DeleteWebhook, &v1.DeleteWebhookRequest{Tenant: name, Name: "w"})
		},
		"RotateWebhookSecret": func(c clients) outcome {
			return call(c.webhooks.RotateWebhookSecret, &v1.RotateWebhookSecretRequest{Tenant: name, Name: "w"})
		},
		"PauseWebhook": func(c clients) outcome {
			return call(c.webhooks.PauseWebhook, &v1.PauseWebhookRequest{Tenant: name, Name: "w"})
		},
		"ResumeWebhook": func(c clients) outcome {
			return call(c.webhooks.ResumeWebhook, &v1.ResumeWebhookRequest{Tenant: name, Name: "w"})
		},
		"SkipWebhookEvent": func(c clients) outcome {
			return call(c.webhooks.SkipWebhookEvent, &v1.SkipWebhookEventRequest{Tenant: name, Name: "w", Cursor: "1"})
		},
		"ListWebhookDeliveries": func(c clients) outcome {
			return call(c.webhooks.ListWebhookDeliveries, &v1.ListWebhookDeliveriesRequest{Tenant: name, Name: "w"})
		},
		"TestWebhook": func(c clients) outcome {
			return call(c.webhooks.TestWebhook, &v1.TestWebhookRequest{Tenant: name, Name: "w"})
		},
		"BackfillAttribute": func(c clients) outcome {
			return call(c.search.BackfillAttribute, &v1.BackfillAttributeRequest{Tenant: name, Attribute: "Modality"})
		},
		"AddSearchAttribute": func(c clients) outcome {
			return call(c.search.AddSearchAttribute, &v1.AddSearchAttributeRequest{Tenant: name, Attribute: "ContrastBolusAgent"})
		},
		"RemoveSearchAttribute": func(c clients) outcome {
			return call(c.search.RemoveSearchAttribute, &v1.RemoveSearchAttributeRequest{Tenant: name, Attribute: "ContrastBolusAgent"})
		},
		"SaveSearch": func(c clients) outcome {
			return call(c.search.SaveSearch, &v1.SaveSearchRequest{Tenant: name, Name: "guard"})
		},
		"GetSavedSearch": func(c clients) outcome {
			return call(c.search.GetSavedSearch, &v1.GetSavedSearchRequest{Tenant: name, Name: "guard"})
		},
		"ListSavedSearches": func(c clients) outcome {
			return call(c.search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: name})
		},
		"DeleteSavedSearch": func(c clients) outcome {
			return call(c.search.DeleteSavedSearch, &v1.DeleteSavedSearchRequest{Tenant: name, Name: "guard"})
		},
		"AddTopics": func(c clients) outcome {
			return call(c.topics.AddTopics, &v1.AddTopicsRequest{Tenant: name, Target: &v1.TopicTarget{PatientLabel: "P1"}, Topics: []string{"guard"}})
		},
		"RemoveTopics": func(c clients) outcome {
			return call(c.topics.RemoveTopics, &v1.RemoveTopicsRequest{Tenant: name, Target: &v1.TopicTarget{PatientLabel: "P1"}, Topics: []string{"guard"}})
		},
		"GetTopics": func(c clients) outcome {
			return call(c.topics.GetTopics, &v1.GetTopicsRequest{Tenant: name, Target: &v1.TopicTarget{PatientLabel: "P1"}})
		},
		"ListTopicNames": func(c clients) outcome {
			return call(c.topics.ListTopicNames, &v1.ListTopicNamesRequest{Tenant: name})
		},
		"ChangeTopicsBySearch": func(c clients) outcome {
			return call(c.topics.ChangeTopicsBySearch, &v1.ChangeTopicsBySearchRequest{Tenant: name, Level: v1.TopicLevel_TOPIC_LEVEL_SERIES, Add: []string{"guard"}})
		},
		"CreatePixelTemplates": func(c clients) outcome {
			return call(c.deid.CreatePixelTemplates, &v1.CreatePixelTemplatesRequest{Tenant: name, Templates: []*v1.PixelTemplate{validTemplate("Guard Co", "G1", 32, 32)}})
		},
		"DeletePixelTemplate": func(c clients) outcome {
			return call(c.deid.DeletePixelTemplate, &v1.DeletePixelTemplateRequest{Tenant: name, Manufacturer: "Guard Co", Model: "G1", Rows: 32, Columns: 32})
		},
		"UpdatePixelTemplate": func(c clients) outcome {
			return call(c.deid.UpdatePixelTemplate, &v1.UpdatePixelTemplateRequest{Tenant: name, Template: validTemplate("Guard Co", "G1", 32, 32)})
		},
		"ListPixelTemplates": func(c clients) outcome {
			return call(c.deid.ListPixelTemplates, &v1.ListPixelTemplatesRequest{Tenant: name})
		},
		"GetCoverage": func(c clients) outcome {
			return call(c.deid.GetCoverage, &v1.GetCoverageRequest{Tenant: name})
		},
		"RefreshCoverage": func(c clients) outcome {
			return call(c.deid.RefreshCoverage, &v1.RefreshCoverageRequest{Tenant: name})
		},
		"Delete": func(c clients) outcome {
			return call(c.corrections.Delete, &v1.DeleteRequest{Tenant: name, Target: &v1.CorrectionTarget{PatientLabel: "S1"}, Reason: "x", ValidateOnly: true})
		},
		"DeleteBatch": func(c clients) outcome {
			return call(c.corrections.DeleteBatch, &v1.DeleteBatchRequest{Tenant: name, Targets: []*v1.CorrectionTarget{{PatientLabel: "S1"}}, Reason: "x", ValidateOnly: true})
		},
		"CreateTransfer": func(c clients) outcome {
			return call(c.transfers.CreateTransfer, &v1.CreateTransferRequest{Tenant: name, PatientLabel: "S1", TargetTenant: "lab2", Reason: "x", ValidateOnly: true})
		},
		"GetTransfer": func(c clients) outcome {
			return call(c.transfers.GetTransfer, &v1.GetTransferRequest{Tenant: name, Id: "j1"})
		},
		"GetTransferProvenance": func(c clients) outcome {
			return call(c.transfers.GetTransferProvenance, &v1.GetTransferProvenanceRequest{Tenant: name, SopInstanceUids: []string{"1.2.3"}})
		},
		"ListTransfers": func(c clients) outcome {
			return call(c.transfers.ListTransfers, &v1.ListTransfersRequest{Tenant: name})
		},
		"ListDeleteBatchTargets": func(c clients) outcome {
			return call(c.corrections.ListDeleteBatchTargets, &v1.ListDeleteBatchTargetsRequest{Tenant: name, JobId: "j1"})
		},
		"Relabel": func(c clients) outcome {
			return call(c.corrections.Relabel, &v1.RelabelRequest{Tenant: name, Target: &v1.CorrectionTarget{PatientLabel: "S1"}, ToLabel: "S2", Reason: "x"})
		},
		"Replace": func(c clients) outcome {
			return call(c.corrections.Replace, &v1.ReplaceRequest{Tenant: name, QuarantinedFile: "q1", Reason: "x"})
		},
		"Edit": func(c clients) outcome {
			return call(c.corrections.Edit, &v1.EditRequest{Tenant: name, Target: &v1.CorrectionTarget{PatientLabel: "S1"},
				Changes: []*v1.EditChange{{Attribute: "SeriesDescription", Value: "x"}}, Reason: "x", ValidateOnly: true})
		},
		"Move": func(c clients) outcome {
			return call(c.corrections.Move, &v1.MoveRequest{Tenant: name, PatientLabel: "S1", StudyLabel: "E1", ToPatientLabel: "S2", Reason: "x",
				ValidateOnly: true})
		},
		"Merge": func(c clients) outcome {
			return call(c.corrections.Merge, &v1.MergeRequest{Tenant: name, PatientLabel: "S1", IntoPatientLabel: "S2", Reason: "x", ValidateOnly: true})
		},
		"ListCorrections": func(c clients) outcome {
			return call(c.corrections.ListCorrections, &v1.ListCorrectionsRequest{Tenant: name})
		},
		"GetCorrection": func(c clients) outcome {
			return call(c.corrections.GetCorrection, &v1.GetCorrectionRequest{Tenant: name, Id: correctionULID})
		},
		"UndoCorrection": func(c clients) outcome {
			return call(c.corrections.UndoCorrection, &v1.UndoCorrectionRequest{Tenant: name, Id: correctionULID, Reason: "x"})
		},
		"ListRejections": func(c clients) outcome {
			return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: name})
		},
		"GetRejection": func(c clients) outcome {
			return call(c.rejections.GetRejection, &v1.GetRejectionRequest{Tenant: name, Id: correctionULID})
		},
		"UndoRejection": func(c clients) outcome {
			return call(c.rejections.UndoRejection, &v1.UndoRejectionRequest{Tenant: name, Id: correctionULID, Reason: "x"})
		},
		"PurgeCorrection": func(c clients) outcome {
			return call(c.corrections.PurgeCorrection, &v1.PurgeCorrectionRequest{Tenant: name, Id: correctionULID})
		},
		"AllowArrivals": func(c clients) outcome {
			return call(c.corrections.AllowArrivals, &v1.AllowArrivalsRequest{Tenant: name, Id: correctionULID, Reason: "x",
				Value: &v1.HeldValue{Kind: v1.HeldValueKind_HELD_VALUE_KIND_PATIENT, Value: "S1"}})
		},
		"ListScrubFindings": func(c clients) outcome {
			return call(c.corrections.ListScrubFindings, &v1.ListScrubFindingsRequest{Tenant: name})
		},
		"ResolveInstances": func(c clients) outcome {
			return call(c.corrections.ResolveInstances, &v1.ResolveInstancesRequest{Tenant: name, Members: []*v1.InstanceRef{{InstanceId: "2.25.1", Revision: 1}}})
		},
		"ListReplicas": func(c clients) outcome {
			return call(c.replicas.ListReplicas, &v1.ListReplicasRequest{Tenant: name})
		},
		"AttachReplica": func(c clients) outcome {
			return call(c.replicas.AttachReplica, &v1.AttachReplicaRequest{Tenant: name, Replica: "copy", Primary: "main"})
		},
		"DetachReplica": func(c clients) outcome {
			return call(c.replicas.DetachReplica, &v1.DetachReplicaRequest{Tenant: name, Replica: "copy"})
		},
		"Repair": func(c clients) outcome {
			return call(c.replicas.Repair, &v1.RepairRequest{Tenant: name, Storage: "main", All: true})
		},
		"SwitchStorage": func(c clients) outcome {
			return call(c.replicas.SwitchStorage, &v1.SwitchStorageRequest{Tenant: name, Primary: "main", Replica: "copy", ValidateOnly: true})
		},
		"BackfillReplica": func(c clients) outcome {
			return call(c.replicas.BackfillReplica, &v1.BackfillReplicaRequest{Tenant: name, Replica: "copy"})
		},
		"Recall": func(c clients) outcome {
			return call(c.replicas.Recall, &v1.RecallRequest{Tenant: name, PatientLabel: "SUBJ"})
		},
		"VerifySample": func(c clients) outcome {
			return call(c.replicas.VerifySample, &v1.VerifySampleRequest{Tenant: name, Storage: "main", Count: 1})
		},
		"CreateRetentionRule": func(c clients) outcome {
			return call(c.retention.CreateRetentionRule, &v1.CreateRetentionRuleRequest{Tenant: name, Rule: &v1.RetentionRule{Name: "r", KeepAtLeast: &v1.RetentionPeriod{Years: 1}}})
		},
		"GetRetentionRule": func(c clients) outcome {
			return call(c.retention.GetRetentionRule, &v1.GetRetentionRuleRequest{Tenant: name, Name: "r"})
		},
		"ListRetentionRules": func(c clients) outcome {
			return call(c.retention.ListRetentionRules, &v1.ListRetentionRulesRequest{Tenant: name})
		},
		"UpdateRetentionRule": func(c clients) outcome {
			return call(c.retention.UpdateRetentionRule, &v1.UpdateRetentionRuleRequest{Tenant: name, Rule: &v1.RetentionRule{Name: "r"},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"action"}}})
		},
		"DeleteRetentionRule": func(c clients) outcome {
			return call(c.retention.DeleteRetentionRule, &v1.DeleteRetentionRuleRequest{Tenant: name, Name: "r"})
		},
		"ListDueStudies": func(c clients) outcome {
			return call(c.retention.ListDueStudies, &v1.ListDueStudiesRequest{Tenant: name})
		},
		"Dispose": func(c clients) outcome {
			return call(c.retention.Dispose, &v1.DisposeRequest{Tenant: name, Rule: "r", Reason: "x", ValidateOnly: true})
		},
		"ConfirmClock": func(c clients) outcome {
			return call(c.retention.ConfirmClock, &v1.ConfirmClockRequest{Scope: &v1.Scope{Kind: &v1.Scope_Tenant{Tenant: name}},
				ObservedTime: timestamppb.Now(), Reason: "x"})
		},
		"GetHold": func(c clients) outcome {
			return call(c.retention.GetHold, &v1.GetHoldRequest{Tenant: name, Id: correctionULID})
		},
		"ListHolds": func(c clients) outcome {
			return call(c.retention.ListHolds, &v1.ListHoldsRequest{Tenant: name})
		},
		"PlaceHold": func(c clients) outcome {
			return call(c.retention.PlaceHold, &v1.PlaceHoldRequest{Tenant: name, Target: &v1.HoldTarget{PatientLabel: "S01"}, Reason: "x"})
		},
		"ReleaseHold": func(c clients) outcome {
			return call(c.retention.ReleaseHold, &v1.ReleaseHoldRequest{Tenant: name, Id: correctionULID, Reason: "x"})
		},
		"MakeLinks": func(c clients) outcome {
			return call(c.data.MakeLinks, &v1.MakeLinksRequest{Tenant: name, PatientLabel: "S01", StudyLabel: "E01", SeriesLabel: "T1"})
		},
		"GetJobReport": func(c clients) outcome {
			return call(c.jobs.GetJobReport, &v1.GetJobReportRequest{Tenant: name, Id: correctionULID})
		},
		"DecideQuarantinedFiles": func(c clients) outcome {
			return call(c.quarantine.DecideQuarantinedFiles, &v1.DecideQuarantinedFilesRequest{Tenant: name,
				Filter: &v1.ListQuarantinedFilesRequest{Tenant: name}, Decision: v1.QuarantineDecision_QUARANTINE_DECISION_REJECT, Reason: "x", ValidateOnly: true})
		},
		"CreateNode": func(c clients) outcome {
			return call(c.nodes.CreateNode, &v1.CreateNodeRequest{Tenant: name, Node: &v1.Node{Name: "n",
				Type: &v1.Node_Dimse{Dimse: &v1.DimseNode{Host: "pacs.lab.example", Port: 104, CalledAeTitle: "PACS"}}}})
		},
		"GetNode":   func(c clients) outcome { return call(c.nodes.GetNode, &v1.GetNodeRequest{Tenant: name, Name: "n"}) },
		"ListNodes": func(c clients) outcome { return call(c.nodes.ListNodes, &v1.ListNodesRequest{Tenant: name}) },
		"UpdateNode": func(c clients) outcome {
			return call(c.nodes.UpdateNode, &v1.UpdateNodeRequest{Tenant: name, Node: &v1.Node{Name: "n", MaxAssociations: 2},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_associations"}}})
		},
		"DeleteNode": func(c clients) outcome {
			return call(c.nodes.DeleteNode, &v1.DeleteNodeRequest{Tenant: name, Name: "n"})
		},
		"EchoNode": func(c clients) outcome { return call(c.nodes.EchoNode, &v1.EchoNodeRequest{Tenant: name, Name: "n"}) },
		"Query": func(c clients) outcome {
			return queryAll(c, &v1.QueryRequest{Tenant: name, Node: "n", Condition: "PatientName = X"})
		},
		"Retrieve": func(c clients) outcome {
			return call(c.nodes.Retrieve, &v1.RetrieveRequest{Tenant: name, Node: "n", StudyInstanceUids: []string{"2.25.1"}, Reason: "x"})
		},
		"CreateStep": func(c clients) outcome {
			return call(c.worklist.CreateStep, &v1.CreateStepRequest{Tenant: name, Attributes: "{}"})
		},
		"UpdateStep": func(c clients) outcome {
			return call(c.worklist.UpdateStep, &v1.UpdateStepRequest{Tenant: name, Id: correctionULID, Attributes: "{}"})
		},
		"CancelStep": func(c clients) outcome {
			return call(c.worklist.CancelStep, &v1.CancelStepRequest{Tenant: name, Id: correctionULID})
		},
		"GetStep": func(c clients) outcome {
			return call(c.worklist.GetStep, &v1.GetStepRequest{Tenant: name, Id: correctionULID})
		},
		"ListSteps": func(c clients) outcome { return call(c.worklist.ListSteps, &v1.ListStepsRequest{Tenant: name}) },
		"CreatePreparedPatient": func(c clients) outcome {
			return call(c.prepared.CreatePreparedPatient, &v1.CreatePreparedPatientRequest{Tenant: name, Label: "pat-1"})
		},
		"CreatePreparedStudy": func(c clients) outcome {
			return call(c.prepared.CreatePreparedStudy, &v1.CreatePreparedStudyRequest{Tenant: name, PatientLabel: "pat-1"})
		},
		"GetPreparedPatient": func(c clients) outcome {
			return call(c.prepared.GetPreparedPatient, &v1.GetPreparedPatientRequest{Tenant: name, Id: preparedPatientID})
		},
		"GetPreparedStudy": func(c clients) outcome {
			return call(c.prepared.GetPreparedStudy, &v1.GetPreparedStudyRequest{Tenant: name, Id: preparedStudyID})
		},
		"ListPreparedPatients": func(c clients) outcome {
			return call(c.prepared.ListPreparedPatients, &v1.ListPreparedPatientsRequest{Tenant: name})
		},
		"ListPreparedStudies": func(c clients) outcome {
			return call(c.prepared.ListPreparedStudies, &v1.ListPreparedStudiesRequest{Tenant: name})
		},
		"UpdatePreparedPatient": func(c clients) outcome {
			return call(c.prepared.UpdatePreparedPatient, &v1.UpdatePreparedPatientRequest{Tenant: name, Id: preparedPatientID, Label: "pat-2", Etag: "x", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"label"}}})
		},
		"UpdatePreparedStudy": func(c clients) outcome {
			return call(c.prepared.UpdatePreparedStudy, &v1.UpdatePreparedStudyRequest{Tenant: name, Id: preparedStudyID, StudyLabel: "stu-2", Etag: "x", UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"study_label"}}})
		},
		"RemovePreparedPatient": func(c clients) outcome {
			return call(c.prepared.RemovePreparedPatient, &v1.RemovePreparedPatientRequest{Tenant: name, Id: preparedPatientID, Reason: "x"})
		},
		"RemovePreparedStudy": func(c clients) outcome {
			return call(c.prepared.RemovePreparedStudy, &v1.RemovePreparedStudyRequest{Tenant: name, Id: preparedStudyID, Reason: "x"})
		},
		"CreateRuleSet": func(c clients) outcome {
			return call(c.routes.CreateRuleSet, &v1.CreateRuleSetRequest{Tenant: name, Receiver: "r", RuleSet: &v1.RuleSet{}})
		},
		"GetRuleSet": func(c clients) outcome {
			return call(c.routes.GetRuleSet, &v1.GetRuleSetRequest{Tenant: name, Receiver: "r"})
		},
		"ListRuleSets": func(c clients) outcome {
			return call(c.routes.ListRuleSets, &v1.ListRuleSetsRequest{Tenant: name, Receiver: "r"})
		},
		"ActivateRuleSet": func(c clients) outcome {
			return call(c.routes.ActivateRuleSet, &v1.ActivateRuleSetRequest{Tenant: name, Receiver: "r", Version: 1})
		},
		"ExplainRoute": func(c clients) outcome {
			return call(c.routes.ExplainRoute, &v1.ExplainRouteRequest{Tenant: name, Receiver: "r"})
		},
		"DryRunRoutes": func(c clients) outcome {
			return call(c.routes.DryRunRoutes, &v1.DryRunRoutesRequest{Tenant: name, Receiver: "r"})
		},
		"GetRouteHits": func(c clients) outcome {
			return call(c.routes.GetRouteHits, &v1.GetRouteHitsRequest{Tenant: name, Receiver: "r"})
		},
	}
}

// correctionULID is an operation id no correction of a test has.
const correctionULID = "01jd0000000000000000000000"

// TestNoDecisionIsInternal guards the rule that a handler never decides by
// itself: when the server did not put a Decision in the context, every
// method answers INTERNAL with the fixed message, logs it, and changes
// nothing, even for the local operator, who would be allowed everything.
func TestNoDecisionIsInternal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.decide.Store(false)
	methods := everyMethod(f)
	if len(methods) != len(contractMethods()) {
		t.Fatalf("everyMethod has %d methods, the contract %d", len(methods), len(contractMethods()))
	}
	for name, m := range methods {
		o := m(f.as(local))
		if o.code() != connect.CodeInternal || o.message() != "internal error" {
			t.Errorf("%s without a decision: %v, %q", name, o.code(), o.message())
		}
	}
	if n := strings.Count(f.log.String(), "without an access decision"); n != len(methods) {
		t.Errorf("%d log lines about a missing decision, want %d", n, len(methods))
	}
	if _, err := f.master.TenantByName(ctx, "lab9"); err == nil {
		t.Error("CreateTenant acted without a decision")
	}
	if _, ok := f.registry.State("lab1"); !ok {
		t.Error("DeleteTenant acted without a decision")
	}
	if k, err := f.master.Key(ctx, f.noGrantID); err != nil || !k.Revoked.IsZero() {
		t.Error("RevokeKey acted without a decision")
	}
}

// TestEveryMethodWithTheMasterDown guards the unavailable line of every
// method: with the master database closed, each answers UNAVAILABLE, never a
// refusal or an internal error. The local operator calls, so the check reads
// nothing for most methods and the handler meets the closed master itself;
// WhoAmI, ListProfileBases, GetAuditPublicKey and ListBlocks are called with
// a key, since the local operator's call of any of them reads nothing at all
// (the audit public keys are derived from the key file, and the blocks are
// held in the server's memory).
func TestEveryMethodWithTheMasterDown(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.master.Close(); err != nil {
		t.Fatal(err)
	}
	for name, m := range everyMethod(f) {
		as := local
		if name == "WhoAmI" || name == "ListProfileBases" || name == "GetAuditPublicKey" || name == "ListBlocks" {
			as = f.instAdmin
		}
		if o := m(f.as(as)); o.code() != connect.CodeUnavailable {
			t.Errorf("%s with the master down: %v (%v)", name, o.code(), o.err)
		}
	}
}

// TestLaterLookupDoesNotUndoTheAccessRule guards the rule that a lookup
// after the check that finds no tenant answers as the check would: a key
// whose grant names a tenant the registry does not hold (here a row written
// to the master behind the registry's back, with the registry's rounds,
// which would reconcile it, an hour apart) is denied with the message of no
// grant, and only a caller who may list every tenant is told not found.
func TestLaterLookupDoesNotUndoTheAccessRule(t *testing.T) {
	t.Parallel()
	f := fixtureOn(t, newEnvChecking(t, time.Hour))
	row := master.Tenant{ID: "ghost-id", Name: "ghost", Driver: "sqlite", SealedAddress: []byte{1}, State: master.StateReady, Created: t0}
	if err := f.master.CreateTenant(ctx, row, f.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	admin, _ := f.key(master.Grant{Scope: master.TenantScope("ghost-id"), Role: master.RoleAdmin})
	calls := map[string]func(clients) outcome{
		"GetSetting": getSetting(testRetention, tenantScope("ghost")),
		"SetSetting": setSetting(testRetention, tenantScope("ghost"), "1d"),
		"UnsetSetting": func(c clients) outcome {
			return call(c.settings.UnsetSetting, &v1.UnsetSettingRequest{Name: testRetention, Scope: tenantScope("ghost")})
		},
		"ListSettings": func(c clients) outcome {
			return call(c.settings.ListSettings, &v1.ListSettingsRequest{Scope: tenantScope("ghost")})
		},
		"ListSettingDefinitions": func(c clients) outcome {
			return call(c.settings.ListSettingDefinitions, &v1.ListSettingDefinitionsRequest{Scope: tenantScope("ghost")})
		},
		"ListAuditEntries": func(c clients) outcome {
			return call(c.audit.ListAuditEntries, &v1.ListAuditEntriesRequest{Scope: tenantScope("ghost")})
		},
	}
	for name, m := range tenantMethods("ghost") {
		calls[name] = m
	}
	for name, m := range calls {
		if o := m(f.as(admin)); o.code() != connect.CodePermissionDenied || o.message() != access.MessageDenied {
			t.Errorf("%s by a key that may not list every tenant: %v %q, want permission denied %q", name, o.code(), o.message(), access.MessageDenied)
		}
		if o := m(f.as(local)); o.code() != connect.CodeNotFound || o.message() != access.MessageNoTenant {
			t.Errorf("%s by the local operator: %v %q, want not found", name, o.code(), o.message())
		}
	}
}

// TestReadsDoNotFailForTheirEntry guards the rule that a read never fails
// because its audit entry could not be queued: with the access package's
// audit writer closed, so every read's entry is dropped, reads still answer.
func TestReadsDoNotFailForTheirEntry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.access.Close(cctx); err != nil {
		t.Fatal(err)
	}
	reads := map[string]func(clients) outcome{
		"GetTenant":   func(c clients) outcome { return call(c.tenants.GetTenant, &v1.GetTenantRequest{Name: "lab1"}) },
		"ListTenants": func(c clients) outcome { return call(c.tenants.ListTenants, &v1.ListTenantsRequest{}) },
		"GetSetting":  getSetting(testRetention, installation()),
		"ListSettings": func(c clients) outcome {
			return call(c.settings.ListSettings, &v1.ListSettingsRequest{Scope: installation()})
		},
		"ListSettingDefinitions": func(c clients) outcome {
			return call(c.settings.ListSettingDefinitions, &v1.ListSettingDefinitionsRequest{Scope: installation()})
		},
		"ListAuditEntries": func(c clients) outcome {
			return call(c.audit.ListAuditEntries, &v1.ListAuditEntriesRequest{Scope: installation()})
		},
	}
	for name, m := range reads {
		if o := m(f.as(f.instAdmin)); o.err != nil {
			t.Errorf("%s with the audit writer closed: %v", name, o.err)
		}
	}
	if f.access.AuditStats().Dropped() == 0 {
		t.Error("no entry was dropped, so the test showed nothing")
	}
}

// TestTenantLogFallsBackToTheMaster guards the one choice of log for a
// read: a read on a tenant's scope is recorded in the tenant's log, and when
// that log does not take the entry, the entry is written to the
// installation's log with access.DetailRerouted and the tenant's name, and
// the read still answers.
func TestTenantLogFallsBackToTheMaster(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if o := createTenant("pg", pgType, pgAddress)(e.as(local)); o.err != nil {
		t.Fatal(o.err)
	}
	read := func() outcome {
		return call(e.as(local).settings.GetSetting, &v1.GetSettingRequest{Name: testRetention, Scope: tenantScope("pg")})
	}
	ok := read()
	if ok.err != nil || len(entriesOf(e.tenantLog("pg"), ok.requestID)) != 1 {
		t.Fatalf("a read with the tenant's log up: %v, not in the tenant's log", ok.err)
	}
	e.pg.setLogDown("pg", true)
	o := read()
	if o.err != nil {
		t.Fatalf("a read with the tenant's log down failed: %v", o.err)
	}
	got := entriesOf(e.masterLog(), o.requestID)
	if len(got) != 1 || got[0].Details[access.DetailRerouted] == "" || got[0].TenantName != "pg" || got[0].Outcome != master.OutcomeDone {
		t.Errorf("the master's log holds %+v for the read, want one entry marked rerouted", got)
	}
	e.pg.setLogDown("pg", false)
	if n := len(entriesOf(e.tenantLog("pg"), o.requestID)); n != 0 {
		t.Errorf("the tenant's log holds the rerouted entry too (%d)", n)
	}
	if e.access.AuditStats().Rerouted == 0 {
		t.Error("the audit writer counted no rerouted entry")
	}
}

// TestInternalCauseIsLoggedNotReturned guards the rule for an internal
// fault: the answer says "internal error" and nothing more, and the log has
// the cause under the request's id. The fault is an id source that makes a
// tenant id the master would refuse, which must not come back as the
// caller's invalid argument.
func TestInternalCauseIsLoggedNotReturned(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.badTenantID.Store(true)
	o := createTenant("lab2", sqliteType, "")(f.as(f.instAdmin))
	if o.code() != connect.CodeInternal || o.message() != "internal error" {
		t.Fatalf("got %v %q", o.code(), o.message())
	}
	log := f.log.String()
	if !strings.Contains(log, "request_id="+o.requestID) || !strings.Contains(log, "id source made a tenant id") {
		t.Errorf("the log does not hold the cause under the request id:\n%s", log)
	}
	en := entriesOf(f.masterLog(), o.requestID)
	if len(en) != 1 || en[0].Outcome != master.OutcomeFailed || strings.Contains(en[0].Reason, "id source") {
		t.Errorf("the entry is %+v", en)
	}
}

// TestStateIsTheRegistrys guards the rule that GetTenant and ListTenants
// answer the state the registry sees now, not the master's row, which the
// registry updates at most once a minute: a tenant whose database stops
// answering is shown unreachable at once, while its row still says ready.
func TestStateIsTheRegistrys(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if o := createTenant("pg", pgType, pgAddress)(e.as(local)); o.err != nil {
		t.Fatal(o.err)
	}
	e.pg.setDown("pg", true)
	deadline := time.Now().Add(10 * time.Second)
	for st, _ := e.registry.State("pg"); st.State != master.StateUnreachable; st, _ = e.registry.State("pg") {
		if time.Now().After(deadline) {
			t.Fatal("the registry did not see the tenant go down")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if row, err := e.master.TenantByName(ctx, "pg"); err != nil || row.State != master.StateReady {
		t.Fatalf("the master's row is %v (%v); the test needs it still ready", row.State, err)
	}
	got := call(e.as(local).tenants.GetTenant, &v1.GetTenantRequest{Name: "pg"})
	tn := got.res.(*v1.GetTenantResponse).GetTenant()
	if tn.GetState() != v1.TenantState_TENANT_STATE_UNREACHABLE || tn.GetStateReason() == "" {
		t.Errorf("GetTenant: %v", tn)
	}
	// The state time is when the registry's view began, not the creation.
	st, _ := e.registry.State("pg")
	if tn.GetStateTime() == nil || !tn.GetStateTime().AsTime().Equal(st.Since) || !tn.GetStateTime().AsTime().After(tn.GetCreateTime().AsTime()) {
		t.Errorf("GetTenant's state time is %v; the registry's view began %v, the tenant was created %v", tn.GetStateTime(), st.Since, tn.GetCreateTime())
	}
	if tn.GetStateTime().AsTime().Location() != time.UTC {
		t.Error("the state time is not UTC")
	}
	list := call(e.as(local).tenants.ListTenants, &v1.ListTenantsRequest{})
	if ts := list.res.(*v1.ListTenantsResponse).GetTenants(); len(ts) != 1 || ts[0].GetState() != v1.TenantState_TENANT_STATE_UNREACHABLE || !ts[0].GetStateTime().AsTime().Equal(st.Since) {
		t.Errorf("ListTenants: %v", ts)
	}
}

// TestTenantLifecycle guards a tenant's life end to end: a tenant created
// over the API is ready and has its database file; a tenant setting is set,
// read, unset and found in that tenant's audit log; after removal the
// registration is gone and the file is still there.
func TestTenantLifecycle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	admin := e.as(local)
	o := call(admin.tenants.CreateTenant, &v1.CreateTenantRequest{Name: "study", DatabaseType: sqliteType})
	if o.err != nil || o.res.(*v1.CreateTenantResponse).GetTenant().GetState() != v1.TenantState_TENANT_STATE_READY {
		t.Fatalf("create: %v %v", o.err, o.res)
	}
	file := filepath.Join(e.data, "tenants", "study.db")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the tenant's file: %v", err)
	}
	set := call(admin.settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testRetention, Scope: tenantScope("study"), Value: "30d"}})
	get := call(admin.settings.GetSetting, &v1.GetSettingRequest{Name: testRetention, Scope: tenantScope("study")})
	unset := call(admin.settings.UnsetSetting, &v1.UnsetSettingRequest{Name: testRetention, Scope: tenantScope("study")})
	for name, o := range map[string]outcome{"set": set, "get": get, "unset": unset} {
		if o.err != nil {
			t.Fatalf("%s: %v", name, o.err)
		}
	}
	if v := get.res.(*v1.GetSettingResponse).GetSetting(); v.GetValue() != "30d" || v.GetScope().GetTenant() != "study" {
		t.Errorf("get: %v", v)
	}
	if v := unset.res.(*v1.UnsetSettingResponse).GetSetting(); v.GetValue() != "365d" || v.GetScope().GetInstallation() == nil {
		t.Errorf("unset: %v", v)
	}
	log := e.tenantLog("study")
	for name, o := range map[string]outcome{"set": set, "get": get, "unset": unset} {
		if got := entriesOf(log, o.requestID); len(got) != 1 || got[0].Outcome != master.OutcomeDone || got[0].Object != testRetention {
			t.Errorf("%s: the tenant's log holds %+v", name, got)
		}
	}
	rm := call(admin.tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "study", ConfirmName: "study"})
	if rm.err != nil {
		t.Fatal(rm.err)
	}
	if _, err := e.master.TenantByName(ctx, "study"); err == nil {
		t.Error("the master still holds the tenant")
	}
	if _, ok := e.registry.State("study"); ok {
		t.Error("the registry still holds the tenant")
	}
	if o := call(admin.tenants.GetTenant, &v1.GetTenantRequest{Name: "study"}); o.code() != connect.CodeNotFound {
		t.Errorf("get after remove: %v", o.code())
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the file is gone after remove: %v", err)
	}
}

// TestDatabaseAddressIsFoundNowhere guards that a secret stays sealed: a
// database address given to CreateTenant, with a password, user and host that
// are each searched for, is in no response, no audit entry of either log, no
// log line, no error, and in the master's files only sealed. The test's
// driver repeats the address in its own error when the database is down, so
// the path where a driver is careless is covered too.
func TestDatabaseAddressIsFoundNowhere(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const (
		password = "Hunter2-Secret-9f3k"
		user     = "aliceuser7q"
		host     = "db-secret-host.internal"
	)
	address := "postgres://" + user + ":" + password + "@" + host + ":5432/lab?sslmode=verify-full"
	// Each secret is reported by its label only, so a failing run prints no
	// secret in the test's output.
	secrets := map[string]string{"the address": address, "the password": password, "the user": user, "the host": host}

	var seen []string
	record := func(o outcome) {
		if o.res != nil {
			b, err := protojson.Marshal(o.res)
			if err != nil {
				t.Fatal(err)
			}
			seen = append(seen, string(b))
		}
		if o.err != nil {
			seen = append(seen, o.err.Error(), o.message())
		}
	}
	admin := f.as(f.instAdmin)
	create := func(name, addr string, typ v1.DatabaseType) outcome {
		return call(admin.tenants.CreateTenant, &v1.CreateTenantRequest{Name: name, DatabaseType: typ, DatabaseAddress: addr})
	}
	o := create("pg1", address, pgType)
	if o.err != nil || o.res.(*v1.CreateTenantResponse).GetTenant().GetState() != v1.TenantState_TENANT_STATE_READY {
		t.Fatalf("create: %v %v", o.err, o.res)
	}
	record(o)
	record(create("pg1", address, pgType))        // conflict
	record(create("pg-bad", address, sqliteType)) // invalid
	// A database that does not answer at creation: its driver's error holds
	// the address.
	f.pg.setDown("pg2", true)
	record(create("pg2", address, pgType))
	record(call(admin.tenants.GetTenant, &v1.GetTenantRequest{Name: "pg2"}))
	// A database that stops answering after creation: the registry's
	// reason is made from a driver's error that holds the address.
	record(create("pg3", address, pgType))
	f.pg.setDown("pg3", true)
	f.advance(2 * registry.StateChangeInterval)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if row, err := f.master.TenantByName(ctx, "pg3"); err == nil && row.State == master.StateUnreachable {
			break
		}
	}
	record(call(admin.tenants.GetTenant, &v1.GetTenantRequest{Name: "pg3"}))
	record(call(admin.tenants.ListTenants, &v1.ListTenantsRequest{}))
	record(call(f.as(local).settings.GetSetting, &v1.GetSettingRequest{Name: testText, Scope: tenantScope("pg3")}))
	record(call(admin.tenants.GetTenant, &v1.GetTenantRequest{Name: "pg1"}))
	record(call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testText, Scope: installation(), Value: "1"}}))
	record(call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testText, Scope: tenantScope("pg1"), Value: "1"}}))
	record(call(f.as(local).audit.ListAuditEntries, &v1.ListAuditEntriesRequest{Scope: installation(), PageSize: 1000}))
	record(call(f.as(local).audit.ListAuditEntries, &v1.ListAuditEntriesRequest{Scope: tenantScope("pg1"), PageSize: 1000}))
	rm := call(admin.tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "pg1", ConfirmName: "pg1"})
	if rm.err != nil || rm.res.(*v1.DeleteTenantResponse).GetDataLocation() != "pg.location.test:5432/pg1" {
		t.Errorf("remove: %v %v", rm.err, rm.res)
	}
	record(rm)

	for _, en := range f.masterLog() {
		seen = append(seen, fmt.Sprintf("%+v", en))
	}
	seen = append(seen, f.log.String())
	for _, name := range []string{"master.db", "master.db-wal"} {
		b, err := os.ReadFile(filepath.Join(f.data, name)) //nolint:gosec // G304: a file of the test's own directory.
		if err == nil {
			seen = append(seen, string(b))
		}
	}
	if len(seen) < 15 {
		t.Fatalf("only %d texts were gathered", len(seen))
	}
	for label, s := range secrets {
		for i, text := range seen {
			if strings.Contains(text, s) {
				t.Errorf("text %d of %d gathered holds %s", i, len(seen), label)
			}
		}
	}
	if !strings.Contains(strings.Join(seen, "\n"), "pg.location.test") {
		t.Error("the location is in nothing gathered, so the search may have looked at the wrong texts")
	}
}

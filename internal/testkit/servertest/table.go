// SPDX-License-Identifier: Apache-2.0

package servertest

import (
	"slices"

	"google.golang.org/protobuf/proto"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// Entry is what one method needs in Table: a fixed requirement, or, when
// NewMsg is set, a requirement read from the request by Need.
type Entry struct {
	// Fixed is the requirement when it does not depend on the request.
	Fixed access.Requirement
	// NewMsg returns an empty request message; nil when Fixed applies.
	NewMsg func() proto.Message
	// Need maps a request to its requirement, when NewMsg is set.
	Need func(proto.Message) access.Requirement
}

// Table is a stand-in method-to-requirement table, keyed by full procedure
// name. It implements server.Methods for the server's tests and the
// stand-in program. It is test data: the table the binary uses belongs to
// package internal/api. Contract returns the contract's table, taken from
// the "Role:" line of each method in api/proto/nopacs/v1; its tests check
// it against the descriptors and those lines.
type Table map[string]Entry

// RequestFor returns an empty request message of procedure when its
// requirement depends on the request, nil when it does not, and false for a
// procedure the table does not have.
func (t Table) RequestFor(procedure string) (proto.Message, bool) {
	e, ok := t[procedure]
	if !ok {
		return nil, false
	}
	if e.NewMsg == nil {
		return nil, true
	}
	return e.NewMsg(), true
}

// Requirement returns what procedure needs for the request msg (nil for a
// fixed requirement), and no audit facts: the stand-in records none.
func (t Table) Requirement(procedure string, msg proto.Message) (access.Requirement, access.Request) {
	e, ok := t[procedure]
	if !ok {
		return access.Requirement{}, access.Request{}
	}
	if e.NewMsg == nil {
		return e.Fixed, access.Request{}
	}
	if msg == nil {
		msg = e.NewMsg()
	}
	return e.Need(msg), access.Request{}
}

// pendingMethods are the methods of services otherwise served that the
// contract defines and no handler serves yet: the method lines of
// api/not-served.txt, which a test compares with this list.
var pendingMethods = []string{}

// Pending reports whether procedure is one of pendingMethods, so the server
// leaves it out of its routes as the binary's server does
// (server.PendingMethods).
func (Table) Pending(procedure string) bool {
	return slices.Contains(pendingMethods, procedure)
}

// PendingMethods returns pendingMethods, for the test that compares it with
// api/not-served.txt.
func PendingMethods() []string { return slices.Clone(pendingMethods) }

// fixed is an entry with a requirement that does not depend on the request.
func fixed(req access.Requirement) Entry { return Entry{Fixed: req} }

// byMessage is an entry whose requirement is read from the request, typed as
// the method's request message M.
func byMessage[M proto.Message](newMsg func() M, need func(M) access.Requirement) Entry {
	return Entry{
		NewMsg: func() proto.Message { return newMsg() },
		Need: func(m proto.Message) access.Requirement {
			typed, ok := m.(M)
			if !ok {
				// The zero Requirement, which nobody meets, fails closed.
				return access.Requirement{}
			}
			return need(typed)
		},
	}
}

// onScope is the requirement of a role on a Scope as a request gives it. A
// request with no scope is held to the role on the installation: the check
// runs before validation, so a caller without that role is refused before it
// learns its request was malformed.
func onScope(s *nopacsv1.Scope, role master.Role) access.Requirement {
	if t, ok := s.GetKind().(*nopacsv1.Scope_Tenant); ok {
		return access.OnTenant(t.Tenant, role)
	}
	return access.OnInstallation(role)
}

// Contract returns the contract's method-to-requirement table, a new copy
// each call so a test may add to it.
func Contract() Table {
	admin := fixed(access.OnInstallation(master.RoleAdmin))
	return Table{
		nopacsv1connect.AccessServiceCreateKeyProcedure:   admin,
		nopacsv1connect.AccessServiceGetKeyProcedure:      admin,
		nopacsv1connect.AccessServiceRevokeKeyProcedure:   admin,
		nopacsv1connect.AccessServiceSetKeyRulesProcedure: admin,
		nopacsv1connect.AccessServiceExtendKeyProcedure:   admin,
		// "Role: admin on the installation; with a tenant, admin on the
		// installation or on that tenant", and the same for the grants on a
		// scope: a tenant's admin is held to its bounds by package access.
		nopacsv1connect.AccessServiceListKeysProcedure: byMessage(
			func() *nopacsv1.ListKeysRequest { return &nopacsv1.ListKeysRequest{} },
			func(m *nopacsv1.ListKeysRequest) access.Requirement { return grantsOn(m.GetTenant()) },
		),
		nopacsv1connect.AccessServiceSetGrantProcedure: byMessage(
			func() *nopacsv1.SetGrantRequest { return &nopacsv1.SetGrantRequest{} },
			func(m *nopacsv1.SetGrantRequest) access.Requirement { return grantsOnScope(m.GetScope()) },
		),
		nopacsv1connect.AccessServiceListGrantsProcedure: byMessage(
			func() *nopacsv1.ListGrantsRequest { return &nopacsv1.ListGrantsRequest{} },
			func(m *nopacsv1.ListGrantsRequest) access.Requirement { return grantsOnScope(m.GetScope()) },
		),
		nopacsv1connect.AccessServiceUnsetGrantProcedure: byMessage(
			func() *nopacsv1.UnsetGrantRequest { return &nopacsv1.UnsetGrantRequest{} },
			func(m *nopacsv1.UnsetGrantRequest) access.Requirement { return grantsOnScope(m.GetScope()) },
		),
		// "Role: admin on the installation." The handler also asks for the
		// local operator, after the check.
		nopacsv1connect.AccessServiceReinstateKeysProcedure: admin,
		// "Role: admin on the installation; or the key being rotated
		// itself": the handler decides which, after the check.
		nopacsv1connect.AccessServiceRotateKeyProcedure: fixed(access.Authenticated()),
		// "Role: none; any caller the server authenticates."
		nopacsv1connect.AccessServiceWhoAmIProcedure: fixed(access.Authenticated()),
		// "Role: admin on the installation, not masked": package access
		// refuses a masked key after the check. RequestKey and
		// KeyRequestStatus ("Role: none; the caller holds no key") are not
		// in the table: the server judges them without a key
		// (KeylessProcedures).
		// The blocks of failed calls: "Role: admin on the installation", and
		// for a lift "not masked", which its handler judges after the check.
		nopacsv1connect.AccessServiceListBlocksProcedure:        admin,
		nopacsv1connect.AccessServiceLiftBlockProcedure:         admin,
		nopacsv1connect.AccessServiceListKeyRequestsProcedure:   admin,
		nopacsv1connect.AccessServiceApproveKeyRequestProcedure: admin,
		nopacsv1connect.AccessServiceRefuseKeyRequestProcedure:  admin,

		nopacsv1connect.TenantServiceCreateTenantProcedure: admin,
		// "Role: reader on that tenant, or reader on the installation."
		nopacsv1connect.TenantServiceGetTenantProcedure: byMessage(
			func() *nopacsv1.GetTenantRequest { return &nopacsv1.GetTenantRequest{} },
			func(m *nopacsv1.GetTenantRequest) access.Requirement { return access.TenantRegistration(m.GetName()) },
		),
		// "Role: none beyond an authenticated caller."
		nopacsv1connect.TenantServiceListTenantsProcedure:  fixed(access.Authenticated()),
		nopacsv1connect.TenantServiceDeleteTenantProcedure: admin,
		// "Role: admin on the installation." The handler also asks for the
		// local operator, after the check.
		nopacsv1connect.TenantServiceReclaimTenantProcedure: admin,
		// "Role: admin on the installation."
		nopacsv1connect.TenantServiceRestoreTenantProcedure: admin,
		// BackupService: "Role: admin on the installation."
		nopacsv1connect.BackupServiceExportTenantProcedure:       admin,
		nopacsv1connect.BackupServiceCreateBackupProcedure:       admin,
		nopacsv1connect.BackupServiceRunBackupProcedure:          admin,
		nopacsv1connect.BackupServiceListBackupRunsProcedure:     admin,
		nopacsv1connect.BackupServiceGetBackupBucketProcedure:    admin,
		nopacsv1connect.BackupServiceSetBackupBucketProcedure:    admin,
		nopacsv1connect.BackupServiceDeleteBackupBucketProcedure: admin,

		nopacsv1connect.SettingsServiceGetSettingProcedure: byMessage(
			func() *nopacsv1.GetSettingRequest { return &nopacsv1.GetSettingRequest{} },
			func(m *nopacsv1.GetSettingRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleReader)
			},
		),
		nopacsv1connect.SettingsServiceSetSettingProcedure: byMessage(
			func() *nopacsv1.SetSettingRequest { return &nopacsv1.SetSettingRequest{} },
			func(m *nopacsv1.SetSettingRequest) access.Requirement {
				return settingChange(m.GetSetting().GetName(), m.GetSetting().GetScope())
			},
		),
		nopacsv1connect.SettingsServiceUnsetSettingProcedure: byMessage(
			func() *nopacsv1.UnsetSettingRequest { return &nopacsv1.UnsetSettingRequest{} },
			func(m *nopacsv1.UnsetSettingRequest) access.Requirement {
				return settingChange(m.GetName(), m.GetScope())
			},
		),
		nopacsv1connect.SettingsServiceListSettingsProcedure: byMessage(
			func() *nopacsv1.ListSettingsRequest { return &nopacsv1.ListSettingsRequest{} },
			func(m *nopacsv1.ListSettingsRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleReader)
			},
		),
		nopacsv1connect.SettingsServiceListSettingDefinitionsProcedure: byMessage(
			func() *nopacsv1.ListSettingDefinitionsRequest { return &nopacsv1.ListSettingDefinitionsRequest{} },
			func(m *nopacsv1.ListSettingDefinitionsRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleReader)
			},
		),
		nopacsv1connect.AuditServiceListAuditEntriesProcedure: byMessage(
			func() *nopacsv1.ListAuditEntriesRequest { return &nopacsv1.ListAuditEntriesRequest{} },
			func(m *nopacsv1.ListAuditEntriesRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleAdmin)
			},
		),

		// AuditSealService: "admin on the scope asked for.", but the public
		// keys: "none; any caller the server authenticates."
		nopacsv1connect.AuditSealServiceVerifyAuditProcedure: byMessage(
			func() *nopacsv1.VerifyAuditRequest { return &nopacsv1.VerifyAuditRequest{} },
			func(m *nopacsv1.VerifyAuditRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleAdmin)
			},
		),
		nopacsv1connect.AuditSealServiceListAuditCheckpointsProcedure: byMessage(
			func() *nopacsv1.ListAuditCheckpointsRequest { return &nopacsv1.ListAuditCheckpointsRequest{} },
			func(m *nopacsv1.ListAuditCheckpointsRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleAdmin)
			},
		),
		nopacsv1connect.AuditSealServiceExportAuditProcedure: byMessage(
			func() *nopacsv1.ExportAuditRequest { return &nopacsv1.ExportAuditRequest{} },
			func(m *nopacsv1.ExportAuditRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleAdmin)
			},
		),
		nopacsv1connect.AuditSealServiceGetAuditPublicKeyProcedure: fixed(access.Authenticated()),

		// StorageService: "admin on the tenant." to change, "reader on the
		// tenant." to read.
		nopacsv1connect.StorageServiceCreateStorageProcedure: onTenant(func() *nopacsv1.CreateStorageRequest { return &nopacsv1.CreateStorageRequest{} }, master.RoleAdmin),
		nopacsv1connect.StorageServiceGetStorageProcedure:    onTenant(func() *nopacsv1.GetStorageRequest { return &nopacsv1.GetStorageRequest{} }, master.RoleReader),
		nopacsv1connect.StorageServiceListStoragesProcedure:  onTenant(func() *nopacsv1.ListStoragesRequest { return &nopacsv1.ListStoragesRequest{} }, master.RoleReader),
		nopacsv1connect.StorageServiceUpdateStorageProcedure: onTenant(func() *nopacsv1.UpdateStorageRequest { return &nopacsv1.UpdateStorageRequest{} }, master.RoleAdmin),
		nopacsv1connect.StorageServiceDeleteStorageProcedure: onTenant(func() *nopacsv1.DeleteStorageRequest { return &nopacsv1.DeleteStorageRequest{} }, master.RoleAdmin),
		nopacsv1connect.StorageServiceTestStorageProcedure:   onTenant(func() *nopacsv1.TestStorageRequest { return &nopacsv1.TestStorageRequest{} }, master.RoleAdmin),

		// ReceiverService: the same lines.
		nopacsv1connect.ReceiverServiceCreateReceiverProcedure:     onTenant(func() *nopacsv1.CreateReceiverRequest { return &nopacsv1.CreateReceiverRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReceiverServiceGetReceiverProcedure:        onTenantOrUploader(func() *nopacsv1.GetReceiverRequest { return &nopacsv1.GetReceiverRequest{} }, master.RoleReader),
		nopacsv1connect.ReceiverServiceListReceiversProcedure:      onTenantOrUploader(func() *nopacsv1.ListReceiversRequest { return &nopacsv1.ListReceiversRequest{} }, master.RoleReader),
		nopacsv1connect.ReceiverServiceUpdateReceiverProcedure:     onTenant(func() *nopacsv1.UpdateReceiverRequest { return &nopacsv1.UpdateReceiverRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReceiverServiceTryReceiverProfileProcedure: onTenant(func() *nopacsv1.TryReceiverProfileRequest { return &nopacsv1.TryReceiverProfileRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReceiverServiceDeleteReceiverProcedure:     onTenant(func() *nopacsv1.DeleteReceiverRequest { return &nopacsv1.DeleteReceiverRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReceiverServiceTestNamingProcedure:         onTenant(func() *nopacsv1.TestNamingRequest { return &nopacsv1.TestNamingRequest{} }, master.RoleReader),
		nopacsv1connect.ReceiverServiceListNamingPresetsProcedure:  onTenant(func() *nopacsv1.ListNamingPresetsRequest { return &nopacsv1.ListNamingPresetsRequest{} }, master.RoleReader),

		// RouteService: "admin on the tenant." to make or activate a rule
		// set, "reader on the tenant." to read one and its hits, "operator
		// on the tenant." to explain or dry-run one.
		nopacsv1connect.RouteServiceCreateRuleSetProcedure:   onTenant(func() *nopacsv1.CreateRuleSetRequest { return &nopacsv1.CreateRuleSetRequest{} }, master.RoleAdmin),
		nopacsv1connect.RouteServiceGetRuleSetProcedure:      onTenant(func() *nopacsv1.GetRuleSetRequest { return &nopacsv1.GetRuleSetRequest{} }, master.RoleReader),
		nopacsv1connect.RouteServiceListRuleSetsProcedure:    onTenant(func() *nopacsv1.ListRuleSetsRequest { return &nopacsv1.ListRuleSetsRequest{} }, master.RoleReader),
		nopacsv1connect.RouteServiceActivateRuleSetProcedure: onTenant(func() *nopacsv1.ActivateRuleSetRequest { return &nopacsv1.ActivateRuleSetRequest{} }, master.RoleAdmin),
		nopacsv1connect.RouteServiceExplainRouteProcedure:    onTenant(func() *nopacsv1.ExplainRouteRequest { return &nopacsv1.ExplainRouteRequest{} }, master.RoleOperator),
		nopacsv1connect.RouteServiceDryRunRoutesProcedure:    onTenant(func() *nopacsv1.DryRunRoutesRequest { return &nopacsv1.DryRunRoutesRequest{} }, master.RoleOperator),
		nopacsv1connect.RouteServiceGetRouteHitsProcedure:    onTenant(func() *nopacsv1.GetRouteHitsRequest { return &nopacsv1.GetRouteHitsRequest{} }, master.RoleReader),

		// TransferService: "admin on the tenant, and writer on the target
		// tenant" to make a transfer (the table holds the source's role), and
		// "operator on the tenant." to read one.
		nopacsv1connect.TransferServiceCreateTransferProcedure:        onTenant(func() *nopacsv1.CreateTransferRequest { return &nopacsv1.CreateTransferRequest{} }, master.RoleAdmin),
		nopacsv1connect.TransferServiceGetTransferProcedure:           onTenant(func() *nopacsv1.GetTransferRequest { return &nopacsv1.GetTransferRequest{} }, master.RoleOperator),
		nopacsv1connect.TransferServiceGetTransferProvenanceProcedure: onTenant(func() *nopacsv1.GetTransferProvenanceRequest { return &nopacsv1.GetTransferProvenanceRequest{} }, master.RoleReader),
		nopacsv1connect.TransferServiceListTransfersProcedure:         onTenant(func() *nopacsv1.ListTransfersRequest { return &nopacsv1.ListTransfersRequest{} }, master.RoleOperator),

		// ReceptionService: reader to read, operator to filter by Study
		// Instance UID and to settle a failed reception.
		nopacsv1connect.ReceptionServiceListReceptionsProcedure: byMessage(
			func() *nopacsv1.ListReceptionsRequest { return &nopacsv1.ListReceptionsRequest{} },
			func(m *nopacsv1.ListReceptionsRequest) access.Requirement {
				if m.GetStudyInstanceUid() != "" {
					return tenantRole(m.GetTenant(), master.RoleReader, true)
				}
				return tenantRole(m.GetTenant(), master.RoleReader, false).OrUploader()
			},
		),
		nopacsv1connect.ReceptionServiceGetReceptionProcedure:     onTenantOrUploader(func() *nopacsv1.GetReceptionRequest { return &nopacsv1.GetReceptionRequest{} }, master.RoleReader),
		nopacsv1connect.ReceptionServiceGetStudyIngestProcedure:   onTenant(func() *nopacsv1.GetStudyIngestRequest { return &nopacsv1.GetStudyIngestRequest{} }, master.RoleReader),
		nopacsv1connect.ReceptionServiceRetryReceptionProcedure:   onTenant(func() *nopacsv1.RetryReceptionRequest { return &nopacsv1.RetryReceptionRequest{} }, master.RoleOperator),
		nopacsv1connect.ReceptionServiceDiscardReceptionProcedure: onTenant(func() *nopacsv1.DiscardReceptionRequest { return &nopacsv1.DiscardReceptionRequest{} }, master.RoleOperator),

		// QuarantineService: reader to read, operator for a UID filter, a
		// header, a release and a rejection.
		nopacsv1connect.QuarantineServiceListQuarantinedFilesProcedure: byMessage(
			func() *nopacsv1.ListQuarantinedFilesRequest { return &nopacsv1.ListQuarantinedFilesRequest{} },
			func(m *nopacsv1.ListQuarantinedFilesRequest) access.Requirement {
				return tenantRole(m.GetTenant(), master.RoleReader, m.GetStudyInstanceUid() != "" || m.GetSopInstanceUid() != "")
			},
		),
		nopacsv1connect.QuarantineServiceGetQuarantinedFileProcedure: byMessage(
			func() *nopacsv1.GetQuarantinedFileRequest { return &nopacsv1.GetQuarantinedFileRequest{} },
			func(m *nopacsv1.GetQuarantinedFileRequest) access.Requirement {
				return tenantRole(m.GetTenant(), master.RoleReader, m.GetIncludeHeader())
			},
		),
		nopacsv1connect.QuarantineServiceReleaseQuarantinedFileProcedure: byMessage(
			func() *nopacsv1.ReleaseQuarantinedFileRequest { return &nopacsv1.ReleaseQuarantinedFileRequest{} },
			func(m *nopacsv1.ReleaseQuarantinedFileRequest) access.Requirement {
				role := master.RoleOperator
				if m.GetProfile() != nil {
					role = master.RoleAdmin
				}
				if m.GetTenant() == "" {
					return access.OnInstallation(role)
				}
				return access.OnTenant(m.GetTenant(), role)
			},
		),
		nopacsv1connect.QuarantineServiceRejectQuarantinedFileProcedure:  onTenant(func() *nopacsv1.RejectQuarantinedFileRequest { return &nopacsv1.RejectQuarantinedFileRequest{} }, master.RoleOperator),
		nopacsv1connect.QuarantineServiceDecideQuarantinedFilesProcedure: onTenant(func() *nopacsv1.DecideQuarantinedFilesRequest { return &nopacsv1.DecideQuarantinedFilesRequest{} }, master.RoleOperator),

		// MetadataService: reader on the tenant for a series' or an
		// instance's header.
		nopacsv1connect.MetadataServiceGetSeriesMetadataProcedure:   onTenant(func() *nopacsv1.GetSeriesMetadataRequest { return &nopacsv1.GetSeriesMetadataRequest{} }, master.RoleReader),
		nopacsv1connect.MetadataServiceGetInstanceMetadataProcedure: onTenant(func() *nopacsv1.GetInstanceMetadataRequest { return &nopacsv1.GetInstanceMetadataRequest{} }, master.RoleReader),

		// CatalogService: reader on the tenant for every list and get.
		nopacsv1connect.CatalogServiceListPatientsProcedure:     onTenant(func() *nopacsv1.ListPatientsRequest { return &nopacsv1.ListPatientsRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceGetPatientProcedure:       onTenant(func() *nopacsv1.GetPatientRequest { return &nopacsv1.GetPatientRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceListStudiesProcedure:      onTenant(func() *nopacsv1.ListStudiesRequest { return &nopacsv1.ListStudiesRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceGetStudyProcedure:         onTenant(func() *nopacsv1.GetStudyRequest { return &nopacsv1.GetStudyRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceBatchGetPatientsProcedure: onTenant(func() *nopacsv1.BatchGetPatientsRequest { return &nopacsv1.BatchGetPatientsRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceBatchGetStudiesProcedure:  onTenant(func() *nopacsv1.BatchGetStudiesRequest { return &nopacsv1.BatchGetStudiesRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceListSeriesProcedure:       onTenant(func() *nopacsv1.ListSeriesRequest { return &nopacsv1.ListSeriesRequest{} }, master.RoleReader),
		nopacsv1connect.CatalogServiceGetSeriesProcedure:        onTenant(func() *nopacsv1.GetSeriesRequest { return &nopacsv1.GetSeriesRequest{} }, master.RoleReader),

		// SearchService: reader on the tenant for a search and its attributes.
		nopacsv1connect.SearchServiceSearchProcedure:               onTenant(func() *nopacsv1.SearchRequest { return &nopacsv1.SearchRequest{} }, master.RoleReader),
		nopacsv1connect.SearchServiceListSearchAttributesProcedure: onTenant(func() *nopacsv1.ListSearchAttributesRequest { return &nopacsv1.ListSearchAttributesRequest{} }, master.RoleReader),
		// A backfill of a search attribute changes the tenant's search rows: admin.
		nopacsv1connect.SearchServiceBackfillAttributeProcedure: onTenant(func() *nopacsv1.BackfillAttributeRequest { return &nopacsv1.BackfillAttributeRequest{} }, master.RoleAdmin),
		// An extra search attribute, added or removed, changes what the
		// tenant's search tables keep: admin.
		nopacsv1connect.SearchServiceAddSearchAttributeProcedure:    onTenant(func() *nopacsv1.AddSearchAttributeRequest { return &nopacsv1.AddSearchAttributeRequest{} }, master.RoleAdmin),
		nopacsv1connect.SearchServiceRemoveSearchAttributeProcedure: onTenant(func() *nopacsv1.RemoveSearchAttributeRequest { return &nopacsv1.RemoveSearchAttributeRequest{} }, master.RoleAdmin),
		// Saved searches: reader on the tenant; the role a change of a shared
		// or another key's search needs is asked by the handler.
		nopacsv1connect.SearchServiceSaveSearchProcedure:        onTenant(func() *nopacsv1.SaveSearchRequest { return &nopacsv1.SaveSearchRequest{} }, master.RoleReader),
		nopacsv1connect.SearchServiceGetSavedSearchProcedure:    onTenant(func() *nopacsv1.GetSavedSearchRequest { return &nopacsv1.GetSavedSearchRequest{} }, master.RoleReader),
		nopacsv1connect.SearchServiceListSavedSearchesProcedure: onTenant(func() *nopacsv1.ListSavedSearchesRequest { return &nopacsv1.ListSavedSearchesRequest{} }, master.RoleReader),
		nopacsv1connect.SearchServiceDeleteSavedSearchProcedure: onTenant(func() *nopacsv1.DeleteSavedSearchRequest { return &nopacsv1.DeleteSavedSearchRequest{} }, master.RoleReader),

		// TopicService: writer on the tenant to add and remove topics (the
		// catalog's metadata, never the files), reader to read them.
		nopacsv1connect.TopicServiceAddTopicsProcedure:      onTenant(func() *nopacsv1.AddTopicsRequest { return &nopacsv1.AddTopicsRequest{} }, master.RoleWriter),
		nopacsv1connect.TopicServiceRemoveTopicsProcedure:   onTenant(func() *nopacsv1.RemoveTopicsRequest { return &nopacsv1.RemoveTopicsRequest{} }, master.RoleWriter),
		nopacsv1connect.TopicServiceGetTopicsProcedure:      onTenant(func() *nopacsv1.GetTopicsRequest { return &nopacsv1.GetTopicsRequest{} }, master.RoleReader),
		nopacsv1connect.TopicServiceListTopicNamesProcedure: onTenant(func() *nopacsv1.ListTopicNamesRequest { return &nopacsv1.ListTopicNamesRequest{} }, master.RoleReader),
		nopacsv1connect.TopicServiceChangeTopicsBySearchProcedure: onTenant(func() *nopacsv1.ChangeTopicsBySearchRequest {
			return &nopacsv1.ChangeTopicsBySearchRequest{}
		}, master.RoleWriter),

		// RejectionService: reader on the tenant to list and read, writer to
		// undo.
		nopacsv1connect.RejectionServiceListRejectionsProcedure: onTenant(func() *nopacsv1.ListRejectionsRequest { return &nopacsv1.ListRejectionsRequest{} }, master.RoleReader),
		nopacsv1connect.RejectionServiceGetRejectionProcedure:   onTenant(func() *nopacsv1.GetRejectionRequest { return &nopacsv1.GetRejectionRequest{} }, master.RoleReader),
		nopacsv1connect.RejectionServiceUndoRejectionProcedure:  onTenant(func() *nopacsv1.UndoRejectionRequest { return &nopacsv1.UndoRejectionRequest{} }, master.RoleWriter),

		// DataService: reader on the tenant for a stream of files.
		nopacsv1connect.DataServiceReadFilesProcedure: onTenant(func() *nopacsv1.ReadFilesRequest { return &nopacsv1.ReadFilesRequest{} }, master.RoleReader),
		nopacsv1connect.DataServiceMakeLinksProcedure: onTenant(func() *nopacsv1.MakeLinksRequest { return &nopacsv1.MakeLinksRequest{} }, master.RoleReader),

		// DownloadService: reader on the tenant; a key sees and revokes the
		// packages it made, an admin all of them.
		nopacsv1connect.DownloadServiceCreatePackageProcedure: onTenant(func() *nopacsv1.CreatePackageRequest { return &nopacsv1.CreatePackageRequest{} }, master.RoleReader),
		nopacsv1connect.DownloadServicePlanPackageProcedure:   onTenant(func() *nopacsv1.PlanPackageRequest { return &nopacsv1.PlanPackageRequest{} }, master.RoleReader),
		nopacsv1connect.DownloadServiceGetPackageProcedure:    onTenant(func() *nopacsv1.GetPackageRequest { return &nopacsv1.GetPackageRequest{} }, master.RoleReader),
		nopacsv1connect.DownloadServiceListPackagesProcedure:  onTenant(func() *nopacsv1.ListPackagesRequest { return &nopacsv1.ListPackagesRequest{} }, master.RoleReader),
		nopacsv1connect.DownloadServiceRevokePackageProcedure: onTenant(func() *nopacsv1.RevokePackageRequest { return &nopacsv1.RevokePackageRequest{} }, master.RoleReader),

		// StudyLinkService: reader on the tenant; a key sees and revokes the
		// links it made, an admin all of them.
		nopacsv1connect.StudyLinkServiceCreateStudyLinkProcedure: onTenant(func() *nopacsv1.CreateStudyLinkRequest { return &nopacsv1.CreateStudyLinkRequest{} }, master.RoleReader),
		nopacsv1connect.StudyLinkServiceGetStudyLinkProcedure:    onTenant(func() *nopacsv1.GetStudyLinkRequest { return &nopacsv1.GetStudyLinkRequest{} }, master.RoleReader),
		nopacsv1connect.StudyLinkServiceListStudyLinksProcedure:  onTenant(func() *nopacsv1.ListStudyLinksRequest { return &nopacsv1.ListStudyLinksRequest{} }, master.RoleReader),
		nopacsv1connect.StudyLinkServiceRevokeStudyLinkProcedure: onTenant(func() *nopacsv1.RevokeStudyLinkRequest { return &nopacsv1.RevokeStudyLinkRequest{} }, master.RoleReader),

		// DatasetService: operator on the tenant to make or delete a snapshot,
		// reader to read, resolve or export one.
		nopacsv1connect.DatasetServiceCreateDatasetProcedure:      onTenant(func() *nopacsv1.CreateDatasetRequest { return &nopacsv1.CreateDatasetRequest{} }, master.RoleOperator),
		nopacsv1connect.DatasetServiceGetDatasetProcedure:         onTenant(func() *nopacsv1.GetDatasetRequest { return &nopacsv1.GetDatasetRequest{} }, master.RoleReader),
		nopacsv1connect.DatasetServiceListDatasetsProcedure:       onTenant(func() *nopacsv1.ListDatasetsRequest { return &nopacsv1.ListDatasetsRequest{} }, master.RoleReader),
		nopacsv1connect.DatasetServiceListDatasetMembersProcedure: onTenant(func() *nopacsv1.ListDatasetMembersRequest { return &nopacsv1.ListDatasetMembersRequest{} }, master.RoleReader),
		nopacsv1connect.DatasetServiceResolveDatasetProcedure:     onTenant(func() *nopacsv1.ResolveDatasetRequest { return &nopacsv1.ResolveDatasetRequest{} }, master.RoleReader),
		nopacsv1connect.DatasetServiceDeleteDatasetProcedure:      onTenant(func() *nopacsv1.DeleteDatasetRequest { return &nopacsv1.DeleteDatasetRequest{} }, master.RoleOperator),

		// WebhookService: "admin on the tenant." to make, change, control or
		// test a webhook, "reader on the tenant." to read one.
		nopacsv1connect.WebhookServiceCreateWebhookProcedure:       onTenant(func() *nopacsv1.CreateWebhookRequest { return &nopacsv1.CreateWebhookRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceGetWebhookProcedure:          webhookRead(func() *nopacsv1.GetWebhookRequest { return &nopacsv1.GetWebhookRequest{} }),
		nopacsv1connect.WebhookServiceListWebhooksProcedure:        webhookRead(func() *nopacsv1.ListWebhooksRequest { return &nopacsv1.ListWebhooksRequest{} }),
		nopacsv1connect.WebhookServiceUpdateWebhookProcedure:       onTenant(func() *nopacsv1.UpdateWebhookRequest { return &nopacsv1.UpdateWebhookRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceDeleteWebhookProcedure:       onTenant(func() *nopacsv1.DeleteWebhookRequest { return &nopacsv1.DeleteWebhookRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceRotateWebhookSecretProcedure: onTenant(func() *nopacsv1.RotateWebhookSecretRequest { return &nopacsv1.RotateWebhookSecretRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServicePauseWebhookProcedure:        onTenant(func() *nopacsv1.PauseWebhookRequest { return &nopacsv1.PauseWebhookRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceResumeWebhookProcedure:       onTenant(func() *nopacsv1.ResumeWebhookRequest { return &nopacsv1.ResumeWebhookRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceSkipWebhookEventProcedure:    onTenant(func() *nopacsv1.SkipWebhookEventRequest { return &nopacsv1.SkipWebhookEventRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceTestWebhookProcedure:         onTenant(func() *nopacsv1.TestWebhookRequest { return &nopacsv1.TestWebhookRequest{} }, master.RoleAdmin),
		nopacsv1connect.WebhookServiceListWebhookDeliveriesProcedure: webhookRead(func() *nopacsv1.ListWebhookDeliveriesRequest {
			return &nopacsv1.ListWebhookDeliveriesRequest{}
		}),

		// SenderService: "admin on the tenant." to change or test a sender,
		// "reader on the tenant." to read one. JobService: "operator on the
		// tenant." to make, cancel and retry a job, "reader on the tenant."
		// to read jobs and their failures.
		nopacsv1connect.SenderServiceCreateSenderProcedure: onTenant(func() *nopacsv1.CreateSenderRequest { return &nopacsv1.CreateSenderRequest{} }, master.RoleAdmin),
		nopacsv1connect.SenderServiceGetSenderProcedure:    onTenant(func() *nopacsv1.GetSenderRequest { return &nopacsv1.GetSenderRequest{} }, master.RoleReader),
		nopacsv1connect.SenderServiceListSendersProcedure:  onTenant(func() *nopacsv1.ListSendersRequest { return &nopacsv1.ListSendersRequest{} }, master.RoleReader),
		nopacsv1connect.SenderServiceUpdateSenderProcedure: onTenant(func() *nopacsv1.UpdateSenderRequest { return &nopacsv1.UpdateSenderRequest{} }, master.RoleAdmin),
		nopacsv1connect.SenderServiceDeleteSenderProcedure: onTenant(func() *nopacsv1.DeleteSenderRequest { return &nopacsv1.DeleteSenderRequest{} }, master.RoleAdmin),
		nopacsv1connect.SenderServiceTestSenderProcedure:   onTenant(func() *nopacsv1.TestSenderRequest { return &nopacsv1.TestSenderRequest{} }, master.RoleAdmin),
		nopacsv1connect.JobServiceCreateJobProcedure:       onTenant(func() *nopacsv1.CreateJobRequest { return &nopacsv1.CreateJobRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServiceGetJobProcedure:          onTenant(func() *nopacsv1.GetJobRequest { return &nopacsv1.GetJobRequest{} }, master.RoleReader),
		nopacsv1connect.JobServiceListJobsProcedure:        onTenant(func() *nopacsv1.ListJobsRequest { return &nopacsv1.ListJobsRequest{} }, master.RoleReader),
		nopacsv1connect.JobServiceCancelJobProcedure:       onTenant(func() *nopacsv1.CancelJobRequest { return &nopacsv1.CancelJobRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServicePauseJobProcedure:        onTenant(func() *nopacsv1.PauseJobRequest { return &nopacsv1.PauseJobRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServiceResumeJobProcedure:       onTenant(func() *nopacsv1.ResumeJobRequest { return &nopacsv1.ResumeJobRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServiceRetryJobProcedure:        onTenant(func() *nopacsv1.RetryJobRequest { return &nopacsv1.RetryJobRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServiceListJobFailuresProcedure: onTenant(func() *nopacsv1.ListJobFailuresRequest { return &nopacsv1.ListJobFailuresRequest{} }, master.RoleReader),
		nopacsv1connect.JobServiceListImportFilesProcedure: onTenant(func() *nopacsv1.ListImportFilesRequest { return &nopacsv1.ListImportFilesRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServiceListImportUnitsProcedure: onTenant(func() *nopacsv1.ListImportUnitsRequest { return &nopacsv1.ListImportUnitsRequest{} }, master.RoleOperator),
		nopacsv1connect.JobServiceGetJobReportProcedure:    onTenant(func() *nopacsv1.GetJobReportRequest { return &nopacsv1.GetJobReportRequest{} }, master.RoleReader),

		// NodeService: "admin on the tenant." to make, change or remove a
		// node, "reader on the tenant." to read one, "operator on the
		// tenant." to try one, query it or retrieve from it.
		nopacsv1connect.NodeServiceCreateNodeProcedure: onTenant(func() *nopacsv1.CreateNodeRequest { return &nopacsv1.CreateNodeRequest{} }, master.RoleAdmin),
		nopacsv1connect.NodeServiceGetNodeProcedure:    onTenant(func() *nopacsv1.GetNodeRequest { return &nopacsv1.GetNodeRequest{} }, master.RoleReader),
		nopacsv1connect.NodeServiceListNodesProcedure:  onTenant(func() *nopacsv1.ListNodesRequest { return &nopacsv1.ListNodesRequest{} }, master.RoleReader),
		nopacsv1connect.NodeServiceUpdateNodeProcedure: onTenant(func() *nopacsv1.UpdateNodeRequest { return &nopacsv1.UpdateNodeRequest{} }, master.RoleAdmin),
		nopacsv1connect.NodeServiceDeleteNodeProcedure: onTenant(func() *nopacsv1.DeleteNodeRequest { return &nopacsv1.DeleteNodeRequest{} }, master.RoleAdmin),
		nopacsv1connect.NodeServiceEchoNodeProcedure:   onTenant(func() *nopacsv1.EchoNodeRequest { return &nopacsv1.EchoNodeRequest{} }, master.RoleOperator),
		nopacsv1connect.NodeServiceQueryProcedure:      onTenant(func() *nopacsv1.QueryRequest { return &nopacsv1.QueryRequest{} }, master.RoleOperator),
		nopacsv1connect.NodeServiceRetrieveProcedure:   onTenant(func() *nopacsv1.RetrieveRequest { return &nopacsv1.RetrieveRequest{} }, master.RoleOperator),

		// WorklistService: "writer on the tenant." to make, change or cancel
		// a step; "reader on the tenant" to list, operator to filter by UID; "operator on the
		// tenant." to read one with its values.
		nopacsv1connect.WorklistServiceCreateStepProcedure: onTenant(func() *nopacsv1.CreateStepRequest { return &nopacsv1.CreateStepRequest{} }, master.RoleWriter),
		nopacsv1connect.WorklistServiceUpdateStepProcedure: onTenant(func() *nopacsv1.UpdateStepRequest { return &nopacsv1.UpdateStepRequest{} }, master.RoleWriter),
		nopacsv1connect.WorklistServiceCancelStepProcedure: onTenant(func() *nopacsv1.CancelStepRequest { return &nopacsv1.CancelStepRequest{} }, master.RoleWriter),
		nopacsv1connect.WorklistServiceGetStepProcedure:    onTenant(func() *nopacsv1.GetStepRequest { return &nopacsv1.GetStepRequest{} }, master.RoleOperator),
		nopacsv1connect.WorklistServiceListStepsProcedure: byMessage(
			func() *nopacsv1.ListStepsRequest { return &nopacsv1.ListStepsRequest{} },
			func(m *nopacsv1.ListStepsRequest) access.Requirement {
				return tenantRole(m.GetTenant(), master.RoleReader, m.GetStudyInstanceUid() != "")
			}),

		// PreparedService: "writer on the tenant." to prepare, change and
		// remove a record; "reader on the tenant." to read them.
		nopacsv1connect.PreparedServiceCreatePreparedPatientProcedure: onTenant(func() *nopacsv1.CreatePreparedPatientRequest { return &nopacsv1.CreatePreparedPatientRequest{} }, master.RoleWriter),
		nopacsv1connect.PreparedServiceCreatePreparedStudyProcedure:   onTenant(func() *nopacsv1.CreatePreparedStudyRequest { return &nopacsv1.CreatePreparedStudyRequest{} }, master.RoleWriter),
		nopacsv1connect.PreparedServiceGetPreparedPatientProcedure:    onTenant(func() *nopacsv1.GetPreparedPatientRequest { return &nopacsv1.GetPreparedPatientRequest{} }, master.RoleReader),
		nopacsv1connect.PreparedServiceGetPreparedStudyProcedure:      onTenant(func() *nopacsv1.GetPreparedStudyRequest { return &nopacsv1.GetPreparedStudyRequest{} }, master.RoleReader),
		nopacsv1connect.PreparedServiceListPreparedPatientsProcedure:  onTenant(func() *nopacsv1.ListPreparedPatientsRequest { return &nopacsv1.ListPreparedPatientsRequest{} }, master.RoleReader),
		nopacsv1connect.PreparedServiceListPreparedStudiesProcedure:   onTenant(func() *nopacsv1.ListPreparedStudiesRequest { return &nopacsv1.ListPreparedStudiesRequest{} }, master.RoleReader),
		nopacsv1connect.PreparedServiceUpdatePreparedPatientProcedure: onTenant(func() *nopacsv1.UpdatePreparedPatientRequest { return &nopacsv1.UpdatePreparedPatientRequest{} }, master.RoleWriter),
		nopacsv1connect.PreparedServiceUpdatePreparedStudyProcedure:   onTenant(func() *nopacsv1.UpdatePreparedStudyRequest { return &nopacsv1.UpdatePreparedStudyRequest{} }, master.RoleWriter),
		nopacsv1connect.PreparedServiceRemovePreparedPatientProcedure: onTenant(func() *nopacsv1.RemovePreparedPatientRequest { return &nopacsv1.RemovePreparedPatientRequest{} }, master.RoleWriter),
		nopacsv1connect.PreparedServiceRemovePreparedStudyProcedure:   onTenant(func() *nopacsv1.RemovePreparedStudyRequest { return &nopacsv1.RemovePreparedStudyRequest{} }, master.RoleWriter),

		// ProfileService: "admin on the tenant." to make a version,
		// "operator on the tenant." to read, check, try, explain and
		// compare; the bases need only an authenticated caller.
		nopacsv1connect.ProfileServiceCreateProfileVersionProcedure: onTenant(func() *nopacsv1.CreateProfileVersionRequest { return &nopacsv1.CreateProfileVersionRequest{} }, master.RoleAdmin),
		nopacsv1connect.ProfileServiceGetProfileVersionProcedure:    onTenant(func() *nopacsv1.GetProfileVersionRequest { return &nopacsv1.GetProfileVersionRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceListProfilesProcedure:         onTenant(func() *nopacsv1.ListProfilesRequest { return &nopacsv1.ListProfilesRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceListProfileVersionsProcedure:  onTenant(func() *nopacsv1.ListProfileVersionsRequest { return &nopacsv1.ListProfileVersionsRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceValidateProfileProcedure:      onTenant(func() *nopacsv1.ValidateProfileRequest { return &nopacsv1.ValidateProfileRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceListProfileBasesProcedure:     fixed(access.Authenticated()),
		nopacsv1connect.ProfileServiceTryProfileProcedure:           onTenant(func() *nopacsv1.TryProfileRequest { return &nopacsv1.TryProfileRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceExplainProfileProcedure:       onTenant(func() *nopacsv1.ExplainProfileRequest { return &nopacsv1.ExplainProfileRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceDiffProfileVersionsProcedure:  onTenant(func() *nopacsv1.DiffProfileVersionsRequest { return &nopacsv1.DiffProfileVersionsRequest{} }, master.RoleOperator),
		nopacsv1connect.ProfileServiceDescribeProfileProcedure:      onTenant(func() *nopacsv1.DescribeProfileRequest { return &nopacsv1.DescribeProfileRequest{} }, master.RoleOperator),
		// DeidService: "admin on the tenant." for the forward lookup and an
		// import, "operator on the tenant." to list the tables.
		nopacsv1connect.DeidServiceCodeProcedure:                 onTenant(func() *nopacsv1.CodeRequest { return &nopacsv1.CodeRequest{} }, master.RoleAdmin),
		nopacsv1connect.DeidServiceImportLookupCodesProcedure:    onTenant(func() *nopacsv1.ImportLookupCodesRequest { return &nopacsv1.ImportLookupCodesRequest{} }, master.RoleAdmin),
		nopacsv1connect.DeidServiceListLookupTablesProcedure:     onTenant(func() *nopacsv1.ListLookupTablesRequest { return &nopacsv1.ListLookupTablesRequest{} }, master.RoleOperator),
		nopacsv1connect.DeidServiceCreatePixelTemplatesProcedure: onTenant(func() *nopacsv1.CreatePixelTemplatesRequest { return &nopacsv1.CreatePixelTemplatesRequest{} }, master.RoleAdmin),
		nopacsv1connect.DeidServiceDeletePixelTemplateProcedure:  onTenant(func() *nopacsv1.DeletePixelTemplateRequest { return &nopacsv1.DeletePixelTemplateRequest{} }, master.RoleAdmin),
		nopacsv1connect.DeidServiceUpdatePixelTemplateProcedure:  onTenant(func() *nopacsv1.UpdatePixelTemplateRequest { return &nopacsv1.UpdatePixelTemplateRequest{} }, master.RoleAdmin),
		nopacsv1connect.DeidServiceListPixelTemplatesProcedure:   onTenant(func() *nopacsv1.ListPixelTemplatesRequest { return &nopacsv1.ListPixelTemplatesRequest{} }, master.RoleOperator),
		nopacsv1connect.DeidServiceGetCoverageProcedure:          onTenant(func() *nopacsv1.GetCoverageRequest { return &nopacsv1.GetCoverageRequest{} }, master.RoleOperator),
		nopacsv1connect.DeidServiceRefreshCoverageProcedure:      onTenant(func() *nopacsv1.RefreshCoverageRequest { return &nopacsv1.RefreshCoverageRequest{} }, master.RoleOperator),

		// CorrectionService: "admin on the tenant." for every change,
		// "operator on the tenant." to read corrections, "reader on the
		// tenant." for scrub findings and to resolve revisions.
		nopacsv1connect.CorrectionServiceDeleteProcedure:      onTenant(func() *nopacsv1.DeleteRequest { return &nopacsv1.DeleteRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceDeleteBatchProcedure: onTenant(func() *nopacsv1.DeleteBatchRequest { return &nopacsv1.DeleteBatchRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceListDeleteBatchTargetsProcedure: onTenant(func() *nopacsv1.ListDeleteBatchTargetsRequest {
			return &nopacsv1.ListDeleteBatchTargetsRequest{}
		}, master.RoleOperator),
		nopacsv1connect.CorrectionServiceRelabelProcedure:           onTenant(func() *nopacsv1.RelabelRequest { return &nopacsv1.RelabelRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceReplaceProcedure:           onTenant(func() *nopacsv1.ReplaceRequest { return &nopacsv1.ReplaceRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceEditProcedure:              onTenant(func() *nopacsv1.EditRequest { return &nopacsv1.EditRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceMoveProcedure:              onTenant(func() *nopacsv1.MoveRequest { return &nopacsv1.MoveRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceMergeProcedure:             onTenant(func() *nopacsv1.MergeRequest { return &nopacsv1.MergeRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceListCorrectionsProcedure:   onTenant(func() *nopacsv1.ListCorrectionsRequest { return &nopacsv1.ListCorrectionsRequest{} }, master.RoleOperator),
		nopacsv1connect.CorrectionServiceGetCorrectionProcedure:     onTenant(func() *nopacsv1.GetCorrectionRequest { return &nopacsv1.GetCorrectionRequest{} }, master.RoleOperator),
		nopacsv1connect.CorrectionServiceUndoCorrectionProcedure:    onTenant(func() *nopacsv1.UndoCorrectionRequest { return &nopacsv1.UndoCorrectionRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServicePurgeCorrectionProcedure:   onTenant(func() *nopacsv1.PurgeCorrectionRequest { return &nopacsv1.PurgeCorrectionRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceAllowArrivalsProcedure:     onTenant(func() *nopacsv1.AllowArrivalsRequest { return &nopacsv1.AllowArrivalsRequest{} }, master.RoleAdmin),
		nopacsv1connect.CorrectionServiceListScrubFindingsProcedure: onTenant(func() *nopacsv1.ListScrubFindingsRequest { return &nopacsv1.ListScrubFindingsRequest{} }, master.RoleReader),
		nopacsv1connect.CorrectionServiceResolveInstancesProcedure:  onTenant(func() *nopacsv1.ResolveInstancesRequest { return &nopacsv1.ResolveInstancesRequest{} }, master.RoleReader),

		// ReplicaService: "reader on the tenant." to list replicas, "admin on
		// the tenant." to attach, detach, repair and switch, "operator on the
		// tenant." to backfill, recall and sample.
		nopacsv1connect.ReplicaServiceListReplicasProcedure:    onTenant(func() *nopacsv1.ListReplicasRequest { return &nopacsv1.ListReplicasRequest{} }, master.RoleReader),
		nopacsv1connect.ReplicaServiceAttachReplicaProcedure:   onTenant(func() *nopacsv1.AttachReplicaRequest { return &nopacsv1.AttachReplicaRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReplicaServiceDetachReplicaProcedure:   onTenant(func() *nopacsv1.DetachReplicaRequest { return &nopacsv1.DetachReplicaRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReplicaServiceBackfillReplicaProcedure: onTenant(func() *nopacsv1.BackfillReplicaRequest { return &nopacsv1.BackfillReplicaRequest{} }, master.RoleOperator),
		nopacsv1connect.ReplicaServiceRepairProcedure:          onTenant(func() *nopacsv1.RepairRequest { return &nopacsv1.RepairRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReplicaServiceRecallProcedure:          onTenant(func() *nopacsv1.RecallRequest { return &nopacsv1.RecallRequest{} }, master.RoleOperator),
		nopacsv1connect.ReplicaServiceSwitchStorageProcedure:   onTenant(func() *nopacsv1.SwitchStorageRequest { return &nopacsv1.SwitchStorageRequest{} }, master.RoleAdmin),
		nopacsv1connect.ReplicaServiceVerifySampleProcedure:    onTenant(func() *nopacsv1.VerifySampleRequest { return &nopacsv1.VerifySampleRequest{} }, master.RoleOperator),

		// RetentionService: "admin on the tenant." for rules, disposal and
		// holds' placing and release; "reader on the tenant." for rules and
		// due studies; "operator on the tenant." to read holds; "admin on
		// the scope." to confirm the clock.
		nopacsv1connect.RetentionServiceCreateRetentionRuleProcedure: onTenant(func() *nopacsv1.CreateRetentionRuleRequest { return &nopacsv1.CreateRetentionRuleRequest{} }, master.RoleAdmin),
		nopacsv1connect.RetentionServiceGetRetentionRuleProcedure:    onTenant(func() *nopacsv1.GetRetentionRuleRequest { return &nopacsv1.GetRetentionRuleRequest{} }, master.RoleReader),
		nopacsv1connect.RetentionServiceListRetentionRulesProcedure:  onTenant(func() *nopacsv1.ListRetentionRulesRequest { return &nopacsv1.ListRetentionRulesRequest{} }, master.RoleReader),
		nopacsv1connect.RetentionServiceUpdateRetentionRuleProcedure: onTenant(func() *nopacsv1.UpdateRetentionRuleRequest { return &nopacsv1.UpdateRetentionRuleRequest{} }, master.RoleAdmin),
		nopacsv1connect.RetentionServiceDeleteRetentionRuleProcedure: onTenant(func() *nopacsv1.DeleteRetentionRuleRequest { return &nopacsv1.DeleteRetentionRuleRequest{} }, master.RoleAdmin),
		nopacsv1connect.RetentionServiceListDueStudiesProcedure:      onTenant(func() *nopacsv1.ListDueStudiesRequest { return &nopacsv1.ListDueStudiesRequest{} }, master.RoleReader),
		nopacsv1connect.RetentionServiceDisposeProcedure:             onTenant(func() *nopacsv1.DisposeRequest { return &nopacsv1.DisposeRequest{} }, master.RoleAdmin),
		nopacsv1connect.RetentionServiceConfirmClockProcedure: byMessage(
			func() *nopacsv1.ConfirmClockRequest { return &nopacsv1.ConfirmClockRequest{} },
			func(m *nopacsv1.ConfirmClockRequest) access.Requirement {
				return onScope(m.GetScope(), master.RoleAdmin)
			},
		),
		nopacsv1connect.RetentionServicePlaceHoldProcedure:   onTenant(func() *nopacsv1.PlaceHoldRequest { return &nopacsv1.PlaceHoldRequest{} }, master.RoleAdmin),
		nopacsv1connect.RetentionServiceReleaseHoldProcedure: onTenant(func() *nopacsv1.ReleaseHoldRequest { return &nopacsv1.ReleaseHoldRequest{} }, master.RoleAdmin),
		nopacsv1connect.RetentionServiceGetHoldProcedure:     onTenant(func() *nopacsv1.GetHoldRequest { return &nopacsv1.GetHoldRequest{} }, master.RoleOperator),
		nopacsv1connect.RetentionServiceListHoldsProcedure:   onTenant(func() *nopacsv1.ListHoldsRequest { return &nopacsv1.ListHoldsRequest{} }, master.RoleOperator),

		// MonitorService: "reader on the tenant asked for; operator on the
		// installation for every tenant."
		nopacsv1connect.MonitorServiceGetStatusProcedure: byMessage(
			func() *nopacsv1.GetStatusRequest { return &nopacsv1.GetStatusRequest{} },
			func(m *nopacsv1.GetStatusRequest) access.Requirement { return onMonitorScope(m.GetScope()) },
		),
		// "...; admin on the installation for the installation's feed."
		nopacsv1connect.MonitorServiceWatchProcedure: byMessage(
			func() *nopacsv1.WatchRequest { return &nopacsv1.WatchRequest{} },
			func(m *nopacsv1.WatchRequest) access.Requirement {
				if m.GetInstallationFeed() {
					return access.OnInstallation(master.RoleAdmin)
				}
				return onMonitorScope(m.GetScope())
			},
		),
	}
}

// grantsOn is the requirement of a change or listing of the grants on the
// tenant named name: admin on the installation or on that tenant; admin on
// the installation for an empty name.
func grantsOn(name string) access.Requirement {
	if name == "" {
		return access.OnInstallation(master.RoleAdmin)
	}
	return access.TenantGrants(name)
}

// grantsOnScope is grantsOn for a scope a request names: a tenant's, or the
// installation's, whose grants only its admin changes.
func grantsOnScope(s *nopacsv1.Scope) access.Requirement {
	if t, ok := s.GetKind().(*nopacsv1.Scope_Tenant); ok {
		return grantsOn(t.Tenant)
	}
	return access.OnInstallation(master.RoleAdmin)
}

// onMonitorScope is the requirement of a Monitor method: reader on the
// tenant the scope names, operator on the installation for every tenant
// or a malformed scope.
func onMonitorScope(s *nopacsv1.Scope) access.Requirement {
	if t, ok := s.GetKind().(*nopacsv1.Scope_Tenant); ok && master.ValidateTenantName(t.Tenant) == nil {
		return access.OnTenant(t.Tenant, master.RoleReader)
	}
	return access.OnInstallation(master.RoleOperator)
}

// tenanted is a request into one tenant, named by its field "tenant".
type tenanted interface {
	proto.Message
	GetTenant() string
}

// onTenant is an entry whose requirement is role on the tenant the request
// names by its field "tenant".
func onTenant[M tenanted](newMsg func() M, role master.Role) Entry {
	return byMessage(newMsg, func(m M) access.Requirement { return tenantRole(m.GetTenant(), role, false) })
}

// onTenantOrUploader is onTenant whose requirement on a named tenant is met
// also by a key that holds the uploader role there (Requirement.OrUploader):
// the few reads such a key is let through to, answered only what is its own.
func onTenantOrUploader[M tenanted](newMsg func() M, role master.Role) Entry {
	return byMessage(newMsg, func(m M) access.Requirement { return tenantRole(m.GetTenant(), role, false).OrUploader() })
}

// webhookRead is the entry of a read of webhooks: "reader on the tenant;
// with no tenant, admin on the installation."
func webhookRead[M tenanted](newMsg func() M) Entry {
	return byMessage(newMsg, func(m M) access.Requirement {
		if m.GetTenant() == "" {
			return access.OnInstallation(master.RoleAdmin)
		}
		return tenantRole(m.GetTenant(), master.RoleReader, false)
	})
}

// tenantRole is the requirement of role on the tenant named name, or of
// operator when operator is set. A request with no tenant is held to the
// role on the installation, as onScope holds one with no scope.
func tenantRole(name string, role master.Role, operator bool) access.Requirement {
	if operator {
		role = master.RoleOperator
	}
	if name == "" {
		return access.OnInstallation(role)
	}
	return access.OnTenant(name, role)
}

// installationSet is the list of settings an admin on the installation
// alone sets on a tenant: SetSetting and UnsetSetting of one need admin on
// the installation, whatever the scope. Restated from the server's list of
// settings, so the table stays test data and its test compares the two.
var installationSet = map[string]bool{"receiver.ports": true, "incoming.limit": true, "sender.tenant-max-associations": true, "job.send-batch-max": true,
	"receiver.allow-as-received": true, "deid.pixel-limit": true, "download.direct": true, "deface.masked-pictures": true,
	"import.allowed-roots": true, "import.max-units": true,
	"retention.shorten-notice": true, "retention.max-per-pass": true,
	"correction.batch-max": true, "quota.bytes": true, "quota.instances": true,
	"receiver.start-limit": true, "qr.max-retrieves": true, "qr.caller-associations": true, "qr.caller-finds-per-minute": true,
	"deface": true}

// settingChange is the requirement of a change of the setting named name
// on scope.
func settingChange(name string, scope *nopacsv1.Scope) access.Requirement {
	if installationSet[name] {
		return access.OnInstallation(master.RoleAdmin)
	}
	return onScope(scope, master.RoleAdmin)
}

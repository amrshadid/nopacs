// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/sha256"
	"strings"

	"google.golang.org/protobuf/proto"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// foldedReads is the methods whose reads the audit log may count instead of
// writing, when the caller marks them repeated (RefreshHeader), by service:
// the lists, the single things and the states a screen reads again on a
// timer to show what has changed. On every other method the mark is ignored
// and each call is written.
//
// Listed are the methods that may, never those that may not, so a method
// added to the contract is written in full until it is put here. None is put
// here that hands out data of files (images, headers, copies, exports), that
// asks another system, that works on the archive or draws a sample anew each
// time, or that answers a question a person asks once: no screen repeats
// them, and how often and when each was called is what the log is read for.
// When only some of a method's answers hold such data, its handler says so of
// those (access.Decision.WriteInFull).
var foldedReads = foldedMethods(map[string]string{
	"AccessService":     "GetKey ListKeys ListGrants WhoAmI ListKeyRequests ListBlocks",
	"AuditService":      "ListAuditEntries",
	"AuditSealService":  "ListAuditCheckpoints GetAuditPublicKey",
	"BackupService":     "ListBackupRuns GetBackupBucket",
	"CatalogService":    "ListPatients GetPatient ListStudies GetStudy ListSeries GetSeries BatchGetPatients BatchGetStudies",
	"CorrectionService": "ListDeleteBatchTargets ListCorrections GetCorrection ListScrubFindings",
	"DatasetService":    "GetDataset ListDatasets ListDatasetMembers",
	"DeidService":       "ListLookupTables GetCoverage ListPixelTemplates",
	"DownloadService":   "GetPackage ListPackages",
	"JobService":        "GetJob ListJobs ListJobFailures ListImportFiles ListImportUnits GetJobReport",
	"MonitorService":    "GetStatus Watch",
	"NodeService":       "GetNode ListNodes",
	"PreparedService":   "GetPreparedPatient GetPreparedStudy ListPreparedPatients ListPreparedStudies",
	"ProfileService":    "GetProfileVersion ListProfiles ListProfileVersions ListProfileBases",
	"QuarantineService": "ListQuarantinedFiles",
	"ReceiverService":   "GetReceiver ListReceivers ListNamingPresets",
	"ReceptionService":  "ListReceptions GetReception GetStudyIngest",
	"RejectionService":  "ListRejections GetRejection",
	"ReplicaService":    "ListReplicas",
	"RetentionService":  "GetRetentionRule ListRetentionRules ListDueStudies GetHold ListHolds",
	"RouteService":      "GetRuleSet ListRuleSets GetRouteHits",
	"SearchService":     "Search ListSearchAttributes GetSavedSearch ListSavedSearches",
	"SenderService":     "GetSender ListSenders",
	"SettingsService":   "GetSetting ListSettings ListSettingDefinitions",
	"StorageService":    "GetStorage ListStorages",
	"StudyLinkService":  "GetStudyLink ListStudyLinks",
	"TenantService":     "GetTenant ListTenants",
	"TopicService":      "GetTopics ListTopicNames",
	"TransferService":   "GetTransfer ListTransfers",
	"WebhookService":    "GetWebhook ListWebhooks ListWebhookDeliveries",
	"WorklistService":   "ListSteps",
})

// foldedMethods returns the procedures of services, each a service's name
// and its methods' names parted by spaces.
func foldedMethods(services map[string]string) map[string]bool {
	out := map[string]bool{}
	for service, methods := range services {
		for m := range strings.FieldsSeq(methods) {
			out["/nopacs.v1."+service+"/"+m] = true
		}
	}
	return out
}

// requestDigest returns the SHA-256 of all a request asks for, by which two
// requests marked repeated are told apart (access.Decision.RepeatOf): an
// audit entry leaves values out, so two searches for two patients may have
// the same one. It is kept in memory only. It reports false for a message
// that cannot be encoded, whose read is then written.
//
// Every field counts, those this server does not know too, but one: where a
// Watch starts. A screen opens the next stream at the cursor the last one
// ended at, so each stream of a screen nobody touches has its own, and asks
// the same question: what is new. Whether there is a cursor, and the tenants
// that have one, still count.
func requestDigest(m proto.Message) ([sha256.Size]byte, bool) {
	if w, ok := m.(*nopacsv1.WatchRequest); ok && (w.GetCursor() != "" || len(w.GetTenantCursors()) > 0) {
		w, _ = proto.Clone(w).(*nopacsv1.WatchRequest)
		w.Cursor = given(w.GetCursor())
		for tenant, cursor := range w.GetTenantCursors() {
			w.TenantCursors[tenant] = given(cursor)
		}
		m = w
	}
	// Deterministic, so a map's order does not make one request two.
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return [sha256.Size]byte{}, false
	}
	// The type's name first: the same bytes may be two messages.
	return sha256.Sum256(append([]byte(m.ProtoReflect().Descriptor().FullName()+"\x00"), b...)), true
}

// given is what stands for a cursor in a digest: whether there is one.
func given(cursor string) string {
	if cursor == "" {
		return ""
	}
	return "given"
}

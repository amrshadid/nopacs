// SPDX-License-Identifier: Apache-2.0

package api

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Why each number a masked key may be answered is what it is. A masked key
// holds any role, an admin's included (it may not give admin, but a person
// may give it); every number of every answer and event a method answers
// to any role but one a masked key is refused is named in maskedNumbers,
// field by field, so a field added later is named before it is answered.
const (
	withheldTotal  = "withheld: a total of what the tenant holds, cleared and marked counts_withheld for a masked key while the tenant's mask is off (countsWithheld)"
	ofOneRow       = "of one row the key may read, which the catalog's rules answer (counts_withheld of a patient, a study or a series); a list of them leaves out the rows the catalog withholds"
	judgedEvent    = "of an event carried to a masked key only when all it names is readable (maskedJudged), the totals of a whole patient or pass cleared (maskedPayload)"
	ofReception    = "of a reception, carried to a masked key only when its receiver de-identified it (receptionNamed)"
	ownRequest     = "of the key's own request or search, which reads only what the key may"
	ownRecord      = "of a dataset or a package, which a masked key reads by their own rules: its own packages, a dataset's members as datasetMemberFor answers them"
	notArchived    = "of files held in quarantine, received and not yet archived, or in a reception in progress: what every reader sees to decide or wait on"
	notCount       = "a setting, a bound, a version, a generation, a port, a measure, a count of keys or a value of a file, not a count of what is held"
	readPlace      = "where a file the key may read lies, or its size, in a read it asked for"
	metAndRefused  = "of callers refused, of senders' and webhooks' health, and of scheduled work: what the tenant meets, not what it holds"
	ofAuditLog     = "of the audit log, not of data held"
	auditReadWhole = "the audit log is read whole by an admin; it carries archive labels and counts, never names or original identifiers"
	ofJobsSeen     = "of jobs, counted for a masked key over the jobs it may see (maskJobsInProgress)"
	ofJobs         = "a count of jobs a change meets, not of data held"
	ofJobReport    = "of a job's report, which withholds a study archived as received (GetJobReport)"
	neverCarried   = "of a rejection, never carried to a masked key (maskedNever)"
	ofDrops        = "of the files a discard rule dropped, never carried to a masked key (maskedNever)"
	ofBackup       = "of a backup's end, never carried to a masked key (maskedNever), as the backups' methods refuse one"
	ofOneDueStudy  = "of one due study the key may read: ListDueStudies leaves out a study the catalog withholds"
	ofRulesAndHold = "of the tenant's retention rules and holds: its decisions, not data held"
	ofOneChange    = "of one transfer, or a target's place in a batch of deletes: a change of one row, whose ids the key's reads answer (withholderFor)"
	ofCorrection   = "of one correction (or a delete's preview, or a batch delete's target), cleared and marked counts_withheld for a masked key while the tenant's mask is off when a place it touched holds a series archived as received, or the catalog holds none of them any more (correctionCountsWithheld)"
	ofDeidentified = "added to only by de-identified instances (DeidService.GetCoverage)"
)

// maskedNumbers names why each number is answered to a masked key, by its
// message and field.
var maskedNumbers = map[string]string{
	// Answers of methods a masked key reaches only for some requests.
	"EditPreviewInstance.revision": notCount, "TestWebhookResponse.code": notCount, "ImportFile.size_bytes": ofJobReport,
	"ImportUnit.attempts": ofJobReport, "QueryResponse.total": ownRequest, "RetrieveResponse.studies": ownRequest, "RetrieveResponse.labeled": ownRequest,
	// withheldTotal.
	"DeletePreview.jobs_not_listed": withheldTotal, "DeletePreview.quarantined": withheldTotal,
	"DeletePreview.receptions": withheldTotal, "DeletePreview.studies_under_minimum": withheldTotal,
	"DeletePreview.tenant_jobs": withheldTotal,
	"CatalogRebuilt.instances":  withheldTotal, "CommitmentAnswered.committed": withheldTotal, "CommitmentAnswered.failed": withheldTotal,
	"CommitmentRequested.instances": withheldTotal, "CoverageReport.instances": withheldTotal,
	"CoverageReport.instances_capped": withheldTotal, "CoverageReport.series_read": withheldTotal,
	"CoverageReport.series_skipped": withheldTotal, "DeidCoverageJob.instances_read": withheldTotal,
	"DeidCoverageJob.instances_recorded": withheldTotal, "DeidCoverageJob.series_skipped": withheldTotal,
	"DeleteBatchJob.targets": withheldTotal, "DisposeJob.studies": withheldTotal, "DownloadChanged.bytes": withheldTotal,
	"DownloadChanged.files": withheldTotal, "DownloadChanged.parts": withheldTotal, "HoldPreview.bytes": withheldTotal,
	"HoldPreview.instances": withheldTotal, "HoldPreview.series": withheldTotal, "ImportCounts.already_held": withheldTotal,
	"ImportCounts.archived": withheldTotal, "ImportCounts.bytes_handed_in": withheldTotal, "ImportCounts.discarded": withheldTotal,
	"ImportCounts.failed": withheldTotal, "ImportCounts.found": withheldTotal, "ImportCounts.handed_again": withheldTotal,
	"ImportCounts.handed_in": withheldTotal, "ImportCounts.label_differs": withheldTotal, "ImportCounts.lost": withheldTotal,
	"ImportCounts.processing": withheldTotal, "ImportCounts.units": withheldTotal, "ImportCounts.units_walked": withheldTotal,
	"ImportQuarantineCount.count": withheldTotal, "ImportSkipCount.count": withheldTotal, "Job.failures_not_listed": withheldTotal,
	"JobCounts.bytes": withheldTotal, "JobCounts.bytes_refused": withheldTotal, "JobCounts.bytes_remaining": withheldTotal,
	"JobCounts.bytes_sent": withheldTotal, "JobCounts.bytes_warned": withheldTotal, "JobCounts.instances": withheldTotal,
	"JobCounts.instances_refused": withheldTotal, "JobCounts.instances_remaining": withheldTotal, "JobCounts.instances_sent": withheldTotal,
	"JobCounts.instances_warned": withheldTotal, "JobCounts.series": withheldTotal, "JobCounts.series_done": withheldTotal,
	"JobTally.count": withheldTotal, "ListSearchAttributesResponse.series_owing": withheldTotal, "QuotaChanged.used_bytes": withheldTotal, "QuotaChanged.used_instances": withheldTotal,
	"RecallCounts.failed": withheldTotal, "RecallCounts.in_progress": withheldTotal, "RecallCounts.online": withheldTotal,
	"RecallCounts.requested": withheldTotal, "RecallCounts.units_waiting": withheldTotal, "ReplicaBehind.series_behind": withheldTotal,
	"ReplicaStatus.objects_damaged": withheldTotal, "ReplicaStatus.recalls_in_progress": withheldTotal,
	"ReplicaStatus.series_copying": withheldTotal, "ReplicaStatus.series_damaged": withheldTotal,
	"ReplicaStatus.series_in_step": withheldTotal, "ReplicaStatus.series_pending": withheldTotal, "RetentionDueMonth.bytes": withheldTotal,
	"RetentionDueMonth.bytes_before": withheldTotal, "RetentionDueMonth.studies": withheldTotal,
	"RetentionDueMonth.studies_before": withheldTotal, "RetentionRule.studies_due": withheldTotal,
	"RetentionRulePreview.bytes_due_now": withheldTotal, "RetentionRulePreview.bytes_due_now_before": withheldTotal,
	"RetentionRulePreview.studies_changed": withheldTotal, "RetentionRulePreview.studies_due_now": withheldTotal,
	"RetentionRulePreview.studies_due_now_before": withheldTotal, "RetentionRulePreview.studies_held_back": withheldTotal,
	"RetentionStatus.studies_due": withheldTotal, "RetentionStatus.studies_due_held": withheldTotal,
	"RetentionStatus.studies_due_review": withheldTotal, "RetrieveJob.studies": withheldTotal, "RouteHit.receptions": withheldTotal,
	"RetrieveJob.dropped": withheldTotal, "RouteHit.bytes": withheldTotal, "RouteHit.files": withheldTotal,
	"RouteHit.studies": withheldTotal, "RouteHit.unjudged_files": withheldTotal,
	"RouteHit.series": withheldTotal, "ScrubCoverage.objects": withheldTotal, "ScrubCoverage.overdue": withheldTotal,
	"ScrubCoverage.presence_only": withheldTotal, "ScrubCoverage.share": withheldTotal, "ScrubCoverage.verified": withheldTotal,
	"ScrubFindingCount.findings": withheldTotal, "SearchAttribute.series_skipped": withheldTotal,
	"SearchBackfillJob.series_skipped": withheldTotal, "StorageSpaceChanged.free_bytes": withheldTotal,
	"StorageSpaceChanged.used_bytes": withheldTotal, "StorageStatus.free_bytes": withheldTotal, "StorageStatus.used_bytes": withheldTotal,
	"StorageSwitched.series_drained": withheldTotal, "StorageUses.archived_bytes": withheldTotal,
	"StorageUses.archived_series": withheldTotal, "SwitchStorageResponse.series_pending": withheldTotal,
	"TenantCounts.instances": withheldTotal, "TenantCounts.patients": withheldTotal, "TenantCounts.series": withheldTotal,
	"TenantCounts.studies": withheldTotal, "TenantQuota.purge_bytes": withheldTotal, "TenantQuota.purge_instances": withheldTotal,
	"TenantQuota.used_bytes": withheldTotal, "TenantQuota.used_instances": withheldTotal,
	"TenantStatus.pending_deletion_bytes": withheldTotal, "TenantStatus.pending_deletions": withheldTotal,
	"TenantStatus.unresolved_corrections": withheldTotal, "Throughput.bytes_archived_per_second": withheldTotal,
	"Throughput.bytes_received_per_second": withheldTotal, "Throughput.files_archived_per_second": withheldTotal,
	"Throughput.files_received_per_second": withheldTotal, "VerifySampleResponse.population": withheldTotal,
	// ofOneRow.
	"InstanceMetadata.size_bytes": ofOneRow, "Patient.instance_count": ofOneRow, "Patient.size_bytes": ofOneRow,
	"Patient.study_count": ofOneRow, "RetentionStudyChange.bytes": ofOneRow, "RetentionStudyChange.instances": ofOneRow,
	"SampledObject.size_bytes": ofOneRow, "Series.instance_count": ofOneRow, "Series.size_bytes": ofOneRow, "Study.instance_count": ofOneRow,
	"Study.series_count": ofOneRow, "Study.size_bytes": ofOneRow,
	// ofBackup.
	"BackupEnded.size_bytes": ofBackup,
	// judgedEvent.
	"CatalogChanged.instances": judgedEvent, "CatalogChanged.revision": judgedEvent, "FramesAdded.instances": judgedEvent,
	"FramesAdded.instances_done": judgedEvent, "FramesAdded.series_done": judgedEvent, "MppsChanged.instances": judgedEvent,
	"MppsChanged.series": judgedEvent, "MppsSummary.arrived": judgedEvent, "MppsSummary.dropped": judgedEvent, "MppsSummary.expected": judgedEvent,
	"PatientMerged.instances": judgedEvent, "PatientMerged.series": judgedEvent, "PatientMerged.studies": judgedEvent,
	"StudyCompleted.archived": judgedEvent, "StudyCompleted.dropped": judgedEvent, "StudyCompleted.expected": judgedEvent, "StudyCompleted.missing": judgedEvent,
	"StudyMoved.instances": judgedEvent, "StudyMoved.series": judgedEvent,
	// ofReception.
	"IngestQuarantine.files": ofReception, "IngestSeries.bytes": ofReception, "IngestSeries.instances_archived_now": ofReception,
	"IngestSeries.instances_in_series_now": ofReception, "IngestSummary.profile_version": ofReception, "IngestSummary.rule_set": ofReception,
	"Reception.arrival": ofReception, "Reception.associations": ofReception, "ReceptionQuarantineReason.files": notArchived,
	"Reception.files_joined": ofReception, "Reception.uids_kept": ofReception, "ReceptionArrival.arrival": ofReception,
	"ReceptionCounts.bytes_archived": ofReception, "ReceptionCounts.bytes_duplicate": ofReception,
	"ReceptionCounts.bytes_quarantined": ofReception, "ReceptionCounts.bytes_received": ofReception,
	"ReceptionCounts.files_archived": ofReception, "ReceptionCounts.files_duplicate": ofReception,
	"ReceptionCounts.files_quarantined": ofReception, "ReceptionCounts.files_received": ofReception,
	"ReceptionCounts.files_released": ofReception, "ReceptionProgressed.arrival": ofReception, "ReceptionSeries.bytes": ofReception,
	"ReceptionSeries.files": ofReception, "ReceptionStepReached.arrival": ofReception, "ReceptionStepReached.series_defaced": ofReception,
	"StudyArrival.arrival": ofReception, "StudySettled.arrival": ofReception,
	// ownRequest.
	"ChangeTopicsBySearchResponse.rows": ownRequest, "DryRunRoutesResponse.changed": ownRequest, "DryRunRoutesResponse.same": ownRequest,
	"DryRunRoutesResponse.unknown": ownRequest, "FacetValue.count": ownRequest, "FacetValue.fewer_than": ownRequest,
	"JobPreview.bytes": ownRequest, "JobPreview.instances": ownRequest, "JobPreview.series": ownRequest,
	"ListPatientsResponse.total_count": ownRequest, "ListSeriesResponse.total_count": ownRequest,
	"ListStudiesResponse.total_count": ownRequest, "RecallResponse.bytes": ownRequest, "RecallResponse.bytes_requested": ownRequest,
	"RecallResponse.objects": ownRequest, "RecallResponse.objects_online": ownRequest, "RecallResponse.objects_recalling": ownRequest,
	"RecallResponse.objects_requested": ownRequest, "SearchInstance.instance_number": ownRequest, "SearchInstance.size_bytes": ownRequest,
	"SearchResponse.total_count": ownRequest, "SearchResponse.total_fewer_than": ownRequest, "TopicName.rows": ownRequest,
	"TrialCount.count": ownRequest, "TrialElement.after_length": ownRequest, "TrialElement.before_length": ownRequest,
	"TrialElement.pattern_matches": ownRequest, "TrialElement.redactions": ownRequest, "TrialElement.rule": ownRequest,
	"TrialOverlayCleared.bit": ownRequest, "TrialPixelTemplate.columns": ownRequest, "TrialPixelTemplate.rows": ownRequest,
	"TrialPixels.columns": ownRequest, "TrialPixels.decoded_bytes": ownRequest, "TrialPixels.frames": ownRequest,
	"TrialPixels.rows": ownRequest, "TrialResult.elements_omitted": ownRequest, "TrialResult.lookups_unassigned": ownRequest,
	"TrialResult.values_searched": ownRequest, "TrialResult.values_skipped": ownRequest, "TrialSummary.files": ownRequest,
	"TrialSummary.held": ownRequest, "TrialSummary.passed": ownRequest, "TrialSummary.undecided": ownRequest,
	// ownRecord.
	"Dataset.bytes": ownRecord, "Dataset.members": ownRecord, "DatasetMember.place": ownRecord, "DatasetMember.revision": ownRecord,
	"DatasetMember.size": ownRecord, "DatasetMemberCount.members": ownRecord, "DownloadPackage.bytes": ownRecord,
	"DownloadPackage.files": ownRecord, "DownloadPackage.part_bytes": ownRecord, "DownloadPackage.parts": ownRecord,
	"PackagePart.archive_bytes": ownRecord, "PackagePart.files": ownRecord, "PackagePart.number": ownRecord,
	"ResolvedDatasetMember.current_revision": ownRecord,
	"DryRunDiscard.instances":                ownRequest, "DryRunDiscard.studies": ownRequest, "DryRunDiscard.unknown_instances": ownRequest,
	"DryRunRoutesResponse.dropped_instances": ownRequest, "DryRunRoutesResponse.instances": ownRequest,
	"DryRunRoutesResponse.unknown_instances": ownRequest, "DryRunStudy.dropped_instances": ownRequest,
	"DryRunStudy.instances": ownRequest, "DryRunStudy.unknown_instances": ownRequest,
	// ofDrops.
	"FilesDropped.bytes": ofDrops, "FilesDropped.files": ofDrops, "FilesDropped.rule_set": ofDrops, "FilesDropped.studies": ofDrops,
	// notArchived.
	"FileQuarantined.held_bytes": notArchived, "FileQuarantined.held_files": notArchived, "FileQuarantined.size_bytes": notArchived,
	"QuarantineAging.held_bytes": notArchived, "QuarantineAging.held_files": notArchived, "QuarantineDecided.held_bytes": notArchived,
	"QuarantineDecided.held_files": notArchived, "QuarantineWarnings.held_bytes": notArchived, "QuarantineWarnings.held_files": notArchived,
	"QuarantinedFile.size_bytes": notArchived, "ReceptionStepCount.receptions": notArchived, "TenantCounts.incoming_bytes": notArchived,
	"TenantCounts.quarantined_bytes": notArchived, "TenantCounts.quarantined_files": notArchived,
	// notCount.
	"AssociationFailed.port": notCount, "Correction.new_revision": notCount, "Correction.old_revision": notCount, "Defacing.head_overlap": notCount,
	"Defacing.mask_in_view": notCount, "Defacing.voxels_changed": notCount, "DeidJob.profile_version": notCount,
	"DiffProfileVersionsResponse.date_shift_days_from": notCount, "DiffProfileVersionsResponse.date_shift_days_to": notCount,
	"DiffProfileVersionsResponse.effects_omitted": notCount, "DiffProfileVersionsResponse.pixel_rules_changed": notCount,
	"DiffProfileVersionsResponse.rules_omitted": notCount, "DimseNode.port": notCount, "DimseReceiver.port": notCount,
	"DimseSender.port": notCount, "DryRunRoutesResponse.version": notCount, "DryRunStudy.recorded_version": notCount,
	"EffectiveElement.rule": notCount, "ExpandedLayer.pixel_rules": notCount, "ExpandedLayer.rules": notCount,
	"ExpandedProfile.date_shift_days": notCount, "ExpandedProfile.language_edition": notCount,
	"ExplainProfileResponse.elements_omitted": notCount, "ExplainRouteResponse.version": notCount, "ExplainedCandidate.rule": notCount,
	"ExplainedElement.others_omitted": notCount, "ExplainedElement.rule": notCount, "ImportReceiver.unit_depth": notCount,
	"InstanceMetadata.revision": notCount, "InstanceProvenance.revision": notCount, "InstanceRef.revision": notCount, "JobFailure.peer_status": notCount,
	"JobFailure.revision": notCount, "LookupTable.codes": notCount, "Node.max_associations": notCount, "Node.max_bytes_per_second": notCount,
	"Node.max_studies_per_hour": notCount, "PixelRectangle.height": notCount,
	"PixelRectangle.width": notCount, "PixelRectangle.x": notCount, "PixelRectangle.y": notCount, "PixelRule.columns": notCount,
	"PixelRule.rows": notCount, "PixelTemplate.columns": notCount, "PixelTemplate.rows": notCount,
	"ProfileClassEffect.elements_omitted": notCount, "ProfileDocument.date_shift_days": notCount,
	"ProfileEffectChange.from_position": notCount, "ProfileEffectChange.to_position": notCount, "ProfileProblem.pixel_rule": notCount,
	"ProfileProblem.rule": notCount, "ProfileRuleChange.from_position": notCount, "ProfileRuleChange.to_position": notCount,
	"ProfileSummary.latest_version": notCount, "ProfileVersion.version": notCount, "ProfileVersionName.version": notCount,
	"ProfileVersionRef.version": notCount, "QuotaChanged.bytes_bound": notCount, "QuotaChanged.instances_bound": notCount,
	"Receiver.max_file_bytes": notCount, "Receiver.rule_set_version": notCount, "ReinstateKeysResponse.reinstated": notCount, "ListBlocksResponse.total": notCount,
	"ResolvedInstance.current_revision": notCount, "RetentionPeriod.days": notCount, "RetentionPeriod.years": notCount,
	"RouteHit.version": notCount, "RuleSet.version": notCount, "S3Storage.recall_days": notCount, "SampledObject.revision": notCount,
	"ScrubFinding.expected_size": notCount, "ScrubFinding.found_size": notCount, "ScrubFinding.revision": notCount,
	"ScrubFinding.switch_generation": notCount, "CallerRule.max_associations": notCount, "Sender.max_associations": notCount, "Sender.max_bytes_per_second": notCount,
	"Series.run_number": notCount, "Series.series_number": notCount,
	"Series.echo_time": notCount, "Series.magnetic_field_strength": notCount, "Series.repetition_time": notCount,
	"Series.slice_thickness": notCount, "Storage.capacity_bytes": notCount,
	"Storage.switch_generation": notCount, "StorageDisposition.switch_generation": notCount, "StorageStatus.capacity_bytes": notCount,
	"StorageStatus.switch_generation": notCount, "StorageSwitched.switch_generation": notCount, "StowReceiver.max_request_bytes": notCount,
	"StowSender.max_instances_per_request": notCount, "StowSender.max_request_bytes": notCount, "Study.visit_index": notCount,
	"Study.visit_number": notCount, "SwitchStorageResponse.switch_generation": notCount, "TenantQuota.bytes_bound": notCount,
	"TenantQuota.instances_bound": notCount, "TenantQuota.warn_percent": notCount, "TenantStatus.incoming_limit_bytes": notCount,
	"TenantStatus.owner_generation": notCount, "TextList.version": notCount, "TextListSummary.terms": notCount,
	"TextListSummary.version": notCount, "WebhookSecretVersion.version": notCount,
	// readPlace.
	"ArchivedFile.length": readPlace, "ArchivedFile.offset": readPlace, "ArchivedFile.revision": readPlace, "DownloadLink.length": readPlace,
	"FileChunk.offset": readPlace, "SeriesMarker.instance_count": readPlace,
	// metAndRefused.
	"AssociationFailed.count": metAndRefused, "AssociationFailed.hosts": metAndRefused, "QrRefused.count": metAndRefused,
	"RefusedCaller.count": metAndRefused, "RefusedCaller.total": metAndRefused, "SenderHealth.failed_connections": metAndRefused,
	"SenderStatus.open_associations": metAndRefused, "StorageSwitched.associations_refused": metAndRefused,
	"SwitchStorageResponse.associations_refused": metAndRefused, "Webhook.attempt": metAndRefused,
	"Webhook.consecutive_failures": metAndRefused, "Webhook.last_code": metAndRefused, "WebhookDelivery.code": metAndRefused,
	"WebhookHealthChanged.consecutive_failures": metAndRefused, "WebhookHealthChanged.last_code": metAndRefused,
	"WorklistRefused.count": metAndRefused, "WorklistStatusCount.steps": metAndRefused,
	// ofAuditLog.
	"AuditAnchor.to_seq": ofAuditLog, "AuditCheckpoint.entries": ofAuditLog, "AuditCheckpoint.from_seq": ofAuditLog,
	"AuditCheckpoint.key_version": ofAuditLog, "AuditCheckpoint.to_seq": ofAuditLog, "AuditExportHeader.encoding_version": ofAuditLog,
	"AuditExportHeader.from_seq": ofAuditLog, "AuditPublicKey.key_version": ofAuditLog, "AuditSealStatus.last_seq": ofAuditLog,
	"AuditSealStatus.unsealed_entries": ofAuditLog, "AuditVerifyProblem.seq": ofAuditLog, "SealedAuditEntry.seq": ofAuditLog,
	"VerifyAuditResponse.checkpoints_checked": ofAuditLog, "VerifyAuditResponse.entries_checked": ofAuditLog,
	"VerifyAuditResponse.next_seq": ofAuditLog, "VerifyAuditResponse.unsealed_entries": ofAuditLog,
	// auditReadWhole.
	"AuditEntry.seq": auditReadWhole,
	// ofJobsSeen.
	"JobStateCount.jobs": ofJobsSeen,
	// ofJobs.
	"DeleteSenderResponse.jobs_canceled": ofJobs,
	// ofJobReport.
	"RetrieveQuarantineCount.files": ofJobReport, "RetrieveStudyReport.archived": ofJobReport, "RetrieveStudyReport.dropped": ofJobReport, "RetrieveStudyReport.duplicate": ofJobReport,
	"RetrieveStudyReport.expected": ofJobReport, "RetrieveStudyReport.foreign": ofJobReport,
	"RetrieveStudyReport.missing_not_listed": ofJobReport, "RetrieveStudyReport.node_completed": ofJobReport,
	"RetrieveStudyReport.node_failed": ofJobReport, "RetrieveStudyReport.node_failed_uids": ofJobReport,
	"RetrieveStudyReport.node_status": ofJobReport, "RetrieveStudyReport.node_warning": ofJobReport,
	"RetrieveStudyReport.quarantined": ofJobReport, "RetrieveStudyReport.received": ofJobReport,
	"RetrieveStudyReport.receptions": ofJobReport, "RetrieveStudyReport.unit": ofJobReport, "SentRevision.revision": ofJobReport,
	// neverCarried.
	"RejectionOutcomeCount.count": neverCarried,
	// ofOneDueStudy.
	"DueStudy.bytes": ofOneDueStudy, "DueStudy.instances": ofOneDueStudy,
	// ofRulesAndHold.
	"RetentionStatus.active_holds": ofRulesAndHold, "RetentionStatus.hold_records_owed": ofRulesAndHold,
	"RetentionStatus.rules": ofRulesAndHold,
	// ofCorrection and ofOneChange.
	"CorrectionCounts.bytes": ofCorrection, "CorrectionCounts.bytes_removed": ofCorrection, "CorrectionCounts.instances": ofCorrection,
	"CorrectionCounts.objects_copied": ofCorrection, "CorrectionCounts.objects_kept": ofCorrection,
	"CorrectionCounts.objects_owned": ofCorrection, "CorrectionCounts.objects_removed": ofCorrection,
	"CorrectionCounts.objects_superseded": ofCorrection, "CorrectionCounts.patients": ofCorrection, "CorrectionCounts.series": ofCorrection,
	"CorrectionCounts.studies": ofCorrection, "DeleteBatchTarget.bytes": ofCorrection, "DeleteBatchTarget.instances": ofCorrection,
	"DeleteBatchTarget.position": ofOneChange, "PeerCopy.instances": ofCorrection, "StorageDisposition.objects_hidden": ofCorrection,
	"StorageDisposition.objects_removed": ofCorrection, "StorageDisposition.objects_retained": ofCorrection,
	"StorageDisposition.objects_unknown": ofCorrection, "StorageDisposition.versions_removed": ofCorrection,
	"TransferItemCounts.confirmed": ofOneChange, "TransferItemCounts.copied": ofOneChange, "TransferItemCounts.failed": ofOneChange,
	"TransferItemCounts.listed": ofOneChange,
	// ofDeidentified.
	"CoverageElement.instances": ofDeidentified, "CoverageElement.occurrences": ofDeidentified,
	"CoverageReport.distinct_elements": ofDeidentified, "CoverageReport.elements_not_listed": ofDeidentified,
	"CoverageReport.instances_recorded": ofDeidentified,
}

// maskedRolePattern finds each method's "Role:" line in the contract, as
// the contract's own table test reads them.
var maskedRolePattern = regexp.MustCompile(`(?s)// Role: (.*?)\n\s*// (?:Audit|Errors):.*?rpc (\w+)\(`)

// refusedToMasked names the methods a masked key is refused whatever the
// request, so it is answered no number of theirs: each is checked against
// the server's own table (Methods), which refuses them as answering
// original values or as a person's decision.
var refusedToMasked = []string{
	"BackupService.CreateBackup", "BackupService.ExportTenant", "BackupService.RunBackup", "BackupService.ListBackupRuns",
	"BackupService.GetBackupBucket", "BackupService.SetBackupBucket", "BackupService.DeleteBackupBucket", "TenantService.RestoreTenant",
	"DeidService.ImportLookupCodes", "DeidService.CreatePixelTemplates",
}

// TestEveryNumberAMaskedKeyReadsIsNamed guards the totals a masked key may
// be answered: every number of the answer of every method a masked key may
// call, of any role (the events of Watch among them), walked through the
// contract's descriptors, is named field by field in maskedNumbers with why
// it is answered, or as withheld; and no name there is left over. A method
// skipped is one whose Role line says it is never a masked key's, or one
// refusedToMasked names and the server's table refuses. A number added to
// the contract later fails it until someone says which it is.
func TestEveryNumberAMaskedKeyReadsIsNamed(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "api", "proto", "nopacs", "v1", "*.proto"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the contract's files: %v %v", files, err)
	}
	for _, k := range slices.Sorted(maps.Keys(maskedNumbers)) {
		if strings.Count(k, ".") != 1 {
			t.Errorf("maskedNumbers names %s, not a message's field", k)
		}
	}
	service := regexp.MustCompile(`service (\w+) \{`)
	used := map[string]bool{}
	methods, admins := 0, 0
	for _, file := range files {
		b, err := os.ReadFile(file) //nolint:gosec // G304: the repository's own proto files.
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, m := range maskedRolePattern.FindAllStringSubmatchIndex(s, -1) {
			role := strings.Join(strings.Fields(strings.ReplaceAll(s[m[2]:m[3]], "//", "")), " ")
			if strings.Contains(role, "not masked") || strings.Contains(role, "never a masked key") {
				continue
			}
			svc := service.FindAllStringSubmatch(s[:m[0]], -1)
			short := svc[len(svc)-1][1] + "." + s[m[4]:m[5]]
			if slices.Contains(refusedToMasked, short) {
				proc := "/nopacs.v1." + svc[len(svc)-1][1] + "/" + s[m[4]:m[5]]
				msg, _ := Methods{}.RequestFor(proc)
				if r, _ := (Methods{}).Requirement(proc, msg); r != r.AnswersOriginals() && r != r.PersonsDecision() {
					t.Errorf("%s is named refused to a masked key, but the server's table does not refuse it", short)
				}
				continue
			}
			name := "nopacs.v1." + short
			d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(name))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			methods++
			if strings.HasPrefix(role, "admin") {
				admins++
			}
			walkNumbers(d.(protoreflect.MethodDescriptor).Output(), map[protoreflect.FullName]bool{}, func(f protoreflect.FieldDescriptor) {
				key := strings.TrimPrefix(string(f.ContainingMessage().FullName()), "nopacs.v1.") + "." + string(f.Name())
				if maskedNumbers[key] == "" {
					t.Errorf("%s answers %s, which maskedNumbers does not name: withhold it from a masked key or say why it is answered", name, key)
					return
				}
				used[key] = true
			})
		}
	}
	if methods < 50 || admins < 20 {
		t.Fatalf("only %d methods a masked key may call were found, %d of an admin: the Role lines were not read", methods, admins)
	}
	for _, k := range slices.Sorted(maps.Keys(maskedNumbers)) {
		if !used[k] {
			t.Errorf("maskedNumbers names %s, which no answer a masked key reads holds", k)
		}
	}
}

// walkNumbers calls each for every number of m and of the messages under
// it, each message once, times and durations left out.
func walkNumbers(m protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool, each func(protoreflect.FieldDescriptor)) {
	if seen[m.FullName()] || timeMessage(m) || !strings.HasPrefix(string(m.FullName()), "nopacs.") {
		return
	}
	seen[m.FullName()] = true
	fields := m.Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		switch {
		case f.Kind() == protoreflect.MessageKind:
			walkNumbers(f.Message(), seen, each)
		case numberField(f):
			each(f)
		}
	}
}

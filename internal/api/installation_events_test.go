// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	_ "github.com/amrshadid/nopacs/gen/nopacs/v1" // registers the contract's descriptors
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// toldByMaster are the contract's changes of the master: each writes its
// event of the installation's feed in the transaction of its audit entry
// (the master contract suite's InstallationEvents holds every store
// operation they call to it), by the event's type.
var toldByMaster = map[string]tenant.EventType{
	"/nopacs.v1.AccessService/CreateKey":     tenant.EventKeyChanged,
	"/nopacs.v1.AccessService/RevokeKey":     tenant.EventKeyChanged,
	"/nopacs.v1.AccessService/RotateKey":     tenant.EventKeyChanged,
	"/nopacs.v1.AccessService/ExtendKey":     tenant.EventKeyChanged,
	"/nopacs.v1.AccessService/SetKeyRules":   tenant.EventKeyChanged,
	"/nopacs.v1.AccessService/ReinstateKeys": tenant.EventKeyChanged,
	"/nopacs.v1.AccessService/SetGrant":      tenant.EventGrantChanged,
	"/nopacs.v1.AccessService/UnsetGrant":    tenant.EventGrantChanged,
	// An approval makes the key and its grant through the same store a
	// created key goes through, which writes key_changed with the entry.
	"/nopacs.v1.AccessService/ApproveKeyRequest": tenant.EventKeyChanged,
	"/nopacs.v1.TenantService/CreateTenant":      tenant.EventTenantChanged,
	"/nopacs.v1.TenantService/DeleteTenant":      tenant.EventTenantChanged,
	// A reclaim and an export change the tenant's state in the master.
	"/nopacs.v1.TenantService/ReclaimTenant": tenant.EventTenantChanged,
	"/nopacs.v1.BackupService/ExportTenant":  tenant.EventTenantChanged,
	// A restore creates the tenant again through the master's create.
	"/nopacs.v1.TenantService/RestoreTenant": tenant.EventTenantChanged,
	// A setting's store writes its event on the scope it is set on
	// (tenant.SettingEvent): the installation's feed, or the tenant's.
	"/nopacs.v1.SettingsService/SetSetting":   tenant.EventConfigChanged,
	"/nopacs.v1.SettingsService/UnsetSetting": tenant.EventConfigChanged,
}

// notConfiguration are the contract's other changes, each with why it is no
// change of configuration: data, jobs and their controls, and decisions,
// which the tenant's feed tells by their own events, or a test that changes
// nothing.
var notConfiguration = map[string]string{
	"/nopacs.v1.AccessService/RequestKey":                 "a request that changes no key, grant or setting until a person approves it; told by key.requested",
	"/nopacs.v1.AccessService/KeyRequestStatus":           "a poll of a request, which records only when it was asked",
	"/nopacs.v1.AccessService/RefuseKeyRequest":           "a decision on requests, which changes no key, grant or setting",
	"/nopacs.v1.AccessService/LiftBlock":                  "the end of a block of failed calls held in the server's memory, which changes no key, grant or setting",
	"/nopacs.v1.CorrectionService/Delete":                 "a correction of data (catalog_changed)",
	"/nopacs.v1.CorrectionService/DeleteBatch":            "a correction of data (job_step)",
	"/nopacs.v1.CorrectionService/Relabel":                "a correction of data (catalog_changed)",
	"/nopacs.v1.CorrectionService/Replace":                "a correction of data (catalog_changed)",
	"/nopacs.v1.CorrectionService/Edit":                   "a correction of data (catalog_changed)",
	"/nopacs.v1.CorrectionService/Move":                   "a correction of data (study_moved)",
	"/nopacs.v1.CorrectionService/Merge":                  "a correction of data (patient_merged)",
	"/nopacs.v1.CorrectionService/UndoCorrection":         "a correction of data (catalog_changed)",
	"/nopacs.v1.CorrectionService/PurgeCorrection":        "a correction of data (catalog_changed)",
	"/nopacs.v1.RejectionService/UndoRejection":           "a correction of data (catalog_changed, rejection_withdrawn)",
	"/nopacs.v1.CorrectionService/AllowArrivals":          "a decision about arrivals of data",
	"/nopacs.v1.DataService/MakeLinks":                    "download links of data, changing nothing stored",
	"/nopacs.v1.DownloadService/CreatePackage":            "a download package of data (download_ready when prepared)",
	"/nopacs.v1.DownloadService/RevokePackage":            "the end of a download package (download_revoked)",
	"/nopacs.v1.StudyLinkService/CreateStudyLink":         "a link to a study, data of the tenant (study_link_made)",
	"/nopacs.v1.StudyLinkService/RevokeStudyLink":         "the end of a study link (study_link_revoked)",
	"/nopacs.v1.DatasetService/CreateDataset":             "a list of the tenant's instances, changing nothing of them",
	"/nopacs.v1.DatasetService/DeleteDataset":             "the end of such a list, changing nothing of its instances",
	"/nopacs.v1.BackupService/RunBackup":                  "a backup begun, told by its end (backup_ended); not configuration",
	"/nopacs.v1.DeidService/Code":                         "a lookup of codes, changing nothing",
	"/nopacs.v1.DeidService/ImportLookupCodes":            "data of a lookup table",
	"/nopacs.v1.DeidService/RefreshCoverage":              "a job (job_step)",
	"/nopacs.v1.JobService/CreateJob":                     "a job (job_step)",
	"/nopacs.v1.JobService/CancelJob":                     "a job (job_step)",
	"/nopacs.v1.JobService/PauseJob":                      "a job (job_step)",
	"/nopacs.v1.JobService/ResumeJob":                     "a job (job_step)",
	"/nopacs.v1.JobService/RetryJob":                      "a job (job_step)",
	"/nopacs.v1.NodeService/EchoNode":                     "a test, changing nothing",
	"/nopacs.v1.NodeService/Retrieve":                     "a job (job_step)",
	"/nopacs.v1.QuarantineService/ReleaseQuarantinedFile": "a decision on a file (quarantine_decided)",
	"/nopacs.v1.QuarantineService/RejectQuarantinedFile":  "a decision on a file (quarantine_decided)",
	"/nopacs.v1.QuarantineService/DecideQuarantinedFiles": "a decision on files (quarantine_decided)",
	"/nopacs.v1.ReceiverService/TryReceiverProfile":       "a trial, changing nothing",
	"/nopacs.v1.ReceptionService/RetryReception":          "a reception (reception_step)",
	"/nopacs.v1.ReceptionService/DiscardReception":        "a reception's bytes",
	"/nopacs.v1.ReplicaService/BackfillReplica":           "a job (job_step)",
	"/nopacs.v1.ReplicaService/Repair":                    "a job (job_step)",
	"/nopacs.v1.ReplicaService/Recall":                    "a job (job_step)",
	"/nopacs.v1.RetentionService/Dispose":                 "a job (job_step)",
	"/nopacs.v1.RetentionService/ConfirmClock":            "a decision on retention's clock (retention_clock)",
	"/nopacs.v1.RetentionService/PlaceHold":               "a hold on data (hold_changed)",
	"/nopacs.v1.RetentionService/ReleaseHold":             "a hold on data (hold_changed)",
	"/nopacs.v1.SearchService/BackfillAttribute":          "a job (job_step)",
	"/nopacs.v1.SearchService/AddSearchAttribute":         "what the search tables keep, filled by a job (job_step); audited",
	"/nopacs.v1.SearchService/RemoveSearchAttribute":      "what the search tables keep, emptied by a job (job_step); audited",
	"/nopacs.v1.SearchService/SaveSearch":                 "a person's own saved query, audited; not configuration",
	"/nopacs.v1.SearchService/DeleteSavedSearch":          "a person's own saved query, audited; not configuration",
	"/nopacs.v1.TopicService/AddTopics":                   "a change of the catalog's metadata (topics_changed); not configuration",
	"/nopacs.v1.TopicService/RemoveTopics":                "a change of the catalog's metadata (topics_changed); not configuration",
	"/nopacs.v1.TopicService/ChangeTopicsBySearch":        "a job (job_step) changing the catalog's metadata (topics_changed); not configuration",
	"/nopacs.v1.SenderService/TestSender":                 "a test, changing nothing",
	"/nopacs.v1.StorageService/TestStorage":               "a test, changing nothing",
	"/nopacs.v1.TransferService/CreateTransfer":           "a job (job_step)",
	"/nopacs.v1.WebhookService/PauseWebhook":              "a control of delivery (webhook_health)",
	"/nopacs.v1.WebhookService/ResumeWebhook":             "a control of delivery (webhook_health)",
	"/nopacs.v1.WebhookService/SkipWebhookEvent":          "a control of delivery",
	"/nopacs.v1.WebhookService/TestWebhook":               "a test, changing nothing",
	"/nopacs.v1.WorklistService/CreateStep":               "an order of the worklist (worklist_step_created)",
	"/nopacs.v1.WorklistService/UpdateStep":               "an order of the worklist (worklist_step_updated)",
	"/nopacs.v1.WorklistService/CancelStep":               "an order of the worklist (worklist_step_canceled)",
	"/nopacs.v1.PreparedService/CreatePreparedPatient":    "a label set aside, written with its audit entry; its studies tell of it (study_prepared)",
	"/nopacs.v1.PreparedService/CreatePreparedStudy":      "a study prepared before its files arrive (study_prepared)",
	"/nopacs.v1.PreparedService/UpdatePreparedPatient":    "a prepared patient (prepared_changed)",
	"/nopacs.v1.PreparedService/UpdatePreparedStudy":      "a prepared study (prepared_changed)",
	"/nopacs.v1.PreparedService/RemovePreparedPatient":    "a prepared patient (prepared_removed)",
	"/nopacs.v1.PreparedService/RemovePreparedStudy":      "a prepared study (prepared_removed)",
}

// contractChanges returns every method of the contract that may change
// something: every method not marked NO_SIDE_EFFECTS.
func contractChanges(t *testing.T) []string {
	t.Helper()
	var out []string
	protoregistry.GlobalFiles.RangeFilesByPackage("nopacs.v1", func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			sd := fd.Services().Get(i)
			for j := range sd.Methods().Len() {
				md := sd.Methods().Get(j)
				opts, _ := md.Options().(*descriptorpb.MethodOptions)
				if opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
					continue
				}
				out = append(out, "/"+string(sd.FullName())+"/"+string(md.Name()))
			}
		}
		return true
	})
	if len(out) == 0 {
		t.Fatal("the contract's descriptors are not registered")
	}
	return out
}

// TestEveryChangeOfConfigurationIsTold guards the installation's feed
// against a change it does not tell: every method of the contract that may
// change something is a change of configuration whose store writes a
// config_changed event with its audit entry (tenant.ConfigEvent, checked
// here on an entry of that method), a change of the master told by the
// master's own change, or listed with why it is neither. A method added to
// the contract fails this test until it is placed.
func TestEveryChangeOfConfigurationIsTold(t *testing.T) {
	t.Parallel()
	config := map[string]bool{}
	for _, m := range tenant.ConfigMethods() {
		config[m] = true
	}
	changes := map[string]bool{}
	for _, proc := range contractChanges(t) {
		changes[proc] = true
	}
	for _, list := range []map[string]bool{config, keysOf(toldByMaster), keysOf(notConfiguration)} {
		for proc := range list {
			if !changes[proc] {
				t.Errorf("%s is placed, but is no method of the contract that changes anything", proc)
			}
		}
	}
	for _, proc := range contractChanges(t) {
		_, inMaster := toldByMaster[proc]
		_, other := notConfiguration[proc]
		placed := 0
		for _, p := range []bool{config[proc], inMaster, other} {
			if p {
				placed++
			}
		}
		if placed != 1 {
			t.Errorf("%s is placed %d times: a change of configuration (tenant.ConfigMethods), a change of the master, or neither with a reason", proc, placed)
			continue
		}
		if !config[proc] {
			continue
		}
		entry := masterEntry(proc)
		e, ok, err := tenant.ConfigEvent(entry)
		if err != nil || !ok {
			t.Errorf("%s: no config_changed event for its audit entry (%v)", proc, err)
			continue
		}
		p, _ := tenant.DecodeEvent(e.Type(), e.Payload())
		c, isConfig := p.(*tenant.ConfigChanged)
		if !isConfig || c.Name != entry.Object || c.AuditEntry != entry.ID || c.Actor != entry.KeyID {
			t.Errorf("%s: the event %s names %+v, want the object, the entry and the acting key", proc, e.Payload(), p)
		}
		if strings.Contains(e.Payload(), "secret-value") {
			t.Errorf("%s: the event carries a detail's value", proc)
		}
		entry.Outcome = master.OutcomeRefused
		if _, ok, _ := tenant.ConfigEvent(entry); ok {
			t.Errorf("%s: a refused change made an event", proc)
		}
	}
	for m := range config {
		if !strings.HasPrefix(m, "/nopacs.v1.") {
			t.Errorf("tenant.ConfigMethods names %s, which is no procedure", m)
		}
	}
	for proc := range notConfiguration {
		if config[proc] {
			t.Errorf("%s is both a change of configuration and not one", proc)
		}
	}
}

// keysOf returns the keys of m as a set.
func keysOf[V any](m map[string]V) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

// masterEntry is an audit entry of a change of proc by a key, with an
// update_mask and a secret's detail.
func masterEntry(proc string) master.AuditEntry {
	return master.AuditEntry{ID: "entry-1", Time: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC), KeyID: "actor1",
		Method: proc, Object: "thing", Outcome: master.OutcomeDone,
		Details: map[string]string{"update_mask": "port,tls.cert_file", "password": "secret-value"}}
}

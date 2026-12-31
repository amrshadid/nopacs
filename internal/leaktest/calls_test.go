// SPDX-License-Identifier: Apache-2.0

package leaktest

import (
	"encoding/base64"
	"fmt"
	"time"
)

// apiCall is one request of the API as the Connect JSON protocol carries it.
type apiCall struct {
	// method is the API method's name, such as "GetSeries".
	method string
	// variant says which of a method's requests this is; empty for the
	// first.
	variant string
	// body is the request as JSON.
	body string
	// last runs the call after the others of its key: a call that could
	// change what the others read.
	last bool
	// archived marks a call whose successful answer is the archived,
	// de-identified bytes themselves, which are not a surface: the long
	// base64 values of its answer are left out of the search.
	archived bool
}

// label names the call.
func (c apiCall) label() string {
	if c.variant == "" {
		return c.method
	}
	return c.method + "/" + c.variant
}

// jsonOf quotes a Go string as a JSON string.
func q(s string) string { return fmt.Sprintf("%q", s) }

// apiCalls returns the requests the keys make: at least one of every
// method of the API, with the real names of the world's tenants, series and
// files, and, for a method that may be refused or fail in more than one way,
// one request for each. A request that would change what the archive holds
// names something that is not there, or asks to validate only, or is one a
// masked key is refused: the point is what each answers, and what the
// server writes about each.
func apiCalls(w *world) []apiCall {
	t, s, d, r := q(w.tenant), w.deid, w.deid, w.raw
	basic := `{"bases":["annex-e/basic:2026d"]}`
	own := base64.StdEncoding.EncodeToString(w.own)
	file := `{"name":"own.dcm","content":"` + own + `"}`
	byDoc := `{"document":` + basic + `}`
	byStored := `{"version":{"name":"research","version":1}}`
	label := func(x seriesRef) string {
		return fmt.Sprintf(`"patientLabel":%s,"studyLabel":%s,"seriesLabel":%s`, q(x.patient), q(x.study), q(x.series))
	}
	inst := func(x seriesRef) string { return label(x) + `,"instanceId":` + q(x.instanceID) }
	const ulid = `"01jd0000000000000000000000"`
	now := time.Now().UTC().Format(time.RFC3339)
	tn := `"tenant":` + t
	c := []apiCall{
		{method: "CreateKey", body: `{"holder":"made by an agent","masked":true,"neverExpire":true}`},
		{method: "CreateKey", variant: "not-masked", body: `{"holder":"made by an agent"}`},
		{method: "GetKey", body: `{"id":` + q(w.victim.id) + `}`},
		{method: "GetKey", variant: "not-masked", body: `{"id":` + q(w.plainVictim.id) + `}`},
		{method: "GetKey", variant: "no-such-key", body: `{"id":"nosuchkey000"}`},
		{method: "ListKeys", body: `{}`},
		{method: "ListProfileBases", body: `{}`},
		{method: "SetGrant", body: `{"keyId":` + q(w.victim.id) + `,"scope":{"installation":{}},"role":"ROLE_READER"}`},
		{method: "ListGrants", body: `{"scope":{"installation":{}}}`},
		{method: "ListGrants", variant: "by-key", body: `{"keyId":` + q(w.victim.id) + `}`},
		{method: "UnsetGrant", body: `{"keyId":` + q(w.victim.id) + `,"scope":{"tenant":"lab1"}}`},
		{method: "WhoAmI", body: `{}`},
		{method: "RotateKey", body: `{"id":` + q(w.victim.id) + `}`},
		{method: "RotateKey", variant: "not-masked", body: `{"id":` + q(w.plainVictim.id) + `}`},
		{method: "ExtendKey", body: `{"id":` + q(w.victim.id) + `,"expireTime":"2099-01-01T00:00:00Z"}`},
		{method: "SetKeyRules", body: `{"id":` + q(w.victim.id) + `,"networks":["127.0.0.0/8"]}`},
		{method: "ReinstateKeys", body: `{"keyIds":[` + q(w.victim.id) + `]}`},
		{method: "RequestKey", body: `{"tenant":` + t + `,"role":"ROLE_READER","holder":"an asker","justification":"reading the lab's studies","hash":"` + base64.StdEncoding.EncodeToString(make([]byte, 32)) + `"}`},
		{method: "KeyRequestStatus", body: `{}`},
		{method: "ListKeyRequests", body: `{}`},
		{method: "ListKeyRequests", variant: "tenant", body: `{` + tn + `}`},
		{method: "ApproveKeyRequest", body: `{"id":"nosuchkey000","code":"BBBB-BBBB"}`},
		{method: "RefuseKeyRequest", body: `{"id":"nosuchkey000","reason":"not this lab's study"}`},
		{method: "ListBlocks", body: `{}`},
		{method: "LiftBlock", body: `{"address":"203.0.113.7"}`},
		{method: "CreateTenant", body: `{"name":"lab9","databaseType":"DATABASE_TYPE_SQLITE"}`},
		{method: "GetTenant", body: `{"name":"lab1"}`},
		{method: "GetTenant", variant: "other", body: `{"name":"lab2"}`},
		{method: "GetTenant", variant: "no-such-tenant", body: `{"name":"nosuch"}`},
		{method: "ListTenants", body: `{}`},
		{method: "GetSetting", body: `{"name":"retention.max-per-pass","scope":{"tenant":"lab1"}}`},
		{method: "GetSetting", variant: "installation", body: `{"name":"receiver.header-limit","scope":{"installation":{}}}`},
		{method: "GetSetting", variant: "no-such-setting", body: `{"name":"no.such.setting","scope":{"installation":{}}}`},
		{method: "SetSetting", body: `{"setting":{"name":"retention.max-per-pass","scope":{"tenant":"lab2"},"value":"500"}}`},
		{method: "UnsetSetting", body: `{"name":"retention.max-per-pass","scope":{"tenant":"lab2"}}`},
		{method: "ListSettings", body: `{"scope":{"installation":{}}}`},
		{method: "ListSettings", variant: "tenant", body: `{"scope":{"tenant":"lab1"}}`},
		{method: "ListAuditEntries", body: `{"scope":{"installation":{}}}`},
		{method: "ListAuditEntries", variant: "tenant", body: `{"scope":{"tenant":"lab1"},"pageSize":500}`},
		{method: "ListAuditEntries", variant: "refused", body: `{"scope":{"installation":{}},"outcome":"AUDIT_OUTCOME_REFUSED"}`},
		{method: "VerifyAudit", body: `{"scope":{"installation":{}}}`},
		{method: "ListAuditCheckpoints", body: `{"scope":{"installation":{}}}`},
		{method: "ExportAudit", body: `{"scope":{"installation":{}}}`},
		{method: "ExportAudit", variant: "tenant", body: `{"scope":{"tenant":"lab1"}}`},
		{method: "GetAuditPublicKey", body: `{}`},
		{method: "ExportTenant", body: `{"tenant":"lab1"}`},
		{method: "CreateBackup", body: `{}`},
		{method: "RunBackup", body: `{}`},
		{method: "ListBackupRuns", body: `{}`},
		{method: "GetBackupBucket", body: `{}`},
		{method: "SetBackupBucket", body: `{"bucket":{"endpoint":"https://s3.example.org","region":"r","bucket":"copies","accessKeyId":"AKIAEXAMPLE","secretAccessKey":"not-a-real-one"}}`},
		{method: "DeleteBackupBucket", body: `{}`},
		{method: "ReclaimTenant", body: `{"name":"lab1"}`},

		{method: "CreateStorage", body: `{` + tn + `,"storage":{"name":"extra","directory":{"root":"fast","path":"extra"}}}`},
		{method: "GetStorage", body: `{` + tn + `,"name":"main"}`},
		{method: "GetStorage", variant: "raw", body: `{` + tn + `,"name":"raw"}`},
		{method: "ListStorages", body: `{` + tn + `}`},
		{method: "UpdateStorage", body: `{` + tn + `,"storage":{"name":"spare","capacityBytes":"1000000"},"updateMask":"capacityBytes"}`},
		{method: "TestStorage", body: `{` + tn + `,"name":"main"}`},
		{method: "CreateReceiver", body: `{` + tn + `,"receiver":{"name":"extra","enabled":true,"storage":"main","dimse":{"port":11999,"aeTitle":"EXTRA"}}}`},
		{method: "GetReceiver", body: `{` + tn + `,"name":"ser-deid"}`},
		{method: "GetReceiver", variant: "raw", body: `{` + tn + `,"name":"ser-raw"}`},
		{method: "GetReceiver", variant: "stow", body: `{` + tn + `,"name":"web-deid"}`},
		{method: "ListReceivers", body: `{` + tn + `}`},
		{method: "UpdateReceiver", body: `{` + tn + `,"receiver":{"name":"ser-deid","enabled":true},"updateMask":"enabled"}`},
		// A masked key is refused a defacing choice; the refusal names
		// the receiver and the mode, never a file's identifier.
		{method: "UpdateReceiver", variant: "deface", body: `{` + tn + `,"receiver":{"name":"ser-deid","deface":"DEFACE_MODE_OFF"},"updateMask":"deface"}`, last: true},
		{method: "DeleteReceiver", body: `{` + tn + `,"name":"no-such-receiver"}`},
		{method: "TryReceiverProfile", body: `{` + tn + `,"receiver":"ser-deid","profile":"research","profileVersion":1}`},
		{method: "ListReceptions", body: `{` + tn + `}`},
		{method: "ListReceptions", variant: "by-state", body: `{` + tn + `,"steps":["RECEPTION_STEP_DONE","RECEPTION_STEP_FAILED"]}`},
		{method: "GetReception", variant: "no-such-reception", body: `{` + tn + `,"id":"r1"}`},
		{method: "GetSeriesMetadata", body: `{` + tn + `,` + label(d) + `}`},
		{method: "GetSeriesMetadata", variant: "raw", body: `{` + tn + `,` + label(r) + `}`},
		{method: "GetInstanceMetadata", body: `{` + tn + `,` + inst(d) + `}`},
		{method: "GetInstanceMetadata", variant: "raw", body: `{` + tn + `,` + inst(r) + `}`},
		{method: "ReadFiles", body: `{` + tn + `,` + label(d) + `}`, archived: true},
		{method: "ReadFiles", variant: "raw", body: `{` + tn + `,` + label(r) + `}`},
		{method: "ListPatients", body: `{` + tn + `}`},
		{method: "GetPatient", body: `{` + tn + `,"patientLabel":` + q(d.patient) + `}`},
		{method: "GetPatient", variant: "raw", body: `{` + tn + `,"patientLabel":` + q(r.patient) + `}`},
		{method: "GetPatient", variant: "not-found", body: `{` + tn + `,"patientLabel":"pat-nosuchsubject"}`},
		{method: "ListStudies", body: `{` + tn + `}`},
		{method: "BatchGetPatients", body: `{` + tn + `,"ids":[` + q(d.patientID) + `,` + q(r.patientID) + `]}`},
		{method: "BatchGetStudies", body: `{` + tn + `,"ids":[` + q(d.studyID) + `,` + q(r.studyID) + `]}`},
		{method: "GetStudy", body: `{` + tn + `,"patientLabel":` + q(d.patient) + `,"studyLabel":` + q(d.study) + `}`},
		{method: "GetStudyIngest", body: `{` + tn + `,"patientLabel":` + q(d.patient) + `,"studyLabel":` + q(d.study) + `}`},
		{method: "GetStudyIngest", variant: "raw", body: `{` + tn + `,"patientLabel":` + q(r.patient) + `,"studyLabel":` + q(r.study) + `}`},
		{method: "GetStudy", variant: "raw", body: `{` + tn + `,"patientLabel":` + q(r.patient) + `,"studyLabel":` + q(r.study) + `}`},
		{method: "ListSeries", body: `{` + tn + `}`},
		{method: "GetSeries", body: `{` + tn + `,` + label(d) + `}`},
		{method: "GetSeries", variant: "raw", body: `{` + tn + `,` + label(r) + `}`},
		{method: "ListQuarantinedFiles", body: `{` + tn + `}`},
		{method: "GetQuarantinedFile", variant: "no-such-file", body: `{` + tn + `,"id":"q1"}`},
		{method: "GetStatus", body: `{"scope":{"tenant":"lab1"}}`},
		{method: "GetStatus", variant: "installation", body: `{"scope":{"installation":{}}}`},
		{method: "CreateSender", body: `{` + tn + `,"sender":{"name":"pacs2","enabled":true,"dimse":{"host":"127.0.0.1","port":1,"calledAeTitle":"PACS","callingAeTitle":"NOPACS"}}}`},
		{method: "GetSender", body: `{` + tn + `,"name":"pacs"}`},
		{method: "ListSenders", body: `{` + tn + `}`},
		{method: "UpdateSender", body: `{` + tn + `,"sender":{"name":"pacs","enabled":true},"updateMask":"enabled"}`},
		{method: "DeleteSender", body: `{` + tn + `,"name":"no-such-sender"}`},
		{method: "TestSender", body: `{` + tn + `,"name":"pacs"}`},
		{method: "CreateWebhook", body: `{` + tn + `,"name":"hook","url":"https://127.0.0.1:1/in","eventTypes":["EVENT_TYPE_STUDY_SETTLED"]}`},
		{method: "GetWebhook", body: `{` + tn + `,"name":"hook"}`},
		{method: "ListWebhooks", body: `{` + tn + `}`},
		{method: "UpdateWebhook", body: `{` + tn + `,"webhook":{"name":"hook","eventTypes":[]},"updateMask":"eventTypes"}`},
		{method: "DeleteWebhook", body: `{` + tn + `,"name":"no-such-webhook"}`},
		{method: "RotateWebhookSecret", body: `{` + tn + `,"name":"hook"}`},
		{method: "PauseWebhook", body: `{` + tn + `,"name":"hook"}`},
		{method: "ResumeWebhook", body: `{` + tn + `,"name":"hook","fromNow":true}`},
		{method: "SkipWebhookEvent", body: `{` + tn + `,"name":"hook","cursor":"c"}`},
		{method: "TestWebhook", body: `{` + tn + `,"name":"hook"}`},
		{method: "ListWebhookDeliveries", body: `{` + tn + `,"name":"hook"}`},
		{method: "MakeLinks", body: `{` + tn + `,` + label(d) + `}`},
		{method: "MakeLinks", variant: "raw", body: `{` + tn + `,` + label(r) + `}`},
		{method: "MakeLinks", variant: "instance", body: `{` + tn + `,` + inst(d) + `}`},
		{method: "PlanPackage", body: `{` + tn + `,"references":[` + q(d.patient+"/"+d.study+"/"+d.series) + `]}`},
		{method: "PlanPackage", variant: "raw", body: `{` + tn + `,"references":[` + q(r.patient+"/"+r.study+"/"+r.series) + `]}`},
		{method: "CreatePackage", body: `{` + tn + `,"references":[` + q(d.patient+"/"+d.study+"/"+d.series) + `]}`},
		{method: "CreatePackage", variant: "raw", body: `{` + tn + `,"references":[` + q(r.patient+"/"+r.study+"/"+r.series) + `]}`},
		{method: "GetPackage", body: `{` + tn + `,"id":"nosuchpackage"}`},
		{method: "ListPackages", body: `{` + tn + `}`},
		{method: "RevokePackage", body: `{` + tn + `,"id":"nosuchpackage"}`, last: true},
		{method: "PlanPackage", variant: "dataset", body: `{` + tn + `,"dataset":` + q(w.dataset) + `,"layout":"PACKAGE_LAYOUT_BAGIT"}`},
		{method: "CreatePackage", variant: "dataset", body: `{` + tn + `,"dataset":` + q(w.dataset) + `,"layout":"PACKAGE_LAYOUT_BAGIT"}`},
		{method: "CreateDataset", body: `{` + tn + `,"uids":[` + q(d.seriesUID) + `]}`},
		{method: "CreateDataset", variant: "raw", body: `{` + tn + `,"uids":[` + q(r.seriesUID) + `],"description":"x"}`},
		{method: "CreateDataset", variant: "search", body: `{` + tn + `,"search":"PatientName = \"nobody\""}`},
		{method: "GetDataset", body: `{` + tn + `,"id":` + q(w.dataset) + `}`},
		{method: "ListDatasets", body: `{` + tn + `}`},
		{method: "ListDatasetMembers", body: `{` + tn + `,"id":` + q(w.dataset) + `}`},
		{method: "ResolveDataset", body: `{` + tn + `,"id":` + q(w.dataset) + `}`},
		{method: "DeleteDataset", body: `{` + tn + `,"id":"nosuchdataset"}`},
		{method: "CreateStudyLink", body: `{` + tn + `,"study":` + q(d.patient+"/"+d.study) + `}`},
		{method: "CreateStudyLink", variant: "raw", body: `{` + tn + `,"study":` + q(r.patient+"/"+r.study) + `}`},
		{method: "CreateStudyLink", variant: "no-such-uid", body: `{` + tn + `,"studyUid":"1.2.3"}`},
		{method: "GetStudyLink", body: `{` + tn + `,"id":"nosuchlink"}`},
		{method: "ListStudyLinks", body: `{` + tn + `,"includeEnded":true}`},
		{method: "ListStudyLinks", variant: "raw", body: `{` + tn + `,"study":` + q(r.patient+"/"+r.study) + `}`},
		{method: "RevokeStudyLink", body: `{` + tn + `,"id":"nosuchlink"}`, last: true},
		{method: "ListSettingDefinitions", body: `{"scope":{"tenant":"lab1"}}`},
		{method: "ListSettingDefinitions", variant: "installation", body: `{"scope":{"installation":{}}}`},
		{method: "DecideQuarantinedFiles", body: `{` + tn + `,"filter":{},"decision":"QUARANTINE_DECISION_REJECT","reason":"x","validateOnly":true}`},
		{method: "CreateNode", body: `{` + tn + `,"node":{"name":"peer","dimse":{"host":"127.0.0.1","port":1,"calledAeTitle":"PACS"}}}`},
		{method: "GetNode", body: `{` + tn + `,"name":"peer"}`},
		{method: "ListNodes", body: `{` + tn + `}`},
		{method: "UpdateNode", body: `{` + tn + `,"node":{"name":"peer","maxAssociations":2},"updateMask":"maxAssociations"}`},
		{method: "DeleteNode", body: `{` + tn + `,"name":"no-such-node"}`},
		{method: "EchoNode", body: `{` + tn + `,"name":"peer"}`},
		{method: "Query", body: `{` + tn + `,"node":"peer","condition":"PatientName = X"}`},
		{method: "Retrieve", body: `{` + tn + `,"node":"peer","studyInstanceUids":["1.2.3"],"reason":"x"}`},
		{method: "CreateStep", body: `{` + tn + `,"attributes":"{}"}`},
		{method: "UpdateStep", body: `{` + tn + `,"id":` + ulid + `,"attributes":"{}"}`},
		{method: "CancelStep", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "GetStep", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "ListSteps", body: `{` + tn + `}`},
		{method: "CreatePreparedPatient", body: `{` + tn + `,"label":"leak-pat"}`},
		{method: "CreatePreparedStudy", body: `{` + tn + `,"patientLabel":"leak-pat","studyLabel":"leak-stu"}`},
		{method: "CreatePreparedStudy", variant: "given", body: `{` + tn + `,"patientLabel":"leak-pat","studyLabel":"leak-stu-2","studyInstanceUid":` + q(seedStudyUID) + `}`},
		{method: "CreatePreparedStudy", variant: "not-a-uid", body: `{` + tn + `,"patientLabel":"leak-pat","studyLabel":"leak-stu-3","studyInstanceUid":` + q(seedStudyUID+"x") + `}`},
		{method: "GetPreparedPatient", body: `{` + tn + `,"id":"pat_aaaaaaaaaaaaaaaa"}`},
		{method: "GetPreparedStudy", body: `{` + tn + `,"id":"stu_aaaaaaaaaaaaaaaa"}`},
		{method: "ListPreparedPatients", body: `{` + tn + `}`},
		{method: "ListPreparedStudies", body: `{` + tn + `,"patientLabel":"leak-pat"}`},
		{method: "UpdatePreparedPatient", body: `{` + tn + `,"id":"pat_aaaaaaaaaaaaaaaa","label":"leak-pat-2","etag":"x","updateMask":"label"}`},
		{method: "UpdatePreparedStudy", body: `{` + tn + `,"id":"stu_aaaaaaaaaaaaaaaa","studyLabel":"leak-stu-2","etag":"x","updateMask":"studyLabel"}`},
		{method: "RemovePreparedPatient", body: `{` + tn + `,"id":"pat_aaaaaaaaaaaaaaaa","reason":"x"}`},
		{method: "RemovePreparedStudy", body: `{` + tn + `,"id":"stu_aaaaaaaaaaaaaaaa","reason":"x"}`},
		{method: "GetJobReport", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "CreateJob", variant: "send", body: `{` + tn + `,"send":{"sender":"pacs","patientLabel":` + q(d.patient) + `}}`},
		{method: "CreateJob", variant: "deid-dry-run", body: `{` + tn + `,"deid":{"mode":"DEID_JOB_MODE_DRY_RUN","profile":"research","profileVersion":1}}`},
		{method: "CreateJob", variant: "scrub", body: `{` + tn + `,"scrub":{"storage":"main"}}`},
		{method: "GetJob", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "ListJobs", body: `{` + tn + `}`},
		{method: "CancelJob", variant: "no-such-job", body: `{` + tn + `,"id":"j1"}`},
		{method: "PauseJob", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "ResumeJob", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "RetryJob", variant: "no-such-job", body: `{` + tn + `,"id":"j1"}`},
		{method: "ListImportFiles", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "ListImportUnits", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "ListJobFailures", body: `{` + tn + `,"id":` + q(w.jobID) + `}`},
		{method: "Watch", body: `{"scope":{"tenant":"lab1"}}`},
		{method: "Watch", variant: "installation", body: `{"scope":{"installation":{}},"resume":true}`},
		{method: "CreateProfileVersion", body: `{` + tn + `,"name":"research","document":` + w.profile + `}`},
		{method: "CreateProfileVersion", variant: "no-lists", body: `{` + tn + `,"name":"agent-profile","document":` + basic + `}`},
		{method: "GetProfileVersion", body: `{` + tn + `,"name":"research"}`},
		{method: "GetProfileVersion", variant: "version-1", body: `{` + tn + `,"name":"research","version":1}`},
		{method: "ListProfiles", body: `{` + tn + `}`},
		{method: "ListProfileVersions", body: `{` + tn + `,"name":"research"}`},
		{method: "ValidateProfile", body: `{` + tn + `,"document":` + basic + `}`},
		{method: "ValidateProfile", variant: "lists", body: `{` + tn + `,"document":` + w.profile + `}`},
		{method: "TryProfile", body: `{` + tn + `,"profile":` + byDoc + `,"files":[` + file + `]}`},
		{method: "TryProfile", variant: "show-values", body: `{` + tn + `,"profile":` + byDoc + `,"files":[` + file + `],"showValues":true}`},
		{method: "TryProfile", variant: "stored", body: `{` + tn + `,"profile":` + byStored + `,"files":[` + file + `]}`},
		{method: "TryProfile", variant: "lists-document", body: `{` + tn + `,"profile":{"document":` + w.profile + `},"files":[` + file + `]}`},
		{method: "TryProfile", variant: "held-record", body: `{` + tn + `,"profile":` + byDoc + `,"quarantineRecords":[` + q(w.quarantined[0]) + `]}`},
		{method: "ExplainProfile", body: `{` + tn + `,"profile":` + byDoc + `,"file":` + file + `}`},
		{method: "ExplainProfile", variant: "stored", body: `{` + tn + `,"profile":` + byStored + `,"file":` + file + `}`},
		{method: "ExplainProfile", variant: "held-record", body: `{` + tn + `,"profile":` + byDoc + `,"quarantineRecord":` + q(w.quarantined[0]) + `}`},
		{method: "DiffProfileVersions", body: `{` + tn + `,"name":"research","fromVersion":1,"toVersion":1}`},
		{method: "DescribeProfile", body: `{` + tn + `,"profile":` + byDoc + `}`},
		{method: "DescribeProfile", variant: "stored", body: `{` + tn + `,"profile":` + byStored + `}`},
		{method: "Code", body: `{` + tn + `,"value":` + q(seedIDForCode) + `}`},
		{method: "ImportLookupCodes", body: `{` + tn + `,"table":"agent-table","entries":[{"value":"alpha","code":"A"}]}`},
		{method: "ListLookupTables", body: `{` + tn + `}`},
		{method: "CreatePixelTemplates", body: `{` + tn + `,"templates":[{"manufacturer":"Agent Co","model":"A1","rows":64,"columns":64,"rectangles":[{"x":0,"y":0,"width":64,"height":8}]}]}`},
		{method: "ListPixelTemplates", body: `{` + tn + `}`},
		{method: "GetCoverage", body: `{` + tn + `}`},
		{method: "RefreshCoverage", body: `{` + tn + `}`},
		{method: "UpdatePixelTemplate", body: `{` + tn + `,"template":{"manufacturer":"Agent Co","model":"A1","rows":64,"columns":64,"rectangles":[{"x":0,"y":0,"width":64,"height":16}]}}`},
		{method: "DeletePixelTemplate", body: `{` + tn + `,"manufacturer":"Agent Co","model":"A1","rows":64,"columns":64}`},
		{method: "Delete", body: `{` + tn + `,"target":{"patientLabel":` + q(s.patient) + `},"reason":"x","validateOnly":true}`},
		{method: "DeleteBatch", body: `{` + tn + `,"targets":[{"patientLabel":` + q(s.patient) + `}],"reason":"x","validateOnly":true}`},
		{method: "ListDeleteBatchTargets", body: `{` + tn + `,"jobId":` + q(w.jobID) + `}`},
		{method: "Relabel", body: `{` + tn + `,"target":{"patientLabel":"pat-nosuchsubject"},"toLabel":"pat-other","reason":"x"}`},
		{method: "Replace", body: `{` + tn + `,"quarantinedFile":` + q(w.quarantined[0]) + `,"reason":"x"}`, last: true},
		{method: "Edit", body: `{` + tn + `,"target":{"patientLabel":` + q(s.patient) + `},"changes":[{"attribute":"SeriesDescription","value":"x"}],"reason":"x","validateOnly":true}`},
		{method: "Move", body: `{` + tn + `,"patientLabel":` + q(s.patient) + `,"studyLabel":` + q(s.study) + `,"toPatientLabel":"pat-nosuchsubject","reason":"x","validateOnly":true}`},
		{method: "Merge", body: `{` + tn + `,"patientLabel":` + q(s.patient) + `,"intoPatientLabel":"pat-nosuchsubject","reason":"x","validateOnly":true}`},
		{method: "ListCorrections", body: `{` + tn + `}`},
		{method: "GetCorrection", variant: "no-such-correction", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "UndoCorrection", body: `{` + tn + `,"id":` + ulid + `,"reason":"x"}`},
		{method: "ListRejections", body: `{` + tn + `}`},
		{method: "GetRejection", variant: "no-such-rejection", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "UndoRejection", body: `{` + tn + `,"id":` + ulid + `,"reason":"x"}`},
		{method: "PurgeCorrection", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "AllowArrivals", body: `{` + tn + `,"id":` + ulid + `,"reason":"x","value":{"kind":"HELD_VALUE_KIND_PATIENT","value":"pat-nosuchsubject"}}`},
		{method: "ListScrubFindings", body: `{` + tn + `}`},
		{method: "ResolveInstances", body: `{` + tn + `,"members":[{"instanceId":` + q(d.instanceID) + `,"revision":1}]}`},
		{method: "ListReplicas", body: `{` + tn + `}`},
		{method: "AttachReplica", body: `{` + tn + `,"replica":"spare","primary":"main"}`},
		{method: "DetachReplica", body: `{` + tn + `,"replica":"spare"}`},
		{method: "Repair", body: `{` + tn + `,"storage":"main","all":true}`},
		{method: "SwitchStorage", body: `{` + tn + `,"primary":"main","replica":"spare","validateOnly":true}`},
		{method: "BackfillReplica", body: `{` + tn + `,"replica":"spare"}`},
		{method: "Recall", body: `{` + tn + `,"patientLabel":` + q(d.patient) + `}`},
		{method: "VerifySample", body: `{` + tn + `,"storage":"main","count":1}`},
		{method: "CreateRetentionRule", body: `{` + tn + `,"rule":{"name":"agent-rule","keepAtLeast":{"years":1}}}`},
		{method: "GetRetentionRule", body: `{` + tn + `,"name":"agent-rule"}`},
		{method: "ListRetentionRules", body: `{` + tn + `}`},
		{method: "UpdateRetentionRule", body: `{` + tn + `,"rule":{"name":"agent-rule"},"updateMask":"action"}`},
		{method: "DeleteRetentionRule", body: `{` + tn + `,"name":"agent-rule"}`},
		{method: "ListDueStudies", body: `{` + tn + `}`},
		{method: "Dispose", body: `{` + tn + `,"rule":"agent-rule","reason":"x","validateOnly":true}`},
		{method: "ConfirmClock", body: `{"scope":{"tenant":"lab1"},"observedTime":"` + now + `","reason":"x"}`},
		{method: "GetHold", variant: "no-such-hold", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "ListHolds", body: `{` + tn + `}`},
		{method: "PlaceHold", body: `{` + tn + `,"target":{"patientLabel":` + q(s.patient) + `},"reason":"x"}`},
		{method: "ReleaseHold", body: `{` + tn + `,"id":` + ulid + `,"reason":"x"}`},
		{method: "CreateTransfer", body: `{` + tn + `,"patientLabel":` + q(s.patient) + `,"targetTenant":"lab2","reason":"x","validateOnly":true}`},
		{method: "GetTransfer", body: `{` + tn + `,"id":` + ulid + `}`},
		{method: "ListTransfers", body: `{` + tn + `}`},
		{method: "GetTransferProvenance", body: `{` + tn + `,"sopInstanceUids":["1.2.3"]}`},
		{method: "Search", body: `{` + tn + `,"query":"Modality present","count":true}`},
		{method: "Search", variant: "studies", body: `{` + tn + `,"level":"SEARCH_LEVEL_STUDY","query":"has series (Modality present)","facet":"Modality"}`},
		{method: "ListSearchAttributes", body: `{` + tn + `}`},
		{method: "BackfillAttribute", body: `{` + tn + `,"attribute":"Modality"}`},
		{method: "AddSearchAttribute", body: `{` + tn + `,"attribute":"ContrastBolusAgent"}`, last: true},
		{method: "RemoveSearchAttribute", body: `{` + tn + `,"attribute":"ContrastBolusAgent"}`, last: true},
		{method: "SaveSearch", body: `{` + tn + `,"name":"agent-search","query":"Modality present","order":[{"field":"SeriesNumber"}]}`},
		{method: "GetSavedSearch", body: `{` + tn + `,"name":"agent-search"}`},
		{method: "ListSavedSearches", body: `{` + tn + `}`},
		{method: "Search", variant: "saved", body: `{` + tn + `,"savedSearch":"agent-search","count":true}`},
		{method: "DeleteSavedSearch", body: `{` + tn + `,"name":"agent-search"}`, last: true},
		{method: "AddTopics", body: `{` + tn + `,"target":{"patientLabel":"pat-nosuchsubject"},"topics":["agent-topic"]}`},
		{method: "AddTopics", variant: "invalid", body: `{` + tn + `,"target":{"patientLabel":"pat-nosuchsubject"},"topics":["Real^Name"]}`},
		{method: "RemoveTopics", body: `{` + tn + `,"target":{"patientLabel":"pat-nosuchsubject"},"topics":["agent-topic"]}`},
		{method: "ChangeTopicsBySearch", variant: "preview", body: `{` + tn + `,"level":"TOPIC_LEVEL_SERIES","query":"Modality present","add":["agent-topic"],"validateOnly":true}`},
		{method: "ChangeTopicsBySearch", body: `{` + tn + `,"level":"TOPIC_LEVEL_STUDY","remove":["agent-topic"]}`},
		{method: "GetTopics", body: `{` + tn + `,"target":{` + label(d) + `}}`},
		{method: "GetTopics", variant: "raw", body: `{` + tn + `,"target":{` + label(r) + `}}`},
		{method: "ListTopicNames", body: `{` + tn + `}`},
		{method: "CreateRuleSet", body: `{` + tn + `,"receiver":"no-such-receiver","ruleSet":{}}`},
		{method: "GetRuleSet", body: `{` + tn + `,"receiver":"ser-deid"}`},
		{method: "ListRuleSets", body: `{` + tn + `,"receiver":"ser-deid"}`},
		{method: "ActivateRuleSet", body: `{` + tn + `,"receiver":"no-such-receiver","version":1}`},
		{method: "TestNaming", body: `{` + tn + `,"receiver":"ser-raw","samples":[{"values":{"PatientID":` + q(seedIDForCode) + `,"PatientName":"x"}}]}`},
		{method: "TestNaming", variant: "show-values", body: `{` + tn + `,"receiver":"ser-raw","showValues":true,"naming":{"patient":"p-{subject}","study":"stu-{#StudyInstanceUID}","series":"ser-{#SeriesInstanceUID}",` +
			`"extractors":[{"attribute":"PatientID","pattern":"(?P<subject>.+)"}]},"samples":[{"values":{"PatientID":` + q(seedIDForCode) + `}}]}`},
		{method: "TestNaming", variant: "deidentifying-receiver", body: `{` + tn + `,"receiver":"ser-deid","naming":{"patient":"p-{PatientID}","study":"stu-{#StudyInstanceUID}","series":"ser-{#SeriesInstanceUID}"},` +
			`"samples":[{"values":{"PatientID":` + q(seedIDForCode) + `}}]}`},
		{method: "ListNamingPresets", body: `{` + tn + `}`},
		{method: "RestoreTenant", variant: "name-in-use", body: `{"name":"lab1","validateOnly":true}`},
		{method: "RestoreTenant", variant: "never-removed", body: `{"name":"never-removed","validateOnly":true}`},
		{method: "ExplainRoute", body: `{` + tn + `,"receiver":"ser-deid"}`},
		{method: "DryRunRoutes", body: `{` + tn + `,"receiver":"ser-deid"}`},
		{method: "GetRouteHits", body: `{` + tn + `,"receiver":"ser-deid"}`},
	}
	for i, id := range w.receptions {
		v := fmt.Sprintf("reception-%d", i)
		c = append(c,
			apiCall{method: "GetReception", variant: v, body: `{` + tn + `,"id":` + q(id) + `}`},
			apiCall{method: "RetryReception", variant: v, body: `{` + tn + `,"id":` + q(id) + `}`, last: true},
			apiCall{method: "DiscardReception", variant: v, body: `{` + tn + `,"id":` + q(id) + `,"reason":"x"}`, last: true})
	}
	for i, id := range w.quarantined {
		v := fmt.Sprintf("file-%d", i)
		c = append(c,
			apiCall{method: "GetQuarantinedFile", variant: v, body: `{` + tn + `,"id":` + q(id) + `}`},
			apiCall{method: "GetQuarantinedFile", variant: v + "-header", body: `{` + tn + `,"id":` + q(id) + `,"includeHeader":true}`},
			apiCall{method: "GetQuarantinedFile", variant: v + "-values", body: `{` + tn + `,"id":` + q(id) + `,"includeHeader":true,"showValues":true}`})
	}
	c = append(c,
		apiCall{method: "ReleaseQuarantinedFile", body: `{` + tn + `,"id":` + q(w.quarantined[0]) + `,"mode":"RELEASE_MODE_AS_IS"}`, last: true},
		apiCall{method: "RejectQuarantinedFile", body: `{` + tn + `,"id":` + q(w.quarantined[1]) + `,"reason":"x"}`, last: true},
		apiCall{method: "CancelJob", body: `{` + tn + `,"id":` + q(w.jobID) + `}`, last: true},
		apiCall{method: "RetryJob", body: `{` + tn + `,"id":` + q(w.jobID) + `}`, last: true},
		// The revoking and the removal of what the test made for them come
		// last, so every other call of the key has seen them.
		apiCall{method: "RevokeKey", body: `{"id":` + q(w.victim.id) + `}`, last: true},
		apiCall{method: "RevokeKey", variant: "not-masked", body: `{"id":` + q(w.plainVictim.id) + `}`, last: true},
		apiCall{method: "DeleteTenant", variant: "wrong-name", body: `{"name":"lab1","confirmName":"lab"}`, last: true},
		apiCall{method: "DeleteTenant", body: `{"name":"lab2","confirmName":"lab2"}`, last: true},
		apiCall{method: "DeleteStorage", body: `{` + tn + `,"name":"spare"}`, last: true},
		apiCall{method: "GetHold", variant: "placed", body: `{` + tn + `,"id":` + q(w.holdID) + `}`})
	return c
}

// seedStudyUID is the Study Instance UID of a file the receiver that
// de-identifies archived: what a caller gives with a prepared study, and
// no answer, log or entry repeats.
var seedStudyUID = func() string { _, _, _, _, _, _, _, _, uids := seedValues(1); return uids[0] }()

// seedIDForCode is the Patient ID of the first seeded file, asked of the
// forward lookup, which a masked key is refused: the value goes into the
// request, and neither the answer nor any record of the request may hold it.
var seedIDForCode = func() string { _, id, _, _, _, _, _, _, _ := seedValues(1); return id }()

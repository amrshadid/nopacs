// SPDX-License-Identifier: Apache-2.0

package auditmsg

import (
	"bufio"
	"encoding/xml"
	"flag"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/reception"
)

var update = flag.Bool("update", false, "rewrite testdata/golden.txt")

// fakeResolver answers the lookups from tables.
type fakeResolver struct {
	studies map[string]string
	holders map[string]string
}

func (f fakeResolver) StudyUID(tenant, patient, study string) (string, bool) {
	uid, ok := f.studies[tenant+"/"+patient+"/"+study]
	return uid, ok
}

func (f fakeResolver) KeyHolder(id string) (string, bool) {
	h, ok := f.holders[id]
	return h, ok
}

var testResolver = fakeResolver{
	studies: map[string]string{"lab1/pat-1/st-1": "1.2.826.0.1.3680043.8.498.1"},
	holders: map[string]string{"K1234567890a": "Dr Rivera"},
}

// at is the time every test entry carries.
var at = time.Date(2026, 12, 7, 10, 30, 15, 123000000, time.UTC)

// entry returns a done entry of a method, made with a key on a network
// address, which a mod changes.
func entry(method string, mods ...func(*v1.AuditEntry)) *v1.AuditEntry {
	e := &v1.AuditEntry{Id: "e1", Time: timestamppb.New(at), KeyId: "K1234567890a", ClientAddress: "192.0.2.10:50000",
		Method: method, Tenant: "lab1", Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE}
	for _, m := range mods {
		m(e)
	}
	return e
}

func object(o string) func(*v1.AuditEntry) { return func(e *v1.AuditEntry) { e.Object = o } }

func detail(kv ...string) func(*v1.AuditEntry) {
	return func(e *v1.AuditEntry) {
		if e.Details == nil {
			e.Details = map[string]string{}
		}
		for i := 0; i+1 < len(kv); i += 2 {
			e.Details[kv[i]] = kv[i+1]
		}
	}
}

func outcome(o v1.AuditOutcome) func(*v1.AuditEntry) { return func(e *v1.AuditEntry) { e.Outcome = o } }

func dicomCaller(ae string) func(*v1.AuditEntry) {
	return func(e *v1.AuditEntry) {
		e.KeyId = ""
		if e.Details == nil {
			e.Details = map[string]string{}
		}
		e.Details["calling_ae"] = ae
	}
}

func localUser(user string) func(*v1.AuditEntry) {
	return func(e *v1.AuditEntry) { e.KeyId, e.ClientAddress, e.LocalUserId = "", "", user }
}

// row is one mapping row of the converter: an entry, and the event it must
// become.
type row struct {
	name    string
	e       *v1.AuditEntry
	event   string
	action  string
	typeTag string
}

var refused = outcome(v1.AuditOutcome_AUDIT_OUTCOME_REFUSED)

// rows holds an entry for every row of the mapping.
var rows = []row{
	{"wado-read", entry(routeWeb, object("pat-1/st-1"), detail("resource", "studies/{study}")), "110103", "R", ""},
	{"wado-uri", entry(routeURI, object("pat-1/st-1/se-1"), detail("resource", "studies/{study}/series/{series}/instances/{instance}/rendered")), "110103", "R", ""},
	{"wado-uri-link", entry(routeLinkURI, object("pat-1/st-1/se-1"), detail("resource", "studies/{study}/series/{series}/instances/{instance}")), "110103", "R", ""},
	{"wado-frames", entry(routeWeb, object("pat-1/st-1/se-1"), detail("resource", "studies/{study}/series/{series}/instances/{instance}/frames/{frames}")), "110103", "R", ""},
	{"catalog-get-study", entry("/nopacs.v1.CatalogService/GetStudy", object("pat-1/st-1")), "110103", "R", ""},
	{"catalog-batch-get-patients", entry("/nopacs.v1.CatalogService/BatchGetPatients", detail("ids", "pat_aaaaaaaaaaaaaaaa,pat_bbbbbbbbbbbbbbbb", "count", "2")), "110112", "E", ""},
	{"catalog-batch-get-studies", entry("/nopacs.v1.CatalogService/BatchGetStudies", detail("ids", "stu_aaaaaaaaaaaaaaaa,invalid", "count", "2")), "110112", "E", ""},
	{"catalog-get-study-by-id", entry("/nopacs.v1.CatalogService/GetStudy", object("stu_aaaaaaaaaaaaaaaa"), detail("patient_label", "pat-1", "study_label", "st-1")), "110103", "R", ""},
	{"catalog-get-series-by-id", entry("/nopacs.v1.CatalogService/GetSeries", object("ser_aaaaaaaaaaaaaaaa"), detail("patient_label", "pat-1", "study_label", "st-1")), "110103", "R", ""},
	{"series-metadata-by-id", entry("/nopacs.v1.MetadataService/GetSeriesMetadata", object("ser_aaaaaaaaaaaaaaaa"), detail("patient_label", "pat-1", "study_label", "st-1", "instances", "3")), "110103", "R", ""},
	{"read-files", entry("/nopacs.v1.DataService/ReadFiles", object("pat-1/st-1/se-1")), "110103", "R", ""},
	{"download", entry(routeDownload, object("pat-1/st-1/se-1")), "110103", "R", ""},
	{"qido", entry(routeWeb, detail("resource", "studies", "keys", "PatientID,StudyDate")), "110112", "E", ""},
	{"catalog-list", entry("/nopacs.v1.CatalogService/ListStudies", detail("keys", "")), "110112", "E", ""},
	{"search", entry("/nopacs.v1.SearchService/Search"), "110112", "E", ""},
	{"cfind", entry("dimse.CFind", object("recv"), dicomCaller("SCANNER"), detail("model", "study_root", "level", "study", "keys", "00080020,0020000D")), "110112", "E", ""},
	{"cfind-repeated", entry("dimse.CFind", object("recv"), dicomCaller("SCANNER"), detail("service", "find", "keys", "00100020", "matches", "0", "repeated_reads", "119")), "110112", "E", ""},
	{"node-query", entry("/nopacs.v1.NodeService/Query", detail("node", "peer1")), "110112", "E", ""},
	{"cmove", entry("dimse.CMove", object("recv"), dicomCaller("VIEWER"), detail("destination", "peer1", "job", "j1", "instances", "4", "sent", "4",
		"studies", "pat-1/st-1,pat-1/st-2", "studies_total", "2")), "110104", "R", ""},
	{"cmove-as-called", entry("dimse.CMove", object("recv"), dicomCaller("VIEWER"), detail("destination", "peer1", "calling_as", "ARCHIVE2", "job", "j1", "instances", "4", "sent", "4")), "110104", "R", ""},
	{"cget", entry("dimse.CGet", object("recv"), dicomCaller("VIEWER"), detail("job", "j2", "instances", "2", "sent", "2")), "110104", "R", ""},
	{"send-job", entry("/nopacs.v1.JobService/CreateJob", detail("kind", "send", "sender", "peer1", "target", "pat-1/st-1")), "110102", "E", ""},
	{"create-transfer", entry("/nopacs.v1.TransferService/CreateTransfer", detail("target_tenant", "lab2")), "110102", "E", ""},
	{"reception-ended", entry(reception.AuditMethodEnded, localUser("server"), object("pat-1/st-1"),
		detail(reception.AuditDetailReception, "r1", reception.AuditDetailReceiver, "recv", reception.AuditDetailState, "done", reception.AuditDetailReceived, "10", reception.AuditDetailArchived, "8", reception.AuditDetailHeld, "1", reception.AuditDetailDuplicate, "1",
			reception.AuditDetailCallingAE, "SCANNER", reception.AuditDetailKeyIDs, "K1234567890a")), "110104", "C", ""},
	{"import-job", entry("/nopacs.v1.JobService/CreateJob", object("j3"), detail("kind", "import", "receiver", "recv")), "110107", "C", ""},
	{"node-retrieve", entry("/nopacs.v1.NodeService/Retrieve", object("j4")), "110107", "C", ""},
	{"export-tenant", entry("/nopacs.v1.BackupService/ExportTenant", object("lab1")), "110106", "R", ""},
	{"backup", entry("/nopacs.v1.BackupService/CreateBackup", object("backup")), "110106", "R", ""},
	{"scheduled-backup", entry("backup.schedule", object("backup-20260101T020000Z")), "110106", "R", ""},
	{"delete-study", entry("/nopacs.v1.CorrectionService/Delete", object("c1"), detail("target", "pat-1/st-1", "reason", "wrong study")), "110105", "D", ""},
	{"delete-series", entry("/nopacs.v1.CorrectionService/Delete", object("c2"), detail("target", "pat-1/st-1/se-1")), "110105", "D", ""},
	{"delete-patient", entry("/nopacs.v1.CorrectionService/Delete", object("c3"), detail("target", "pat-1")), "110110", "D", ""},
	{"purge", entry("/nopacs.v1.CorrectionService/PurgeCorrection", object("c4"), detail("target", "pat-1/st-1")), "110105", "D", ""},
	{"edit", entry("/nopacs.v1.CorrectionService/Edit", object("c5"), detail("target", "pat-1/st-1")), "110103", "U", ""},
	{"replace", entry("/nopacs.v1.CorrectionService/Replace", object("c6"), detail("target", "pat-1/st-1")), "110103", "U", ""},
	{"relabel-patient", entry("/nopacs.v1.CorrectionService/Relabel", object("c7"), detail("target", "pat-1")), "110110", "U", ""},
	{"merge-patient", entry("/nopacs.v1.CorrectionService/Merge", object("c8"), detail("target", "pat-1")), "110110", "U", ""},
	{"move", entry("/nopacs.v1.CorrectionService/Move", object("c9"), detail("target", "pat-1/st-1")), "110103", "U", ""},
	{"worklist-create", entry("/nopacs.v1.WorklistService/CreateStep", object("step1"), detail("modality", "CT")), "110111", "C", ""},
	{"worklist-update", entry("/nopacs.v1.WorklistService/UpdateStep", object("step1")), "110111", "U", ""},
	{"mpps-create", entry("dimse.NCreate", object("recv"), dicomCaller("MODALITY")), "110111", "C", ""},
	{"mpps-set", entry("dimse.NSet", object("recv"), dicomCaller("MODALITY")), "110111", "U", ""},
	{"key-made", entry("/nopacs.v1.AccessService/CreateKey", object("K2")), "110113", "E", "110137"},
	{"key-revoked", entry("/nopacs.v1.AccessService/RevokeKey", object("K2")), "110113", "E", "110137"},
	{"key-reinstated", entry("/nopacs.v1.AccessService/ReinstateKeys"), "110113", "E", "110137"},
	{"grant-set", entry("/nopacs.v1.AccessService/SetGrant", object("K2"), detail("old_role", "none", "new_role", "operator")), "110113", "E", "110136"},
	{"receiver-changed", entry("/nopacs.v1.ReceiverService/UpdateReceiver", object("recv")), "110113", "E", "110128"},
	{"sender-made", entry("/nopacs.v1.SenderService/CreateSender", object("peer1")), "110113", "E", "110128"},
	{"node-removed", entry("/nopacs.v1.NodeService/DeleteNode", object("peer1")), "110113", "E", "110128"},
	{"webhook-made", entry("/nopacs.v1.WebhookService/CreateWebhook", object("hook")), "110113", "E", "110128"},
	{"storage-made", entry("/nopacs.v1.StorageService/CreateStorage", object("main")), "110113", "E", "110131"},
	{"setting-set", entry("/nopacs.v1.SettingsService/SetSetting", object("retrieve.max-study-bytes")), "110113", "E", "110131"},
	{"setting-security", entry("/nopacs.v1.SettingsService/SetSetting", object("access.allowed-networks")), "110113", "E", "110129"},
	{"refused-no-key", entry("/nopacs.v1.CatalogService/ListStudies", func(e *v1.AuditEntry) { e.KeyId = "" }, refused), "110114", "E", "110122"},
	{"refused-bad-key", entry("/nopacs.v1.DataService/ReadFiles", object("pat-1/st-1"), refused), "110114", "E", "110122"},
	{"association-refused", entry("dimse.Associate", object("recv"), dicomCaller("STRANGER"), refused, detail("called_ae", "NOPACS")), "110113", "E", "110126"},
	{"masked-refused", entry("/nopacs.v1.CorrectionService/Edit", refused, detail("masked", "true")), "110113", "E", "110132"},
	{"audit-list", entry("/nopacs.v1.AuditService/ListAuditEntries"), "110101", "R", ""},
	{"audit-export", entry("/nopacs.v1.AuditSealService/ExportAudit"), "110101", "R", ""},
	{"audit-verify", entry("/nopacs.v1.AuditSealService/VerifyAudit", func(e *v1.AuditEntry) { e.Tenant = "" }), "110101", "R", ""},
	{"server-started", entry(MethodServerStarted, localUser("server"), func(e *v1.AuditEntry) { e.Tenant = "" }), "110100", "E", "110120"},
	{"server-stopped", entry(MethodServerStopped, localUser("server"), func(e *v1.AuditEntry) { e.Tenant = "" }), "110100", "E", "110121"},
	{"refused-search-dimse", entry("dimse.CFind", dicomCaller("SCANNER"), refused), "110112", "E", ""},
	{"failed-transfer", entry("dimse.CMove", dicomCaller("VIEWER"), outcome(v1.AuditOutcome_AUDIT_OUTCOME_FAILED)), "110104", "R", ""},
	{"send-batch-job", entry("/nopacs.v1.JobService/CreateJob", detail("kind", "send_batch", "sender", "peer1", "source", "targets")), "110102", "E", ""},
	{"stow", entry(routeStore, func(e *v1.AuditEntry) { e.RequestId = "req1" }, detail("resource", "studies", "receiver", "web", "stored", "3", "refused", "0")), "110104", "C", ""},
	{"deface-gathered", entry(methodDefaceGathered, localUser("server"), object("quarantine/q1"), detail("receiver", "recv", "cause", "too_few_slices")), "110103", "U", ""},
}

// unmappedEntries are entries that have no DICOM audit message; the
// converter counts them by method.
var unmappedEntries = []*v1.AuditEntry{
	entry("/nopacs.v1.CommitmentService/Request"),
	entry("/nopacs.v1.RetentionService/PlaceHold"),
	entry("/nopacs.v1.WebhookService/TestWebhook"),
	entry("/nopacs.v1.MonitorService/Watch"),
	entry("scrub.request"),
	entry("backup.remove"),
	entry("backup.found"),
	entry("/nopacs.v1.TenantService/ReclaimTenant"),
}

// convert returns the message of an entry and fails the test when it has
// none.
func convert(t *testing.T, c *Converter, e *v1.AuditEntry) []byte {
	t.Helper()
	out, ok, err := c.Convert(e, 7, "ab12")
	if err != nil || !ok {
		t.Fatalf("%s: ok=%v err=%v", e.GetMethod(), ok, err)
	}
	return out
}

// parsed is the part of a message the rows are checked by.
type parsed struct {
	Event struct {
		ID struct {
			Code string `xml:"csd-code,attr"`
		} `xml:"EventID"`
		Types []struct {
			Code string `xml:"csd-code,attr"`
		} `xml:"EventTypeCode"`
		Action  string `xml:"EventActionCode,attr"`
		Outcome string `xml:"EventOutcomeIndicator,attr"`
	} `xml:"EventIdentification"`
}

// TestEveryMappingRowBecomesItsMessage guards the mapping table: each row's
// entry becomes a message of the event, action and type code the row names,
// and every message is well formed XML.
func TestEveryMappingRowBecomesItsMessage(t *testing.T) {
	c := New(Options{InstallationID: "inst-1", Resolver: testResolver})
	for _, r := range rows {
		out := convert(t, c, r.e)
		var p parsed
		if err := xml.Unmarshal(out, &p); err != nil {
			t.Errorf("%s: not XML: %v", r.name, err)
			continue
		}
		if p.Event.ID.Code != r.event || p.Event.Action != r.action {
			t.Errorf("%s: event %s action %s, want %s %s", r.name, p.Event.ID.Code, p.Event.Action, r.event, r.action)
		}
		got := ""
		if len(p.Event.Types) > 0 {
			got = p.Event.Types[0].Code
		}
		if got != r.typeTag {
			t.Errorf("%s: type code %q, want %q", r.name, got, r.typeTag)
		}
		if strings.ContainsAny(string(out), "\n\r") {
			t.Errorf("%s: a message is one line", r.name)
		}
	}
	sum := c.Summary()
	total := 0
	for _, n := range sum.Mapped {
		total += n
	}
	if total != len(rows) || len(sum.Unmapped) != 0 {
		t.Errorf("mapped %d of %d rows, unmapped %v", total, len(rows), sum.Unmapped)
	}
}

// TestMessagesAreGolden guards the exact text of one message per row against
// testdata/golden.txt, which `go test -update` rewrites.
func TestMessagesAreGolden(t *testing.T) {
	c := New(Options{InstallationID: "inst-1", Resolver: testResolver})
	var got []string
	for _, r := range rows {
		got = append(got, r.name+"\t"+string(convert(t, c, r.e)))
	}
	const path = "testdata/golden.txt"
	if *update {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(got, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var want []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		want = append(want, sc.Text())
	}
	if len(want) != len(got) {
		t.Fatalf("golden has %d messages, want %d", len(want), len(got))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("message %d differs:\n got %s\nwant %s", i, got[i], want[i])
		}
	}
}

// TestUnmappedEntriesAreCountedByMethod guards that an entry with no DICOM
// message is counted under its method, and that an entry naming no study for
// a message that needs one is counted too.
func TestUnmappedEntriesAreCountedByMethod(t *testing.T) {
	c := New(Options{InstallationID: "inst-1"})
	for _, e := range unmappedEntries {
		if out, ok, err := c.Convert(e, 1, ""); ok || out != nil || err != nil {
			t.Errorf("%s was converted: ok=%v err=%v", e.GetMethod(), ok, err)
		}
	}
	for i, e := range []*v1.AuditEntry{entry("/nopacs.v1.CatalogService/GetPatient", object("pat-1")),
		entry("/nopacs.v1.JobService/CreateJob", detail("kind", "scrub"))} {
		if _, ok, err := c.Convert(e, int64(i+2), ""); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v", e.GetMethod(), ok, err)
		}
	}
	sum := c.Summary()
	got := append([]string(nil), Methods(sum.Unmapped)...)
	want := []string{
		"CatalogService/GetPatient (names no study)", "CommitmentService/Request", "JobService/CreateJob", "MonitorService/Watch",
		"RetentionService/PlaceHold", "TenantService/ReclaimTenant", "WebhookService/TestWebhook", "backup.found", "backup.remove", "scrub.request",
	}
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("unmapped = %v, want %v", got, want)
	}
	if len(sum.Mapped) != 0 {
		t.Errorf("mapped %v, want none", sum.Mapped)
	}
}

// TestStudyAndHolderFallbacksAreCounted guards the two lookups: a study the
// resolver does not know is written with its label under a code that says so
// and counted, and a key whose holder is unknown is written by its id.
func TestStudyAndHolderFallbacksAreCounted(t *testing.T) {
	c := New(Options{InstallationID: "inst-1", Resolver: fakeResolver{}})
	out := string(convert(t, c, entry("/nopacs.v1.CatalogService/GetStudy", object("pat-1/st-1"))))
	if !strings.Contains(out, `csd-code="study-label"`) || !strings.Contains(out, `ParticipantObjectID="pat-1/st-1"`) {
		t.Errorf("a study without a UID is its label: %s", out)
	}
	if strings.Contains(out, `UserID="K1234567890a" UserName=`) {
		t.Errorf("an unknown holder is not named: %s", out)
	}
	if s := c.Summary(); s.StudyFallbacks != 1 || s.HolderFallbacks != 1 {
		t.Errorf("fallbacks = %+v, want one study and one holder", s)
	}
	c = New(Options{InstallationID: "inst-1", Resolver: testResolver})
	out = string(convert(t, c, entry("/nopacs.v1.CatalogService/GetStudy", object("pat-1/st-1"))))
	for _, want := range []string{`csd-code="110180"`, `ParticipantObjectID="1.2.826.0.1.3680043.8.498.1"`, `UserName="Dr Rivera"`, `UserID="K1234567890a"`, `NetworkAccessPointID="192.0.2.10"`, `NetworkAccessPointTypeCode="2"`} {
		if !strings.Contains(out, want) {
			t.Errorf("a resolved message lacks %s: %s", want, out)
		}
	}
}

// TestMessageCarriesNothingBeyondTheIdentifiers guards that a detail the
// converter does not name, a path, a secret and a value never reach a
// message: only the labels, ids and counts the mapping lists do.
func TestMessageCarriesNothingBeyondTheIdentifiers(t *testing.T) {
	c := New(Options{InstallationID: "inst-1", Resolver: testResolver})
	secrets := []string{"/srv/archive/main", "hunter2-secret", "DOE^JANE", "PATID-0042", "password=abc"}
	for _, r := range rows {
		e := r.e
		e.Reason = "disk /srv/archive/main said hunter2-secret for DOE^JANE"
		e.Details = mergeDetails(e.Details, map[string]string{"path": secrets[0], "credential": secrets[1], "patient_name": secrets[2],
			"patient_id": secrets[3], "url": "https://x.example/?" + secrets[4], "keys_values": "PatientName=DOE^JANE"})
		out := string(convert(t, c, e))
		for _, s := range secrets {
			if strings.Contains(out, s) {
				t.Errorf("%s: the message holds %q: %s", r.name, s, out)
			}
		}
	}
}

func mergeDetails(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// TestMessageNamesTheSealedEntry guards the trace: the entry's seq, its method
// and the digest of the checkpoint that covers it are in the message as the
// details of an object, base64 as the schema asks.
func TestMessageNamesTheSealedEntry(t *testing.T) {
	c := New(Options{InstallationID: "inst-1"})
	out := string(convert(t, c, entry("/nopacs.v1.AuditService/ListAuditEntries")))
	for _, want := range []string{`type="seq" value="Nw=="`, `type="checkpoint-digest" value="YWIxMg=="`, `ParticipantObjectID="inst-1/lab1/7"`, `AuditSourceID="inst-1"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the trace lacks %s: %s", want, out)
		}
	}
}

// TestAMessageSaysHowManyReadsItStandsFor guards the count of an entry that
// stands for several identical reads, of a query, a list and a screen's read
// of one study alike: the message says it beside the entry's seq, or a
// collector would take one message for one read. One that stands for itself
// alone says none.
func TestAMessageSaysHowManyReadsItStandsFor(t *testing.T) {
	c := New(Options{InstallationID: "inst-1"})
	for _, method := range []string{"dimse.CFind", "/nopacs.v1.CatalogService/ListStudies", "/nopacs.v1.CatalogService/GetStudy", "/nopacs.v1.AuditService/ListAuditEntries"} {
		e := entry(method, object("pat-1/st-1"))
		if out := string(convert(t, c, e)); strings.Contains(out, detailRepeated) {
			t.Errorf("%s: a message of one read says it stands for more: %s", method, out)
		}
		e = entry(method, object("pat-1/st-1"), detail(access.DetailRepeated, "119"))
		if out := string(convert(t, c, e)); strings.Count(out, `type="repeated_reads" value="MTE5"`) != 1 {
			t.Errorf("%s: the message does not say it stands for 119 more reads: %s", method, out)
		}
	}
}

// TestDicomCallerIsNamedByItsAETitles guards PS3.15 A.5.2: a DIMSE caller
// holds no key and is the user id "AETITLES=" and its titles.
func TestDicomCallerIsNamedByItsAETitles(t *testing.T) {
	c := New(Options{InstallationID: "inst-1", Resolver: testResolver})
	out := string(convert(t, c, entry("dimse.CFind", dicomCaller("SCANNER"), object("recv"), detail("model", "study_root", "level", "study", "keys", "0020000D"))))
	if !strings.Contains(out, `UserID="AETITLES=SCANNER"`) {
		t.Errorf("a DICOM caller is AETITLES=: %s", out)
	}
	if strings.Contains(out, `UserID="K1234567890a"`) {
		t.Errorf("a DICOM caller holds no key: %s", out)
	}
}

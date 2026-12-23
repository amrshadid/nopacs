// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/storageswitch"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestMaskedWatchWithholdsTheTotalsOfEvents guards two events a masked
// key's stream carries that count what the tenant holds: a replica behind,
// and the step of a scrub job an admin made and canceled. While the
// tenant's mask is off, each is carried with its counts 0 and marked
// counts_withheld, the replica's names and lag kept, as a plain reader's
// stream carries them whole; with the mask on, the masked key is carried
// them whole too. Every other type of that rule is cleared by the same
// path, as TestEveryTotalOfAnEventIsWithheld guards for each.
func TestMaskedWatchWithholdsTheTotalsOfEvents(t *testing.T) {
	t.Parallel()
	f, _, _, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cleanSeries := &v1.TopicTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study, SeriesLabel: clean.Series}
	round := 0
	// read appends a replica behind, makes and cancels a scrub job, adds a
	// topic the streams read until, and returns, for each stream, the
	// replica behind and the scrub's last step it carried.
	type carried struct {
		behind *v1.ReplicaBehind
		step   *v1.JobStepReached
	}
	read := func(as ...caller) []carried {
		t.Helper()
		streams := make([]nopacsv1connect.MonitorServiceWatchClientStream, len(as))
		for i, c := range as {
			streams[i] = openLab1Watch(t, sctx, f.as(c), "")
		}
		f.appendTo(t, "lab1", &tenant.ReplicaBehind{Replica: "copy", Primary: "main", LagMicros: 7, SeriesBehind: 41})
		scrub := mustCall[*v1.CreateJobResponse](t, "a scrub", call(f.as(f.lab1Admin).jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1",
			Kind: &v1.CreateJobRequest_Scrub{Scrub: &v1.ScrubJob{}}})).GetJob().GetId()
		mustCall[*v1.CancelJobResponse](t, "cancel the scrub", cancelJob(scrub)(f.as(f.lab1Admin)))
		round++
		mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(cleanSeries, endMarker+strings.Repeat("x", round))(f.as(maskedWriter)))
		out := make([]carried, len(as))
		for i, s := range streams {
			for {
				m, err := s.Receive()
				if err != nil {
					t.Fatalf("stream %d ended before the marker: %v", i, err)
				}
				e := m.GetEvent()
				switch {
				case e.GetReplicaBehind() != nil:
					out[i].behind = e.GetReplicaBehind()
				case e.GetJobStep().GetJob() == scrub:
					out[i].step = e.GetJobStep()
				}
				if e.GetTopicsChanged() != nil && len(e.GetTopicsChanged().GetAdded()) > 0 && strings.HasPrefix(e.GetTopicsChanged().GetAdded()[0], endMarker) {
					break
				}
			}
			_ = s.Close()
		}
		return out
	}
	whole := func(who string, e carried) {
		t.Helper()
		if b := e.behind; b.GetCountsWithheld() || b.GetSeriesBehind() != 41 {
			t.Errorf("%s is carried the replica behind %v", who, b)
		}
		if s := e.step; s == nil || s.GetCounts().GetCountsWithheld() {
			t.Errorf("%s is carried the scrub's step %v", who, s)
		}
	}
	evs := read(f.lab1Reader, masked)
	whole("a plain reader", evs[0])
	e := evs[1]
	if b := e.behind; !b.GetCountsWithheld() || b.GetSeriesBehind() != 0 || b.GetReplica() != "copy" || b.GetLag().AsDuration() != 7*time.Microsecond {
		t.Errorf("with the mask off, a masked key is carried the replica behind %v, want its names and lag alone", b)
	}
	if s := e.step; s == nil || !s.GetCounts().GetCountsWithheld() {
		t.Errorf("with the mask off, a masked key is carried the scrub's step %v, want its counts withheld", s)
	}
	f.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOn)
	whole("with the mask on, a masked key", read(masked)[0])
}

// TestMaskedReadsWithholdTheTotals guards the answers a masked key reads
// that count what the tenant holds, while the tenant's mask is off: a
// scrub job an admin made, by GetJob and ListJobs; a storage's use; a
// search attribute's series skipped; a retention rule's studies due, by
// GetRetentionRule and ListRetentionRules; a replica's series; and, for an
// operator, a sample's population and the coverage report. Each is
// answered 0 and marked counts_withheld to the masked key, and whole to a
// plain reader. A change of topics by search the masked key made counts
// only rows it may read, and its counts are answered it. With the mask on,
// the masked key is answered every count.
func TestMaskedReadsWithholdTheTotals(t *testing.T) {
	t.Parallel()
	f, _, _, _ := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	maskedOperator, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	scrub := mustCall[*v1.CreateJobResponse](t, "a scrub", call(f.as(f.lab1Admin).jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1",
		Kind: &v1.CreateJobRequest_Scrub{Scrub: &v1.ScrubJob{}}})).GetJob().GetId()
	own := mustCall[*v1.ChangeTopicsBySearchResponse](t, "a masked key's change by search", call(f.as(maskedWriter).topics.ChangeTopicsBySearch,
		&v1.ChangeTopicsBySearchRequest{Tenant: "lab1", Level: v1.TopicLevel_TOPIC_LEVEL_SERIES, Add: []string{"own"}})).GetJob().GetId()
	runBatch(t, f.pipelineOf("lab1"), own, f.now())
	mustCall[*v1.AddSearchAttributeResponse](t, "AddSearchAttribute", call(f.as(f.lab1Admin).search.AddSearchAttribute,
		&v1.AddSearchAttributeRequest{Tenant: "lab1", Attribute: "ContrastBolusAgent"}))
	mustCall[*v1.CreateRetentionRuleResponse](t, "CreateRetentionRule", call(f.as(f.lab1Admin).retention.CreateRetentionRule,
		&v1.CreateRetentionRuleRequest{Tenant: "lab1", Rule: &v1.RetentionRule{Name: "keep", KeepAtLeast: &v1.RetentionPeriod{Years: 10}}}))
	if o := call(f.as(local).storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage("copy", "fast", "copy")}); o.err != nil {
		t.Fatalf("adding copy: %v", o.err)
	}
	if o := call(f.as(local).replicas.AttachReplica, &v1.AttachReplicaRequest{Tenant: "lab1", Replica: "copy", Primary: "main"}); o.err != nil {
		t.Fatalf("attaching copy: %v", o.err)
	}

	// A coverage pass is run through the port, as the server's runner runs
	// it, so there is a report to read.
	cov := mustCall[*v1.RefreshCoverageResponse](t, "RefreshCoverage", refreshCoverage()(f.as(f.lab1Operator))).GetJob().GetId()
	p := f.pipelineOf("lab1")
	seriesList, err := p.DeidCoverageSeries(ctx, 0, 100)
	if err != nil || len(seriesList) == 0 {
		t.Fatalf("the coverage job lists %d series (%v)", len(seriesList), err)
	}
	rows := make([]tenant.DeidCoverageSeriesRow, len(seriesList))
	for i, s := range seriesList {
		rows[i] = tenant.DeidCoverageSeriesRow{ID: s.ID, Instances: 1, Recorded: 1}
	}
	if _, err := p.ApplyDeidCoverage(ctx, tenant.DeidCoverageApply{JobID: cov, Series: rows, Now: f.now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EndDeidCoverage(ctx, cov, f.now()); err != nil {
		t.Fatal(err)
	}

	// answers reads, as the caller, whether each answer is withheld; ownJob
	// is the masked writer's own job's, read as it.
	type answers struct {
		job, listedJob, ownJob, storage, attribute, rule, listedRule, replica, sample, coverage bool
		storageBytes                                                                            int64
	}
	read := func(as, operator caller) answers {
		t.Helper()
		c := f.as(as)
		var a answers
		a.sample = mustCall[*v1.VerifySampleResponse](t, "VerifySample", call(f.as(operator).replicas.VerifySample,
			&v1.VerifySampleRequest{Tenant: "lab1", Storage: "main", Count: 100})).GetCountsWithheld()
		a.coverage = mustCall[*v1.GetCoverageResponse](t, "GetCoverage", call(f.as(operator).deid.GetCoverage,
			&v1.GetCoverageRequest{Tenant: "lab1"})).GetReport().GetCountsWithheld()
		j := mustCall[*v1.GetJobResponse](t, "GetJob", call(c.jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: scrub})).GetJob()
		a.job = j.GetCounts().GetCountsWithheld()
		for _, lj := range mustCall[*v1.ListJobsResponse](t, "ListJobs", call(c.jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1"})).GetJobs() {
			if lj.GetId() == scrub {
				a.listedJob = lj.GetCounts().GetCountsWithheld()
			}
		}
		oj := mustCall[*v1.GetJobResponse](t, "GetJob", call(f.as(maskedWriter).jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: own})).GetJob()
		a.ownJob = oj.GetCounts().GetCountsWithheld()
		u := mustCall[*v1.GetStorageResponse](t, "GetStorage", call(c.storages.GetStorage, &v1.GetStorageRequest{Tenant: "lab1", Name: "main"})).GetUses()
		a.storage, a.storageBytes = u.GetCountsWithheld(), u.GetArchivedBytes()
		for _, at := range mustCall[*v1.ListSearchAttributesResponse](t, "ListSearchAttributes", call(c.search.ListSearchAttributes, &v1.ListSearchAttributesRequest{Tenant: "lab1"})).GetAttributes() {
			if at.GetCountsWithheld() {
				a.attribute = true
			}
		}
		a.rule = mustCall[*v1.GetRetentionRuleResponse](t, "GetRetentionRule", call(c.retention.GetRetentionRule, &v1.GetRetentionRuleRequest{Tenant: "lab1", Name: "keep"})).GetRule().GetCountsWithheld()
		for _, r := range mustCall[*v1.ListRetentionRulesResponse](t, "ListRetentionRules", call(c.retention.ListRetentionRules, &v1.ListRetentionRulesRequest{Tenant: "lab1"})).GetRules() {
			if r.GetCountsWithheld() {
				a.listedRule = true
			}
		}
		for _, r := range mustCall[*v1.ListReplicasResponse](t, "ListReplicas", call(c.replicas.ListReplicas, &v1.ListReplicasRequest{Tenant: "lab1"})).GetReplicas() {
			if r.GetCountsWithheld() {
				a.replica = true
			}
		}
		return a
	}
	if a := read(f.lab1Reader, f.lab1Operator); a != (answers{storageBytes: a.storageBytes}) || a.storageBytes == 0 {
		t.Errorf("a plain reader is answered %+v, want nothing withheld", a)
	}
	a := read(masked, maskedOperator)
	want := answers{job: true, listedJob: true, storage: true, attribute: true, rule: true, listedRule: true, replica: true, sample: true, coverage: true}
	if a != want {
		t.Errorf("with the mask off, a masked key is answered withheld %+v, want %+v", a, want)
	}
	f.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOn)
	if a := read(masked, maskedOperator); a != (answers{storageBytes: a.storageBytes}) || a.storageBytes == 0 {
		t.Errorf("with the mask on, a masked key is answered %+v, want nothing withheld", a)
	}
}

// TestMaskedListsLeaveOutWhatTheyWithhold guards two lists whose length a
// masked key would otherwise count by, while the tenant's mask is off: a
// sample of a storage draws from the objects it may read alone, so its
// objects are the de-identified series' instance and no other, marked with
// no population; and the studies due name only the de-identified study.
// A plain operator's sample and a plain reader's list hold every one.
func TestMaskedListsLeaveOutWhatTheyWithhold(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	maskedOperator, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	sample := func(as caller) *v1.VerifySampleResponse {
		t.Helper()
		return mustCall[*v1.VerifySampleResponse](t, "VerifySample", call(f.as(as).replicas.VerifySample,
			&v1.VerifySampleRequest{Tenant: "lab1", Storage: "main", Count: 10000}))
	}
	if s := sample(f.lab1Operator); len(s.GetObjects()) != 3 || s.GetPopulation() != 3 || s.GetCountsWithheld() {
		t.Errorf("a plain operator's sample is %v, want its 3 objects", s)
	}
	s := sample(maskedOperator)
	if len(s.GetObjects()) != 1 || s.GetPopulation() != 0 || !s.GetCountsWithheld() {
		t.Fatalf("a masked key's sample is %v, want the 1 object it may read, its population withheld", s)
	}
	if o := s.GetObjects()[0]; o.GetSeriesLabel() != clean.Series || o.GetWithheld() || o.GetKey() == "" {
		t.Errorf("a masked key's sample holds %v, want the de-identified series' instance", o)
	}

	mustCall[*v1.CreateRetentionRuleResponse](t, "CreateRetentionRule", call(f.as(f.lab1Admin).retention.CreateRetentionRule,
		&v1.CreateRetentionRuleRequest{Tenant: "lab1", Rule: &v1.RetentionRule{Name: "soon", DisposeAfter: days(1)}}))
	due := func(as caller) []string {
		t.Helper()
		var out []string
		for _, d := range mustCall[*v1.ListDueStudiesResponse](t, "ListDueStudies", call(f.as(as).retention.ListDueStudies,
			&v1.ListDueStudiesRequest{Tenant: "lab1", DueBefore: timestamppb.New(f.now().AddDate(200, 0, 0))})).GetStudies() {
			out = append(out, d.GetPatientLabel()+"/"+d.GetStudyLabel())
		}
		slices.Sort(out)
		return out
	}
	want := []string{raw.Patient + "/" + raw.Study, clean.Patient + "/" + clean.Study}
	slices.Sort(want)
	if got := due(f.lab1Reader); !slices.Equal(got, want) {
		t.Errorf("a plain reader is listed due %v, want %v", got, want)
	}
	if got := due(maskedOperator); !slices.Equal(got, []string{clean.Patient + "/" + clean.Study}) {
		t.Errorf("a masked key is listed due %v, want the de-identified study alone", got)
	}

}

// TestMaskedDueStudiesFillTheirPages guards the pages of the studies due a
// masked key is listed while the tenant's mask is off: with one study a
// page and the study received as it was sent due first, the first page
// holds the de-identified study, read on past the one left out, and no
// page comes back empty with a token, which would count the study left
// out. A plain reader's first page is the study received as it was sent.
func TestMaskedDueStudiesFillTheirPages(t *testing.T) {
	t.Parallel()
	// As mixedSeries, but the de-identified study arrives in a reception
	// after the one received as it was sent, so it starts and comes due
	// later under a period longer than the rule's notice.
	f := newPlaceFixture(t)
	deid := f.deidReceiver(t, "deid1", 11121, &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic"), profile.AnnexE("retain-longitudinal-modified-dates")}})
	ct, mr := corpusFile(t, "ct5n-2062.dcm"), corpusFile(t, "MR_small.dcm")
	a := receiveArchiveAt(t, f, deid, [][]byte{ct})
	a.settle(t)
	raw, first := a.heldBySOP(t, f.archivedUIDs(t, ct).sop)
	a.send(t, "scanner1", otherUID(t, a.bytesOf(t, first), header.SOPInstanceUID))
	a.settle(t)
	a.send(t, "deid1", mr)
	a.settle(t)
	clean, _ := a.heldBySOP(t, f.archivedUIDs(t, mr).sop)
	maskedOperator, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	mustCall[*v1.CreateRetentionRuleResponse](t, "CreateRetentionRule", call(f.as(f.lab1Admin).retention.CreateRetentionRule,
		&v1.CreateRetentionRuleRequest{Tenant: "lab1", Rule: &v1.RetentionRule{Name: "later", DisposeAfter: days(90)}}))
	far := timestamppb.New(f.now().AddDate(200, 0, 0))
	pages := func(as caller) [][]string {
		t.Helper()
		var out [][]string
		token := ""
		for range 5 {
			res := mustCall[*v1.ListDueStudiesResponse](t, "ListDueStudies", call(f.as(as).retention.ListDueStudies,
				&v1.ListDueStudiesRequest{Tenant: "lab1", DueBefore: far, PageSize: 1, PageToken: token}))
			var page []string
			for _, d := range res.GetStudies() {
				page = append(page, d.GetStudyLabel())
			}
			out = append(out, page)
			if token = res.GetNextPageToken(); token == "" {
				return out
			}
		}
		t.Fatalf("%v pages and still a token", out)
		return out
	}
	if got := pages(f.lab1Reader); len(got) < 2 || len(got[0]) != 1 || got[0][0] != raw.Study {
		t.Fatalf("a plain reader's pages of one are %v, want the study received as sent (%s) first", got, raw.Study)
	}
	got := pages(maskedOperator)
	if len(got[0]) != 1 || got[0][0] != clean.Study {
		t.Errorf("a masked key's first page of one is %v, want the de-identified study", got)
	}
	for i, page := range got[:len(got)-1] {
		if len(page) == 0 {
			t.Errorf("a masked key's page %d of %v is empty with a token", i, got)
		}
	}
}

// TestMaskedAdminPreviewsWithholdTheTotals guards the previews a masked
// admin is answered while the tenant's mask is off: a change of rules
// answers its counts of studies and bytes 0, marked, and lists only the
// de-identified study among the studies it moves; a hold of the whole
// tenant, or of the series archived as received, answers its counts 0,
// marked, and one of the de-identified series answers them; a switch to a
// replica not in step answers its series pending 0, marked, and names no
// count in its blocker. A plain admin is answered them all.
func TestMaskedAdminPreviewsWithholdTheTotals(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	maskedAdmin, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	preview := func(as caller) *v1.RetentionRulePreview {
		t.Helper()
		return mustCall[*v1.CreateRetentionRuleResponse](t, "CreateRetentionRule", call(f.as(as).retention.CreateRetentionRule,
			&v1.CreateRetentionRuleRequest{Tenant: "lab1", ValidateOnly: true, Rule: &v1.RetentionRule{Name: "soon", DisposeAfter: days(1)}})).GetPreview()
	}
	if p := preview(f.lab1Admin); p.GetCountsWithheld() || p.GetStudiesChanged() != 2 || len(p.GetStudies()) != 2 {
		t.Errorf("a plain admin's preview is %v, want both studies moved", p)
	}
	p := preview(maskedAdmin)
	if !p.GetCountsWithheld() || p.GetStudiesChanged() != 0 || len(p.GetStudies()) != 1 || p.GetStudies()[0].GetStudyLabel() != clean.Study {
		t.Errorf("a masked admin's preview is %v, want its counts withheld and the de-identified study alone", p)
	}
	for _, mo := range p.GetMonths() {
		if mo.GetStudies() != 0 || mo.GetBytes() != 0 || mo.GetStudiesBefore() != 0 || mo.GetBytesBefore() != 0 {
			t.Errorf("a masked admin's preview counts the month %v", mo)
		}
	}
	hold := func(as caller, target *v1.HoldTarget) *v1.HoldPreview {
		t.Helper()
		return mustCall[*v1.PlaceHoldResponse](t, "PlaceHold", call(f.as(as).retention.PlaceHold,
			&v1.PlaceHoldRequest{Tenant: "lab1", Target: target, Reason: "a preview", ValidateOnly: true})).GetPreview()
	}
	whole := &v1.HoldTarget{WholeTenant: true}
	rawSeries := &v1.HoldTarget{PatientLabel: raw.Patient, StudyLabel: raw.Study, SeriesLabel: raw.Series}
	cleanSeries := &v1.HoldTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study, SeriesLabel: clean.Series}
	for _, tg := range []*v1.HoldTarget{whole, rawSeries, cleanSeries} {
		if h := hold(f.lab1Admin, tg); h.GetCountsWithheld() || h.GetInstances() == 0 {
			t.Errorf("a plain admin's hold of %v is previewed %v", tg, h)
		}
	}
	for _, tg := range []*v1.HoldTarget{whole, rawSeries} {
		if h := hold(maskedAdmin, tg); !h.GetCountsWithheld() || h.GetSeries() != 0 || h.GetInstances() != 0 || h.GetBytes() != 0 {
			t.Errorf("a masked admin's hold of %v is previewed %v, want its counts withheld", tg, h)
		}
	}
	if h := hold(maskedAdmin, cleanSeries); h.GetCountsWithheld() || h.GetInstances() != 1 {
		t.Errorf("a masked admin's hold of the de-identified series is previewed %v, want its counts", h)
	}

	if o := call(f.as(local).storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage("copy", "fast", "copy")}); o.err != nil {
		t.Fatalf("adding copy: %v", o.err)
	}
	if o := call(f.as(local).replicas.AttachReplica, &v1.AttachReplicaRequest{Tenant: "lab1", Replica: "copy", Primary: "main"}); o.err != nil {
		t.Fatalf("attaching copy: %v", o.err)
	}
	// The runner's preview stands in for a replica 12 series behind.
	f.switches.set(&fakeSwitcher{preview: storageswitch.Preview{Blockers: []string{tenant.BlockerNotInStep(12), "no empty compare from the replica"},
		SeriesPending: 12, Confirm: "t1.token", Generation: 1}})
	switchPreview := func(as caller) *v1.SwitchStorageResponse {
		t.Helper()
		return mustCall[*v1.SwitchStorageResponse](t, "SwitchStorage", call(f.as(as).replicas.SwitchStorage,
			&v1.SwitchStorageRequest{Tenant: "lab1", Primary: "main", Replica: "copy", ValidateOnly: true}))
	}
	if sw := switchPreview(f.lab1Admin); sw.GetCountsWithheld() || sw.GetSeriesPending() == 0 || !slices.Contains(sw.GetBlockers(), tenant.BlockerNotInStep(sw.GetSeriesPending())) {
		t.Errorf("a plain admin's switch is previewed %v, want the series not in step counted", sw)
	}
	sw := switchPreview(maskedAdmin)
	if !sw.GetCountsWithheld() || sw.GetSeriesPending() != 0 || !slices.Contains(sw.GetBlockers(), "replica not in step") {
		t.Errorf("a masked admin's switch is previewed %v, want its series withheld and named by no count", sw)
	}
	for _, b := range sw.GetBlockers() {
		if strings.ContainsAny(b, "0123456789") {
			t.Errorf("a masked admin's switch names the blocker %q", b)
		}
	}
}

// TestMaskedWatchCountsOnlyItsOwnPackages guards a download package's
// events on a masked key's stream while the tenant's mask is off: one of
// the key's own packages is carried with its counts, which DownloadService
// answers it too, and another key's with its counts withheld.
func TestMaskedWatchCountsOnlyItsOwnPackages(t *testing.T) {
	t.Parallel()
	f, _, _, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	maskedWriter, _ := f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	ref := clean.Patient + "/" + clean.Study + "/" + clean.Series
	pack := func(as caller) string {
		t.Helper()
		return mustCall[*v1.CreatePackageResponse](t, "CreatePackage", call(f.as(as).downloads.CreatePackage,
			&v1.CreatePackageRequest{Tenant: "lab1", References: []string{ref}})).GetPackage().GetId()
	}
	own, other := pack(masked), pack(f.lab1Reader)
	sctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := openLab1Watch(t, sctx, f.as(masked), "")
	for id, as := range map[string]caller{own: masked, other: f.lab1Reader} {
		mustCall[*v1.RevokePackageResponse](t, "RevokePackage", call(f.as(as).downloads.RevokePackage, &v1.RevokePackageRequest{Tenant: "lab1", Id: id}))
	}
	cleanSeries := &v1.TopicTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study, SeriesLabel: clean.Series}
	mustCall[*v1.AddTopicsResponse](t, "AddTopics", addTopicsReq(cleanSeries, endMarker)(f.as(maskedWriter)))
	got := map[string]*v1.DownloadChanged{}
	for _, e := range eventsUntilMarker(t, "the masked key's stream", s) {
		if d := e.GetDownloadRevoked(); d != nil {
			got[d.GetPackageId()] = d
		}
	}
	if d := got[own]; d == nil || d.GetCountsWithheld() || d.GetFiles() != 1 {
		t.Errorf("the key's own package is carried revoked as %v, want its counts", d)
	}
	if d := got[other]; d == nil || !d.GetCountsWithheld() || d.GetFiles() != 0 || d.GetBytes() != 0 {
		t.Errorf("another key's package is carried revoked as %v, want its counts withheld", d)
	}
}

// TestMaskedDeletePreviewWithholdsItsCounts guards a masked admin's preview
// of a delete: while the tenant's mask is off, a target holding an instance
// archived as received is previewed with every count cleared and
// counts_withheld set, at the patient and the study level alike, since its
// counts would tell how much the key may not read; a de-identified target
// keeps its counts, and a plain admin's preview counts both.
func TestMaskedDeletePreviewWithholdsItsCounts(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	maskedAdmin, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	preview := func(as caller, target *v1.CorrectionTarget) *v1.DeletePreview {
		t.Helper()
		return mustCall[*v1.DeleteResponse](t, "Delete", deleteCall(target, "a preview", "", true)(f.as(as))).GetPreview()
	}
	rawPatient := patientTarget(raw.Patient)
	rawStudy := &v1.CorrectionTarget{PatientLabel: raw.Patient, StudyLabel: raw.Study}
	cleanStudy := &v1.CorrectionTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study}
	for _, tg := range []*v1.CorrectionTarget{rawPatient, rawStudy, cleanStudy} {
		if p := preview(f.lab1Admin, tg); p.GetCountsWithheld() || p.GetCounts().GetInstances() == 0 {
			t.Errorf("a plain admin's delete of %v is previewed %v, want its counts", tg, p)
		}
	}
	for _, tg := range []*v1.CorrectionTarget{rawPatient, rawStudy} {
		p := preview(maskedAdmin, tg)
		c := p.GetCounts()
		if !p.GetCountsWithheld() || c.GetPatients() != 0 || c.GetStudies() != 0 || c.GetSeries() != 0 || c.GetInstances() != 0 ||
			c.GetBytes() != 0 || p.GetReceptions() != 0 || p.GetQuarantined() != 0 || p.GetConfirm() == "" {
			t.Errorf("a masked admin's delete of %v is previewed %v, want its counts withheld and a confirm", tg, p)
		}
	}
	if p := preview(maskedAdmin, cleanStudy); p.GetCountsWithheld() || p.GetCounts().GetInstances() != 1 || p.GetCounts().GetStudies() != 1 {
		t.Errorf("a masked admin's delete of the de-identified study is previewed %v, want its counts", p)
	}
}

// TestMaskedCorrectionsWithholdTheirCounts guards the corrections a masked
// key is answered while the tenant's mask is off: a delete of a study that
// holds an instance archived as received answers its correction with every
// count cleared and counts_withheld set, and so do GetCorrection and
// ListCorrections later, to a masked admin and a masked operator alike; a
// relabel of the de-identified study keeps its counts; a plain operator is
// answered every count.
func TestMaskedCorrectionsWithholdTheirCounts(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	maskedAdmin, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	maskedOperator, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	rawStudy := &v1.CorrectionTarget{PatientLabel: raw.Patient, StudyLabel: raw.Study}
	prev := mustCall[*v1.DeleteResponse](t, "Delete", deleteCall(rawStudy, "a test", "", true)(f.as(maskedAdmin))).GetPreview()
	deleted := mustCall[*v1.DeleteResponse](t, "Delete", deleteCall(rawStudy, "a test", prev.GetConfirm(), false)(f.as(maskedAdmin))).GetCorrection()
	relabeled := mustCall[*v1.RelabelResponse](t, "Relabel", call(f.as(f.lab1Admin).corrections.Relabel, &v1.RelabelRequest{Tenant: "lab1",
		Target: &v1.CorrectionTarget{PatientLabel: clean.Patient, StudyLabel: clean.Study}, ToLabel: "stu-renamed", Reason: "a test"})).GetCorrection()
	withheld := func(c *v1.Correction) bool {
		n := c.GetCounts()
		return c.GetCountsWithheld() && n.GetPatients() == 0 && n.GetStudies() == 0 && n.GetSeries() == 0 && n.GetInstances() == 0 &&
			n.GetBytes() == 0 && n.GetObjectsOwned() == 0
	}
	if !withheld(deleted) {
		t.Errorf("a masked admin's delete is answered %v, want its counts withheld", deleted)
	}
	get := func(as caller, id string) *v1.Correction {
		t.Helper()
		return mustCall[*v1.GetCorrectionResponse](t, "GetCorrection", call(f.as(as).corrections.GetCorrection,
			&v1.GetCorrectionRequest{Tenant: "lab1", Id: id})).GetCorrection()
	}
	listed := func(as caller) map[string]*v1.Correction {
		t.Helper()
		out := map[string]*v1.Correction{}
		for _, c := range mustCall[*v1.ListCorrectionsResponse](t, "ListCorrections", call(f.as(as).corrections.ListCorrections,
			&v1.ListCorrectionsRequest{Tenant: "lab1"})).GetCorrections() {
			out[c.GetId()] = c
		}
		return out
	}
	for name, as := range map[string]caller{"masked admin": maskedAdmin, "masked operator": maskedOperator} {
		if got := get(as, deleted.GetId()); !withheld(got) {
			t.Errorf("a %s gets the delete %v, want its counts withheld", name, got)
		}
		all := listed(as)
		if got := all[deleted.GetId()]; got == nil || !withheld(got) {
			t.Errorf("a %s is listed the delete %v, want its counts withheld", name, got)
		}
		for _, got := range []*v1.Correction{get(as, relabeled.GetId()), all[relabeled.GetId()]} {
			if got.GetCountsWithheld() || got.GetCounts().GetInstances() != 1 || got.GetCounts().GetBytes() == 0 {
				t.Errorf("a %s is answered the de-identified study's relabel %v, want its counts", name, got)
			}
		}
	}
	if got := get(f.lab1Operator, deleted.GetId()); got.GetCountsWithheld() || got.GetCounts().GetInstances() != 2 || got.GetCounts().GetStudies() != 1 {
		t.Errorf("a plain operator gets the delete %v, want its counts", got)
	}
	if got := listed(f.lab1Operator)[deleted.GetId()]; got.GetCountsWithheld() || got.GetCounts().GetInstances() != 2 {
		t.Errorf("a plain operator is listed the delete %v, want its counts", got)
	}
}

// TestMaskedBatchTargetsWithholdTheirCounts guards the targets of a batch
// delete a masked key is listed while the tenant's mask is off: of a batch
// a plain admin made over the study holding an instance archived as
// received and the de-identified study, the first target's instances and
// bytes are cleared and marked counts_withheld and the second's kept while
// it is held; once the run deleted both, neither is vouched for, so both
// are withheld; the batch's job counts are withheld too. A plain operator
// is answered every count.
func TestMaskedBatchTargetsWithholdTheirCounts(t *testing.T) {
	t.Parallel()
	f, a, raw, clean := mixedSeries(t)
	maskedOperator, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	targets := []*v1.CorrectionTarget{{PatientLabel: raw.Patient, StudyLabel: raw.Study}, {PatientLabel: clean.Patient, StudyLabel: clean.Study}}
	prev := mustCall[*v1.DeleteBatchResponse](t, "preview", batchCall(targets, "a test", "", true)(f.as(f.lab1Admin)))
	job := mustCall[*v1.DeleteBatchResponse](t, "DeleteBatch", batchCall(targets, "a test", prev.GetPreview().GetConfirm(), false)(f.as(f.lab1Admin))).GetJob().GetId()
	list := func(as caller) []*v1.DeleteBatchTarget {
		t.Helper()
		ts := mustCall[*v1.ListDeleteBatchTargetsResponse](t, "ListDeleteBatchTargets", batchTargetsCall(job, 0, "")(f.as(as))).GetTargets()
		if len(ts) != 2 {
			t.Fatalf("the batch lists %v", ts)
		}
		return ts
	}
	kept := func(d *v1.DeleteBatchTarget) bool {
		return !d.GetCountsWithheld() && d.GetInstances() > 0 && d.GetBytes() > 0
	}
	withheld := func(d *v1.DeleteBatchTarget) bool {
		return d.GetCountsWithheld() && d.GetInstances() == 0 && d.GetBytes() == 0
	}
	if ts := list(f.lab1Operator); !kept(ts[0]) || !kept(ts[1]) {
		t.Errorf("a plain operator is listed %v, want every count", ts)
	}
	if ts := list(maskedOperator); !withheld(ts[0]) || !kept(ts[1]) || ts[1].GetInstances() != 1 {
		t.Errorf("a masked operator is listed %v, want the first target withheld and the de-identified one counted", ts)
	}
	j := mustCall[*v1.GetJobResponse](t, "GetJob", call(f.as(maskedOperator).jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: job})).GetJob()
	if !j.GetCounts().GetCountsWithheld() || j.GetCounts().GetSeries() != 0 || j.GetDeleteBatch().GetTargets() != 0 {
		t.Errorf("a masked operator gets the batch's job %v, want its counts withheld", j)
	}
	(&correctionArchive{placeFixture: f, a: a}).runBatch(t, job)
	if ts := list(maskedOperator); !withheld(ts[0]) || !withheld(ts[1]) {
		t.Errorf("after the run a masked operator is listed %v, want both withheld", ts)
	}
	if ts := list(f.lab1Operator); !kept(ts[0]) || !kept(ts[1]) {
		t.Errorf("after the run a plain operator is listed %v, want every count", ts)
	}
}

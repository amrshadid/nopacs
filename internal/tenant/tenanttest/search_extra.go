// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tenant's extra search attributes (tenant.SearchExtras): their rules
// and bound, the job that fills one added to a tenant holding series, the
// archive writing its rows meanwhile, its removal, and its rows through the
// corrections and a rebuild.

// extraCandidates are attributes outside the built-in list, more than
// search.MaxExtras, for the tests of the bound; those the rules refuse are
// left out where they are used.
var extraCandidates = []string{
	"ContrastBolusAgent", "ContrastBolusRoute", "ContrastBolusVolume", "ContrastBolusStartTime", "ContrastBolusStopTime",
	"ContrastBolusTotalDose", "ContrastFlowRate", "ContrastFlowDuration", "ContrastBolusIngredient",
	"ContrastBolusIngredientConcentration", "PatientWeight", "PatientSize", "ImageComments", "FrameOfReferenceUID",
	"ReferringPhysicianName", "ConversionType", "InstanceCreationDate", "InstanceCreationTime", "KVP", "ExposureTime",
	"XRayTubeCurrent", "Exposure", "FilterType", "GeneratorPower", "FocalSpots", "ConvolutionKernel", "PatientPosition",
	"RepetitionTime", "InversionTime", "NumberOfAverages", "ImagingFrequency", "MagneticFieldStrength",
	"SpacingBetweenSlices", "FlipAngle", "ReceiveCoilName", "TransmitCoilName", "DistanceSourceToDetector",
	"DistanceSourceToPatient", "TableHeight", "GantryDetectorTilt", "DataCollectionDiameter", "ReconstructionDiameter",
	"SoftwareVersions", "DeviceSerialNumber", "PatientComments", "AdditionalPatientHistory", "RequestingPhysician",
}

// headerOf returns the header of a file holding each attribute named by
// keyword with the value given, in the DICOM JSON form a series' metadata
// keeps it in.
func (e *penv) headerOf(vals map[string]string) []byte {
	e.Helper()
	js, err := dataSetOf(e, vals).ToDICOMJSONString()
	e.ok("ToDICOMJSONString", err)
	return []byte(js)
}

// addExtra adds an extra attribute at second 500 under the job id given.
func (e *penv) addExtra(jobID, attribute string) (tenant.SearchExtra, tenant.Job, error) {
	return e.p.AddSearchExtra(e.ctx, tenant.SearchExtraAdd{JobID: jobID, Attribute: attribute, KeyID: "K1234567890a", Now: at(500)}, e.audit(), nil)
}

// removeExtra removes an extra attribute at second 800 under the job id
// given.
func (e *penv) removeExtra(jobID, attribute string) (tenant.Job, error) {
	return e.p.RemoveSearchExtra(e.ctx, tenant.SearchExtraRemove{JobID: jobID, Attribute: attribute, KeyID: "K1234567890a", Now: at(800)}, e.audit(), nil)
}

// extraNamed returns the tenant's extra attribute of the keyword, and
// whether it has one.
func (e *penv) extraNamed(keyword string) (tenant.SearchExtra, bool) {
	e.Helper()
	all, err := e.p.SearchExtras(e.ctx)
	e.ok("SearchExtras", err)
	for _, x := range all {
		if x.Keyword == keyword {
			return x, true
		}
	}
	return tenant.SearchExtra{}, false
}

// extraSeries is one series of the extra attributes' tenant: where it is
// and its header's values.
type extraSeries struct {
	patient, study, label string
	vals                  map[string]string
}

// path is "patient/study/series".
func (s extraSeries) path() string { return s.patient + "/" + s.study + "/" + s.label }

// extraFixture is the extra attributes' tenant: two studies of three
// series, a contrast agent named in two, a weight in three, comments in
// one.
var extraFixture = []extraSeries{
	{patient: "pat-a", study: "stu-1", label: "t1", vals: map[string]string{"Modality": "MR", "SeriesDescription": "T1 post",
		"ContrastBolusAgent": "Omnipaque 350", "PatientWeight": "72.5"}},
	{patient: "pat-a", study: "stu-1", label: "t2", vals: map[string]string{"Modality": "MR", "SeriesDescription": "T2",
		"ContrastBolusAgent": "Gadovist", "PatientWeight": "80"}},
	{patient: "pat-b", study: "stu-1", label: "ct", vals: map[string]string{"Modality": "CT", "SeriesDescription": "head",
		"PatientWeight": "65", "ImageComments": "motion"}},
}

// extraTenant archives the series, those of a patient and study in one
// study, each with one instance and the row the archive step reads from its
// header (search.ExtractJSON), so the extra attributes held when it commits
// are written from the header. first is the Study Instance UID number of
// the first study. It returns each series' header by path.
func (e *penv) extraTenant(first int, seriesList []extraSeries, profile tenant.ProfileRef) map[string][]byte {
	e.Helper()
	if _, err := e.p.Receiver(e.ctx, "recv-a"); fault.KindOf(err) == fault.NotFound {
		e.createReceiver("recv-a", "store", 11112)
	}
	headers := map[string][]byte{}
	var specs []studySpec
	for _, s := range seriesList {
		n := slices.IndexFunc(specs, func(sp studySpec) bool { return sp.patient == s.patient && sp.study == s.study })
		if n < 0 {
			specs = append(specs, studySpec{receiver: "recv-a", patient: s.patient, study: s.study, studyUID: first + len(specs),
				at: 10 + 10*(first+len(specs)), date: "20240115", profile: profile})
			n = len(specs) - 1
		}
		sp := &specs[n]
		js := e.headerOf(s.vals)
		headers[s.path()] = js
		sp.seriesList = append(sp.seriesList, seriesSpec{label: s.label, modality: s.vals["Modality"], description: s.vals["SeriesDescription"],
			instances: 1, row: search.ExtractJSON(js, instanceOf(sp.studyUID, len(sp.seriesList), 0))})
	}
	for _, sp := range specs {
		e.archiveStudy(sp)
	}
	return headers
}

// fillExtras runs the search backfill job of the id as the job's runner
// does, two series to a page: each series' row read from its header and
// carried with the values of the attributes the job fills
// (search.Row.WithExtras); then ends it. It returns the ended job.
func (e *penv) fillExtras(jobID string, headers map[string][]byte) tenant.Job {
	e.Helper()
	bj, err := e.p.SearchBackfillJob(e.ctx, jobID)
	e.ok("SearchBackfillJob", err)
	if len(bj.Extras) == 0 {
		e.Fatalf("the job %s fills no extra attribute: %+v", jobID, bj)
	}
	after := int64(0)
	for page := 0; ; page++ {
		seriesList, err := e.p.SearchBackfillSeries(e.ctx, after, 2)
		e.ok("SearchBackfillSeries", err)
		if len(seriesList) == 0 {
			break
		}
		var rows []tenant.SearchBackfillRow
		for _, s := range seriesList {
			js, ok := headers[s.Path.Patient+"/"+s.Path.Study+"/"+s.Path.Series]
			if !ok {
				e.Fatalf("the archive holds series %v the fixture does not", s.Path)
			}
			rows = append(rows, tenant.SearchBackfillRow{ID: s.ID, Manifest: s.Manifest, Correction: s.Correction,
				Row: search.ExtractJSON(js, e.sourceOf(s)).WithExtras(bj.Extras)})
		}
		got, err := e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: jobID, After: after, Rows: rows, Now: at(600 + page)})
		e.ok("ApplySearchBackfill", err)
		after = got.After
	}
	ended, err := e.p.EndSearchBackfill(e.ctx, jobID, at(700))
	e.ok("EndSearchBackfill", err)
	return ended
}

// extraFound returns the paths a search at the level finds, sorted, or its
// error.
func (e *penv) extraFound(cond string, level query.Level) ([]string, error) {
	e.Helper()
	q := tenant.SearchQuery{Level: level, Condition: e.searchCondition(cond), Page: master.Page{Limit: 100}, Now: T0}
	if _, err := e.p.Search(e.ctx, q); err != nil {
		return nil, err
	}
	_, got := e.searchAll(q, 100)
	slices.Sort(got)
	return got, nil
}

// wantExtraFound fails the test unless the search of series finds exactly
// the paths.
func (e *penv) wantExtraFound(when, cond string, want ...string) {
	e.Helper()
	got, err := e.extraFound(cond, query.LevelSeries)
	if err != nil {
		e.Errorf("%s: %q: %v", when, cond, err)
		return
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.Errorf("%s: %q finds %v, want %v", when, cond, got, want)
	}
}

// wantFacetRefused fails the test unless a facet of the field alone, with
// no condition and no order, is refused as a precondition failure: the
// field is being filled, and its counts would be of the series filled so
// far.
func (e *penv) wantFacetRefused(field string) {
	e.Helper()
	f, err := query.ParseField(field)
	e.ok("ParseField", err)
	_, err = e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Facet: &f, CountRows: 100, Page: master.Page{Limit: 1}, Now: T0})
	e.wantKind("a facet alone of "+field+" while it is being filled", err, fault.Precondition)
}

// extraRows counts the rows of the attribute's number in the table.
func (e *penv) extraRows(h SearchHooks, table string, no int) string {
	e.Helper()
	return text(h.Select(e.T, e.p, `SELECT count(*) FROM `+table+` WHERE attr_no = ?`, no)[0][0])
}

// testSearchExtraRefusals guards the rules and the bound: an attribute the
// data dictionary does not know, a sequence, binary data, a private one and
// an empty name are invalid; one the search tables hold is a conflict that
// says it is built in; one added already a conflict, by keyword or by tag;
// the MaxExtras+1-th a precondition failure; a removal of one not added is
// not found; an add or a removal while a removal's job has not ended is a
// precondition failure, and a job id taken a conflict. An add to a tenant
// holding no series is ready at once with no job, and a removal's job ends
// once it finds no row, leaving the number free: the next add takes it.
func testSearchExtraRefusals(e *penv, h SearchHooks) {
	for _, c := range []struct {
		attr string
		want fault.Kind
	}{
		{"NoSuchKeyword", fault.Invalid},
		{"ReferencedImageSequence", fault.Invalid},
		{"PixelData", fault.Invalid},
		{"(0019,1000)", fault.Invalid},
		{"", fault.Invalid},
		{"Modality", fault.Conflict},
	} {
		_, _, err := e.addExtra("sx-r", c.attr)
		e.wantKind("an add of "+c.attr, err, c.want)
		if c.want == fault.Conflict && !errors.Is(err, search.ErrExtraBuiltIn) {
			e.Errorf("an add of %s: %v, want it built in", c.attr, err)
		}
	}
	_, err := e.removeExtra("sx-r", "ContrastBolusAgent")
	e.wantKind("a removal of an attribute not added", err, fault.NotFound)

	x, j, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	if x.No != 1 || x.State != search.ExtraReady || x.Kind != search.KindText || j.ID != "" || x.AddedBy != "K1234567890a" {
		e.Fatalf("an add to a tenant holding no series gives %+v and job %+v, want number 1 ready and no job", x, j)
	}
	_, _, err = e.addExtra("sx-2", "ContrastBolusAgent")
	e.wantKind("an add of an attribute added already", err, fault.Conflict)
	_, _, err = e.addExtra("sx-2", "(0018,0010)")
	e.wantKind("an add by tag of an attribute added already", err, fault.Conflict)

	var taken []string
	for _, c := range extraCandidates[1:] {
		if _, err := search.CheckExtra(c); err == nil {
			taken = append(taken, c)
		}
	}
	if len(taken) < search.MaxExtras {
		e.Fatalf("only %d candidates are not built in, want %d", len(taken), search.MaxExtras)
	}
	for i, c := range taken[:search.MaxExtras-1] {
		got, _, err := e.addExtra(e.id("sx"), c)
		e.ok("AddSearchExtra "+c, err)
		if got.No != i+2 {
			e.Errorf("%s took number %d, want %d", c, got.No, i+2)
		}
	}
	_, _, err = e.addExtra("sx-over", taken[search.MaxExtras-1])
	e.wantKind("an add past the bound", err, fault.Precondition)
	all, err := e.p.SearchExtras(e.ctx)
	e.ok("SearchExtras", err)
	if len(all) != search.MaxExtras || all[0].Keyword != "ContrastBolusAgent" || all[len(all)-1].No != search.MaxExtras {
		e.Fatalf("the tenant lists %d attributes (%+v ...), want %d in order of number", len(all), all[0], search.MaxExtras)
	}

	rx, err := e.removeExtra("rx-1", taken[3])
	e.ok("RemoveSearchExtra", err)
	if rx.Kind != tenant.JobSearchBackfill || rx.State != tenant.JobQueued {
		e.Fatalf("the removal's job is %+v, want a queued search backfill", rx)
	}
	if x, _ := e.extraNamed(taken[3]); x.State != search.ExtraRemoving {
		e.Errorf("an attribute being removed is %q", x.State)
	}
	_, err = e.removeExtra("rx-2", taken[4])
	e.wantKind("a removal while a removal's job has not ended", err, fault.Precondition)
	_, err = e.removeExtra("rx-2", taken[3])
	e.wantKind("a removal of one being removed while its job has not ended", err, fault.Precondition)
	_, err = e.p.ApplySearchBackfill(e.ctx, tenant.SearchBackfillApply{JobID: "rx-1", Now: at(810)})
	if err == nil {
		e.Error("a page of rows was written to a removal's job")
	}
	ended, err := e.p.RemoveSearchExtraRows(e.ctx, "rx-1", at(820))
	e.ok("RemoveSearchExtraRows", err)
	if ended.State != tenant.JobDone {
		e.Fatalf("a removal finding no row is %s, want done", ended.State)
	}
	if _, ok := e.extraNamed(taken[3]); ok {
		e.Error("the attribute is listed after its removal ended")
	}
	_, _, err = e.addExtra("rx-1", taken[search.MaxExtras-1])
	e.wantKind("an add under a job id taken", err, fault.Conflict)
	got, _, err := e.addExtra("sx-again", taken[search.MaxExtras-1])
	e.ok("AddSearchExtra after a removal", err)
	if got.No != 5 {
		e.Errorf("the attribute added after number 5 was freed took %d", got.No)
	}
	_, _, err = e.addExtra("sx-full", taken[3])
	e.wantKind("an add past the bound once full again", err, fault.Precondition)
}

// testSearchExtraFills guards an attribute added to a tenant holding series:
// it is building, with a queued search backfill job over every series; a
// search naming it is refused while one not naming it is answered; a series
// archived meanwhile is given its rows by its archive; once the job has read
// every series and ended, the attribute is ready, its rows hold the values
// of each series' header, and every condition on it, alone, with built-in
// ones, as absent or present, and at the study level, finds the series
// whose header holds a matching value. A number is compared as a number.
func testSearchExtraFills(e *penv, h SearchHooks) {
	headers := e.extraTenant(1, extraFixture, tenant.ProfileRef{})
	x, j, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	if x.State != search.ExtraBuilding || j.Kind != tenant.JobSearchBackfill || j.State != tenant.JobQueued || j.Counts.Series != 3 {
		e.Fatalf("an add to a tenant of 3 series gives %+v and job %+v, want building and a queued job over 3", x, j)
	}
	_, err = e.extraFound(`ContrastBolusAgent == "Gadovist"`, query.LevelSeries)
	e.wantKind("a search naming an attribute being filled", err, fault.Precondition)
	_, err = e.extraFound(`Modality == "MR" or ContrastBolusAgent absent`, query.LevelSeries)
	e.wantKind("a search naming an attribute being filled under an or", err, fault.Precondition)
	e.wantFacetRefused("ContrastBolusAgent")
	e.wantExtraFound("being filled", `Modality == "MR"`, "pat-a/stu-1/t1", "pat-a/stu-1/t2")
	_, _, err = e.addExtra("sx-2", "PatientWeight")
	e.wantKind("an add while an attribute is being filled", err, fault.Precondition)

	late := []extraSeries{{patient: "pat-c", study: "stu-1", label: "late", vals: map[string]string{"Modality": "MR", "ContrastBolusAgent": "Visipaque"}}}
	for k, v := range e.extraTenant(5, late, tenant.ProfileRef{}) {
		headers[k] = v
	}
	if n := e.extraRows(h, search.ExtraTable, x.No); n != "1" {
		e.Fatalf("after a series was archived during the fill the table holds %s rows of the attribute, want its one", n)
	}
	ended := e.fillExtras(j.ID, headers)
	if ended.State != tenant.JobDone || ended.Counts.SeriesDone != 4 {
		e.Fatalf("the ended job is %+v, want done over 4 series", ended)
	}
	if x, _ := e.extraNamed("ContrastBolusAgent"); x.State != search.ExtraReady {
		e.Fatalf("after the job the attribute is %q", x.State)
	}
	values := h.Select(e.T, e.p, `SELECT value FROM `+search.ExtraTable+` WHERE attr_no = ? ORDER BY value`, x.No)
	var got []string
	for _, r := range values {
		got = append(got, text(r[0]))
	}
	if want := []string{"Gadovist", "Omnipaque 350", "Visipaque"}; !slices.Equal(got, want) {
		e.Errorf("the attribute's rows hold %v, want %v", got, want)
	}
	e.wantExtraFound("filled", `ContrastBolusAgent == "Omnipaque 350"`, "pat-a/stu-1/t1")
	e.wantExtraFound("filled", `ContrastBolusAgent == "Visipaque"`, "pat-c/stu-1/late")
	e.wantExtraFound("filled", `ContrastBolusAgent nocase prefix "omni"`, "pat-a/stu-1/t1")
	e.wantExtraFound("filled", `Modality == "CT" and ContrastBolusAgent absent`, "pat-b/stu-1/ct")
	e.wantExtraFound("filled", `Modality == "MR" and ContrastBolusAgent absent`)
	e.wantExtraFound("filled", `ContrastBolusAgent present and Modality == "MR"`, "pat-a/stu-1/t1", "pat-a/stu-1/t2", "pat-c/stu-1/late")
	e.wantExtraFound("filled", `ContrastBolusAgent in ("Gadovist", "Visipaque")`, "pat-a/stu-1/t2", "pat-c/stu-1/late")
	e.wantExtraFound("filled", `Modality present and not ContrastBolusAgent == "Gadovist"`, "pat-a/stu-1/t1", "pat-b/stu-1/ct", "pat-c/stu-1/late")
	studies, err := e.extraFound(`has series (ContrastBolusAgent == "Gadovist")`, query.LevelStudy)
	e.ok("Search of studies", err)
	if !slices.Equal(studies, []string{"pat-a/stu-1"}) {
		e.Errorf("the studies with a series given Gadovist are %v", studies)
	}

	w, wj, err := e.addExtra("sx-2", "PatientWeight")
	e.ok("AddSearchExtra of a number", err)
	if w.No != 2 || w.Kind != search.KindNumber {
		e.Fatalf("the second attribute is %+v", w)
	}
	e.fillExtras(wj.ID, headers)
	e.wantExtraFound("a number filled", `PatientWeight > 70`, "pat-a/stu-1/t1", "pat-a/stu-1/t2")
	e.wantExtraFound("a number filled", `PatientWeight between 60 and 75 and ContrastBolusAgent absent`, "pat-b/stu-1/ct")
	e.wantExtraFound("a number filled", `PatientWeight = 72.50`, "pat-a/stu-1/t1")
	// Each attribute answers from its own rows only, though one table holds both.
	e.wantExtraFound("a number filled", `Modality == "CT" and ContrastBolusAgent absent`, "pat-b/stu-1/ct")
	e.wantExtraFound("a number filled", `Modality == "CT" and ContrastBolusAgent present`)
}

// testSearchExtraRemove guards a removal: a search naming the attribute is
// refused at once, as naming no field, and an archive meanwhile writes none
// of its rows; the removal's job deletes its rows page by page, held and
// hidden, then the attribute; the next attribute added takes its number and
// answers only from its own rows; the other attributes answer throughout.
func testSearchExtraRemove(e *penv, h SearchHooks) {
	headers := e.extraTenant(1, extraFixture, tenant.ProfileRef{})
	c, cj, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	e.fillExtras(cj.ID, headers)
	_, wj, err := e.addExtra("sx-2", "PatientWeight")
	e.ok("AddSearchExtra", err)
	e.fillExtras(wj.ID, headers)

	rx, err := e.removeExtra("rx-1", "(0018,0010)")
	e.ok("RemoveSearchExtra by tag", err)
	_, err = e.extraFound(`ContrastBolusAgent == "Gadovist"`, query.LevelSeries)
	e.wantKind("a search naming an attribute being removed", err, fault.Invalid)
	e.wantExtraFound("one being removed", `PatientWeight >= 80`, "pat-a/stu-1/t2")
	late := []extraSeries{{patient: "pat-c", study: "stu-1", label: "late", vals: map[string]string{"Modality": "MR", "ContrastBolusAgent": "Visipaque",
		"PatientWeight": "90"}}}
	for k, v := range e.extraTenant(5, late, tenant.ProfileRef{}) {
		headers[k] = v
	}
	if n := e.extraRows(h, search.ExtraTable, c.No); n != "2" {
		e.Errorf("an archive during the removal: the table holds %s rows of the attribute, want the 2 it held", n)
	}
	e.wantExtraFound("archived during a removal", `PatientWeight >= 80`, "pat-a/stu-1/t2", "pat-c/stu-1/late")
	for i := 0; ; i++ {
		got, err := e.p.RemoveSearchExtraRows(e.ctx, rx.ID, at(900+i))
		e.ok("RemoveSearchExtraRows", err)
		if got.State.Ended() {
			if got.State != tenant.JobDone || got.Counts.InstancesSent != 2 {
				e.Errorf("the removal ended %+v, want done with the 2 series' rows counted", got)
			}
			break
		}
		if i > 5 {
			e.Fatal("the removal does not end")
		}
	}
	for _, table := range []string{search.ExtraTable, search.HiddenPrefix + search.ExtraTable} {
		if n := e.extraRows(h, table, c.No); n != "0" {
			e.Errorf("after the removal %s holds %s rows of its number", table, n)
		}
	}
	n, nj, err := e.addExtra("sx-3", "ImageComments")
	e.ok("AddSearchExtra after a removal", err)
	if n.No != c.No {
		e.Errorf("the attribute added after the removal took number %d, want %d", n.No, c.No)
	}
	e.fillExtras(nj.ID, headers)
	e.wantExtraFound("the number taken again", `ImageComments present`, "pat-b/stu-1/ct")
	e.wantExtraFound("the number taken again", `ImageComments == "Gadovist"`)
	e.wantExtraFound("the number taken again", `PatientWeight >= 80`, "pat-a/stu-1/t2", "pat-c/stu-1/late")
}

// testSearchExtraMasked guards a search on an extra attribute for a caller
// that may not learn values read from files archived as received
// (tenant.SearchQuery.Hide): it never answers such a series, whether the
// condition holds or not, and answers the de-identified ones as any other.
func testSearchExtraMasked(e *penv, h SearchHooks) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	_, _, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	e.extraTenant(1, extraFixture[:1], v.Ref())
	received := []extraSeries{{patient: "pat-r", study: "stu-1", label: "raw", vals: map[string]string{"Modality": "MR", "ContrastBolusAgent": "Omnipaque 350"}}}
	e.extraTenant(5, received, tenant.ProfileRef{})
	for _, c := range []struct {
		cond   string
		all    []string
		masked []string
	}{
		{`ContrastBolusAgent == "Omnipaque 350"`, []string{"pat-a/stu-1/t1", "pat-r/stu-1/raw"}, []string{"pat-a/stu-1/t1"}},
		{`Modality == "MR" and not ContrastBolusAgent == "Gadovist"`, []string{"pat-a/stu-1/t1", "pat-r/stu-1/raw"}, []string{"pat-a/stu-1/t1"}},
		{`Modality == "MR" and ContrastBolusAgent absent`, nil, nil},
	} {
		for _, hide := range []bool{false, true} {
			q := tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition(c.cond), Hide: hide, Now: T0}
			_, got := e.searchAll(q, 100)
			slices.Sort(got)
			want := c.all
			if hide {
				want = c.masked
			}
			if !slices.Equal(got, want) {
				e.Errorf("%q (hidden %v) finds %v, want %v", c.cond, hide, got, want)
			}
		}
	}
}

// setExtraRows makes archive commit each series of setupTwo with the row
// read from a header (search.ExtractJSON) holding its values in
// searchRowsOfTwo and a contrast agent of its own, so the extra attributes
// are written from the header as the archive step writes them. It returns
// the rows by Series Instance UID, as archive numbers the series.
func (e *cenv) setExtraRows() map[string]search.Row {
	agents := map[[2]int]string{{1, 0}: "Omnipaque 350", {1, 1}: "Gadovist", {2, 0}: "Visipaque"}
	bases := map[int]int{1: 0, 2: 10000}
	uid := func(studyUID, series int) string { return uidOf(2, studyUID*100+series) }
	rows := map[string]search.Row{}
	for k, vals := range searchRowsOfTwo {
		with := maps(vals)
		with["ContrastBolusAgent"] = agents[k]
		rows[uid(k[0], k[1])] = search.ExtractJSON(e.headerOf(with), uidOf(3, bases[k[0]]+1000*k[1]))
	}
	e.rows = func(studyUID, series int) search.Row {
		return rows[uid(studyUID, series)]
	}
	return rows
}

// testSearchExtraFollowsCorrections guards an extra attribute's rows through
// the corrections: an edit changes the values a search finds and its undo
// gives the old ones back; a delete takes the series' rows to the hidden
// table, out of every search, and its undo puts them back; a purge leaves no
// row of the series in either table.
func testSearchExtraFollowsCorrections(e *penv, h SearchHooks) {
	c := cenvOf(e)
	_, _, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	c.setExtraRows()
	c.setupTwo()
	s1, s2, s3 := "pat-01/stu-1/ser-"+uidOf(2, 100), "pat-01/stu-1/ser-"+uidOf(2, 101), "pat-01/stu-2/ser-"+uidOf(2, 200)
	e.wantExtraFound("archived", `ContrastBolusAgent == "Omnipaque 350"`, s1)
	e.wantExtraFound("archived", `ContrastBolusAgent present`, s1, s2, s3)

	// An edit of study 2's series, and its undo.
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2", Series: "ser-" + uidOf(2, 200)}
	ed, targets, err := c.prepareEdit(target, 500)
	e.ok("PrepareCorrection of an edit", err)
	cc := tenant.CorrectionCommit{ID: ed.ID, Now: at(510), Grace: grace, Manifests: map[string]tenant.SHA256{}, Search: map[string]search.Row{}}
	for i, t := range targets {
		cc.Edits = append(cc.Edits, tenant.EditWritten{UID: t.UID, SHA256: sum(8000 + i), Size: 900, Line: []byte(`{"new":"` + t.UID + `"}`)})
		cc.Manifests[t.SeriesUID] = sum(9000)
	}
	cc.Search[targets[0].SeriesUID] = search.ExtractJSON(e.headerOf(map[string]string{"Modality": "CT", "ContrastBolusAgent": "Ultravist"}), targets[0].UID)
	got, err := e.p.CommitCorrection(e.ctx, cc)
	e.ok("CommitCorrection of an edit", err)
	if got.State != record.StateCommitted {
		e.Fatalf("a published edit is %s", got.State)
	}
	e.wantExtraFound("edited", `ContrastBolusAgent == "Ultravist"`, s3)
	e.wantExtraFound("edited", `ContrastBolusAgent == "Visipaque"`)
	_, err = c.editsOf().BeginEditUndo(e.ctx, ed.ID, "the values were right", at(520), e.audit(), nil)
	e.ok("BeginEditUndo", err)
	manifests := map[string]tenant.SHA256{}
	for _, t := range targets {
		manifests[t.SeriesUID] = sum(9710)
	}
	_, err = c.editsOf().UndoEdit(e.ctx, tenant.EditUndo{ID: ed.ID, Now: at(530), Manifests: manifests})
	e.ok("UndoEdit", err)
	e.wantExtraFound("the edit undone", `ContrastBolusAgent == "Visipaque"`, s3)
	e.wantExtraFound("the edit undone", `ContrastBolusAgent == "Ultravist"`)

	// A delete of one series, undone; then of its study, purged.
	d := c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: "ser-" + uidOf(2, 100)}, 600)
	c.commit(d.ID, 610, nil)
	e.wantExtraFound("a series deleted", `ContrastBolusAgent present`, s2, s3)
	if n := e.extraRows(h, search.HiddenPrefix+search.ExtraTable, 1); n != "1" {
		e.Errorf("a series deleted: the hidden table holds %s rows, want its one", n)
	}
	_, err = e.p.UndoCorrection(e.ctx, d.ID, "the wrong series", at(620), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantExtraFound("the delete undone", `ContrastBolusAgent == "Omnipaque 350"`, s1)
	if n := e.extraRows(h, search.HiddenPrefix+search.ExtraTable, 1); n != "0" {
		e.Errorf("the delete undone: the hidden table holds %s rows", n)
	}
	d = c.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, 700)
	c.commit(d.ID, 710, nil)
	c.purgeNow(d.ID, 800)
	e.wantExtraFound("a study purged", `ContrastBolusAgent present`, s3)
	for _, table := range []string{search.ExtraTable, search.HiddenPrefix + search.ExtraTable} {
		if n := text(h.Select(e.T, e.p, `SELECT count(*) FROM `+table+` WHERE series_id NOT IN (SELECT id FROM series)`)[0][0]); n != "0" {
			e.Errorf("a study purged: %s holds %s rows of no series held", table, n)
		}
	}
}

// testSearchExtraThroughARebuild guards an extra attribute's rows through a
// rebuild that replaces the catalog: each series is given the values read
// from the header its shadow row was read from, a value the old rows held
// otherwise is not kept, and the attribute answers as before.
func testSearchExtraThroughARebuild(e *penv, h SearchHooks) {
	c := cenvOf(e)
	_, _, err := e.addExtra("sx-1", "ContrastBolusAgent")
	e.ok("AddSearchExtra", err)
	rows := c.setExtraRows()
	c.setupTwo()
	s1 := "pat-01/stu-1/ser-" + uidOf(2, 100)
	h.Exec(e.T, e.p, `UPDATE `+search.ExtraTable+` SET value = 'stale', folded = 'stale'`)
	e.wantExtraFound("changed by hand", `ContrastBolusAgent == "stale"`, s1, "pat-01/stu-1/ser-"+uidOf(2, 101), "pat-01/stu-2/ser-"+uidOf(2, 200))
	r := &renv{senv: c.senv}
	if h.Scratch != nil {
		r.scratch = h.Scratch(e.T)
	}
	shadow := r.liveSeries()
	for i := range shadow {
		shadow[i].series.Search = rows[shadow[i].series.SeriesUID]
	}
	r.createRebuild("rb-1", tenant.RebuildReplace)
	w := r.claimRebuild(at(1000))
	r.build(w, shadow, 2)
	_, err = e.p.ActivateCatalog(e.ctx, w.Fence(), at(1100))
	e.ok("ActivateCatalog", err)
	e.wantExtraFound("rebuilt", `ContrastBolusAgent == "stale"`)
	e.wantExtraFound("rebuilt", `ContrastBolusAgent == "Omnipaque 350"`, s1)
	if n := e.extraRows(h, search.ExtraTable, 1); n != "3" {
		e.Errorf("after the rebuild the table holds %s rows, want the 3 series' one each", n)
	}
}

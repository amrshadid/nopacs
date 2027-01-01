// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// studySpec is one study the catalog tests archive: its receiver, labels,
// time (seconds after T0, the commit time of its first series; each next
// series is a second later), study date and series.
type studySpec struct {
	receiver, patient, study string
	studyUID, at             int
	date                     string
	seriesList               []seriesSpec
	// profile is the profile version its instances record; the zero ref
	// archives them as received.
	profile tenant.ProfileRef
	// route is what the routing chose for its reception, kept when it is
	// identified; the zero route chose nothing of its own.
	route tenant.ReceptionRoute
}

// seriesSpec is one series of a studySpec: its label, header values and
// instance count.
type seriesSpec struct {
	label, modality, description string
	number                       int32
	hasNumber                    bool
	instances                    int
	// row is the search row the series is committed with; the zero row for
	// none.
	row search.Row
	// judged is the record of defacing the series is committed with; nil
	// for none.
	judged *tenant.SeriesDefacing
}

// seriesOf returns the Series Instance UID of series i of study.
func seriesOf(studyUID, i int) string { return uidOf(2, studyUID*10+i) }

// instanceOf returns the SOP Instance UID of instance k of series i of study.
func instanceOf(studyUID, i, k int) string { return uidOf(3, studyUID*1000+i*100+k) }

// archiveStudy archives a study as the archive step would: a reception at
// the spec's receiver records the files of every series, is identified with
// the spec's labels on storage "store", claims each series' instances and
// commits each series with its values. It returns the reception, left
// identified.
func (e *penv) archiveStudy(s studySpec) tenant.Reception {
	e.Helper()
	r, _, err := e.p.OpenReception(e.ctx, s.receiver, uidOf(1, s.studyUID), e.id("rc"), at(s.at-5))
	e.ok("OpenReception", err)
	var files []tenant.ReceivedFile
	for i, sc := range s.seriesList {
		for k := range sc.instances {
			uid := instanceOf(s.studyUID, i, k)
			files = append(files, tenant.ReceivedFile{
				ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(s.studyUID, i), StudyUID: r.StudyUID,
				SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1",
				Size: int64(500 + s.studyUID*10 + i*3 + k), SHA256: sum(s.studyUID*1000 + i*100 + k), Incoming: fmt.Sprintf("%s/%s.dcm", r.ID, uid),
				Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"}, Association: "assoc1",
			})
		}
	}
	_, err = e.p.AddReceivedFiles(e.ctx, files, at(s.at-4), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(s.at - 3)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(s.at - 2),
		PatientLabel: s.patient, StudyLabel: s.study, Storage: "store", Route: s.route}, nil)
	e.ok("StepReception identify", err)
	for i, sc := range s.seriesList {
		var part []tenant.ReceivedFile
		for _, f := range files {
			if f.SeriesUID == seriesOf(s.studyUID, i) {
				part = append(part, f)
			}
		}
		e.row, e.judged = sc.row, sc.judged
		e.commitValuesWith(s.profile, r, label.Path{Patient: s.patient, Study: s.study, Series: sc.label}, s.at+i,
			tenant.SeriesValuesOf(s.date, sc.modality, sc.description, numberText(sc)), part)
		e.row, e.judged = search.Row{}, nil
	}
	return r
}

// numberText returns a series spec's series number as a header holds it.
func numberText(sc seriesSpec) string {
	if !sc.hasNumber {
		return ""
	}
	return fmt.Sprint(sc.number)
}

// commitValues claims files of one series for r and commits those claimed
// into the series at path, with the values, at T0 plus seconds.
func (e *penv) commitValues(r tenant.Reception, path label.Path, seconds int, v tenant.SeriesValues, files []tenant.ReceivedFile) {
	e.commitValuesWith(tenant.ProfileRef{}, r, path, seconds, v, files)
}

// commitValuesWith is commitValues with the instances recording the profile
// version given, none for the zero ref (archived as received).
func (e *penv) commitValuesWith(profile tenant.ProfileRef, r tenant.Reception, path label.Path, seconds int, v tenant.SeriesValues, files []tenant.ReceivedFile) {
	e.Helper()
	claims := make([]tenant.InstanceClaim, len(files))
	for i, f := range files {
		claims[i] = claimOf(f)
	}
	answers, err := e.p.ClaimInstances(e.ctx, r.ID, claims, at(seconds), nil)
	e.ok("ClaimInstances", err)
	c := tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: files[0].SeriesUID, PatientLabel: path.Patient,
		StudyLabel: path.Study, SeriesLabel: path.Series, Storage: "store", ManifestSHA256: sum(seconds + 7000), Values: v, Search: e.row, Defacing: e.judged, At: at(seconds)}
	for i, f := range files {
		if k := answers[i].Kind; k != tenant.ClaimedNow && k != tenant.ClaimedBefore {
			continue
		}
		key, err := layout.InstanceKey(path, f.SOPInstanceUID)
		e.ok("InstanceKey", err)
		c.Instances = append(c.Instances, tenant.ConfirmedInstance{SOPInstanceUID: f.SOPInstanceUID, Key: key, Length: f.Size,
			Size: f.Size, ArchivedSHA256: f.SHA256, CRC32: fixtureCRC32(f), Profile: profile})
	}
	if len(c.Instances) == 0 {
		return
	}
	_, err = e.p.CommitSeries(e.ctx, c)
	e.ok("CommitSeries", err)
}

// fixtureCRC32 is the CRC-32 the fixture commits a file with: known and
// taken from the file's checksum when its size is even, unknown when odd,
// so both kinds are in every catalog the tests build.
func fixtureCRC32(f tenant.ReceivedFile) tenant.CRC32 {
	if f.Size%2 != 0 {
		return tenant.CRC32{}
	}
	return tenant.KnownCRC32(binary.BigEndian.Uint32(f.SHA256[:4]))
}

// catalogStudies are the catalog tests' tenant: three patients (one whose
// label has capitals), four studies through two receivers, six series of
// four modalities, one series with no description or number and one study
// with no study date, and a description outside ASCII.
var catalogStudies = []studySpec{
	{receiver: "recv-a", patient: "pat-a", study: "stu-1", studyUID: 1, at: 10, date: "20200105", seriesList: []seriesSpec{
		{label: "ser-t1", modality: "MR", description: "T1 MPRAGE", number: 3, hasNumber: true, instances: 3},
		{label: "ser-loc", modality: "MR", description: "Localizer", number: 1, hasNumber: true, instances: 2}}},
	{receiver: "recv-b", patient: "pat-a", study: "stu-2", studyUID: 2, at: 20, date: "20210301", seriesList: []seriesSpec{
		{label: "ser-ct", modality: "CT", description: "Abdomen", number: 2, hasNumber: true, instances: 2}}},
	{receiver: "recv-a", patient: "Pat-B", study: "Stu-X", studyUID: 3, at: 30, seriesList: []seriesSpec{
		{label: "ser-sr", modality: "SR", instances: 1},
		{label: "ser-dwi", modality: "MR", description: "dwi b1000", number: 7, hasNumber: true, instances: 4}}},
	{receiver: "recv-b", patient: "pat-c", study: "stu-1", studyUID: 4, at: 40, date: "20200105", seriesList: []seriesSpec{
		{label: "ser-pt", modality: "PT", description: "PET Äbrain", number: -5, hasNumber: true, instances: 2}}},
}

// catalogTenant adds the receivers and storage and archives catalogStudies.
func (e *penv) catalogTenant() {
	e.Helper()
	e.createReceiver("recv-a", "store", 11112)
	e.createReceiver("recv-b", "store", 11113)
	for _, s := range catalogStudies {
		e.archiveStudy(s)
	}
}

// patientLabels returns the labels of a page of patients.
func patientLabels(items []tenant.CatalogPatient) []string {
	out := []string{}
	for _, s := range items {
		out = append(out, s.Label)
	}
	return out
}

// studyPaths returns "patient/study" of each study.
func studyPaths(items []tenant.CatalogStudy) []string {
	out := []string{}
	for _, s := range items {
		out = append(out, s.PatientLabel+"/"+s.Label)
	}
	return out
}

// seriesPaths returns "patient/study/series" of each series.
func seriesPaths(items []tenant.CatalogSeries) []string {
	out := []string{}
	for _, s := range items {
		out = append(out, s.PatientLabel+"/"+s.StudyLabel+"/"+s.Label)
	}
	return out
}

// catalogPages reads a catalog list a page of limit at a time until its
// last page, failing if a page is longer than limit or a page's total
// differs from the first's, and returns every row and the first page's
// total.
func catalogPages[T any](e *penv, limit int, list func(master.Page) (tenant.CatalogPage[T], error)) ([]T, *int64) {
	e.Helper()
	var out []T
	var total *int64
	page := master.Page{Limit: limit}
	for n := 0; ; n++ {
		p, err := list(page)
		e.ok("list", err)
		if len(p.Items) > limit {
			e.Fatalf("a page of limit %d has %d rows", limit, len(p.Items))
		}
		if n == 0 {
			total = p.Total
		} else if (total == nil) != (p.Total == nil) || (total != nil && *total != *p.Total) {
			e.Errorf("page %d's total is %v, the first page's %v: a total is the same on every page", n, p.Total, total)
		}
		out = append(out, p.Items...)
		if p.Next == "" {
			return out, total
		}
		if n > 10000 {
			e.Fatalf("a list did not end; its last page held %d rows", len(p.Items))
		}
		page.Cursor = p.Next
	}
}

// wantList fails unless got is want.
func (e *penv) wantList(what string, got, want []string) {
	e.Helper()
	if !slices.Equal(got, want) {
		e.Errorf("%s: %q, want %q", what, got, want)
	}
}

// wantTotal fails unless total is want, or nil when want is negative.
func (e *penv) wantTotal(what string, total *int64, want int64) {
	e.Helper()
	switch {
	case want < 0 && total != nil:
		e.Errorf("%s: total %d, want none: only a running total answers a count", what, *total)
	case want >= 0 && (total == nil || *total != want):
		e.Errorf("%s: total %v, want %d", what, total, want)
	}
}

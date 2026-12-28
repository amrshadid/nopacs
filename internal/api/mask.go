// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"
	"strings"
	"time"

	dicomtag "github.com/amrshadid/go-dicom/tag"
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A tenant's mask decides what a masked key is shown of the series archived
// as received, whose values are the sender's originals. With the mask off (the
// default) such a key is answered as before: those rows are left out of its
// searches and their values withheld in the catalog. With the mask on, the
// rows are answered with what the Basic Application Level Confidentiality
// Profile keeps (PS3.15 E.1.1, Table E.1-1 code K, such as Modality), and what
// the options the tenant ticked keep (the columns of the same table), every
// other value withheld; UIDs stay withheld. A series a profile de-identified
// at reception is answered as it is: the mask is never applied twice.
//
// A search reads the true values and answers them masked, so its conditions,
// orders and facets may name only the fields the mask shows; a count or a
// facet value of fewer than maskFloor patients is answered as "fewer than",
// and a key's searches with a condition are bounded per hour.

// maskFloor is the fewest patients a masked count or facet value is answered
// for: under it the answer says "fewer than maskFloor" in place of the
// number. It keeps a count, and a facet's count of a value, from telling
// how many patients a small group holds; it does not hide the rows a search
// answers, which a caller may count on its pages, so a search that names
// one patient's shown values still answers whether such rows are held.
const maskFloor = 5

// The attributes the catalog reads from a series' files, each by its PS3.6
// keyword in the DICOM library's dictionary.
var (
	tagStudyDate         = keywordTag("StudyDate")
	tagStationAETitle    = keywordTag("StationAETitle")
	tagModality          = keywordTag("Modality")
	tagSeriesDescription = keywordTag("SeriesDescription")
	tagPatientID         = keywordTag("PatientID")
	tagSeriesNumber      = keywordTag("SeriesNumber")
	tagInstanceNumber    = keywordTag("InstanceNumber")
	tagSOPClassUID       = keywordTag("SOPClassUID")
)

// keywordTag returns the tag of a PS3.6 keyword, from the DICOM library's
// dictionary.
func keywordTag(keyword string) uint32 {
	return uint32(dicomtag.GlobalDictionary().GetByKeyword(keyword))
}

// readMask is a tenant's mask as it applies to one request of a masked key.
type readMask struct {
	// boxes are the options the tenant ticked.
	boxes []profile.MaskBox
	// exact says the lookup of one patient by its whole identifier is
	// allowed (mask.exact-lookup).
	exact bool
	// perHour bounds the key's searches with a condition.
	perHour int64
	// tenant names the tenant, for the command a refusal gives.
	tenant string
	// shift is the key's secret the dates are moved by, with
	// modified-dates ticked; nil otherwise.
	shift []byte
}

// maskFor returns the mask that applies to d's request on the tenant of st,
// or nil when d is not a masked key or the tenant's mask is off: the
// request is then answered as before.
func (c *core) maskFor(ctx context.Context, d access.Decision, st tenant.Store, tenantName string) (*readMask, error) {
	if !d.Masked() || st == nil {
		return nil, nil
	}
	v := c.values().OnTenant(st)
	on, err := v.Mask(ctx)
	if err != nil || !on {
		return nil, err
	}
	names, err := v.MaskKeep(ctx)
	if err != nil {
		return nil, err
	}
	m := &readMask{tenant: tenantName}
	for _, n := range names {
		m.boxes = append(m.boxes, profile.MaskBox(n))
	}
	if m.exact, err = v.MaskExactLookup(ctx); err != nil {
		return nil, err
	}
	if m.perHour, err = v.MaskSearchesPerHour(ctx); err != nil {
		return nil, err
	}
	if m.ticked(profile.MaskModifiedDates) {
		if c.keys == nil {
			return nil, fault.New(fault.Internal, "the mask moves dates by a secret, and no installation key is loaded")
		}
		// The shift is the key's own on the tenant: two keys are shown
		// the same patient's dates moved by different numbers of days,
		// so two outside services cannot line their answers up.
		ref, ok := d.Tenant()
		id := tenantName
		if ok && ref.ID != "" {
			id = ref.ID
		}
		if m.shift, err = c.keys.MaskShiftSecret([]byte(id + "\x00" + keyOf(d))); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// maskApplies reports whether a masked key's request on the tenant of st is
// answered under the tenant's mask.
func (c *core) maskApplies(ctx context.Context, d access.Decision, st tenant.Store) (bool, error) {
	if !d.Masked() || st == nil {
		return false, nil
	}
	return c.values().OnTenant(st).Mask(ctx)
}

// keeps reports whether the mask m shows the attribute t as received; false
// when m is nil.
func (m *readMask) keeps(t uint32) bool {
	return m != nil && m.attribute(t) == profile.MaskKept
}

// timeFilter returns the refusal of a list that filters by the times the
// archive keeps (set), when the mask withholds or moves them: the rows a
// range of times keeps would tell the times of the rows archived as
// received. nil when m is nil or shows dates as they are.
func (m *readMask) timeFilter(set bool) error {
	if m == nil || !set || m.dates() == profile.MaskKept {
		return nil
	}
	return fault.New(fault.Denied, "start_time, end_time and changed_since may not be given by this key: the tenant's mask "+
		"withholds or moves the times series archived as received reached the archive, and the rows a range of them keeps would tell them; "+
		"list without them, or with a key that is not masked")
}

// ticked reports whether the tenant ticked b.
func (m *readMask) ticked(b profile.MaskBox) bool {
	for _, x := range m.boxes {
		if x == b {
			return true
		}
	}
	return false
}

// attribute returns what the mask shows of the attribute t. A value the
// table says is cleaned (code C on free text) is withheld: cleaning removes
// the identifying values the file holds, and a read of the catalog does not
// hold them all (an address or a birth date the search tables do not keep),
// so it could not remove them; only a profile at reception cleans text.
func (m *readMask) attribute(t uint32) profile.MaskShow {
	s := profile.MaskAttribute(t, m.boxes)
	if s == profile.MaskCleaned {
		return profile.MaskHidden
	}
	return s
}

// show returns what the mask shows of the field f: a catalog field the
// archive makes (a label, a topic, a receiver's name) is kept; the time a
// row was archived is a date (dates); the study date is the attribute's; a UID, the sender's AE title and
// any field not known here are withheld; an attribute is shown when it and
// every sequence its path goes through are, and never when its path names
// a private creator (PS3.15 E.3.10: private attributes are removed by the
// Basic Profile).
func (m *readMask) show(f query.Field) profile.MaskShow {
	if f.Catalog != "" {
		switch f.Catalog {
		case "patient.label", "study.label", "series.label", "study.receiver", "called_ae", search.TopicField:
			return profile.MaskKept
		case "patient.created", "study.created", "series.created":
			return m.dates()
		case "study.date":
			return m.attribute(tagStudyDate)
		case "calling_ae":
			return m.attribute(tagStationAETitle)
		}
		return profile.MaskHidden
	}
	if len(f.Path) == 0 {
		return profile.MaskHidden
	}
	last := len(f.Path) - 1
	for i, s := range f.Path {
		if s.Creator != "" {
			return profile.MaskHidden
		}
		if i < last && m.attribute(s.Tag) != profile.MaskKept {
			return profile.MaskHidden
		}
	}
	return m.attribute(f.Path[last].Tag)
}

// shiftDays is how many days the mask moves the dates of the patient
// labeled patient back for this key: the engine's own shift (ShiftDays) of
// the patient's archive label by the key's secret, so every date of one
// patient moves by the same days and their order is kept.
func (m *readMask) shiftDays(patient string) int {
	return engine.ShiftDays(m.shift, patient, profile.DefaultDateShiftDays)
}

// shiftDate returns v, a date as the catalog or a search table writes it
// ("YYYYMMDD" or "YYYY-MM-DD", alone or at the start of a date and time),
// moved back by the patient's shift by the rule a profile moves it by
// (engine.ShiftDate), in the same form; "" when v is not such a date, so a
// value that cannot be moved is withheld, never shown.
func (m *readMask) shiftDate(patient, v string) string {
	dashed := len(v) >= 10 && v[4] == '-' && v[7] == '-'
	var date, rest string
	switch {
	case dashed:
		date, rest = v[:4]+v[5:7]+v[8:10], v[10:]
	case len(v) >= 8:
		date, rest = v[:8], v[8:]
	default:
		return ""
	}
	out, err := engine.ShiftDate(date, m.shiftDays(patient))
	if err != nil {
		return ""
	}
	if dashed {
		out = out[:4] + "-" + out[4:6] + "-" + out[6:]
	}
	return out + rest
}

// dates returns what the mask shows of a date that is no attribute's: the
// time the archive took a row in, or last changed it, which is near the
// day it was made and would tell a withheld date, or a moved date's shift.
// It is kept with full dates, moved with modified dates, withheld
// otherwise.
func (m *readMask) dates() profile.MaskShow {
	switch {
	case m.ticked(profile.MaskFullDates):
		return profile.MaskKept
	case m.ticked(profile.MaskModifiedDates):
		return profile.MaskShifted
	}
	return profile.MaskHidden
}

// when returns t, a time the archive kept of a row of the patient labeled
// patient, as the mask shows it (dates): kept, moved back by the patient's
// shift with its time of day kept, or zero (withheld).
func (m *readMask) when(patient string, t time.Time) time.Time {
	switch m.dates() {
	case profile.MaskKept:
		return t
	case profile.MaskShifted:
		if t.IsZero() {
			return t
		}
		return t.AddDate(0, 0, -m.shiftDays(patient))
	}
	return time.Time{}
}

// patient masks s, a patient's row, in place: its times. A patient's row
// holds no flag of its own, so its times are masked whatever its series.
func (m *readMask) patient(s *tenant.CatalogPatient, labelsOnly bool) {
	s.Created, s.Updated = m.when(s.Label, s.Created), m.when(s.Label, s.Updated)
	if labelsOnly {
		s.Created, s.Updated = time.Time{}, time.Time{}
	}
}

// value returns v, a value of a field the mask shows as s, as the mask shows
// it for the patient labeled patient: kept, moved or "" (withheld).
func (m *readMask) value(s profile.MaskShow, patient, v string) string {
	switch s {
	case profile.MaskKept:
		return v
	case profile.MaskShifted:
		return m.shiftDate(patient, v)
	}
	return ""
}

// study masks s, a study with a series archived as received, in place. With
// labelsOnly (the answer to an exact lookup) nothing read from its files is
// kept.
func (m *readMask) study(s *tenant.CatalogStudy, labelsOnly bool) {
	s.StudyUID = ""
	s.Created, s.Updated = m.when(s.PatientLabel, s.Created), m.when(s.PatientLabel, s.Updated)
	// A study's place among its patient's studies by date tells the order
	// of its dates; with a date box the order is shown (a shift is one per
	// patient, so moved dates keep it).
	if labelsOnly || m.dates() == profile.MaskHidden {
		s.VisitIndex = 0
	}
	if labelsOnly {
		s.Created, s.Updated = time.Time{}, time.Time{}
	}
	s.StudyDate = m.value(m.attribute(tagStudyDate), s.PatientLabel, s.StudyDate)
	if labelsOnly || m.attribute(tagModality) != profile.MaskKept {
		s.Modalities = nil
	}
	if labelsOnly || !m.keeps(tagStudyDescription) {
		s.Description = ""
	}
	if labelsOnly {
		s.StudyDate = ""
	}
}

// series masks s, a series archived as received, in place.
func (m *readMask) series(s *tenant.CatalogSeries, labelsOnly bool) {
	s.SeriesUID = ""
	s.Attributes = m.attributes(s.Attributes, labelsOnly)
	s.Created, s.Updated = m.when(s.PatientLabel, s.Created), m.when(s.PatientLabel, s.Updated)
	if labelsOnly {
		s.Created, s.Updated = time.Time{}, time.Time{}
	}
	s.Values.StudyDate = m.value(m.attribute(tagStudyDate), s.PatientLabel, s.Values.StudyDate)
	if labelsOnly || m.attribute(tagModality) != profile.MaskKept {
		s.Values.Modality = ""
	}
	if labelsOnly || m.attribute(tagSeriesDescription) != profile.MaskKept {
		s.Values.SeriesDescription = ""
	}
	if labelsOnly || m.attribute(tagSeriesNumber) != profile.MaskKept {
		s.Values.SeriesNumber, s.Values.HasSeriesNumber = 0, false
	}
	if labelsOnly {
		s.Values.StudyDate = ""
	}
}

// instance masks s, an instance of a series archived as received, in place.
func (m *readMask) instance(s *tenant.SearchInstance, labelsOnly bool) {
	s.SeriesUID, s.SOPInstanceUID = "", ""
	s.Archived = m.when(s.PatientLabel, s.Archived)
	if labelsOnly {
		s.Archived = time.Time{}
	}
	if labelsOnly || m.attribute(tagSOPClassUID) != profile.MaskKept {
		s.SOPClassUID = ""
	}
	if labelsOnly || m.attribute(tagInstanceNumber) != profile.MaskKept {
		s.InstanceNumber, s.HasInstanceNumber = 0, false
	}
}

// values masks v, the values of a row of the patient labeled patient, in
// place: a field the mask withholds is removed, a date it moves is moved.
func (m *readMask) values(patient string, v tenant.SearchValues) {
	for name, vals := range v {
		f, err := query.ParseField(name)
		s := profile.MaskHidden
		if err == nil {
			s = m.show(f)
		}
		if s == profile.MaskHidden {
			delete(v, name)
			continue
		}
		out := make([]string, 0, len(vals))
		for _, x := range vals {
			if x = m.value(s, patient, x); x != "" {
				out = append(out, x)
			}
		}
		if len(out) == 0 {
			delete(v, name)
			continue
		}
		v[name] = out
	}
}

// asReceived reports, through a cache of one request, whether the series
// at path was archived as received.
type asReceived struct {
	p     tenant.Pipeline
	known map[label.Path]bool
}

// series returns whether the series at path holds an instance archived as
// received. A series that can no longer be read (deleted since the page was
// read) counts as one, so its values are masked, never shown.
func (a *asReceived) series(ctx context.Context, path label.Path) (bool, error) {
	if v, ok := a.known[path]; ok {
		return v, nil
	}
	s, err := a.p.CatalogSeries(ctx, path)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		s.AsReceived = true
	case err != nil:
		return false, err
	}
	if a.known == nil {
		a.known = map[label.Path]bool{}
	}
	a.known[path] = s.AsReceived
	return s.AsReceived, nil
}

// page masks a page of a search in place: the rows archived as received
// and their values. A patient's values are masked whatever its series: a
// patient's row holds no flag of its own, and masking a de-identified value
// only withholds it.
func (m *readMask) page(ctx context.Context, a *asReceived, res *tenant.SearchResult, labelsOnly bool) error {
	vals := func(i int, patient string) {
		if i >= len(res.Values) || res.Values[i] == nil {
			return
		}
		m.values(patient, res.Values[i])
		if labelsOnly {
			for name := range res.Values[i] {
				if name != "patient.label" && name != "study.label" && name != "series.label" {
					delete(res.Values[i], name)
				}
			}
		}
	}
	for i := range res.Patients {
		m.patient(&res.Patients[i], labelsOnly)
		vals(i, res.Patients[i].Label)
	}
	for i := range res.Studies {
		if s := &res.Studies[i]; s.AsReceived {
			m.study(s, labelsOnly)
			vals(i, s.PatientLabel)
		}
	}
	for i := range res.Series {
		if s := &res.Series[i]; s.AsReceived {
			m.series(s, labelsOnly)
			vals(i, s.PatientLabel)
		}
	}
	for i := range res.Instances {
		s := &res.Instances[i]
		got, err := a.series(ctx, label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.SeriesLabel})
		if err != nil {
			return err
		}
		if got {
			m.instance(s, labelsOnly)
			vals(i, s.PatientLabel)
		}
	}
	return nil
}

// notice returns what the answer says of the mask: what it changed, the
// options the tenant ticked, and that the caller's own key reads the values
// as they are.
func (m *readMask) notice() *v1.MaskNotice {
	n := &v1.MaskNotice{Changes: []string{
		"series archived as received are answered with the values the tenant's mask shows; series de-identified at reception are answered as they are",
		"names, identifiers, addresses and every other value that identifies a patient are withheld, and so is any text, UID or date the de-identification table does not name",
		"UIDs are withheld: rows are named by their labels",
	}}
	if m.ticked(profile.MaskDescriptors) {
		n.Changes = append(n.Changes, "free text (descriptions, protocol names) stays withheld although descriptors is ticked: "+
			"this version does not clean text on read, and only a profile at reception cleans it")
	} else {
		n.Changes = append(n.Changes, "free text (descriptions, protocol names) is withheld")
	}
	switch {
	case m.ticked(profile.MaskFullDates):
		n.Changes = append(n.Changes, "dates, and the times rows were archived and changed, are shown as they are")
	case m.ticked(profile.MaskModifiedDates):
		n.Changes = append(n.Changes, "dates, and the times rows were archived and changed, are moved back by a number of days that is the same for every date of a patient "+
			"and is this key's own; times of day are kept; a search may not compare, order or facet by a date or an archive time, nor a list filter by a range of archive times")
	default:
		n.Changes = append(n.Changes, "dates, times, the times rows were archived and changed, and a study's place among its patient's visits are withheld; "+
			"a search may not name them, nor a list filter by a range of archive times")
	}
	if !m.ticked(profile.MaskPatientCharacteristics) {
		n.Changes = append(n.Changes, "the patient's sex, age, size and weight are withheld")
	}
	if !m.ticked(profile.MaskDeviceIdentity) {
		n.Changes = append(n.Changes, "the names of the equipment and its station are withheld")
	}
	n.Changes = append(n.Changes,
		"a count, or a facet's count of a value, of fewer than "+strconv.Itoa(maskFloor)+" patients is answered as fewer than "+strconv.Itoa(maskFloor)+
			" (such facet values follow the others, by value); the rows a search answers are not hidden by it",
		"a search may not name a field the mask withholds, and this key may make "+strconv.FormatInt(m.perHour, 10)+" searches with a condition an hour")
	for _, b := range m.boxes {
		if b != profile.MaskDescriptors {
			n.Kept = append(n.Kept, string(b))
		}
	}
	n.Text = "This key is masked and the tenant's mask is on: its answers show only what the mask keeps of series archived as received. " +
		"A key that is not masked, with a grant on the tenant, reads the values as they are."
	return n
}

// noticeText returns the notice as one line of text, for a header.
func (m *readMask) noticeText() string {
	n := m.notice()
	return n.GetText() + " Changes: " + strings.Join(n.GetChanges(), "; ") + "."
}

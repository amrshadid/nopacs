// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"sort"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The attributes a candidate holds from the catalog, beside the search
// attributes (PS3.4 C.6.1.1, C.6.2.1, C.3-1).
const (
	tagPatientID                     uint32 = 0x00100020
	tagStudyInstanceUID              uint32 = 0x0020000D
	tagStudyDate                     uint32 = 0x00080020
	tagModalitiesInStudy             uint32 = 0x00080061
	tagNumberOfPatientRelatedStudies uint32 = 0x00201200
	tagNumberOfPatientRelatedInst    uint32 = 0x00201204
	tagNumberOfStudyRelatedSeries    uint32 = 0x00201206
	tagNumberOfStudyRelatedInst      uint32 = 0x00201208
	tagNumberOfSeriesRelatedInst     uint32 = 0x00201209
	tagInstanceAvailability          uint32 = 0x00080056
	tagSeriesInstanceUID             uint32 = 0x0020000E
	tagModality                      uint32 = 0x00080060
	tagSeriesNumber                  uint32 = 0x00200011
	tagSeriesDescription             uint32 = 0x0008103E
	tagSOPInstanceUID                uint32 = 0x00080018
	tagSOPClassUID                   uint32 = 0x00080016
	tagInstanceNumber                uint32 = 0x00200013
	tagAvailableTransferSyntax       uint32 = 0x00083002
)

// instanceAvailability is what every instance the catalog holds is: on a
// storage the server reads now (PS3.4 C.4.23.1.1).
const instanceAvailability = "ONLINE"

// The search attributes each level's answer takes from the search tables:
// those of the patient at the patient level; of the patient and the study
// at the study level, as Study Root holds the patient's attributes there
// (C.6.2.1.2); every one at the series level, where the row is the series'
// own. A QIDO-RS search of studies matches the same list.
var (
	patientAttributes = search.PatientAttributes()
	studyAttributes   = search.StudyAttributes()
)

// candidate is the attributes of one row as the archive holds them, the
// data set a query's keys are matched against and its answer is made from.
type candidate map[uint32]string

// set puts a value; an empty one is left out, an attribute the row has no
// value for.
func (c candidate) set(t uint32, v string) {
	if v != "" {
		c[t] = v
	}
}

// setCount puts a count.
func (c candidate) setCount(t uint32, n int64) { c[t] = strconv.FormatInt(n, 10) }

// values puts the search values of the attributes named, each with several
// values joined by "\" (PS3.5 6.4).
func (c candidate) values(v tenant.SearchValues, names []string) {
	for _, name := range names {
		vs := v[name]
		if len(vs) == 0 {
			continue
		}
		if t, ok := attributeTag(name); ok {
			c.set(t, strings.Join(vs, `\`))
		}
	}
}

// setPersonNames puts the names of the attributes tags the candidate holds
// as the archived header has them (personNames). With names nil the header
// could not say, and the search tables' value stays: the same text, so the
// row is matched and answered by it rather than lost.
func (c candidate) setPersonNames(tags []uint32, names map[uint32]string) {
	if names == nil {
		return
	}
	for _, t := range tags {
		if _, had := c[t]; !had {
			continue
		}
		delete(c, t)
		c.set(t, names[t])
	}
}

// allValues puts every search attribute value v holds.
func (c candidate) allValues(v tenant.SearchValues) {
	for _, a := range search.Attributes() {
		c.values(v, []string{a.Keyword})
	}
}

// attributeTag returns the tag of a search attribute's keyword.
func attributeTag(keyword string) (uint32, bool) {
	for _, a := range search.Attributes() {
		if a.Keyword == keyword {
			return a.Tag(), true
		}
	}
	return 0, false
}

// dataset returns the candidate as a data set, each value in its
// attribute's VR by the dictionary, text as UTF-8.
func (c candidate) dataset() *dataset.Dataset {
	ds := dataset.NewDataset()
	tags := make([]uint32, 0, len(c))
	for t := range c {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i] < tags[j] })
	for _, t := range tags {
		vr := dataelem.VR(tag.Tag(t).GetVR())
		if t == tagQueryRetrieveLevel {
			vr = dataelem.CS
		}
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(t), vr, c[t]))
	}
	return ds
}

// patientCandidate returns a patient as a patient: its label as Patient
// ID, its counts, and the patient's attributes of v, the search values of
// one of its series.
func patientCandidate(s tenant.CatalogPatient, v tenant.SearchValues) candidate {
	c := candidate{tagQueryRetrieveLevel: "PATIENT"}
	c.set(tagPatientID, s.Label)
	c.setCount(tagNumberOfPatientRelatedStudies, s.Studies)
	c.setCount(tagNumberOfPatientRelatedInst, s.Instances)
	c.values(v, patientAttributes)
	return c
}

// studyCandidate returns a study as a study: its archived Study
// Instance UID, date, patient's label as Patient ID, modalities and counts
// from the catalog, and the study's attributes of v, the search values of
// one of its series.
func studyCandidate(s tenant.CatalogStudy, v tenant.SearchValues) candidate {
	c := candidate{tagQueryRetrieveLevel: "STUDY"}
	c.set(tagStudyInstanceUID, s.StudyUID)
	c.set(tagStudyDate, s.StudyDate)
	c.set(tagPatientID, s.PatientLabel)
	c.set(tagModalitiesInStudy, strings.Join(s.Modalities, `\`))
	c.setCount(tagNumberOfStudyRelatedSeries, s.Series)
	c.setCount(tagNumberOfStudyRelatedInst, s.Instances)
	c.set(tagInstanceAvailability, instanceAvailability)
	c.values(v, studyAttributes)
	return c
}

// seriesCandidate returns a series as a series: its archived Series Instance
// UID, catalog values and count, every search value of its row, and the
// study and patient it is in, which the identifier names as the keys above.
func seriesCandidate(s tenant.CatalogSeries, v tenant.SearchValues) candidate {
	c := candidate{tagQueryRetrieveLevel: "SERIES"}
	c.allValues(v)
	c.set(tagSeriesInstanceUID, s.SeriesUID)
	c.set(tagModality, s.Values.Modality)
	c.set(tagSeriesDescription, s.Values.SeriesDescription)
	if s.Values.HasSeriesNumber {
		c.set(tagSeriesNumber, strconv.Itoa(int(s.Values.SeriesNumber)))
	}
	c.setCount(tagNumberOfSeriesRelatedInst, s.Instances)
	c.set(tagInstanceAvailability, instanceAvailability)
	c.set(tagPatientID, s.PatientLabel)
	c.set(tagStudyInstanceUID, first(v["study.study_uid"]))
	c.set(tagStudyDate, first(v["study.date"]))
	return c
}

// imageCandidate returns an instance as an image: its archived SOP
// Instance UID, SOP class, Instance Number and stored transfer syntax (read
// from the series' metadata file), over every value of the series it is in,
// so a key of the series a viewer sends at the image level (Modality) is
// answered, and matched, from its series.
func imageCandidate(seriesUID candidate, in tenant.SeriesInstance, line instanceLine) candidate {
	c := make(candidate, len(seriesUID)+6)
	for t, v := range seriesUID {
		c[t] = v
	}
	c[tagQueryRetrieveLevel] = "IMAGE"
	delete(c, tagNumberOfSeriesRelatedInst)
	c.set(tagSOPInstanceUID, in.SOPInstanceUID)
	c.set(tagSOPClassUID, line.sopClass)
	c.set(tagInstanceNumber, line.instanceNumber)
	c.set(tagAvailableTransferSyntax, line.syntax)
	c.set(tagInstanceAvailability, instanceAvailability)
	return c
}

// first returns the first value, or "".
func first(vs []string) string {
	if len(vs) == 0 {
		return ""
	}
	return vs[0]
}

// seriesFields are the search fields a series' row is read with: every
// attribute, and the study's and patient's fields an answer holds.
func seriesFields() []string {
	out := []string{"study.study_uid", "study.date", "patient.label"}
	for _, a := range search.Attributes() {
		out = append(out, a.Keyword)
	}
	return out
}

// satisfies reports whether the candidate holds for every condition, its
// values read as a QIDO-RS search of instances reads a row's: none for an
// attribute it has no value for, several split at "\".
func (c candidate) satisfies(conds []keyCond) (bool, error) {
	if len(conds) == 0 {
		return true, nil
	}
	input := query.Input{Values: func(f query.Field) ([]string, error) {
		v, ok := c[f.Path[len(f.Path)-1].Tag]
		if !ok || v == "" {
			return nil, nil
		}
		return strings.Split(v, `\`), nil
	}}
	for _, k := range conds {
		r, err := query.Eval(k.node, input)
		if err != nil {
			return false, fault.Wrap(fault.Internal, err, "qr: a key cannot be matched on a row")
		}
		if r.Truth != query.True {
			return false, nil
		}
	}
	return true, nil
}

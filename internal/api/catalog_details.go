// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The values a study's and a series' answers take from the search tables
// are read in a batched read for the rows of one answer, before the rows are
// made into messages, so they are withheld and masked by the same code as
// the values the catalog's own rows hold.

// The attributes answered from the search tables, each by its PS3.6 keyword.
var (
	tagStudyDescription      = keywordTag("StudyDescription")
	tagProtocolName          = keywordTag("ProtocolName")
	tagBodyPartExamined      = keywordTag("BodyPartExamined")
	tagManufacturer          = keywordTag("Manufacturer")
	tagImageType             = keywordTag("ImageType")
	tagMagneticFieldStrength = keywordTag("MagneticFieldStrength")
	tagSliceThickness        = keywordTag("SliceThickness")
	tagRepetitionTime        = keywordTag("RepetitionTime")
	tagEchoTime              = keywordTag("EchoTime")
)

// describeStudies fills the description of each study. A study whose mark
// says, at the read of the description, that it holds a series archived as
// received is judged as one, whenever it was listed.
func describeStudies(ctx context.Context, p tenant.StudyReads, items []tenant.CatalogStudy) error {
	ids := make([]string, len(items))
	for i, s := range items {
		ids[i] = s.ID
	}
	got, err := p.CatalogStudyDescriptions(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		if d, ok := got[items[i].ID]; ok {
			items[i].Description = d.Text
			items[i].AsReceived = items[i].AsReceived || d.AsReceived
		}
	}
	return nil
}

// describeSeries fills the attributes of each series, as describeStudies
// fills a study's description.
func describeSeries(ctx context.Context, p tenant.SeriesReads, items []tenant.CatalogSeries) error {
	ids := make([]string, len(items))
	for i, s := range items {
		ids[i] = s.ID
	}
	got, err := p.CatalogSeriesAttributes(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		if a, ok := got[items[i].ID]; ok {
			items[i].Attributes = &a
			items[i].AsReceived = items[i].AsReceived || a.AsReceived
		}
	}
	return nil
}

// writeAttributes puts a series' attributes into its message.
func writeAttributes(m *v1.Series, a *tenant.SeriesAttributes) {
	if a == nil {
		return
	}
	m.ProtocolName, m.BodyPartExamined, m.Manufacturer = a.ProtocolName, a.BodyPartExamined, a.Manufacturer
	m.ImageType = append([]string(nil), a.ImageType...)
	m.MagneticFieldStrength, m.SliceThickness = a.MagneticFieldStrength, a.SliceThickness
	m.RepetitionTime, m.EchoTime = a.RepetitionTime, a.EchoTime
}

// attributes returns the copy of a the mask shows (nil for nil): each value
// is kept only when the mask keeps its attribute, the rule a masked search
// is answered by (show). With labelsOnly none is.
func (m *readMask) attributes(a *tenant.SeriesAttributes, labelsOnly bool) *tenant.SeriesAttributes {
	if a == nil || labelsOnly {
		return nil
	}
	out := &tenant.SeriesAttributes{AsReceived: a.AsReceived}
	if m.keeps(tagProtocolName) {
		out.ProtocolName = a.ProtocolName
	}
	if m.keeps(tagBodyPartExamined) {
		out.BodyPartExamined = a.BodyPartExamined
	}
	if m.keeps(tagManufacturer) {
		out.Manufacturer = a.Manufacturer
	}
	if m.keeps(tagImageType) {
		out.ImageType = a.ImageType
	}
	if m.keeps(tagMagneticFieldStrength) {
		out.MagneticFieldStrength = a.MagneticFieldStrength
	}
	if m.keeps(tagSliceThickness) {
		out.SliceThickness = a.SliceThickness
	}
	if m.keeps(tagRepetitionTime) {
		out.RepetitionTime = a.RepetitionTime
	}
	if m.keeps(tagEchoTime) {
		out.EchoTime = a.EchoTime
	}
	return out
}

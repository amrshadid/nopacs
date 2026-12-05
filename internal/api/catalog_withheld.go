// SPDX-License-Identifier: Apache-2.0

package api

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The catalog holds, beside a series' labels, counts and times, the values
// read from its files: the Study and Series Instance UIDs, the study date,
// the modality, the series description and number. For a series a receiver
// that keeps files as received archived they are the sender's originals,
// and a masked key is refused the same values in the series' metadata and
// downloads (refuseAsReceived). So a masked key reading the catalog is
// answered such a series or study with those values left out and
// values_withheld set; every other caller, and a masked key reading a series
// archived de-identified, gets them.

// originalsFor returns how the catalog's lists treat the rows archived as
// received for the caller of d: for a masked key they never match a filter
// on a value read from the files and sort after the rest in an order by one
// (tenant.OriginalsHidden), so asking which rows match is no way to learn
// the values withheld from their answers.
func originalsFor(d access.Decision) tenant.Originals {
	if d.Masked() {
		return tenant.OriginalsHidden
	}
	return tenant.OriginalsAll
}

// omittedFor returns originalsFor for a list whose rows are answered whole, values
// and all (a DICOMweb search): for a masked key the rows archived as received
// are left out of the list in the query (tenant.OriginalsOmitted), so no page
// is short and no count is off by what was left out.
func omittedFor(d access.Decision) tenant.Originals {
	if d.Masked() {
		return tenant.OriginalsOmitted
	}
	return tenant.OriginalsAll
}

// withholdSeries removes from m the values read from the series' files and
// says so.
func withholdSeries(m *v1.Series) {
	m.SeriesInstanceUid, m.Modality, m.SeriesDescription, m.SeriesNumber = "", "", "", nil
	m.ValuesWithheld = true
}

// withholdStudy removes from m the values read from the study's files
// and says so.
func withholdStudy(m *v1.Study) {
	m.StudyInstanceUid, m.StudyDate, m.Modalities = "", "", nil
	m.ValuesWithheld = true
}

// seriesMessageFor returns s as the contract writes it for the caller: for a
// masked key, without the values of a series archived as received. A series
// whose instances are mixed counts: its values come from whichever file the
// catalog read them from first, which may be the unprotected one. The row
// says whether it was (CatalogSeries.AsReceived), so no instance is read.
func seriesMessageFor(masked bool, s tenant.CatalogSeries) *v1.Series {
	m := seriesMessage(s)
	if masked && s.AsReceived {
		withholdSeries(m)
	}
	return m
}

// studyMessageFor is seriesMessageFor for a study: one with a series archived
// as received counts.
func studyMessageFor(masked bool, s tenant.CatalogStudy) *v1.Study {
	m := studyMessage(s)
	if masked && s.AsReceived {
		withholdStudy(m)
	}
	return m
}

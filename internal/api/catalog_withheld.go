// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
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
// archived de-identified, gets them. While the tenant's mask is off, such a
// key's searches leave those rows out whole, so the catalog answers it their
// counts no more than their values (counts_withheld), and a patient's
// totals, which count them, neither.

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

// withholdSeries removes from m the values read from the series' files,
// and its counts, and says so. A masked key's search leaves such a series
// out whole (tenant.SearchQuery.Hide), so the catalog answers it no more
// than its labels and times: its counts, added up, would be its study's and
// patient's, which are withheld beside it.
func withholdSeries(m *v1.Series) {
	m.SeriesInstanceUid, m.Modality, m.SeriesDescription, m.SeriesNumber = "", "", "", nil
	m.ProtocolName, m.BodyPartExamined, m.Manufacturer, m.ImageType = "", "", "", nil
	m.MagneticFieldStrength, m.SliceThickness, m.RepetitionTime, m.EchoTime = nil, nil, nil, nil
	m.InstanceCount, m.SizeBytes = 0, 0
	m.ValuesWithheld, m.CountsWithheld = true, true
}

// withholdStudy removes from m the values read from the study's files,
// and its counts, and says so, as withholdSeries does for a series.
func withholdStudy(m *v1.Study) {
	m.StudyInstanceUid, m.StudyDate, m.Modalities, m.StudyDescription = "", "", nil, ""
	m.SeriesCount, m.InstanceCount, m.SizeBytes = 0, 0, 0
	m.ValuesWithheld, m.CountsWithheld = true, true
}

// withholdPatientCounts removes from m the totals of a patient a study of
// which was archived as received, and says so: they count that study,
// which a masked key's search leaves out.
func withholdPatientCounts(m *v1.Patient) {
	m.StudyCount, m.InstanceCount, m.SizeBytes = 0, 0, 0
	m.CountsWithheld = true
}

// seriesMessageFor returns s as the contract writes it for the caller: for a
// masked key, without the values of a series archived as received, or with
// those the tenant's mask m shows when it is on (nil when off). A series
// whose instances are mixed counts: its values come from whichever file the
// catalog read them from first, which may be the unprotected one. The row
// says whether it was (CatalogSeries.AsReceived), so no instance is read.
func seriesMessageFor(masked bool, m *readMask, s tenant.CatalogSeries) *v1.Series {
	if m != nil && s.AsReceived {
		m.series(&s, false)
		out := seriesMessage(s)
		out.ValuesWithheld = true
		return out
	}
	out := seriesMessage(s)
	if masked && s.AsReceived {
		withholdSeries(out)
	}
	return out
}

// studyMessageFor is seriesMessageFor for a study: one with a series archived
// as received counts.
func studyMessageFor(masked bool, m *readMask, s tenant.CatalogStudy) *v1.Study {
	if m != nil && s.AsReceived {
		m.study(&s, false)
		out := studyMessage(s)
		out.ValuesWithheld = true
		return out
	}
	out := studyMessage(s)
	if masked && s.AsReceived {
		withholdStudy(out)
	}
	return out
}

// listOriginals returns how a catalog list treats the rows archived as
// received for the caller of d under the tenant's mask m: every row when
// shown says the mask shows each value the list filters or sorts by, so the
// rows that match, and their order, are what the caller could make of the
// answers; the rows after the rest, in label order, otherwise; as
// originalsFor when the mask is off.
func listOriginals(d access.Decision, m *readMask, shown bool) tenant.Originals {
	switch {
	case m == nil:
		return originalsFor(d)
	case shown:
		return tenant.OriginalsAll
	}
	return tenant.OriginalsHidden
}

// patientMessageFor returns s as the contract writes it for the caller:
// under the tenant's mask m (nil when off), with its times as the mask
// shows dates; for a masked key with the mask off, without its totals when
// a study of it was archived as received (withholdPatientCounts).
func patientMessageFor(ctx context.Context, p tenant.StudyReads, masked bool, m *readMask, s tenant.CatalogPatient) (*v1.Patient, error) {
	held := false
	if m == nil && masked {
		var err error
		if held, err = holdsAsReceived(ctx, p, s.Label); err != nil {
			return nil, err
		}
	}
	return patientMessageHeld(masked, m, s, held), nil
}

// patientMessagesFor is patientMessageFor for the rows of a page, which one
// read judges together whatever their number. It is made after the rows were
// read: a patient that can no longer be read (deleted or merged since) is not
// among those without originals, so its totals are withheld.
func patientMessagesFor(ctx context.Context, p tenant.PatientReads, masked bool, m *readMask, page []tenant.CatalogPatient) ([]*v1.Patient, error) {
	var clean map[string]bool
	if m == nil && masked {
		ids := make([]string, len(page))
		for i, s := range page {
			ids[i] = s.ID
		}
		var err error
		if clean, err = p.PatientsWithoutOriginals(ctx, ids); err != nil {
			return nil, err
		}
	}
	out := make([]*v1.Patient, len(page))
	for i, s := range page {
		out[i] = patientMessageHeld(masked, m, s, !clean[s.ID])
	}
	return out, nil
}

// patientMessageHeld is patientMessageFor for a caller that already knows
// whether a study of the patient was archived as received (held, read only
// for a masked key with the mask off).
func patientMessageHeld(masked bool, m *readMask, s tenant.CatalogPatient, held bool) *v1.Patient {
	if m != nil {
		m.patient(&s, false)
		return patientMessage(s)
	}
	out := patientMessage(s)
	if masked && held {
		withholdPatientCounts(out)
	}
	return out
}

// holdsAsReceived reports whether a study of the patient with this label
// holds a series archived as received: one row of the patient's studies
// that keeps only those (tenant.OriginalsOnly), read by the patient's own
// index, never the tenant's. A patient that can no longer be read (deleted
// or merged since its page was read) counts as one, so its totals are
// withheld, never shown.
func holdsAsReceived(ctx context.Context, p tenant.StudyReads, patientLabel string) (bool, error) {
	got, err := p.ListStudies(ctx, tenant.StudyFilter{PatientLabel: patientLabel, Order: tenant.OrderLabel, Originals: tenant.OriginalsOnly}, master.Page{Limit: 1})
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return true, nil
	case err != nil:
		return false, err
	}
	return len(got.Items) > 0, nil
}

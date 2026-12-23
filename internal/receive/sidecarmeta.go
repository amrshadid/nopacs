// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/version"
)

// sidecarMeta is what the series' sidecar says beyond each file's header:
// what a catalog made again from the storage needs and the tenant's
// database alone holds. The same reading of the clock, at, is the time the
// series' commit gives every row it makes (tenant.SeriesCommit.At), so a
// line's held_at and the series' created and updated times are the
// database's own.
type sidecarMeta struct {
	// series is the series' header as the catalog will hold the series and its
	// study once the commit is made, but for its values, which the first
	// file written gives (withValues).
	series sidecar.SeriesHeader
	// reception is the id of the reception that archives the files.
	reception string
	// at is when the commit holds them.
	at time.Time
	// form says how the files arrived, from the receiver's type; empty for
	// a released file, whose arrival another reception recorded.
	form string
	// version is this build's version, as a line may hold it.
	version string
}

// seriesCatalog is what the catalog holds, read under the series' lock, of the
// series at a path and of its study: the one source of the sidecar's
// header, since only what was committed is there. A header an earlier
// attempt wrote to the storage and never committed says nothing.
type seriesCatalog struct {
	// series is the catalog's series at the path, when hasSeries.
	series    tenant.CatalogSeries
	hasSeries bool
	// study is the catalog's study at the path, when hasStudy; route
	// is its routing.
	study    tenant.CatalogStudy
	hasStudy bool
	route    tenant.ReceptionRoute
	// patientID is the id of the patient at the path when the catalog holds
	// it: its study's, or, for a study not yet made, the patient's own,
	// read only then.
	patientID string
	// path is where it was read: the labels the commit writes.
	path label.Path
	// defacing is the series' defacing as the catalog holds it once the
	// commit is made (keptDefacing), nil for none: the sidecar's header
	// keeps it for a catalog made again from the storage.
	defacing *tenant.SeriesDefacing
}

// ids returns the stable ids the series' metadata names and its commit
// gives: those of the rows the catalog holds at the path, and new ones for
// the rows the commit will make. A commit that meets a row another made
// meanwhile is refused (tenant.ErrCatalogIDsMoved), and the catalog is read
// again, so the metadata never names an id the catalog does not keep.
func (c seriesCatalog) ids() tenant.CatalogIDs {
	var ids tenant.CatalogIDs
	ids.Patient = c.patientID
	if c.hasStudy {
		ids.Study = c.study.ID
	}
	if c.hasSeries {
		ids.Series = c.series.ID
	}
	return ids.Fill()
}

// catalogAt reads what the catalog holds at path: the series (one read) and
// its study (one read). known is the Study Instance UID's study as the archive step
// read it before its first series; its routing is taken when it is the
// study at path, so the catalog's routing is read again only for a
// study made since by another reception of the study.
func (p *Pipeline) catalogAt(ctx context.Context, path label.Path, seriesUID string, known *tenant.StudyLabels) (seriesCatalog, error) {
	c := seriesCatalog{path: path}
	sc, err := p.store.CatalogSeries(ctx, path)
	switch {
	case fault.KindOf(err) == fault.NotFound:
	case err != nil:
		return c, err
	default:
		c.series, c.hasSeries = sc, true
	}
	se, err := p.store.CatalogStudy(ctx, path.Patient, path.Study)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		sub, err := p.store.CatalogPatient(ctx, path.Patient)
		switch {
		case fault.KindOf(err) == fault.NotFound:
		case err != nil:
			return c, err
		default:
			c.patientID = sub.ID
		}
		return c, nil
	case err != nil:
		return c, err
	}
	c.study, c.hasStudy, c.patientID = se, true, se.PatientID
	if known != nil && known.PatientLabel == path.Patient && known.StudyLabel == path.Study {
		c.route = known.Route
		return c, nil
	}
	labels, err := p.store.CatalogLabels(ctx, se.StudyUID, []string{seriesUID})
	if err != nil {
		return c, err
	}
	if labels.Study != nil {
		c.route = labels.Study.Route
	}
	return c, nil
}

// clash returns the details of a label conflict when the labels at the path
// are another Study Instance UID's study or another Series Instance UID's series, nil otherwise. The
// commit would refuse the same files for the same reason; found before any
// put, they are held without a byte written under another series' keys, and
// its sidecar and manifest are left as they are.
func (c seriesCatalog) clash(studyUID, seriesUID string) map[string]string {
	switch {
	case c.hasStudy && c.study.StudyUID != studyUID:
		return map[string]string{"label": "study", "fault": tenant.FaultHeldByAnotherStudy}
	case c.hasSeries && c.series.SeriesUID != seriesUID:
		return map[string]string{"label": "series", "fault": tenant.FaultHeldByAnotherSeries}
	}
	return nil
}

// sidecarMetaFor returns what a series' sidecar says for the reception r
// archiving series seriesUID at the time at, given what the catalog holds
// at the series' path (c). The header is the catalog's once the commit is
// made: a series the catalog holds keeps its created time and receiver, and
// its updated time moves to at (the commit takes the later); a series it does
// not hold is created at at by r's receiver. A study the catalog holds
// keeps its receiver and routing; a new one takes r's. ids are the ids the
// commit gives (seriesCatalog.ids).
func (p *Pipeline) sidecarMetaFor(ctx context.Context, r tenant.Reception, c seriesCatalog, seriesUID string, at time.Time,
	ids tenant.CatalogIDs) sidecarMeta {
	m := sidecarMeta{
		series: sidecar.SeriesHeader{StudyUID: r.StudyUID, SeriesUID: seriesUID, IDs: sidecar.IDsOf(ids), StudyReceiver: r.Receiver,
			Receiver: r.Receiver, Route: sidecar.RouteOf(r.Route), Defacing: sidecar.DefacingOf(c.defacing), Created: at, Updated: at},
		reception: r.ID,
		at:        at,
		version:   sidecar.SafeVersion(version.Get().Version),
	}
	if rc, err := p.receivers.get(ctx, r.Receiver); err == nil {
		switch rc.Type {
		case tenant.ReceiverDIMSE:
			m.form = sidecar.FormDIMSE
		case tenant.ReceiverSTOW, tenant.ReceiverImport, tenant.ReceiverJob:
			m.form = sidecar.FormPart10
		}
	}
	if c.hasStudy {
		m.series.StudyReceiver, m.series.Route = c.study.Receiver, sidecar.RouteOf(c.route)
	}
	if c.hasSeries {
		m.series.Receiver = c.series.Receiver
		m.series.Created = c.series.Created.UTC()
		m.series.Updated = laterOf(at, c.series.Updated.UTC())
		if m.series.Updated.Before(m.series.Created) {
			m.series.Updated = m.series.Created
		}
	}
	return m
}

// withNumbers sets the header's visit number and run to those the catalog
// will hold once the commit is made: a study or series the catalog holds
// keeps its own; a new study takes the visit number reserved for it, which
// is reserved now when the naming rule did not (the commit takes the same,
// tenant.NamingCounters), and a new series the run reserved when its label
// was made, when the label is of it (tenant.RunOf), as the commit does. A
// study the catalog holds with no number (rebuilt from metadata older than
// the numbers) takes the one reserved for it, which the commit of a new
// series gives it.
func (p *Pipeline) withNumbers(ctx context.Context, m *sidecarMeta, r tenant.Reception, c seriesCatalog, seriesUID string) error {
	if c.hasStudy && (c.study.VisitNumber > 0 || c.hasSeries) {
		m.series.Visit = c.study.VisitNumber
	} else {
		n, err := p.store.ReserveVisit(ctx, r.PatientLabel, r.StudyUID)
		if err != nil {
			return err
		}
		m.series.Visit = n
	}
	if c.hasSeries {
		m.series.Run = sidecar.RunOf(c.series.Run)
		return nil
	}
	run, err := p.store.ReservedRun(ctx, seriesUID)
	if err != nil {
		return err
	}
	if tenant.RunOf(c.path.Series, run) {
		m.series.Run = sidecar.RunOf(run)
	}
	return nil
}

// withValues sets the header's values to what the catalog will hold once
// the commit gives it v: a value the catalog holds is kept, and one it
// does not is v's, as every driver's commit fills only what is empty
// (tenant.SeriesValues).
func (m *sidecarMeta) withValues(c seriesCatalog, v tenant.SeriesValues) {
	var held tenant.SeriesValues
	if c.hasSeries {
		held = c.series.Values
	}
	if c.hasStudy {
		held.StudyDate = c.study.StudyDate
	}
	if held.StudyDate == "" {
		held.StudyDate = v.StudyDate
	}
	if held.Modality == "" {
		held.Modality = v.Modality
	}
	if held.SeriesDescription == "" {
		held.SeriesDescription = v.SeriesDescription
	}
	if !held.HasSeriesNumber {
		held.SeriesNumber, held.HasSeriesNumber = v.SeriesNumber, v.HasSeriesNumber
	}
	m.series.Values = sidecar.ValuesOf(held)
}

// laterOf returns the later of two times.
func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// lineOf returns the sidecar line of the written file wr, with what its file
// says of itself (transfer syntax, pixel data, data set) left to the
// caller, and the fields only the database and the reception know.
func (p *Pipeline) lineOf(m sidecarMeta, wr written) sidecar.Instance {
	in := sidecar.Instance{
		SOPInstanceUID: wr.f.SOPInstanceUID, Key: wr.key, Size: wr.size, SHA256: wr.sum.String(),
		Reception: m.reception, HeldAt: m.at, NopacsVersion: m.version,
	}
	if !wr.f.Released {
		in.ReceivedForm = m.form
	}
	if wr.f.SHA256 != wr.sum {
		in.ReceivedSHA256 = wr.f.SHA256.String()
	}
	if uid.Check(wr.f.TransferSyntaxUID) == nil {
		in.ReceivedSyntax = wr.f.TransferSyntaxUID
	}
	if !wr.profile.IsZero() {
		in.Profile = wr.profile.String()
		in.ProfileSHA256 = p.profileSum(wr.profile)
		if !wr.base.IsZero() {
			in.BaseProfile = wr.base.String()
		}
		in.PixelRiskAccepted = wr.pixelRiskAccepted
		in.Unnamed, in.UnnamedOver = wr.unnamed, wr.unnamedOver
	}
	return in
}

// unnamedOf returns the elements no rule named that a de-identification
// recorded, as a line lists them: never nil, so a line says it was recorded
// even when none was found. A private creator the engine withheld stays
// withheld, since the line outlives the run and a report is made from it
// alone.
func unnamedOf(rec *engine.Record) ([]sidecar.UnnamedElement, int) {
	out := make([]sidecar.UnnamedElement, 0, len(rec.Unnamed))
	for _, u := range rec.Unnamed {
		out = append(out, sidecar.UnnamedElement{Tag: u.Tag, VR: u.VR, Count: u.Count, Creator: u.Creator, Withheld: u.CreatorUnreadable})
	}
	return out, rec.UnnamedOver
}

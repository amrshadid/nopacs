// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A profile's template may write the archive's labels and its study's
// visit number into a file ({label:patient}, {@visit}: PS3.15 E.1 lets a
// replaced identifier be the de-identified one, such as Clinical Trial
// Subject ID, PS3.3 C.7.1.3, and Clinical Trial Time Point ID, C.7.2.3).
// The engine never makes them: they are always those the catalog holds, or
// will hold once the file's series is committed, so a file says what the
// catalog says, and a rebuild from the storages gives labels equal to what
// the files carry.

// catalogStudies reads a study of the catalog and a series, which is all
// ArchivedLabels needs of a store.
type catalogStudies interface {
	CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (tenant.CatalogStudy, error)
	CatalogSeries(ctx context.Context, p label.Path) (tenant.CatalogSeries, error)
}

// ArchivedLabels returns the labels a profile writes into a file of the
// archived series at path: the series' labels, and its study's visit
// number as the catalog holds it, zero when the study holds none (one
// rebuilt from metadata older than the numbers), so a template that writes
// the visit refuses the file rather than write a number the catalog does
// not keep. A study the catalog does not hold is NotFound. It is for a job
// over archived files (a profile re-run, a check, a dry run, a copy sent
// on), whose labels are the archived series', never made again.
func ArchivedLabels(ctx context.Context, reads catalogStudies, path label.Path) (*engine.Labels, error) {
	se, err := reads.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		return nil, err
	}
	return &engine.Labels{Patient: path.Patient, Study: path.Study, Series: path.Series, Visit: se.VisitNumber}, nil
}

// fileLabels returns the labels a profile writes into a file a reception
// archives at path, and its study's visit number as the catalog will hold
// it once the series is committed, as withNumbers gives the series'
// metadata: a study the catalog holds keeps its number; a new study, or
// one held with no number whose series is new, takes the number reserved
// for it (tenant.NamingCounters.ReserveVisit, idempotent per study until
// the commit takes it), the one the commit gives it. A study held with no
// number whose series the catalog holds keeps none (zero), and a template
// that writes the visit refuses the file.
func (p *Pipeline) fileLabels(ctx context.Context, r tenant.Reception, path label.Path) (*engine.Labels, error) {
	l := &engine.Labels{Patient: path.Patient, Study: path.Study, Series: path.Series}
	se, err := p.store.CatalogStudy(ctx, path.Patient, path.Study)
	switch {
	case err == nil && se.VisitNumber > 0:
		l.Visit = se.VisitNumber
		return l, nil
	case err == nil:
		_, serr := p.store.CatalogSeries(ctx, path)
		switch {
		case serr == nil:
			return l, nil
		case fault.KindOf(serr) != fault.NotFound:
			return nil, serr
		}
	case fault.KindOf(err) != fault.NotFound:
		return nil, err
	}
	if r.StudyUID == "" {
		return l, nil
	}
	n, err := p.store.ReserveVisit(ctx, path.Patient, r.StudyUID)
	if err != nil {
		return nil, err
	}
	l.Visit = n
	return l, nil
}

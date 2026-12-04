// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// trialTemplates are the pixel templates a trial's engines look an image's
// template up in: the request's candidates when it sent some, the tenant's
// otherwise. They say which template fit (engine.PixelTemplateMatches), so
// the trial answers it.
type trialTemplates struct {
	// store is the tenant's templates; nil with candidates.
	store tenant.PixelTemplates
	// candidates are the request's, checked as an add checks a batch.
	candidates []tenant.PixelTemplate
}

var _ engine.PixelTemplateMatches = trialTemplates{}

// trialTemplatesOf returns the templates of a trial of the tenant whose
// store is st: the candidates given, checked as CreatePixelTemplates checks a
// batch (each named by its position), or the tenant's own when none are;
// nil when the store keeps none and none are given, as a reception has.
func trialTemplatesOf(st any, given []*v1.TrialPixelTemplate) (engine.PixelTemplates, error) {
	if len(given) == 0 {
		if t, ok := st.(tenant.PixelTemplates); ok {
			return trialTemplates{store: t}, nil
		}
		return nil, nil
	}
	if len(given) > tenant.MaxPixelTemplateBatch {
		return nil, invalid("pixel_templates", "holds at most "+strconv.Itoa(tenant.MaxPixelTemplateBatch)+" templates")
	}
	candidates := make([]tenant.PixelTemplate, len(given))
	for i, t := range given {
		candidates[i] = templateOf(&v1.PixelTemplate{Manufacturer: t.GetManufacturer(), Model: t.GetModel(), Rows: t.GetRows(),
			Columns: t.GetColumns(), SopClass: t.GetSopClass(), Rectangles: t.GetRectangles(), Station: t.GetStation()})
	}
	candidates, err := tenant.ValidatePixelTemplates(candidates)
	if err != nil {
		return nil, fieldOf("pixel_templates", err)
	}
	return trialTemplates{candidates: candidates}, nil
}

// Template implements engine.PixelTemplates.
func (t trialTemplates) Template(ctx context.Context, q engine.TemplateQuery) ([]*v1.PixelRectangle, bool, error) {
	m, found, err := t.Match(ctx, q)
	return m.Rectangles, found, err
}

// Match implements engine.PixelTemplateMatches: the template a reception
// would use for the image (tenant.FindPixelTemplateIn for candidates, the
// store's own look-up otherwise), with its key as written.
func (t trialTemplates) Match(ctx context.Context, q engine.TemplateQuery) (engine.TemplateMatch, bool, error) {
	if q.Rows < 1 || q.Columns < 1 || q.Rows > tenant.MaxPixelSide || q.Columns > tenant.MaxPixelSide {
		return engine.TemplateMatch{}, false, nil
	}
	tq := tenant.PixelTemplateQuery{Manufacturer: q.Manufacturer, Model: q.Model, Station: q.Station, Rows: int32(q.Rows), Columns: int32(q.Columns), //nolint:gosec // G115: bounded above.
		SOPClass: q.SOPClass}
	var found bool
	var tp tenant.PixelTemplate
	if t.store != nil {
		var err error
		if tp, found, err = t.store.FindPixelTemplate(ctx, tq); err != nil {
			return engine.TemplateMatch{}, false, err
		}
	} else {
		tp, found = tenant.FindPixelTemplateIn(t.candidates, tq)
	}
	if !found {
		return engine.TemplateMatch{}, false, nil
	}
	view := templateView(tp)
	return engine.TemplateMatch{Manufacturer: tp.Manufacturer, Model: tp.Model, Station: tp.Station, Rows: int(tp.Rows), Columns: int(tp.Columns),
		SOPClass: tp.SOPClass, Rectangles: view.GetRectangles()}, true, nil
}

// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// PixelTemplatesOf returns the engine's reach of the tenant's pixel
// templates: the store's, read at each file, or nil when the store keeps
// none, which holds every image a template rule would have filled and that
// may carry burned-in text. Every place that builds an engine to judge or
// apply a profile (a reception, a trial, a job, a re-run, a forward, an
// edit's check) passes it, so each reaches the verdict a reception would:
// an image a template covers is cleaned, not held.
func PixelTemplatesOf(store any) engine.PixelTemplates {
	if t, ok := store.(tenant.PixelTemplates); ok {
		return pixelTemplates{store: t}
	}
	return nil
}

// pixelTemplates reaches the tenant's pixel templates for the engine.
type pixelTemplates struct{ store tenant.PixelTemplates }

// Template implements engine.PixelTemplates.
func (p pixelTemplates) Template(ctx context.Context, q engine.TemplateQuery) ([]*v1.PixelRectangle, bool, error) {
	if q.Rows < 1 || q.Columns < 1 || q.Rows > tenant.MaxPixelSide || q.Columns > tenant.MaxPixelSide {
		return nil, false, nil
	}
	t, found, err := p.store.FindPixelTemplate(ctx, tenant.PixelTemplateQuery{Manufacturer: q.Manufacturer, Model: q.Model, Station: q.Station,
		Rows: int32(q.Rows), Columns: int32(q.Columns), SOPClass: q.SOPClass}) //nolint:gosec // G115: bounded above.
	if err != nil || !found {
		return nil, false, err
	}
	out := make([]*v1.PixelRectangle, 0, len(t.Rectangles))
	for _, r := range t.Rectangles {
		out = append(out, &v1.PixelRectangle{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height, FromRight: r.FromRight, FromBottom: r.FromBottom})
	}
	return out, true, nil
}

// The device elements a held file's record keeps (tenant.Device), so a
// person can find the files a pixel template for that device now covers.
const (
	tagManufacturer naming.Tag = 0x00080070
	tagModelName    naming.Tag = 0x00081090
	tagStationName  naming.Tag = 0x00081010
)

// deviceOf returns the device a file's header names, as a held file's
// record keeps it: Manufacturer, Manufacturer's Model Name and Station
// Name as received, folded (tenant.DeviceOf). Only these three values are
// read; nothing else of the file reaches the record. A nil header names
// none, and so does a file held for a value of the patient found in it
// (residual_value): those free-text elements are where such a value hides
// (a model name holding the patient's name), and the record must not carry
// the value it was held for.
func deviceOf(h *header.Header, reason tenant.QuarantineReason) tenant.Device {
	if h == nil || reason == tenant.QuarantineResidualValue {
		return tenant.Device{}
	}
	m, _ := h.Lookup(tagManufacturer)
	model, _ := h.Lookup(tagModelName)
	station, _ := h.Lookup(tagStationName)
	return tenant.DeviceOf(m, model, station)
}

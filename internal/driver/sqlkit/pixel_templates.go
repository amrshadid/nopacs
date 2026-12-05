// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ListPixelTemplates is the pixel templates' list name, the first field of
// its cursors.
const ListPixelTemplates = "tenant-pixel-templates"

// templateRect is a rectangle as the table's rectangles column stores it.
type templateRect struct {
	X          int32 `json:"x"`
	Y          int32 `json:"y"`
	Width      int32 `json:"w"`
	Height     int32 `json:"h"`
	FromRight  bool  `json:"r,omitempty"`
	FromBottom bool  `json:"b,omitempty"`
}

// rectanglesText returns the text a template's rectangles are stored as.
func rectanglesText(rs []tenant.PixelRect) (string, error) {
	out := make([]templateRect, len(rs))
	for i, r := range rs {
		out[i] = templateRect(r)
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// rectanglesOf reads the text rectanglesText made.
func rectanglesOf(text string) ([]tenant.PixelRect, error) {
	var in []templateRect
	if err := json.Unmarshal([]byte(text), &in); err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a stored pixel template's rectangles cannot be read")
	}
	out := make([]tenant.PixelRect, len(in))
	for i, r := range in {
		out[i] = tenant.PixelRect(r)
	}
	return out, nil
}

// CreatePixelTemplates implements tenant.PixelTemplates: a point read of each
// key and an insert, in one transaction under the tenant's configuration
// lock, so two adds at once cannot pass the bound together.
func (k Deidentification) CreatePixelTemplates(ctx context.Context, templates []tenant.PixelTemplate, audit master.AuditEntry, guard tenant.Guard) error {
	templates, err := tenant.ValidatePixelTemplates(templates)
	if err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	texts := make([]string, len(templates))
	for i, t := range templates {
		if texts[i], err = rectanglesText(t.Rectangles); err != nil {
			return fault.Wrap(fault.Internal, err, "a pixel template's rectangles cannot be stored")
		}
	}
	return k.Host.Write(ctx, "the pixel templates cannot be stored", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		var held int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM pixel_templates`, nil, &held); err != nil {
			return err
		}
		if held+int64(len(templates)) > tenant.MaxPixelTemplates {
			return fault.New(fault.Precondition, "the tenant holds "+strconv.FormatInt(held, 10)+" pixel templates, and at most "+
				strconv.Itoa(tenant.MaxPixelTemplates)+" are kept; remove some first")
		}
		for i, t := range templates {
			key := t.Key()
			taken, err := exists(ctx, tx, `SELECT 1 FROM pixel_templates WHERE manufacturer_key = ? AND model_key = ?
				AND image_rows = ? AND image_columns = ? AND sop_class = ? AND station_key = ?`,
				key.Manufacturer, key.Model, key.Rows, key.Columns, key.SOPClass, key.Station)
			if err != nil {
				return err
			}
			if taken {
				return fault.New(fault.Precondition, "template "+strconv.Itoa(i+1)+" is already held for this device, size, SOP class and station; replace it instead")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO pixel_templates (manufacturer_key, model_key, image_rows, image_columns, sop_class,
				station_key, manufacturer, model, station, rectangles) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				key.Manufacturer, key.Model, key.Rows, key.Columns, key.SOPClass, key.Station, t.Manufacturer, t.Model, t.Station, texts[i]); err != nil {
				return err
			}
		}
		return tx.Audited(ctx, audit.WithDetails(tenant.DetailTemplates, strconv.Itoa(len(templates))), guard)
	})
}

// UpdatePixelTemplate implements tenant.PixelTemplates: one update of the
// row of t's key, so a reception reading the table sees the template before
// or after the change and never none.
func (k Deidentification) UpdatePixelTemplate(ctx context.Context, t tenant.PixelTemplate, etag string, audit master.AuditEntry, guard tenant.Guard) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if err := tenant.ValidateContentETag(etag); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	text, err := rectanglesText(t.Rectangles)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "a pixel template's rectangles cannot be stored")
	}
	key := t.Key()
	return k.Host.Write(ctx, "the pixel template cannot be replaced", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		if etag != "" {
			// The config lock is held, so the template read here is the one
			// the update below replaces.
			if err := k.templateHasETag(ctx, tx, key, etag); err != nil {
				return err
			}
		}
		n, err := tx.Exec(ctx, `UPDATE pixel_templates SET manufacturer = ?, model = ?, station = ?, rectangles = ?
			WHERE manufacturer_key = ? AND model_key = ? AND image_rows = ? AND image_columns = ? AND sop_class = ? AND station_key = ?`,
			t.Manufacturer, t.Model, t.Station, text, key.Manufacturer, key.Model, key.Rows, key.Columns, key.SOPClass, key.Station)
		if err != nil {
			return err
		}
		if n == 0 {
			return fault.New(fault.NotFound, "the tenant has no such pixel template")
		}
		return tx.Audited(ctx, audit, guard)
	})
}

// templateHasETag returns nil when the stored template of key has etag,
// NotFound when there is none, and tenant.StaleETag otherwise.
func (k Deidentification) templateHasETag(ctx context.Context, tx SendingTx, key tenant.PixelTemplateKey, etag string) error {
	var cur tenant.PixelTemplate
	found := false
	err := tx.Query(ctx, `SELECT manufacturer, model, image_rows, image_columns, sop_class, station, rectangles FROM pixel_templates
		WHERE manufacturer_key = ? AND model_key = ? AND image_rows = ? AND image_columns = ? AND sop_class = ? AND station_key = ?`,
		[]any{key.Manufacturer, key.Model, key.Rows, key.Columns, key.SOPClass, key.Station}, func(r Row) error {
			var rects string
			if err := r.Scan(&cur.Manufacturer, &cur.Model, &cur.Rows, &cur.Columns, &cur.SOPClass, &cur.Station, &rects); err != nil {
				return err
			}
			var err error
			cur.Rectangles, err = rectanglesOf(rects)
			found = true
			return err
		})
	switch {
	case err != nil:
		return err
	case !found:
		return fault.New(fault.NotFound, "the tenant has no such pixel template")
	case cur.ETag() != etag:
		return tenant.StaleETag("pixel template")
	}
	return nil
}

// DeletePixelTemplate implements tenant.PixelTemplates.
func (k Deidentification) DeletePixelTemplate(ctx context.Context, key tenant.PixelTemplateKey, audit master.AuditEntry, guard tenant.Guard) error {
	if err := tenant.ValidatePixelTemplateKey(key); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return k.Host.Write(ctx, "the pixel template cannot be removed", func(tx SendingTx) error {
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `DELETE FROM pixel_templates WHERE manufacturer_key = ? AND model_key = ?
			AND image_rows = ? AND image_columns = ? AND sop_class = ? AND station_key = ?`,
			key.Manufacturer, key.Model, key.Rows, key.Columns, key.SOPClass, key.Station)
		if err != nil {
			return err
		}
		if n == 0 {
			return fault.New(fault.NotFound, "the tenant has no such pixel template")
		}
		return tx.Audited(ctx, audit, guard)
	})
}

// ListPixelTemplates implements tenant.PixelTemplates: a range of the
// table's primary key.
func (k Deidentification) ListPixelTemplates(ctx context.Context, page master.Page) ([]tenant.PixelTemplate, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	// The cursor holds the key of the last template sent, as the table
	// orders it.
	after := [6]any{"", "", int64(0), int64(0), "", ""}
	if page.Cursor != "" {
		f, err := DecodeCursor(page.Cursor, ListPixelTemplates, k.Host.Binding(), 6)
		if err != nil {
			return nil, "", err
		}
		rows, err := DecodeCursorInt(f[2])
		if err != nil {
			return nil, "", err
		}
		cols, err := DecodeCursorInt(f[3])
		if err != nil {
			return nil, "", err
		}
		after = [6]any{f[0], f[1], rows, cols, f[4], f[5]}
	}
	var out []tenant.PixelTemplate
	err := k.Host.Read(ctx, "the pixel templates cannot be listed", func(tx SendingTx) error {
		out = nil
		return tx.Query(ctx, `SELECT manufacturer, model, image_rows, image_columns, sop_class, station, rectangles FROM pixel_templates
			WHERE (manufacturer_key, model_key, image_rows, image_columns, sop_class, station_key) > (?, ?, ?, ?, ?, ?)
			ORDER BY manufacturer_key, model_key, image_rows, image_columns, sop_class, station_key LIMIT ?`,
			append(after[:], page.Limit+1), func(r Row) error {
				var t tenant.PixelTemplate
				var rects string
				if err := r.Scan(&t.Manufacturer, &t.Model, &t.Rows, &t.Columns, &t.SOPClass, &t.Station, &rects); err != nil {
					return err
				}
				var err error
				if t.Rectangles, err = rectanglesOf(rects); err != nil {
					return err
				}
				out = append(out, t)
				return nil
			})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	key := last.Key()
	return out, EncodeCursor(ListPixelTemplates, k.Host.Binding(), key.Manufacturer, key.Model,
		strconv.Itoa(int(key.Rows)), strconv.Itoa(int(key.Columns)), key.SOPClass, key.Station), nil
}

// FindPixelTemplate implements tenant.PixelTemplates: one read of the
// table's primary key, in the order tenant.FindPixelTemplateIn states: the
// file's station before any station, then the file's SOP class before any
// class.
func (k Deidentification) FindPixelTemplate(ctx context.Context, q tenant.PixelTemplateQuery) (tenant.PixelTemplate, bool, error) {
	var out tenant.PixelTemplate
	var found bool
	manufacturer, model, station := tenant.FoldTemplateText(q.Manufacturer), tenant.FoldTemplateText(q.Model), tenant.FoldTemplateText(q.Station)
	if manufacturer == "" || model == "" || q.Rows < 1 || q.Columns < 1 {
		return out, false, nil
	}
	err := k.Host.Read(ctx, "the pixel template cannot be read", func(tx SendingTx) error {
		var rects string
		var err error
		// "" sorts before any station or UID, so the descending order puts
		// the station's own template first, then the SOP class's own; each
		// pair of values names one row of the key, so nothing ties.
		found, err = tx.QueryRow(ctx, `SELECT manufacturer, model, image_rows, image_columns, sop_class, station, rectangles FROM pixel_templates
			WHERE manufacturer_key = ? AND model_key = ? AND image_rows = ? AND image_columns = ? AND sop_class IN (?, '')
			AND station_key IN (?, '') ORDER BY station_key DESC, sop_class DESC LIMIT 1`,
			[]any{manufacturer, model, q.Rows, q.Columns, q.SOPClass, station},
			&out.Manufacturer, &out.Model, &out.Rows, &out.Columns, &out.SOPClass, &out.Station, &rects)
		if err != nil || !found {
			return err
		}
		out.Rectangles, err = rectanglesOf(rects)
		return err
	})
	if err != nil || !found {
		return tenant.PixelTemplate{}, false, err
	}
	return out, true, nil
}

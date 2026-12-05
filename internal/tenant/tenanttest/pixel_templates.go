// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ctClass is a SOP class used to tell a template for one class from one
// for any class.
const ctClass = "1.2.840.10008.5.1.4.1.1.2"

// pixelTemplate returns a valid template of the device and size.
func pixelTemplate(manufacturer, model string, rows, columns int32, class string) tenant.PixelTemplate {
	return tenant.PixelTemplate{Manufacturer: manufacturer, Model: model, Rows: rows, Columns: columns, SOPClass: class,
		Rectangles: []tenant.PixelRect{{X: 0, Y: 0, Width: columns, Height: 20}, {X: 4, Y: 6, Width: 30, Height: 10, FromRight: true, FromBottom: true}}}
}

// testPixelTemplates guards the table of per-device templates: a stored
// template reads back as it was written, is found with the manufacturer and
// model in any case and the padding of a DICOM value, is found by its exact
// size only, the template of the file's SOP class is found before the one
// for any class, a second template of one key is refused with nothing
// stored (a batch holding it stores none), the list pages in order of key,
// a removal is of one template and a second is NotFound, and a guard that
// refuses rolls the change back.
func testPixelTemplates(e *penv) {
	st, ok := e.p.(tenant.PixelTemplates)
	if !ok {
		e.Fatal("the store keeps no pixel templates")
	}
	any512 := pixelTemplate("ACME Imaging", "Scan One", 512, 512, "")
	ct512 := pixelTemplate("ACME Imaging", "Scan One", 512, 512, ctClass)
	ct512.Rectangles = []tenant.PixelRect{{X: 1, Y: 2, Width: 3, Height: 4}}
	other := pixelTemplate("Zeta", "Z1", 480, 640, "")
	e.ok("CreatePixelTemplates", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{any512, other}, e.audit(), nil))

	got, found, err := st.FindPixelTemplate(e.ctx, tenant.PixelTemplateQuery{Manufacturer: "acme imaging ", Model: "SCAN ONE\x00", Rows: 512, Columns: 512, SOPClass: ctClass})
	e.ok("FindPixelTemplate", err)
	if !found || got.Manufacturer != "ACME Imaging" || len(got.Rectangles) != 2 || got.Rectangles[1] != any512.Rectangles[1] || got.SOPClass != "" {
		e.Errorf("a template found with case and padding changed is %+v (found %v), want the one stored", got, found)
	}
	for _, q := range []tenant.PixelTemplateQuery{
		{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 512, Columns: 511},
		{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 511, Columns: 512},
		{Manufacturer: "ACME Imaging", Model: "Series"},
		{Manufacturer: "ACME", Model: "Scan One", Rows: 512, Columns: 512},
	} {
		if _, found, err := st.FindPixelTemplate(e.ctx, q); err != nil || found {
			e.Errorf("a template found for %+v: %v (%v), want none", q, found, err)
		}
	}

	e.ok("CreatePixelTemplates for a class", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{ct512}, e.audit(), nil))
	if got, found, err = st.FindPixelTemplate(e.ctx, tenant.PixelTemplateQuery{Manufacturer: "acme imaging", Model: "scan one", Rows: 512, Columns: 512, SOPClass: ctClass}); err != nil ||
		!found || got.SOPClass != ctClass || len(got.Rectangles) != 1 {
		e.Errorf("the template of the file's SOP class is %+v (%v, found %v), want it before the one for any class", got, err, found)
	}
	if got, _, _ = st.FindPixelTemplate(e.ctx, tenant.PixelTemplateQuery{Manufacturer: "acme imaging", Model: "scan one", Rows: 512, Columns: 512, SOPClass: "1.2.3"}); got.SOPClass != "" {
		e.Errorf("a file of another class got the template of class %q, want the one for any class", got.SOPClass)
	}

	dup := pixelTemplate("acme IMAGING", " scan one", 512, 512, "")
	fresh := pixelTemplate("Fresh", "F", 100, 100, "")
	e.wantPrecondition("a key held already", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{fresh, dup}, e.audit(), nil))
	if _, found, _ = st.FindPixelTemplate(e.ctx, tenant.PixelTemplateQuery{Manufacturer: "Fresh", Model: "F", Rows: 100, Columns: 100}); found {
		e.Errorf("a template of a refused batch was stored")
	}
	e.wantKind("one key twice in a batch", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{fresh, fresh}, e.audit(), nil), fault.Invalid)
	bad := fresh
	bad.Rectangles = []tenant.PixelRect{{X: 90, Y: 0, Width: 20, Height: 5}}
	e.wantKind("a rectangle past the image", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{bad}, e.audit(), nil), fault.Invalid)
	e.wantKind("no rectangle", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{{Manufacturer: "A", Model: "B", Rows: 1, Columns: 1}}, e.audit(), nil), fault.Invalid)
	e.wantKind("an empty batch", st.CreatePixelTemplates(e.ctx, nil, e.audit(), nil), fault.Invalid)

	first, next, err := st.ListPixelTemplates(e.ctx, master.Page{Limit: 2})
	e.ok("ListPixelTemplates", err)
	if len(first) != 2 || next == "" || first[0].Manufacturer != "ACME Imaging" || first[0].SOPClass != "" || first[1].SOPClass != ctClass {
		e.Fatalf("the first page is %+v (next %q), want the two ACME templates, the one for any class first", first, next)
	}
	rest, next, err := st.ListPixelTemplates(e.ctx, master.Page{Limit: 2, Cursor: next})
	e.ok("ListPixelTemplates, next page", err)
	if len(rest) != 1 || rest[0].Manufacturer != "Zeta" || next != "" {
		e.Errorf("the last page is %+v (next %q), want Zeta alone", rest, next)
	}

	refuse := func(context.Context) error { return fault.New(fault.Unavailable, "refused") }
	e.wantKind("a refused guard", st.DeletePixelTemplate(e.ctx, other.Key(), e.audit(), refuse), fault.Unavailable)
	if _, found, _ = st.FindPixelTemplate(e.ctx, tenant.PixelTemplateQuery{Manufacturer: "zeta", Model: "z1", Rows: 480, Columns: 640}); !found {
		e.Errorf("a removal whose guard refused took the template away")
	}
	e.ok("DeletePixelTemplate", st.DeletePixelTemplate(e.ctx, other.Key(), e.audit(), nil))
	e.wantKind("a second removal", st.DeletePixelTemplate(e.ctx, other.Key(), e.audit(), nil), fault.NotFound)
	if _, found, _ = st.FindPixelTemplate(e.ctx, tenant.PixelTemplateQuery{Manufacturer: "acme imaging", Model: "scan one", Rows: 512, Columns: 512}); !found {
		e.Errorf("removing one template took another")
	}
}

// testPixelTemplateStations guards the station in a template's key: four
// templates of one device and size, for its station or any and for its SOP
// class or any, are found in the order (station, class), (station, any),
// (any, class), (any, any), each removed in turn showing the next; the
// station is compared with case folded and its padding removed; a file of
// another station, or of none, meets only the templates for any station;
// and the same device with and without a station are two templates.
func testPixelTemplateStations(e *penv) {
	st, ok := e.p.(tenant.PixelTemplates)
	if !ok {
		e.Fatal("the store keeps no pixel templates")
	}
	mk := func(station, class string, width int32) tenant.PixelTemplate {
		t := pixelTemplate("ACME Imaging", "Scan One", 512, 512, class)
		t.Station = station
		t.Rectangles = []tenant.PixelRect{{X: 0, Y: 0, Width: width, Height: 8}}
		return t
	}
	all := []tenant.PixelTemplate{mk("", "", 1), mk("", ctClass, 2), mk("US-ROOM-3", "", 3), mk("US-ROOM-3", ctClass, 4)}
	e.ok("CreatePixelTemplates", st.CreatePixelTemplates(e.ctx, all, e.audit(), nil))
	width := func(q tenant.PixelTemplateQuery) int32 {
		got, found, err := st.FindPixelTemplate(e.ctx, q)
		e.ok("FindPixelTemplate", err)
		if !found {
			return 0
		}
		return got.Rectangles[0].Width
	}
	q := tenant.PixelTemplateQuery{Manufacturer: "acme imaging", Model: "scan one", Station: " us-room-3\x00", Rows: 512, Columns: 512, SOPClass: ctClass}
	other := q
	other.Station = "US-ROOM-4"
	none := q
	none.Station = ""
	if w := width(other); w != 2 {
		e.Errorf("a file of another station met template %d, want 2 (any station, its class)", w)
	}
	if w := width(none); w != 2 {
		e.Errorf("a file with no station met template %d, want 2", w)
	}
	for _, want := range []int32{4, 3, 2, 1} {
		if w := width(q); w != want {
			e.Errorf("found template %d, want %d", w, want)
		}
		victim := all[want-1].Key()
		e.ok("DeletePixelTemplate", st.DeletePixelTemplate(e.ctx, victim, e.audit(), nil))
	}
	if w := width(q); w != 0 {
		e.Errorf("found template %d after every one was removed", w)
	}
	bad := mk("  ", "", 1)
	e.wantKind("a station of spaces", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{bad}, e.audit(), nil), fault.Invalid)
}

// testUpdatePixelTemplate guards UpdatePixelTemplate: the template of the
// key is replaced, rectangles and how its device is written, so a look-up
// after it finds the new rectangles and one before it the old, and the
// list holds one template of the key; a key the tenant does not hold is
// NotFound and stores nothing; a template Validate refuses is Invalid; and
// a guard that refuses rolls the change back.
func testUpdatePixelTemplate(e *penv) {
	st, ok := e.p.(tenant.PixelTemplates)
	if !ok {
		e.Fatal("the store keeps no pixel templates")
	}
	old := pixelTemplate("ACME Imaging", "Scan One", 512, 512, "")
	old.Station = "Room 1"
	e.ok("CreatePixelTemplates", st.CreatePixelTemplates(e.ctx, []tenant.PixelTemplate{old}, e.audit(), nil))
	next := old
	next.Manufacturer, next.Station = "ACME IMAGING", "ROOM 1"
	next.Rectangles = []tenant.PixelRect{{X: 7, Y: 7, Width: 7, Height: 7}}
	q := tenant.PixelTemplateQuery{Manufacturer: "acme imaging", Model: "scan one", Station: "room 1", Rows: 512, Columns: 512}

	refuse := func(context.Context) error { return fault.New(fault.Denied, "refused") }
	e.wantKind("a guard that refuses", st.UpdatePixelTemplate(e.ctx, next, "", e.audit(), refuse), fault.Denied)
	if got, _, _ := st.FindPixelTemplate(e.ctx, q); len(got.Rectangles) != 2 {
		e.Errorf("a refused replace changed the template: %+v", got)
	}
	// An etag the stored template does not have is refused in the change's
	// transaction, and the one it has lets the change through; once it is
	// replaced, the etag read before is stale.
	e.wantKind("an etag the template does not have", st.UpdatePixelTemplate(e.ctx, next, next.ETag(), e.audit(), nil), fault.Aborted)
	e.ok("UpdatePixelTemplate with the stored etag", st.UpdatePixelTemplate(e.ctx, next, old.ETag(), e.audit(), nil))
	e.wantKind("the etag read before the replace", st.UpdatePixelTemplate(e.ctx, next, old.ETag(), e.audit(), nil), fault.Aborted)
	e.wantKind("an etag no template could have", st.UpdatePixelTemplate(e.ctx, next, "NOT-AN-ETAG", e.audit(), nil), fault.Invalid)
	e.wantKind("an etag of an update time", st.UpdatePixelTemplate(e.ctx, next, tenant.ETag(at(1)), e.audit(), nil), fault.Invalid)
	e.ok("UpdatePixelTemplate", st.UpdatePixelTemplate(e.ctx, next, "", e.audit(), nil))
	got, found, err := st.FindPixelTemplate(e.ctx, q)
	e.ok("FindPixelTemplate", err)
	if !found || len(got.Rectangles) != 1 || got.Rectangles[0] != next.Rectangles[0] || got.Manufacturer != "ACME IMAGING" || got.Station != "ROOM 1" {
		e.Errorf("after the replace: %+v (found %v), want the new template", got, found)
	}
	list, _, err := st.ListPixelTemplates(e.ctx, master.Page{Limit: 10})
	e.ok("ListPixelTemplates", err)
	if len(list) != 1 {
		e.Errorf("the list holds %d templates after a replace, want 1", len(list))
	}
	missing := next
	missing.Rows = 256
	missing.Rectangles = []tenant.PixelRect{{X: 0, Y: 0, Width: 8, Height: 8}}
	e.wantKind("a key not held", st.UpdatePixelTemplate(e.ctx, missing, "", e.audit(), nil), fault.NotFound)
	invalidOne := next
	invalidOne.Rectangles = nil
	e.wantKind("no rectangle", st.UpdatePixelTemplate(e.ctx, invalidOne, "", e.audit(), nil), fault.Invalid)
}

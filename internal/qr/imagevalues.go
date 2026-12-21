// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// imageValues are the values an image's candidate takes from the instance
// search table: the keys of an IMAGE query on an attribute that table holds
// and the series' metadata line does not (Image Type, Acquisition Number),
// read one search a series. Each image is then matched on its own values,
// a single value matching any value of a multi-valued attribute (PS3.4
// C.2.2.2.1, applied to each value of the attribute), and answered with
// them, rather than every image answered unmatched (FF01).
type imageValues struct {
	// keys are those keys' keywords by tag; none for a query without one.
	keys map[uint32]string
	// parts narrow the search of a series' images to those its keys with a
	// value match; with none, every image is read.
	parts []part
	// asked says one of the keys has a value, not only universal.
	asked bool
	// series is the Series Instance UID rows were read for; rows the values
	// of each of its images found, by SOP Instance UID.
	series string
	rows   map[string]tenant.SearchValues
	// off says the instance search table could not answer (its rows, or an
	// attribute, still being filled): the keys are then answered unmatched
	// (FF01) as an attribute the archive keeps no value of.
	off bool
}

// instanceKeys returns the image values of an IMAGE query's keys: those on
// an attribute the instance search table holds that the image's candidate
// does not hold otherwise (id.held). A sequence key is never one.
func instanceKeys(id prepared, keys []matching.Key) (imageValues, error) {
	var iv imageValues
	if id.level != matching.LevelImage {
		return iv, nil
	}
	for _, k := range keys {
		t := uint32(k.Tag())
		if t == tagQueryRetrieveLevel || id.held(t) || k.Kind() == matching.KeySequence {
			continue
		}
		kw := tag.Tag(t).GetKeyword()
		f, err := query.ParseField(kw)
		if kw == "" || err != nil {
			continue
		}
		if _, ok := search.Registry().ColumnAt(f, query.LevelInstance); !ok {
			continue
		}
		if iv.keys == nil {
			iv.keys = map[uint32]string{}
		}
		iv.keys[t] = kw
		if k.Kind() == matching.KeyUniversal || asksEmpty(k) {
			// An empty value is left to the rows alone, as an image key of a
			// series' search is: the search reads a value that is no number
			// as absent, and the row holds its text.
			continue
		}
		iv.asked = true
		p, ok, err := instancePart(k)
		if err != nil {
			return iv, err
		}
		if ok {
			p.below = ""
			iv.parts = append(iv.parts, p)
		}
	}
	return iv, nil
}

// imageValuesOf puts in an image's candidate its values of the image
// values' keys, reading its series' rows first when they are not read yet,
// and reports whether it may match: an image the narrowed search did not
// find holds no value its keys match, or is hidden.
func (f *finder) imageValuesOf(ctx context.Context, c candidate) (bool, error) {
	iv := &f.inst
	if len(iv.keys) == 0 || iv.off {
		return true, nil
	}
	uid := c[tagSeriesInstanceUID]
	if iv.rows == nil || iv.series != uid {
		if err := f.readImageValues(ctx, uid); err != nil {
			return false, err
		}
		if iv.off {
			return true, nil
		}
	}
	v, ok := iv.rows[c[tagSOPInstanceUID]]
	if !ok {
		return len(iv.parts) == 0, nil
	}
	for t, kw := range iv.keys {
		if vs := v[kw]; len(vs) > 0 {
			c[t] = strings.Join(vs, `\`)
		}
	}
	return true, nil
}

// readImageValues reads the image values of the images of the series uid,
// page by page, ending the query past the rows it may examine. A part no
// index serves is left to each image's own match; an instance search table
// not ready turns the keys off (imageValues.off).
func (f *finder) readImageValues(ctx context.Context, uid string) error {
	iv := &f.inst
	of, _, ok := search.KeyCondition(query.LevelInstance, tagSeriesInstanceUID,
		&query.Leaf{Op: query.OpEqual, Values: []query.Value{{Kind: query.KindText, Text: uid}}})
	if !ok {
		iv.off = true
		return nil
	}
	fields := make([]string, 0, len(iv.keys))
	for _, kw := range iv.keys {
		fields = append(fields, kw)
	}
	slices.Sort(fields)
	parts := iv.parts
	sq := tenant.SearchQuery{Level: query.LevelInstance, Hide: f.hide, Now: f.s.cfg.Now(), Fields: fields, Page: master.Page{Limit: searchPage}}
	rows := map[string]tenant.SearchValues{}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		sq.Condition = andOf(append([]part{{node: of}}, parts...))
		res, err := f.p.Search(ctx, sq)
		var ns *query.NotServedError
		switch {
		case err != nil && errors.As(err, &ns) && len(parts) > 0 && sq.Page.Cursor == "":
			parts, iv.parts = nil, nil
			continue
		case err != nil && fault.KindOf(err) == fault.Precondition:
			iv.off = true
			return nil
		case err != nil:
			return err
		}
		for i, in := range res.Instances {
			var v tenant.SearchValues
			if i < len(res.Values) {
				v = res.Values[i]
			}
			rows[in.SOPInstanceUID] = v
		}
		if len(rows) > f.examineMax {
			return tooManyExamined()
		}
		if res.Next == "" {
			break
		}
		sq.Page.Cursor = res.Next
	}
	iv.series, iv.rows = uid, rows
	return nil
}

// withoutImageKeys returns conds without those of the image values' keys,
// matched on nothing once the instance search table could not answer.
func withoutImageKeys(conds []keyCond, iv imageValues) []keyCond {
	return slices.DeleteFunc(slices.Clone(conds), func(k keyCond) bool { _, ok := iv.keys[k.tag]; return ok })
}

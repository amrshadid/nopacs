// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TemplateRegions works out what the tenant's pixel templates, as they are
// now, fill in an image already archived under this engine's profile: the
// pixel rule of the profile that decides the image, by its header as
// archived and rec, and when that rule fills by template, the rectangles of
// the template that fits it (Engine's PixelTemplates), placed in the image.
// It changes nothing in ds, whose Pixel Data may be left in the file.
//
// It answers nil, and no error, for an image no template is asked to
// cover: one with no Pixel Data, and one whose rule is not a template's or
// that no rule decides. For an image whose rule fills by template but that
// no template fits now, it answers the work with its Rule and no Regions,
// so the caller can list what a template could not reach. A template's
// look-up, and the choice of the pixel rule, read the device rec.Device
// gives, the one the image's series named as received, when the caller
// gives one; otherwise the device's elements of the archived header, so an
// image the profile took its Manufacturer or model out of fits no template,
// and one it took Station Name out of fits only a template for any
// station. A refusal is the *Failure a reception would hold the image for: a rectangle
// outside the image, an image larger than limit (Image.Limit), or pixels
// not described.
func (en *Engine) TemplateRegions(ctx context.Context, ds *dataset.Dataset, rec Reception, limit int64) (*PixelWork, error) {
	if ds == nil {
		return nil, errNoDataset
	}
	if _, ok := ds.Get(tag.Tag(tagPixelData)); !ok || en.pixels == nil || en.templates == nil {
		return nil, nil
	}
	r := &run{en: en, ctx: ctx, top: ds, record: &Record{}, facts: readFacts(ds, rec)}
	r.station, _ = topText(ds, tagStationName)
	if d := rec.Device; d != nil {
		r.useDevice(*d)
	}
	w := &PixelWork{}
	info, infoErr := ds.GetPixelDataInfo()
	if infoErr == nil {
		w.Rows, w.Columns, w.Frames = info.Rows, info.Columns, info.NumberOfFrames
		w.DecodedBytes = decodedBytes(info)
	}
	r.record.Pixels = w
	rule, _ := en.pixels.Pixels(w.Rows, w.Columns, r.facts)
	if rule == nil {
		return nil, nil
	}
	if _, byTemplate := rule.GetRule().GetAction().(*v1.PixelRule_RedactByTemplate); !byTemplate {
		return nil, nil
	}
	w.Rule, w.Origin = rule.GetRule().GetName(), rule.GetOrigin()
	// Not at risk: an archived image no template fits now is left as it is,
	// never held; the reception that archived it already judged its risk.
	if err := r.redactByTemplate(w, Image{Limit: limit}, infoErr, w.Rule); err != nil {
		return nil, err
	}
	return w, nil
}

// useDevice makes the run read d, the device a file named as received, in
// place of the device's elements of its archived header: a profile may
// have removed or replaced them, and what the image was drawn by is what
// it named on arrival.
func (r *run) useDevice(d Device) {
	for s, v := range map[v1.ConditionSubject]string{
		v1.ConditionSubject_CONDITION_SUBJECT_MANUFACTURER: d.Manufacturer,
		v1.ConditionSubject_CONDITION_SUBJECT_MODEL_NAME:   d.Model,
	} {
		if v != "" {
			r.facts[s] = v
		} else {
			delete(r.facts, s)
		}
	}
	r.station = d.Station
}

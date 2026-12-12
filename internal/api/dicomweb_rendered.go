// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strconv"

	gdweb "github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// pictureItem is one instance's frames a request draws, counted from 1.
// src is the instance's frames opened, nil for an instance of a study or a
// series after the first, whose header is read again when its turn comes,
// so a request holds one header beside the first's, never one per
// instance planned.
type pictureItem struct {
	row     instanceRow
	src     *pixelSource
	numbers []int
}

// sourceOf returns the frames of an item, opened again when the plan let
// them go.
func (x *webRequest) sourceOf(ctx context.Context, ls *lines, it pictureItem) (*pixelSource, error) {
	if it.src != nil {
		return it.src, nil
	}
	sl, err := ls.of(ctx, it.row.series)
	if err != nil {
		return nil, err
	}
	return x.openPixels(ctx, sl, it.row.series, it.row.held)
}

// pictures answers rendered resources (PS3.18 10.4.1.1.3) and thumbnails
// (PS3.18 10.4.1.1.6, 9.6) of a study, a series, an instance or a list of
// an instance's frames: each frame drawn by go-dicom's renderer
// (gdweb.Render.Picture: the Modality LUT, the window the request names or
// the image's own, color converted) from its stored bytes read by range
// and checked as frames are, and written as image/jpeg or image/png, the
// one picture alone or several in a multipart/related body.
//
// The instances are found as every retrieve finds them (locate, heldOf),
// so what a retrieve refuses the caller, a masked key's instance archived
// as received among them, is refused here before any byte is read: a
// picture is never a way around a rule of the stored instance. A rendered
// study or series is every frame of every instance with pixel data, in the
// order of a retrieve; its thumbnail, the first frame of the first such
// instance that can be drawn. The work is bounded (pictureBudget) before
// the first frame is decoded.
func (x *webRequest) pictures(ctx context.Context) error {
	thumbnail := x.res.Kind == dicomweb.Thumbnail
	want, err := gdweb.ParseRender(x.r, thumbnail)
	if err != nil {
		return x.refuse(pictureRefusal(err))
	}
	// The annotation parameter (PS3.18 8.3.5.1.1) burns text read from the
	// archived header into the picture: patient draws Patient's Name, ID,
	// Birth Date and Sex, technique the Study Date. A masked key is never
	// shown those, so it is refused any annotation, never drawn one.
	if x.d.Masked() && want.Annotation() != 0 {
		return x.refuse(&dicomweb.Error{Status: http.StatusForbidden, Message: messageAnnotationMasked})
	}
	// Overlay planes (PS3.3 C.9.2) are drawn by default, and a device may
	// write text into one, or into the unused high bits of the samples,
	// which the judgment of burned-in text does not read. A masked key's
	// pictures leave every overlay out.
	if x.d.Masked() {
		want.SetOverlays(false)
	}
	if !thumbnail && len(x.res.FrameNumbers) > MaxPictureFrames {
		return x.refuse(pictureTooLarge("the request names more than " + strconv.Itoa(MaxPictureFrames) + " frames"))
	}
	if err := x.holdRead(); err != nil {
		return x.fail(err)
	}
	t, err := x.locate(ctx)
	if err != nil {
		return x.fail(err)
	}
	if err := x.marked(ctx, t); err != nil {
		return x.fail(err)
	}
	ls := x.newLines()
	defer ls.closeAll()
	items, err := x.planPictures(ctx, t, ls, thumbnail)
	if perr, ok := asWebError(err); ok {
		return x.refuse(perr)
	}
	if err != nil {
		return x.fail(err)
	}
	total := 0
	for _, it := range items {
		total += len(it.numbers)
	}
	if total > 1 && !want.Multipart() {
		return x.refuse(&dicomweb.Error{Status: http.StatusNotAcceptable,
			Message: strconv.Itoa(total) + ` frames are rendered as multipart/related; type="` + want.Media() + `", which the request does not accept; ask for one frame with frames/{n}/rendered`})
	}
	// The first picture is made before anything is written, so one that
	// cannot be drawn is still answered with its status.
	first, err := x.picture(want, items[0].src, items[0].numbers[0])
	if perr, ok := asWebError(err); ok {
		return x.refuse(perr)
	}
	if err != nil {
		return x.fail(err)
	}
	bare := total == 1 && want.Bare()
	var body *multipart.Writer
	stream, stop, err := x.openStream(ctx, func() {
		h := x.w.Header()
		for _, warning := range want.Warnings() {
			h.Add("Warning", dicomweb.Warning(x.r, warning))
		}
		if bare {
			h.Set("Content-Type", want.Media())
			h.Set("Content-Length", strconv.Itoa(len(first)))
		} else {
			h.Set("Content-Type", dicomweb.MediaMultipart+`; type="`+want.Media()+`"; boundary=`+body.Boundary())
		}
		x.w.WriteHeader(http.StatusOK)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	// The frames after the first are read under the recheck of the key.
	items[0].src.ctx = stream.ctx
	body = multipart.NewWriter(stream)
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	if bare {
		if _, err := stream.Write(first); err != nil {
			return stream.end(err, 0)
		}
		return stream.end(nil, 1)
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", want.Media())
	sent := 0
	for _, it := range items {
		src := it.src
		if src == nil {
			if src, err = x.sourceOf(stream.ctx, ls, it); err != nil {
				return stream.end(err, sent)
			}
		}
		for _, n := range it.numbers {
			data := first
			if sent > 0 {
				if err := stream.ctx.Err(); err != nil {
					return stream.end(context.Cause(stream.ctx), sent)
				}
				if data, err = x.picture(want, src, n); err != nil {
					return stream.end(err, sent)
				}
			}
			part, err := body.CreatePart(header)
			if err == nil {
				_, err = part.Write(data)
			}
			if err != nil {
				return stream.end(err, sent)
			}
			sent++
		}
	}
	if err := body.Close(); err != nil {
		return stream.end(err, sent)
	}
	return stream.end(nil, sent)
}

// picture draws frame n of src as the request asks, with the instance's
// ICC profile when it asked for it (iccprofile=yes); the instance's own
// profile is in its header otherwise, which a color space asked for is
// converted from.
func (x *webRequest) picture(want *gdweb.Render, src *pixelSource, n int) ([]byte, error) {
	var profile []byte
	if want.ICCProfile() {
		var err error
		if profile, err = src.attrs.ICCProfile(); err != nil || profile == nil {
			want.WarnNoProfile(err)
			profile = nil
		}
	}
	out, err := want.Picture(src.attrs, src, n, profile)
	if err != nil {
		return nil, pixelFailure(src, err)
	}
	return out, nil
}

// planPictures finds the frames a request draws, within the bounds of the
// work (pictureBudget): the frames named of the instance named, or all of
// them; for a study or a series, every frame of each of its instances
// with pixel data, or for a thumbnail the first frame of the first one
// that can be drawn. An instance without pixel data is 501 when it is
// named (PS3.18 8.5: a SOP Class not rendered) and passed over otherwise;
// a frame number past the last is 404.
func (x *webRequest) planPictures(ctx context.Context, t target, ls *lines, thumbnail bool) ([]pictureItem, error) {
	var budget pictureBudget
	if t.instance != nil {
		sl, err := ls.of(ctx, t.series)
		if err != nil {
			return nil, err
		}
		src, err := x.openPixels(ctx, sl, t.series, *t.instance)
		if fault.KindOf(err) == fault.NotFound && fault.Message(err) == messageNoPixels {
			return nil, &dicomweb.Error{Status: http.StatusNotImplemented, Message: messageNotDrawn}
		}
		if err != nil {
			return nil, err
		}
		if perr := x.maskedPictureRefusal(ctx, src); perr != nil {
			return nil, perr
		}
		numbers := x.res.FrameNumbers
		for _, n := range numbers {
			if n > src.count() {
				return nil, fault.New(fault.NotFound, messageNoFrame)
			}
		}
		switch {
		case thumbnail && len(numbers) > 0:
			// A thumbnail stands for its resource with one picture.
			numbers = numbers[:1]
		case thumbnail:
			numbers = []int{1}
		case len(numbers) == 0:
			numbers = make([]int, src.count())
			for i := range numbers {
				numbers[i] = i + 1
			}
		}
		if perr := budget.add(src, len(numbers)); perr != nil {
			return nil, perr
		}
		return []pictureItem{{row: instanceRow{series: t.series, held: *t.instance}, src: src, numbers: numbers}}, nil
	}
	if thumbnail {
		items, found, err := x.planThumbnail(ctx, t, ls, &budget)
		if found || err != nil {
			return items, err
		}
	}
	var items []pictureItem
	it := x.instancesOf(t)
	for {
		row, ok, err := it.next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		sl, err := ls.of(ctx, row.series)
		if err != nil {
			return nil, err
		}
		src, err := x.openPixels(ctx, sl, row.series, row.held)
		if fault.KindOf(err) == fault.NotFound && fault.Message(err) == messageNoPixels {
			continue
		}
		if _, refused := asWebError(err); refused && thumbnail {
			// A thumbnail is drawn from an instance that can be drawn;
			// one that cannot is passed over, as one without pixels is.
			continue
		}
		if err != nil {
			return nil, err
		}
		// Refused, not passed over, even for a thumbnail: the request ends
		// with the reason a person can act on.
		if perr := x.maskedPictureRefusal(ctx, src); perr != nil {
			return nil, perr
		}
		n := src.count()
		if thumbnail {
			n = 1
		}
		if perr := budget.add(src, n); perr != nil {
			return nil, perr
		}
		numbers := make([]int, n)
		for i := range numbers {
			numbers[i] = i + 1
		}
		item := pictureItem{row: row, numbers: numbers}
		if len(items) == 0 {
			item.src = src
		}
		items = append(items, item)
		if thumbnail {
			break
		}
	}
	if len(items) == 0 {
		return nil, &dicomweb.Error{Status: http.StatusNotImplemented, Message: messageNoneDrawn}
	}
	return items, nil
}

// maskedPictureRefusal returns why no picture of src is drawn for a masked
// key, nil when one may be. A masked key is held by a service outside the
// site, and a picture shows whatever text is burned into the pixels, which
// no header rule removes (PS3.15 E.3.1, Clean Pixel Data Option). So a
// picture is drawn for it only of pixels the archive's own rules know clean,
// judged by what the archive keeps of the instance:
//
//   - the instance's provenance, by the rule every path that hands an
//     archived instance outside asks (tenant.SendRefusal, for a destination
//     not allowed identified data): archived de-identified by a profile
//     version it names whole, and not let through at risk by a pixel rule
//     that accepted it as received;
//   - its archived header, by the judgment a reception holds images by
//     (engine.BurnedInRisk): an image a redact rule or a pixel template
//     filled records Burned In Annotation NO and passes; one still at risk
//     (Burned In Annotation YES, a secondary capture or a modality or SOP
//     class commonly drawn on without NO, a slide's label) does not, which
//     takes in an image a detector filled, whose header keeps what was
//     received since a detector can miss;
//   - its Image Type, stricter than a reception's judgment: an image whose
//     Image Type names a screen save or capture, a dose page or a report
//     (engine.ScreenImageRisk) is stored under its scanner's SOP class and
//     drawn with the person's name on it, so it is refused unless Burned In
//     Annotation says NO;
//   - its face: an MR or CT image that may be a slice of a head, or a
//     rendering of one (deface.MayShowFace), not recorded as defaced
//     (engine.Defaced)
//     is refused unless the tenant's deface.masked-pictures allows it,
//     since a slice through the head, or a sheet of them stacked again,
//     shows the shape of the face a person can be recognized by.
//
// Anything else (an MR or CT image of its scanner of another part of the
// body, or of a head defaced, a reconstruction typed DERIVED\SECONDARY of
// either) is shown. A header without Pixel Data, which the
// judgment would read as no risk, is refused: openPixels found pixels, so
// the header read is not the image's.
func (x *webRequest) maskedPictureRefusal(ctx context.Context, src *pixelSource) error {
	if !x.d.Masked() {
		return nil
	}
	if x.headPictures == nil {
		on, err := x.c.values().OnTenant(x.st).DefaceMaskedPictures(ctx)
		if err != nil {
			return err
		}
		x.headPictures = &on
	}
	if perr := maskedPictureFault(src, *x.headPictures); perr != nil {
		return perr
	}
	return nil
}

// maskedPictureFault is the judgment of maskedPictureRefusal for a masked
// key, heads saying whether the tenant allows pictures of heads not
// defaced.
func maskedPictureFault(src *pixelSource, heads bool) *dicomweb.Error {
	refuse := func(why, fix string) *dicomweb.Error {
		return &dicomweb.Error{Status: http.StatusForbidden, Message: why + ", so its pixels are not known free of burned-in text and no picture of it is drawn for a masked key; " + fix}
	}
	const fixRule = "an administrator can fill the text with a redact pixel rule or a pixel template for its device (nopacs deid template create) in the receiver's profile and run de-identification of its pixels again (nopacs deid rerun --pixels), which records Burned In Annotation NO"
	if code, refused := tenant.SendRefusal(src.held.Provenance(), false); refused {
		switch code {
		case tenant.FailurePixelRiskAccepted:
			return refuse("the instance's image was at risk of burned-in text and a pixel rule of its profile accepted it as received", fixRule)
		case tenant.FailureNoProfileProvenance:
			return refuse("which profile version de-identified the instance cannot be told", "an administrator can run de-identification of it again (nopacs deid rerun)")
		default:
			return refuse("the instance was archived as received", "a person with a key that is not masked can view it")
		}
	}
	if _, ok := src.attrs.Get(tagPixelData); !ok {
		return refuse("the instance's header was read without its Pixel Data", "retrieve it with a key that is not masked")
	}
	// An image that would be cleared by Burned In Annotation NO and holds
	// none is told so, with the fix of keeping the attribute: a profile
	// that keeps only what it names drops it.
	absent := engine.BurnedInAnnotationAbsent(src.attrs)
	unsaid, fix := ", and Burned In Annotation (0028,0301) does not say NO", fixRule
	if absent {
		unsaid = ", and the archived header holds no Burned In Annotation (0028,0301), which a profile that keeps only the attributes it names drops"
		fix = fixAbsent
	}
	if risk, cause := engine.BurnedInRisk(src.attrs); risk {
		if cause == "burned_in_annotation" || cause == "slide_label" {
			return refuse("the instance's archived header says "+riskWords(cause), fixRule)
		}
		return refuse("the instance's archived header says "+riskWords(cause)+unsaid, fix)
	}
	if value, risk := engine.ScreenImageRisk(src.attrs); risk {
		return refuse("the instance's archived Image Type (0008,0008) says "+value+", a picture of a screen or a page, which is drawn with the person's details"+unsaid, fix)
	}
	if !heads && deface.MayShowFace(src.attrs) && !engine.Defaced(src.attrs) {
		return &dicomweb.Error{Status: http.StatusForbidden, Message: messageHeadNotDefaced}
	}
	return nil
}

// messageAnnotationMasked refuses a masked key a picture with text burned in.
const messageAnnotationMasked = "the annotation parameter draws the patient's name, identifier, birth date and sex, or the study date, into the picture, which a masked key is never shown; ask for the picture without annotation"

// messageHeadNotDefaced refuses a masked key the picture of an MR or CT
// image that may show a face, and says what changes it.
const messageHeadNotDefaced = "the instance is an MR or CT image whose Body Part Examined (0018,0015) names the head or neck, or no other part, or a rendering of the head, and its record holds no defacing (code 113102 in De-identification Method Code Sequence (0012,0064)), so a picture of it can show the face and none is drawn for a masked key; an administrator of the installation can turn on defacing for the tenant (setting deface), which removes the face from head series received from then on (series already archived keep it and stay refused), or allow such pictures for masked keys of the tenant (setting deface.masked-pictures true)"

// fixAbsent is what an administrator can do for an image at risk whose
// header lost Burned In Annotation (0028,0301).
const fixAbsent = "an administrator can keep Burned In Annotation (0028,0301) in the receiver's profile, when the device records NO, or fill the text with a redact pixel rule or a pixel template for its device (nopacs deid template create) and run de-identification of its pixels again (nopacs deid rerun --pixels), which records Burned In Annotation NO"

// riskWords says in words why an archived header is at risk of burned-in
// text, for the cause engine.BurnedInRisk names.
func riskWords(cause string) string {
	switch cause {
	case "burned_in_annotation":
		return "Burned In Annotation (0028,0301) YES"
	case "secondary_capture":
		return "a secondary capture"
	case "sop_class":
		return "a SOP class of images commonly drawn on"
	case "slide_label":
		return "a slide's label or overview image"
	}
	return "a modality of images commonly drawn on"
}

// pictureRefusal is the refusal go-dicom gives a request for pictures it
// cannot meet (a media type it does not write, a parameter not well
// formed), with its status.
func pictureRefusal(err error) *dicomweb.Error {
	var re *gdweb.RequestError
	if errors.As(err, &re) {
		return &dicomweb.Error{Status: re.Status(), Message: re.Error()}
	}
	return &dicomweb.Error{Status: http.StatusBadRequest, Message: "the request's rendering parameters cannot be read"}
}

// thumbnailCandidate is an instance a thumbnail may be drawn from, with what
// its catalog line says of its pixels.
type thumbnailCandidate struct {
	row     instanceRow
	decoded int64
	tiled   bool
}

// planThumbnail finds the one picture a thumbnail of a study or a series
// stands for, from what the catalog's lines say alone, so no header is read
// but the chosen one's (PS3.18 10.4.1.1.6 leaves the choice to the server):
// of a whole slide image the level with the fewest pixels, its first tile,
// which keeps the work within transcode.max-bytes however large the slide;
// otherwise the middle instance, its middle frame when it has several, which
// shows more of the anatomy than the first slice. found is false when no line
// says it, a line written without the image attributes, and the caller
// draws the first instance that can be drawn.
func (x *webRequest) planThumbnail(ctx context.Context, t target, ls *lines, budget *pictureBudget) (items []pictureItem, found bool, err error) {
	var cands []thumbnailCandidate
	it := x.instancesOf(t)
	for {
		row, ok, err := it.next(ctx)
		if err != nil {
			return nil, false, err
		}
		if !ok {
			break
		}
		sl, err := ls.of(ctx, row.series)
		if err != nil {
			return nil, false, err
		}
		line, err := sl.line(ctx, row.held.SOPInstanceUID)
		if err != nil {
			return nil, false, err
		}
		if d := line.DecodedBytes(); d > 0 {
			cands = append(cands, thumbnailCandidate{row: row, decoded: d, tiled: line.Tiled()})
		}
	}
	if len(cands) == 0 {
		return nil, false, nil
	}
	cands = orderThumbnailCandidates(cands)
	for _, c := range cands {
		sl, err := ls.of(ctx, c.row.series)
		if err != nil {
			return nil, false, err
		}
		src, err := x.openPixels(ctx, sl, c.row.series, c.row.held)
		if _, refused := asWebError(err); refused {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if perr := x.maskedPictureRefusal(ctx, src); perr != nil {
			return nil, false, perr
		}
		frame := 1
		if !c.tiled {
			frame = src.count()/2 + 1
		}
		if perr := budget.add(src, 1); perr != nil {
			return nil, false, perr
		}
		return []pictureItem{{row: c.row, src: src, numbers: []int{frame}}}, true, nil
	}
	return nil, false, nil
}

// orderThumbnailCandidates puts the instances a thumbnail may be drawn from in
// the order they are tried: for a whole slide image (any candidate tiled) the
// levels of its pyramid from the fewest pixels to the most, the instances that
// are not tiled (a label, an overview) left out; otherwise the middle
// instance first and the others after it in order.
func orderThumbnailCandidates(cands []thumbnailCandidate) []thumbnailCandidate {
	if slices.ContainsFunc(cands, func(c thumbnailCandidate) bool { return c.tiled }) {
		cands = slices.DeleteFunc(slices.Clone(cands), func(c thumbnailCandidate) bool { return !c.tiled })
		slices.SortStableFunc(cands, func(a, b thumbnailCandidate) int {
			switch {
			case a.decoded < b.decoded:
				return -1
			case a.decoded > b.decoded:
				return 1
			}
			return 0
		})
		return cands
	}
	if mid := len(cands) / 2; mid > 0 {
		return append([]thumbnailCandidate{cands[mid]}, slices.Delete(slices.Clone(cands), mid, mid+1)...)
	}
	return cands
}

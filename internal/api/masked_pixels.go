// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A masked key is held by a service outside the site, and an instance's
// pixels show whatever text is burned into them, which no header rule
// removes (PS3.15 E.3.1, Clean Pixel Data Option), and, for a slice of a
// head, the face a person is recognized by (PS3.15 E.3.2, Clean Recognizable
// Visual Features Option). So the pixels of an instance reach such a key only
// when the archive's own rules know them clean (maskedPixelFault), however
// they are asked for: drawn as a picture or a thumbnail, or handed out as
// stored, in frames, bulk data, a retrieved or downloaded file, a link or a
// package. One judgment serves every route, so no route is a way around
// another's refusal.

// maskedPixelFault returns why the pixels of the instance held, whose
// archived header is attrs, are given to a masked key neither as a picture
// nor as stored, nil when they may be; heads says whether the tenant allows
// such a key the images of heads not defaced (deface.masked-pictures). It
// judges by what the archive keeps of the instance:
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
//     shows the person's name, so it is refused unless Burned In
//     Annotation says NO;
//   - its face: an MR or CT image that may be a slice of a head, or a
//     rendering of one (deface.MayShowFace), not recorded as defaced
//     (engine.Defaced) is refused unless heads, since a slice through the
//     head, or a sheet of them stacked again, shows the shape of the face.
//     An image of another part whose series may hold a head all the same by
//     its defacing record is refused beside this (pixelGate.headInSeries).
//
// Anything else (an MR or CT image of its scanner of another part of the
// body, or of a head defaced, a reconstruction typed DERIVED\SECONDARY of
// either) is given. A header without pixel data, which the judgment would
// read as no risk, is refused: the caller found pixels, so the header read
// is not the image's.
func maskedPixelFault(held tenant.SeriesInstance, attrs *dataset.Dataset, heads bool) *dicomweb.Error {
	refuse := func(why, fix string) *dicomweb.Error {
		return &dicomweb.Error{Status: http.StatusForbidden, Message: why + ", so its pixels are not known free of burned-in text, and neither a picture of them nor the pixels as stored are given to a masked key; " + fix}
	}
	const fixRule = "an administrator can fill the text with a redact pixel rule or a pixel template for its device (nopacs deid template create) in the receiver's profile and run de-identification of its pixels again (nopacs deid rerun --pixels), which records Burned In Annotation NO"
	if code, refused := tenant.SendRefusal(held.Provenance(), false); refused {
		switch code {
		case tenant.FailurePixelRiskAccepted:
			return refuse("the instance's image was at risk of burned-in text and a pixel rule of its profile accepted it as received", fixRule)
		case tenant.FailureNoProfileProvenance:
			return refuse("which profile version de-identified the instance cannot be told", "an administrator can run de-identification of it again (nopacs deid rerun)")
		default:
			return refuse("the instance was archived as received", "a person with a key that is not masked can view it")
		}
	}
	if !holdsPixels(attrs) {
		return refuse("the instance's header was read without its Pixel Data", "retrieve it with a key that is not masked")
	}
	// An image that would be cleared by Burned In Annotation NO and holds
	// none is told so, with the fix of keeping the attribute: a profile
	// that keeps only what it names drops it.
	absent := engine.BurnedInAnnotationAbsent(attrs)
	unsaid, fix := ", and Burned In Annotation (0028,0301) does not say NO", fixRule
	if absent {
		unsaid = ", and the archived header holds no Burned In Annotation (0028,0301), which a profile that keeps only the attributes it names drops"
		fix = fixAbsent
	}
	if risk, cause := engine.BurnedInRisk(attrs); risk {
		if cause == "burned_in_annotation" || cause == "slide_label" {
			return refuse("the instance's archived header says "+riskWords(cause), fixRule)
		}
		return refuse("the instance's archived header says "+riskWords(cause)+unsaid, fix)
	}
	if value, risk := engine.ScreenImageRisk(attrs); risk {
		return refuse("the instance's archived Image Type (0008,0008) says "+value+", a picture of a screen or a page, which shows the person's details"+unsaid, fix)
	}
	if !heads && deface.MayShowFace(attrs) && !engine.Defaced(attrs) {
		return &dicomweb.Error{Status: http.StatusForbidden, Message: messageHeadNotDefaced}
	}
	return nil
}

// pixelTags are the elements that hold an image's samples (PS3.3 C.7.6.3):
// Pixel Data, Float Pixel Data and Double Float Pixel Data.
var pixelTags = []tag.Tag{tagPixelData, tag.New(0x7FE0, 0x0008), tag.New(0x7FE0, 0x0009)}

// holdsPixels reports whether attrs holds one of the elements of an image's
// samples.
func holdsPixels(attrs *dataset.Dataset) bool {
	if attrs == nil {
		return false
	}
	for _, t := range pixelTags {
		if _, ok := attrs.Get(t); ok {
			return true
		}
	}
	return false
}

// messageHeadNotDefaced refuses a masked key the pixels of an MR or CT
// image that may show a face, and says what changes it.
const messageHeadNotDefaced = "the instance is an MR or CT image whose Body Part Examined (0018,0015) names the head or neck, a part scanned with the head in view (the cervical spine, the spine, the whole body), or no part nopacs knows, or whose series defacing judged to hold a head, or a rendering of the head, and its record holds no defacing (code 113102 in De-identification Method Code Sequence (0012,0064)), so its pixels can show the face, and neither a picture of them nor the pixels as stored are given to a masked key; an administrator of the installation can turn on defacing for the tenant (setting deface), which removes the face from head series received from then on (series already archived keep it and stay refused), or allow such images for masked keys of the tenant (setting deface.masked-pictures true)"

// messageHeaderUnread refuses a masked key the pixels of an instance whose
// header cannot be read to judge them: a judgment that cannot be made never
// lets them out.
const messageHeaderUnread = "the instance's archived header cannot be read to judge whether its pixels are free of burned-in text and of a face, so they are not given to a masked key; retrieve it with a key that is not masked"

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

// pixelGate applies maskedPixelFault to the instances one request of a
// masked key would hand out: it reads the tenant's deface.masked-pictures
// and receiver.header-limit once, and judges each instance once, by its SOP
// Instance UID and archived checksum, however many passes of the request
// ask. A nil gate, a request of a key that is not masked, refuses nothing.
// It is one request's, used by one goroutine.
type pixelGate struct {
	c     *core
	st    tenant.Store
	heads *bool
	bound int64
	// judged holds each instance's judgment: nil for one whose pixels may
	// be given.
	judged map[judgedInstance]*dicomweb.Error
	// headIn says of each series asked whether its record names a head in it.
	headIn map[string]bool
}

// judgedInstance names one archived revision of an instance.
type judgedInstance struct {
	uid string
	sum tenant.SHA256
}

// pixelGateFor returns the gate of d's request on the tenant whose store is
// st, nil when d is not a masked key.
func (c *core) pixelGateFor(d access.Decision, st tenant.Store) *pixelGate {
	if !d.Masked() {
		return nil
	}
	return c.pixelGateOn(st)
}

// pixelGateOn returns a gate on the tenant whose store is st, for what is
// read as a masked key reads whoever asks: a package a masked key made.
func (c *core) pixelGateOn(st tenant.Store) *pixelGate {
	return &pixelGate{c: c, st: st, judged: map[judgedInstance]*dicomweb.Error{}, headIn: map[string]bool{}}
}

// judge returns maskedPixelFault of an instance whose header attrs a caller
// read, with the tenant's deface.masked-pictures; an error only when the
// setting cannot be read.
func (g *pixelGate) judge(ctx context.Context, held tenant.SeriesInstance, attrs *dataset.Dataset) (*dicomweb.Error, error) {
	if g == nil {
		return nil, nil
	}
	if g.heads == nil {
		on, err := g.c.values().OnTenant(g.st).DefaceMaskedPictures(ctx)
		if err != nil {
			return nil, err
		}
		g.heads = &on
	}
	if perr := maskedPixelFault(held, attrs, *g.heads); perr != nil || *g.heads {
		return perr, nil
	}
	in, err := g.headInSeries(ctx, attrs)
	if err != nil || !in {
		return nil, err
	}
	return &dicomweb.Error{Status: http.StatusForbidden, Message: messageHeadNotDefaced}, nil
}

// headInSeries reports whether an image labeled as a part that seldom shows a
// face, and not defaced, is of a series whose record says it may: defacing
// found a head in it that it could not deface, or defaced a part of it alone.
// The label of such a series is known to be wrong, or too narrow.
func (g *pixelGate) headInSeries(ctx context.Context, attrs *dataset.Dataset) (bool, error) {
	if !deface.MayReachHead(attrs) || engine.Defaced(attrs) {
		return false, nil
	}
	uid, err := attrs.GetTextValue(tag.New(0x0020, 0x000E))
	if uid = strings.Trim(uid, " \x00"); err != nil || uid == "" {
		return false, nil
	}
	if in, ok := g.headIn[uid]; ok {
		return in, nil
	}
	store, err := g.c.pipeline(g.st)
	if err != nil {
		return false, err
	}
	d, err := store.SeriesDefacing(ctx, uid)
	if err != nil {
		return false, err
	}
	// A scout is judged by its own label; any other reason that applies says
	// a head may be there.
	in := d != nil && !d.Defaced && d.Reason != tenant.DefaceCauseLocalizer && deface.Reason(d.Reason).Applies()
	g.headIn[uid] = in
	return in, nil
}

// stored returns the refusal of handing the stored bytes of the instance
// held, its file read through store, to the masked key: nil for an instance
// whose pixels, if it has any, maskedPixelFault judges clean and whose file
// carries no overlay or icon (storedPictureFault). Its header is read as a
// picture's is (readPictureHeader), bulk data skipped. An instance whose header cannot be read
// is refused (messageHeaderUnread): the gate fails closed. The error is the
// request's end, or a setting that cannot be read, never the instance's.
func (g *pixelGate) stored(ctx context.Context, store blob.Store, held tenant.SeriesInstance) (*dicomweb.Error, error) {
	if g == nil {
		return nil, nil
	}
	k := judgedInstance{uid: held.SOPInstanceUID, sum: held.ArchivedSHA256}
	if perr, ok := g.judged[k]; ok {
		return perr, nil
	}
	perr, err := g.read(ctx, store, held)
	if err != nil {
		return nil, err
	}
	g.judged[k] = perr
	return perr, nil
}

// judgedBefore reports whether the instance held was judged by this gate
// (stored) and, when it was, whether it was refused.
func (g *pixelGate) judgedBefore(held tenant.SeriesInstance) (refused, judged bool) {
	if g == nil {
		return false, false
	}
	perr, judged := g.judged[judgedInstance{uid: held.SOPInstanceUID, sum: held.ArchivedSHA256}]
	return perr != nil, judged
}

// read judges the instance held from its header, read from store as a
// picture's is (readPictureHeader) within the bound every header read of a
// request keeps (headerBoundOf). An instance with pixels is judged by
// maskedPixelFault; every instance, with pixels or without, is judged for
// the overlays and icons its file carries (storedPictureFault), which a
// picture leaves out.
func (g *pixelGate) read(ctx context.Context, store blob.Store, held tenant.SeriesInstance) (*dicomweb.Error, error) {
	if g.bound == 0 {
		limit, err := g.c.values().HeaderLimit(ctx)
		if err != nil {
			return nil, err
		}
		g.bound = headerBoundOf(limit)
	}
	df, err := readPictureHeader(ctx, store, held, g.bound)
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		// go-dicom's text may quote bytes of the file; the fixed message
		// says what failed.
		return &dicomweb.Error{Status: http.StatusForbidden, Message: messageHeaderUnread}, nil
	}
	attrs := df.GetDataset()
	if df.PixelDataElement() != nil {
		perr, err := g.judge(ctx, held, attrs)
		if perr != nil || err != nil {
			return perr, err
		}
	}
	// Asked of an instance without pixels of its own too: its file hands
	// out an overlay or an icon all the same.
	return storedPictureFault(attrs), nil
}

// denied is stored with its refusal as the API's error, a denial of what
// the key may see, for the routes that answer by the contract's codes.
func (g *pixelGate) denied(ctx context.Context, store blob.Store, held tenant.SeriesInstance) error {
	perr, err := g.stored(ctx, store, held)
	if err != nil {
		return err
	}
	if perr != nil {
		return fault.New(fault.Denied, perr.Message)
	}
	return nil
}

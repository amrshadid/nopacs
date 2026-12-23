// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive/header"
)

// The causes of a hold TightenFile makes of its own over an image's pixels
// (the quarantine reason is deid_failed).
const (
	// TightenPixelRules: the newer version has pixel rules that would change
	// the image, and the archived pixels are not those the older version
	// left without a pixel rule of its own: the older version has pixel
	// rules too (its fill is already in the pixels, and the last rule that
	// matches decides, so the newer one's is not what a reception makes), or
	// the caller cannot say whether the pixels are as received
	// (TightenOptions.PixelsAsReceived nil).
	TightenPixelRules = "rerun_pixel_rules"
	// TightenPixelChanged: the newer version changes the image's own pixel
	// data (Pixel Data, Float or Double Float Pixel Data at the top level),
	// as when it clears an overlay embedded in the pixels that the older
	// version kept, and the caller cannot say whether the pixels are as
	// received (TightenOptions.PixelsAsReceived nil), or the element is not
	// Pixel Data.
	TightenPixelChanged = "rerun_pixel_changed"
	// TightenPixelsNotOriginal: the newer version would change the pixels,
	// and the archived pixels are not known to be those received: the
	// series was defaced (its catalog record, or the file's Clean
	// Recognizable Visual Features code, PS3.15 E.3.2), or a correction
	// rewrote the instance since its reception.
	TightenPixelsNotOriginal = "rerun_pixels_not_original"
	// TightenPixelConditions: a pixel rule of the newer version reads, by a
	// condition or to choose a template by device, an element the older
	// version did not keep as received, or a fact of the reception that is
	// no longer known: whether it matches the archived file as it matched
	// the file received cannot be told.
	TightenPixelConditions = "rerun_pixel_conditions"
)

// ArchivedImage is what TightenFile knows of an archived file's image when
// it asks TightenOptions.PixelsAsReceived whether the newer version's pixel
// rules may be judged, or made, over it as over the image received.
type ArchivedImage struct {
	// SeriesUID is the archived file's Series Instance UID.
	SeriesUID string
	// Kept holds the top-level elements the older version kept as
	// received: a condition on any other reads a value the archive wrote.
	Kept map[uint32]bool
	// Changes: the newer version would change the pixels (a fill, an
	// embedded overlay's bit cleared); false when it is asked only whether
	// its rules decide the archived image as they decided the one received.
	Changes bool
	// Defaced: the file's method record holds the Clean Recognizable Visual
	// Features code (PS3.15 E.3.2): its pixels are not those received.
	Defaced bool
	// Worked: the file's method record says a pixel rule filled the image
	// at its reception (the Clean Pixel Data code, PS3.15 E.3.1, or the
	// detector's note), or cannot say (Float or Double Float Pixel Data,
	// whose fill records no code): its pixels are not those received.
	Worked bool
}

// The elements a re-run's work on the pixels writes besides the header's
// (PS3.3 C.7.6.1, C.7.6.3, PS3.5 A.4).
const (
	pixelDataTag     = 0x7FE00010
	burnedInTag      = 0x00280301
	offsetTableTag   = 0x7FE00001
	offsetLengthsTag = 0x7FE00002
	photometricTag   = 0x00280004
	planarTag        = 0x00280006
)

// tightenPixels is what a re-run knows of the newer version's work on an
// archived file's pixels, and whether it may be made in the file.
//
// A reception under the newer version fills the pixels it received by the
// version's pixel rule (PS3.15 E.3.1, the Clean Pixel Data Option) and
// clears an embedded overlay's bit the version does not keep (PS3.5
// 8.1.2). The archived pixels are those received when the older version
// had no pixel rule of its own and nothing changed them since: then the
// engine's own pixel step, run over them (engine.ApplyImage), makes what a
// reception under the newer version makes, and the file carries what that
// reception writes of it (Burned In Annotation NO, the option's code in
// the method record). Otherwise the file is held: a fill over pixels
// already filled, defaced or of another revision is not what any reception
// makes.
type tightenPixels struct {
	o              TightenOptions
	older, newer   *engine.Record
	archived       *dataset.Dataset
	scratch        *dataset.Dataset
	h              *header.Header
	asked, allowed bool
	hold           map[string]string
}

// filled reports whether a pixel rule of the newer version fills regions
// of the image that the older version's run does not fill alike.
func (p *tightenPixels) filled() bool {
	nw := p.newer.Pixels
	if nw == nil || len(nw.Regions) == 0 {
		return false
	}
	ow := p.older.Pixels
	return ow == nil || !slices.Equal(ow.Regions, nw.Regions) || !slices.Equal(ow.OverlayBits, nw.OverlayBits)
}

// allow answers nil when the newer version's work on the pixels may be
// made in the archived file, or the details the file is held with
// (deid_failed). It judges once per file; an error is a cause that is not
// the file's.
func (p *tightenPixels) allow(ctx context.Context) (map[string]string, error) {
	if p.asked {
		return p.hold, nil
	}
	hold, err := p.judge(ctx)
	if err != nil {
		return nil, err
	}
	p.asked, p.hold, p.allowed = true, hold, hold == nil
	return hold, nil
}

// judge works out allow's answer, the cheap refusals first.
func (p *tightenPixels) judge(ctx context.Context) (map[string]string, error) {
	w := p.newer.Pixels
	if p.o.PixelsAsReceived == nil || w == nil {
		if p.filled() {
			return map[string]string{"cause": TightenPixelRules}, nil
		}
		return map[string]string{"cause": TightenPixelChanged, "path": fmt.Sprintf("%08X", pixelDataTag)}, nil
	}
	if ow := p.older.Pixels; ow != nil && ow.Rule != "" {
		// A pixel rule of the older version decides the image: what it did
		// is in the pixels already.
		return map[string]string{"cause": TightenPixelRules}, nil
	}
	if w.Decoded {
		// A fill of an image in a lossy syntax, or one no coder writes,
		// writes it native (PS3.3 C.7.6.1.1.5), a new transfer syntax that the
		// catalog is built on.
		return map[string]string{"cause": TightenCatalogElement, "path": "00020010"}, nil
	}
	for _, t := range []uint32{photometricTag, planarTag} {
		if !sameElement(p.archived, p.scratch, t) {
			// The coder described the samples it wrote otherwise (a color
			// JPEG 2000 image become YBR_RCT): how the pixels are laid out,
			// which the catalog is built on.
			return map[string]string{"cause": TightenCatalogElement, "path": fmt.Sprintf("%08X", t)}, nil
		}
	}
	if engine.Defaced(p.archived) {
		return map[string]string{"cause": TightenPixelsNotOriginal}, nil
	}
	if pixelsWorked(p.archived) {
		// A pixel rule of a layer the older run no longer shows (a base
		// profile of the time, a rule whose condition no longer holds) filled
		// the image at reception, as its record says.
		return map[string]string{"cause": TightenPixelRules}, nil
	}
	return p.ask(ctx, true)
}

// matched answers nil when newer's pixel rules decide the archived image as
// they decided the image received, or the details the file is held with:
// a rule whose conditions read what the older version changed may match the
// archived file where it did not match the file received, or the reverse,
// and either way the file is not what a reception under newer makes, even
// when nothing of it would change. Asked of every file with an image, but
// one whose fill allow judges (it asks the same with the rest).
func (p *tightenPixels) matched(ctx context.Context) (map[string]string, error) {
	if p.o.PixelsAsReceived == nil || p.newer.Pixels == nil || p.filled() {
		return nil, nil
	}
	return p.ask(ctx, false)
}

// ask asks the caller (TightenOptions.PixelsAsReceived) and answers the
// details of its hold, nil for none.
func (p *tightenPixels) ask(ctx context.Context, changes bool) (map[string]string, error) {
	kept := map[uint32]bool{}
	for _, e := range p.older.Entries {
		if e.Action == "keep" && !strings.Contains(e.Path, "/") {
			kept[e.Tag] = true
		}
	}
	seriesUID, _ := p.h.UID(header.SeriesUID)
	cause, err := p.o.PixelsAsReceived(ctx, ArchivedImage{SeriesUID: seriesUID, Kept: kept, Changes: changes,
		Defaced: engine.Defaced(p.archived), Worked: pixelsWorked(p.archived)})
	if err != nil {
		return nil, err
	}
	if cause != "" {
		return map[string]string{"cause": cause}, nil
	}
	return nil, nil
}

// recordsFill reports whether e is the Burned In Annotation NO the engine
// writes of a fill that allow let through (engine.Engine.ApplyImage).
func (p *tightenPixels) recordsFill(e engine.Entry) bool {
	return p.allowed && e.Tag == burnedInTag && e.Rule < 0 && e.Action == "set" && !strings.Contains(e.Path, "/")
}

// withPixelData adds to changes the Pixel Data a fill allowed rewrites,
// when no entry named it (a fill has none of its own), so the rewrite
// takes it from the newer version's run.
func (p *tightenPixels) withPixelData(changes []Tightening) []Tightening {
	if !p.allowed || !p.filled() {
		return changes
	}
	path := fmt.Sprintf("%08X", pixelDataTag)
	if slices.ContainsFunc(changes, func(c Tightening) bool { return c.Path == path }) {
		return changes
	}
	action := p.newer.Pixels.Action
	if action == "" {
		action = "redact"
	}
	return append(changes, Tightening{Path: path, Tag: pixelDataTag, Action: action})
}

// dropOffsetTable removes from ds the Extended Offset Table the newer
// version's run removed once the frames were laid out anew (PS3.5 A.4), so
// a table never points into frames coded again.
func (p *tightenPixels) dropOffsetTable(ds *dataset.Dataset) {
	if !p.allowed {
		return
	}
	for _, t := range []uint32{offsetTableTag, offsetLengthsTag} {
		if _, has := p.scratch.Get(tag.Tag(t)); !has {
			ds.Remove(tag.Tag(t))
		}
	}
}

// grown is how much larger than the archived file the rewrite may be: the
// image decoded, when the newer version's run coded its pixels again
// (grown).
func (p *tightenPixels) grown() int64 {
	if !p.allowed {
		return 0
	}
	return grown(p.newer)
}

// sameElement reports whether a and b hold the top-level element of tag t
// alike: both without it, or both with the same bytes.
func sameElement(a, b *dataset.Dataset, t uint32) bool {
	ea, okA := a.Get(tag.Tag(t))
	eb, okB := b.Get(tag.Tag(t))
	if okA != okB {
		return false
	}
	if !okA {
		return true
	}
	ba, _ := ea.Bytes()
	bb, _ := eb.Bytes()
	return bytes.Equal(ba, bb)
}

// pixelLimitOf is the pixel limit a re-run works within: limit, or
// DefaultPixelLimit when it gives none.
func pixelLimitOf(limit int64) int64 {
	if limit <= 0 {
		return DefaultPixelLimit
	}
	return limit
}

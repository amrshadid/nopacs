// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/amrshadid/nopacs/internal/mcp"
)

// The JSON Schema pieces of the view tools.
const (
	schemaViewSeries = `"patient": {"type": "string", "description": "The patient's label. Give the three labels or id."}, ` +
		`"study": {"type": "string", "description": "The study's label."}, ` +
		`"series": {"type": "string", "description": "The series' label, as list_series answers it."}, ` +
		`"id": {"type": "string", "description": "The series' id instead of the three labels, as list_series answers it."}`
	schemaViewWindow = `"window": {"type": "string", "enum": ["image", "brain", "subdural", "soft_tissue", "mediastinum", "lung", "liver", "bone"], "description": "A window preset, in Hounsfield units for CT; image (the default) keeps the image's own window."}, ` +
		`"window_center": {"type": "number", "description": "A window's center instead of a preset, with window_width, in the units of the image's values after its rescale."}, ` +
		`"window_width": {"type": "number", "minimum": 1, "description": "The window's width, with window_center."}`
	schemaViewImage = `"image": {"type": "integer", "minimum": 1, "description": "The image by its number in the series' order (as the series and sheet modes number them). Or give position and frame."}, ` +
		`"position": {"type": "integer", "minimum": 1, "description": "The instance by its position in the series, ordered by Instance Number; the middle one when not given."}, ` +
		`"frame": {"type": "integer", "minimum": 1, "description": "The frame of a multi-frame instance; its middle frame when not given."}`
	schemaViewFormat = `"format": {"type": "string", "enum": ["jpeg", "png"], "description": "The picture's format, jpeg when not given."}`
)

// The modes of the tool that shows images, each what one tool of its own
// answered before: a page of every image, one image, a sheet of tiles, and
// every attribute of one image.
const (
	toolViewImages = "view_images"
	viewModeSeries = "series"
	viewModeImage  = "instance"
	viewModeSheet  = "sheet"
	viewModeHeader = "attributes"
)

// viewTools is the one tool that shows an assistant a series' images and
// describes them, with a mode for each way of looking. Every picture is drawn
// by the server's rendering service, which refuses a masked key the pictures
// of an instance archived as received or whose pixels are not known free of
// burned-in text, and records each request in the audit log under the key.
func (t *mcpTools) viewTools() []mcp.Tool {
	return []mcp.Tool{{
		Name: toolViewImages, Title: "Look at a series' images",
		Description: "Look at the images of a series, in the mode asked. " +
			"Mode sheet: many images tiled into one picture, in order, each tile labeled in yellow with its instance number (series of single-frame files), its frame number (one multi-frame file) or both as instance:frame; the text lists each tile's image number and place; a volume of a few hundred slices is seen in a few sheets (call again with start set to nextStart); the quickest look at a whole volume. " +
			"Mode series: every image of the series in order, a page at a time: instances by Instance Number, each multi-frame instance's frames in order, each with where it is (image number, instance position and number, frame, slice location, image position) and the page with the series' technique (modality, sequence, TR, TE, slice thickness, ...); call again with start set to nextStart until complete is true. " +
			"Mode instance: one image at up to 1024 pixels, by its image number, or by the instance's position in the series and a frame (the middle instance and its middle frame when not given), with where it is and the series' technique. " +
			"Mode attributes: every archived, de-identified attribute of one instance in the DICOM JSON model keyed by tag (bulk data left out), with, for an enhanced multi-frame instance, its Shared Functional Groups and the Per-frame Functional Groups of the frames asked (PS3.3 C.7.6.16: each frame's position, orientation, sequence, timing); page through the frames with frame and frame_count; it answers text, no picture. " +
			"A picture is drawn only of an instance archived de-identified whose pixels the archive knows free of burned-in text; others are refused with the reason and what an administrator can do.",
		InputSchema: schema([]string{"tenant", "mode"}, schemaTenant,
			`"mode": {"type": "string", "enum": ["`+viewModeSheet+`", "`+viewModeSeries+`", "`+viewModeImage+`", "`+viewModeHeader+`"], "description": "How to look: sheet (many images tiled in one picture), series (every image, a page at a time), instance (one image) or attributes (every attribute of one image, as text)."}`,
			schemaViewSeries, schemaViewImage,
			`"start": {"type": "integer", "minimum": 1, "description": "Modes sheet and series: the image number to start at, 1 when not given; nextStart of the previous answer for the next."}`,
			`"count": {"type": "integer", "minimum": 1, "maximum": 50, "description": "Mode series: the most images of the page, 8 when not given; a page also ends before its pictures pass 5 MiB."}`,
			`"tiles": {"type": "integer", "minimum": 1, "maximum": 100, "description": "Mode sheet: the most tiles of the sheet, as many as fit when not given (64 at the default tile size)."}`,
			`"tile_size": {"type": "integer", "minimum": 64, "maximum": 256, "description": "Mode sheet: the side of each tile in pixels, 128 when not given; a sheet is at most 1024 pixels a side."}`,
			`"size": {"type": "integer", "minimum": 32, "maximum": 1024, "description": "Modes series and instance: the longest side of each picture in pixels, 512 when not given; an image is never enlarged."}`,
			`"frame_count": {"type": "integer", "minimum": 1, "maximum": 500, "description": "Mode attributes: how many frames' Per-frame Functional Groups to answer from frame on, 1 when not given."}`,
			schemaViewWindow, schemaViewFormat),
		Answer: t.viewImages,
	}}
}

// viewImages answers view_images: the mode picks which look it is.
func (t *mcpTools) viewImages(ctx context.Context, args mcp.Args) ([]mcp.Content, error) {
	mode, err := mcpText(args, "mode")
	if err != nil {
		return nil, err
	}
	switch mode {
	case viewModeSheet:
		return t.contactSheet(ctx, args)
	case viewModeSeries:
		return t.viewSeries(ctx, args)
	case viewModeImage:
		return t.viewInstance(ctx, args)
	case viewModeHeader:
		text, err := t.imageAttributes(ctx, args)
		if err != nil {
			return nil, err
		}
		return []mcp.Content{mcp.TextPart(text)}, nil
	}
	return nil, mcpInvalid(`"mode" is sheet, series, instance or attributes`)
}

// viewStart opens a call of a view tool: the rendering service's client,
// and the series read and ordered through it.
func (t *mcpTools) viewStart(ctx context.Context, args mcp.Args) (seriesRef, *viewSeries, *webCall, error) {
	ref, err := readSeriesRef(args)
	if err != nil {
		return ref, nil, nil, err
	}
	w, err := t.newWebCall(ref.tenant)
	if err != nil {
		return ref, nil, nil, err
	}
	s, err := t.loadSeries(ctx, ref, w)
	return ref, s, w, err
}

// jsonPart is v as a text part of compact JSON.
func jsonPart(v any) (mcp.Content, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return mcp.Content{}, errors.New("INTERNAL: an answer could not be written as JSON")
	}
	return mcp.TextPart(string(b)), nil
}

// mcpViewBatchBytes bounds what one request for pictures may answer when
// no page budget is given (a contact sheet's tiles), well below
// mcpViewMaxAnswer.
const mcpViewBatchBytes = 16 << 20

// pictureBound is the most bytes a picture drawn in a box of w by h may
// take, for a JPEG or a PNG of up to three samples a pixel: the bound a
// request's frames are counted against, so the archive is never asked to
// draw, and record as viewed, a frame the answer would not deliver.
func pictureBound(w, h int) int { return w*h*3 + 4096 }

// renderImages draws images from..to of s (counted from 1, inclusive), one
// request for each run of frames of one instance, each request asking for
// no more frames than the bytes left of budget hold at their largest
// (mcpViewBatchBytes when budget is zero, without stopping). With a budget
// it stops before a request that could pass it, keeping at least one
// picture; every picture drawn is delivered.
func (w *webCall) renderImages(ctx context.Context, s *viewSeries, from, to int, o renderOptions, budget int) ([][]byte, error) {
	var out [][]byte
	total := 0
	for k := from; k <= to; {
		im := s.images[k-1]
		in := s.instances[im.instance]
		vw, vh := viewport(in.rows, in.cols, o.size)
		left := mcpViewBatchBytes
		if budget > 0 {
			left = budget - total
		}
		most := min(left/pictureBound(vw, vh), mcpViewFramesPerRequest)
		if most < 1 {
			if budget > 0 && len(out) > 0 {
				return out, nil
			}
			most = 1
		}
		frames := []int{im.frame}
		listed := len(strconv.Itoa(im.frame))
		for k+len(frames) <= to && s.images[k+len(frames)-1].instance == im.instance && len(frames) < most {
			next := s.images[k+len(frames)-1].frame
			// The frame list is one segment of the path, which the server
			// takes up to mcpViewFrameListBytes long.
			if listed+1+len(strconv.Itoa(next)) > mcpViewFrameListBytes {
				break
			}
			listed += 1 + len(strconv.Itoa(next))
			frames = append(frames, next)
		}
		pics, err := w.render(ctx, s, im.instance, frames, o, fmt.Sprintf("render image %d", k))
		if err != nil {
			return nil, err
		}
		for _, p := range pics {
			out = append(out, p)
			total += len(p)
		}
		k += len(frames)
	}
	return out, nil
}

// The bounds of one request for pictures: its frames, and the length of
// its frame list, one segment of the path (PS3.18 10.4.1.1.3), which the
// server refuses past 256 bytes as a segment that names nothing.
const (
	mcpViewFramesPerRequest = 100
	mcpViewFrameListBytes   = 256
)

// readStart reads "start" against the series' images.
func readStart(args mcp.Args, s *viewSeries) (int, error) {
	start, err := args.Int("start", 1, 1, len(s.images))
	if err != nil {
		return 0, mcpInvalid("%s: the series has %d images", err.Error(), len(s.images))
	}
	return start, nil
}

// pageOf says where a page or a sheet of images from..to lies in s. A
// series with an instance whose frames are unknown is never complete:
// the images past the last shown may be more than are listed.
func pageOf(s *viewSeries, from, to int) map[string]any {
	unknown := len(s.unknownFrames()) > 0
	p := map[string]any{"from": from, "to": to, "complete": to >= len(s.images) && !unknown}
	if to < len(s.images) {
		p["nextStart"] = to + 1
	} else if unknown {
		p["incomplete"] = "every listed image is shown, but the frame count of some instances is unknown (see the series' framesUnknown); their other frames cannot be shown here"
	}
	return p
}

// viewSeries answers view_images in mode series.
func (t *mcpTools) viewSeries(ctx context.Context, args mcp.Args) ([]mcp.Content, error) {
	o, err := readRenderOptions(args, mcpViewDefaultSize, mcpViewMaxSize)
	if err != nil {
		return nil, err
	}
	count, err := args.Int("count", 8, 1, 50)
	if err != nil {
		return nil, mcpInvalid("%s", err.Error())
	}
	ref, s, w, err := t.viewStart(ctx, args)
	if err != nil {
		return nil, err
	}
	start, err := readStart(args, s)
	if err != nil {
		return nil, err
	}
	pics, err := w.renderImages(ctx, s, start, min(start+count-1, len(s.images)), o, mcpViewPageBytes)
	if err != nil {
		return nil, err
	}
	end := start + len(pics) - 1
	if err := t.readDetails(ctx, ref, s, start, end); err != nil {
		return nil, err
	}
	head, err := jsonPart(map[string]any{"series": s.summary(ref), "technique": s.technique(start), "page": pageOf(s, start, end)})
	if err != nil {
		return nil, err
	}
	parts := []mcp.Content{head}
	for i, p := range pics {
		place, err := jsonPart(s.place(start + i))
		if err != nil {
			return nil, err
		}
		parts = append(parts, place, mcp.ImagePart(o.media, p))
	}
	return parts, nil
}

// viewInstance answers view_images in mode instance.
func (t *mcpTools) viewInstance(ctx context.Context, args mcp.Args) ([]mcp.Content, error) {
	o, err := readRenderOptions(args, mcpViewDefaultSize, mcpViewMaxSize)
	if err != nil {
		return nil, err
	}
	ref, s, w, err := t.viewStart(ctx, args)
	if err != nil {
		return nil, err
	}
	k, err := s.imageNumber(args)
	if err != nil {
		return nil, err
	}
	pics, err := w.renderImages(ctx, s, k, k, o, 0)
	if err != nil {
		return nil, err
	}
	if err := t.readDetails(ctx, ref, s, k, k); err != nil {
		return nil, err
	}
	head, err := jsonPart(map[string]any{"series": s.summary(ref), "image": s.place(k), "technique": s.technique(k)})
	if err != nil {
		return nil, err
	}
	return []mcp.Content{head, mcp.ImagePart(o.media, pics[0])}, nil
}

// contactSheet answers view_images in mode sheet.
func (t *mcpTools) contactSheet(ctx context.Context, args mcp.Args) ([]mcp.Content, error) {
	tile, err := args.Int("tile_size", mcpSheetDefaultTile, mcpSheetMinTile, mcpSheetMaxTile)
	if err != nil {
		return nil, mcpInvalid("%s", err.Error())
	}
	cols := mcpSheetMaxSide / tile
	fit := min(cols*cols, mcpSheetMaxTiles)
	n, err := args.Int("tiles", fit, 1, mcpSheetMaxTiles)
	if err != nil {
		return nil, mcpInvalid("%s", err.Error())
	}
	if n > fit {
		return nil, mcpInvalid("at most %d tiles of %d pixels fit in a sheet of %d pixels a side; ask for fewer tiles or a smaller tile_size", fit, tile, mcpSheetMaxSide)
	}
	o, err := readRenderOptions(args, tile, tile)
	if err != nil {
		return nil, err
	}
	o.size, o.media = tile, mcp.MediaJPEG
	ref, s, w, err := t.viewStart(ctx, args)
	if err != nil {
		return nil, err
	}
	start, err := readStart(args, s)
	if err != nil {
		return nil, err
	}
	end := min(start+n-1, len(s.images))
	pics, err := w.renderImages(ctx, s, start, end, o, 0)
	if err != nil {
		return nil, err
	}
	if err := t.readDetails(ctx, ref, s, start, end); err != nil {
		return nil, err
	}
	tiles := make([]sheetTile, len(pics))
	listed := make([]map[string]any, len(pics))
	for i, p := range pics {
		k := start + i
		tiles[i] = sheetTile{picture: p, label: s.tileLabel(k)}
		listed[i] = s.place(k)
		listed[i]["label"] = tiles[i].label
	}
	sheet, err := contactSheet(tiles, tile, cols)
	if err != nil {
		return nil, err
	}
	used := min(cols, len(pics))
	head, err := jsonPart(map[string]any{"series": s.summary(ref), "technique": s.technique(start), "sheet": pageOf(s, start, end),
		"layout": fmt.Sprintf("%d columns by %d rows of %d-pixel tiles, left to right then top to bottom", used, (len(pics)+used-1)/used, tile),
		"tiles":  listed})
	if err != nil {
		return nil, err
	}
	return []mcp.Content{head, mcp.ImagePart(mcp.MediaJPEG, sheet)}, nil
}

// imageAttributes answers view_images in mode attributes. The instance's data set is
// read whole for this call only and answered without bulk data, at any
// depth, and without its Per-frame Functional Groups, which come apart for
// the frames asked; an answer that would pass one answer's bound holds
// fewer frames and says where to go on.
func (t *mcpTools) imageAttributes(ctx context.Context, args mcp.Args) (string, error) {
	ref, err := readSeriesRef(args)
	if err != nil {
		return "", err
	}
	count, err := args.Int("frame_count", 1, 1, 500)
	if err != nil {
		return "", mcpInvalid("%s", err.Error())
	}
	w, err := t.newWebCall(ref.tenant)
	if err != nil {
		return "", err
	}
	s, err := t.loadSeries(ctx, ref, w)
	if err != nil {
		return "", err
	}
	k, err := s.imageNumber(args)
	if err != nil {
		return "", err
	}
	im := s.images[k-1]
	in := s.instances[im.instance]
	doc := map[string]any{"series": s.summary(ref), "image": s.place(k)}
	ds, why, err := t.readHeader(ctx, ref, s, in.sop)
	if err != nil {
		return "", err
	}
	if ds == nil {
		doc["attributesOmitted"] = why
		return marshalAnswer(doc)
	}
	ds = withoutBulk(ds)
	per := items(ds, tagPerFrameGroups)
	delete(ds, tagPerFrameGroups)
	doc["attributes"] = ds
	last := min(im.frame+count-1, len(per))
	for ; ; last = im.frame + (last-im.frame)*3/4 {
		var frames []map[string]any
		for f := im.frame; f <= last; f++ {
			frames = append(frames, map[string]any{"frame": f, "groups": per[f-1]})
		}
		if len(per) > 0 {
			doc["perFrameGroups"] = frames
			delete(doc, "nextFrame")
			if last < min(im.frame+count-1, len(per)) {
				doc["nextFrame"] = last + 1
			}
		}
		text, err := marshalAnswer(doc)
		if err != nil || len(text) <= mcpMaxResult-1024 {
			return text, err
		}
		if last <= im.frame {
			delete(doc, "perFrameGroups")
			doc["attributes"] = nil
			doc["attributesOmitted"] = fmt.Sprintf("the instance's attributes are %d bytes, more than one answer holds; read them by name with series_metadata", len(text))
			return marshalAnswer(doc)
		}
	}
}

// withoutBulk returns a data set in the DICOM JSON model without the
// elements that carry bulk data (BulkDataURI) or binary values
// (InlineBinary), at every depth: in the items of every sequence, the
// functional groups' included (PS3.18 F.2.7). A reader needs their text,
// not their bytes.
func withoutBulk(ds map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(ds))
	for tag, raw := range ds {
		var el map[string]json.RawMessage
		if json.Unmarshal(raw, &el) != nil {
			continue
		}
		if _, bulk := el["BulkDataURI"]; bulk {
			continue
		}
		if _, inline := el["InlineBinary"]; inline {
			continue
		}
		var vr string
		_ = json.Unmarshal(el["vr"], &vr)
		if vr == "SQ" {
			var itemsOf []map[string]json.RawMessage
			if json.Unmarshal(el["Value"], &itemsOf) == nil && len(itemsOf) > 0 {
				for i, it := range itemsOf {
					itemsOf[i] = withoutBulk(it)
				}
				if b, err := json.Marshal(itemsOf); err == nil {
					el["Value"] = b
				}
				if b, err := json.Marshal(el); err == nil {
					raw = b
				}
			}
		}
		out[tag] = raw
	}
	return out
}

// marshalAnswer writes v as the text of an answer.
func marshalAnswer(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", errors.New("INTERNAL: an answer could not be written as JSON")
	}
	return string(b), nil
}

// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/dicomweb"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// The bounds of the pictures the view tools ask for.
const (
	// mcpViewMaxSize is the longest side of a picture, in pixels: enough to
	// read a slice of a 1024-matrix CT at its own resolution.
	mcpViewMaxSize     = 1024
	mcpViewDefaultSize = 512
	// mcpViewPageBytes bounds the pictures of one page of view_images in mode series, raw:
	// a page stops before the picture that would pass it, and says where
	// the next starts. Encoded as base64 it stays below the server's bound
	// on an answer's pictures.
	mcpViewPageBytes = 5 << 20
	// mcpViewMaxAnswer bounds one answer of the rendering service read.
	mcpViewMaxAnswer = 32 << 20
)

// seriesRef names a series as the view tools take it: by its three labels,
// or by its stable id.
type seriesRef struct {
	tenant, patient, study, series, id string
}

// names are what an answer says of the series' reference: the labels or
// the id it was named by, never a UID.
func (r seriesRef) names() map[string]string {
	if r.id != "" {
		return map[string]string{"tenant": r.tenant, "id": r.id}
	}
	return map[string]string{"tenant": r.tenant, "patient": r.patient, "study": r.study, "series": r.series}
}

// readSeriesRef reads the tenant and the series a call names.
func readSeriesRef(args mcp.Args) (seriesRef, error) {
	var r seriesRef
	var err error
	if r.tenant, _, err = tenantAnd(args, "tenant"); err != nil {
		return r, err
	}
	for name, dst := range map[string]*string{"patient": &r.patient, "study": &r.study, "series": &r.series} {
		if *dst, err = mcpLabel(args, name); err != nil {
			return r, err
		}
	}
	if r.id, err = mcpID(args, "id", "series"); err != nil {
		return r, err
	}
	labels := r.patient != "" || r.study != "" || r.series != ""
	switch {
	case r.id != "" && labels:
		return r, mcpInvalid(`name the series by "patient", "study" and "series", or by "id", not both`)
	case r.id == "" && (r.patient == "" || r.study == "" || r.series == ""):
		return r, mcpInvalid(`name the series by "patient", "study" and "series" (as list_series answers them), or by "id"`)
	}
	return r, nil
}

// viewWindows are the window presets, center and width in Hounsfield units
// for CT (the output of the Modality LUT, PS3.3 C.11.1), as radiology
// teaching gives them; "image" keeps the window the image's header names.
var viewWindows = map[string][2]float64{
	"brain": {40, 80}, "subdural": {75, 215}, "soft_tissue": {50, 400}, "mediastinum": {50, 350},
	"lung": {-600, 1500}, "liver": {30, 150}, "bone": {400, 1800},
}

// renderOptions are how the view tools ask pictures to be drawn.
type renderOptions struct {
	window *dataset.Window
	size   int
	media  string
}

// readRenderOptions reads "window", "window_center" and "window_width",
// "size" (sizeDefault when not given) and "format".
func readRenderOptions(args mcp.Args, sizeDefault, sizeMax int) (renderOptions, error) {
	o := renderOptions{media: mcp.MediaJPEG}
	var err error
	if o.size, err = args.Int("size", sizeDefault, 32, sizeMax); err != nil {
		return o, mcpInvalid("%s", err.Error())
	}
	format, err := mcpText(args, "format")
	if err != nil {
		return o, err
	}
	switch format {
	case "", "jpeg":
	case "png":
		o.media = mcp.MediaPNG
	default:
		return o, mcpInvalid(`"format" is jpeg or png`)
	}
	preset, err := mcpText(args, "window")
	if err != nil {
		return o, err
	}
	c, hasC, err := args.Number("window_center", -1e6, 1e6)
	if err != nil {
		return o, mcpInvalid("%s", err.Error())
	}
	w, hasW, err := args.Number("window_width", 1, 1e6)
	if err != nil {
		return o, mcpInvalid("%s", err.Error())
	}
	switch {
	case hasC != hasW:
		return o, mcpInvalid(`give "window_center" and "window_width" together`)
	case hasC && preset != "":
		return o, mcpInvalid(`give "window", or "window_center" and "window_width", not both`)
	case hasC:
		o.window = &dataset.Window{Center: c, Width: w}
	case preset == "" || preset == "image":
	default:
		cw, ok := viewWindows[preset]
		if !ok {
			return o, mcpInvalid(`"window" is image, brain, subdural, soft_tissue, mediastinum, lung, liver or bone`)
		}
		o.window = &dataset.Window{Center: cw[0], Width: cw[1]}
	}
	return o, nil
}

// viewport fits an image of rows by cols inside a square of side size,
// keeping its proportions and never enlarging it.
func viewport(rows, cols, size int) (w, h int) {
	if rows < 1 || cols < 1 {
		return size, size
	}
	long := max(rows, cols)
	if long <= size {
		return cols, rows
	}
	return max(1, (cols*size+long/2)/long), max(1, (rows*size+long/2)/long)
}

// webCall is one tool call's use of the rendering service: its client, and
// the request id of the last answer, which a refusal names so a person can
// find it in the audit log.
type webCall struct {
	t         *mcpTools
	dc        *dicomweb.Client
	mu        sync.Mutex
	requestID string
}

// newWebCall makes the DICOMweb client of a tenant for one tool call.
func (t *mcpTools) newWebCall(tenant string) (*webCall, error) {
	w := &webCall{t: t}
	dc, err := t.c.DICOMweb(tenant, func(rt http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			res, err := rt.RoundTrip(r)
			if res != nil {
				w.mu.Lock()
				w.requestID = res.Header.Get(client.RequestIDHeader)
				w.mu.Unlock()
			}
			return res, err
		})
	}, mcpViewMaxAnswer)
	if err != nil {
		return nil, t.fail(err)
	}
	w.dc = dc
	return w, nil
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// render draws frames of one instance of s, in the order given, each fitted
// in a square of side size: one request for the frames of an instance, as
// the rendered resource of a frame list (PS3.18 10.4.1.1.3), drawn by the
// server's renderer, which refuses what a masked key may not see.
func (w *webCall) render(ctx context.Context, s *viewSeries, instance int, frames []int, o renderOptions, what string) ([][]byte, error) {
	in := s.instances[instance]
	width, height := viewport(in.rows, in.cols, o.size)
	parts, err := w.dc.RetrieveRendered(ctx, s.studyUID, s.seriesUID, in.sop, frames, dicomweb.RenderedOptions{
		MediaType: o.media, Quality: 90, Window: o.window, Viewport: &dicomweb.Viewport{Width: width, Height: height}})
	if err != nil {
		return nil, w.fail(what, err)
	}
	if len(parts) != len(frames) {
		return nil, errors.New("INTERNAL: " + what + ": the archive answered another number of pictures than asked")
	}
	out := make([][]byte, len(parts))
	for i, p := range parts {
		if p.MediaType != o.media {
			return nil, errors.New("INTERNAL: " + what + ": the archive answered a picture of another type than asked")
		}
		out[i] = p.Data
	}
	return out, nil
}

// webReasons are the reason words of the rendering service's refusals,
// by status, as the API's own refusals name them.
var webReasons = map[int]string{
	http.StatusBadRequest: "INVALID_ARGUMENT", http.StatusForbidden: "PERMISSION_DENIED", http.StatusNotFound: "NOT_FOUND",
	http.StatusNotAcceptable: "FAILED_PRECONDITION", http.StatusRequestEntityTooLarge: "RESOURCE_EXHAUSTED",
	http.StatusTooManyRequests: "RESOURCE_EXHAUSTED", http.StatusNotImplemented: "UNIMPLEMENTED", http.StatusServiceUnavailable: "UNAVAILABLE",
	http.StatusUnauthorized: "UNAUTHENTICATED",
}

// fail words a failure of the rendering service for the assistant: the
// reason word, what was asked, the server's own text and the request id.
// The URL the request named is never repeated: it holds the series' UIDs,
// which the assistant has no use for.
func (w *webCall) fail(what string, err error) error {
	w.mu.Lock()
	id := w.requestID
	w.mu.Unlock()
	var se *dicomweb.StatusError
	if errors.Is(err, dicomweb.ErrResponseTooLarge) {
		return fmt.Errorf("RESOURCE_EXHAUSTED: %s: the archive's answer is more than %d MiB, more than the view tools read at once; ask for fewer images (count, tiles) or a smaller size", what, mcpViewMaxAnswer>>20)
	}
	if !errors.As(err, &se) {
		w.t.a.line("mcp: " + what + ": the archive did not answer")
		return errors.New("UNAVAILABLE: " + what + ": the archive did not answer; try again")
	}
	reason, ok := webReasons[se.StatusCode]
	if !ok {
		reason = "INTERNAL"
	}
	msg := reason + ": " + what + ": " + strings.TrimSpace(se.Body)
	if strings.TrimSpace(se.Body) == "" {
		msg += http.StatusText(se.StatusCode)
	}
	if id != "" {
		msg += " (request id " + id + ")"
	}
	return errors.New(msg)
}

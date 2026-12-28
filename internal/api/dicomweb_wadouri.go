// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	gdweb "github.com/amrshadid/go-dicom/dicomweb"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/master"
)

// The URI service, WADO-URI (PS3.18 9): one instance named by the query
// parameters of a request to the service's address,
//
//	GET /tenants/<tenant>/wado?requestType=WADO&studyUID=…&seriesUID=…&objectUID=…
//
// answered as application/dicom (Retrieve DICOM Instance, PS3.18 9.4) or as
// a JPEG or PNG picture (Retrieve Rendered Instance, PS3.18 9.5). A request
// is read by go-dicom (gdweb.ParseWADOURI), turned into the WADO-RS request
// that asks the same (uriAsks), and answered by the WADO-RS code itself
// (retrieve, pictures): the key and its role, a masked key's rules, a study
// link's one study, the bounds on open reads, pictures and conversions, the
// checksums and the audit are theirs, never a copy of them.

// WADOURIPattern is the route of a tenant's URI service, as an
// http.ServeMux pattern. It is also what the audit entry and the log line
// name as the method: never the request's path or its query, which holds
// the UIDs.
const WADOURIPattern = "GET /tenants/{tenant}/wado"

// StudyLinkWADOURIPattern is the URI service under a study link's root
// that takes no header: the tenant, the link's token, then the service, as
// StudyLinkPattern holds the link's DICOMweb root.
const StudyLinkWADOURIPattern = "GET /study-links/{tenant}/{token}/wado"

// The resource shapes a URI request's audit entry names, those of the
// WADO-RS request it is answered as (dicomweb.ShapeOf), so a reader of the
// log, and the audit messages made from it, see one kind of read whichever
// service asked.
const (
	uriShapeInstance = "studies/{study}/series/{series}/instances/{instance}"
	uriShapeRendered = uriShapeInstance + "/rendered"
	uriShapeFrame    = uriShapeInstance + "/frames/{frames}/rendered"
)

// The refusals of what the URI service is asked and nopacs does not do.
const (
	// messageURIAnonymize refuses anonymize=yes (PS3.18 9.4.1.2.1): the
	// archive holds what its receiver made of each instance (de-identified
	// by its profile, or as received where the receiver names none), and a
	// de-identification made at a read would be one no profile names and no
	// check after it proves.
	messageURIAnonymize = "anonymize=yes is not served: an instance is archived as its receiver's profile made it, and no second de-identification is made at a read; retrieve the instance without anonymize"
	// messageURIPresentation refuses a presentation state (PS3.18
	// 9.5.1.2.7): the renderer applies none.
	messageURIPresentation = "presentationUID and presentationSeriesUID are not served: a picture is drawn without a presentation state; give windowCenter and windowWidth instead"
	// messageURIViewport refuses one of rows and columns without the
	// other (PS3.18 9.5.1.2.4: "If either parameter is present, both shall
	// be present").
	messageURIViewport = "rows and columns are given both or neither (PS3.18 9.5.1.2.4)"
	// messageURITypes refuses a contentType nopacs does not write.
	messageURITypes = "the URI service serves contentType application/dicom, image/jpeg and image/png; image/gif, video, reports and documents are not rendered: retrieve them with contentType=application/dicom"
)

// The media types of the URI service.
const (
	mediaJPEG = "image/jpeg"
	mediaPNG  = "image/png"
)

// WADOURINeed is the requirement and the audit facts of a request to
// WADOURIPattern or StudyLinkWADOURIPattern: reader on the tenant the path
// names, as for every DICOMweb read, with the shape of the resource it is
// answered as in the details. The shape is read from the names of the
// query's parameters and the media type asked, never from a UID, so the
// details hold nothing of what the tenant holds.
func WADOURINeed(r *http.Request) (access.Requirement, access.Request) {
	shape := uriShapeRendered
	if q, err := url.ParseQuery(r.URL.RawQuery); err == nil {
		media, _ := uriMediaOf(q.Get("contentType"), r.Header.Values("Accept"))
		switch {
		case media == dicomweb.MediaDICOM:
			shape = uriShapeInstance
		case q.Has("frameNumber"):
			shape = uriShapeFrame
		}
	}
	return onTenantNamed(r.PathValue("tenant"), master.RoleReader),
		access.Request{Details: markDownload(map[string]string{detailResource: shape}, r.Header)}
}

// WADOURI serves WADOURIPattern and StudyLinkWADOURIPattern once the
// server's check has allowed the request: the instance its UIDs name, as
// it is stored or converted without loss for application/dicom, or drawn
// as image/jpeg or image/png. A refusal of the protocol (400, 403, 404,
// 406, 413, 429) is written here with its message; another error before
// the answer starts is returned for the server to write.
func (h Handlers) WADOURI(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	return h.c.wadoURI(ctx, w, r)
}

// WADOURIBearer is the Bearer of WADOURIPattern's route: a study link's
// token presented in the Authorization header (RFC 6750 2.1), good for
// that route alone, as StudyLinkBearer is for DICOMwebPattern's.
func (h Handlers) WADOURIBearer(ctx context.Context, r *http.Request, token string) (access.Credential, error) {
	return h.c.studyLinkCredential(ctx, r.PathValue("tenant"), token, WADOURIPattern)
}

// StudyLinkWADOURIToken is the Token of StudyLinkWADOURIPattern's route:
// the credential of the link the path's token names, as StudyLinkToken is
// for StudyLinkPattern's.
func (h Handlers) StudyLinkWADOURIToken(ctx context.Context, r *http.Request) (access.Credential, bool, error) {
	cred, err := h.c.studyLinkCredential(ctx, r.PathValue("tenant"), r.PathValue("token"), StudyLinkWADOURIPattern)
	return cred, err == nil, err
}

// uriAsked is a URI request read as the WADO-RS request that asks the same:
// its resource, the Accept header and the query parameters of that
// request, and the region of a picture, which is in fractions of the image
// and is made a viewport's pixels once the image's size is read
// (uriRegion).
type uriAsked struct {
	res    dicomweb.Resource
	accept string
	query  url.Values
	// region is xmin, ymin, xmax, ymax (PS3.18 9.5.1.2.5), nil for the
	// whole image; viewport is columns,rows when both were given.
	region   *[4]float64
	viewport string
}

// wadoURI is WADOURI.
func (c *core) wadoURI(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	method := WADOURIPattern
	if r.PathValue("token") != "" {
		method = StudyLinkWADOURIPattern
	}
	_, facts := WADOURINeed(r)
	return c.serveWeb(ctx, w, r, method, facts.Details, func(x *webRequest) error {
		// PS3.18 9.1.3: the transfer-syntax parameter of a media type is
		// forbidden for URI services, the answer's too.
		x.w = &uriWriter{ResponseWriter: x.w}
		q, err := gdweb.ParseWADOURI(r)
		if err != nil {
			return x.refuse(uriRefusal(err))
		}
		asked, perr := uriAsks(q, r.Header.Values("Accept"))
		if perr != nil {
			return x.refuse(perr)
		}
		x.uri, x.res, x.r = asked, asked.res, asked.request(r)
		if err := x.bindLink(ctx); err != nil {
			return x.fail(err)
		}
		if asked.res.Kind == dicomweb.Retrieve {
			return x.retrieve(ctx)
		}
		return x.pictures(ctx)
	})
}

// uriAsks reads the URI request q, whose Accept header is accept, as the
// WADO-RS request that asks the same of the one instance it names:
//
//   - contentType=application/dicom is a retrieve of the instance with
//     Accept application/dicom, with the transfer-syntax transferSyntax
//     names (PS3.18 9.4.1.2.3); with none, the default of a retrieve,
//     Explicit VR Little Endian (PS3.18 8.7.3.5.2), the instance as it is
//     stored when it is held so;
//   - image/jpeg and image/png are a rendered instance, or its frame
//     frameNumber names (PS3.18 9.5.1.2.1), with rows and columns as the
//     viewport (9.5.1.2.4), windowCenter and windowWidth as a linear
//     window (9.5.1.2.6), and imageQuality as quality (9.5.1.2.3); with no
//     contentType, the Accept header chooses, and JPEG, the default
//     rendered type of an image (PS3.18 Table 8.7.4-1), is what */* or no
//     header gets.
//
// What nopacs does not do is refused: anonymize (400), a presentation
// state (400), and every other media type (406).
func uriAsks(q *gdweb.WADOURIRequest, accept []string) (*uriAsked, *dicomweb.Error) {
	if q.Anonymize {
		return nil, &dicomweb.Error{Status: http.StatusBadRequest, Message: messageURIAnonymize}
	}
	if q.PresentationUID != "" || q.PresentationSeriesUID != "" {
		return nil, &dicomweb.Error{Status: http.StatusBadRequest, Message: messageURIPresentation}
	}
	media, ok := uriMediaOf(q.ContentType, accept)
	if !ok {
		return nil, &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageURITypes}
	}
	a := &uriAsked{
		res:   dicomweb.Resource{Level: dicomweb.Instance, Study: q.StudyUID, Series: q.SeriesUID, Instance: q.ObjectUID},
		query: url.Values{},
	}
	if media == dicomweb.MediaDICOM {
		a.res.Kind, a.accept = dicomweb.Retrieve, dicomweb.MediaDICOM
		if q.TransferSyntax != "" {
			a.accept += "; transfer-syntax=" + q.TransferSyntax
		}
		return a, nil
	}
	a.res.Kind, a.accept = dicomweb.Rendered, media
	if q.FrameNumber > 0 {
		a.res.FrameNumbers = []int{q.FrameNumber}
	}
	if (q.Rows > 0) != (q.Columns > 0) {
		return nil, &dicomweb.Error{Status: http.StatusBadRequest, Message: messageURIViewport}
	}
	if q.Rows > 0 {
		a.viewport = strconv.Itoa(q.Columns) + "," + strconv.Itoa(q.Rows)
		a.query.Set("viewport", a.viewport)
	}
	if q.WindowCenter != nil && q.WindowWidth != nil {
		a.query.Set("window", queryNumber(*q.WindowCenter)+","+queryNumber(*q.WindowWidth)+",linear")
	}
	if q.ImageQuality > 0 {
		a.query.Set("quality", strconv.Itoa(q.ImageQuality))
	}
	if len(q.Annotation) > 0 {
		a.query.Set("annotation", strings.Join(q.Annotation, ","))
	}
	a.region = q.Region
	return a, nil
}

// uriMediaOf returns the media type a URI request is answered in, from its
// contentType parameter, or from its Accept header when it gives none
// (uriMedia). The audit's resource (WADOURINeed) and the answer (uriAsks)
// are decided by it alike, so the entry names what was answered.
func uriMediaOf(contentType string, accept []string) (string, bool) {
	if contentType == "" {
		contentType = strings.Join(accept, ",")
	}
	return uriMedia(contentType)
}

// uriMedia returns the media type a list of media ranges, the contentType
// parameter or the Accept header, is answered in: application/dicom, or
// the first of image/jpeg and image/png it takes at the highest q, JPEG
// for image/* and */*, and JPEG for an empty list. ok is false when it
// takes none.
func uriMedia(list string) (string, bool) {
	type ranged struct {
		media string
		q     float64
	}
	var ranges []ranged
	for entry := range strings.SplitSeq(list, ",") {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		media, params, err := mime.ParseMediaType(entry)
		if err != nil {
			continue
		}
		q := 1.0
		if v, ok := params["q"]; ok {
			if q, err = strconv.ParseFloat(v, 64); err != nil || math.IsNaN(q) {
				continue
			}
		}
		if q > 0 {
			ranges = append(ranges, ranged{media, q})
		}
	}
	if strings.TrimSpace(list) == "" {
		return mediaJPEG, true
	}
	slices.SortStableFunc(ranges, func(a, b ranged) int {
		switch {
		case a.q > b.q:
			return -1
		case a.q < b.q:
			return 1
		}
		return 0
	})
	for _, r := range ranges {
		switch r.media {
		case dicomweb.MediaDICOM, mediaJPEG, mediaPNG:
			return r.media, true
		case "image/*", "*/*":
			return mediaJPEG, true
		}
	}
	return "", false
}

// uriParameterRules are the rules of each parameter of a URI request
// (PS3.18 9.1.2, 9.4.1.2, 9.5.1.2), which a refusal of go-dicom names by
// the parameter it begins with.
var uriParameterRules = map[string]string{
	"requestType":           "requestType is WADO (PS3.18 9.1.2.1.1)",
	"studyUID":              "studyUID is required, and is a UID (PS3.18 9.1.2.1)",
	"seriesUID":             "seriesUID is required, and is a UID (PS3.18 9.1.2.1)",
	"objectUID":             "objectUID is required, and is a UID (PS3.18 9.1.2.1)",
	"contentType":           "contentType is application/dicom, or one or more rendered media types, with no transfer-syntax or charset parameter (PS3.18 9.1.2.2.1)",
	"charset":               "charset is a list of character sets (PS3.18 9.1.2.2.2)",
	"anonymize":             "anonymize has the one value yes (PS3.18 9.4.1.2.1)",
	"transferSyntax":        "transferSyntax is a transfer syntax UID (PS3.18 9.4.1.2.3)",
	"annotation":            "annotation is a list of the keywords patient and technique (PS3.18 8.3.5.1.1)",
	"imageAnnotation":       "imageAnnotation is a list of the keywords patient and technique (PS3.18 8.3.5.1.1)",
	"frameNumber":           "frameNumber is a whole number from 1 (PS3.18 9.5.1.2.1)",
	"rows":                  "rows and columns are whole numbers from 1 (PS3.18 9.5.1.2.4)",
	"columns":               "rows and columns are whole numbers from 1 (PS3.18 9.5.1.2.4)",
	"imageQuality":          "imageQuality is a whole number from 1 to 100 (PS3.18 9.5.1.2.3)",
	"region":                "region is xmin,ymin,xmax,ymax, decimals with 0 <= xmin < xmax <= 1 and 0 <= ymin < ymax <= 1 (PS3.18 9.5.1.2.5)",
	"windowCenter":          messageURIWindow,
	"windowWidth":           messageURIWindow,
	"presentationSeriesUID": "presentationSeriesUID and presentationUID are given both or neither, each a UID (PS3.18 9.5.1.2.7)",
	"presentationUID":       "presentationSeriesUID and presentationUID are given both or neither, each a UID (PS3.18 9.5.1.2.7)",
}

// messageURIWindow is the rule of windowCenter and windowWidth.
const messageURIWindow = "windowCenter and windowWidth are given both or neither, each a decimal and the width at least 1, and never with application/dicom or a presentation state (PS3.18 9.5.1.2.6)"

// uriRefusal is the refusal go-dicom gives a URI request it cannot read,
// with its status and a message of nopacs' own: the rule of the parameter
// it names, from uriParameterRules. go-dicom's text is never echoed, since
// it quotes what the request sent, and the refusal is the audit entry's
// reason too: a value, or a parameter's name, given where a UID goes may be
// an original UID, which the audit log never holds.
func uriRefusal(err error) *dicomweb.Error {
	perr := pictureRefusal(err)
	text := perr.Message
	name := text[:strings.IndexFunc(text+" ", func(r rune) bool { return r == '=' || r == ' ' })]
	rule, known := uriParameterRules[name]
	switch {
	case strings.HasSuffix(text, "; it is given once") && known:
		perr.Message = name + " is given more than once; each parameter is given once (PS3.18 9.4.2, 9.5.2)"
	case strings.HasSuffix(text, "; it is given once"):
		perr.Message = "a parameter is given more than once; each is given once (PS3.18 9.4.2, 9.5.2)"
	case known:
		perr.Message = rule
	case strings.HasPrefix(text, "the window and a presentation state"):
		perr.Message = messageURIWindow
	default:
		perr.Message = "the request is not a URI service request nopacs reads (PS3.18 9.1.2)"
	}
	return perr
}

// queryNumber writes a number of a query parameter.
func queryNumber(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// request returns r as the WADO-RS request a asks: the same path values,
// credential and context, with a's query and Accept header in place of the
// URI request's.
func (a *uriAsked) request(r *http.Request) *http.Request {
	out := r.WithContext(r.Context())
	u := *r.URL
	u.RawQuery = a.query.Encode()
	out.URL = &u
	out.Header = r.Header.Clone()
	out.Header.Set("Accept", a.accept)
	return out
}

// Rows (0028,0010) and Columns (0028,0011), the size of a frame (PS3.3
// C.7.6.3), which a region's fractions are taken of.
var (
	tagRows    = tag.New(0x0028, 0x0010)
	tagColumns = tag.New(0x0028, 0x0011)
)

// uriRegion returns want with the region of a URI request made a viewport
// of the frames of src (PS3.18 9.5.1.2.5): the fractions taken of the
// frame's Columns and Rows, the edges rounded outward so the region holds
// what was asked, fitted to rows and columns when they were given and
// drawn at its own size otherwise. The overlays want leaves out stay out.
// want is returned as it is for a request with no region.
func (x *webRequest) uriRegion(want *gdweb.Render, src *pixelSource) (*gdweb.Render, error) {
	if x.uri == nil || x.uri.region == nil {
		return want, nil
	}
	rows, columns := src.attrs.Ints(tagRows), src.attrs.Ints(tagColumns)
	if len(rows) != 1 || len(columns) != 1 || rows[0] < 1 || columns[0] < 1 {
		return nil, &dicomweb.Error{Status: http.StatusNotImplemented, Message: messageNotDrawn}
	}
	g := x.uri.region
	edge := func(f float64, side int, up bool) int {
		v := f * float64(side)
		if up {
			return min(int(math.Ceil(v)), side)
		}
		return int(math.Floor(v))
	}
	sx, sy := edge(g[0], columns[0], false), edge(g[1], rows[0], false)
	sw, sh := max(edge(g[2], columns[0], true)-sx, 1), max(edge(g[3], rows[0], true)-sy, 1)
	port := x.uri.viewport
	if port == "" {
		port = strconv.Itoa(sw) + "," + strconv.Itoa(sh)
	}
	q := x.r.URL.Query()
	q.Set("viewport", port+","+strconv.Itoa(sx)+","+strconv.Itoa(sy)+","+strconv.Itoa(sw)+","+strconv.Itoa(sh))
	r := x.r.WithContext(x.r.Context())
	u := *x.r.URL
	u.RawQuery = q.Encode()
	r.URL = &u
	cut, err := gdweb.ParseRender(r, false)
	if err != nil {
		return nil, pictureRefusal(err)
	}
	cut.SetOverlays(want.Overlays())
	cut.SetAnnotation(want.Annotation())
	x.r = r
	return cut, nil
}

// uriWriter is the answer of a URI request: the media type of an instance
// is written without its transfer-syntax parameter, which PS3.18 9.1.3
// forbids for URI services; everything else passes through. Unwrap lets
// http.ResponseController reach the connection's flush and deadlines.
type uriWriter struct {
	http.ResponseWriter
	wrote bool
}

// WriteHeader writes the head with the media type of an instance bare.
func (w *uriWriter) WriteHeader(code int) {
	if !w.wrote {
		w.wrote = true
		h := w.Header()
		if media, _, err := mime.ParseMediaType(h.Get("Content-Type")); err == nil && media == dicomweb.MediaDICOM {
			h.Set("Content-Type", media)
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

// Write writes the body, after the head when none was written.
func (w *uriWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap returns the writer under it.
func (w *uriWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

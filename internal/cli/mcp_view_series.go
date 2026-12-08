// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gdataset "github.com/amrshadid/go-dicom/dataset"
	gdweb "github.com/amrshadid/go-dicom/dicomweb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// The tags of the DICOM JSON model (PS3.18 F.2) the view tools read, as the
// eight hexadecimal digits it keys by.
const (
	tagInstanceNum   = "00200013"
	tagFrameCount    = "00280008"
	tagRows          = "00280010"
	tagColumns       = "00280011"
	tagSliceLocation = "00201041"
	tagImagePosition = "00200032"
	tagModality      = "00080060"
	// tagSharedGroups and tagPerFrameGroups are the Shared and Per-frame
	// Functional Groups Sequences of an enhanced image (PS3.3 C.7.6.16).
	tagSharedGroups   = "52009229"
	tagPerFrameGroups = "52009230"
	// tagPlanePosition is the Plane Position Sequence of a functional group
	// (PS3.3 C.7.6.16.2.3), which holds a frame's Image Position (Patient).
	tagPlanePosition = "00209113"
)

// The bounds of what the view tools read of a series.
const (
	// mcpViewMaxImages bounds the images of a series the view tools page
	// through, frames of every instance together, and so the frames of one
	// instance: a series of thin CT slices or an enhanced MR of several
	// thousand frames fits; a header that claims more, as a damaged or
	// hostile one can (Number of Frames is an IS of up to 12 digits), is
	// refused before anything is counted out for it.
	mcpViewMaxImages = 10000
	// mcpViewSearchPage is the instances one search of the series asks for,
	// the most a search answers (PS3.18 8.3.4.4).
	mcpViewSearchPage = 1000
	// mcpViewMatchBytes bounds one instance's searched attributes, a few
	// short values each.
	mcpViewMatchBytes = 64 << 10
	// mcpViewDetailBytes bounds the headers one call reads whole for the
	// functional groups of the multi-frame instances it shows; past it the
	// rest are shown without their frames' positions, and say so.
	mcpViewDetailBytes = 16 << 20
)

// viewSeries is a series as the view tools read it: its catalog names and
// archived UIDs, used only to name it to the archive and never answered,
// and its instances and images in the order they are shown.
type viewSeries struct {
	patient, study, series string
	studyUID, seriesUID    string
	instances              []viewInstance
	images                 []viewImage
	// detailLeft is what the call may still read of whole headers.
	detailLeft int
	// defacing is what defacing did to the series, nil when it holds no
	// record; a model reading the images is told whether a face was
	// removed rather than left to judge it from the pixels.
	defacing *v1.Defacing
}

// viewInstance is the summary of one instance the view tools keep: the
// few values a search of the series answers for it, and, once read for an
// image shown, what its functional groups say of each frame. Nothing else
// of its header is kept.
type viewInstance struct {
	sop string
	// number is Instance Number (0020,0013) as archived, empty when absent.
	number string
	frames int
	// framesKnown says the archive's header gave the frame count: Number
	// of Frames, or an image's Rows without it (one frame). An instance
	// whose header the search did not answer is counted as one image and
	// keeps the series from being called complete.
	framesKnown   bool
	rows, cols    int
	modality      string
	sliceLocation string
	position      []string
	// technique holds the values of viewTechnique at the top of the data
	// set, by keyword.
	technique map[string]string
	// detail is what the instance's functional groups say, nil until read.
	detail *viewDetail
}

// viewDetail is what the functional groups of an enhanced instance say
// (PS3.3 C.7.6.16), kept per frame as the few values the tools show.
type viewDetail struct {
	// omitted says why the header was not read; empty when it was.
	omitted string
	shared  map[string]string
	frames  []viewFrame
}

// viewFrame is one frame's own values: its Image Position (Patient) and
// the technique values its Per-frame Functional Groups item holds.
type viewFrame struct {
	position  []string
	technique map[string]string
}

// viewImage is one image of a series: a frame of an instance, counted from
// 1, the instance by its index in viewSeries.instances.
type viewImage struct {
	instance, frame int
}

// loadSeries finds a series in the catalog and lists its instances with a
// search of the series (QIDO-RS, PS3.18 10.6), which answers for each only
// the attributes the tools show, its header read whole by the archive when
// it is too long for its metadata. Its images are ordered as order says. A
// series of more than mcpViewMaxImages images is refused, as is one
// archived as received for a key never answered original values.
func (t *mcpTools) loadSeries(ctx context.Context, ref seriesRef, w *webCall) (*viewSeries, error) {
	sr, err := mcpCall(ctx, t, "series", func(ctx context.Context) (*v1.GetSeriesResponse, error) {
		return t.c.Catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: ref.tenant, PatientLabel: ref.patient, StudyLabel: ref.study, SeriesLabel: ref.series, Id: ref.id})
	})
	if err != nil {
		return nil, err
	}
	se := sr.GetSeries()
	if se.GetValuesWithheld() {
		return nil, errors.New("PERMISSION_DENIED: the series was archived as received, and a masked key is never answered an original value or shown its images")
	}
	st, err := mcpCall(ctx, t, "study", func(ctx context.Context) (*v1.GetStudyResponse, error) {
		return t.c.Catalog.GetStudy(ctx, &v1.GetStudyRequest{Tenant: ref.tenant, PatientLabel: se.GetPatientLabel(), StudyLabel: se.GetStudyLabel()})
	})
	if err != nil {
		return nil, err
	}
	s := &viewSeries{patient: se.GetPatientLabel(), study: se.GetStudyLabel(), series: se.GetLabel(),
		studyUID: st.GetStudy().GetStudyInstanceUid(), seriesUID: se.GetSeriesInstanceUid(), detailLeft: mcpViewDetailBytes, defacing: se.GetDefacing()}
	if s.studyUID == "" || s.seriesUID == "" {
		return nil, errors.New("FAILED_PRECONDITION: the catalog holds no UIDs for the series, so its images cannot be named to the archive")
	}
	fields := []string{tagInstanceNum, tagFrameCount, tagRows, tagColumns, tagSliceLocation, tagImagePosition, tagModality}
	for _, a := range viewTechnique {
		if !slices.Contains(fields, a.tag) {
			fields = append(fields, a.tag)
		}
	}
	images := 0
	for offset := 0; ; offset += mcpViewSearchPage {
		got := 0
		err := w.dc.SearchEach(ctx, gdweb.SearchInstances, s.studyUID, s.seriesUID,
			gdweb.Query{IncludeFields: fields, Limit: mcpViewSearchPage, Offset: offset}, mcpViewMatchBytes,
			func(ds *gdataset.Dataset) error {
				got++
				in, err := instanceOfMatch(ds)
				if err != nil {
					return err
				}
				if len(s.instances) >= mcpViewMaxImages || images+in.frames > mcpViewMaxImages {
					return errTooManyImages(in)
				}
				images += in.frames
				s.instances = append(s.instances, in)
				return nil
			})
		var tooMany *tooManyImages
		switch {
		case errors.As(err, &tooMany):
			return nil, mcpInvalid("%s", tooMany.Error())
		case errors.Is(err, gdweb.ErrMatchTooLarge):
			return nil, errors.New("FAILED_PRECONDITION: search the series' instances: an instance's answer is longer than the view tools read; read its headers with series_metadata")
		case err != nil && strings.HasPrefix(err.Error(), "INTERNAL:"):
			return nil, err
		case err != nil:
			return nil, w.fail("search the series' instances", err)
		}
		// A page may stop before the limit when its results would pass the
		// archive's bound on an answer; only an empty page ends the series.
		if got == 0 {
			break
		}
	}
	if len(s.instances) == 0 {
		return nil, errors.New("NOT_FOUND: the series holds no instance a search answers")
	}
	s.order()
	return s, nil
}

// tooManyImages is a series past mcpViewMaxImages, naming the instance that
// took it past.
type tooManyImages struct{ number, frames string }

// errTooManyImages is the refusal of a series that in takes past the bound.
func errTooManyImages(in viewInstance) *tooManyImages {
	return &tooManyImages{number: in.number, frames: strconv.Itoa(in.frames)}
}

// Error implements error.
func (e *tooManyImages) Error() string {
	at := ""
	if e.number != "" {
		at = " (instance number " + e.number + " says " + e.frames + " frames)"
	}
	return fmt.Sprintf("the series holds more than %d images%s, more than the view tools page through; read its headers with series_metadata, or view it in a viewer", mcpViewMaxImages, at)
}

// instanceOfMatch reads one result of the series' search. A frame count
// past mcpViewMaxImages is refused here, before any image is counted for
// it.
func instanceOfMatch(ds *gdataset.Dataset) (viewInstance, error) {
	text, err := ds.ToDICOMJSONString()
	if err != nil {
		return viewInstance{}, errors.New("INTERNAL: a result of the series' search could not be read")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return viewInstance{}, errors.New("INTERNAL: a result of the series' search could not be read")
	}
	return instanceOfJSON(m)
}

// instanceOfJSON is the summary of an instance read from its searched
// attributes in the DICOM JSON model.
func instanceOfJSON(m map[string]json.RawMessage) (viewInstance, error) {
	in := viewInstance{sop: first(m, "00080018"), number: first(m, tagInstanceNum), frames: 1, modality: first(m, tagModality),
		sliceLocation: first(m, tagSliceLocation), position: dicomweb.ElementValues(m[tagImagePosition]), technique: map[string]string{}}
	in.rows, _ = strconv.Atoi(first(m, tagRows))
	in.cols, _ = strconv.Atoi(first(m, tagColumns))
	if text := first(m, tagFrameCount); text != "" {
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		switch {
		case err != nil || n < 1:
			// A Number of Frames that is not a count leaves the frames
			// unknown; the instance is shown as one image and the series
			// is never called complete.
		case n > mcpViewMaxImages:
			return in, &tooManyImages{number: in.number, frames: strconv.FormatInt(n, 10)}
		default:
			in.frames, in.framesKnown = int(n), true
		}
	} else {
		in.framesKnown = in.rows > 0
	}
	for _, a := range viewTechnique {
		if v := dicomweb.ElementValues(m[a.tag]); len(v) > 0 {
			in.technique[a.keyword] = strings.Join(v, `\`)
		}
	}
	if in.sop == "" {
		return in, errors.New("INTERNAL: a result of the series' search has no SOP Instance UID")
	}
	return in, nil
}

// order sorts the instances and lists the images.
func (s *viewSeries) order() {
	num := func(v viewInstance) (float64, bool) {
		f, err := strconv.ParseFloat(strings.TrimSpace(v.number), 64)
		return f, err == nil
	}
	slices.SortStableFunc(s.instances, func(a, b viewInstance) int {
		fa, oka := num(a)
		fb, okb := num(b)
		switch {
		case oka && okb && fa < fb:
			return -1
		case oka && okb && fa > fb:
			return 1
		case oka && !okb:
			return -1
		case !oka && okb:
			return 1
		}
		return 0
	})
	s.images = s.images[:0]
	for i, in := range s.instances {
		for f := 1; f <= in.frames; f++ {
			s.images = append(s.images, viewImage{instance: i, frame: f})
		}
	}
}

// unknownFrames lists the positions of the instances whose frame count the
// archive's answer did not give.
func (s *viewSeries) unknownFrames() []int {
	var out []int
	for i, in := range s.instances {
		if !in.framesKnown {
			out = append(out, i+1)
		}
	}
	return out
}

// readHeader reads one instance's archived header whole from the metadata
// service: its data set, or nil and why it is not there.
func (t *mcpTools) readHeader(ctx context.Context, ref seriesRef, s *viewSeries, sop string) (map[string]json.RawMessage, string, error) {
	res, err := mcpCall(ctx, t, "instance metadata", func(ctx context.Context) (*v1.GetInstanceMetadataResponse, error) {
		return t.c.Metadata.GetInstanceMetadata(ctx, &v1.GetInstanceMetadataRequest{Tenant: ref.tenant, PatientLabel: s.patient,
			StudyLabel: s.study, SeriesLabel: s.series, InstanceId: sop})
	})
	if err != nil {
		return nil, "", err
	}
	m := res.GetInstance()
	if m.GetJsonTooLarge() || m.GetDicomJson() == "" {
		return nil, "the archive answers this instance's header as too long for its metadata (more than 1 MiB)", nil
	}
	if len(m.GetDicomJson()) > s.detailLeft {
		return nil, fmt.Sprintf("the headers read for this answer passed %d MiB", mcpViewDetailBytes>>20), nil
	}
	s.detailLeft -= len(m.GetDicomJson())
	var ds map[string]json.RawMessage
	if err := json.Unmarshal([]byte(m.GetDicomJson()), &ds); err != nil {
		return nil, "", errors.New("INTERNAL: the server's DICOM JSON could not be read")
	}
	return ds, "", nil
}

// readDetails reads the functional groups of the multi-frame instances
// images from..to of s show, once each; the header itself is not kept.
func (t *mcpTools) readDetails(ctx context.Context, ref seriesRef, s *viewSeries, from, to int) error {
	for k := from; k <= to; k++ {
		in := &s.instances[s.images[k-1].instance]
		if in.frames < 2 || in.detail != nil {
			continue
		}
		ds, why, err := t.readHeader(ctx, ref, s, in.sop)
		if err != nil {
			return err
		}
		if ds == nil {
			in.detail = &viewDetail{omitted: why}
			continue
		}
		d := detailOf(ds, in.frames)
		in.detail = &d
	}
	return nil
}

// detailOf keeps of an enhanced instance's data set what its functional
// groups say of its frames, up to frames of them.
func detailOf(ds map[string]json.RawMessage, frames int) viewDetail {
	d := viewDetail{shared: map[string]string{}}
	if shared := items(ds, tagSharedGroups); len(shared) > 0 {
		groupTechnique(shared[0], d.shared)
	}
	per := items(ds, tagPerFrameGroups)
	d.frames = make([]viewFrame, min(len(per), frames))
	for f := range d.frames {
		fr := viewFrame{technique: map[string]string{}}
		groupTechnique(per[f], fr.technique)
		if pp := items(per[f], tagPlanePosition); len(pp) > 0 {
			fr.position = dicomweb.ElementValues(pp[0][tagImagePosition])
		}
		d.frames[f] = fr
	}
	return d
}

// groupTechnique puts in out the values of viewTechnique a functional
// groups item holds, each in a sequence of one item (PS3.3 C.7.6.16.1.1).
func groupTechnique(group map[string]json.RawMessage, out map[string]string) {
	for _, raw := range group {
		var el struct {
			Value []map[string]json.RawMessage `json:"Value"`
		}
		if json.Unmarshal(raw, &el) != nil || len(el.Value) == 0 {
			continue
		}
		for _, a := range viewTechnique {
			if v := dicomweb.ElementValues(el.Value[0][a.tag]); len(v) > 0 {
				if _, ok := out[a.keyword]; !ok {
					out[a.keyword] = strings.Join(v, `\`)
				}
			}
		}
	}
}

// first returns the first value of an element of ds, as text.
func first(ds map[string]json.RawMessage, tag string) string {
	if v := dicomweb.ElementValues(ds[tag]); len(v) > 0 {
		return v[0]
	}
	return ""
}

// items returns the items of a sequence of ds.
func items(ds map[string]json.RawMessage, tag string) []map[string]json.RawMessage {
	var el struct {
		Value []map[string]json.RawMessage `json:"Value"`
	}
	if json.Unmarshal(ds[tag], &el) != nil {
		return nil
	}
	return el.Value
}

// place describes image k (counted from 1) of s for the assistant: where it
// is in the series and in space, from its archived header.
func (s *viewSeries) place(k int) map[string]any {
	im := s.images[k-1]
	in := s.instances[im.instance]
	p := map[string]any{"image": k, "instancePosition": im.instance + 1, "frame": im.frame, "frames": in.frames}
	if in.number != "" {
		p["instanceNumber"] = in.number
	}
	if !in.framesKnown {
		p["framesUnknown"] = "the archive's answer did not give this instance's frame count; it is shown as one image"
	}
	if in.frames == 1 {
		if in.sliceLocation != "" {
			p["sliceLocation"] = in.sliceLocation
		}
		if len(in.position) == 3 {
			p["imagePosition"] = in.position
		}
		return p
	}
	switch d := in.detail; {
	case d == nil:
	case d.omitted != "":
		p["positionOmitted"] = d.omitted
	case im.frame <= len(d.frames) && len(d.frames[im.frame-1].position) == 3:
		p["imagePosition"] = d.frames[im.frame-1].position
	}
	return p
}

// viewTechnique lists the attributes that tell a reader what a series is,
// by keyword and tag, for every modality and then for MR and CT.
var viewTechnique = []struct{ keyword, tag, modality string }{
	{"Modality", tagModality, ""}, {"SeriesDescription", "0008103E", ""}, {"BodyPartExamined", "00180015", ""}, {"ImageType", "00080008", ""},
	{"ScanningSequence", "00180020", "MR"}, {"SequenceVariant", "00180021", "MR"}, {"SequenceName", "00180024", "MR"},
	{"RepetitionTime", "00180080", "MR"}, {"EchoTime", "00180081", "MR"}, {"EffectiveEchoTime", "00189082", "MR"},
	{"InversionTime", "00180082", "MR"}, {"FlipAngle", "00181314", "MR"}, {"MagneticFieldStrength", "00180087", "MR"},
	{"KVP", "00180060", "CT"}, {"ConvolutionKernel", "00181210", "CT"},
	{"SliceThickness", "00180050", ""}, {"PixelSpacing", "00280030", ""}, {"NumberOfFrames", tagFrameCount, ""},
	{"Rows", tagRows, ""}, {"Columns", tagColumns, ""},
}

// technique returns the archived attributes of viewTechnique that image k
// of s holds, by keyword: at the top of its data set, then in its frame's
// own functional groups, then in the shared ones; each value as the archive
// holds it, several joined by a backslash as DICOM writes them.
func (s *viewSeries) technique(k int) map[string]string {
	im := s.images[k-1]
	in := s.instances[im.instance]
	var from []map[string]string
	from = append(from, in.technique)
	if d := in.detail; d != nil {
		if im.frame <= len(d.frames) {
			from = append(from, d.frames[im.frame-1].technique)
		}
		from = append(from, d.shared)
	}
	out := map[string]string{}
	for _, a := range viewTechnique {
		if a.modality != "" && a.modality != in.modality {
			continue
		}
		for _, m := range from {
			if v, ok := m[a.keyword]; ok {
				out[a.keyword] = v
				break
			}
		}
	}
	return out
}

// imageNumber reads which image of s a call names: "image", or "position"
// (an instance, the middle one when neither is given) and "frame" (the
// instance's middle frame when not given). Its error says the range.
func (s *viewSeries) imageNumber(args mcp.Args) (int, error) {
	if args.Has("image") {
		if args.Has("position") || args.Has("frame") {
			return 0, mcpInvalid(`give "image", or "position" and "frame", not both`)
		}
		k, err := args.Int("image", 1, 1, len(s.images))
		if err != nil {
			return 0, mcpInvalid("%s: the series has %d images", err.Error(), len(s.images))
		}
		return k, nil
	}
	pos, err := args.Int("position", (len(s.instances)+1)/2, 1, len(s.instances))
	if err != nil {
		return 0, mcpInvalid("%s: the series has %d instances", err.Error(), len(s.instances))
	}
	in := s.instances[pos-1]
	f, err := args.Int("frame", (in.frames+1)/2, 1, in.frames)
	if err != nil {
		return 0, mcpInvalid("%s: instance %d has %d frames", err.Error(), pos, in.frames)
	}
	for k, im := range s.images {
		if im.instance == pos-1 && im.frame == f {
			return k + 1, nil
		}
	}
	return 0, fmt.Errorf("INTERNAL: image of instance %d, frame %d not found", pos, f)
}

// summary is what an answer says of the series as a whole.
func (s *viewSeries) summary(ref seriesRef) map[string]any {
	out := map[string]any{"images": len(s.images), "instances": len(s.instances),
		"order": "instances by Instance Number, then each instance's frames"}
	if u := s.unknownFrames(); len(u) > 0 {
		out["framesUnknown"] = fmt.Sprintf("the archive's answer did not give the frame count of %d instances (the first at position %d); each is shown as one image, so the series is never complete", len(u), u[0])
	}
	if s.defacing != nil {
		out["defacing"] = defacingText(s.defacing)
	}
	for k, v := range ref.names() {
		out[k] = v
	}
	return out
}

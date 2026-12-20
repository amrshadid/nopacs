// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// The archived UIDs of the view tests' series, which no answer may hold.
const (
	viewStudyUID = "2.25.111"
	refusedSOP   = "2.25.999"
)

// viewInstanceJSON is the archived DICOM JSON of an MR instance of series
// seriesUID: its UIDs, Instance Number, rows and columns, TR and TE, and
// the members of extra.
func viewInstanceJSON(seriesUID, sop string, number, rows int, extra string) string {
	s := fmt.Sprintf(`{"0020000D":{"vr":"UI","Value":[%q]},"0020000E":{"vr":"UI","Value":[%q]},"00080018":{"vr":"UI","Value":[%q]},`+
		`"00080060":{"vr":"CS","Value":["MR"]},"0008103E":{"vr":"LO","Value":["t1 se"]},"00200013":{"vr":"IS","Value":[%d]},`+
		`"00280010":{"vr":"US","Value":[%d]},"00280011":{"vr":"US","Value":[%d]},"00180080":{"vr":"DS","Value":[500]},"00180081":{"vr":"DS","Value":[12]},`+
		`"00201041":{"vr":"DS","Value":[%d.5]}`, viewStudyUID, seriesUID, sop, number, rows, rows, number)
	if extra != "" {
		s += "," + extra
	}
	return s + "}"
}

// enhancedFrames is the members of an enhanced instance of n frames: its
// frame count and each frame's Image Position (Patient), z its number.
func enhancedFrames(n int) string {
	per := make([]string, n)
	for f := range per {
		per[f] = fmt.Sprintf(`{"00209113":{"vr":"SQ","Value":[{"00200032":{"vr":"DS","Value":[0,0,%d]}}]}}`, f+1)
	}
	return `"00280008":{"vr":"IS","Value":[` + strconv.Itoa(n) + `]},"52009230":{"vr":"SQ","Value":[` + strings.Join(per, ",") + `]}`
}

// renderLog keeps the rendered requests the fake answered.
type renderLog struct {
	mu   sync.Mutex
	urls []string
}

// all returns the requests kept.
func (l *renderLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.urls...)
}

// picture is a JPEG of w by h: gray at level, or noise when noisy.
func picture(t *testing.T, w, h int, level uint8, noisy bool) []byte {
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = level
		if noisy {
			img.Pix[i] = uint8(rand.UintN(256)) // #nosec G404 G115 -- noise below 256 for a picture's size, not a secret.
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Error(err)
	}
	return b.Bytes()
}

// viewSearch answers the series' search of the fake rendering service as
// the archive does: each instance's members the request names by
// includefield, with its SOP Instance UID, a page at a time by limit and
// offset, and 204 past the last.
func viewSearch(w http.ResponseWriter, req *http.Request, instances []string) {
	q := req.URL.Query()
	want := map[string]bool{"00080018": true}
	for _, f := range q["includefield"] {
		want[f] = true
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if limit < 1 || limit > 1000 {
		limit = 1000
	}
	var out []map[string]json.RawMessage
	for i := offset; i < len(instances) && len(out) < limit; i++ {
		var full map[string]json.RawMessage
		_ = json.Unmarshal([]byte(instances[i]), &full)
		m := map[string]json.RawMessage{}
		for k, v := range full {
			if want[k] {
				m[k] = v
			}
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/dicom+json")
	_ = json.NewEncoder(w).Encode(out)
}

// realisticFrames is the members of an enhanced instance of n frames whose
// Per-frame Functional Groups are as long as a scanner's, about 900 bytes a
// frame: its position, content, orientation, pixel value transformation,
// window and timing, each frame's own.
func realisticFrames(n int) string {
	per := make([]string, n)
	for f := range per {
		per[f] = fmt.Sprintf(`{"00209113":{"vr":"SQ","Value":[{"00200032":{"vr":"DS","Value":[-112.5,-130.25,%d.75]}}]},`+
			`"00209111":{"vr":"SQ","Value":[{"00209056":{"vr":"SH","Value":["1"]},"00209057":{"vr":"UL","Value":[%d]},"00209157":{"vr":"UL","Value":[1,%d,1]},"00189151":{"vr":"DT","Value":["19000101120000.000000"]},"00189074":{"vr":"DT","Value":["19000101120000.000000"]},"00189220":{"vr":"FD","Value":[2150.0]}}]},`+
			`"00209116":{"vr":"SQ","Value":[{"00200037":{"vr":"DS","Value":[0.99984769515639,0.0,-0.017452406437284,0.0,1.0,0.0]}}]},`+
			`"00289145":{"vr":"SQ","Value":[{"00281052":{"vr":"DS","Value":[0]},"00281053":{"vr":"DS","Value":[1.4569597069597]},"00281054":{"vr":"LO","Value":["US"]}}]},`+
			`"00289132":{"vr":"SQ","Value":[{"00281050":{"vr":"DS","Value":[%d]},"00281051":{"vr":"DS","Value":[%d]},"00281055":{"vr":"LO","Value":["NORMAL"]}}]},`+
			`"00189114":{"vr":"SQ","Value":[{"00189082":{"vr":"FD","Value":[2.98]}}]},`+
			`"00189226":{"vr":"SQ","Value":[{"00189009":{"vr":"FD","Value":[0.0]},"00189010":{"vr":"FD","Value":[1100.0]},"00189011":{"vr":"FD","Value":[0.0]}}]}}`,
			f+1, f+1, f+1, 600+f%40, 1200+f%80)
	}
	return `"00280008":{"vr":"IS","Value":[` + strconv.Itoa(n) + `]},"52009230":{"vr":"SQ","Value":[` + strings.Join(per, ",") + `]}`
}

// viewRig is maskedRig with the view tests' series, of the patient pat-v
// and the study stu-v, and a rendering service that answers the series'
// search, draws each frame asked as a JPEG of the viewport's size (noise
// for the series "noisy", more than the tools read for "huge"; a frame list
// past 256 bytes not found, as the server refuses such a segment), and refuses
// the instance refusedSOP as the server refuses a masked key a picture
// whose pixels are not known clean. Each instance's id is its SOP Instance
// UID, as the archive's is.
func viewRig(t *testing.T) (*rig, *renderLog) {
	t.Helper()
	r := maskedRig(t)
	r.fake.AddStudy("lab1", &v1.Study{PatientLabel: "pat-v", Label: "stu-v", StudyInstanceUid: viewStudyUID, SeriesCount: 9})
	searched := map[string][]string{}
	add := func(label, seriesUID string, withheld bool, ins ...*fakeserver.Instance) {
		r.fake.AddSeries("lab1", &v1.Series{Id: "ser_" + (strings.Map(func(c rune) rune {
			if c >= 'a' && c <= 'z' {
				return c
			}
			return 'a'
		}, label) + strings.Repeat("a", 16))[:16], PatientLabel: "pat-v", StudyLabel: "stu-v", Label: label, Modality: "MR",
			SeriesInstanceUid: seriesUID, ValuesWithheld: withheld, InstanceCount: int64(len(ins))}, ins...)
		for _, in := range ins {
			searched[seriesUID] = append(searched[seriesUID], in.JSON)
		}
	}
	one := func(seriesUID, sop string, number, rows int, extra string) *fakeserver.Instance {
		return &fakeserver.Instance{ID: sop, SOPInstanceUID: sop, JSON: viewInstanceJSON(seriesUID, sop, number, rows, extra)}
	}
	var t1 []*fakeserver.Instance
	for n := 5; n >= 1; n-- { // the server's order is not Instance Number's
		t1 = append(t1, one("2.25.1", fmt.Sprintf("2.25.1.%d", n), n, 64, ""))
	}
	add("t1", "2.25.1", false, t1...)
	add("enh", "2.25.2", false, one("2.25.2", "2.25.2.1", 1, 128, enhancedFrames(300)))
	var flat []*fakeserver.Instance
	for n := 1; n <= 300; n++ {
		flat = append(flat, one("2.25.3", fmt.Sprintf("2.25.3.%d", n), n, 128, ""))
	}
	add("flat", "2.25.3", false, flat...)
	var noisy []*fakeserver.Instance
	for n := 1; n <= 10; n++ {
		noisy = append(noisy, one("2.25.4", fmt.Sprintf("2.25.4.%d", n), n, 1024, ""))
	}
	add("noisy", "2.25.4", false, noisy...)
	add("risky", "2.25.5", false, one("2.25.5", refusedSOP, 1, 64, ""))
	large := one("2.25.6", "2.25.6.1", 1, 128, realisticFrames(1500))
	large.TooLarge = true
	add("large", "2.25.6", false, large)
	add("hostile", "2.25.7", false, one("2.25.7", "2.25.7.1", 1, 64, `"00280008":{"vr":"IS","Value":[20000000]}`))
	add("toomany", "2.25.8", false, one("2.25.8", "2.25.8.1", 1, 64, `"00280008":{"vr":"IS","Value":[6000]}`),
		one("2.25.8", "2.25.8.2", 2, 64, `"00280008":{"vr":"IS","Value":[6000]}`))
	add("unknown", "2.25.9", false, one("2.25.9", "2.25.9.1", 1, 64, ""),
		&fakeserver.Instance{ID: "2.25.9.2", SOPInstanceUID: "2.25.9.2", JSON: `{"00080018":{"vr":"UI","Value":["2.25.9.2"]},"00200013":{"vr":"IS","Value":[2]}}`})
	add("withheld", "", true, one("2.25.10", "2.25.10.1", 1, 64, ""))
	add("huge", "2.25.11", false, one("2.25.11", "2.25.11.1", 1, 64, ""))
	log := &renderLog{}
	r.fake.DICOMwebHandler = func(w http.ResponseWriter, req *http.Request) {
		log.mu.Lock()
		log.urls = append(log.urls, req.URL.String())
		log.mu.Unlock()
		w.Header().Set("Nopacs-Request-Id", "req-view")
		segs := strings.Split(strings.TrimPrefix(req.URL.Path, "/"), "/")
		// tenants/lab1/dicom-web/studies/S/series/S/instances
		if len(segs) == 8 && segs[7] == "instances" && segs[4] == viewStudyUID {
			viewSearch(w, req, searched[segs[6]])
			return
		}
		// tenants/lab1/dicom-web/studies/S/series/S/instances/I/frames/F/rendered
		if len(segs) != 12 || segs[11] != "rendered" || segs[3] != "studies" {
			http.Error(w, "not served here", http.StatusNotFound)
			return
		}
		if segs[8] == refusedSOP {
			http.Error(w, "the instance's archived header says Burned In Annotation (0028,0301) YES, so its pixels are not known free of burned-in text and no picture of it is drawn for a masked key", http.StatusForbidden)
			return
		}
		if segs[6] == "2.25.11" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(bytes.Repeat([]byte{0xFF}, 33<<20))
			return
		}
		vw, vh := 0, 0
		if _, err := fmt.Sscanf(req.URL.Query().Get("viewport"), "%d,%d", &vw, &vh); err != nil {
			http.Error(w, "no viewport", http.StatusBadRequest)
			return
		}
		if len(segs[10]) > 256 {
			// As the server refuses a path segment past 256 bytes.
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		frames := strings.Split(segs[10], ",")
		pics := make([][]byte, len(frames))
		for i, f := range frames {
			n, _ := strconv.Atoi(f)
			pics[i] = picture(t, vw, vh, uint8(n%200+20), segs[6] == "2.25.4") // #nosec G115 -- below 220.
		}
		if len(pics) == 1 {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(pics[0])
			return
		}
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		for _, p := range pics {
			part, _ := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"image/jpeg"}})
			_, _ = part.Write(p)
		}
		_ = mw.Close()
		w.Header().Set("Content-Type", `multipart/related; type="image/jpeg"; boundary=`+mw.Boundary())
		_, _ = w.Write(body.Bytes())
	}
	return r, log
}

// rendered counts the rendered requests of log from index from on, and
// the frames they asked for.
func rendered(log *renderLog, from int) (requests, frames int) {
	for _, u := range log.all()[from:] {
		if !strings.Contains(u, "/rendered") {
			continue
		}
		requests++
		path := u[:strings.Index(u, "/rendered")]
		frames += len(strings.Split(path[strings.LastIndex(path, "/")+1:], ","))
	}
	return requests, frames
}

// viewAnswer is a tool's answer of text and pictures.
type viewAnswer struct {
	isError bool
	texts   []string
	images  []image.Image
	bytes   int
	raw     string
}

// viewModes maps the name each way of looking had as a tool of its own to the
// mode of view_images that does it now.
var viewModes = map[string]string{"view_series": "series", "view_instance": "instance", "contact_sheet": "sheet", "image_attributes": "attributes"}

// callView calls view_images in the mode its older name says and decodes its
// parts, failing on a part that is not text or a JPEG.
func callView(t *testing.T, m *mcpClient, name, args string) viewAnswer {
	t.Helper()
	// The four ways of looking are the modes of one tool; the tests keep the
	// older name of each as the way to say which.
	if mode, ok := viewModes[name]; ok {
		name, args = "view_images", `{"mode":"`+mode+`",`+strings.TrimPrefix(args, "{")
	}
	res := m.request("tools/call", fmt.Sprintf(`"name":%q,"arguments":%s`, name, args))
	raw, _ := json.Marshal(res)
	a := viewAnswer{isError: res["isError"].(bool), raw: string(raw)}
	for _, p := range res["content"].([]any) {
		part := p.(map[string]any)
		switch part["type"] {
		case "text":
			a.texts = append(a.texts, part["text"].(string))
		case "image":
			b, err := base64.StdEncoding.DecodeString(part["data"].(string))
			if err != nil || part["mimeType"] != "image/jpeg" {
				t.Fatalf("%s: an image part %v: %v", name, part["mimeType"], err)
			}
			img, err := jpeg.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatalf("%s: an image part does not decode: %v", name, err)
			}
			a.images, a.bytes = append(a.images, img), a.bytes+len(b)
		default:
			t.Fatalf("%s: a part of type %v", name, part["type"])
		}
	}
	return a
}

// head is the first text part of an answer, read as JSON.
func (a viewAnswer) head(t *testing.T) map[string]any {
	t.Helper()
	var h map[string]any
	if len(a.texts) == 0 || json.Unmarshal([]byte(a.texts[0]), &h) != nil {
		t.Fatalf("no JSON head: %v", a.texts)
	}
	return h
}

// noUID fails when an answer holds an archived UID of the series.
func noUID(t *testing.T, a viewAnswer) {
	t.Helper()
	for _, u := range []string{viewStudyUID, "2.25.1.", "2.25.2.1", "2.25.3.", refusedSOP} {
		if strings.Contains(a.raw, u) {
			t.Errorf("the answer holds the UID %s", u)
		}
	}
}

// TestMCPViewInstance guards view_instance: the middle instance by Instance
// Number is drawn by default, at its own size (never enlarged) or the size
// asked; the text holds its place and the series' technique (TR, TE) and no
// UID; an image named by number is that image.
func TestMCPViewInstance(t *testing.T) {
	r, log := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	a := callView(t, m, "view_instance", `{"tenant":"lab1","patient":"pat-v","study":"stu-v","series":"t1"}`)
	if a.isError || len(a.images) != 1 {
		t.Fatalf("an error %v, %d images: %v", a.isError, len(a.images), a.texts)
	}
	if b := a.images[0].Bounds(); b.Dx() != 64 || b.Dy() != 64 {
		t.Errorf("the picture is %dx%d, want the image's own 64x64", b.Dx(), b.Dy())
	}
	h := a.head(t)
	img, tech := h["image"].(map[string]any), h["technique"].(map[string]any)
	if img["instanceNumber"] != "3" || img["sliceLocation"] != "3.5" || tech["RepetitionTime"] != "500" || tech["EchoTime"] != "12" {
		t.Errorf("the head: %v", h)
	}
	noUID(t, a)
	var urls []string
	for _, u := range log.all() {
		if strings.Contains(u, "/rendered") {
			urls = append(urls, u)
		}
	}
	if len(urls) != 1 || !strings.Contains(urls[0], "/instances/2.25.1.3/frames/1/rendered") || !strings.Contains(urls[0], "viewport=64%2C64") {
		t.Errorf("the requests: %v", urls)
	}
	a = callView(t, m, "view_instance", `{"tenant":"lab1","patient":"pat-v","study":"stu-v","series":"t1","image":5,"size":32}`)
	if b := a.images[0].Bounds(); a.isError || b.Dx() != 32 || a.head(t)["image"].(map[string]any)["instanceNumber"] != "5" {
		t.Errorf("image 5 at 32: %v %v", b, a.texts)
	}
}

// TestMCPViewReadsAWholeSeries guards reading a series of 300 images whole,
// as one enhanced multi-frame file and as 300 single-frame files: by pages
// of view_series followed by nextStart until complete, every image is seen
// once, in order, with its place; by contact sheets, five sheets of 64
// tiles of 128 pixels, 1024 wide, each tile listed with its label; the
// frames of the enhanced file are asked a page at a time, never one
// request a frame.
func TestMCPViewReadsAWholeSeries(t *testing.T) {
	r, log := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	for _, series := range []string{"enh", "flat"} {
		ref := `"tenant":"lab1","patient":"pat-v","study":"stu-v","series":"` + series + `"`
		before := len(log.all())
		seen, start := 0, 1
		for pages := 0; ; pages++ {
			if pages > 10 {
				t.Fatalf("%s: more than 10 pages of 50", series)
			}
			a := callView(t, m, "view_series", fmt.Sprintf(`{%s,"start":%d,"count":50,"size":128}`, ref, start))
			if a.isError {
				t.Fatalf("%s at %d: %v", series, start, a.texts)
			}
			for i, text := range a.texts[1:] {
				var p map[string]any
				if err := json.Unmarshal([]byte(text), &p); err != nil || p["image"] != float64(start+i) {
					t.Fatalf("%s: place %d of the page: %s", series, i, text)
				}
			}
			seen += len(a.images)
			page := a.head(t)["page"].(map[string]any)
			if page["complete"] == true {
				break
			}
			start = int(page["nextStart"].(float64))
		}
		if seen != 300 {
			t.Errorf("%s: %d images seen by paging, want 300", series, seen)
		}
		if n, _ := rendered(log, before); series == "enh" && n != 6 {
			t.Errorf("the enhanced file's 300 frames took %d requests, want one a page", n)
		}
		sheets, tiles := 0, 0
		for start = 1; ; sheets++ {
			a := callView(t, m, "contact_sheet", fmt.Sprintf(`{%s,"start":%d}`, ref, start))
			if a.isError || len(a.images) != 1 || a.images[0].Bounds().Dx() != 1024 {
				t.Fatalf("%s sheet at %d: error %v, %d images: %v", series, start, a.isError, len(a.images), a.texts)
			}
			h := a.head(t)
			listed := h["tiles"].([]any)
			tiles += len(listed)
			if l := listed[0].(map[string]any)["label"]; l != strconv.Itoa(start) {
				t.Errorf("%s: the first tile at %d is labeled %v", series, start, l)
			}
			noUID(t, a)
			sheet := h["sheet"].(map[string]any)
			if sheet["complete"] == true {
				break
			}
			start = int(sheet["nextStart"].(float64))
		}
		if sheets+1 != 5 || tiles != 300 {
			t.Errorf("%s: %d sheets of %d tiles, want 5 of 300", series, sheets+1, tiles)
		}
	}
}

// TestMCPViewPageBoundedBySize guards a page of large pictures: it stops
// before its pictures pass 5 MiB, fewer than asked, and says where the next
// page starts; and the archive is asked for no picture the page does not
// deliver, so none is drawn, or recorded as viewed, in vain.
func TestMCPViewPageBoundedBySize(t *testing.T) {
	r, log := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	a := callView(t, m, "view_series", `{"tenant":"lab1","patient":"pat-v","study":"stu-v","series":"noisy","count":10,"size":1024}`)
	page := a.head(t)["page"].(map[string]any)
	if a.isError || len(a.images) == 0 || len(a.images) >= 10 || a.bytes > 5<<20 || page["nextStart"] != float64(len(a.images)+1) {
		t.Errorf("a page of 1024-pixel noise: error %v, %d images, %d bytes, page %v", a.isError, len(a.images), a.bytes, page)
	}
	if _, frames := rendered(log, 0); frames != len(a.images) {
		t.Errorf("%d frames were drawn for a page of %d pictures", frames, len(a.images))
	}
}

// TestMCPViewRefusals guards what the view tools refuse: a picture the
// server refuses is a tool error with its reason word, the server's text and
// the request id, and no picture; a series the archive does not answer is
// refused before any picture is asked for; a size past 1024, a page past 50,
// a start past the last image and tiles past what a sheet holds are refused
// with the bound.
func TestMCPViewRefusals(t *testing.T) {
	r, log := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	ref := `"tenant":"lab1","patient":"pat-v","study":"stu-v","series":`
	a := callView(t, m, "view_instance", `{`+ref+`"risky"}`)
	if !a.isError || len(a.images) != 0 || !strings.HasPrefix(a.texts[0], "PERMISSION_DENIED: render image 1: ") ||
		!strings.Contains(a.texts[0], "Burned In Annotation") || !strings.Contains(a.texts[0], "request id req-view") {
		t.Errorf("a refused picture: %v", a.texts)
	}
	noUID(t, a)
	before := len(log.all())
	for args, want := range map[string]string{
		`{"tenant":"nope","patient":"pat-v","study":"stu-v","series":"t1"}`: "NOT_FOUND: ",
		`{` + ref + `"t1","size":1025}`:                                     "from 32 to 1024",
		`{` + ref + `"t1","image":6}`:                                       "the series has 5 images",
		`{"tenant":"lab1","series":"t1"}`:                                   `name the series by "patient"`,
	} {
		if a := callView(t, m, "view_instance", args); !a.isError || !strings.Contains(a.texts[0], want) {
			t.Errorf("view_instance %s: %v, want %q", args, a.texts, want)
		}
	}
	for tool, args := range map[string]string{
		"view_series":   `{` + ref + `"t1","count":51}`,
		"contact_sheet": `{` + ref + `"t1","tile_size":256,"tiles":17}`,
	} {
		if a := callView(t, m, tool, args); !a.isError || !strings.HasPrefix(a.texts[0], "INVALID_ARGUMENT: ") {
			t.Errorf("%s %s: %v", tool, args, a.texts)
		}
	}
	if a := callView(t, m, "view_series", `{`+ref+`"t1","start":6}`); !a.isError || !strings.Contains(a.texts[0], "the series has 5 images") {
		t.Errorf("a start past the last image: %v", a.texts)
	}
	if n, _ := rendered(log, before); n != 0 {
		t.Errorf("%d pictures were asked for by refused calls", n)
	}
}

// TestMCPImageAttributes guards image_attributes on an enhanced instance:
// its attributes without the Per-frame Functional Groups, which come apart
// for the frames asked with where the next start, and no bulk data.
func TestMCPImageAttributes(t *testing.T) {
	r, _ := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	text, isErr := m.tool("view_images", `{"mode":"attributes","tenant":"lab1","patient":"pat-v","study":"stu-v","series":"enh","frame":10,"frame_count":5}`)
	var doc struct {
		Attributes     map[string]json.RawMessage `json:"attributes"`
		PerFrameGroups []struct {
			Frame  int                        `json:"frame"`
			Groups map[string]json.RawMessage `json:"groups"`
		} `json:"perFrameGroups"`
		NextFrame int `json:"nextFrame"`
	}
	if isErr || json.Unmarshal([]byte(text), &doc) != nil {
		t.Fatalf("error %v: %.300s", isErr, text)
	}
	if _, ok := doc.Attributes["52009230"]; ok || doc.Attributes["00180080"] == nil {
		t.Errorf("the attributes hold the per-frame groups or lack TR: %d members", len(doc.Attributes))
	}
	if len(doc.PerFrameGroups) != 5 || doc.PerFrameGroups[0].Frame != 10 || !strings.Contains(string(doc.PerFrameGroups[4].Groups["00209113"]), "14") {
		t.Errorf("the frames: %+v", doc.PerFrameGroups)
	}
}

// TestMCPViewBoundsTheSeries guards the bounds on a series' images: an
// instance whose Number of Frames claims 20,000,000 and two instances of
// 6,000 frames each are refused with the bound and what to do instead,
// before any picture is asked for; an instance whose frame count the
// archive's answer does not give is shown as one image, and the series is
// never called complete, with the reason.
func TestMCPViewBoundsTheSeries(t *testing.T) {
	r, log := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	ref := `"tenant":"lab1","patient":"pat-v","study":"stu-v","series":`
	for _, series := range []string{"hostile", "toomany"} {
		a := callView(t, m, "view_series", `{`+ref+`"`+series+`"}`)
		if !a.isError || !strings.Contains(a.texts[0], "more than 10000 images") || !strings.Contains(a.texts[0], "series_metadata") {
			t.Errorf("%s: %v", series, a.texts)
		}
	}
	if n, _ := rendered(log, 0); n != 0 {
		t.Errorf("%d pictures were asked for by refused series", n)
	}
	a := callView(t, m, "view_series", `{`+ref+`"unknown","count":50}`)
	if a.isError || len(a.images) != 2 {
		t.Fatalf("a series with an unknown frame count: %v", a.texts)
	}
	h := a.head(t)
	page := h["page"].(map[string]any)
	if page["complete"] != false || page["incomplete"] == nil || h["series"].(map[string]any)["framesUnknown"] == nil {
		t.Errorf("the page of a series with an unknown frame count: %v", h)
	}
}

// TestMCPViewPagesALargeEnhancedFile guards an enhanced file of 1,500
// frames whose Per-frame Functional Groups (about 900 bytes a frame) make
// its header longer than the metadata service answers: its frame count
// comes from the series' search, so every frame is read by pages and by
// contact sheets of 100 tiles, whose frame lists of four-digit frames are
// split to fit one path segment, each image saying its position is not
// shown and why, and the series is complete at the last page.
func TestMCPViewPagesALargeEnhancedFile(t *testing.T) {
	r, _ := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	if n := len(realisticFrames(1500)); n < 1<<20 {
		t.Fatalf("the per-frame groups are %d bytes, not past 1 MiB", n)
	}
	ref := `"tenant":"lab1","patient":"pat-v","study":"stu-v","series":"large"`
	seen, start, complete := 0, 1, false
	for pages := 0; pages < 40 && !complete; pages++ {
		a := callView(t, m, "view_series", fmt.Sprintf(`{%s,"start":%d,"count":50,"size":64}`, ref, start))
		if a.isError {
			t.Fatalf("at %d: %v", start, a.texts)
		}
		seen += len(a.images)
		if pages == 0 && !strings.Contains(a.texts[1], "positionOmitted") {
			t.Errorf("the first image does not say its position is not shown: %s", a.texts[1])
		}
		page := a.head(t)["page"].(map[string]any)
		if complete = page["complete"] == true; !complete {
			start = int(page["nextStart"].(float64))
		}
	}
	if seen != 1500 || !complete {
		t.Errorf("%d images seen by paging, complete %v, want 1500", seen, complete)
	}
	tiles := 0
	for start, sheets := 1, 0; sheets < 20; sheets++ {
		a := callView(t, m, "contact_sheet", fmt.Sprintf(`{%s,"start":%d,"tile_size":64}`, ref, start))
		if a.isError {
			t.Fatalf("sheet at %d: %v", start, a.texts)
		}
		h := a.head(t)
		tiles += len(h["tiles"].([]any))
		sheet := h["sheet"].(map[string]any)
		if sheet["complete"] == true {
			break
		}
		start = int(sheet["nextStart"].(float64))
	}
	if tiles != 1500 {
		t.Errorf("%d tiles in the sheets, want 1500", tiles)
	}
}

// TestMCPViewTooLargeAnswer guards an answer of the archive past what the
// tools read: the refusal says so and how to ask for less, never "try
// again", and no picture is answered.
func TestMCPViewTooLargeAnswer(t *testing.T) {
	r, _ := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	a := callView(t, m, "view_instance", `{"tenant":"lab1","patient":"pat-v","study":"stu-v","series":"huge"}`)
	if !a.isError || len(a.images) != 0 || !strings.HasPrefix(a.texts[0], "RESOURCE_EXHAUSTED: ") ||
		!strings.Contains(a.texts[0], "more than 32 MiB") || !strings.Contains(a.texts[0], "smaller size") || strings.Contains(a.texts[0], "try again") {
		t.Errorf("a too large answer: %v", a.texts)
	}
}

// TestMCPViewWithheldSeries guards a series the catalog answers a masked
// key without its values, because it was archived as received: refused
// with the reason before the archive is searched or asked for a picture.
func TestMCPViewWithheldSeries(t *testing.T) {
	r, log := viewRig(t)
	m := startMCP(t, r.env)
	defer m.close()
	a := callView(t, m, "contact_sheet", `{"tenant":"lab1","id":"ser_withheldaaaaaaaa"}`)
	if !a.isError || !strings.HasPrefix(a.texts[0], "PERMISSION_DENIED: ") || !strings.Contains(a.texts[0], "archived as received") {
		t.Errorf("a withheld series: %v", a.texts)
	}
	if n := len(log.all()); n != 0 {
		t.Errorf("%d requests reached the rendering service", n)
	}
}

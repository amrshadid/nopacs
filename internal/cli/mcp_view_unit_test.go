// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/mcp"
)

// mcpArgs reads a tool call's arguments written in a test.
func mcpArgs(t *testing.T, text string) mcp.Args {
	t.Helper()
	a, err := mcp.ArgsOf(json.RawMessage(text))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// viewJSON parses a DICOM JSON data set written in a test.
func viewJSON(t *testing.T, text string) map[string]json.RawMessage {
	t.Helper()
	var ds map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &ds); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return ds
}

// enhancedJSON is an enhanced MR data set of n frames: TR and pixel spacing
// in its shared functional groups, each frame's Image Position (Patient) in
// its own per-frame item, z = frame number.
func enhancedJSON(n int) string {
	var per []string
	for f := 1; f <= n; f++ {
		per = append(per, fmt.Sprintf(`{"00209113":{"vr":"SQ","Value":[{"00200032":{"vr":"DS","Value":[0,0,%d]}}]}}`, f))
	}
	return `{"00080060":{"vr":"CS","Value":["MR"]},"00280008":{"vr":"IS","Value":[` + fmt.Sprint(n) + `]},"00280010":{"vr":"US","Value":[256]},"00280011":{"vr":"US","Value":[192]},` +
		`"52009229":{"vr":"SQ","Value":[{"00189112":{"vr":"SQ","Value":[{"00180080":{"vr":"FD","Value":[8.1]}}]},"00289110":{"vr":"SQ","Value":[{"00280030":{"vr":"DS","Value":[0.9,0.9]}}]}}]},` +
		`"52009230":{"vr":"SQ","Value":[` + strings.Join(per, ",") + `]}}`
}

// TestViewSeriesOrder guards the order images are shown in: instances by
// Instance Number as a number (10 after 9), those without one after in the
// server's order, then each instance's frames, so a series of single-frame
// files, a multi-frame file and both are paged the same way.
func TestViewSeriesOrder(t *testing.T) {
	s := &viewSeries{}
	for _, c := range []struct {
		sop, number string
		frames      int
	}{{"a", "10", 1}, {"b", "", 1}, {"c", "9", 3}, {"d", "2", 1}} {
		s.instances = append(s.instances, viewInstance{sop: c.sop, number: c.number, frames: c.frames})
	}
	s.order()
	var got []string
	for _, im := range s.images {
		got = append(got, fmt.Sprintf("%s%d", s.instances[im.instance].sop, im.frame))
	}
	if strings.Join(got, " ") != "d1 c1 c2 c3 a1 b1" {
		t.Errorf("the order: %v", got)
	}
}

// TestViewSeriesReadsFunctionalGroups guards what an enhanced instance's
// images say of themselves: its frame count and technique from the
// series' search, a frame's position from its own Per-frame Functional
// Groups item, and technique the top of the data set lacks from the Shared
// Functional Groups (PS3.3 C.7.6.16); of the header only these are kept.
func TestViewSeriesReadsFunctionalGroups(t *testing.T) {
	ds := viewJSON(t, enhancedJSON(300))
	in, err := instanceOfJSON(map[string]json.RawMessage{"00080018": json.RawMessage(`{"vr":"UI","Value":["e"]}`), "00200013": json.RawMessage(`{"vr":"IS","Value":[1]}`),
		"00080060": ds["00080060"], "00280008": ds["00280008"], "00280010": ds["00280010"], "00280011": ds["00280011"]})
	if err != nil || in.frames != 300 || !in.framesKnown || in.rows != 256 {
		t.Fatalf("the searched instance: %+v %v", in, err)
	}
	d := detailOf(ds, in.frames)
	in.detail = &d
	s := &viewSeries{instances: []viewInstance{in}}
	s.order()
	if len(s.images) != 300 {
		t.Fatalf("%d images, want 300", len(s.images))
	}
	p := s.place(150)
	if fmt.Sprint(p["imagePosition"]) != "[0 0 150]" || p["frame"] != 150 || p["frames"] != 300 {
		t.Errorf("image 150: %v", p)
	}
	tech := s.technique(1)
	if tech["RepetitionTime"] != "8.1" || tech["PixelSpacing"] != `0.9\0.9` || tech["Rows"] != "256" || tech["NumberOfFrames"] != "300" {
		t.Errorf("the technique: %v", tech)
	}
	if s.tileLabel(150) != "150" {
		t.Errorf("one multi-frame instance labels a tile by frame: %q", s.tileLabel(150))
	}
}

// TestViewFrameCountBounded guards the frame count a search answers: a
// count past 10,000 is refused with the bound before anything is counted
// out for it; one that is not a number is unknown, shown as one image;
// none, for an image whose Rows are there, is one known frame.
func TestViewFrameCountBounded(t *testing.T) {
	m := func(frames string) map[string]json.RawMessage {
		out := map[string]json.RawMessage{"00080018": json.RawMessage(`{"vr":"UI","Value":["x"]}`), "00280010": json.RawMessage(`{"vr":"US","Value":[64]}`)}
		if frames != "" {
			out["00280008"] = json.RawMessage(`{"vr":"IS","Value":["` + frames + `"]}`)
		}
		return out
	}
	if _, err := instanceOfJSON(m("20000000")); err == nil || !strings.Contains(err.Error(), "more than 10000 images") {
		t.Errorf("20,000,000 frames: %v", err)
	}
	if in, err := instanceOfJSON(m("many")); err != nil || in.frames != 1 || in.framesKnown {
		t.Errorf("a count that is not a number: %+v %v", in, err)
	}
	if in, err := instanceOfJSON(m("")); err != nil || in.frames != 1 || !in.framesKnown {
		t.Errorf("no count, with Rows: %+v %v", in, err)
	}
}

// TestViewWithoutBulk guards what image_attributes leaves out: every
// element that carries bulk data or a binary value, at the top and inside
// the items of sequences, the functional groups' among them; the text
// around them stays.
func TestViewWithoutBulk(t *testing.T) {
	ds := viewJSON(t, `{"00180080":{"vr":"DS","Value":[500]},"7FE00010":{"vr":"OW","BulkDataURI":"https://a/b"},`+
		`"52009229":{"vr":"SQ","Value":[{"00189112":{"vr":"SQ","Value":[{"00180080":{"vr":"FD","Value":[8]},"00291010":{"vr":"OB","InlineBinary":"AAAA"}}]}}]},`+
		`"52009230":{"vr":"SQ","Value":[{"00209113":{"vr":"SQ","Value":[{"00200032":{"vr":"DS","Value":[0,0,1]}}]},"00291020":{"vr":"OB","BulkDataURI":"https://a/c"}}]}}`)
	out, _ := json.Marshal(withoutBulk(ds))
	text := string(out)
	for _, gone := range []string{"BulkDataURI", "InlineBinary", "7FE00010", "00291010", "00291020"} {
		if strings.Contains(text, gone) {
			t.Errorf("%s is left: %s", gone, text)
		}
	}
	for _, kept := range []string{`"00180080"`, `"00189112"`, `"00200032"`, "500"} {
		if !strings.Contains(text, kept) {
			t.Errorf("%s is lost: %s", kept, text)
		}
	}
}

// TestContactSheetRefusesAnOversizeTile guards a sheet's tiles: a picture
// larger than the tile asked for, past a renderer's rounding, is refused
// by its size before it is decoded.
func TestContactSheetRefusesAnOversizeTile(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 300, 200))
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := contactSheet([]sheetTile{{picture: b.Bytes(), label: "1"}}, 128, 8); err == nil || !strings.Contains(err.Error(), "larger than the 128") {
		t.Errorf("a 300x200 tile in a 128 sheet: %v", err)
	}
}

// TestViewTileLabels guards a contact sheet's labels: the instance number
// for single-frame files, the instance's position when it has none, and
// instance:frame when instances and frames mix.
func TestViewTileLabels(t *testing.T) {
	single := &viewSeries{instances: []viewInstance{{number: "7", frames: 1}, {frames: 1}}}
	single.order()
	if a, b := single.tileLabel(1), single.tileLabel(2); a != "7" || b != "2" {
		t.Errorf("single-frame labels: %q %q", a, b)
	}
	mixed := &viewSeries{instances: []viewInstance{{number: "1", frames: 1}, {number: "2", frames: 2}}}
	mixed.order()
	if l := mixed.tileLabel(3); l != "2:2" {
		t.Errorf("a mixed series' label: %q", l)
	}
}

// TestViewImageNumber guards how a call names one image: by image number,
// or position and frame with the middle ones by default, each refused out
// of range with the range, and the two ways together refused.
func TestViewImageNumber(t *testing.T) {
	s := &viewSeries{instances: []viewInstance{{number: "1", frames: 1}, {number: "2", frames: 5}, {number: "3", frames: 1}}}
	s.order()
	for _, c := range []struct {
		args string
		want int
		err  string
	}{
		{`{}`, 4, ""}, // the middle instance, its middle frame
		{`{"image":7}`, 7, ""},
		{`{"position":2,"frame":1}`, 2, ""},
		{`{"image":8}`, 0, "the series has 7 images"},
		{`{"position":2,"frame":6}`, 0, "instance 2 has 5 frames"},
		{`{"image":1,"position":1}`, 0, "not both"},
	} {
		k, err := s.imageNumber(mcpArgs(t, c.args))
		if c.err == "" && (err != nil || k != c.want) || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: %d %v, want %d %q", c.args, k, err, c.want, c.err)
		}
	}
}

// TestViewRenderOptions guards the drawing options: a preset is its center
// and width, a center needs its width, a preset and a center are refused
// together, a size past 1024 and an unknown preset or format are refused.
func TestViewRenderOptions(t *testing.T) {
	o, err := readRenderOptions(mcpArgs(t, `{"window":"lung","format":"png","size":300}`), 512, 1024)
	if err != nil || o.window.Center != -600 || o.window.Width != 1500 || o.media != "image/png" || o.size != 300 {
		t.Errorf("lung, png, 300: %+v %v", o, err)
	}
	for args, want := range map[string]string{
		`{"window_center":40}`:                                 "together",
		`{"window":"bone","window_center":1,"window_width":2}`: "not both",
		`{"size":1025}`:                                        "from 32 to 1024",
		`{"window":"heart"}`:                                   "image, brain",
		`{"format":"gif"}`:                                     "jpeg or png",
	} {
		if _, err := readRenderOptions(mcpArgs(t, args), 512, 1024); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", args, err, want)
		}
	}
}

// TestViewViewport guards the box a picture is drawn in: the image's own
// proportions, shrunk to the size asked and never enlarged.
func TestViewViewport(t *testing.T) {
	for _, c := range []struct{ rows, cols, size, w, h int }{
		{64, 64, 512, 64, 64}, {512, 512, 256, 256, 256}, {256, 192, 128, 96, 128}, {0, 0, 300, 300, 300},
	} {
		if w, h := viewport(c.rows, c.cols, c.size); w != c.w || h != c.h {
			t.Errorf("%dx%d in %d: %dx%d, want %dx%d", c.rows, c.cols, c.size, w, h, c.w, c.h)
		}
	}
}

// TestContactSheetLaysOutAndLabels guards a contact sheet: tiles in rows of
// the columns given, the sheet's size the grid's, each picture centered in
// its cell, and a label drawn in yellow in the cell's corner.
func TestContactSheetLaysOutAndLabels(t *testing.T) {
	var tiles []sheetTile
	for i := range 10 {
		img := image.NewGray(image.Rect(0, 0, 128, 96))
		for p := range img.Pix {
			img.Pix[p] = 200
		}
		var b bytes.Buffer
		if err := jpeg.Encode(&b, img, nil); err != nil {
			t.Fatal(err)
		}
		tiles = append(tiles, sheetTile{picture: b.Bytes(), label: fmt.Sprint(i + 1)})
	}
	out, err := contactSheet(tiles, 128, 8)
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := sheet.Bounds(); b.Dx() != 1024 || b.Dy() != 256 {
		t.Fatalf("the sheet is %dx%d, want 8 by 2 tiles of 128", b.Dx(), b.Dy())
	}
	gray := func(x, y int) uint8 { return color.GrayModel.Convert(sheet.At(x, y)).(color.Gray).Y }
	// The 96-row picture is centered: black above it, the picture inside.
	if g := gray(64, 8); g > 40 {
		t.Errorf("above the centered picture: gray %d, want black", g)
	}
	if g := gray(64, 64); g < 160 {
		t.Errorf("inside the picture: gray %d", g)
	}
	// The label "1": a yellow pixel of its glyph (row 1 of '1' at column 2,
	// drawn at twice the size from (1,1) with one pixel of margin).
	r, g, bl, _ := sheet.At(1+2*3+1, 1+2*2+1).RGBA()
	if r>>8 < 180 || g>>8 < 150 || bl>>8 > 100 {
		t.Errorf("the label's ink: %d %d %d, want yellow", r>>8, g>>8, bl>>8)
	}
	// The second row holds tiles 9 and 10; the rest of it is black.
	if g := gray(128*3+64, 128+64); g > 40 {
		t.Errorf("past the last tile: gray %d, want black", g)
	}
}

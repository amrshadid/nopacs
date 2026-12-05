// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png" // a rendered tile may be a PNG, when the call asked for one.
	"strconv"
)

// The bounds of a contact sheet: its longest side, as a single picture's,
// and the tiles one sheet holds, so a series of a few hundred images is
// read in a few sheets and one sheet asks the archive for at most a hundred
// pictures.
const (
	mcpSheetMaxSide     = 1024
	mcpSheetMaxTiles    = 100
	mcpSheetDefaultTile = 128
	mcpSheetMinTile     = 64
	mcpSheetMaxTile     = 256
	// mcpSheetSlack is how many pixels a tile may pass its box by, for a
	// renderer that rounds the fitted size up.
	mcpSheetSlack = 2
)

// sheetTile is one picture of a sheet and the label drawn on it.
type sheetTile struct {
	picture []byte
	label   string
}

// contactSheet tiles pictures in rows of cols, each centered in a square
// cell of side tile on black, its label drawn in its top left corner, and
// writes the sheet as one JPEG. A picture that does not decode is a fault
// of the archive's answer and refuses the sheet.
func contactSheet(tiles []sheetTile, tile, cols int) ([]byte, error) {
	if len(tiles) == 0 || cols < 1 {
		return nil, errors.New("INTERNAL: a contact sheet of no tile")
	}
	cols = min(cols, len(tiles))
	rows := (len(tiles) + cols - 1) / cols
	sheet := image.NewRGBA(image.Rect(0, 0, cols*tile, rows*tile))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.Black), image.Point{}, draw.Src)
	scale := 1
	if tile >= 96 {
		scale = 2
	}
	for i, t := range tiles {
		// The size is read before the picture is decoded: a tile is drawn
		// in a box of side tile, so one larger is not what was asked for,
		// and is refused before its pixels take memory.
		cfg, _, err := image.DecodeConfig(bytes.NewReader(t.picture))
		if err != nil {
			return nil, errors.New("INTERNAL: a picture the archive drew does not decode")
		}
		if cfg.Width > tile+mcpSheetSlack || cfg.Height > tile+mcpSheetSlack {
			return nil, fmt.Errorf("INTERNAL: the archive drew a tile of %dx%d pixels, larger than the %d asked for; nothing was drawn", cfg.Width, cfg.Height, tile)
		}
		pic, _, err := image.Decode(bytes.NewReader(t.picture))
		if err != nil {
			return nil, errors.New("INTERNAL: a picture the archive drew does not decode")
		}
		cell := image.Rect((i%cols)*tile, (i/cols)*tile, (i%cols+1)*tile, (i/cols+1)*tile)
		b := pic.Bounds()
		at := image.Pt(cell.Min.X+(tile-b.Dx())/2, cell.Min.Y+(tile-b.Dy())/2)
		draw.Draw(sheet, image.Rectangle{Min: at, Max: at.Add(b.Size())}.Intersect(cell), pic, b.Min, draw.Src)
		drawLabel(sheet, cell.Min.Add(image.Pt(1, 1)), t.label, scale)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, sheet, &jpeg.Options{Quality: 85}); err != nil {
		return nil, errors.New("INTERNAL: the contact sheet could not be written")
	}
	return out.Bytes(), nil
}

// glyphs are the characters a label uses, 5 pixels wide and 7 high, a row
// a byte, its five low bits from left to right: digits and the colon that
// joins an instance and a frame.
var glyphs = map[rune][7]uint8{
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
}

// drawLabel draws text at the top left point at, in yellow on a black box,
// each pixel of a glyph a square of side scale; a character without a
// glyph is left out.
func drawLabel(img draw.Image, at image.Point, text string, scale int) {
	var runes []rune
	for _, r := range text {
		if _, ok := glyphs[r]; ok {
			runes = append(runes, r)
		}
	}
	if len(runes) == 0 {
		return
	}
	box := image.Rect(at.X, at.Y, at.X+(len(runes)*6+1)*scale, at.Y+9*scale)
	draw.Draw(img, box, image.NewUniform(color.Black), image.Point{}, draw.Src)
	ink := image.NewUniform(color.RGBA{R: 255, G: 230, B: 0, A: 255})
	for i, r := range runes {
		g := glyphs[r]
		x0 := at.X + (1+i*6)*scale
		for row, bits := range g {
			for col := range 5 {
				if bits&(0x10>>col) == 0 {
					continue
				}
				px := image.Rect(x0+col*scale, at.Y+(1+row)*scale, x0+(col+1)*scale, at.Y+(2+row)*scale)
				draw.Draw(img, px, ink, image.Point{}, draw.Src)
			}
		}
	}
}

// tileLabel is the label of image k of s on a contact sheet: its instance
// number when every instance has one frame, its frame number when the
// series is one instance, and both, joined by a colon, otherwise; an
// instance without an Instance Number goes by its position.
func (s *viewSeries) tileLabel(k int) string {
	im := s.images[k-1]
	in := s.instances[im.instance]
	inst := in.number
	if _, err := strconv.ParseFloat(inst, 64); err != nil {
		inst = strconv.Itoa(im.instance + 1)
	}
	switch {
	case len(s.images) == len(s.instances):
		return inst
	case len(s.instances) == 1:
		return strconv.Itoa(im.frame)
	}
	return inst + ":" + strconv.Itoa(im.frame)
}

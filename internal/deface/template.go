// SPDX-License-Identifier: Apache-2.0

package deface

import (
	"bytes"
	"compress/gzip"
	_ "embed" // the template and its notice are compiled in
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
)

// The head template and its face mask, built by
// scripts/tools/deface-template.py from the MNI ICBM152 2009c nonlinear
// symmetric template, which the file's layout and the mask's geometry are
// described with in scripts/lib/nopacs_scripts/defacetemplate.py.
//
//go:embed template/icbm152-2009c-2mm.gz
var templateFile []byte

// TemplateNotice is the copyright and permission notice of the MNI ICBM152
// 2009c template, which has to appear in every copy of it: the embedded one
// is a copy, so whatever lists the notices of the binary lists this one.
//
//go:embed template/NOTICE
var TemplateNotice string

// TemplateName names the template and its version, for the record of how a
// series was defaced.
const TemplateName = "MNI ICBM152 2009c nonlinear symmetric, 2 mm, face and ears"

// templateMagic opens the template file.
const templateMagic = "NPFACE02"

// maxTemplateVoxels bounds the grid a template file may declare: the file
// is compiled in, but a bound keeps a damaged one from asking for gigabytes.
const maxTemplateVoxels = 16 << 20

// Template is a head to register a series against, with the face it marks:
// T1 intensity, the share of each voxel that is face or ear, the share that
// is brain, and the share that is ear with its box grown for thick slices,
// on one grid in patient coordinates.
type Template struct {
	intensity, face, brain *grid
	// thickEars is the ear layer for a stack of thick slices (faceAt);
	// nil in a template that has none, which then fills the same ears at
	// every thickness.
	thickEars *grid
	// head is the template's head outline, found once (headOutline).
	head     []bool
	headOnce sync.Once
	// clear is how far each voxel lies from the template's brain, in
	// millimeters, found once (clearance).
	clear     *grid
	clearOnce sync.Once
}

var (
	embedded     *Template
	embeddedErr  error
	embeddedOnce sync.Once
)

// Embedded is the template compiled into the binary, read once.
func Embedded() (*Template, error) {
	embeddedOnce.Do(func() {
		embedded, embeddedErr = readTemplate(templateFile)
	})
	return embedded, embeddedErr
}

// readTemplate reads a template file: its layout is in
// scripts/lib/nopacs_scripts/defacetemplate.py.
func readTemplate(compressed []byte) (*Template, error) {
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("deface: the template: %w", err)
	}
	var head struct {
		Magic [8]byte
		N     [3]uint32
		Rows  [3][4]float64
		Lo    [3]uint32
		Hi    [3]uint32
	}
	if err := binary.Read(zr, binary.LittleEndian, &head); err != nil {
		return nil, fmt.Errorf("deface: the template's header: %w", err)
	}
	if string(head.Magic[:]) != templateMagic {
		return nil, errors.New("deface: the template file does not start as one")
	}
	var n [3]int
	total := 1
	for a := range 3 {
		n[a] = int(head.N[a])
		if n[a] < 2 || head.Hi[a] > head.N[a] || head.Lo[a] >= head.Hi[a] {
			return nil, fmt.Errorf("deface: the template's grid %v with known block %v to %v is not well formed",
				head.N, head.Lo, head.Hi)
		}
		total *= n[a]
		if total > maxTemplateVoxels {
			return nil, fmt.Errorf("deface: the template declares %v voxels, more than %d", head.N, maxTemplateVoxels)
		}
	}
	toPatient := Affine(head.Rows)
	layers := make([]*grid, 4)
	raw := make([]byte, total)
	for l := range layers {
		if _, err := io.ReadFull(zr, raw); err != nil {
			return nil, fmt.Errorf("deface: the template's layer %d: %w", l, err)
		}
		g, ok := newGrid(n, toPatient)
		if !ok {
			return nil, errors.New("deface: the template's affine cannot be inverted")
		}
		for at, b := range raw {
			g.data[at] = float32(b) / 255
		}
		layers[l] = g
	}
	if extra, err := io.Copy(io.Discard, io.LimitReader(zr, 1)); err != nil || extra != 0 {
		return nil, errors.New("deface: the template file holds more than its layers, or its end does not check")
	}
	// Intensity outside the block the published template covers is not
	// known: the file holds zero there, which would read as air.
	nan := float32(math.NaN())
	for k := range n[2] {
		for j := range n[1] {
			for i := range n[0] {
				in := uint32(i) >= head.Lo[0] && uint32(i) < head.Hi[0] &&
					uint32(j) >= head.Lo[1] && uint32(j) < head.Hi[1] &&
					uint32(k) >= head.Lo[2] && uint32(k) < head.Hi[2]
				if !in {
					layers[0].data[i+n[0]*(j+n[1]*k)] = nan
				}
			}
		}
	}
	return &Template{intensity: layers[0], face: layers[1], brain: layers[2], thickEars: layers[3]}, nil
}

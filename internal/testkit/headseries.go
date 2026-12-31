// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filewriter"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deface"
)

// HeadSpec lays out a synthetic head series rendered from the defacing
// engine's own template (deface.Template.Intensity): a head with a face
// where the template's mask expects one, made of no person's data. Each
// slice is one data set of 16-bit native pixels.
type HeadSpec struct {
	// Modality is MR or CT; CT stores Hounsfield units through a rescale
	// intercept of -1024.
	Modality string
	// Rows, Cols and Slices are the stack's size, Pixel and Spacing its
	// pixel size and slice distance in millimeters, Origin the patient
	// position of the first slice's first pixel.
	Rows, Cols, Slices int
	Pixel, Spacing     float64
	Origin             [3]float64
	// Pitch turns the head about the patient's left-right axis, degrees,
	// and Shift moves it, millimeters: the fit has to find it.
	Pitch float64
	Shift [3]float64
	// Ball, when above zero, renders a ball of this radius in millimeters
	// in place of the head: a volume with nothing a head template fits.
	Ball float64
	// Tilt moves each slice's position along the rows' direction by this
	// many millimeters a slice, so the slices stand off their normal: a
	// gantry-tilted stack.
	Tilt float64
	// StudyUID and SeriesUID place the series; each instance's UID is
	// SeriesUID with its slice number added.
	StudyUID, SeriesUID string
	// PatientID and PatientName are the synthetic patient's.
	PatientID, PatientName string
}

// DefaultHead is an axial head MR at 2 mm, 120 by 128 pixels and 110
// slices: a field of view of 240 by 256 by 220 mm over the template's head.
// Its patient's name and ID hold no word an ordinary value does, so the
// check after de-identification, which looks for the parts of a removed
// name everywhere, finds none of them in Body Part Examined or the like.
func DefaultHead() HeadSpec {
	return HeadSpec{Modality: "MR", Rows: 128, Cols: 120, Slices: 110, Pixel: 2, Spacing: 2,
		Origin: [3]float64{-119, -139, -95}, Pitch: 6, Shift: [3]float64{2, -3, 4},
		StudyUID: "2.25.7700100", SeriesUID: "2.25.7700200", PatientID: "QZXV-7700", PatientName: "Qzxv^Wplk"}
}

// HeadPoint is the patient position of pixel (column i, row j) of slice k.
func (s HeadSpec) HeadPoint(i, j, k int) [3]float64 {
	return [3]float64{s.Origin[0] + float64(i)*s.Pixel, s.Origin[1] + float64(j)*s.Pixel + float64(k)*s.Tilt,
		s.Origin[2] + float64(k)*s.Spacing}
}

// toTemplate maps a patient position of the series to the template's
// coordinates: the shift taken back, then the pitch.
func (s HeadSpec) toTemplate(p [3]float64) [3]float64 {
	x, y, z := p[0]-s.Shift[0], p[1]-s.Shift[1], p[2]-s.Shift[2]
	a := -s.Pitch * math.Pi / 180
	return [3]float64{x, y*math.Cos(a) - z*math.Sin(a), y*math.Sin(a) + z*math.Cos(a)}
}

// HeadRegion returns how much of the template's face and of its brain lie at
// pixel (i, j) of slice k, each 0 to 1, as the series was rendered: what a
// test of a defaced series compares the pixels with.
func (s HeadSpec) HeadRegion(i, j, k int) (face, brain float64, err error) {
	tpl, err := deface.Embedded()
	if err != nil {
		return 0, 0, err
	}
	face, brain = tpl.Region(s.toTemplate(s.HeadPoint(i, j, k)))
	return face, brain, nil
}

// HeadSeries renders the series s lays out, one data set a slice.
func HeadSeries(s HeadSpec) ([]*dataset.Dataset, error) {
	tpl, err := deface.Embedded()
	if err != nil {
		return nil, err
	}
	out := make([]*dataset.Dataset, s.Slices)
	for k := range s.Slices {
		px := make([]byte, 2*s.Rows*s.Cols)
		for j := range s.Rows {
			for i := range s.Cols {
				p := s.HeadPoint(i, j, k)
				var v float64
				if s.Ball > 0 {
					if p[0]*p[0]+p[1]*p[1]+p[2]*p[2] <= s.Ball*s.Ball {
						v = 0.6
					}
				} else {
					v, _ = tpl.Intensity(s.toTemplate(p))
				}
				stored := math.Round(1000 * v)
				if s.Modality == "CT" {
					// Air -1000 HU, tissue up to about +80 HU, stored with
					// an intercept of -1024.
					stored = math.Round(-1000 + 1080*v + 1024)
				}
				binary.LittleEndian.PutUint16(px[2*(j*s.Cols+i):], uint16(max(0, min(stored, 65535))))
			}
		}
		ds, err := headSlice(s, k, px)
		if err != nil {
			return nil, err
		}
		out[k] = ds
	}
	return out, nil
}

// headSlice is slice k's data set with the pixels given.
func headSlice(s HeadSpec, k int, px []byte) (*dataset.Dataset, error) {
	ds := dataset.NewDataset()
	ds.SetTransferSyntaxUID("1.2.840.10008.1.2.1")
	us := func(v int) []byte { return binary.LittleEndian.AppendUint16(nil, uint16(v)) } // #nosec G115 -- sizes of a test's own series.
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	pos := s.HeadPoint(0, 0, k)
	sop := "1.2.840.10008.5.1.4.1.1.4"
	if s.Modality == "CT" {
		sop = "1.2.840.10008.5.1.4.1.1.2"
	}
	type el struct {
		t  uint32
		vr dataelem.VR
		v  any
	}
	elems := []el{
		{0x00080008, dataelem.CS, `ORIGINAL\PRIMARY\AXIAL`},
		{0x00080016, dataelem.UI, sop},
		{0x00080018, dataelem.UI, fmt.Sprintf("%s.%d", s.SeriesUID, k+1)},
		{0x00080020, dataelem.DA, "20260101"},
		{0x00080060, dataelem.CS, s.Modality},
		{0x0008103E, dataelem.LO, "synthetic head"},
		{0x00100010, dataelem.PN, s.PatientName},
		{0x00100020, dataelem.LO, s.PatientID},
		{0x00180015, dataelem.CS, "HEAD"},
		{0x00180050, dataelem.DS, f(s.Spacing)},
		{0x0020000D, dataelem.UI, s.StudyUID},
		{0x0020000E, dataelem.UI, s.SeriesUID},
		{0x00200011, dataelem.IS, "1"},
		{0x00200013, dataelem.IS, strconv.Itoa(k + 1)},
		{0x00200032, dataelem.DS, f(pos[0]) + `\` + f(pos[1]) + `\` + f(pos[2])},
		{0x00200037, dataelem.DS, `1\0\0\0\1\0`},
		{0x00280002, dataelem.US, us(1)},
		{0x00280004, dataelem.CS, "MONOCHROME2"},
		{0x00280010, dataelem.US, us(s.Rows)},
		{0x00280011, dataelem.US, us(s.Cols)},
		{0x00280030, dataelem.DS, f(s.Pixel) + `\` + f(s.Pixel)},
		{0x00280100, dataelem.US, us(16)},
		{0x00280101, dataelem.US, us(16)},
		{0x00280102, dataelem.US, us(15)},
		{0x00280103, dataelem.US, us(0)},
	}
	if s.Modality == "CT" {
		elems = append(elems, el{0x00281052, dataelem.DS, "-1024"}, el{0x00281053, dataelem.DS, "1"})
	}
	elems = append(elems, el{0x7FE00010, dataelem.OW, px})
	for _, e := range elems {
		v := e.v
		if str, ok := v.(string); ok {
			if len(str)%2 == 1 {
				pad := " "
				if e.vr == dataelem.UI {
					pad = "\x00"
				}
				str += pad
			}
			v = []byte(str)
		}
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(e.t), e.vr, v)); err != nil {
			return nil, err
		}
	}
	return ds, nil
}

// scoutInstance is the first instance number of a scout image, past any
// slice's.
const scoutInstance = 9001

// HeadScout renders the nth scout image (from 0) of the head s lays out, as
// a scanner takes one before the scan and may file it in the scan's own
// series: one sagittal plane through the middle of the head, which shows the
// profile of the face, of another orientation and matrix than the slices and
// typed LOCALIZER (Image Type, PS3.3 C.7.6.1.1.2). part is its Body Part
// Examined, none for "".
func HeadScout(s HeadSpec, n int, part string) (*dataset.Dataset, error) {
	tpl, err := deface.Embedded()
	if err != nil {
		return nil, err
	}
	const size, pixel = 100, 2.6
	x, y, z := s.Shift[0]+4*float64(n), -130.0, 130.0
	px := make([]byte, 2*size*size)
	for j := range size {
		for i := range size {
			v, _ := tpl.Intensity(s.toTemplate([3]float64{x, y + float64(i)*pixel, z - float64(j)*pixel}))
			stored := math.Round(1000 * v)
			if s.Modality == "CT" {
				stored = math.Round(-1000 + 1080*v + 1024)
			}
			binary.LittleEndian.PutUint16(px[2*(j*size+i):], uint16(max(0, min(stored, 65535))))
		}
	}
	plane := s
	plane.Rows, plane.Cols, plane.Pixel = size, size, pixel
	ds, err := headSlice(plane, scoutInstance-1+n, px)
	if err != nil {
		return nil, err
	}
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	for _, e := range []struct {
		t  uint32
		vr dataelem.VR
		v  string
	}{
		{0x00080008, dataelem.CS, `ORIGINAL\PRIMARY\LOCALIZER`},
		{0x00180015, dataelem.CS, part},
		{0x00200032, dataelem.DS, f(x) + `\` + f(y) + `\` + f(z)},
		{0x00200037, dataelem.DS, `0\1\0\0\0\-1`},
	} {
		ds.Remove(tag.Tag(e.t))
		if e.v == "" {
			continue
		}
		if len(e.v)%2 == 1 {
			e.v += " "
		}
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(e.t), e.vr, []byte(e.v))); err != nil {
			return nil, err
		}
	}
	return ds, nil
}

// StructureSet is a synthetic RT Structure Set of the study s places whose
// one region of interest is drawn on the series s lays out: its Referenced
// Frame of Reference Sequence names that series (PS3.3 C.8.8.5), as a
// planning system's body contour would, and it holds no contour points.
func StructureSet(s HeadSpec, seriesUID, instanceUID string) (*dataset.Dataset, error) {
	ds := dataset.NewDataset()
	ds.SetTransferSyntaxUID("1.2.840.10008.1.2.1")
	text := func(t uint32, vr dataelem.VR, v string) *dataelem.DataElement {
		if len(v)%2 == 1 {
			if vr == dataelem.UI {
				v += "\x00"
			} else {
				v += " "
			}
		}
		return dataelem.NewDataElement(tag.Tag(t), vr, []byte(v))
	}
	seriesItem := dataset.NewDataset()
	if err := seriesItem.Add(text(0x0020000E, dataelem.UI, s.SeriesUID)); err != nil {
		return nil, err
	}
	studyItem := dataset.NewDataset()
	for _, e := range []*dataelem.DataElement{
		text(0x00081150, dataelem.UI, "1.2.840.10008.3.1.2.3.1"),
		text(0x00081155, dataelem.UI, s.StudyUID),
	} {
		if err := studyItem.Add(e); err != nil {
			return nil, err
		}
	}
	if err := addSequence(studyItem, tag.New(0x3006, 0x0014), seriesItem); err != nil {
		return nil, err
	}
	frameItem := dataset.NewDataset()
	if err := frameItem.Add(text(0x00200052, dataelem.UI, s.SeriesUID+".9")); err != nil {
		return nil, err
	}
	if err := addSequence(frameItem, tag.New(0x3006, 0x0012), studyItem); err != nil {
		return nil, err
	}
	for _, e := range []*dataelem.DataElement{
		text(0x00080016, dataelem.UI, "1.2.840.10008.5.1.4.1.1.481.3"),
		text(0x00080018, dataelem.UI, instanceUID),
		text(0x00080020, dataelem.DA, "20260101"),
		text(0x00080060, dataelem.CS, "RTSTRUCT"),
		text(0x00100010, dataelem.PN, s.PatientName),
		text(0x00100020, dataelem.LO, s.PatientID),
		text(0x0020000D, dataelem.UI, s.StudyUID),
		text(0x0020000E, dataelem.UI, seriesUID),
		text(0x30060002, dataelem.SH, "BODY"),
	} {
		if err := ds.Add(e); err != nil {
			return nil, err
		}
	}
	if err := addSequence(ds, tag.New(0x3006, 0x0010), frameItem); err != nil {
		return nil, err
	}
	return ds, nil
}

// addSequence adds to ds a sequence at t of the one item given.
func addSequence(ds *dataset.Dataset, t tag.Tag, item *dataset.Dataset) error {
	seq := sequence.New()
	if err := seq.Append(item); err != nil {
		return err
	}
	return ds.AddSequence(t, seq)
}

// WriteDataset writes ds as a Part 10 file at path, in Explicit VR Little
// Endian, with the file meta information the DICOM library makes.
func WriteDataset(path string, ds *dataset.Dataset) error {
	f, err := os.Create(path) // #nosec G304 -- a test's own file.
	if err != nil {
		return err
	}
	text := func(t tag.Tag) string {
		e, ok := ds.Get(t)
		if !ok {
			return ""
		}
		b, _ := e.Bytes()
		return trimUIDText(string(b))
	}
	fw := filewriter.NewDICOMFileWriter(filebase.NewFileWriter(f))
	fw.SetFileMetaInfo(&filewriter.FileMetaInfo{
		MediaStorageSOPClassUID:    text(tag.New(0x0008, 0x0016)),
		MediaStorageSOPInstanceUID: text(tag.New(0x0008, 0x0018)),
		TransferSyntaxUID:          "1.2.840.10008.1.2.1",
	})
	if err := fw.AddDataElements(filewriter.ElementsFromDataset(ds)); err != nil {
		_ = f.Close()
		return err
	}
	if err := fw.Write(); err != nil {
		_ = f.Close()
		return err
	}
	return fw.Close()
}

// WriteHeadSeries writes the series s lays out into dir, one file a slice
// named by its number, and returns the paths in slice order.
func WriteHeadSeries(dir string, s HeadSpec) ([]string, error) {
	series, err := HeadSeries(s)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(series))
	for k, ds := range series {
		paths[k] = filepath.Join(dir, fmt.Sprintf("slice%03d.dcm", k+1))
		if err := WriteDataset(paths[k], ds); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

// trimUIDText removes a UID's padding (PS3.5 9.1).
func trimUIDText(s string) string {
	for len(s) > 0 && (s[len(s)-1] == 0 || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

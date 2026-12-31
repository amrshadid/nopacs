// SPDX-License-Identifier: Apache-2.0

package header

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/filebase"
	"github.com/amrshadid/go-dicom/filereader"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// BulkThreshold is the longest value of a binary representation (OB, OW, UN
// and the others PS3.5 6.2 lists as bytes or words) that is read with the
// header; a longer one is left in the file and absent from the sidecar's
// data set. Pixel Data is never read, whatever its length.
const BulkThreshold = 1024

// The attributes the pipeline places a file by (PS3.6 Table 6-1).
var (
	tagSOPClassUID    = tag.New(0x0008, 0x0016)
	tagSOPInstanceUID = tag.New(0x0008, 0x0018)
	tagStudyUID       = tag.New(0x0020, 0x000D)
	tagSeriesUID      = tag.New(0x0020, 0x000E)
)

// pixelTags are the elements that hold an image's pixels (PS3.3 C.7.6.3:
// Pixel Data, Float Pixel Data, Double Float Pixel Data); the first present
// is the one a sidecar points at.
var pixelTags = []tag.Tag{tag.New(0x7FE0, 0x0010), tag.New(0x7FE0, 0x0008), tag.New(0x7FE0, 0x0009)}

// Attribute names one of the four attributes that place a file, as the
// quarantine's bad_uid detail spells it.
type Attribute string

// The attributes, by their PS3.6 keyword.
const (
	SOPClassUID    Attribute = "SOPClassUID"
	SOPInstanceUID Attribute = "SOPInstanceUID"
	StudyUID       Attribute = "StudyInstanceUID"
	SeriesUID      Attribute = "SeriesInstanceUID"
)

// Span is where an element is in the file: Offset is the first byte of its
// tag, and Length counts every byte up to the first byte after it, the
// delimiter of encapsulated pixel data included.
type Span struct {
	Offset, Length int64
}

// Header is what was read from one file's header.
type Header struct {
	// TransferSyntaxUID is the transfer syntax the file meta information
	// states (PS3.10 7.1), with its padding removed.
	TransferSyntaxUID string
	// PixelData is where the pixel data element is, when HasPixelData.
	PixelData Span
	// HasPixelData says whether the data set holds a pixel data element.
	HasPixelData bool

	file      *filereader.DICOMFile
	byTag     map[tag.Tag]*filereader.DataElementValue
	encodings []string
	// outline is the bound of an outline read (ReadOutline), zero for a
	// header read whole.
	outline int64
}

// NotDICOMError is a file that is not a whole DICOM file: Offset is the byte
// where reading stopped. Its text holds the offset and a fixed phrase only.
type NotDICOMError struct {
	// Offset is the byte offset where the file stopped being a DICOM file.
	Offset int64
	// Why is a fixed phrase: one of this package's, or the DICOM library's
	// for the kind of failure (filereader.ErrorKind), never its message.
	Why string
}

// Error returns the phrase and the offset.
func (e *NotDICOMError) Error() string {
	return "header: not a DICOM file: " + e.Why + " at byte " + strconv.FormatInt(e.Offset, 10)
}

// MaxHeader is the default bound on what a file's header holds in memory,
// the built-in default of the setting receiver.header-limit, which an
// installation may raise (ReadWithin). The DICOM library counts the whole
// parsed tree against it (filereader.ReadOptions.MaxHeaderBytes: a fixed cost
// for each element and each sequence item, at any depth, and the bytes of
// each value held in memory, before the value is allocated), so neither one
// large value nor a million small items of a hostile file can make the read
// allocate more. A value left in the file as bulk data (a binary value past
// BulkThreshold, the pixel data among them whatever its length) costs only
// its element, so a large Overlay Data placed before the pixel data is read;
// a large text value is held, and refused past the bound. The count is within
// about the memory the parsed header takes (the library charges 512 bytes an
// element and 320 an item, as it measured them), and it is that memory, not
// the bytes of the file: a header of many short elements costs many times its
// size, a structured report's text item of 110 bytes in the file (eight
// elements, two items) about 4.7 KB. The default is 256 MiB of that memory:
// about half a million elements, which holds the per-frame groups of ten
// thousand frames (PS3.3 C.7.6.16) and a structured report of some fifty
// thousand items (about 5 MiB in the file); a denser header is refused at the
// default and read once the setting is raised. Each value held is also refused past the bound
// itself (filereader.ReadOptions.MaxValueLength). A file whose header is
// larger is refused (*TooLargeError), not read.
const MaxHeader = 256 << 20

// TooLargeError is a file whose header does not fit in the bound it was read
// within: its header is not read.
type TooLargeError struct {
	// Limit is the bound in bytes.
	Limit int64
}

// Error returns the bound.
func (e *TooLargeError) Error() string {
	return "header: the elements before the pixel data are longer than " + strconv.FormatInt(e.Limit, 10) + " bytes"
}

// discard is the logger every read is given. What go-dicom logs while
// reading a damaged file names tags, lengths and offsets of a file that,
// before de-identification, is a patient's; nothing of it reaches the
// server's log, and every refusal this package needs is in the errors it
// returns. A read given its own logger sends nothing to the library's
// global one, so no other user of the library in the process is affected.
var discard = slog.New(slog.DiscardHandler)

// Read is ReadWithin the default bound, MaxHeader.
func Read(r io.ReaderAt, size int64) (*Header, error) { return ReadWithin(r, size, MaxHeader) }

// ReadWithin reads the header of the file r holds, size bytes long, within
// bound bytes (MaxHeader when bound is not positive). A file that is not a
// whole DICOM file is a *NotDICOMError, one whose header does not fit in
// bound, or that holds a value longer than bound, a *TooLargeError; any
// other error is a failure to read r.
//
// The file is read whole, once, with the library counting what the header
// holds against bound (filereader.ReadOptions.MaxHeaderBytes): pixel data is
// skipped whatever its length (PS3.3 C.7.6.3), so a file whose pixel data is
// far longer than bound is read, and one whose elements before it are not is
// refused.
func ReadWithin(r io.ReaderAt, size, bound int64) (*Header, error) {
	if bound <= 0 {
		bound = MaxHeader
	}
	df, err := parse(io.NewSectionReader(r, 0, size), bound, nil)
	if err != nil {
		return nil, err
	}
	return build(df, size)
}

// ReadOutline is ReadWithin for a reader that needs only the outline of the
// data set: its top-level elements and the first item of each sequence, at
// any depth, which is all UID, Lookup, Item, CatalogText, Frames and
// FrameReader read. A header that fits in bound is read whole, as
// ReadWithin reads it. One that does not is read again as its outline: each
// element inside a second or later item of a sequence is read and given
// back as it is read (filereader.ReadOptions.Visit), so the per-frame
// functional groups of an enhanced multi-frame object of any number of
// frames (PS3.3 C.7.6.16), or the later items of a large structured report,
// cost nothing past the bound. The bound still holds what is kept: the
// outline itself, and each value read, kept or not, are refused past it
// (*TooLargeError), so a hostile file holds no more memory than a whole
// read would. Outline reports which read it was; a header read as its
// outline refuses Dataset, DICOMJSON, DICOMJSONShort and DICOMJSONBulk,
// which would give a data set cut short.
func ReadOutline(r io.ReaderAt, size, bound int64) (*Header, error) {
	h, err := ReadWithin(r, size, bound)
	var big *TooLargeError
	if !errors.As(err, &big) {
		return h, err
	}
	df, err := parse(io.NewSectionReader(r, 0, size), big.Limit, outlineOnly)
	if err != nil {
		return nil, err
	}
	if h, err = build(df, size); err != nil {
		return nil, err
	}
	h.outline = big.Limit
	return h, nil
}

// Outline reports whether the header was read as its outline (ReadOutline)
// because the whole did not fit in its bound.
func (h *Header) Outline() bool { return h.outline > 0 }

// tagRows is Rows (0028,0010), of the Image Pixel module (PS3.3 C.7.6.3).
var tagRows = tag.New(0x0028, 0x0010)

// Misplaced reports whether elements of the data set may not be where the
// reader put them, or not all there: a length that did not describe its bytes,
// so elements were read outside the sequence they were written in, or a tag
// written twice in a data set or an item, of which a reader keeps the last
// (PS3.5 7.1: each once, in increasing order).
func (h *Header) Misplaced() bool {
	return h.file.Overrun || h.file.TagOrderViolationCount > 0 && repeats(h.file.DataElements)
}

// repeats reports whether a tag comes twice among the elements, or in one
// item below them.
func repeats(elements []*filereader.DataElementValue) bool {
	seen := make(map[tag.Tag]bool, len(elements))
	for _, e := range elements {
		if seen[e.Tag] {
			return true
		}
		seen[e.Tag] = true
		for _, item := range e.Items {
			if item != nil && repeats(item.Elements) {
				return true
			}
		}
	}
	return false
}

// PixelsMissing reports whether the data set describes an image, by its
// Rows (0028,0010) at the top level, and holds none of the pixel data
// elements (PS3.3 C.7.6.3: Pixel Data, Float Pixel Data, Double Float Pixel
// Data): an image whose pixels never arrived, as a file cut just before
// its last element is.
func (h *Header) PixelsMissing() bool {
	_, rows := h.byTag[tagRows]
	return rows && !h.HasPixelData
}

// whole returns a *TooLargeError for a header read as its outline, which
// holds only the first item of each sequence, so a caller that needs the
// whole data set never gets one cut short.
func (h *Header) whole() error {
	if h.outline > 0 {
		return &TooLargeError{Limit: h.outline}
	}
	return nil
}

// outlineOnly keeps an element at the top level or in the first item of
// every sequence it is inside, and gives back one inside any later item.
func outlineOnly(v filereader.Visit) (filereader.VisitAction, error) {
	for _, s := range v.Path {
		if s.Item > 0 {
			return filereader.VisitDiscard, nil
		}
	}
	return filereader.VisitKeep, nil
}

// parse reads a data set from r with bulk values left in the file, holding
// no value longer than bound and no more than bound in all; visit, when not
// nil, decides which elements the tree keeps.
func parse(r io.ReadSeeker, bound int64, visit func(filereader.Visit) (filereader.VisitAction, error)) (*filereader.DICOMFile, error) {
	cr := &countingReader{r: r}
	df, err := filereader.ReadDICOMFileWithOptions(filebase.NewFileReader(cr), filereader.ReadOptions{
		SkipBulkData: true, BulkDataThreshold: BulkThreshold,
		MaxValueLength: valueLimit(bound),
		MaxHeaderBytes: bound,
		Logger:         discard,
		Visit:          visit,
	})
	if err != nil {
		if errors.Is(err, filereader.ErrValueTooLong) || errors.Is(err, filereader.ErrHeaderTooLarge) {
			return nil, &TooLargeError{Limit: bound}
		}
		if cr.err != nil {
			// The reader itself failed, which says nothing about the file.
			return nil, fmt.Errorf("header: reading the file: %w", cr.err)
		}
		// go-dicom's own text may quote bytes of the file, so it is not
		// kept: the library's fixed phrase for the kind of failure, and the
		// offset, say what and where.
		return nil, &NotDICOMError{Offset: cr.pos, Why: filereader.ErrorKind(err).String()}
	}
	return df, nil
}

// valueLimit returns bound as the library's limit on a value held: bound
// itself, or the most a uint32 holds when bound is larger. A bound that is
// not positive is never passed here (ReadWithin replaces it with
// MaxHeader); it is treated as the smallest limit there is, which refuses
// every value, rather than as zero, which the library reads as no limit.
func valueLimit(bound int64) uint32 {
	switch {
	case bound <= 0:
		return 1
	case bound >= math.MaxUint32:
		return math.MaxUint32
	default:
		return uint32(bound) // #nosec G115 -- 0 < bound < 2^32 here.
	}
}

// build checks a file read whole and makes its Header.
func build(df *filereader.DICOMFile, size int64) (*Header, error) {
	if !df.HasPreamble || df.FileMetaInfo == nil {
		return nil, &NotDICOMError{Offset: 0, Why: "it has no preamble and DICM prefix (PS3.10 7.1)"}
	}
	h := &Header{
		TransferSyntaxUID: trimUID(df.FileMetaInfo.TransferSyntaxUID),
		file:              df,
		byTag:             make(map[tag.Tag]*filereader.DataElementValue, len(df.DataElements)),
	}
	if h.TransferSyntaxUID == "" {
		return nil, &NotDICOMError{Offset: df.DataSetOffset, Why: "its file meta information states no transfer syntax"}
	}
	if len(df.DataElements) == 0 {
		return nil, &NotDICOMError{Offset: df.DataSetOffset, Why: "its data set is empty"}
	}
	for _, e := range df.DataElements {
		h.byTag[e.Tag] = e
	}
	end := df.DataElements[len(df.DataElements)-1].Position.End
	if df.Truncated {
		// The file ends inside an element, a sequence, an item or
		// encapsulated pixel data: the library keeps what came before the
		// cut and says so here, for a deflated data set too.
		return nil, &NotDICOMError{Offset: end, Why: filereader.ReadErrorTruncated.String()}
	}
	if !df.Deflated {
		// A deflated data set's positions count in the inflated bytes
		// (PS3.5 A.5), so its end cannot be compared with the file's. The
		// comparison catches what Truncated does not say: a stray item or
		// sequence delimitation item at the top level. (Sequences nested
		// past the reader's maximum fail the read itself.)
		if end != size {
			return nil, &NotDICOMError{Offset: end, Why: "its data set does not end where the file ends"}
		}
	}
	for _, t := range pixelTags {
		if e, ok := h.byTag[t]; ok {
			h.HasPixelData = true
			h.PixelData = Span{Offset: e.Position.Offset, Length: e.Position.End - e.Position.Offset}
			break
		}
	}
	h.encodings = filereader.TextEncodings(df.DataElements, nil)
	return h, nil
}

// UID returns the value of one of the attributes that place a file, with its
// padding removed (PS3.5 6.2, UI: a trailing NUL), and whether the data set
// holds the attribute.
func (h *Header) UID(a Attribute) (string, bool) {
	var t tag.Tag
	switch a {
	case SOPClassUID:
		t = tagSOPClassUID
	case SOPInstanceUID:
		t = tagSOPInstanceUID
	case StudyUID:
		t = tagStudyUID
	case SeriesUID:
		t = tagSeriesUID
	default:
		return "", false
	}
	e, ok := h.byTag[t]
	if !ok {
		return "", false
	}
	return trimUID(string(e.Value)), true
}

// Lookup implements naming.Attributes over the data set's top level: the
// value as text decoded under the data set's character set, with the padding
// PS3.5 6.2 says is not part of a value removed for its representation. A
// value left in the file as bulk data is reported present and empty.
func (h *Header) Lookup(t naming.Tag) (string, bool) {
	e, ok := h.byTag[tag.Tag(t)]
	if !ok {
		return "", false
	}
	if e.ValueSkipped || len(e.Items) > 0 || e.VR == "SQ" {
		return "", true
	}
	return naming.TrimValue(e.VR, filereader.DecodeText(e.VR, e.Value, h.encodings)), true
}

// Item implements naming.ItemAttributes: the value at path, through the
// first item of each sequence it names, decoded and trimmed as Lookup
// does a top-level one. A value inside an item is decoded under the item's
// own Specific Character Set (0008,0005) when it declares one, else the one
// it inherits (PS3.5 6.1.2.3, PS3.3 C.12.1.1.2), as the DICOM library
// decodes the data set the de-identification engine reads, so the two read
// one value alike. A value left in the file, a sequence where text is
// asked, or text longer than naming.MaxValueLength is an error, never an
// empty value.
func (h *Header) Item(path []naming.Tag) (string, bool, error) {
	if len(path) == 0 {
		return "", false, nil
	}
	enc := h.encodings
	e, ok := h.byTag[tag.Tag(path[0])]
	for _, t := range path[1:] {
		if !ok {
			return "", false, nil
		}
		if e.VR != "SQ" && len(e.Items) == 0 {
			return "", true, errNotText
		}
		if len(e.Items) == 0 || e.Items[0] == nil {
			return "", false, nil
		}
		first := e.Items[0].Elements
		enc = filereader.TextEncodings(first, enc)
		e, ok = nil, false
		for _, c := range first {
			if c.Tag == tag.Tag(t) {
				e, ok = c, true
				break
			}
		}
	}
	switch {
	case !ok:
		return "", false, nil
	case e.ValueSkipped || len(e.Items) > 0 || e.VR == "SQ" || len(e.Value) > naming.MaxValueLength:
		return "", true, errNotText
	}
	return naming.TrimValue(e.VR, filereader.DecodeText(e.VR, e.Value, enc)), true, nil
}

// errNotText is a value Item cannot answer as text: left in the file, a
// sequence, or too long.
var errNotText = errors.New("header: the value is not text held in memory")

// The attributes the catalog keeps of a file's series and study (PS3.6
// Table 6-1): the study's Study Date and the series' Modality, Series
// Description and Series Number. Each is a study's or a series'
// attribute, the same in every file of the series by the standard (PS3.3
// C.7.2.1, C.7.3.1), so one file's header says it.
var (
	tagStudyDate         = naming.NewTag(0x0008, 0x0020)
	tagModality          = naming.NewTag(0x0008, 0x0060)
	tagSeriesDescription = naming.NewTag(0x0008, 0x103E)
	tagSeriesNumber      = naming.NewTag(0x0020, 0x0011)
)

// CatalogText returns the text of the attributes the catalog keeps of the
// file's series and study, each as Lookup decodes it, under the file's
// character set with its padding removed, and empty when absent; the
// catalog's values are made from them (tenant.SeriesValuesOf), by the
// reception that archives the file and by the pass that fills in a series
// archived before the catalog kept them, alike.
func (h *Header) CatalogText() (studyDate, modality, seriesDescription, seriesNumber string) {
	text := func(t naming.Tag) string {
		v, _ := h.Lookup(t)
		return v
	}
	return text(tagStudyDate), text(tagModality), text(tagSeriesDescription), text(tagSeriesNumber)
}

// DICOMJSON returns the data set in the DICOM JSON Model (PS3.18 Annex F),
// without the file meta information and without the values left in the file
// as bulk data, which have no Value member. The members are in the order of
// their tags, so the same header always gives the same bytes.
func (h *Header) DICOMJSON() ([]byte, error) {
	ds, err := h.Values()
	if err != nil {
		return nil, err
	}
	return DatasetJSON(ds)
}

// DatasetJSON is DICOMJSON of a data set Values returned: a caller that
// reads values of the data set as well writes its text from the same data
// set, which the library builds anew each time it is asked for.
func DatasetJSON(ds *dataset.Dataset) ([]byte, error) {
	m, err := ds.ToDICOMJSON()
	if err != nil {
		// go-dicom's text names the tag and the representation, never a
		// value; it is still not passed on, so no future text can leak one.
		return nil, errors.New("header: the data set cannot be written as DICOM JSON")
	}
	return json.Marshal(m)
}

// trimUID removes the padding of a UI value: a trailing NUL (PS3.5 6.2), and
// the spaces some writers pad with instead.
func trimUID(s string) string { return strings.TrimRight(s, "\x00 ") }

// countingReader counts where a read stopped and keeps the error of the
// reader beneath, so Read can tell a file that is not DICOM from a disk that
// failed.
type countingReader struct {
	r   io.ReadSeeker
	pos int64
	err error
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.pos += int64(n)
	if err != nil && !errors.Is(err, io.EOF) && c.err == nil {
		c.err = err
	}
	return n, err
}

func (c *countingReader) Seek(offset int64, whence int) (int64, error) {
	n, err := c.r.Seek(offset, whence)
	if err == nil {
		c.pos = n
	} else if c.err == nil {
		c.err = err
	}
	return n, err
}

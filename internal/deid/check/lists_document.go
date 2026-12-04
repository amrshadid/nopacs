// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/filereader/attributes"
	"github.com/amrshadid/go-dicom/tag"
)

// encapsulatedDocument is the tag of Encapsulated Document (PS3.3 C.24.2),
// and encapsulatedMIME that of its MIME Type.
const (
	encapsulatedDocument = 0x00420011
	encapsulatedMIME     = 0x00420012
)

// listsSkipped reports whether e, of a data set whose Encapsulated
// Document is of MIME type mime, is left out of the lists' search: image
// data (Pixel Data, Float and Double Float Pixel Data, at any depth), an
// overlay's data (60xx,3000) and a waveform's (5400,1010) whatever their
// VR; an Encapsulated Document not of text (textMIME); and a standard
// element not sent as UN whose tag the dictionary gives binary VRs only.
func listsSkipped(e *attributes.DataElementValue, mime string) bool {
	t := uint32(e.Tag)
	switch {
	case e.Tag.IsPrivate():
		return false
	case pixelTags[e.Tag], t&0xFF00FFFF == 0x60003000, t == 0x54001010:
		return true
	case e.VR == "UN":
		// The sender did not say what it is: it may be text.
		return false
	case t == encapsulatedDocument:
		return !textMIME(mime)
	}
	return dictBinary(t)
}

// listsUnsearchable reports whether e is an Encapsulated Document, of a
// data set whose MIME Type is mime, the lists' terms cannot be searched
// in: a value not of text (textMIME), whatever VR it was sent with. A
// document sent as UN is still the document its MIME Type names (the tag
// is the standard's, PS3.3 C.24.2), and a PDF's text is compressed
// whether or not its sender wrote the VR, so it is held as one sent as OB
// is. A value of zero bytes only (a dummy a rule wrote in its place, PS3.15
// E.1.1 action D) holds no text, and is not.
func listsUnsearchable(e *attributes.DataElementValue, mime string) bool {
	if uint32(e.Tag) != encapsulatedDocument || e.Length == 0 || textMIME(mime) {
		return false
	}
	return len(e.Value) != int(e.Length) || slices.ContainsFunc(e.Value, func(b byte) bool { return b != 0 })
}

// textUnsearchable reports whether e is an Encapsulated Document whose
// MIME Type says text (textMIME) but whose bytes are not text: a zero byte
// followed later by one that is not zero, bytes that begin with the
// signature of a binary or container format (binarySignature), or a PDF's
// filtered stream (pdfFiltered). No text of the types textMIME takes holds
// a NUL (XML 1.0 2.2 and JSON, RFC 8259 7, refuse it; a text/plain document
// a sender writes holds none), while a compressed stream (a PDF, a gzip)
// does within a few hundred bytes. A PDF whose streams are wrapped in an
// ASCII filter (ASCIIHexDecode or ASCII85Decode over FlateDecode, ISO
// 32000-1 7.4.2 and 7.4.3) holds no zero byte at all, yet its text is as
// compressed, so its signature and its filtered streams hold it too: the
// check fails closed, and a text that only looks like one is held for a
// person to see rather than passed unsearched. The MIME Type is the
// sender's word: a PDF labeled text/plain cannot be searched for the lists'
// terms either, so it is held. Zero bytes at the end are the padding of an
// OB value (PS3.5 7.1.1) and allowed. A value not held in memory is read
// from the file a chunk at a time.
func (s *searcher) textUnsearchable(e *attributes.DataElementValue, mime string) (bool, error) {
	if uint32(e.Tag) != encapsulatedDocument || e.Length == 0 || !textMIME(mime) {
		return false, nil
	}
	var r io.Reader
	if !e.ValueSkipped && len(e.Value) == int(e.Length) {
		r = bytes.NewReader(e.Value)
	} else {
		r = sectionOf(s.p.src, e.Position.ValueOffset, e.Position.ValueOffset+int64(e.Length))
	}
	buf := make([]byte, decodeChunk)
	zero, first := false, true
	var pdf pdfFiltered
	for {
		n, err := io.ReadFull(r, buf)
		if first && binarySignature(buf[:n]) {
			return true, nil
		}
		first = false
		for _, b := range buf[:n] {
			if b == 0 {
				zero = true
			} else if zero {
				return true, nil
			}
		}
		if pdf.scan(buf[:n]) {
			return true, nil
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("deid check: %w", err)
		}
		if err := s.ctx.Err(); err != nil {
			return false, err
		}
	}
}

// binarySignatures are the first bytes of formats that are not text: PDF
// (ISO 32000-1 7.5.2), gzip (RFC 1952 2.3.1), zlib (RFC 1950 2.2, the
// usual first two bytes but "x^", which a text may begin with), zip and
// the formats built on it, an Office document of OLE2, bzip2, xz, 7z, zstd
// (RFC 8878 3.1.1), RAR, PNG, JPEG, GIF and TIFF.
var binarySignatures = [][]byte{
	[]byte("%PDF-"), {0x1f, 0x8b},
	{0x78, 0x01}, {0x78, 0x9c}, {0x78, 0xda},
	[]byte("PK\x03\x04"), []byte("PK\x05\x06"), []byte("PK\x07\x08"),
	{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1},
	[]byte("BZh"), {0xfd, '7', 'z', 'X', 'Z', 0x00}, {'7', 'z', 0xbc, 0xaf, 0x27, 0x1c},
	{0x28, 0xb5, 0x2f, 0xfd}, []byte("Rar!\x1a\x07"),
	{0x89, 'P', 'N', 'G'}, {0xff, 0xd8, 0xff}, []byte("GIF87a"), []byte("GIF89a"),
	[]byte("II*\x00"), []byte("MM\x00*"),
}

// pdfHeaderWindow is how far into a document a PDF's header is looked for:
// readers take a header within the first 1024 bytes (ISO 32000-1 7.5.2
// leaves what comes before it to them), so a PDF behind a line of text is
// still one.
const pdfHeaderWindow = 1024

// binarySignature reports whether head, a document's first bytes, begins
// with one of binarySignatures, after a UTF-8 byte order mark, or holds a
// PDF's header within pdfHeaderWindow. "BZh" is taken only with its block
// size digit, so a text that starts with those letters is not held.
func binarySignature(head []byte) bool {
	head = bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))
	for _, sig := range binarySignatures {
		if !bytes.HasPrefix(head, sig) {
			continue
		}
		if string(sig) == "BZh" && (len(head) < 4 || head[3] < '1' || head[3] > '9' || !bytes.HasPrefix(head[4:], []byte("1AY&SY"))) {
			continue
		}
		return true
	}
	return bytes.Contains(head[:min(len(head), pdfHeaderWindow)], []byte("%PDF-"))
}

// The markers of a PDF's filtered stream (ISO 32000-1 7.3.8): a stream
// dictionary's /Filter entry and the keyword that ends a stream.
var (
	pdfFilter    = []byte("/Filter")
	pdfEndstream = []byte("endstream")
)

// pdfFiltered finds, over a document read a chunk at a time, both markers
// of a PDF's filtered stream, each anywhere: a stream's text is encoded by
// its filters, and searching its bytes for a term finds nothing. It keeps
// the end of the chunk before, so a marker cut by a chunk's edge is found.
type pdfFiltered struct {
	tail           [16]byte
	n              int
	filter, stream bool
}

// scan reads the next chunk b and reports whether both markers were seen.
func (p *pdfFiltered) scan(b []byte) bool {
	keep := len(pdfEndstream) - 1
	var edge [32]byte
	joined := append(append(edge[:0], p.tail[:p.n]...), b[:min(len(b), keep)]...)
	for _, m := range []struct {
		marker []byte
		seen   *bool
	}{{pdfFilter, &p.filter}, {pdfEndstream, &p.stream}} {
		if !*m.seen && (bytes.Contains(b, m.marker) || bytes.Contains(joined, m.marker)) {
			*m.seen = true
		}
	}
	if len(b) >= keep {
		p.n = copy(p.tail[:], b[len(b)-keep:])
	} else {
		w := append(append(edge[:0], p.tail[:p.n]...), b...)
		p.n = copy(p.tail[:], w[max(0, len(w)-keep):])
	}
	return p.filter && p.stream
}

// textMIME reports whether a MIME type is one of text (RFC 6838): text/*,
// application/xml or application/json, or a type of XML or JSON
// (+xml, +json, RFC 6839), in any case and with its parameters.
func textMIME(mime string) bool {
	m := strings.ToLower(strings.TrimSpace(strings.TrimRight(mime, " \x00")))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	switch {
	case strings.HasPrefix(m, "text/"), m == "application/xml", m == "application/json",
		strings.HasSuffix(m, "+xml"), strings.HasSuffix(m, "+json"):
		return true
	}
	return false
}

// documentMIME returns the MIME Type (0042,0012) of a data set's
// Encapsulated Document, as written; "" when it has none.
func documentMIME(elements []*attributes.DataElementValue) string {
	for _, e := range elements {
		if uint32(e.Tag) == encapsulatedMIME {
			return string(e.Value)
		}
	}
	return ""
}

// standardBinary reports whether e is a standard binary value
// (parsed.binary holds their bytes): of a binary VR as declared, and of a
// tag the data dictionary gives only binary VRs. The declared VR is the
// sender's word: a Series Description sent as OB is text, and is
// searched.
func standardBinary(e *attributes.DataElementValue) bool {
	return !e.Tag.IsPrivate() && binaryVR(e.VR) && dictBinary(uint32(e.Tag))
}

// binaryVR reports whether vr is a VR of numbers or bytes: not text, not
// UN, not a sequence, and known.
func binaryVR(vr string) bool {
	return vr != "UN" && vr != "" && vr != "SQ" && !dataelem.IsTextVR(dataelem.VR(vr))
}

// dictBinary reports whether the data dictionary gives tag t binary VRs
// only (PS3.6: "OB or OW" is binary, "US or SS" too); false for a tag it
// does not know, which may be anything.
func dictBinary(t uint32) bool {
	v := tag.Tag(t).GetVR()
	if v == "" {
		return false
	}
	for _, part := range strings.Split(v, " or ") {
		if !binaryVR(part) {
			return false
		}
	}
	return true
}

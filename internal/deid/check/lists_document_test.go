// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// pdfBytes is the start of a PDF whose page text is a deflated stream
// (ISO 32000-1 7.3.8): binary bytes, a zero among them, in which no word
// of a list can be searched for. Its length is even, as a DICOM value's is.
func pdfBytes() []byte {
	b := []byte("%PDF-1.7\n1 0 obj << /Length 12 /Filter /FlateDecode >> stream\nx\x9c\x0b\xc9\x00\x00\x1f\x8b\xff\x01\nendstream\n")
	if len(b)%2 == 1 {
		b = append(b, '\n')
	}
	return b
}

// TestAPDFSentAsUNIsUnsearchable guards an encapsulated PDF whose sender
// wrote its VR as UN (PS3.5 6.2.2): its text is compressed and no list
// term can be found in it, whatever VR it came with. The tag and the MIME
// Type say what it is: under a profile with lists the file is held as
// list_unsearchable at the document's path, as one sent as OB is, whether
// the reader gives it its dictionary VR (PS3.5 6.2.2 Note 2) or keeps UN.
func TestAPDFSentAsUNIsUnsearchable(t *testing.T) {
	for _, vr := range []string{"UN", "OB"} {
		path := writeFile(t, el{0x00420011, vr, pdfBytes()}, el{0x00420012, "LO", "application/pdf"})
		mustFind(t, path, KindListUnsearchable, "00420011", listNeedle(t))
	}
}

// TestADocumentLabeledTextThatIsNotIsUnsearchable guards a PDF whose MIME
// Type says text/plain: it was searched as text, and passed, though its
// text is compressed. A document of text holds no zero byte but its
// padding, so one with a zero before other bytes is held as
// list_unsearchable, short (held in memory) or long (read from the file);
// a text document padded with a zero, or holding the term, is judged by
// its text: passed, or held as list_term.
func TestADocumentLabeledTextThatIsNotIsUnsearchable(t *testing.T) {
	long := append(bytes.Repeat([]byte("plain words "), 300), pdfBytes()...)
	for _, doc := range [][]byte{pdfBytes(), long} {
		path := writeFile(t, el{0x00420011, "OB", doc}, el{0x00420012, "LO", "text/plain; charset=utf-8"})
		mustFind(t, path, KindListUnsearchable, "00420011", listNeedle(t))
	}
	padded := []byte("a note of no one\x00")
	if len(padded)%2 == 1 {
		padded = append(padded, 0)
	}
	mustPass(t, writeFile(t, el{0x00420011, "OB", padded}, el{0x00420012, "LO", "text/plain"}), listNeedle(t))
	kept := []byte("<note>seen by " + listTerm + "</note>")
	if len(kept)%2 == 1 {
		kept = append(kept, ' ')
	}
	path := writeFile(t, el{0x00420011, "OB", kept}, el{0x00420012, "LO", "text/xml"})
	rep, err := run(t, path, listNeedle(t))
	var res *Residual
	if !errors.As(err, &res) {
		t.Fatalf("a term in a text document: %v", err)
	}
	for _, f := range rep.Findings {
		if f.Kind == KindListUnsearchable {
			t.Errorf("a text document held as unsearchable: %+v", rep.Findings)
		}
	}
	if !strings.Contains(res.Detail(), string(KindListTerm)) {
		t.Errorf("detail %q", res.Detail())
	}
}

// asciiFilteredPDF returns a PDF whose one stream holds text, a list's
// term among it, deflated and then hex encoded (ASCIIHexDecode over
// FlateDecode, ISO 32000-1 7.4.2): every byte is printable, no zero among
// them, and the term cannot be found in its bytes. With header false the
// "%PDF-" line is left out, as a reader that tolerates its absence takes it.
func asciiFilteredPDF(t *testing.T, header bool) []byte {
	t.Helper()
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	if _, err := w.Write([]byte("BT /F1 12 Tf (seen by " + listTerm + ") Tj ET")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	body := hex.EncodeToString(z.Bytes()) + ">"
	b := fmt.Appendf(nil, "1 0 obj << /Length %d /Filter [/ASCIIHexDecode /FlateDecode] >> stream\n%s\nendstream\nendobj\n", len(body), body)
	if header {
		b = append([]byte("%PDF-1.7\n"), b...)
	}
	if len(b)%2 == 1 {
		b = append(b, '\n')
	}
	if bytes.IndexByte(b, 0) >= 0 || bytes.Contains(b, []byte(listTerm)) {
		t.Fatal("the filtered PDF holds a zero byte or its term in the clear")
	}
	return b
}

// TestAnASCIIFilteredPDFLabeledTextIsUnsearchable guards a PDF labeled
// text/plain whose streams are ASCII filtered: it holds no zero byte, so
// only its signature or its filtered streams show it is not text, and it
// is held as list_unsearchable whether it starts with its header, has none,
// or is a zip or gzip under a text label; a text that only names a filter
// in words, with no stream, is searched and passes.
func TestAnASCIIFilteredPDFLabeledTextIsUnsearchable(t *testing.T) {
	long := append(bytes.Repeat([]byte("plain words "), 4000), asciiFilteredPDF(t, false)...)
	docs := map[string][]byte{
		"with its header": asciiFilteredPDF(t, true),
		"without one":     asciiFilteredPDF(t, false),
		"past a chunk":    long,
		"a zip":           []byte("PK\x03\x04plainwords"),
		"a gzip":          []byte("\x1f\x8bplainwords"),
	}
	for name, doc := range docs {
		path := writeFile(t, el{0x00420011, "OB", doc}, el{0x00420012, "LO", "text/plain"})
		rep, err := run(t, path, listNeedle(t))
		var res *Residual
		if !errors.As(err, &res) || !slices.ContainsFunc(rep.Findings, func(f Finding) bool { return f.Kind == KindListUnsearchable }) {
			t.Errorf("%s: %v, findings %+v, want list_unsearchable", name, err, rep.Findings)
		}
	}
	words := []byte("the /Filter of a coffee machine needs a clean ")
	mustPass(t, writeFile(t, el{0x00420011, "OB", words}, el{0x00420012, "LO", "text/plain"}), listNeedle(t))
}

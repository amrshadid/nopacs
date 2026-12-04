// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/config"
	"github.com/amrshadid/go-dicom/filereader/attributes"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// TestDelimiterAfterAnInvalidByteInATwoByteSetReadsAlike guards the
// reading of malformed ISO 2022 values (PS3.5 6.1.2.5.3): ESC $ B shifts
// into JIS X 0208, a byte that set does not accept follows (one character
// there), then a delimiter that returns the rest to the base (PS3.5
// 6.1.3: LF, then a caret; TAB; CR after a whole character), then a name.
// The delimiter stands at an odd distance from the run's first character,
// so a scan stepping two bytes at a time misses it and reads the name in
// the two-byte set, while the check's chunked reader, stepping by the
// decoder's character length, reads it in the base: a viewer and the
// check would read two texts. The library's scan steps by character
// length too, so the whole value reads the name in the base, the chunked
// reading equals it with the value placed at every offset around the end
// of the reader's first chunk, and the whole check finds the name.
func TestDelimiterAfterAnInvalidByteInATwoByteSetReadsAlike(t *testing.T) {
	ctx := config.WithLogger(context.Background(), slog.New(slog.DiscardHandler))
	cs := `\ISO 2022 IR 87`
	enc := sourceEncodings(&cs)
	l, problems := profile.CompileTextLists([]profile.TextList{{Name: "staff", Version: 1, Terms: []string{"Zorbulax"}}})
	if problems != nil {
		t.Fatal(problems)
	}
	for _, malformed := range []string{"\x1b$B\xff\n^ZORBULAX", "\x1b$B\xff\tZORBULAX", "\x1b$B\x30\x21\xff\rZORBULAX"} {
		whole := attributes.DecodeTextWithContext(ctx, "LO", []byte(malformed), enc)
		if !strings.HasSuffix(whole, "ZORBULAX") {
			t.Errorf("%q: the library reads %q, not the name in the base after the delimiter", malformed, whole)
			continue
		}
		for lead := decodeChunk - 12; lead <= decodeChunk+2; lead++ {
			v := []byte(strings.Repeat("a", lead) + malformed + " " + strings.Repeat("b ", 150_000))
			if len(v)%2 == 1 {
				v = append(v, ' ')
			}
			space := false
			want := string(foldString(nil, profile.NFC(attributes.DecodeTextWithContext(ctx, "LO", v, enc)), &space))
			got, err := io.ReadAll(newDecodeReader(ctx, bytes.NewReader(v), enc))
			if err != nil || string(got) != want {
				t.Fatalf("%q lead %d: the chunked reading differs from the library's whole reading (%v)", malformed, lead, err)
			}
			path := writeFile(t, el{0x00080005, "CS", cs}, el{0x00110010, "LO", "ACME 1.0"}, el{privateOW, "OB", v})
			_, err = New(Options{}).checkPath(t, context.Background(), path, engine.Needles{{Kind: engine.NeedleList, Lists: l}}, &cs)
			var res *Residual
			if !errors.As(err, &res) || res.First.Kind != KindListTerm {
				t.Fatalf("%q lead %d: the name after the delimiter is not found: %v", malformed, lead, err)
			}
		}
	}
}

// TestDecodeReaderAgreesWithTheWholeDecodeOnEscapeFloods guards the text
// the check searches a long value in against the library's decode of the
// whole value (what a viewer shows): values of random bytes with escape
// sequences, known and unknown, delimiters and multi-byte lead bytes mixed
// in at a high density, in the sets that switch or hold multi-byte text
// (GB 18030, GBK, UTF-8, ISO_IR 13, 100, 192 and the ISO 2022 sets), must
// read as the same folded text however the reader cuts them into chunks. A
// difference would let a name be decoded one way by the check and another
// by a viewer.
func TestDecodeReaderAgreesWithTheWholeDecodeOnEscapeFloods(t *testing.T) {
	ctx := config.WithLogger(context.Background(), slog.New(slog.DiscardHandler))
	pieces := [][]byte{
		[]byte("\x1b$B"), []byte("\x1b(B"), []byte("\x1b(J"), []byte("\x1b)I"), []byte("\x1b$)C"), []byte("\x1b$)A"),
		[]byte("\x1b$(D"), []byte("\x1b-A"), []byte("\x1b-F"), []byte("\x1b-L"), []byte("\x1b$)B"), []byte("\x1bZ"),
		[]byte("\n"), []byte("\r"), []byte("\t"), []byte("\f"),
		[]byte("\xb0\xa1"), []byte("\xc3\xa9"), []byte("\xc9\xbd"), []byte("\x30\x21"),
		[]byte("ab"), []byte("  "), []byte("na"), []byte("me"),
		// A byte no two-byte set of ISO 2022 accepts, alone or before a
		// delimiter, so the delimiter falls at an odd distance from the
		// escape: the decoder must step over it a character at a time.
		[]byte("\xff"), []byte("\x80\n^"), []byte("\x1b$B\xff\n^"),
	}
	sets := []string{
		"GB18030", "GBK", "ISO_IR 192", "ISO_IR 13", "ISO_IR 100", "ISO_IR 126",
		`ISO 2022 IR 100\ISO 2022 IR 87`, `\ISO 2022 IR 87\ISO 2022 IR 159`, `ISO 2022 IR 13\ISO 2022 IR 87`,
		`ISO 2022 IR 6\ISO 2022 IR 149`, `ISO 2022 IR 6\ISO 2022 IR 58`, `ISO 2022 IR 126\ISO 2022 IR 100`,
	}
	for seed := uint64(1); seed <= 1; seed++ {
		rng := rand.New(rand.NewPCG(seed, 11)) //nolint:gosec // G404: test data, not a secret.
		for _, cs := range sets {
			enc := sourceEncodings(&cs)
			for round := range 4 {
				var b bytes.Buffer
				// Past two chunks, so the reader cuts them.
				for b.Len() < 3*decodeChunk+round*1000 {
					b.Write(pieces[rng.IntN(len(pieces))])
				}
				text := b.Bytes()
				space := false
				want := string(foldString(nil, profile.NFC(attributes.DecodeTextWithContext(ctx, "LO", text, enc)), &space))
				got, err := io.ReadAll(newDecodeReader(ctx, bytes.NewReader(text), enc))
				if err != nil || string(got) != want {
					at := 0
					for at < min(len(got), len(want)) && got[at] == want[at] {
						at++
					}
					t.Errorf("%q seed %d round %d: read %d bytes (%v), want %d; first difference at %d", cs, seed, round, len(got), err, len(want), at)
				}
			}
		}
	}
}

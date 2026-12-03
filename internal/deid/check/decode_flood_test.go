package check

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"math/rand/v2"
	"testing"

	"github.com/amrshadid/go-dicom/config"
	"github.com/amrshadid/go-dicom/filereader/attributes"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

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

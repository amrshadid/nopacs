// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// TestLongValueAfterInvalidBytesIsCutWhereTheDecoderCuts guards the cut of a
// long value of unknown kind, read as a stream in chunks, against bytes the
// decoder of its character set does not accept. A chunk cut where a table of
// widths by lead byte puts it, after such bytes, falls inside a character
// the decoder reads whole: the pieces decode to other text than the whole,
// and a name kept in the value is not found. Each invalid run (a lead byte
// with a second byte outside the trail range, a four-byte form whose third
// byte is not a digit) is followed by a name placed so that it begins at
// every offset around the end of the first chunk; the text the reader gives
// is the decoder's text of the whole value, and the name is found.
func TestLongValueAfterInvalidBytesIsCutWhereTheDecoderCuts(t *testing.T) {
	ctx := config.WithLogger(context.Background(), slog.New(slog.DiscardHandler))
	cases := []struct {
		cs, enc, name string
		invalid       []string
	}{
		{"GB18030", "GB18030", "\xfc\x64\x81\x30\x87\x37\xa8\xa6",
			[]string{"\xf6\x0f", "\xfe\x30\x30", "\xf6\x39\x30", "\x81\x39\x30", "\x81\x30\x20\x20"}},
		{"ISO 2022 IR 149", "EUC-KR", "\xb0\xa1\xb0\xa1\xb0\xa1",
			[]string{"\xb0\x20", "\xfe\x0f", "\x81\x30"}},
		{"ISO_IR 13", "Shift_JIS", "\xe0\x40\x82\xa0\x82\xa2",
			[]string{"\x81\x20", "\xfc\x20", "\xe0\x0f", "\x9f\x7f"}},
	}
	for _, c := range cases {
		encs := sourceEncodings(&c.cs)
		if len(encs) == 0 || encs[0] != c.enc {
			t.Fatalf("%q reads as %v, want %s", c.cs, encs, c.enc)
		}
		want := attributes.DecodeTextWithContext(ctx, "LO", []byte(c.name), encs)
		l, problems := profile.CompileTextLists([]profile.TextList{{Name: "staff", Version: 1, Terms: []string{want}}})
		if problems != nil {
			t.Fatal(problems)
		}
		for _, bad := range c.invalid {
			t.Run(fmt.Sprintf("%s %x", c.enc, bad), func(t *testing.T) {
				for lead := decodeChunk - len(bad) - 6; lead <= decodeChunk-len(bad)+2; lead++ {
					v := []byte(strings.Repeat("a", lead) + bad + c.name + " " + strings.Repeat("b ", 150_000))
					if len(v)%2 == 1 {
						v = append(v, ' ')
					}
					space := false
					whole := string(foldString(nil, profile.NFC(attributes.DecodeTextWithContext(ctx, "LO", v, encs)), &space))
					if !strings.Contains(attributes.DecodeTextWithContext(ctx, "LO", v, encs), want) {
						t.Fatalf("lead %d: the decoder does not read the name in the value: the case guards nothing", lead)
					}
					got, err := io.ReadAll(newDecodeReader(ctx, bytes.NewReader(v), encs))
					if err != nil || string(got) != whole {
						t.Fatalf("lead %d: the reader's text differs from the decoder's (%v)", lead, err)
					}
					path := writeFile(t, el{0x00080005, "CS", c.cs}, el{0x00110010, "LO", "ACME 1.0"}, el{privateOW, "OB", v})
					cs := c.cs
					_, err = New(Options{}).checkPath(t, context.Background(), path, engine.Needles{{Kind: engine.NeedleList, Lists: l}}, &cs)
					var res *Residual
					if !errors.As(err, &res) || res.First.Path != "00111003" {
						t.Fatalf("lead %d: the name after the invalid bytes is not found: %v", lead, err)
					}
				}
			})
		}
	}
}

// TestCharacterLengthCuts guards how the reader cuts a chunk against the
// library's answer for each kind of result: a character cut by the chunk's
// end (-1) ends the usable part before it, and a byte of an encoding the
// library does not decode (0) is stepped over, never looped on.
func TestCharacterLengthCuts(t *testing.T) {
	d := &decodeReader{base: "HZ-GB-2312"}
	if got := d.lastCut([]byte("ab cd")); got != 3 {
		t.Errorf("an encoding of unknown widths cuts after the last byte of 0x20 or less: %d, want 3", got)
	}
	if got := d.lastCut([]byte("abcd")); got != 0 {
		t.Errorf("an encoding of unknown widths with no place to cut: %d, want 0", got)
	}
	d = &decodeReader{base: "GB18030"}
	if got := d.lastCut([]byte("ab\xb0")); got != 2 {
		t.Errorf("a character cut by the chunk's end: %d, want 2", got)
	}
	if got := d.lastCut([]byte("ab\x81\x30\x87")); got != 2 {
		t.Errorf("a four-byte character cut by the chunk's end: %d, want 2", got)
	}
}

// TestDecodeReaderReadsInvalidBytesAsTheDecoderDoes guards decodeReader
// against bytes a multi-byte decoder does not accept: values of 150,000
// bytes, many chunks long, built of valid characters, ASCII and invalid
// sequences in a fixed pseudo-random order, are read as the decoder reads
// the whole value, whatever the offset where the first chunk ends falls on.
func TestDecodeReaderReadsInvalidBytesAsTheDecoderDoes(t *testing.T) {
	ctx := config.WithLogger(context.Background(), slog.New(slog.DiscardHandler))
	for _, c := range []struct {
		cs     string
		tokens []string
	}{
		{"GB18030", []string{"a", " ", "ab", "\xb0\xa1", "\xd5\xc5", "\xfc\x64", "\x81\x30\x87\x37", "\xa8\xa6",
			"\xf6\x0f", "\x81", "\xfe", "\x81\x30", "\x81\x30\x20", "\x81\x35\xfe", "\xfe\x39\x81\x30", "\x80", "\xff", "\xf6\x0f\xfc\x64"}},
		{"ISO_IR 13", []string{"a", " ", "ab", "\x82\xa0", "\xe0\x40", "\xb1", "\x81", "\x81\x20", "\xfc\x20", "\xe0\x0f",
			"\x9f\x7f", "\xa0", "\xfd", "\xff", "\xf6\x0f\xfc\x64"}},
		{"ISO 2022 IR 149", []string{"a", " ", "\xb0\xa1", "\xb0\x20", "\xfe\x0f", "\x81\x30", "\x81", "\xff", "\xf6\x0f\xfc\x64"}},
	} {
		encs := sourceEncodings(&c.cs)
		for seed := uint64(1); seed <= 8; seed++ {
			r := rand.New(rand.NewPCG(seed, 7)) //nolint:gosec // G404: test data, not a secret.
			var v []byte
			for len(v) < 150_000 {
				v = append(v, c.tokens[r.IntN(len(c.tokens))]...)
			}
			space := false
			want := string(foldString(nil, profile.NFC(attributes.DecodeTextWithContext(ctx, "LO", v, encs)), &space))
			got, err := io.ReadAll(newDecodeReader(ctx, bytes.NewReader(v), encs))
			if err != nil || string(got) != want {
				at := 0
				for at < min(len(got), len(want)) && got[at] == want[at] {
					at++
				}
				t.Errorf("%s seed %d: decoded %d bytes (%v), want %d; first difference at %d", c.cs, seed, len(got), err, len(want), at)
			}
		}
	}
}

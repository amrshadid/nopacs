// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testDefacing is the defacing method the tests' defaced files record.
const testDefacing = "NoPACs defacing, MNI ICBM152 2009c"

// recordVersion compiles the tests' basic profile with extra header rules
// and pixel rules under the tests' keys, naming ref in the method record.
func recordVersion(t *testing.T, ref tenant.ProfileRef, rules []*v1.ProfileRule, pixels ...*v1.PixelRule) *engine.Engine {
	t.Helper()
	doc := pixelDoc(pixels...)
	doc.Rules = append(doc.Rules, rules...)
	v, err := profile.New(ref.Name, ref.Version, doc, profile.Shipped())
	if err != nil {
		t.Fatal(err)
	}
	en, err := engine.New(v.Expanded(), testDeidKeys, engine.Options{Method: ref.String()})
	if err != nil {
		t.Fatal(err)
	}
	return en
}

// datasetOf reads a file's data set.
func datasetOf(t *testing.T, b []byte) *dataset.Dataset {
	t.Helper()
	h, err := header.ReadWithin(bytes.NewReader(b), int64(len(b)), header.MaxHeader)
	if err != nil {
		t.Fatal(err)
	}
	ds, _, _, err := h.Dataset(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

// codeValues are the code values of a file's De-identification Method Code
// Sequence, in order.
func codeValues(ds *dataset.Dataset) []string {
	var out []string
	for _, c := range methodCodes(ds) {
		out = append(out, c.Value)
	}
	return out
}

// defacingOf is a DefacingMethod that names method for every series.
func defacingOf(method string) func(context.Context, string) (string, error) {
	return func(context.Context, string) (string, error) { return method, nil }
}

// TestTightenFileKeepsTheDefacingRecord guards the record of a defaced
// file a re-run rewrites for its header alone: the newer version's run
// writes its own method record, which knows nothing of the face removed,
// and the revision must still say so (PS3.15 E.1.1, E.3.2): the Clean
// Recognizable Visual Features code and the defacing method's value stay,
// after the newer version's own, as a reception under it records them. A
// file whose defacing method the series' record does not name, or names
// otherwise, is held and not written.
func TestTightenFileKeepsTheDefacingRecord(t *testing.T) {
	older := tightenEngine(t, pixelsV1)
	newer := tightenEngine(t, pixelsV2, tightenRule("kvp", "KVP", removeAction))
	defaced := rewrite(t, archivedByV1(t, older), "", func(ds *dataset.Dataset) {
		if err := engine.RecordDefacing(ds, testDefacing, nil); err != nil {
			t.Fatal(err)
		}
	})
	o := tightenOptions()
	o.DefacingMethod = defacingOf(testDefacing)
	got, err := TightenFile(t.Context(), newer, older, defaced, engine.Reception{}, o)
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	ds := datasetOf(t, got.Written)
	if !engine.Defaced(ds) {
		t.Errorf("the revision no longer records its face removed: codes %v", codeValues(ds))
	}
	values := methodValues(ds)
	if len(values) == 0 || values[len(values)-1] != testDefacing || !slices.Contains(values, pixelsV2.String()) {
		t.Errorf("De-identification Method %q, want the newer version's record then %q", values, testDefacing)
	}
	codes := codeValues(ds)
	if len(codes) == 0 || codes[len(codes)-1] != anonymize.MethodCleanRecognizableVisualFeatures.Code().Value {
		t.Errorf("codes %v, want the defacing code last", codes)
	}
	for _, c := range []struct {
		name string
		o    func(*TightenOptions)
	}{
		{"no catalog record", func(o *TightenOptions) { o.DefacingMethod = nil }},
		{"no method", func(o *TightenOptions) { o.DefacingMethod = defacingOf("") }},
		{"another method", func(o *TightenOptions) { o.DefacingMethod = defacingOf("another defacing") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := tightenOptions()
			c.o(&o)
			got, err := TightenFile(t.Context(), newer, older, defaced, engine.Reception{}, o)
			if err != nil || got.Hold == nil || got.Written != nil {
				t.Fatalf("hold %+v written %v err %v", got.Hold, got.Written != nil, err)
			}
			if got.Hold.Reason != tenant.QuarantineDeidFailed || got.Hold.Details["cause"] != TightenDefacingRecord {
				t.Errorf("held %s %v, want deid_failed %s", got.Hold.Reason, got.Hold.Details, TightenDefacingRecord)
			}
		})
	}
}

// TestTightenFileKeepsTheCleanPixelDataRecord guards the record of a file
// whose pixels the older version filled, rewritten by a newer version that
// changes only its header: the fill stays in the pixels, so the revision
// keeps the Clean Pixel Data Option's code (113101, PS3.15 E.3.1) where a
// fill records it, after the Basic Profile's, its meaning among the
// values of De-identification Method, and Burned In Annotation NO; the
// rest is the newer version's own record.
func TestTightenFileKeepsTheCleanPixelDataRecord(t *testing.T) {
	older := recordVersion(t, pixelsV1, nil, fillRule())
	newer := recordVersion(t, pixelsV2, []*v1.ProfileRule{tightenRule("echo", "EchoTime", removeAction)})
	archived := archivedBy(t, older, corpus(t, "MR_small.dcm"))
	clean := profile.CleanPixelDataCode()
	if !slices.Contains(codeValues(datasetOf(t, archived)), clean.Value) {
		t.Fatal("the older version's fill recorded no Clean Pixel Data code")
	}
	got, err := TightenFile(t.Context(), newer, older, archived, engine.Reception{}, tightenOptions())
	if err != nil || got.Hold != nil || got.Written == nil {
		t.Fatalf("hold %+v written %v err %v", got.Hold, got.Written != nil, err)
	}
	ds := datasetOf(t, got.Written)
	codes := codeValues(ds)
	want := []string{anonymize.MethodBasicProfile.Code().Value, clean.Value}
	if len(codes) < 2 || !slices.Equal(codes[:2], want) {
		t.Errorf("codes %v, want %v first", codes, want)
	}
	values := methodValues(ds)
	if !slices.Contains(values, clean.Meaning) || !slices.Contains(values, pixelsV2.String()) || slices.Contains(values, pixelsV1.String()) {
		t.Errorf("De-identification Method %q, want the newer version's record with the Clean Pixel Data meaning", values)
	}
	if bia := dsUID(ds, tag.Tag(burnedInTag)); bia != "NO" {
		t.Errorf("Burned In Annotation %q, want NO", bia)
	}
	if !strings.EqualFold(dsUID(ds, tag.New(0x0012, 0x0062)), "YES") {
		t.Error("Patient Identity Removed is not YES")
	}
}

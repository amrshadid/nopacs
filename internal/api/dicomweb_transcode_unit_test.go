// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestAnswerOfDecidesHowAnInstanceIsAnswered guards answerOf, the decision
// of a retrieve of instances: an instance in a syntax the request accepts is
// sent as stored, one it does not is converted without loss into the first
// syntax the request names that a coder writes, one with no such syntax is
// left out (never made lossy), and one past transcode.max-bytes, by its
// stored bytes or its pixels decoded, is left out for its size.
func TestAnswerOfDecidesHowAnInstanceIsAnswered(t *testing.T) {
	const (
		rle   = "1.2.840.10008.1.2.5"
		evr   = "1.2.840.10008.1.2.1"
		jpeg  = "1.2.840.10008.1.2.4.50"
		jls   = "1.2.840.10008.1.2.4.80"
		limit = 1 << 20
	)
	for _, c := range []struct {
		name          string
		want          dicomweb.InstanceWant
		stored        string
		length, pixel int64
		kind          answerKind
		target        string
	}{
		{"any syntax is as stored", dicomweb.InstanceWant{Any: true}, rle, 10, 10, answerStored, rle},
		{"an accepted syntax is as stored", dicomweb.InstanceWant{Syntaxes: []string{rle}}, rle, 10, 10, answerStored, rle},
		{"decoded for Explicit VR Little Endian", dicomweb.InstanceWant{Syntaxes: []string{evr}}, rle, 10, 100, answerConverted, evr},
		{"the first syntax a coder writes", dicomweb.InstanceWant{Syntaxes: []string{jpeg, jls}}, rle, 10, 100, answerConverted, jls},
		{"a lossy syntax alone is never a target", dicomweb.InstanceWant{Syntaxes: []string{jpeg}}, rle, 10, 100, answerLeft, ""},
		{"a lossy instance is not compressed again", dicomweb.InstanceWant{Syntaxes: []string{jls}}, jpeg, 10, 100, answerLeft, ""},
		{"a lossy instance is decoded", dicomweb.InstanceWant{Syntaxes: []string{evr}}, jpeg, 10, 100, answerConverted, evr},
		{"stored bytes past the bound", dicomweb.InstanceWant{Syntaxes: []string{evr}}, rle, limit + 1, 100, answerTooLarge, ""},
		{"pixels decoded past the bound", dicomweb.InstanceWant{Syntaxes: []string{evr}}, rle, 10, limit + 1, answerTooLarge, ""},
		{"too large but stored as accepted", dicomweb.InstanceWant{Syntaxes: []string{rle}}, rle, limit + 1, limit + 1, answerStored, rle},
	} {
		kind, target := answerOf(c.want, c.stored, c.length, c.pixel, limit)
		if kind != c.kind || target != c.target {
			t.Errorf("%s: answered %d with %q, want %d with %q", c.name, kind, target, c.kind, c.target)
		}
	}
}

// TestTranscodedDetailListsSyntaxesSorted guards the audit detail of a
// retrieve that converted instances: each syntax with how many went in it,
// in the order of the UIDs, so two runs of the same request read the same.
func TestTranscodedDetailListsSyntaxesSorted(t *testing.T) {
	got := transcodedDetail(map[string]int{"1.2.840.10008.1.2.5": 1, "1.2.840.10008.1.2.1": 3})
	if want := "1.2.840.10008.1.2.1=3,1.2.840.10008.1.2.5=1"; got != want {
		t.Errorf("detail %q, want %q", got, want)
	}
}

// TestThumbnailCandidatesAreTriedSmallestSlideLevelFirst guards the choice
// of the picture a series' thumbnail stands for: of a whole slide image, the
// level with the fewest pixels first, so a thumbnail is made within the
// decode bound however large the slide, and a label or overview (not tiled)
// never; of any other series the middle instance first, then the rest in
// order.
func TestThumbnailCandidatesAreTriedSmallestSlideLevelFirst(t *testing.T) {
	level := func(name string, decoded int64, tiled bool) thumbnailCandidate {
		return thumbnailCandidate{row: instanceRow{held: tenant.SeriesInstance{SOPInstanceUID: name}}, decoded: decoded, tiled: tiled}
	}
	names := func(cs []thumbnailCandidate) string {
		var out []string
		for _, c := range cs {
			out = append(out, c.row.held.SOPInstanceUID)
		}
		return strings.Join(out, ",")
	}
	slide := []thumbnailCandidate{level("base", 1<<34, true), level("label", 1<<20, false), level("half", 1<<32, true), level("eighth", 1<<28, true)}
	if got := names(orderThumbnailCandidates(slide)); got != "eighth,half,base" {
		t.Errorf("slide levels tried %s, want eighth,half,base", got)
	}
	stack := []thumbnailCandidate{level("a", 10, false), level("b", 10, false), level("c", 10, false), level("d", 10, false), level("e", 10, false)}
	if got := names(orderThumbnailCandidates(stack)); got != "c,a,b,d,e" {
		t.Errorf("a stack tried %s, want the middle first: c,a,b,d,e", got)
	}
}

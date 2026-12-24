// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// many returns n values of v, as one multi-valued key.
func many(v string, n int) string { return strings.TrimSuffix(strings.Repeat(v+`\`, n), `\`) }

// TestAKeyPastItsBoundsIsRefused guards the bounds of a C-FIND's keys, the
// condition language's (64 values, 1024 bytes a value): a key past them is
// refused before a row is read, whoever matches it (the search, the DICOM
// library alone for a fuzzy name or a count) and whatever level it is of,
// with a comment that names the attribute and what is wrong, never one that
// asks to try again what will never be answered.
func TestAKeyPastItsBoundsIsRefused(t *testing.T) {
	fuzzy, relational := Agreed{FuzzyNames: true}, Agreed{Relational: true}
	for _, c := range []struct {
		name, level string
		keys        map[uint32]string
		agreed      Agreed
		comment     string
	}{
		{"a million fuzzy names", "STUDY", map[uint32]string{tagPatientName: many("Roe^Ann", 1_000_000)}, fuzzy, "PatientName: more than 64 values"},
		{"65 fuzzy names", "STUDY", map[uint32]string{tagPatientName: many("Roe^Ann", 65)}, fuzzy, "PatientName: more than 64 values"},
		{"70 names", "STUDY", map[uint32]string{tagPatientName: many("Roe^Ann", 70)}, Agreed{}, "PatientName: more than 64 values"},
		{"a long fuzzy name", "STUDY", map[uint32]string{tagPatientName: strings.Repeat("a", 1025)}, fuzzy, "PatientName: a value longer than 1024 bytes"},
		{"a long description", "STUDY", map[uint32]string{tagStudyDescription: strings.Repeat("a", 1025)}, Agreed{}, "StudyDescription: a value longer than 1024 bytes"},
		{"counts, matched on the row alone", "STUDY", map[uint32]string{tagNumberOfStudyRelatedSeries: many("1", 65)}, Agreed{}, "NumberOfStudyRelatedSeries: more than 64 values"},
		{"101 UIDs", "STUDY", map[uint32]string{tagStudyInstanceUID: many("1.2", 101)}, Agreed{}, "StudyInstanceUID: more than 100 values"},
		{"names of the level above", "SERIES", map[uint32]string{tagStudyInstanceUID: "1.2", tagPatientName: many("Roe^Ann", 70)}, Agreed{}, "PatientName: more than 64 values"},
		{"a key of a level below", "STUDY", map[uint32]string{tagStudyInstanceUID: "", tagSeriesDescription: many("a", 65)}, relational, "SeriesDescription: more than 64 values"},
		{"two keys past the bound together", "STUDY", map[uint32]string{tagStudyDescription: many("a", 40), 0x00200010: many("b", 40)}, Agreed{}, "too many values in all; ask for fewer in one query"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := &fakeStore{studies: 20}
			r := agreedFind(t, c.level, c.keys, c.agreed)
			err := runService(t, st, 1).Find(t.Context(), r, func(*dataset.Dataset, bool) error { return nil })
			var ref *Refusal
			if !errors.As(err, &ref) || ref.Status != StatusUnableToProcess || !strings.HasPrefix(ref.Comment, c.comment) || len(ref.Comment) > 64 {
				t.Errorf("ends %v, want C000 %q of at most 64 characters (PS3.5 6.2, LO)", err, c.comment)
			}
			if st.searches != 0 {
				t.Errorf("searched %d times before it was refused", st.searches)
			}
		})
	}
	// At the bounds a query is answered: 64 fuzzy names of two components
	// narrow the search by more comparisons than one condition holds, so
	// they are matched on the rows alone.
	st := &fakeStore{studies: 1}
	var names []string
	for i := range 64 {
		names = append(names, "Roe"+strings.Repeat("a", i)+"^Ann"+strings.Repeat("b", i))
	}
	if err := runService(t, st, 1).Find(t.Context(), agreedFind(t, "STUDY", map[uint32]string{tagPatientName: strings.Join(names, `\`)}, fuzzy),
		func(*dataset.Dataset, bool) error { return nil }); err != nil || st.searches == 0 {
		t.Errorf("64 fuzzy names: %v after %d searches, want an answer", err, st.searches)
	}
}

// TestACancelEndsAFindAtItsRow guards that a C-CANCEL, or a requestor gone,
// ends a C-FIND at the row being matched, not at the end of the page read.
func TestACancelEndsAFindAtItsRow(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	answers := 0
	err := runService(t, &fakeStore{studies: 100}, 1).Find(ctx, findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: ""}),
		func(*dataset.Dataset, bool) error { answers++; cancel(); return nil })
	if answers != 1 || !errors.Is(err, context.Canceled) {
		t.Errorf("%d answers after the cancel and %v, want 1 and the cancel", answers, err)
	}
}

// TestAMalformedTimeOfAPeriodIsRefused guards the time of a combined date
// and time (PS3.4 C.2.2.2.5.4): one that is no time is refused A900 as it is
// alone, never answered with no match, which reads as an empty archive.
func TestAMalformedTimeOfAPeriodIsRefused(t *testing.T) {
	for _, v := range []string{"1-2", "220-230", "xx-yy", "2200-1"} {
		for _, a := range []Agreed{{}, {CombinedDateTime: true}} {
			err := runService(t, &fakeStore{studies: 1}, 1).Find(t.Context(),
				agreedFind(t, "STUDY", map[uint32]string{tagStudyDate: "20240101-20240102", tagStudyTime: v}, a),
				func(*dataset.Dataset, bool) error { return nil })
			var ref *Refusal
			if !errors.As(err, &ref) || ref.Status != StatusIdentifierDoesNotMatch || !strings.HasPrefix(ref.Comment, "StudyTime") {
				t.Errorf("%q with %+v ends %v, want A900 naming StudyTime", v, a, err)
			}
		}
	}
	err := runService(t, &fakeStore{studies: 1}, 1).Find(t.Context(),
		agreedFind(t, "STUDY", map[uint32]string{tagStudyDate: "20240101-", tagStudyTime: "220-"}, Agreed{CombinedDateTime: true}),
		func(*dataset.Dataset, bool) error { return nil })
	var ref *Refusal
	if !errors.As(err, &ref) || ref.Status != StatusIdentifierDoesNotMatch {
		t.Errorf("an open range from 220 ends %v, want A900", err)
	}
}

// TestModalityBelowAStudyIsOfTheSeriesAsked guards a relational query of
// studies by Modality and another key of the series (PS3.4 C.4.1.3.2.1): one
// series holds both, so Modality is not read as the study's Modalities in
// Study, which any series of it satisfies. Without the negotiation it still
// is, as viewers that send it mean.
func TestModalityBelowAStudyIsOfTheSeriesAsked(t *testing.T) {
	for _, c := range []struct {
		agreed Agreed
		keys   map[uint32]string
		want   string
	}{
		{Agreed{Relational: true}, map[uint32]string{tagStudyInstanceUID: "", tagModality: "CT", tagSeriesDescription: "T1XMPRAGE"},
			`has series (Modality == "CT" and SeriesDescription == "T1XMPRAGE")`},
		{Agreed{Relational: true}, map[uint32]string{tagStudyInstanceUID: "", tagModality: "CT", tagModalitiesInStudy: "", tagSeriesDescription: "T1XMPRAGE"},
			`has series (Modality == "CT" and SeriesDescription == "T1XMPRAGE")`},
		{Agreed{}, map[uint32]string{tagStudyInstanceUID: "", tagModality: "CT"}, `has series (Modality == "CT")`},
	} {
		st := &fakeStore{}
		if err := runService(t, st, 1).Find(t.Context(), agreedFind(t, "STUDY", c.keys, c.agreed), func(*dataset.Dataset, bool) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if len(st.conditions) != 1 || strings.ReplaceAll(st.conditions[0], "series.modality", "Modality") != c.want {
			t.Errorf("%v searched %q, want %q", c.agreed, st.conditions, c.want)
		}
	}
}

// TestAParentsTextDeclaresItsCharacterSet guards the answer of a series
// query that asks a key of the study (PS3.4 C.4.1.1.3.2): its text is UTF-8,
// and Specific Character Set says so, or a viewer reads it as its own
// default; one of ASCII alone declares none.
func TestAParentsTextDeclaresItsCharacterSet(t *testing.T) {
	for value, want := range map[string]string{"Épreuve cérébrale": "ISO_IR 192", "BRAIN": ""} {
		answer := dataset.NewDataset()
		id := prepared{aside: []asideKey{{tag: tagStudyDescription}}}
		id.answerAside(answer, candidate{tagStudyDescription: value})
		got, _ := textValue(answer, uint32(tag.New(0x0008, 0x0005)))
		if got != want {
			t.Errorf("an answer holding %q declares %q, want %q", value, got, want)
		}
	}
}

// buildingStore is a store whose images' rows are still being filled: a
// search that reads them is refused as one that cannot be served yet.
type buildingStore struct{ *fakeStore }

// Search refuses a condition on an image's attribute.
func (b buildingStore) Search(ctx context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	if strings.Contains(query.Print(q.Condition), "InstanceNumber") {
		return tenant.SearchResult{}, fault.New(fault.Precondition, "the attribute is being filled")
	}
	return b.fakeStore.Search(ctx, q)
}

// TestAnImageKeyStillBeingFilledIsMatchedOnTheRows guards a relational query
// of images by Instance Number on an archive whose rows of images are still
// being filled (after an upgrade): the search is not narrowed by it, and the
// query is answered from the series' own lines, not refused.
func TestAnImageKeyStillBeingFilledIsMatchedOnTheRows(t *testing.T) {
	st := buildingStore{&fakeStore{}}
	s := runService(t, st.fakeStore, 1)
	s.cfg.Store = func() (tenant.Pipeline, error) { return st, nil }
	if err := s.Find(t.Context(), agreedFind(t, "IMAGE", map[uint32]string{tagInstanceNumber: "6", tagModality: "MR"}, Agreed{Relational: true}),
		func(*dataset.Dataset, bool) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if want := `Modality == "MR"`; len(st.conditions) != 1 || st.conditions[0] != want {
		t.Errorf("searched %q, want %q", st.conditions, want)
	}
}

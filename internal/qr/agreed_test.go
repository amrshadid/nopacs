// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// The attributes the tests of agreed options name.
const (
	tagPatientName      uint32 = 0x00100010
	tagStudyTime        uint32 = 0x00080030
	tagStudyDescription uint32 = 0x00081030
)

// agreedFind is findRequest with what its association agreed to.
func agreedFind(t *testing.T, level string, keys map[uint32]string, a Agreed) Request {
	t.Helper()
	r := findRequest(t, level, keys)
	r.Agreed = a
	return r
}

// TestARelationalQueryIsNarrowedByEveryLevel guards a relational C-FIND
// (PS3.4 C.4.1.3.2.1): a query of series or images without its study, which
// is refused without the negotiation, is searched, narrowed by its keys of
// the levels above; and a key of a level below selects the studies with a
// series, and an image of that same series, that match.
func TestARelationalQueryIsNarrowedByEveryLevel(t *testing.T) {
	for _, c := range []struct {
		name, level string
		keys        map[uint32]string
		want        string
	}{
		{"series by the study's date and the patient", "SERIES",
			map[uint32]string{tagSeriesInstanceUID: "", tagStudyDate: "20240102", tagPatientID: "S1"},
			`has study (study.date = 2024-01-02) and has patient (patient.label == "S1")`},
		{"images by number, with its date", "IMAGE", map[uint32]string{tagSOPInstanceUID: "", tagInstanceNumber: "06", tagStudyDate: "20240102"},
			`has study (study.date = 2024-01-02) and has instance (InstanceNumber = 6)`},
		{"one image by class and number", "IMAGE", map[uint32]string{tagInstanceNumber: "6", tagSOPClassUID: "1.2.840.10008.5.1.4.1.1.4"},
			`has instance (SOPClassUID == "1.2.840.10008.5.1.4.1.1.4" and InstanceNumber = 6)`},
		{"images without a number", "IMAGE", map[uint32]string{tagInstanceNumber: `""`, tagModality: "MR"}, `Modality == "MR"`},
		{"images by modality", "IMAGE", map[uint32]string{tagSOPInstanceUID: "", tagModality: "MR"}, `Modality == "MR"`},
		{"one image by its UID", "IMAGE", map[uint32]string{tagSOPInstanceUID: "1.2.3.4"},
			`has instance (instance.sop_uid == "1.2.3.4")`},
		{"studies by a series below and an image of it", "STUDY",
			map[uint32]string{tagStudyInstanceUID: "", tagSeriesInstanceUID: "1.2.9", tagSOPInstanceUID: "1.2.9.1"},
			`has series (series.series_uid == "1.2.9" and has instance (instance.sop_uid == "1.2.9.1"))`},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := &fakeStore{}
			s := runService(t, st, 1)
			none := func(*dataset.Dataset, bool) error { return nil }
			if c.level != "STUDY" {
				var rel *matching.RelationalQueryError
				if err := s.Find(t.Context(), findRequest(t, c.level, c.keys), none); !errors.As(err, &rel) {
					t.Errorf("not agreed, the query ends %v, want a relational query's refusal", err)
				}
			}
			if err := s.Find(t.Context(), agreedFind(t, c.level, c.keys, Agreed{Relational: true}), none); err != nil {
				t.Fatal(err)
			}
			if len(st.conditions) != 1 || !sameTerms(st.conditions[0], c.want) {
				t.Errorf("searched %q, want %q", st.conditions, c.want)
			}
		})
	}
}

// sameTerms reports whether two printed "and" conditions hold the same
// terms, in any order.
func sameTerms(a, b string) bool {
	as, bs := strings.Split(a, " and "), strings.Split(b, " and ")
	if len(as) != len(bs) {
		return false
	}
	for _, x := range as {
		if !strings.Contains(b, strings.Trim(x, "()")) {
			return false
		}
	}
	return true
}

// TestAKeyBelowIsAnsweredEmpty guards the answer of a relational query of
// studies that holds keys of its series (PS3.4 C.4.1.3.2.1): each is
// returned with no value, since a study has many; the match is pending
// (FF00) when the search held it, and pending with a warning (FF01) when the
// archive keeps no value of it to match.
func TestAKeyBelowIsAnsweredEmpty(t *testing.T) {
	for _, c := range []struct {
		key      uint32
		value    string
		unserved bool
	}{{tagSeriesInstanceUID, "1.2.9", false}, {tagSeriesInstanceUID, "", false}, {0x00201209, "4", true}} {
		st := &fakeStore{studies: 1}
		s := runService(t, st, 1)
		n := 0
		err := s.Find(t.Context(), agreedFind(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", c.key: c.value}, Agreed{Relational: true}),
			func(ds *dataset.Dataset, unserved bool) error {
				n++
				if v, has := textValue(ds, c.key); !has || v != "" {
					t.Errorf("%08X=%q is answered %q (%v), want it empty", c.key, c.value, v, has)
				}
				if unserved != c.unserved {
					t.Errorf("%08X=%q: answered as unmatched %v, want %v", c.key, c.value, unserved, c.unserved)
				}
				return nil
			})
		if err != nil || n != 1 {
			t.Errorf("%08X=%q: %d answers, %v; want one", c.key, c.value, n, err)
		}
	}
}

// matchedOn reports whether a study row holds for a query's keys as agreed,
// by the same steps as a C-FIND's.
func matchedOn(t *testing.T, keys map[uint32]string, a Agreed, row candidate) bool {
	t.Helper()
	id, err := prepare(identifier(t, "STUDY", keys), matching.StudyRoot, matching.OperationFind, a)
	if err != nil {
		t.Fatal(err)
	}
	ks, _, err := keysOf(id.ds, a)
	if err != nil {
		t.Fatal(err)
	}
	_, times := pairedTimes(ks, nil)
	asked, err := exactPeriod(id.ds, ks, times)
	if err != nil {
		t.Fatal(err)
	}
	m, err := matching.Compile(asked, a.options())
	if err != nil {
		t.Fatal(err)
	}
	return m.MatchDataset(row.dataset())
}

// TestADateAndATimeAreOnePeriod guards combined date and time matching
// (PS3.4 C.2.2.2.5.4), what a viewer's "last hours" sends across midnight:
// the period from 22:00 to 02:00 of the next day holds a study at 23:30 and
// one at 00:30 and not one at noon. Without the
// negotiation each range is matched alone, and no time is both after 22:00
// and before 02:00. The search narrows by the dates and never by the times.
func TestADateAndATimeAreOnePeriod(t *testing.T) {
	keys := map[uint32]string{tagStudyInstanceUID: "", tagStudyDate: "20240101-20240102", tagStudyTime: "220000-020000"}
	for _, c := range []struct {
		date, clock string
		want        bool
	}{{"20240101", "233000", true}, {"20240102", "003000", true}, {"20240101", "220000", true}, {"20240101", "120000", false},
		{"20240102", "030000", false}, {"20240101", "", false}} {
		row := candidate{tagQueryRetrieveLevel: "STUDY", tagStudyInstanceUID: "1.2.3", tagStudyDate: c.date}
		row.set(tagStudyTime, c.clock)
		if got := matchedOn(t, keys, Agreed{CombinedDateTime: true}, row); got != c.want {
			t.Errorf("a study of %s %s: in the period %v, want %v", c.date, c.clock, got, c.want)
		}
		if c.clock != "" && matchedOn(t, keys, Agreed{}, row) {
			t.Errorf("not agreed, a study of %s %s matches both ranges", c.date, c.clock)
		}
	}
	st := &fakeStore{}
	if err := runService(t, st, 1).Find(t.Context(), agreedFind(t, "STUDY", keys, Agreed{CombinedDateTime: true}),
		func(*dataset.Dataset, bool) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if want := "study.date between 2024-01-01 and 2024-01-02"; len(st.conditions) != 1 || st.conditions[0] != want {
		t.Errorf("searched %q, want %q alone", st.conditions, want)
	}
}

// TestAPeriodHoldsItsEnds guards both ends of a combined date and time to
// the microsecond, as the search tables keep a time with the fraction its
// file wrote: a study at an end is in the period and one just past it is
// not; an end to the second is the whole of that second, as it is for a time
// matched alone; and a fraction is the time it writes, however many digits
// it has.
func TestAPeriodHoldsItsEnds(t *testing.T) {
	for _, c := range []struct {
		times, date, clock string
		want               bool
	}{
		{"132645.95-", "20240101", "132645.921", false},
		{"132645.95-", "20240101", "132645.949999", false},
		{"132645.95-", "20240101", "132645.95", true},
		{"132645.95-", "20240101", "132645.950001", true},
		{"132645.950000-", "20240101", "132645.95", true},
		{"132645.921-", "20240101", "132645.921", true},
		{"132645.921-", "20240101", "132645", false},
		{"132645-", "20240101", "132645", true},
		{"132645-", "20240101", "132645.921", true},
		{"132645-", "20240101", "132644.999999", false},
		{"1326-", "20240101", "132600", true},
		{"-132645.92", "20240102", "132645.92", true},
		{"-132645.92", "20240102", "132645.921", false},
		{"-132645.92", "20240102", "132645.5", true},
		{"-132645.921000", "20240102", "132645.921", true},
		{"-132645.921", "20240102", "132645", true},
		{"-132645", "20240102", "132645.921", true},
		{"-132645", "20240102", "132646", false},
		{"132645.95-020000.25", "20240102", "020000.25", true},
		{"132645.95-020000.25", "20240102", "020000.250001", false},
		{"132645.95-020000.25", "20240101", "132645.9", false},
	} {
		// The date's range has the form of the time's.
		lo, hi, _ := strings.Cut(c.times, "-")
		dates := "20240101-20240102"
		if lo == "" {
			dates = "-20240102"
		} else if hi == "" {
			dates = "20240101-"
		}
		row := candidate{tagQueryRetrieveLevel: "STUDY", tagStudyInstanceUID: "1.2.3", tagStudyDate: c.date, tagStudyTime: c.clock}
		if got := matchedOn(t, map[uint32]string{tagStudyDate: dates, tagStudyTime: c.times}, Agreed{CombinedDateTime: true}, row); got != c.want {
			t.Errorf("a study of %s %s in %s %s: %v, want %v", c.date, c.clock, dates, c.times, got, c.want)
		}
	}
}

// fuzzyNames are names as an archive holds them, with accents, several
// component groups, and letters that fold to more than one.
var fuzzyNames = []string{"Doe^John", "DÖE^JOHN", "John^Doe", "Doe^Jane^Q", "Dorn^Jo", "van der Berg^Jan", "Straße^Uwe", "O'Neil^Al",
	"Wang^XiaoDong=王^小東", "Kim^Hee=김^희", "Smith^Ann", "Smith", "^Doe", "_x^%y"}

// TestAFuzzyNameIsNeverNarrowedTooFar guards the condition a fuzzy name's
// search is narrowed by (PS3.4 C.2.2.2.1.1): every name the library's fuzzy
// matching takes holds for it, for family and given names swapped, accents,
// wildcards, spaces typed for "^", and another component group; and a key
// no beginning is sure of narrows nothing.
func TestAFuzzyNameIsNeverNarrowedTooFar(t *testing.T) {
	a := Agreed{FuzzyNames: true}
	narrowed := 0
	for _, c := range []struct {
		key     string
		matches []string
	}{
		{"doe^jo", []string{"Doe^John", "DÖE^JOHN", "John^Doe"}},
		{"John^Doe", []string{"Doe^John", "DÖE^JOHN", "John^Doe"}},
		{"DOE", []string{"Doe^John", "DÖE^JOHN", "John^Doe", "Doe^Jane^Q", "^Doe"}},
		{"john doe", []string{"Doe^John", "DÖE^JOHN", "John^Doe"}},
		{"van der berg", []string{"van der Berg^Jan"}},
		{"strasse^u", []string{"Straße^Uwe"}},
		{"王^小", []string{"Wang^XiaoDong=王^小東"}},
		{"기^희", []string{"Kim^Hee=김^희"}},
		{"*oe^j*", []string{"Doe^John", "DÖE^JOHN", "John^Doe", "Doe^Jane^Q"}},
		{"_x^%y", []string{"_x^%y"}},
		{"Smith^Ann", []string{"Smith^Ann"}},
	} {
		id, err := prepare(identifier(t, "STUDY", map[uint32]string{tagPatientName: c.key}), matching.StudyRoot, matching.OperationFind, a)
		if err != nil {
			t.Fatal(err)
		}
		keys, m, err := keysOf(id.ds, a)
		if err != nil {
			t.Fatal(err)
		}
		var p query.Node
		var served bool
		for _, k := range keys {
			if uint32(k.Tag()) == tagPatientName {
				p, _, served = search.FuzzyNameCondition(query.LevelSeries, tagPatientName, k.Values())
			}
		}
		if served {
			narrowed++
		}
		var got []string
		for _, name := range fuzzyNames {
			ds := dataset.NewDataset()
			_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagQueryRetrieveLevel), dataelem.CS, "STUDY"))
			_ = ds.Add(dataelem.NewDataElement(tag.Tag(tagPatientName), dataelem.PN, name))
			if !m.MatchDataset(ds) {
				continue
			}
			got = append(got, name)
			if !served {
				continue
			}
			// The search table holds each component group as a value.
			r, err := query.Eval(p, query.Input{Values: func(query.Field) ([]string, error) { return strings.Split(name, "="), nil }})
			if err != nil || r.Truth != query.True {
				t.Errorf("%q matches %q, which its search %s leaves out (%v)", c.key, name, query.Print(p), err)
			}
		}
		if strings.Join(got, "|") != strings.Join(c.matches, "|") {
			t.Errorf("%q matches %q, want %q", c.key, got, c.matches)
		}
	}
	if narrowed < 5 {
		t.Errorf("only %d of the names narrow their search, want those of two components", narrowed)
	}
	// A description is no name: it is matched as written whatever is agreed.
	if matchedOn(t, map[uint32]string{tagStudyDescription: "BRAIN"}, a, candidate{tagQueryRetrieveLevel: "STUDY", tagStudyDescription: "BRAINSTEM"}) {
		t.Error("a study description matches by its beginning")
	}
}

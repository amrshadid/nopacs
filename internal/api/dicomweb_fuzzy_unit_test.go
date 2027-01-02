// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// namedStore is a tenant's store of studies in the order of their ids, each
// of the same number of series, which hold the study's name.
type namedStore struct {
	tenant.Pipeline
	names    []string // of study i
	perStudy int
}

func (s *namedStore) Search(_ context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	var out tenant.SearchResult
	from, _ := strconv.Atoi(q.Page.Cursor)
	if q.Level == query.LevelStudy {
		for i := from; i < len(s.names) && len(out.Studies) < q.Page.Limit; i++ {
			out.Studies = append(out.Studies, tenant.CatalogStudy{ID: fmt.Sprint("st", i), StudyUID: fmt.Sprint("1.2.", i)})
		}
		if n := from + len(out.Studies); n < len(s.names) {
			out.Next = strconv.Itoa(n)
		}
		return out, nil
	}
	of := uidsIn(q.Condition)
	n := 0
	for i, name := range s.names {
		if len(of) > 0 && !slices.Contains(of, fmt.Sprint("1.2.", i)) {
			continue
		}
		for j := range s.perStudy {
			if n++; n <= from {
				continue
			}
			if len(out.Series) == q.Page.Limit {
				out.Next = strconv.Itoa(n - 1)
				return out, nil
			}
			out.Series = append(out.Series, tenant.CatalogSeries{ID: fmt.Sprint("se", i, ".", j), StudyID: fmt.Sprint("st", i)})
			out.Values = append(out.Values, tenant.SearchValues{"PatientName": {name}})
		}
	}
	return out, nil
}

// uidsIn returns the values of the list a condition holds.
func uidsIn(n query.Node) []string {
	switch n := n.(type) {
	case *query.Leaf:
		var out []string
		for _, v := range n.Values {
			out = append(out, v.Text)
		}
		return out
	case *query.And:
		for _, c := range n.Children {
			if out := uidsIn(c); len(out) > 0 {
				return out
			}
		}
	case *query.Has:
		return uidsIn(n.Child)
	}
	return nil
}

// fuzzyName returns the key PatientName=text matched fuzzily.
func fuzzyName(t *testing.T, text string) []keyCond {
	t.Helper()
	n, err := search.NewFuzzyName(0x00100010, text)
	if err != nil {
		t.Fatal(err)
	}
	return []keyCond{{key: dicomweb.Key{Tag: 0x00100010, Keyword: "PatientName", VR: "PN"}, fuzzy: n}}
}

// TestFuzzyStudiesPageAcrossReads guards a fuzzy search of more studies than
// one read takes: its pages, whatever their size, are the whole answer cut
// in pieces; each study is found by a series past the first page of them;
// and past the bound on the series read, which a tenant of few studies of
// many series meets first, the answer is what was found before it, the same
// for every page.
func TestFuzzyStudiesPageAcrossReads(t *testing.T) {
	t.Parallel()
	// The series of 100 studies, read together, are more than one page.
	st := &namedStore{perStudy: 15}
	var want []string
	for i := range 250 {
		name := "Doe^Ann"
		if i%3 == 2 {
			name = "SMITH^Jöhn"
			want = append(want, fmt.Sprint("st", i))
		}
		st.names = append(st.names, name)
	}
	names := fuzzyName(t, "john")
	find := func(offset, limit, bound int) ([]string, error) {
		x := &webRequest{c: &core{now: time.Now}, p: st}
		x.c.seams.maxPassed = bound
		matched := map[string]bool{}
		rows, _, err := walk(t.Context(), x.fuzzyStudies(nil, names, matched), func(s tenant.CatalogStudy) (bool, error) { return matched[s.ID], nil }, offset, limit, x.c.passedBound())
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out, err
	}
	pages := func(size, bound int) []string {
		var out []string
		for off := 0; ; off += size {
			page, err := find(off, size, bound)
			if short, err := stoppedShort(names, err); err != nil || short && bound == 0 {
				t.Fatalf("offset %d: stopped %v, %v", off, short, err)
			}
			if len(page) == 0 {
				return out
			}
			out = append(out, page...)
		}
	}
	for _, size := range []int{1, 7, 1000} {
		if got := pages(size, 0); !slices.Equal(got, want) {
			t.Errorf("in pages of %d: %d studies %v, want %d", size, len(got), got, len(want))
		}
	}
	// 150 studies passed over are 1500 series read: the first 100 studies
	// hold as many and the next 100 go past it.
	cut, err := find(0, 1000, 150)
	if short, err := stoppedShort(names, err); !short || err != nil {
		t.Fatalf("past the series bound: stopped %v, %v", short, err)
	}
	if !slices.Equal(cut, want[:33]) {
		t.Errorf("past the series bound: %v, want the 33 of the first 100 studies", cut)
	}
	if got := pages(7, 150); !slices.Equal(got, cut) {
		t.Errorf("past the series bound in pages: %v, want %v", got, cut)
	}
	if short, err := stoppedShort(nil, errTooBroad); short || !errors.Is(err, errTooBroad) {
		t.Errorf("a search without a fuzzy name past the bound: stopped %v, %v, want the refusal", short, err)
	}
}

// cleanPatients is a store of patients that counts the reads of which have no
// study archived as received.
type cleanPatients struct {
	tenant.Pipeline
	held    map[string]bool // by id; by label "L"+id
	err     error
	grouped int
	singles int
}

func (s *cleanPatients) PatientsWithoutOriginals(_ context.Context, ids []string) (map[string]bool, error) {
	s.grouped++
	out := map[string]bool{}
	for _, id := range ids {
		if held, exists := s.held[id]; exists && !held {
			out[id] = true
		}
	}
	return out, s.err
}

func (s *cleanPatients) ListStudies(_ context.Context, f tenant.StudyFilter, _ master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
	s.singles++
	var out tenant.CatalogPage[tenant.CatalogStudy]
	if held, exists := s.held[f.PatientLabel[1:]]; held || !exists {
		out.Items = make([]tenant.CatalogStudy, 1)
	}
	return out, nil
}

// TestAMaskedPageOfPatientsIsJudgedByOneRead guards the totals a masked key's
// page of patients withholds: one read judges the page, not one for each
// patient; every message is the one a read of that patient alone gives; a
// patient gone since the page was read has its totals withheld; a read that
// fails fails the page; and a plain key reads nothing.
func TestAMaskedPageOfPatientsIsJudgedByOneRead(t *testing.T) {
	t.Parallel()
	st := &cleanPatients{held: map[string]bool{}}
	var page []tenant.CatalogPatient
	for i := range 50 {
		id := fmt.Sprint("p", i)
		if i != 7 {
			st.held[id] = i%3 == 0
		}
		page = append(page, tenant.CatalogPatient{ID: id, Label: "L" + id, Studies: 2, Instances: int64(i + 1), Bytes: 10})
	}
	got, err := patientMessagesFor(t.Context(), st, true, nil, page)
	if err != nil {
		t.Fatal(err)
	}
	if st.grouped != 1 || st.singles != 0 {
		t.Errorf("a page of 50 made %d grouped reads and %d of one patient, want 1 and 0", st.grouped, st.singles)
	}
	withheld := 0
	for i, s := range page {
		one, err := patientMessageFor(t.Context(), st, true, nil, s)
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(got[i], one) {
			t.Errorf("patient %d of the page is %v, read alone %v", i, got[i], one)
		}
		if got[i].GetCountsWithheld() {
			withheld++
		}
	}
	if withheld != 18 || !got[7].GetCountsWithheld() {
		t.Errorf("%d patients withhold their totals (the one gone: %v), want 18 and the one gone", withheld, got[7].GetCountsWithheld())
	}
	st.err = errors.New("the database is closed")
	if got, err := patientMessagesFor(t.Context(), st, true, nil, page); err == nil || got != nil {
		t.Errorf("a failed read answers %d patients, %v", len(got), err)
	}
	st.err, st.grouped = nil, 0
	if plain, err := patientMessagesFor(t.Context(), st, false, nil, page); err != nil || st.grouped != 0 || plain[0].GetCountsWithheld() {
		t.Errorf("a plain key's page: %d reads, %v", st.grouped, err)
	}
}

// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// examined is a part of the Warning of a search that stopped at its bound.
const examined = "stopped at the most rows"

// fuzzyForms are the forms a person's name is typed in that fuzzy matching
// tells apart (PS3.4 C.2.2.2.1.1): whole, either order, beginnings, without
// accents, one component, spaces for "^", patterns.
func fuzzyForms(name string) []string {
	c := strings.Split(strings.Split(name, "=")[0], "^")
	family, given := c[0], c[1]
	start := func(s string) string { return string([]rune(s)[:2]) }
	return []string{name, strings.ToUpper(family + "^" + given), given + "^" + family, start(family) + "^" + start(given),
		strings.ToLower(start(given) + "^" + start(family)), family, given, given + " " + family, "*" + family[1:], start(family) + "*"}
}

// TestFuzzyNamesMatchAsCFind guards that fuzzymatching=true (PS3.18 8.3.4.2)
// finds by a person's name the studies a C-FIND agreed to fuzzy names finds,
// whatever form the name is typed in, and that the series and the instances
// it finds are those of the same studies; that an operator's name, which
// only a series holds, is matched so too; and that a search without the
// parameter, or with false, matches as it always did.
func TestFuzzyNamesMatchAsCFind(t *testing.T) {
	t.Parallel()
	st := newSeriesTenant(t)
	f := newFinder(t, st)
	f.agreed = qr.Agreed{FuzzyNames: true}
	reader := st.f.lab1Reader
	var names []string
	for _, r := range results(t, st.get(t, reader, "studies?limit=1000&includefield=PatientName")) {
		if v := value(r, "00100010"); strings.Contains(v, "^") {
			names = append(names, v)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) < 3 {
		t.Fatalf("the tenant holds the names %q: the comparison proves little", names)
	}
	forms := []string{"Zzz^None", "zzz", "muller^hans", "hans^muller"}
	for _, n := range names {
		forms = append(forms, fuzzyForms(n)...)
	}
	slices.Sort(forms)
	found, wider := 0, 0
	for _, v := range slices.Compact(forms) {
		param := "PatientName=" + url.QueryEscape(v)
		a := st.get(t, reader, "studies?limit=1000&fuzzymatching=true&"+param)
		if a.status != http.StatusOK || len(a.header.Values("Warning")) != 0 {
			t.Errorf("%s: %d, Warnings %q, want 200 and none", v, a.status, a.header.Values("Warning"))
			continue
		}
		got := valuesOf(t, a, "0020000D")
		want, err := f.find(t, "STUDY", map[uint32]string{0x00100010: v}, 0x0020000D)
		if err != nil {
			t.Errorf("%s: C-FIND %v", v, err)
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: QIDO-RS finds the studies %v, C-FIND %v", v, got, want)
		}
		if len(got) > 0 {
			found++
		}
		for _, level := range []string{"series", "instances"} {
			in := valuesOf(t, st.get(t, reader, level+"?limit=1000&fuzzymatching=true&"+param), "0020000D")
			if in = slices.Compact(in); !slices.Equal(in, want) {
				t.Errorf("%s: the %s found are of the studies %v, want %v", v, level, in, want)
			}
		}
		for _, off := range []string{"&fuzzymatching=false", ""} {
			plain := st.get(t, reader, "studies?limit=1000&"+param+off)
			if plain.status == http.StatusOK && len(valuesOf(t, plain, "0020000D")) < len(got) {
				wider++
			}
		}
	}
	if found < 15 || wider == 0 {
		t.Errorf("%d names found a study, %d more than without fuzzy matching: the comparison proves little", found, wider)
	}

	// An operator, given name first: the series whose operator it is.
	var want []string
	for _, v := range []string{"Doe^John", `Doe^John\Roe^Ann`} {
		a := st.get(t, reader, "series?limit=1000&OperatorsName="+url.QueryEscape(strings.Split(v, `\`)[0]))
		want = seriesOf(t, a)
	}
	if got := seriesOf(t, st.get(t, reader, "series?limit=1000&fuzzymatching=true&OperatorsName=john%5Edoe")); len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("the operator john^doe is of the series %v, want %v", got, want)
	}
	if got := seriesOf(t, st.get(t, reader, "series?limit=1000&fuzzymatching=false&OperatorsName=john%5Edoe")); len(got) != 0 {
		t.Errorf("without fuzzy matching the operator john^doe is of the series %v, want none", got)
	}
}

// TestFuzzySearchPages guards the pages of a fuzzy search (PS3.18 8.3.4.4):
// asked one result at a time they hold every match once, in the order of the
// whole answer; a search that meets the bound on the rows it reads answers
// what it found with the Warning that says it stopped, the same results
// whatever the offset; and a name whose column is still being filled is
// refused, never answered from the series filled so far.
func TestFuzzySearchPages(t *testing.T) {
	t.Parallel()
	st := newSeriesTenant(t)
	reader := st.f.lab1Reader
	hex := map[string]string{"studies": "0020000D", "series": "0020000E", "instances": "00080018"}
	list := func(level, rest string) ([]string, httpAnswer) {
		t.Helper()
		a := st.get(t, reader, level+"?fuzzymatching=true&"+rest)
		if a.status != http.StatusOK {
			t.Fatalf("%s %s: %d %q", level, rest, a.status, clipBody(a.body))
		}
		var out []string
		for _, r := range results(t, a) {
			out = append(out, value(r, hex[level]))
		}
		return out, a
	}
	paged := func(level, rest string, n int) []string {
		t.Helper()
		var out []string
		for i := range n + 1 {
			page, _ := list(level, rest+"&limit=1&offset="+strconv.Itoa(i))
			out = append(out, page...)
		}
		return out
	}
	all, _ := list("studies", "limit=1000&includefield=PatientName")
	name := ""
	for _, v := range []string{"doe", "roe", "hans", "ann", "pat"} {
		if got, _ := list("studies", "limit=1000&PatientName="+v); len(got) > 1 && len(got) < len(all)-1 {
			name = v
			break
		}
	}
	if name == "" {
		t.Fatal("no name is of several studies and not of several others")
	}
	key := "PatientName=" + name
	whole := map[string][]string{}
	for level := range hex {
		whole[level], _ = list(level, "limit=1000&"+key)
		if got := paged(level, key, len(whole[level])); !slices.Equal(got, whole[level]) {
			t.Errorf("%s one by one are %v, want %v", level, got, whole[level])
		}
	}

	api.SetWebMaxPassed(st.s.h, 1)
	for level := range hex {
		cut, a := list(level, "limit=1000&"+key)
		if w := a.header.Values("Warning"); len(w) != 1 || !strings.Contains(w[0], examined) {
			t.Errorf("%s past the bound: Warnings %q, want the one that it stopped", level, w)
		}
		// The rows are read from the one archived last, and which that is
		// follows the labels, new in each run: when every match comes before
		// the second row of another name, the answer is whole and still says
		// that it stopped. TestFuzzySearchReadsTheNewestFirst holds where a
		// search stops.
		if len(cut) > len(whole[level]) || !slices.Equal(cut, whole[level][:len(cut)]) {
			t.Errorf("%s past the bound are %v, want a beginning of %v", level, cut, whole[level])
		}
		if got := paged(level, key, len(cut)); !slices.Equal(got, cut) {
			t.Errorf("%s past the bound one by one are %v, want %v", level, got, cut)
		}
	}
	// A series named by its UID is the one row read, whatever the name
	// narrows, so the bound is not met.
	if got, a := list("series", key+"&SeriesInstanceUID="+whole["series"][len(whole["series"])-1]); len(got) != 1 || len(a.header.Values("Warning")) != 0 {
		t.Errorf("the last series by its UID and the name: %v, Warnings %q", got, a.header.Values("Warning"))
	}
	api.SetWebMaxPassed(st.s.h, 10000)

	db := openSQLite(t, tenantSQLiteFile(t, st.f.data, "lab1"))
	if _, err := db.ExecContext(ctx, `UPDATE search_attributes SET state = 'building' WHERE field = 'PatientName'`); err != nil {
		t.Fatal(err)
	}
	for _, level := range []string{"studies", "series"} {
		if a := st.get(t, reader, level+"?fuzzymatching=true&"+key); a.status != http.StatusServiceUnavailable || !strings.Contains(string(a.body), "PatientName is still being filled") {
			t.Errorf("%s by a name still being filled: %d %q, want 503 naming it", level, a.status, clipBody(a.body))
		}
	}
}

// TestMaskedKeyFuzzySearchTellsNothingOfAHiddenName guards that a masked key
// cannot find out by a fuzzy name what is withheld from it: a name only
// series archived as received hold, and a name nothing holds, are answered
// with the same status, body and headers at every level, with the bound on
// the rows read and past it, when nothing it may see is in the tenant and
// when something is.
func TestMaskedKeyFuzzySearchTellsNothingOfAHiddenName(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, web *dataServer, masked, reader caller, name string) {
		t.Helper()
		family := strings.Split(name, "^")[0]
		get := func(as caller, level, name, more string) httpAnswer {
			return web.get(t, http.MethodGet, webPath(level+"?fuzzymatching=true&PatientName="+url.QueryEscape(name)+more), as, "Accept", "application/dicom+json")
		}
		for _, bound := range []int{10000, 1} {
			api.SetWebMaxPassed(web.h, bound)
			for _, level := range []string{"studies", "series", "instances"} {
				if bound > 1 {
					if a := get(reader, level, family, ""); len(results(t, a)) == 0 {
						t.Fatalf("%s: %s finds nothing for the plain reader", level, family)
					}
				}
				// One component narrows no row and two do, which is where a
				// hidden name could be told by how many rows are passed over.
				// The last is a name beside a key no index serves.
				for _, pair := range [][3]string{{family, "Zzqx"}, {name, "Zzqx^Zzqx"}, {family + "^Zzqx", "Zzqy^Zzqx"}, {family, "Zzqx", "&AccessionNumber=*1"}} {
					hidden, none := get(masked, level, pair[0], pair[2]), get(masked, level, pair[1], pair[2])
					for _, h := range []http.Header{hidden.header, none.header} {
						// These two name the request, not its answer.
						h.Del("Date")
						h.Del(api.RequestIDHeader)
					}
					if hidden.status != http.StatusOK || hidden.status != none.status || string(hidden.body) != string(none.body) || len(results(t, hidden)) != 0 {
						t.Errorf("bound %d, %s, %s: %d %q; a name nothing holds: %d %q", bound, level, pair[0], hidden.status, clipBody(hidden.body), none.status, clipBody(none.body))
					}
					if !equalHeaders(hidden.header, none.header) {
						t.Errorf("bound %d, %s, %s: headers %v; a name nothing holds: %v", bound, level, pair[0], hidden.header, none.header)
					}
				}
			}
		}
	}
	t.Run("EverySeriesHidden", func(t *testing.T) {
		st := newSeriesTenant(t)
		masked, _ := st.f.maskedKey(st.f.onTenant("lab1", master.RoleReader))
		// The name of the most studies, so that they alone are past the
		// smaller bound.
		name, of := "", map[string]int{}
		for _, r := range results(t, st.get(t, st.f.lab1Reader, "studies?limit=1000&includefield=PatientName")) {
			v := value(r, "00100010")
			if of[v]++; of[v] > of[name] {
				name = v
			}
		}
		if of[name] < 2 {
			t.Fatalf("no name is of two studies: %v", of)
		}
		check(t, st.s, masked, st.f.lab1Reader, name)
	})
	t.Run("OneStudySeen", func(t *testing.T) {
		// Beside the study de-identified whole and the mixed one, whose
		// series has no name, a study sent and archived with its name.
		f, a, _, _ := mixedSeries(t)
		a.send(t, "scanner1", corpusFile(t, "CT_small.dcm"))
		a.settle(t)
		masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
		web := serveWeb(t, f.env)
		if seen := results(t, web.get(t, http.MethodGet, webPath("studies"), masked)); len(seen) != 1 {
			t.Fatalf("the masked key sees %d studies, want 1", len(seen))
		}
		check(t, web, masked, f.lab1Reader, "CompressedSamples^CT1")
	})
}

// TestMaskedKeyFuzzySearchReadsNoSeriesOfAMixedStudy guards the series the
// search cannot tell by their own flag: two archived de-identified, whose
// profile writes an operator's name, in a study that holds a third as
// received. A masked key is answered none of them, and the bound on the rows
// passed over, met by two such series, is not met by a search for the name
// they hold any more than by one for a name nobody has, fuzzy or not.
func TestMaskedKeyFuzzySearchReadsNoSeriesOfAMixedStudy(t *testing.T) {
	t.Parallel()
	const name = "Doe^Ann"
	f := newPlaceFixture(t)
	doc := &v1.ProfileDocument{Bases: []string{profile.AnnexE("basic")}, Rules: []*v1.ProfileRule{{Name: "operator", Reason: "a synthetic name",
		Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "OperatorsName"}},
		Action:   &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Constant{Constant: name}}}}}}}
	deid := f.deidReceiver(t, "deid1", 11121, doc)
	one := corpusFile(t, "MR_small.dcm")
	a := receiveArchiveAt(t, f, deid, [][]byte{one, otherUID(t, otherUID(t, one, header.SeriesUID), header.SOPInstanceUID)})
	a.settle(t)
	list := a.seriesList(t)
	if len(list) != 2 {
		t.Fatalf("the archive holds the series %v, want 2", list)
	}
	raw := a.bytesOf(t, a.held(t, list[0])[0])
	a.send(t, "scanner1", otherUID(t, otherUID(t, raw, header.SeriesUID), header.SOPInstanceUID))
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	get := func(as caller, rest string) httpAnswer {
		return web.get(t, http.MethodGet, webPath("series?"+rest), as, "Accept", "application/dicom+json")
	}
	if got := results(t, get(f.lab1Reader, "fuzzymatching=true&OperatorsName="+url.QueryEscape(name))); len(got) != 3 {
		all := get(f.lab1Reader, "includefield=OperatorsName")
		t.Fatalf("the plain reader finds %d series of %s, want the 3 of the mixed study: %q", len(got), name, all.body)
	}
	api.SetWebMaxPassed(web.h, 1)
	for _, fuzzy := range []string{"fuzzymatching=true&", ""} {
		held, none := get(masked, fuzzy+"OperatorsName="+url.QueryEscape(name)), get(masked, fuzzy+"OperatorsName=Zzqx%5EZzqx")
		for _, h := range []http.Header{held.header, none.header} {
			h.Del("Date")
			h.Del(api.RequestIDHeader)
		}
		if held.status != http.StatusOK || none.status != http.StatusOK || string(held.body) != "[]" || string(none.body) != "[]" || !equalHeaders(held.header, none.header) {
			t.Errorf("%sthe name the mixed study holds: %d %q %v; a name nobody has: %d %q %v", fuzzy,
				held.status, clipBody(held.body), held.header, none.status, clipBody(none.body), none.header)
		}
	}
}

// TestFuzzyNameBesideAKeyNoIndexServes guards a search by a name too short to
// narrow the rows and another key that no index serves (a value that begins
// with "*"): without fuzzy matching the name's index serves it, so with it
// the search is answered too, each row matched on both, and bounded: past
// the bound it says it stopped.
func TestFuzzyNameBesideAKeyNoIndexServes(t *testing.T) {
	t.Parallel()
	st := newSeriesTenant(t)
	reader := st.f.lab1Reader
	found := map[string]int{}
	for _, c := range []struct{ level, uid, kw, hex, suffix string }{
		{"studies", "0020000D", "PatientID", "00100020", "1"},
		{"studies", "0020000D", "PatientID", "00100020", "3"},
		{"studies", "0020000D", "AccessionNumber", "00080050", "-1"},
		{"series", "0020000E", "StationName", "00081010", "1"},
		{"series", "0020000E", "SeriesDescription", "0008103E", "1"},
		{"series", "0020000E", "SeriesDescription", "0008103E", "r"},
	} {
		both := 0
		for _, name := range []string{"doe*", "roe*", "pat*", "hans*", "ann*"} {
			base := c.level + "?limit=1000&fuzzymatching=true&PatientName=" + url.QueryEscape(name)
			var want []string
			for _, r := range results(t, st.get(t, reader, base+"&includefield="+c.kw)) {
				if strings.HasSuffix(value(r, c.hex), c.suffix) {
					want = append(want, value(r, c.uid))
				}
			}
			a := st.get(t, reader, base+"&"+c.kw+"="+url.QueryEscape("*"+c.suffix))
			if a.status != http.StatusOK || len(a.header.Values("Warning")) != 0 {
				t.Errorf("%s by %s and %s=*%s: %d %q, Warnings %q, want 200 and none", c.level, name, c.kw, c.suffix, a.status, clipBody(a.body), a.header.Values("Warning"))
				continue
			}
			var got []string
			for _, r := range results(t, a) {
				got = append(got, value(r, c.uid))
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s by %s and %s=*%s are %v, want %v", c.level, name, c.kw, c.suffix, got, want)
			}
			both += len(got)
		}
		found[c.level] += both
	}
	if found["studies"] == 0 || found["series"] == 0 {
		t.Errorf("rows found: %v: the comparison proves little", found)
	}
	api.SetWebMaxPassed(st.s.h, 1)
	a := st.get(t, reader, "studies?fuzzymatching=true&PatientName=doe*&PatientID=*99")
	if w := a.header.Values("Warning"); a.status != http.StatusOK || len(w) != 1 || !strings.Contains(w[0], examined) {
		t.Errorf("past the bound: %d, Warnings %q, want 200 and the one that it stopped", a.status, w)
	}
}

// TestFuzzySearchReadsTheNewestFirst guards the order a fuzzy search of
// studies or series reads in: from the one archived last, so that past the
// bound on the rows read the recent ones are those found.
func TestFuzzySearchReadsTheNewestFirst(t *testing.T) {
	t.Parallel()
	files := make([][]byte, 0, 4)
	made := testkit.NamedStudyFiles(t, filepath.Join("..", "receive", "testdata"), []string{"Doe^Ann", "Roe^Eve", "Roe^Jo", "Doe^Ann"})
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{made[0].Bytes})
	for _, m := range made[1:] {
		files = append(files, m.Bytes)
	}
	for _, b := range files {
		a.send(t, "scanner1", b)
		a.settle(t)
	}
	web := serveWeb(t, f.env)
	for bound, want := range map[int][]testkit.SearchFile{10000: {made[3], made[0]}, 1: {made[3]}} {
		api.SetWebMaxPassed(web.h, bound)
		for _, level := range []string{"studies", "series"} {
			var got, uids []string
			for _, r := range results(t, web.get(t, http.MethodGet, webPath(level+"?fuzzymatching=true&PatientName=ann"), f.lab1Reader, "Accept", "application/dicom+json")) {
				got = append(got, value(r, "0020000D"))
			}
			for _, m := range want {
				uids = append(uids, m.Study)
			}
			if !slices.Equal(got, uids) {
				t.Errorf("with a bound of %d rows the %s are of %v, want %v", bound, level, got, uids)
			}
		}
	}
}

// equalHeaders reports whether two answers' headers are the same.
func equalHeaders(a, b http.Header) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

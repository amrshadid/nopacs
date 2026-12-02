package api_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// serveExport starts, over the installation e, the stand-in of the server's
// pattern route of the export, as far as the handler sees it, and stops it
// when the test ends.
func serveExport(t testing.TB, e *env, page ...int) *dataServer {
	t.Helper()
	h, err := api.New(api.Config{Access: e.access, Registry: e.registry, Master: e.faulty, NewID: e.newID, Settings: e.known, Keys: e.keys, Now: e.now})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) > 0 {
		api.SetExportPage(h, page[0])
	}
	s := &dataServer{e: e, h: h}
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.exportStandIn(h, w, r) }))
	t.Cleanup(hs.Close)
	s.url, s.client = hs.URL, hs.Client()
	return s
}

// exportStandIn is the server's pattern route for "GET
// /tenants/{tenant}/export": the tenant's value set only when it is a
// tenant's name, the requirement and facts from api.ExportNeed checked by
// the real access.Check with the credential of the Authorization header, the
// Decision handed on, and an error before the answer began written with the
// status of its code.
func (s *dataServer) exportStandIn(h api.Handlers, w http.ResponseWriter, r *http.Request) {
	id := fmt.Sprintf("exp-%06d", s.seq.Add(1))
	w.Header().Set(api.RequestIDHeader, id)
	defer s.abortLikeServer(id)
	segs := strings.Split(r.URL.EscapedPath(), "/")
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || len(segs) != 4 || segs[1] != "tenants" || segs[3] != "export" {
		http.NotFound(w, r)
		return
	}
	if master.ValidateTenantName(segs[2]) == nil {
		r.SetPathValue("tenant", segs[2])
	}
	need, facts := api.ExportNeed(r)
	facts.Method, facts.RequestID, facts.RemoteAddress = api.ExportPattern, id, "127.0.0.1:1"
	cred := access.APIKey(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	d, err := s.e.access.Check(r.Context(), cred, need, facts)
	if err == nil {
		err = h.Export(api.WithDecision(r.Context(), d), w, r)
	}
	var ce *connect.Error
	if err != nil && !errors.As(err, &ce) {
		err = codes.ToConnect(err)
	}
	if err != nil {
		w.WriteHeader(httpStatusOf(err))
	}
}

// exportAnswer is what a request to the export answered: the status, the
// headers, the body, and the trailers once the body was read to its end.
type exportAnswer struct {
	httpAnswer
	trailer http.Header
}

// export asks lab1's export for query as c.
func (s *dataServer) export(t testing.TB, c caller, query string) exportAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.url+"/tenants/lab1/export?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, rerr := io.ReadAll(res.Body)
	return exportAnswer{httpAnswer{status: res.StatusCode, header: res.Header, body: body, readErr: rerr}, res.Trailer}
}

// csvRows reads an export's CSV answer and checks its trailers; it returns
// the header and the rows.
func csvRows(t testing.TB, a exportAnswer) ([]string, [][]string) {
	t.Helper()
	if a.status != http.StatusOK || a.readErr != nil {
		t.Fatalf("the export answered %d (%v): %s", a.status, a.readErr, clipBody(a.body))
	}
	if ct := a.header.Get("Content-Type"); ct != "text/csv; charset=utf-8; header=present" {
		t.Errorf("Content-Type %q", ct)
	}
	if !bytes.HasSuffix(a.body, []byte("\r\n")) || bytes.Contains(bytes.ReplaceAll(a.body, []byte("\r\n"), nil), []byte("\n\n")) {
		t.Errorf("the records do not end with CRLF: %q", clipBody(a.body))
	}
	recs, err := csv.NewReader(bytes.NewReader(a.body)).ReadAll()
	if err != nil || len(recs) == 0 {
		t.Fatalf("Python's reader and Go's read an export alike; this one is not CSV: %v", err)
	}
	if got, want := a.trailer.Get(api.ExportRowsTrailer), strconv.Itoa(len(recs)-1); got != want || a.trailer.Get(api.ExportCompleteTrailer) != "true" {
		t.Errorf("the trailers are %v, want %s rows and complete", a.trailer, want)
	}
	return recs[0], recs[1:]
}

// searchKeys returns the keys of the rows a Search of the level finds for
// the condition as c, and its count.
func searchKeys(t *testing.T, f *placeFixture, c caller, level v1.SearchLevel, cond string) ([]string, int64) {
	t.Helper()
	r := mustCall[*v1.SearchResponse](t, "Search", call(f.as(c).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: level, Query: cond, PageSize: 1000, Count: true}))
	var out []string
	for _, s := range r.GetSubjects() {
		out = append(out, subjectKey(s))
	}
	for _, s := range r.GetSessions() {
		out = append(out, sessionKey(s))
	}
	for _, s := range r.GetScans() {
		out = append(out, scanKey(s))
	}
	slices.Sort(out)
	return out, r.GetTotalCount()
}

// exportKeys returns the keys of the rows of an export's CSV, by its labels.
func exportKeys(header []string, rows [][]string, level string) []string {
	var out []string
	for _, r := range rows {
		var parts []string
		for _, n := range []string{"subject", "session", "scan"}[:map[string]int{"subject": 1, "session": 2, "scan": 3}[level]] {
			parts = append(parts, r[slices.Index(header, n)])
		}
		out = append(out, strings.Join(parts, "/"))
	}
	slices.Sort(out)
	return out
}

// TestExportAnswersWhatSearchFinds guards the export's rows: at each level
// and for each condition they are the rows Search finds for the same
// condition, counted by the Nopacs-Rows trailer, in both formats, with the
// values of the fields asked equal to the catalog's, and a CSV that Go's
// reader reads and whose header is the level's columns then the fields.
func TestExportAnswersWhatSearchFinds(t *testing.T) {
	d := newCatalogData(t)
	s := serveExport(t, d.f.env)
	reader := d.f.lab1Reader
	for _, c := range []struct {
		name  string
		level string
		pb    v1.SearchLevel
		cond  string
	}{
		{"every subject", "subject", v1.SearchLevel_SEARCH_LEVEL_SUBJECT, ""},
		{"every session", "session", v1.SearchLevel_SEARCH_LEVEL_SESSION, ""},
		{"every scan", "scan", v1.SearchLevel_SEARCH_LEVEL_SCAN, ""},
		{"the scans of MR", "scan", v1.SearchLevel_SEARCH_LEVEL_SCAN, `Modality == "MR"`},
		{"the sessions with a CT scan", "session", v1.SearchLevel_SEARCH_LEVEL_SESSION, `has scan (Modality == "CT")`},
		{"the subjects with a scan", "subject", v1.SearchLevel_SEARCH_LEVEL_SUBJECT, `has session (has scan (Modality present))`},
	} {
		want, total := searchKeys(t, d.f, reader, c.pb, c.cond)
		q := "level=" + c.level + "&q=" + urlQuery(c.cond)
		header, rows := csvRows(t, s.export(t, reader, q))
		if got := exportKeys(header, rows, c.level); !slices.Equal(got, want) || int64(len(rows)) != total {
			t.Errorf("%s: the CSV holds %v (%d rows), Search finds %v (counting %d)", c.name, got, len(rows), want, total)
		}
		a := s.export(t, reader, q+"&format=jsonl")
		if a.status != http.StatusOK || a.header.Get("Content-Type") != "application/jsonl" {
			t.Fatalf("%s: JSON Lines answered %d %q", c.name, a.status, a.header.Get("Content-Type"))
		}
		lines := strings.Split(strings.TrimSuffix(string(a.body), "\n"), "\n")
		wantEnd := fmt.Sprintf(`{"_end": true, "rows": %d}`, total)
		if lines[len(lines)-1] != wantEnd || a.trailer.Get(api.ExportRowsTrailer) != strconv.FormatInt(total, 10) || a.trailer.Get(api.ExportCompleteTrailer) != "true" {
			t.Errorf("%s: JSON Lines end with %q and trailers %v, want %s and %d rows", c.name, lines[len(lines)-1], a.trailer, wantEnd, total)
		}
		var got []string
		for _, l := range lines[:len(lines)-1] {
			var row map[string]any
			if err := json.Unmarshal([]byte(l), &row); err != nil {
				t.Fatalf("%s: a line is not JSON: %v: %s", c.name, err, l)
			}
			var parts []string
			for _, n := range []string{"subject", "session", "scan"}[:map[string]int{"subject": 1, "session": 2, "scan": 3}[c.level]] {
				parts = append(parts, row[n].(string))
			}
			got = append(got, strings.Join(parts, "/"))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: JSON Lines hold %v, Search finds %v", c.name, got, want)
		}
	}

	// The fields asked, in the order asked, hold the catalog's values.
	header, rows := csvRows(t, s.export(t, reader, "fields=SeriesNumber,Modality,session.date,subject.label"))
	if want := []string{"subject", "session", "scan", "subject_id", "session_id", "scan_id", "series_uid", "instances", "bytes", "created", "updated",
		"SeriesNumber", "Modality", "session.date", "subject.label"}; !slices.Equal(header, want) {
		t.Errorf("the header is %v, want %v", header, want)
	}
	byKey := map[string]*v1.Scan{}
	for _, sc := range d.scans {
		byKey[scanKey(sc)] = sc
	}
	bySession := map[string]*v1.Session{}
	for _, se := range d.sessions {
		bySession[sessionKey(se)] = se
	}
	for _, r := range rows {
		sc := byKey[r[0]+"/"+r[1]+"/"+r[2]]
		if sc == nil {
			t.Fatalf("the export holds a scan the catalog lacks: %v", r[:3])
		}
		sn := ""
		if sc.SeriesNumber != nil {
			sn = strconv.Itoa(int(sc.GetSeriesNumber()))
		}
		// The ids are the catalog's own, beside the labels.
		if r[3] != sc.GetSubjectId() || r[4] != sc.GetSessionId() || r[5] != sc.GetId() || sc.GetId() == "" {
			t.Errorf("the row of %s names the ids %v; the catalog holds %v", scanKey(sc), r[3:6], sc)
		}
		if r[11] != sn || r[12] != sc.GetModality() || r[13] != bySession[r[0]+"/"+r[1]].GetStudyDate() || r[14] != r[0] || r[7] != strconv.FormatInt(sc.GetInstanceCount(), 10) ||
			r[8] != strconv.FormatInt(sc.GetSizeBytes(), 10) || r[6] != sc.GetSeriesInstanceUid() {
			t.Errorf("the row of %s is %v; the catalog holds %v", scanKey(sc), r, sc)
		}
	}

	// With no field named, a scan's row holds every indexed attribute of the
	// scan and above.
	header, _ = csvRows(t, s.export(t, reader, ""))
	want := []string{"subject", "session", "scan", "subject_id", "session_id", "scan_id", "series_uid", "instances", "bytes", "created", "updated",
		"session.date", "session.receiver", "calling_ae", "called_ae"}
	for _, a := range search.Attributes() {
		want = append(want, a.Keyword)
	}
	if !slices.Equal(header, want) {
		t.Errorf("the default header is %v, want %v", header, want)
	}
}

// urlQuery escapes a condition for a query string.
func urlQuery(s string) string {
	return strings.NewReplacer("%", "%25", " ", "%20", "&", "%26", "+", "%2B", "=", "%3D", `"`, "%22", "(", "%28", ")", "%29").Replace(s)
}

// TestExportMaskedKeyGetsOnlyWhatItsSearchFinds guards a masked key's export:
// it holds only the scans and sessions not archived as received, the same a
// search of that key finds, whatever the condition, so the export says
// nothing of how many rows were left out; a plain reader's export holds them.
func TestExportMaskedKeyGetsOnlyWhatItsSearchFinds(t *testing.T) {
	f, _, path, clean := mixedScan(t)
	s := serveExport(t, f.env)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	for _, c := range []struct {
		level string
		pb    v1.SearchLevel
		cond  string
	}{
		{"scan", v1.SearchLevel_SEARCH_LEVEL_SCAN, ""},
		{"scan", v1.SearchLevel_SEARCH_LEVEL_SCAN, `Modality present`},
		{"session", v1.SearchLevel_SEARCH_LEVEL_SESSION, ""},
		{"session", v1.SearchLevel_SEARCH_LEVEL_SESSION, `has scan (Modality present)`},
		{"subject", v1.SearchLevel_SEARCH_LEVEL_SUBJECT, ""},
	} {
		want, total := searchKeys(t, f, masked, c.pb, c.cond)
		header, rows := csvRows(t, s.export(t, masked, "level="+c.level+"&q="+urlQuery(c.cond)))
		got := exportKeys(header, rows, c.level)
		if !slices.Equal(got, want) || int64(len(rows)) != total {
			t.Errorf("a masked key's %s export %q holds %v, its search finds %v", c.level, c.cond, got, want)
		}
		if c.level == "scan" && (slices.Contains(got, path.Subject+"/"+path.Session+"/"+path.Scan) || !slices.Contains(got, clean.Subject+"/"+clean.Session+"/"+clean.Scan)) {
			t.Errorf("a masked key's scan export %q is %v: want the de-identified scan and not the one archived as received", c.cond, got)
		}
		if c.level != "subject" {
			plain, _ := searchKeys(t, f, f.lab1Reader, c.pb, c.cond)
			if len(plain) <= len(want) {
				t.Errorf("a plain reader's %s search %q finds %v, not more than the masked key's %v", c.level, c.cond, plain, want)
			}
			_, prows := csvRows(t, s.export(t, f.lab1Reader, "level="+c.level+"&q="+urlQuery(c.cond)))
			if len(prows) != len(plain) {
				t.Errorf("a plain reader's %s export %q holds %d rows, its search finds %d", c.level, c.cond, len(prows), len(plain))
			}
		}
	}
	// A subject is listed, with its totals, over the sessions the key finds
	// alone: one that holds only sessions archived as received is not
	// listed, and the others' instances and bytes are not counted in.
	sessions := mustCall[*v1.SearchResponse](t, "Search", call(f.as(masked).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_SESSION, PageSize: 1000}))
	type totals struct{ sessions, instances, bytes int64 }
	seen := map[string]totals{}
	for _, se := range sessions.GetSessions() {
		acc := seen[se.GetSubjectLabel()]
		seen[se.GetSubjectLabel()] = totals{acc.sessions + 1, acc.instances + se.GetInstanceCount(), acc.bytes + se.GetSizeBytes()}
	}
	if len(seen) == 0 {
		t.Fatal("the masked key finds no session: the fixture holds none archived de-identified")
	}
	everyone := mustCall[*v1.SearchResponse](t, "Search", call(f.as(f.lab1Reader).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_SUBJECT, PageSize: 1000}))
	if len(everyone.GetSubjects()) <= len(seen) {
		t.Fatalf("a plain reader finds %d subjects, the masked key's sessions are of %d: the fixture holds no subject with only sessions archived as received", len(everyone.GetSubjects()), len(seen))
	}
	found := mustCall[*v1.SearchResponse](t, "Search", call(f.as(masked).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_SUBJECT, PageSize: 1000}))
	for _, su := range found.GetSubjects() {
		if got, want := (totals{su.GetSessionCount(), su.GetInstanceCount(), su.GetSizeBytes()}), seen[su.GetLabel()]; got != want {
			t.Errorf("a masked key's search answers subject %s totals %v, want those of the sessions it finds: %v", su.GetLabel(), got, want)
		}
	}
	header, rows := csvRows(t, s.export(t, masked, "level=subject"))
	if len(rows) != len(seen) {
		t.Errorf("a masked key's subject export holds %d rows, want the %d subjects whose sessions it may see", len(rows), len(seen))
	}
	for _, r := range rows {
		n := func(col string) int64 {
			v, err := strconv.ParseInt(r[slices.Index(header, col)], 10, 64)
			if err != nil {
				t.Fatalf("column %s of %v: %v", col, r, err)
			}
			return v
		}
		if got, want := (totals{n("sessions"), n("instances"), n("bytes")}), seen[r[slices.Index(header, "subject")]]; got != want {
			t.Errorf("a masked key's subject export gives %v totals %v, want those of the sessions it may see: %v", r, got, want)
		}
	}
	// The values of the scans archived as received are not reachable by a
	// condition either: no row matches a value read from their files.
	header, rows = csvRows(t, s.export(t, masked, "q=Modality%20%3D%3D%20%22CT%22"))
	if len(rows) != 0 {
		t.Errorf("a masked key's export of the CT scans holds %v (%v), want none: they are archived as received", rows, header)
	}
}

// TestExportRefusalsAndAudit guards who may export and how it is recorded:
// a request with no key is refused 401, a key with no grant on the tenant
// 403, an invalid request 400 before any byte, a tenant that does not exist
// refused; and an export is audited as a read of the tenant with its level,
// its format and the number of rows, and no value of a condition.
func TestExportRefusalsAndAudit(t *testing.T) {
	d := newCatalogData(t)
	s := serveExport(t, d.f.env)
	reader := d.f.lab1Reader
	for _, c := range []struct {
		name   string
		as     caller
		query  string
		status int
	}{
		{"no key", nobody, "", http.StatusUnauthorized},
		{"no grant on the tenant", d.f.lab2Admin, "", http.StatusForbidden},
		{"a level that does not exist", reader, "level=instance", http.StatusBadRequest},
		{"a format that does not exist", reader, "format=parquet", http.StatusBadRequest},
		{"a condition that does not parse", reader, "q=Modality%20%3D%3D", http.StatusBadRequest},
		{"a condition no index serves", reader, "q=not%20Modality%20%3D%3D%20%22MR%22", http.StatusBadRequest},
		{"a field the tables do not hold", reader, "fields=PatientBirthDate", http.StatusBadRequest},
		{"a field below the level", reader, "level=session&fields=Modality", http.StatusBadRequest},
		{"a parameter that is not one", reader, "page_size=10", http.StatusBadRequest},
		{"a parameter given twice", reader, "level=scan&level=scan", http.StatusBadRequest},
		{"the guard asked of JSON Lines", reader, "format=jsonl&spreadsheet_safe=true", http.StatusBadRequest},
	} {
		a := s.export(t, c.as, c.query)
		if a.status != c.status || len(a.trailer.Values(api.ExportCompleteTrailer)) != 0 {
			t.Errorf("%s: answered %d with trailers %v, want %d and none", c.name, a.status, a.trailer, c.status)
		}
	}
	// A tenant that does not exist is refused the same as one the key has
	// no grant on.
	req, _ := http.NewRequest(http.MethodGet, s.url+"/tenants/nowhere/export", nil)
	req.Header.Set("Authorization", "Bearer "+reader.key)
	if res, err := s.client.Do(req); err != nil || res.StatusCode != http.StatusForbidden {
		t.Errorf("an export of a tenant that does not exist: %v %v", res, err)
	}

	secretValue := "Smith^John"
	a := s.export(t, reader, "level=session&format=jsonl&q=session.receiver%20%3D%3D%20%22"+secretValue+"%22")
	if a.status != http.StatusOK {
		t.Fatalf("an export of no row answered %d: %s", a.status, a.body)
	}
	log := d.f.tenantLog("lab1")
	en := entriesOf(log, a.header.Get(api.RequestIDHeader))
	if len(en) != 1 {
		t.Fatalf("%d entries with the request id, want 1", len(en))
	}
	e := en[0]
	if e.Method != api.ExportPattern || e.Outcome != master.OutcomeDone || e.TenantName != "lab1" || e.Details["level"] != "session" || e.Details["format"] != "jsonl" ||
		e.Details["results"] != "0" || e.Details["fields"] != "session.receiver" || e.Details["spreadsheet_safe"] != "false" {
		t.Errorf("the export's entry is %+v", e)
	}
	for _, en := range append(log, d.f.masterLog()...) {
		text := en.Method + en.Object + en.Reason
		for _, v := range en.Details {
			text += v
		}
		if strings.Contains(text, secretValue) {
			t.Errorf("an entry holds a value of the condition: %+v", en)
		}
	}
	whole := s.export(t, reader, "level=scan")
	if got := entriesOf(d.f.tenantLog("lab1"), whole.header.Get(api.RequestIDHeader)); len(got) != 1 || got[0].Details["results"] != strconv.Itoa(len(d.scans)) {
		t.Errorf("the entry of an export of %d scans is %+v", len(d.scans), got)
	}
}

// TestExportSpreadsheetSafeAsked guards the route's parameter: asked for, it
// is recorded in the audit entry and prefixes exactly the cells that start
// with =, +, - or @ (the archive's own values hold some) and leaves the rest and
// the header as they were.
func TestExportSpreadsheetSafeAsked(t *testing.T) {
	d := newCatalogData(t)
	s := serveExport(t, d.f.env)
	plain := s.export(t, d.f.lab1Reader, "spreadsheet_safe=false")
	safe := s.export(t, d.f.lab1Reader, "spreadsheet_safe=true")
	ph, prows := csvRows(t, plain)
	sh, srows := csvRows(t, safe)
	if !slices.Equal(ph, sh) || len(prows) != len(srows) {
		t.Fatalf("the guarded export has header %v and %d rows, the plain %v and %d", sh, len(srows), ph, len(prows))
	}
	guarded := 0
	for i := range prows {
		for j, v := range prows[i] {
			want := v
			if v != "" && strings.ContainsRune("=+-@", rune(v[0])) {
				want = "'" + v
				guarded++
			}
			if srows[i][j] != want {
				t.Errorf("row %d, column %s: guarded %q, plain %q, want %q", i, ph[j], srows[i][j], v, want)
			}
		}
	}
	if guarded == 0 {
		t.Error("no cell of the archive starts like a formula, so the test guards nothing")
	}
	en := entriesOf(d.f.tenantLog("lab1"), safe.header.Get(api.RequestIDHeader))
	if len(en) != 1 || en[0].Details["spreadsheet_safe"] != "true" {
		t.Errorf("the guarded export's entry is %+v", en)
	}
}

// TestExportReadsEveryPage guards the stream over many pages: a tenant of
// several pages of scans is exported whole, once each, in the order
// of their ids, counted by the trailer to equal Search's count.
func TestExportReadsEveryPage(t *testing.T) {
	f := newPlaceFixture(t)
	rows := exportScanCount
	generateScans(t, f, rows)
	s := serveExport(t, f.env, exportPageRows)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.url+"/tenants/lab1/export?format=jsonl", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.lab1Reader.key)
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	seen := map[string]bool{}
	var last string
	n := 0
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, `{"_end"`) {
			if line != fmt.Sprintf(`{"_end": true, "rows": %d}`, rows) {
				t.Errorf("the end line is %s, want %d rows", line, rows)
			}
			break
		}
		var row struct{ Subject, Session, Scan string }
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		key := row.Subject + "/" + row.Session + "/" + row.Scan
		if seen[key] {
			t.Fatalf("%s is written twice", key)
		}
		seen[key] = true
		last = key
		n++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	if n != rows || res.Trailer.Get(api.ExportRowsTrailer) != strconv.Itoa(rows) || res.Trailer.Get(api.ExportCompleteTrailer) != "true" {
		t.Errorf("%d rows (last %s) with trailers %v, want %d and complete", n, last, res.Trailer, rows)
	}
	if _, total := searchKeys(t, f, f.lab1Reader, v1.SearchLevel_SEARCH_LEVEL_SCAN, ""); total != int64(rows) {
		t.Errorf("Search counts %d scans, want %d", total, rows)
	}
}

// exportScanCount is how many scans the paging test makes: more than four
// pages of exportPageRows, the rows a page reads there.
const (
	exportScanCount = 450
	exportPageRows  = 100
)

// generateScans writes n synthetic scans (a search row each) into lab1 through
// the port, as reception does.
func generateScans(t *testing.T, f *placeFixture, n int) {
	t.Helper()
	profile := testkit.FileProfile{SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 524288, Modality: "MR"}
	got, err := testkit.GenerateTenant(context.Background(), f.pipelineOf("lab1"), testkit.TenantShape{Instances: int64(n), ScanInstances: 1, SearchRows: true, Seed: 7,
		Profiles: []testkit.FileProfile{profile}, Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got.Scans != int64(n) {
		t.Fatalf("%d scans written, want %d", got.Scans, n)
	}
}

// TestExportMaskedKeyScanGetsNoValueOfASessionArchivedAsReceived guards a
// masked key's scan export: a scan archived de-identified that sits in a
// session which also holds a scan archived as received is listed, but the
// values of its session (date, receiver, AE titles) are left empty, as the
// catalog withholds them; its subject label, which the archive gave, stays.
// A plain reader's export holds them.
func TestExportMaskedKeyScanGetsNoValueOfASessionArchivedAsReceived(t *testing.T) {
	f, _, _, clean := mixedScan(t)
	db, err := sql.Open("sqlite", filepath.Join(f.data, "tenants", "lab1.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	// The session of the de-identified scan gains a scan archived as received.
	if _, err := db.ExecContext(ctx, `UPDATE sessions SET as_received = 1 WHERE subject_label = ? AND label = ?`, clean.Subject, clean.Session); err != nil {
		t.Fatal(err)
	}
	s := serveExport(t, f.env)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	const query = "fields=session.date,session.receiver,calling_ae,called_ae,subject.label"
	want := clean.Subject + "/" + clean.Session + "/" + clean.Scan
	rowOf := func(c caller) (map[string]string, bool) {
		header, rows := csvRows(t, s.export(t, c, query))
		for _, r := range rows {
			if strings.Join(r[:3], "/") == want {
				out := map[string]string{}
				for i, h := range header {
					out[h] = r[i]
				}
				return out, true
			}
		}
		return nil, false
	}
	plain, ok := rowOf(f.lab1Reader)
	if !ok || plain["session.date"] == "" || plain["session.receiver"] == "" {
		t.Fatalf("a plain reader's export of %s is %v (found %v), want its session's date and receiver", want, plain, ok)
	}
	got, ok := rowOf(masked)
	if !ok {
		t.Fatalf("a masked key's scan export lacks %s, a scan archived de-identified", want)
	}
	for _, field := range []string{"session.date", "session.receiver", "calling_ae", "called_ae"} {
		if got[field] != "" {
			t.Errorf("a masked key's export gives %s = %q for a scan of a session archived as received, want empty", field, got[field])
		}
	}
	if got["subject.label"] != clean.Subject {
		t.Errorf("subject.label is %q, want %q", got["subject.label"], clean.Subject)
	}
}

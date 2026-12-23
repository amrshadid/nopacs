// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestSearchExportThroughTheScreenWritesTheProvedRows guards the export of a
// search's rows from the screen, against the fake server's export route: the
// request carries the search's level, condition and format; a stream with its
// trailers is written to the named file, which only its owner can read, and
// the screen says how many rows and where; and the file is never written over.
func TestSearchExportThroughTheScreenWritesTheProvedRows(t *testing.T) {
	var query string
	r := newRig(t, 140, 40, searchSetup)
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		query = req.URL.RawQuery
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
		_, _ = w.Write([]byte("patient,study,series\r\npat-a,stu-1,ser-000\r\n"))
		w.Header().Set("Nopacs-Rows", "1")
		w.Header().Set("Nopacs-Complete", "true")
	}
	r.key("enter", "enter", "m", "s")
	r.key("enter", "enter", "enter", "enter")
	r.expect("Search of t000: series")
	r.key("E")
	r.expect("Export the rows of the search of t000", "File", "Format")

	file := filepath.Join(t.TempDir(), "rows.csv")
	r.key("ctrl+u")
	r.typeText(file)
	r.key("enter", "enter", "enter")
	r.expect("exported 1 row (readable by you only) to")
	if !strings.Contains(query, "level=series") || !strings.Contains(query, "format=csv") {
		t.Errorf("the export asked %q, want the level and format of the search", query)
	}
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "patient,study,series\r\npat-a,stu-1,ser-000\r\n" {
		t.Fatalf("the file holds %q, %v", got, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Errorf("the file's mode is %v (%v), want owner only", info.Mode(), err)
	}

	// The same name again is refused before anything is asked of the server.
	r.key("E")
	r.key("ctrl+u")
	r.typeText(file)
	r.key("enter", "enter", "enter")
	r.expect("exists: name a")
}

// TestSearchExportWithoutTheRouteSaysSo guards a server that does not serve
// the export route: the screen shows the refusal and leaves no file.
func TestSearchExportWithoutTheRouteSaysSo(t *testing.T) {
	r := newRig(t, 140, 40, searchSetup)
	r.key("enter", "enter", "m", "s")
	r.key("enter", "enter", "enter", "enter")
	r.expect("Search of t000: series")
	r.key("E")
	file := filepath.Join(t.TempDir(), "rows.csv")
	r.key("ctrl+u")
	r.typeText(file)
	r.key("enter", "enter")
	r.refuse("exported")
	if _, err := os.Lstat(file); err == nil {
		t.Error("a refused export left a file")
	}
}

// TestCommandShownWrapsInsteadOfBeingCut guards the command line the screen
// teaches: one longer than the terminal continues on the next lines, each but
// the last ending in a backslash, so that lines pasted into a shell are the
// one command, and every line fits the width.
func TestCommandShownWrapsInsteadOfBeingCut(t *testing.T) {
	r := newRig(t, 80, 30, searchSetup)
	r.key("enter", "enter", "m", "s")
	r.key("enter", "enter", "enter", "enter")
	r.key("E")
	path := "/data/exports/" + strings.Repeat("a-long-directory-name/", 5) + "rows.csv"
	r.key("ctrl+u")
	r.typeText(path)
	var cmd []string
	for _, l := range r.lines() {
		if strings.HasPrefix(l, "$ nopacs") || (len(cmd) > 0 && strings.HasSuffix(cmd[len(cmd)-1], "\\")) {
			cmd = append(cmd, l)
		}
	}
	pasted := strings.ReplaceAll(strings.Join(cmd, "\n"), "\\\n", "")
	if want := "$ nopacs search export t000 --level series --format csv --out " + path; pasted != want {
		t.Fatalf("the command shown pastes as %q, want %q", pasted, want)
	}
	for _, l := range cmd {
		if w := width(l); w > 80 {
			t.Errorf("a command line is %d cells wide: %q", w, l)
		}
	}
}

// TestWrapCommandPastesAsTheCommand guards the wrapping of a command: for
// any width the lines, joined as a shell reads a backslash at a line's end,
// are the command with its spaces and quotes untouched; a break never falls
// inside single quotes.
func TestWrapCommandPastesAsTheCommand(t *testing.T) {
	cmds := []string{
		"$ nopacs backup create --out /var/folders/r7/314vv1bs1z9fr_ztv80qgncm0000gp/T/Test/001/n.backup",
		"$ nopacs a  b   c --name 'two words here' --x y",
		"$ nopacs store 'it'\\''s a long quoted name with many words in it' --z " + strings.Repeat("w", 70),
		"$ short",
	}
	for _, text := range cmds {
		for _, w := range []int{20, 40, 80, 120} {
			rows := wrapCommand(text, w)
			pasted := strings.ReplaceAll(strings.Join(rows, "\n"), "\\\n", "")
			if pasted != text {
				t.Errorf("width %d: %q pastes as %q", w, rows, pasted)
			}
			for _, row := range rows {
				if width(row) > w && !strings.Contains(row, "'") {
					t.Errorf("width %d: row %q is %d cells", w, row, width(row))
				}
			}
		}
	}
}

// TestResizeRefreshesTheCommandRows guards the room a screen has: the rows the
// command takes depend on the width, so a resize alone, before any frame is
// drawn, makes the body's height follow.
func TestResizeRefreshesTheCommandRows(t *testing.T) {
	r := newRig(t, 140, 30, searchSetup)
	r.key("enter", "enter", "m", "s")
	r.key("enter", "enter", "enter", "enter")
	r.key("E")
	r.key("ctrl+u")
	r.typeText("/data/exports/" + strings.Repeat("a-long-directory-name/", 3) + "rows.csv")
	wide := r.m.c.hintRows
	next, _ := r.m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	m := next.(model)
	if m.c.hintRows <= wide || m.c.hintRows != len(m.hintLines()) {
		t.Fatalf("rows %d after the resize, %d before; the command needs %d", m.c.hintRows, wide, len(m.hintLines()))
	}
}

// TestExportNoteKeepsTheReadableByYouOnlyWordsAtEightyColumns guards the
// status line after an export: the line cuts what does not fit at its end,
// so with a path of two hundred characters the note that the file is readable
// by its owner only must still show, the path shortened in its middle with
// its start and its file name kept.
func TestExportNoteKeepsTheReadableByYouOnlyWordsAtEightyColumns(t *testing.T) {
	r := newRig(t, 80, 30, searchSetup)
	r.fake.ExportHandler = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
		_, _ = w.Write([]byte("patient,study,series\r\npat-a,stu-1,ser-000\r\n"))
		w.Header().Set("Nopacs-Rows", "1")
		w.Header().Set("Nopacs-Complete", "true")
	}
	r.key("enter", "enter", "m", "s")
	r.key("enter", "enter", "enter", "enter")
	r.expect("Search of t000: series")
	r.key("E")
	dir := t.TempDir()
	for i := 0; len(dir) < 200; i++ {
		dir = filepath.Join(dir, strings.Repeat("d", 40))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Skipf("the system takes no path this long: %v", err)
	}
	file := filepath.Join(dir, "rows.csv")
	r.key("ctrl+u")
	r.typeText(file)
	r.key("enter", "enter", "enter")
	r.expect("exported 1 row (readable by you only) to ", "rows.csv")
	for _, l := range r.lines() {
		if w := width(l); w > 80 {
			t.Errorf("a line of the screen is %d cells wide: %q", w, l)
		}
	}
}

// TestMidTruncKeepsBothEnds guards the shortening of a path: a short one is
// untouched, a long one keeps its start and its end around one ellipsis and
// fits the width asked.
func TestMidTruncKeepsBothEnds(t *testing.T) {
	if got := midTrunc("/a/b.csv", 20); got != "/a/b.csv" {
		t.Errorf("a short path became %q", got)
	}
	long := "/data/" + strings.Repeat("x", 150) + "/rows.csv"
	got := midTrunc(long, 40)
	if width(got) > 40 || !strings.HasPrefix(got, "/data/") || !strings.HasSuffix(got, "/rows.csv") || strings.Count(got, ellipsis) != 1 {
		t.Errorf("midTrunc gave %q (%d cells)", got, width(got))
	}
}

// TestSearchExportOfASortedSearchKeepsOrChangesTheOrder guards the order of an
// export: a sorted search offers its order and the archived order on the
// export form, sends the sorted order by default and none when the archived
// order is picked, and the command shown beside the form follows the choice.
func TestSearchExportOfASortedSearchKeepsOrChangesTheOrder(t *testing.T) {
	var queries []string
	r := newRig(t, 140, 40, orderSetup)
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		queries = append(queries, req.URL.RawQuery)
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
		_, _ = w.Write([]byte("patient,study,series\r\n"))
		w.Header().Set("Nopacs-Rows", "0")
		w.Header().Set("Nopacs-Complete", "true")
	}
	r.key("enter", "enter", "m")
	r.expect("Search attributes of t000")
	r.addOrder("SeriesNumber", "largest first")
	r.key("r")
	r.expect("Search of t000: series")
	for i, pickArchived := range []bool{false, true} {
		r.key("E")
		r.expect("Export the rows of the search of t000", lblExportOrder, "as sorted: SeriesNumber desc")
		r.key("ctrl+u")
		r.typeText(filepath.Join(t.TempDir(), "rows.csv"))
		if pickArchived {
			r.key("down", "down", "right")
			r.expect("--out")
			if cmd := r.formOnTop().cmdOf(r.formOnTop()); strings.Contains(cmd, "--order") {
				t.Errorf("the command %q names an order after as archived was picked", cmd)
			}
		} else if cmd := r.formOnTop().cmdOf(r.formOnTop()); !strings.Contains(cmd, "--order 'SeriesNumber desc'") {
			t.Errorf("the command %q lacks the search's order", cmd)
		}
		if pickArchived {
			r.key("enter")
		} else {
			r.key("enter", "enter", "enter")
		}
		r.expect("exported 0 rows")
		if len(queries) != i+1 {
			t.Fatalf("%d exports reached the server, want %d", len(queries), i+1)
		}
		if has := strings.Contains(queries[i], "order="); has == pickArchived {
			t.Errorf("export %d asked %q: order present = %v, want %v", i, queries[i], has, !pickArchived)
		}
	}
}

// exportRows makes the fake answer an export with one row, and returns where
// the order the export asked for is kept.
func exportRows(r *rig) *string {
	asked := new(string)
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		*asked = req.URL.Query().Get("order")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
		_, _ = w.Write([]byte("patient,study,series\r\npat-a,stu-1,ser-three\r\n"))
		w.Header().Set("Nopacs-Rows", "1")
		w.Header().Set("Nopacs-Complete", "true")
	}
	return asked
}

// TestSearchExportOffersTheServersSortFields guards the order of an export:
// the form asks the server for the fields the level sorts by when it opens
// and offers each as a picked choice, smallest first and largest first, the
// search's own order first; a field picked reaches the command line shown and
// the export's request, and a field the server did not name is no choice.
func TestSearchExportOffersTheServersSortFields(t *testing.T) {
	r := newRig(t, 140, 40, orderSetup)
	asked := exportRows(r)
	r.key("enter", "enter", "m")
	r.addOrder("SeriesNumber", "largest first")
	r.key("s")
	r.key("enter", "enter", "enter", "enter")
	r.expect("Search of t000: series", "sorted by SeriesNumber desc")
	r.key("E")
	r.expect("Order of rows", "as sorted: SeriesNumber desc")
	f := r.formOnTop()
	i := f.index(lblExportOrder)
	if i < 0 || f.fields[i].choices[0] != "as sorted: SeriesNumber desc" || f.fields[i].choices[1] != exportAsArchived {
		t.Fatalf("the order field offers %v, want the search's own order, then the rows as archived", f.fields[i].choices)
	}
	for _, want := range []string{"Modality", "Modality desc", "SeriesNumber"} {
		if !slices.Contains(f.fields[i].choices, want) {
			t.Errorf("the order field offers %v, want it to offer %q, a field the server sorts by", f.fields[i].choices, want)
		}
	}
	if slices.Contains(f.fields[i].choices, "ImageType") || slices.Contains(f.fields[i].choices, "SeriesNumber desc") {
		t.Errorf("the order field offers %v: a field the server cannot sort by, or the search's own order twice", f.fields[i].choices)
	}
	r.pick(lblExportOrder, "Modality desc")
	r.expect("--order 'Modality desc'")
	file := filepath.Join(t.TempDir(), "rows.csv")
	r.focus("File")
	r.key("ctrl+u")
	r.typeText(file)
	r.submit()
	r.expect("exported 1 row (readable by you only) to")
	if *asked != "Modality desc" {
		t.Errorf("the export asked for the order %q, want the field picked, Modality desc", *asked)
	}
}

// TestSearchExportKeepsTheSearchOrderWhenTheFieldsCannotBeRead guards a
// server that refuses the read of the sort fields: the form says why, offers
// the search's order and the rows as archived only, and the export carries
// the search's order.
func TestSearchExportKeepsTheSearchOrderWhenTheFieldsCannotBeRead(t *testing.T) {
	r := newRig(t, 140, 40, orderSetup)
	asked := exportRows(r)
	r.key("enter", "enter", "m")
	r.addOrder("SeriesNumber", "largest first")
	r.key("s")
	r.key("enter", "enter", "enter", "enter")
	r.expect("Search of t000: series", "sorted by SeriesNumber desc")
	r.fake.FailWith(nopacsv1connect.SearchServiceListSearchAttributesProcedure, connect.CodeUnavailable, "the search tables are busy")
	r.key("E")
	r.expect("Order of rows", "could not be read", "the search tables are busy", "the rows keep the search's order")
	f := r.formOnTop()
	if got := f.fields[f.index(lblExportOrder)].choices; !slices.Equal(got, []string{"as sorted: SeriesNumber desc", exportAsArchived}) {
		t.Errorf("the order field offers %v, want the search's order and the rows as archived only", got)
	}
	file := filepath.Join(t.TempDir(), "rows.csv")
	r.focus("File")
	r.key("ctrl+u")
	r.typeText(file)
	r.submit()
	r.expect("exported 1 row (readable by you only) to")
	if *asked != "SeriesNumber desc" {
		t.Errorf("the export asked for the order %q, want the search's, SeriesNumber desc", *asked)
	}
}

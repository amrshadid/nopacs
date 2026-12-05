// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
	r.key("enter", "enter")
	r.expect("exported 1 row to")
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
	r.key("enter", "enter")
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

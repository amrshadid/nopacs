// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file writes the rows of a search to a file, as "nopacs search export"
// does: the server streams the rows and ends with trailers that prove it
// reached the last row, so a stream that stops anywhere else is refused and
// the file is not kept. The condition goes to the server and is never shown
// in a heading, a note or a log: it may hold what a person looked for by name.
// It is drawn only in the command line shown beside the screen, where the
// person who typed it reads the command they could run.

// lblExportOrder is the export form's order field; exportAsArchived is the
// choice that leaves the rows in the order they were archived in, and
// exportAsSorted begins the choice that keeps the search's own order.
const (
	lblExportOrder   = "Order of rows"
	exportAsArchived = "as archived"
	exportAsSorted   = "as sorted: "
)

// exportOrderUnreadMsg is the failure of the read of the fields the server
// sorts a level by, which the export form answers with a note and not with a
// refusal: the rows keep the search's order and the export goes on.
type exportOrderUnreadMsg struct{ err error }

// exportOrderFieldsCall reads the fields the server sorts the rows of a level
// by, for the export form: the form is usable while it runs, and a read that
// fails comes back as exportOrderUnreadMsg.
func exportOrderFieldsCall(c *ctx, owner int, tenant string, level v1.SearchLevel) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		fields, err := readOrderFields(ctx, cl, tenant, level)
		if err != nil {
			return exportOrderUnreadMsg{err}
		}
		return orderFieldsMsg{fields: fields}
	})
}

// exportOrderField is the order field of the export form: the search's own
// order first, if it has one, then the rows as archived, then each field the
// server sorts the level by, smallest first and largest first. A choice's word
// is what the command line's --order takes (a field, then " desc" for the
// largest first), so a field the server did not name is never a choice.
func exportOrderField(own []*v1.SearchOrder, fields []orderChoice, hint string) formField {
	f := formField{label: lblExportOrder, hint: hint}
	if len(own) > 0 {
		f.choices = append(f.choices, exportAsSorted+clean(orderWords(own)))
		f.labels = append(f.labels, exportAsSorted+clean(orderWords(own)))
	}
	f.choices = append(f.choices, exportAsArchived)
	f.labels = append(f.labels, exportAsArchived)
	for _, ch := range fields {
		for _, dir := range []struct{ suffix, words string }{{"", "smallest first"}, {" desc", "largest first"}} {
			if len(own) == 1 && own[0].GetField() == ch.field && own[0].GetDescending() == (dir.suffix != "") {
				continue
			}
			f.choices = append(f.choices, ch.field+dir.suffix)
			f.labels = append(f.labels, orderLabel(ch.field, ch.meaning)+", "+dir.words)
		}
	}
	return f
}

// exportOrderOf returns the order a value of the export form's order field
// stands for: the search's own order, none for the rows as archived, or the
// one field of a choice the server named.
func exportOrderOf(value string, own []*v1.SearchOrder) []*v1.SearchOrder {
	switch {
	case value == exportAsArchived:
		return nil
	case value == "" || strings.HasPrefix(value, exportAsSorted):
		return own
	}
	field, desc := strings.CutSuffix(value, " desc")
	return []*v1.SearchOrder{{Field: field, Descending: desc}}
}

// exportedMsg is the answer of an export that was written whole.
type exportedMsg struct {
	rows int
	path string
}

// exportCommand is the command that exports the same rows, with the condition
// typed on the search screen quoted for a shell, so the line pastes and runs
// as it stands.
func exportCommand(tenant string, p searchParams, format, path string) string {
	cmd := "nopacs search export " + clean(tenant)
	if p.query != "" {
		cmd += " " + shellWord(p.query)
	}
	cmd += " --level " + levelName(p.level)
	if len(p.order) > 0 {
		cmd += " --order '" + strings.ReplaceAll(clean(orderWords(p.order)), "'", `'\''`) + "'"
	}
	cmd += " --format " + clean(orWords(format, "csv")) + " --out " + clean(orWords(path, "FILE"))
	return cmd
}

// newSearchExportForm asks where to write the rows of a search and in which
// format, and in which order. It returns, with the form, the read of the
// fields the server sorts the level by, which the form offers as a picked
// choice when the answer comes.
func newSearchExportForm(c *ctx, tenant string, p searchParams) (screen, tea.Cmd) {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Export the rows of the search of " + clean(tenant),
		intro: []string{
			"Writes one row for each " + levelName(p.level) + " the search finds, with the labels that place it, its counts and the search fields indexed, as CSV or JSON Lines.",
			"The file is kept only when the server proves it reached the last row; it is made for you alone (readable by you only) and never written over a file that exists.",
		},
		fields: []formField{
			filled("File", "a path that does not exist yet", "./nopacs-search.csv"),
			{label: "Format", choices: []string{"csv", "jsonl"}},
		},
		verb:    "export",
		refusal: true,
		topic:   topicSearch,
	}
	// A search that is sorted exports in that order unless the person picks
	// the order the rows were archived in or another field: the choice is made
	// here, where the file is named, not found afterwards in a file sorted
	// another way. A search that is not sorted gets the field when the server
	// has fields to offer.
	asked := p
	if len(p.order) > 0 {
		f.fields = append(f.fields, exportOrderField(p.order, nil, "reading the fields the server sorts by; until they come the rows keep the search's order"))
	}
	pick := func(f formScreen) searchParams {
		asked.order = exportOrderOf(f.valueOf(lblExportOrder), p.order)
		return asked
	}
	f.cmdOf = func(f formScreen) string {
		return exportCommand(tenant, pick(f), f.valueOf("Format"), f.valueOf("File"))
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		path := f.valueOf("File")
		if path == "" {
			return nil, fault.New(fault.Invalid, "say which file to write")
		}
		if _, err := os.Lstat(path); err == nil {
			return nil, fault.New(fault.Conflict, clean(path)+" exists: name a file that does not, so nothing is written over")
		}
		return runSearchExport(c, f.id, tenant, pick(f), f.valueOf("Format"), path), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		switch m := msg.(type) {
		case exportedMsg:
			return f, backThen(1, exportedNote(c.w, m.rows, m.path), nil), true
		case orderFieldsMsg:
			return f.withOrderFields(p.order, m.fields), nil, true
		case exportOrderUnreadMsg:
			why := "the fields the server sorts by could not be read (" + refusalLine(m.err) + "): the rows keep " +
				map[bool]string{true: "the search's order", false: "the order they were archived in"}[len(p.order) > 0]
			if i := f.index(lblExportOrder); i >= 0 {
				f.fields = append([]formField{}, f.fields...)
				f.fields[i].hint = why
			} else {
				f.msg = why
			}
			return f, nil, true
		}
		return nil, nil, false
	}
	return f, exportOrderFieldsCall(c, f.id, tenant, p.level)
}

// withOrderFields returns the form with its order field offering the fields
// the server sorts the level by, the choice picked so far kept when it is
// still offered. Without a field to offer and no order of the search's own,
// the form is left as it is.
func (f formScreen) withOrderFields(own []*v1.SearchOrder, fields []orderChoice) formScreen {
	if len(fields) == 0 && len(own) == 0 {
		return f
	}
	f.fields = append([]formField{}, f.fields...)
	next := exportOrderField(own, fields, "the order of the rows in the file: the search's, the archive's, or one field the server sorts by")
	if i := f.index(lblExportOrder); i >= 0 {
		for j, w := range next.choices {
			if w == f.value(i) {
				next.sel = j
			}
		}
		f.fields[i] = next
	} else {
		f.fields = append(f.fields, next)
	}
	return f
}

// exportedNote is the line that says an export is whole. The status line cuts
// what does not fit at its end, so the note that the file is readable by its
// owner only comes before the path, and a path too long for the line is
// shortened in its middle, keeping its start and the file's name.
func exportedNote(w, rows int, path string) string {
	head := "exported " + plural(rows, "row") + " (readable by you only) to "
	tail := "; the condition is not kept"
	return head + midTrunc(clean(path), max(w-width(head)-width(tail), 16)) + tail
}

// midTrunc cuts s to at most n cells by replacing its middle with an
// ellipsis, keeping a third of what is left at the start and the rest at the
// end: a path keeps where it begins and what it is called.
func midTrunc(s string, n int) string {
	if width(s) <= n {
		return s
	}
	if n <= 1 {
		return trunc(s, n)
	}
	runes := []rune(s)
	keep := n - 1
	head, tail := keep/3, keep-keep/3
	// Wide characters count more than one cell: take fewer until it fits.
	for ; head+tail > 0; tail-- {
		if tail > len(runes)-head {
			continue
		}
		if out := string(runes[:head]) + ellipsis + string(runes[len(runes)-tail:]); width(out) <= n {
			return out
		}
	}
	return ellipsis
}

// runSearchExport streams the export to a file beside path and renames it
// into place once the server's trailers prove it whole. The stream has no
// deadline of its own: it lasts as long as the screen waits for it.
func runSearchExport(c *ctx, owner int, tenant string, p searchParams, format, path string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		rows, err := exportToFile(ctx, cl, tenant, p, format, path)
		if err != nil {
			return failMsg{err}
		}
		return exportedMsg{rows: rows, path: path}
	})
}

// exportToFile writes an export to path and returns how many rows the server
// counted; on any failure nothing is left at path.
func exportToFile(ctx context.Context, cl *client.Client, tenant string, p searchParams, format, path string) (int, error) {
	params := url.Values{"level": {levelName(p.level)}, "format": {orWords(format, "csv")}}
	if p.query != "" {
		params.Set("q", p.query)
	}
	if len(p.order) > 0 {
		params.Set("order", orderWords(p.order))
	}
	res, err := cl.OpenExport(ctx, tenant, params)
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return 0, client.ExportFailure(res)
	}
	// Private from its first byte, on Windows too, where a mode set after
	// would only set the read-only attribute.
	tmp, err := newfile.CreatePart(path, "export")
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	tw := &client.TailWriter{W: tmp}
	_, copyErr := io.Copy(tw, res.Body)
	rows, err := client.ExportProved(res, format == "jsonl", tw.Tail, copyErr)
	if err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, fault.Wrap(fault.Internal, err, "writing "+clean(path)+": "+err.Error())
	}
	// A file that appeared while the rows streamed is never replaced.
	if _, err := os.Lstat(path); err == nil {
		return 0, fault.New(fault.Conflict, clean(path)+" exists now: nothing was written over it")
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return 0, fault.Wrap(fault.Internal, err, "cannot write "+clean(path)+": "+err.Error())
	}
	return rows, nil
}

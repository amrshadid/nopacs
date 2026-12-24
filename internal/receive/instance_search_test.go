// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/search"
)

// instanceSearchRows reads every row of the instance search table of the
// tenant "lab", by SOP Instance UID, as "class number acquisition date time
// frames echo temporal image-type", NULL as "-" and the Image Type values
// joined in their order.
func instanceSearchRows(t *testing.T, e *env) map[string]string {
	t.Helper()
	file, err := (driver.SQLiteTenants{DataDir: e.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(e.ctx, `SELECT i.sop_instance_uid, i.sop_class_uid, i.instance_number, i.acquisition_number,
		i.content_date, i.content_time, i.number_of_frames, i.echo_numbers, i.temporal_position_identifier,
		(SELECT group_concat(v.image_type, '\') FROM (SELECT image_type FROM instance_search_image_type AS x
			WHERE x.instance_id = i.instance_id ORDER BY x.place) AS v)
		FROM instance_search AS i`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var uid string
		vals := make([]any, 9)
		dest := []any{&uid}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			switch v := v.(type) {
			case nil:
				parts[i] = "-"
			case float64:
				parts[i] = fmt.Sprint(v)
			default:
				parts[i] = fmt.Sprintf("%s", v)
			}
		}
		out[uid] = strings.Join(parts, " ")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// corpusHeaders reads the header of every file of the package's testdata,
// and of NOPACS_PYDICOM_CORPUS's directory when it names one, by name: a
// file that is not one DICOM can read is left out.
func corpusHeaders(t testing.TB) map[string]*header.Header {
	t.Helper()
	dirs := map[string]string{"receive": "testdata"}
	if d := os.Getenv("NOPACS_PYDICOM_CORPUS"); d != "" {
		dirs["pydicom"] = d
	}
	out := map[string]*header.Header{}
	for prefix, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, en := range entries {
			if en.IsDir() || slices.Contains([]string{".md", ".txt", ".py", ".json", ".gz", ".bz2", ".zip"}, filepath.Ext(en.Name())) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, en.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if h, err := header.Read(bytes.NewReader(b), int64(len(b))); err == nil {
				out[prefix+"/"+en.Name()] = h
			}
		}
	}
	return out
}

// TestInstanceRowOfTheHeaderIsTheLines guards the instance row the archive
// reads from a file's header, the data set its line's text is written from,
// instead of that text: for every corpus
// file it is what search.ExtractInstanceJSON reads from the data set the
// line keeps, the text a rebuild or a backfill reads, value for value; a
// header that gives no data set gives the zero row; one whose line omitted
// its data set for its length still gives its values.
func TestInstanceRowOfTheHeaderIsTheLines(t *testing.T) {
	hs := corpusHeaders(t)
	valued := 0
	for name, h := range hs {
		ds, err := h.Values()
		if err != nil {
			continue // an outline: its line keeps no data set and has no row
		}
		var in sidecar.Instance
		if js, err := header.DatasetJSON(ds); err == nil {
			in.Dataset = js
		}
		got, want := instanceRow(ds), search.ExtractInstanceJSON(in.KeptDataset())
		if !reflect.DeepEqual(got.Normal(), want.Normal()) {
			t.Errorf("%s: the header gives %+v, the line %+v", name, got.Normal().Cells, want.Normal().Cells)
		}
		if len(want.Cells) > 0 {
			valued++
		}
	}
	t.Logf("%d files compared, %d with values", len(hs), valued)
	if valued < 10 {
		t.Fatalf("%d of %d files gave a row with values", valued, len(hs))
	}
	// A data set past the line's bound is omitted from the line, yet its
	// header gives the values: a search by an instance's attribute is
	// answered from the row, where the line holds none to read.
	mr, err := hs["receive/MR_small.dcm"].Values()
	if err != nil {
		t.Fatal(err)
	}
	if r := instanceRow(mr); len(r.Cells) == 0 {
		t.Fatal("a header whose line is past the bound gives the zero row, want its values")
	}
	if r := instanceRow(nil); len(r.Cells) != 0 {
		t.Fatalf("no data set gives %+v, want the zero row", r.Cells)
	}
}

// BenchmarkInstanceRow measures what the instance row adds to each line the
// archive writes, on the one goroutine that merges a series' lines, beyond
// the data set and its text the line needs anyway: read from that data set
// (what the archive does) and from the line's text, for a CT and an MR file
// of the corpus.
func BenchmarkInstanceRow(b *testing.B) {
	hs := corpusHeaders(b)
	for _, name := range []string{"receive/ct5n-2062.dcm", "receive/MR_small.dcm"} {
		ds, err := hs[name].Values()
		if err != nil {
			b.Fatal(err)
		}
		js, err := header.DatasetJSON(ds)
		if err != nil {
			b.Fatal(err)
		}
		in := sidecar.Instance{Dataset: js}
		b.Run(filepath.Base(name)+"/dataset", func(b *testing.B) {
			for b.Loop() {
				instanceRow(ds)
			}
		})
		b.Run(filepath.Base(name)+"/line", func(b *testing.B) {
			b.SetBytes(int64(len(js)))
			for b.Loop() {
				search.ExtractInstanceJSON(in.KeptDataset())
			}
		})
	}
}

// TestArchiveWritesAnInstanceRowPerInstance guards the instance search rows
// written at archive: each instance archived has one row holding the values
// of its own file (PS3.3 C.7.6.1 General Image, C.12.1 SOP Common), not of
// its series' first one. The CT values are what pydicom reads from the same
// corpus files; the three MR instances share one series and differ in
// Instance Number and Image Type, and the one without an Image Type has no
// value of it.
func TestArchiveWritesAnInstanceRowPerInstance(t *testing.T) {
	e := newEnv(t, envOptions{})
	const ct = "1.2.840.10008.5.1.4.1.1.2"
	want := map[string]string{}
	ctWant := map[string]string{
		"ct2n-6293.dcm": "1 1 20010101 001546 - - - ORIGINAL\\PRIMARY\\LOCALIZER",
		"ct2n-6924.dcm": "2 2 20010101 001627 - - - ORIGINAL\\PRIMARY\\LOCALIZER",
		"ct5n-2062.dcm": "6 1 20010101 002753 - - - ORIGINAL\\PRIMARY\\AXIAL",
		"ct5n-2392.dcm": "7 1 20010101 002753 - - - ORIGINAL\\PRIMARY\\AXIAL",
		"ct5n-2693.dcm": "8 1 20010101 002753 - - - ORIGINAL\\PRIMARY\\AXIAL",
		"ct5n-3023.dcm": "9 2 20010101 002755 - - - ORIGINAL\\PRIMARY\\AXIAL",
		"ct5n-3353.dcm": "10 2 20010101 002755 - - - ORIGINAL\\PRIMARY\\AXIAL",
	}
	for _, name := range studyFiles {
		b := corpus(t, name)
		e.sendBytes(b, Received)
		want[uidOf(t, b)] = ct + " " + ctWant[name]
	}
	const mr = "1.2.840.10008.5.1.4.1.1.4"
	mrFile := corpus(t, "MR_small.dcm")
	for i, imageType := range []string{`ORIGINAL\PRIMARY\M\ND`, `DERIVED\SECONDARY\LOCALIZER`, ""} {
		uid := fmt.Sprintf("1.2.826.0.1.3680043.8.498.81%d", i)
		b := rewrite(t, mrFile, "", func(ds *dataset.Dataset) {
			_ = ds.SetTextValue(tag.New(0x0008, 0x0018), "UI", uid)
			_ = ds.SetTextValue(tag.New(0x0020, 0x0013), "IS", fmt.Sprint(20-i))
			ds.Remove(tag.New(0x0008, 0x0008))
			if imageType != "" {
				_ = ds.SetTextValue(tag.New(0x0008, 0x0008), "CS", imageType)
			}
		})
		e.sendBytes(b, Received)
		it := imageType
		if it == "" {
			it = "-"
		}
		want[uid] = fmt.Sprintf("%s %d 0 - - - 1 - %s", mr, 20-i, it)
	}
	rs := e.settle(2)
	for _, r := range rs {
		if !done(r) {
			t.Fatalf("reception %s, want done", r.State)
		}
	}
	got := instanceSearchRows(t, e)
	if len(got) != len(want) {
		t.Fatalf("%d rows %v, want %d", len(got), got, len(want))
	}
	for uid, w := range want {
		if got[uid] != w {
			t.Errorf("instance %s: row %q, want %q", uid, got[uid], w)
		}
	}
}

// TestALineWithoutItsDatasetStillGivesItsHeadersValues guards an instance
// whose data set is too large for its line (the line says
// dataset_omitted): its row is written with the values of its own header,
// so a search by an instance's attribute finds it without reading its file.
func TestALineWithoutItsDatasetStillGivesItsHeadersValues(t *testing.T) {
	file := perFrameFile(t, 20000)
	uid := uidOf(t, file)
	for _, c := range []struct {
		name   string
		limit  int64
		values bool
	}{
		{"a header within the limit", 256 << 20, true},
		// A header past the limit is read as an outline: it has no values at
		// all, rather than values guessed from another instance.
		{"a header past the limit", 1 << 20, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, envOptions{headerLimit: func(context.Context) (int64, error) { return c.limit, nil }})
			e.sendBytes(file, Received)
			rs := e.settle(1)
			if !done(rs[0]) {
				t.Fatalf("reception %s, want done", rs[0].State)
			}
			_, lines := sidecarOf(t, e, seriesPaths(t, e, rs)[0])
			if len(lines) != 1 || !lines[0].DatasetOmitted {
				t.Fatalf("lines %+v, want one with its data set omitted", lines)
			}
			got := instanceSearchRows(t, e)
			if len(got) != 1 {
				t.Fatalf("rows %v, want one", got)
			}
			if c.values {
				if !strings.HasPrefix(got[uid], "1.2.840.10008.5.1.4.1.1.4 ") {
					t.Fatalf("row %q, want the SOP Class UID of its header", got[uid])
				}
			} else if w := "- - - - - - - - -"; got[uid] != w {
				t.Fatalf("row %q, want %q", got[uid], w)
			}
		})
	}
}

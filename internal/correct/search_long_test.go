// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The corrections of files whose data set is longer than a line of the
// series' metadata keeps: the search tables are then read from the files.

const (
	// longSeriesUID is the series the tests archive; longSOP begins its
	// instances' SOP Instance UIDs, "1" and "2" after it.
	longSeriesUID = "2.25.7001"
	longSOP       = "2.25.7002."
	// tagPatientName, tagPhysician and tagDescription are the attributes the
	// tests change: built in, extra, and kept by the catalog too.
	tagPatientName = 0x00100010
	tagPhysician   = 0x00321032
	tagDescription = 0x0008103E
)

// passAllJudge lets every edit through: these tests are of the search tables.
type passAllJudge struct{}

// JudgeEdit refuses nothing.
func (passAllJudge) JudgeEdit(context.Context, EditedFile) error { return nil }

// longSearch is a tenant holding one series of two instances, each data set
// too long for its line, with Requesting Physician an extra search attribute.
type longSearch struct {
	*rig
	e  *Engine
	s  tenant.CatalogSeries
	db *sql.DB
}

// withValues returns file with the text changes made.
func withValues(t *testing.T, file []byte, changes ...EditChange) []byte {
	t.Helper()
	out, err := receive.RewriteFile(file, 0, func(ds *dataset.Dataset) error { return applyChanges(ds, changes) })
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// longInstance returns instance n of the series, its values naming who.
func longInstance(t *testing.T, n int, who string) []byte {
	t.Helper()
	b, err := rewriteUIDs(corpusBytes(t, "MR_small.dcm")[0], map[uint32]string{0x0020000E: longSeriesUID, 0x00080018: longSOP + fmt.Sprint(n)})
	if err != nil {
		t.Fatal(err)
	}
	return testkit.LongHeader(t, withValues(t, b, EditChange{Tag: tagPatientName, Value: who + "^Patient"},
		EditChange{Tag: tagPhysician, Value: who + "^Physician"}, EditChange{Tag: tagDescription, Value: who + " described"}), 6000)
}

// newLongSearch archives the series: the first instance's values name First,
// the second's Later.
func newLongSearch(t *testing.T, pg bool) *longSearch {
	t.Helper()
	r := newRig(t, pg)
	e := r.engineWith(func(c *Config) { c.Judge = passAllJudge{} })
	if _, _, err := r.p.(tenant.SearchExtras).AddSearchExtra(r.ctx, tenant.SearchExtraAdd{JobID: "none", Attribute: "RequestingPhysician", Now: time.Now()},
		r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	p := r.pipeline()
	r.acceptBytes(p, longInstance(t, 1, "First"))
	r.acceptBytes(p, longInstance(t, 2, "Later"))
	r.waitEnded()
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	l := &longSearch{rig: r, e: e, s: r.seriesWith(2)}
	driverName, addr := "pgx", r.addr
	if !pg {
		file, err := (driver.SQLiteTenants{DataDir: r.dataDir}).Path("lab")
		if err != nil {
			t.Fatal(err)
		}
		driverName, addr = "sqlite", file+"?_pragma=busy_timeout(10000)"
	} else {
		// The pool's own setting, which database/sql does not know.
		addr = strings.Replace(addr, "pool_max_conns=3&", "", 1)
	}
	db, err := sql.Open(driverName, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	l.db = db
	for _, in := range r.held(pathOf(l.s)) {
		if line := r.lineFor(pathOf(l.s), in.SOPInstanceUID); !line.DatasetOmitted {
			t.Fatal("the fixture's data set is not too long for its line")
		}
	}
	l.want("archived", "First", "Later")
	return l
}

// tables returns every row of every search table as text, in one order.
func (l *longSearch) tables() string {
	l.t.Helper()
	var out []string
	for _, table := range append(search.Tables(), search.InstanceTables()...) {
		rows, err := l.db.QueryContext(l.ctx, "SELECT * FROM "+table) // #nosec G202 -- a table's constant name.
		if err != nil {
			l.t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			l.t.Fatal(err)
		}
		for rows.Next() {
			vals, at := make([]any, len(cols)), make([]any, len(cols))
			for i := range vals {
				at[i] = &vals[i]
			}
			if err := rows.Scan(at...); err != nil {
				l.t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%s %v", table, vals))
		}
		if err := rows.Err(); err != nil {
			l.t.Fatal(err)
		}
		_ = rows.Close()
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// want fails unless the search finds the series by who's values, each of the
// three attributes, and no search table holds a trace of the others.
func (l *longSearch) want(when, who string, others ...string) {
	l.t.Helper()
	l.wantFound(when, `PatientName == "`+who+`^Patient"`, 1)
	l.wantFound(when, `RequestingPhysician == "`+who+`^Physician"`, 1)
	l.wantFound(when, `SeriesDescription == "`+who+` described"`, 1)
	l.wantNoTrace(when, others...)
}

// wantNoTrace fails when a search table holds one of words, in any case.
func (l *longSearch) wantNoTrace(when string, words ...string) {
	l.t.Helper()
	text := strings.ToLower(l.tables())
	for _, w := range words {
		if strings.Contains(text, strings.ToLower(w)) {
			l.t.Errorf("%s: the search tables still hold %q:\n%s", when, w, text)
		}
	}
}

// undo undoes the correction and fails unless the search tables hold what
// they held before it.
func (l *longSearch) undo(id, before string) {
	l.t.Helper()
	if _, err := l.e.Undo(l.ctx, id, "a mistake", l.audit(), nil); err != nil {
		l.t.Fatal(err)
	}
	// Every search table is what it was, the instances' rows of a long
	// header included: a correction reads them from the files, not from
	// lines that hold no data set.
	if after := l.tables(); after != before {
		l.t.Errorf("after the undo the search tables hold\n%s\nwant\n%s", after, before)
	}
}

// first returns the target of the series' first instance.
func (l *longSearch) first() tenant.CorrectionTarget {
	t := seriesTarget(l.s)
	t.Instance = longSOP + "1"
	return t
}

// revise publishes file as the first instance's next revision, as a run of a
// profile again does, the series' description now description.
func (l *longSearch) revise(file []byte, description string) tenant.Correction {
	l.t.Helper()
	targets, err := l.e.editTargets(l.ctx, l.first())
	if err != nil || len(targets) != 1 {
		l.t.Fatalf("the instance's targets = %d, %v", len(targets), err)
	}
	c, err := l.e.Revise(l.ctx, ReviseRequest{Target: l.first(), OldSHA256: targets[0].SHA256, File: file,
		Profile: tenant.ProfileRef{Name: "research", Version: 2}, Values: []EditChange{setDescription(description)}, Reason: "profile re-run", Audit: l.audit()})
	if err != nil || c.State != record.StateCommitted {
		l.t.Fatalf("the revision = %s (%q), %v", c.State, c.StateReason, err)
	}
	return c
}

// TestEditOfALongHeaderLeavesNoOldSearchValue guards the search tables after
// an edit of files whose data set is too long for their lines: a value set is
// found, and no table keeps the value replaced, removed or emptied; the
// undo gives every row back; on each database type.
func TestEditOfALongHeaderLeavesNoOldSearchValue(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		before := l.tables()
		c, err := l.editNow(l.e, seriesTarget(l.s), EditChange{Tag: tagPatientName, Value: "Third^Patient"},
			EditChange{Tag: tagPhysician, Remove: true}, EditChange{Tag: tagDescription})
		if err != nil || c.State != record.StateCommitted {
			t.Fatalf("the edit = %s (%q), %v", c.State, c.StateReason, err)
		}
		l.wantFound("edited", `PatientName == "Third^Patient"`, 1)
		l.wantFound("edited", `Modality == "MR" and RequestingPhysician absent and SeriesDescription absent`, 1)
		l.wantNoTrace("edited", "First", "Later")
		l.wantInstanceRows("edited", before)
		l.undo(c.ID, before)
	})
}

// TestReviseOfALongHeaderLeavesNoOldSearchValue guards the same of a revision
// a run of a profile again made, which removes the Series Description and the
// extra attribute's value: neither stays in a search table; on each database
// type.
func TestReviseOfALongHeaderLeavesNoOldSearchValue(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		before := l.tables()
		c := l.revise(withValues(t, longInstance(t, 1, "First"), EditChange{Tag: tagDescription, Remove: true},
			EditChange{Tag: tagPhysician, Remove: true}), "")
		l.wantFound("run again", `PatientName == "First^Patient"`, 1)
		l.wantFound("run again", `Modality == "MR" and RequestingPhysician absent and SeriesDescription absent`, 1)
		l.wantNoTrace("run again", "First described", "First^Physician")
		l.wantInstanceRows("run again", before)
		l.undo(c.ID, before)
	})
}

// TestEditOfAnUnreadableLongHeaderEmptiesTheSearchRow guards the rule for a
// new revision whose header cannot be read back: the series keeps no search
// value, the extra attributes' included, never those of the revision
// before; on each database type.
func TestEditOfAnUnreadableLongHeaderEmptiesTheSearchRow(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		e := l.engineWith(func(c *Config) {
			c.Judge = passAllJudge{}
			c.OpenStorage = func(context.Context, string) (blob.Store, error) { return otherSizeStore{l.storage}, nil }
		})
		if c, err := l.editNow(e, seriesTarget(l.s), EditChange{Tag: tagPatientName, Value: "Third^Patient"}); err != nil || c.State != record.StateCommitted {
			t.Fatalf("the edit = %s (%q), %v", c.State, c.StateReason, err)
		}
		l.wantFound("edited", `PatientName absent and RequestingPhysician absent and SeriesDescription absent`, 1)
		l.wantNoTrace("edited", "First", "Later", "Third")
	})
}

// otherSizeStore is a storage that says every object is a byte longer than
// it is, so a header is not read from it.
type otherSizeStore struct{ blob.Store }

// Stat answers the object's size and one more byte.
func (s otherSizeStore) Stat(ctx context.Context, key string) (blob.Info, error) {
	info, err := s.Store.Stat(ctx, key)
	info.Size++
	return info, err
}

// TestReplaceByALongHeaderLeavesNoOldSearchValue guards the search tables
// after a replace by a file whose data set is too long for its line, the line
// given without it and with it: the corrected file's values are found and no
// table keeps those of the file replaced.
func TestReplaceByALongHeaderLeavesNoOldSearchValue(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmt.Sprintf("line holds it %v", held), func(t *testing.T) {
			onBoth(t, func(t *testing.T, pg bool) {
				l := newLongSearch(t, pg)
				before := l.tables()
				path := pathOf(l.s)
				in := l.held(path)[0]
				corrected := longInstance(t, 1, "Third")
				line := l.lineFor(path, in.SOPInstanceUID)
				line.Dataset = nil
				if held {
					h, err := header.ReadWithin(bytes.NewReader(corrected), int64(len(corrected)), header.MaxHeader)
					if err != nil {
						t.Fatal(err)
					}
					if line.Dataset, err = h.DICOMJSON(); err != nil || len(line.Dataset) <= sidecar.MaxDataset {
						t.Fatalf("the data set is %d bytes (%v), want it past a line's", len(line.Dataset), err)
					}
					line.DatasetOmitted = false
				}
				q := l.holdDifferent(l.s, in, corrected)
				c, err := l.e.Replace(l.ctx, ReplaceRequest{Quarantine: q, Storage: "main", Path: path, UID: in.SOPInstanceUID,
					Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(corrected)), nil }, Line: line,
					Reason: "corrected re-send", Audit: l.audit()})
				if err != nil || c.State != record.StateCommitted {
					t.Fatalf("the replace = %s (%q), %v", c.State, c.StateReason, err)
				}
				l.want("replaced", "Third", "First", "Later")
				l.wantInstanceRows("replaced", before)
			})
		})
	}
}

// TestDeleteBeforeALongHeaderGivesItsSearchValues guards the search row of a
// series whose first instance is deleted and whose next one's data set is too
// long for its line: the values are the next file's, read from it, and the
// undo gives the first file's back; on each database type.
func TestDeleteBeforeALongHeaderGivesItsSearchValues(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		before := l.tables()
		d, err := l.deleteNow(l.e, l.first())
		if err != nil {
			t.Fatal(err)
		}
		l.want("the first deleted", "Later", "First")
		l.undo(d.ID, before)
	})
}

// TestUndoOfALongHeaderAfterAFill guards an undo after an attribute was added
// and filled while the correction stood, when the line of the file put back
// omits its data set. The undo of a delete reads the value from the file. The
// undo of an edit has the kept row alone, read before the attribute was: it
// leaves the attribute with no value, never the undone revision's; on each
// database type.
func TestUndoOfALongHeaderAfterAFill(t *testing.T) {
	named := func(who string) string { return `InstitutionName == "` + who + `"` }
	institution := func(file []byte, who string) []byte {
		return withValues(t, file, EditChange{Tag: 0x00080080, Value: who})
	}
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		c := l.revise(institution(longInstance(t, 1, "First"), "ONE"), "First described")
		if _, err := l.e.PurgeNow(l.ctx, c.ID, l.audit(), nil); err != nil {
			t.Fatal(err)
		}
		d, err := l.deleteNow(l.e, l.first())
		if err != nil {
			t.Fatal(err)
		}
		l.fill(l.e, l.addFilled("InstitutionName"))
		l.wantFound("filled while deleted", named("ONE"), 0)
		if _, err := l.e.Undo(l.ctx, d.ID, "a mistake", l.audit(), nil); err != nil {
			t.Fatal(err)
		}
		l.wantFound("the delete undone", named("ONE"), 1)
		l.want("the delete undone", "First", "Later")
	})
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		c := l.revise(institution(longInstance(t, 1, "First"), "ONE"), "First described")
		l.fill(l.e, l.addFilled("InstitutionName"))
		l.wantFound("filled after the revision", named("ONE"), 1)
		if _, err := l.e.Undo(l.ctx, c.ID, "a mistake", l.audit(), nil); err != nil {
			t.Fatal(err)
		}
		l.wantFound("the revision undone", named("ONE"), 0)
		l.want("the revision undone", "First", "Later")
	})
}

// TestALongRowIsHeldWithoutItsSequences guards the memory of a correction of
// many series: the row kept of a long header until the publish holds none of
// the sequences that make it long, and still the elements an attribute
// added in between is read from.
func TestALongRowIsHeldWithoutItsSequences(t *testing.T) {
	r := newRig(t, false)
	b := longInstance(t, 1, "First")
	if _, err := r.storage.Put(r.ctx, "long.dcm", bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	row, err := searchRow(r.ctx, r.storage, sidecar.Instance{SOPInstanceUID: longSOP + "1", Key: "long.dcm", Size: int64(len(b)),
		SHA256: sha256Text(sha256.Sum256(b)), DatasetOmitted: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(row.Header); n == 0 || n > 64<<10 {
		t.Errorf("the row holds a header of %d bytes, want at most 64 KiB", n)
	}
	x, err := search.CheckExtra("RequestingPhysician")
	if err != nil {
		t.Fatal(err)
	}
	if got := search.ExtractExtras(row.Header, []search.Extra{x})["RequestingPhysician"]; !strings.Contains(fmt.Sprint(got), "First^Physician") {
		t.Errorf("the extra attribute read from the row is %v", got)
	}
}

// wantInstanceRows fails when the instance tables hold other than they did
// in before, a listing of the search tables: a correction changes no
// attribute of an instance, so the values a long header's instance was found
// by stay, read from its new file.
func (l *longSearch) wantInstanceRows(when, before string) {
	l.t.Helper()
	only := func(listing string) string {
		var keep []string
		for _, line := range strings.Split(listing, "\n") {
			if strings.HasPrefix(line, search.InstanceTable) {
				keep = append(keep, line)
			}
		}
		return strings.Join(keep, "\n")
	}
	if got := only(l.tables()); got != only(before) {
		l.t.Errorf("%s: the instance tables hold\n%s\nwant\n%s", when, got, only(before))
	}
}

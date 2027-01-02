// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The search values a delete or its undo could not read, read again by the
// passes that follow (SearchOwed).

// unreadable is a storage whose reads fail while the key read holds what
// down returns; nothing fails while that is empty.
type unreadable struct {
	blob.Store
	down atomic.Value
	// hang makes a read that fails wait for its context to end first.
	hang bool
	// answer, when set, is what such a read answers; otherwise it is that the
	// storage does not answer.
	answer func() (io.ReadCloser, error)
	// reads counts them, and recalls the recalls asked of the storage.
	reads, recalls atomic.Int64
}

// Read fails as the storage says.
func (u *unreadable) Read(ctx context.Context, key string, off, n int64) (io.ReadCloser, error) {
	down, _ := u.down.Load().(string)
	if down == "" || !strings.Contains(key, down) {
		return u.Store.Read(ctx, key, off, n)
	}
	u.reads.Add(1)
	if u.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if u.answer != nil {
		return u.answer()
	}
	return nil, fault.New(fault.Unavailable, "the test's storage does not answer")
}

// Recall counts the recall, and asks for none.
func (u *unreadable) Recall(context.Context, string, blob.RecallRequest) (blob.Recall, error) {
	u.recalls.Add(1)
	return blob.Recall{}, nil
}

// Close leaves the storage open: the rig closes it.
func (*unreadable) Close() error { return nil }

// owedOn returns the reader of the rig's series over the storage st, its
// clock ahead of now by later.
func (r *rig) owedOn(st blob.Store, log *logged, later time.Duration) SearchOwed {
	r.t.Helper()
	e := r.engineWith(func(c *Config) {
		c.OpenStorage = func(context.Context, string) (blob.Store, error) { return st, nil }
	})
	return SearchOwed{Store: r.p, Storages: func() OwedStorages { return fillStorages{e} },
		Now: func() time.Time { return time.Now().Add(later) }, Log: slog.New(log)}
}

// wantPass runs a pass and fails unless it found series due as want says.
func (r *rig) wantPass(when string, o SearchOwed, want bool) {
	r.t.Helper()
	if did, err := o.Pass(r.ctx); err != nil || did != want {
		r.t.Errorf("%s: the pass found series due: %v (%v), want %v", when, did, err, want)
	}
}

// wantOwing fails unless n series owe search values.
func (r *rig) wantOwing(when string, n int64) {
	r.t.Helper()
	if got, err := r.p.SeriesOwingSearch(r.ctx); err != nil || got != n {
		r.t.Errorf("%s: %d series owe search values (%v), want %d", when, got, err, n)
	}
}

// arrive archives instance i of series s, its description as given.
func (r *rig) arrive(p *receive.Pipeline, s, i int, description string) {
	r.t.Helper()
	t := r.t.(*testing.T)
	b, err := rewriteUIDs(corpusBytes(t, "MR_small.dcm")[0],
		map[uint32]string{0x0020000E: fmt.Sprintf("2.25.710%d", s), 0x00080018: fmt.Sprintf("2.25.720%d.%d", s, i)})
	if err != nil {
		t.Fatal(err)
	}
	r.acceptBytes(p, withValues(t, b, EditChange{Tag: tagDescription, Value: description}))
}

// short archives n series of two instances, the values of each instance
// naming its own, and returns the series.
func (r *rig) short(n int) []tenant.CatalogSeries {
	r.t.Helper()
	p := r.pipeline()
	for s := 1; s <= n; s++ {
		for i, who := range []string{"First", "Later"} {
			r.arrive(p, s, i+1, fmt.Sprintf("%s of %d", who, s))
		}
	}
	r.waitEnded()
	if err := p.Stop(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	out := make([]tenant.CatalogSeries, n)
	for _, s := range r.seriesList() {
		for i := range out {
			if s.SeriesUID == fmt.Sprintf("2.25.710%d", i+1) {
				out[i] = s
			}
		}
	}
	return out
}

// deleteFirsts deletes the first instance of each of the series short
// archived, in their order, and returns the deletes.
func (r *rig) deleteFirsts(e *Engine, series []tenant.CatalogSeries) []tenant.Correction {
	r.t.Helper()
	out := make([]tenant.Correction, len(series))
	for i, s := range series {
		target := seriesTarget(s)
		target.Instance = fmt.Sprintf("2.25.720%d.1", i+1)
		var err error
		if out[i], err = r.deleteNow(e, target); err != nil {
			r.t.Fatal(err)
		}
	}
	return out
}

// over returns an engine over the storage st, its log kept in log.
func (r *rig) over(st blob.Store, log *logged) *Engine {
	r.t.Helper()
	return r.engineWith(func(c *Config) {
		c.Log, c.Judge = slog.New(log), passAllJudge{}
		c.OpenStorage = func(context.Context, string) (blob.Store, error) { return st, nil }
	})
}

// TestValuesAStorageDidNotGiveAreReadAgain guards a series' search values
// after a delete of the instance they were read from, when the storage did
// not answer as the next one was to be read: the series is not found by the
// next one's values, and not by the deleted one's; a later pass finds it by
// the next one's; and one file the storage never answers for, read first and
// so holding back the other series once, does not hold them back again: the
// pass after the wait reads another first; on each database type.
func TestValuesAStorageDidNotGiveAreReadAgain(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		series := r.short(2)
		log, st := &logged{}, &unreadable{Store: r.storage}
		st.down.Store("/")
		r.deleteFirsts(r.over(st, log), series)
		if !log.has("keeps none until they are read again") {
			t.Errorf("no warning says the values will be read again: %q", log.msgs)
		}
		for i := 1; i <= 2; i++ {
			r.wantFound("deleted", fmt.Sprintf(`SeriesDescription == "First of %d"`, i), 0)
			r.wantFound("deleted", fmt.Sprintf(`SeriesDescription == "Later of %d"`, i), 0)
		}
		r.wantOwing("deleted", 2)

		st.down.Store(series[0].Label)
		r.wantPass("the first series' file not answered for", r.owedOn(st, log, 0), true)
		r.wantOwing("the first series' file not answered for", 2)
		r.wantPass("before the wait is over", r.owedOn(st, log, 0), false)
		r.wantPass("still not answered for, after the wait", r.owedOn(st, log, 2*time.Minute), true)
		r.wantFound("still not answered for, after the wait", `SeriesDescription == "Later of 1"`, 0)
		r.wantFound("still not answered for, after the wait", `SeriesDescription == "Later of 2"`, 1)
		r.wantOwing("still not answered for, after the wait", 1)
		if !log.has("still cannot be read") || !log.has("were read again, and it is found by them") {
			t.Errorf("the passes did not say what they read and what they could not: %q", log.msgs)
		}

		st.down.Store("")
		r.wantPass("answered for", r.owedOn(st, log, 10*time.Minute), true)
		r.wantFound("answered for", `SeriesDescription == "Later of 1"`, 1)
		r.wantFound("answered for", `SeriesDescription == "First of 1"`, 0)
		r.wantOwing("answered for", 0)
	})
}

// TestAFileMissingOrDamagedHoldsBackNoOtherSeries guards a pass over a
// storage that answers and holds one series' metadata missing or not in its
// form: the other series are read in the same pass, and that one stays owed.
func TestAFileMissingOrDamagedHoldsBackNoOtherSeries(t *testing.T) {
	for name, answer := range map[string]func() (io.ReadCloser, error){
		"missing": func() (io.ReadCloser, error) { return nil, fault.New(fault.NotFound, "no such object") },
		"damaged": func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("not a metadata file")), nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			series := r.short(2)
			st := &unreadable{Store: r.storage}
			st.down.Store("/")
			r.deleteFirsts(r.over(st, &logged{}), series)
			st.answer = answer
			st.down.Store(series[0].Label)
			r.wantPass(name, r.owedOn(st, &logged{}, 0), true)
			r.wantFound(name, `SeriesDescription == "Later of 2"`, 1)
			r.wantOwing(name, 1)
		})
	}
}

// onStorages is the tenant's database with each series due said to be on the
// storage of names, and is the tenant's storages too, by name.
type onStorages struct {
	tenant.SearchOwing
	names  map[string]string // by series label
	stores map[string]blob.Store
}

// SearchOwedDue answers the series due with the storage of each.
func (o onStorages) SearchOwedDue(ctx context.Context, after tenant.SearchOwed, now time.Time, limit int) ([]tenant.SearchOwed, error) {
	due, err := o.SearchOwing.SearchOwedDue(ctx, after, now, limit)
	for i := range due {
		due[i].Storage = o.names[due[i].Path.Series]
	}
	return due, err
}

// Get returns the storage named name.
func (o onStorages) Get(_ context.Context, name string) (blob.Store, error) {
	return o.stores[name], nil
}

// Close closes nothing: the rig does.
func (onStorages) Close() {}

// TestAStorageThatAnswersUnavailableIsAskedOnce guards a pass over two
// storages, one of which ends its own wait and answers that it is
// unavailable, long before the pass's limit: it is asked once, its series put
// off, and the series of the other storage, listed after them, are read in
// the same pass.
func TestAStorageThatAnswersUnavailableIsAskedOnce(t *testing.T) {
	r := newRig(t, false)
	series := r.short(4)
	st := &unreadable{Store: r.storage}
	st.down.Store("/")
	r.deleteFirsts(r.over(st, &logged{}), series)
	st.reads.Store(0)
	two := onStorages{SearchOwing: r.p, names: map[string]string{}, stores: map[string]blob.Store{"silent": st, "healthy": r.storage}}
	for i, s := range series {
		two.names[s.Label] = []string{"silent", "silent", "silent", "healthy"}[i]
	}
	o := r.owedOn(st, &logged{}, 0)
	o.Store, o.Storages = two, func() OwedStorages { return two }
	r.wantPass("one storage unavailable", o, true)
	if n := st.reads.Load(); n != 1 {
		t.Errorf("the storage that does not answer was asked %d times in one pass, want once", n)
	}
	r.wantFound("one storage unavailable", `SeriesDescription == "Later of 4"`, 1)
	r.wantOwing("one storage unavailable", 3)
}

// TestAColdOrMissingFileStaysOwed guards a series whose values are in a file
// its storage holds in a cold tier, or does not find: a delete notes what it
// could not read, and so does an undo; no pass takes such a file for one
// without a header, and none recalls it; once the file answers the series is
// found by its values; on each database type.
func TestAColdOrMissingFileStaysOwed(t *testing.T) {
	const (
		later     = `PatientName == "Later^Patient"`
		first     = `PatientName == "First^Patient"`
		institute = `InstitutionName == "TOSHIBA"`
	)
	for name, answer := range map[string]error{
		"cold":    fault.Wrap(fault.Unavailable, blob.ErrNotOnline, "held cold"),
		"missing": fault.New(fault.NotFound, "no such object"),
	} {
		t.Run(name, func(t *testing.T) {
			onBoth(t, func(t *testing.T, pg bool) {
				l := newLongSearch(t, pg)
				log, st := &logged{}, &unreadable{Store: l.storage, answer: func() (io.ReadCloser, error) { return nil, answer }}
				e := l.over(st, log)
				// The files alone: the metadata, which is small, is at hand.
				st.down.Store("data/")
				d, err := l.deleteNow(e, l.first())
				if err != nil {
					t.Fatal(err)
				}
				if st.reads.Load() == 0 {
					t.Fatal("the delete asked for no file: the fixture's metadata holds the values")
				}
				l.wantOwing("deleted", 1)
				l.wantPass("the file not at hand", l.owedOn(st, log, 0), true)
				l.wantFound("the file not at hand", later, 0)
				l.wantFound("the file not at hand", first, 0)
				l.wantOwing("the file not at hand", 1)
				if log.has("holds no header") {
					t.Errorf("the log calls the file one without a header: %q", log.msgs)
				}
				st.down.Store("")
				l.wantPass("the file at hand", l.owedOn(st, log, 2*time.Minute), true)
				l.wantFound("the file at hand", later, 1)
				l.wantOwing("the file at hand", 0)

				l.fill(e, l.addFilled("InstitutionName"))
				st.down.Store("data/")
				if _, err := e.Undo(l.ctx, d.ID, "the wrong file", l.audit(), nil); err != nil {
					t.Fatal(err)
				}
				l.wantFound("undone, the file not at hand", institute, 0)
				l.wantOwing("undone, the file not at hand", 1)
				st.down.Store("")
				l.wantPass("undone, the file at hand", l.owedOn(st, log, 2*time.Minute), true)
				l.wantFound("undone, the file at hand", institute, 1)
				l.wantFound("undone, the file at hand", first, 1)
				l.wantOwing("undone, the file at hand", 0)
				if n := st.recalls.Load(); n != 0 {
					t.Errorf("reading the values asked for %d recalls, want none", n)
				}
			})
		})
	}
}

// TestAnEditUndoneAfterAnArrivalLeavesNoEditedValue guards a series that owes
// its values, given those of a file that arrives above its lowest, edited
// whole and the edit undone: the edit wrote the lowest file's values, which
// the undo takes back, and the series is found by the lowest file's own,
// neither by the edited ones nor by those of the file that arrived; on each
// database type.
func TestAnEditUndoneAfterAnArrivalLeavesNoEditedValue(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		series := r.short(1)
		st := &unreadable{Store: r.storage}
		e := r.over(st, &logged{})
		st.down.Store("/")
		d := r.deleteFirsts(e, series)[0]
		st.down.Store("")
		if _, err := e.PurgeNow(r.ctx, d.ID, r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		p := r.pipeline()
		r.arrive(p, 1, 3, "Arrived")
		r.waitEnded()
		if err := p.Stop(r.ctx); err != nil {
			t.Fatal(err)
		}
		r.wantFound("a file arrived", `SeriesDescription == "Arrived"`, 1)
		r.wantOwing("a file arrived", 1)

		ed, err := r.editNow(e, seriesTarget(series[0]), setDescription("Edited"))
		if err != nil {
			t.Fatal(err)
		}
		r.wantFound("edited", `SeriesDescription == "Edited"`, 1)
		r.wantOwing("edited", 0)
		if _, err := e.Undo(r.ctx, ed.ID, "the values were right", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		r.wantFound("the edit undone", `SeriesDescription == "Edited"`, 0)
		r.wantFound("the edit undone", `SeriesDescription == "Arrived"`, 0)
		r.wantFound("the edit undone", `SeriesDescription == "Later of 1"`, 1)
		r.wantOwing("the edit undone", 0)
	})
}

// TestTheUndoOfALaterFilesEditKeepsValuesReadSince guards the undo of an edit
// of one file, not the one its series' values are read from, when the series
// owed a value as the edit was made and was given it since: the value stays,
// and nothing is owed again; on each database type.
func TestTheUndoOfALaterFilesEditKeepsValuesReadSince(t *testing.T) {
	const first = "SliceLocation == 8.7625"
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		target := seriesTarget(r.seriesWith(5))
		st := &unreadable{Store: r.storage}
		e := r.over(st, &logged{})
		j := r.addFilled("SliceLocation")
		target.Instance = ctRefs(t)[0].sop
		d, err := r.deleteNow(e, target)
		if err != nil {
			t.Fatal(err)
		}
		r.fill(e, j)
		st.down.Store("/")
		if _, err := e.Undo(r.ctx, d.ID, "the wrong file", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		st.down.Store("")
		r.wantOwing("the delete undone, its line not read", 1)

		target.Instance = ctRefs(t)[1].sop
		ed, err := r.editNow(e, target, EditChange{Tag: tagPhysician, Value: "Edited^Physician"})
		if err != nil {
			t.Fatal(err)
		}
		r.wantOwing("a later file edited", 1)
		r.wantPass("the value read", r.owedOn(st, &logged{}, 0), true)
		r.wantFound("the value read", first, 1)
		if _, err := e.Undo(r.ctx, ed.ID, "the values were right", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		r.wantFound("the edit undone", first, 1)
		r.wantOwing("the edit undone", 0)
	})
}

// TestValuesAnUndoCouldNotReadAreReadAgain guards the undo of a delete whose
// line the storage did not give, with an attribute filled while the delete
// stood: the series answers for it with neither the next file's value nor
// one of its own, until a later pass reads the restored file's; on each
// database type.
func TestValuesAnUndoCouldNotReadAreReadAgain(t *testing.T) {
	const first, next = "SliceLocation == 8.7625", "SliceLocation == 6.2625"
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		s := r.seriesWith(5)
		st := &unreadable{Store: r.storage}
		e := r.engineWith(func(c *Config) {
			c.OpenStorage = func(context.Context, string) (blob.Store, error) { return st, nil }
		})
		j := r.addFilled("SliceLocation")
		d, err := r.deleteNow(e, tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label, Instance: ctRefs(t)[0].sop})
		if err != nil {
			t.Fatal(err)
		}
		r.fill(e, j)
		r.wantFound("while the first file is deleted", next, 1)
		st.down.Store("/")
		if _, err := e.Undo(r.ctx, d.ID, "the wrong file", r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		r.wantFound("undone, its line not read", first, 0)
		r.wantFound("undone, its line not read", next, 0)
		r.wantOwing("undone, its line not read", 1)
		st.down.Store("")
		r.wantPass("the storage answering", r.owedOn(st, &logged{}, 0), true)
		r.wantFound("the storage answering", first, 1)
		r.wantFound("the storage answering", next, 0)
		r.wantOwing("the storage answering", 0)
	})
}

// TestAPassGivesNoValueOfAFileDeletedWhileItReads guards a pass whose file
// is deleted after the pass listed it and before it writes: the series is
// given none of that file's values, and the next pass gives it those of the
// file it then holds; on each database type.
func TestAPassGivesNoValueOfAFileDeletedWhileItReads(t *testing.T) {
	const second, third = "SliceLocation == 6.2625", "SliceLocation == 3.7625"
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(ctFiles...)
		s := r.seriesWith(5)
		r.fill(r.engine(), r.addFilled("SliceLocation"))
		st := &unreadable{Store: r.storage}
		st.down.Store("/")
		e := r.engineWith(func(c *Config) {
			c.OpenStorage = func(context.Context, string) (blob.Store, error) { return st, nil }
		})
		remove := func(n int) {
			if _, err := r.deleteNow(e, tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label, Instance: ctRefs(t)[n].sop}); err != nil {
				t.Fatal(err)
			}
		}
		remove(0)
		deletes := &readHook{Store: r.storage, match: func(string) bool { return true }, hook: func() { remove(1) }}
		r.wantPass("its file deleted while it reads", r.owedOn(deletes, &logged{}, 0), true)
		r.wantFound("its file deleted while it reads", second, 0)
		r.wantOwing("its file deleted while it reads", 1)
		r.wantPass("the next pass", r.owedOn(r.storage, &logged{}, 0), true)
		r.wantFound("the next pass", second, 0)
		r.wantFound("the next pass", third, 1)
		r.wantOwing("the next pass", 0)
	})
}

// TestAFileWithNoHeaderEndsWhatItsSeriesOwes guards the end of the reads: a
// file that answers and gives no header within the limit is not read for
// ever, its series keeps no value, and the log says so; on each database
// type.
func TestAFileWithNoHeaderEndsWhatItsSeriesOwes(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		l := newLongSearch(t, pg)
		log, st := &logged{}, &unreadable{Store: l.storage}
		st.down.Store("/")
		e := l.engineWith(func(c *Config) {
			c.Judge = passAllJudge{}
			c.OpenStorage = func(context.Context, string) (blob.Store, error) { return st, nil }
		})
		if _, err := l.deleteNow(e, l.first()); err != nil {
			t.Fatal(err)
		}
		l.wantOwing("deleted", 1)
		st.down.Store("")
		o := l.owedOn(st, log, 0)
		o.HeaderLimit = func(context.Context) (int64, error) { return 1 << 20, nil }
		l.wantPass("the header past the limit", o, true)
		l.wantOwing("the header past the limit", 0)
		l.wantFound("the header past the limit", `PatientName == "Later^Patient"`, 0)
		if !log.has("holds no header that can be read") {
			t.Errorf("no warning names the series that keeps no values: %q", log.msgs)
		}
	})
}

// TestAStorageThatHangsIsWaitedForOnce guards a pass over a storage that
// takes a read and never answers it: the pass waits once, puts off every
// series on that storage, and ends.
func TestAStorageThatHangsIsWaitedForOnce(t *testing.T) {
	r := newRig(t, false)
	series := r.short(2)
	st := &unreadable{Store: r.storage}
	st.down.Store("/")
	r.deleteFirsts(r.over(st, &logged{}), series)
	st.hang = true
	st.reads.Store(0)
	o := r.owedOn(st, &logged{}, 0)
	o.seams.timeout = 50 * time.Millisecond
	r.wantPass("the storage hanging", o, true)
	if n := st.reads.Load(); n != 1 {
		t.Errorf("the pass waited for the storage %d times, want once", n)
	}
	r.wantOwing("the storage hanging", 2)
	r.wantPass("right after", o, false)
}

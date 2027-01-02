// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"crypto/sha256"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// repeated makes one read of method on object from address, marked repeated
// or not, ended with outcome, and reports whether it was only counted.
func (e *env) repeated(method, object, address string, marked bool, outcome master.Outcome) bool {
	e.t.Helper()
	return e.asked(method, object, address, marked, outcome, "the request")
}

// asked is repeated for a request that read messages.
func (e *env) asked(method, object, address string, marked bool, outcome master.Outcome, messages ...string) bool {
	e.t.Helper()
	f := facts(method)
	f.Object, f.RepeatedReads, f.RemoteAddress = object, marked, address
	d, err := e.access.Check(e.ctx, local, access.OnInstallation(master.RoleReader), f)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, m := range messages {
		d.RepeatOf(sha256.Sum256([]byte(m)))
	}
	e.access.Record(d, outcome, "", access.Facts{})
	return d.Folded()
}

// pass moves the clock on by d.
func (e *env) pass(d time.Duration) { e.clock.Set(e.clock.Now().Add(d)) }

// stoodFor is how many reads entries stand for: each its own, and those
// folded into it.
func stoodFor(t *testing.T, entries []master.AuditEntry) int {
	t.Helper()
	n := len(entries)
	for _, en := range entries {
		if v, ok := en.Details[access.DetailRepeated]; ok {
			c, err := strconv.Atoi(v)
			if err != nil {
				t.Fatal(err)
			}
			n += c
		}
	}
	return n
}

// here is the address the tests read from.
const here = "192.0.2.7:51000"

// TestRepeatedReadsAreFolded guards the folding of reads a caller marked
// repeated: an identical read within RepeatWindow of the last one written
// writes no entry; the first after it carries how many were folded; a read
// of another object is its own; a failure and a read not marked are always
// written, and only a read that was counted says it was.
func TestRepeatedReadsAreFolded(t *testing.T) {
	e := newEnv(t)
	e.reset()
	for i := range 5 {
		if got := e.repeated("GetStatus", "", here, true, master.OutcomeDone); got != (i > 0) {
			t.Errorf("read %d: folded %v", i, got)
		}
	}
	for _, r := range []struct {
		what, object string
		marked       bool
		outcome      master.Outcome
	}{
		{"another object", "other", true, master.OutcomeDone},
		{"a failure", "", true, master.OutcomeFailed},
		{"a second failure", "", true, master.OutcomeFailed},
		{"a read not marked", "", false, master.OutcomeDone},
	} {
		if e.repeated("GetStatus", r.object, here, r.marked, r.outcome) {
			t.Errorf("%s was folded", r.what)
		}
	}
	_, got := e.recorded()
	if len(got) != 5 {
		t.Fatalf("%d entries, want 5: the first read, another object's, two failures and the unmarked read: %+v", len(got), got)
	}
	for _, en := range got {
		if _, folded := en.Details[access.DetailRepeated]; folded {
			t.Errorf("an entry within the window says reads were folded: %+v", en)
		}
	}

	// A read a minute for the rest of the hour stays one run.
	e.reset()
	for range 59 {
		e.pass(time.Minute)
		e.repeated("GetStatus", "", here, true, master.OutcomeDone)
	}
	if _, got = e.recorded(); len(got) != 0 {
		t.Fatalf("reads within the hour were written: %+v", got)
	}
	e.pass(time.Minute)
	e.repeated("GetStatus", "", here, true, master.OutcomeDone)
	_, got = e.recorded()
	if len(got) != 1 || got[0].Details[access.DetailRepeated] != "63" {
		t.Fatalf("after the hour: %+v, want one entry with 63 reads folded", got)
	}
}

// TestReadsOfDifferentRequestsAreNeverFolded guards the reads an entry cannot
// tell apart, because it leaves the request's values out: each request has its
// own entry, and only the same one again is counted. A request with no digest,
// or with more than one message, is always written; and the digest is in no
// entry.
func TestReadsOfDifferentRequestsAreNeverFolded(t *testing.T) {
	e := newEnv(t)
	e.reset()
	want := 0
	for _, r := range []struct {
		messages []string
		folded   bool
	}{
		{[]string{"SMITH"}, false}, {[]string{"JONES"}, false}, {[]string{"DOE"}, false}, {[]string{"SMITH"}, true},
		{nil, false}, {nil, false}, {[]string{"SMITH", "JONES"}, false}, {[]string{"SMITH", "SMITH"}, false},
	} {
		if got := e.asked("Search", "", here, true, master.OutcomeDone, r.messages...); got != r.folded {
			t.Errorf("a request of %q: folded %v, want %v", r.messages, got, r.folded)
		}
		if !r.folded {
			want++
		}
	}
	_, got := e.recorded()
	if len(got) != want {
		t.Errorf("%d entries, want %d: %+v", len(got), want, got)
	}
	for _, en := range got {
		if len(en.Details) != 0 {
			t.Errorf("an entry says more than that the read was made: %+v", en)
		}
	}
}

// TestARunKeepsNoMonotonicTime guards two sittings with a night of sleep of
// the host between them: a clock's monotonic reading may stand still
// meanwhile and would make them one, so the times of a run hold none.
func TestARunKeepsNoMonotonicTime(t *testing.T) {
	if !access.RunsKeepWallTime(time.Now) {
		t.Error("a run is timed with the monotonic clock")
	}
}

// TestARunOfRepeatedReadsEndsWithItsCount guards what the log says when a
// screen is left and opened again: once no read has come for RepeatGap the
// run's last read is written, at its own time, with the count of those before
// it, and the next read is a first read, even if it comes before the writer
// has looked; so no read is lost and two sittings are two runs.
func TestARunOfRepeatedReadsEndsWithItsCount(t *testing.T) {
	e := newEnv(t)
	sitting := func() {
		for range 5 {
			e.repeated("GetStatus", "", here, true, master.OutcomeDone)
			e.pass(5 * time.Second)
		}
	}
	e.reset()
	sitting()
	last := e.clock.Now().Add(-5 * time.Second)
	_, got := e.recorded()
	if len(got) != 1 {
		t.Fatalf("a run going on: %+v, want its first read only", got)
	}
	e.reset()
	e.pass(access.RepeatGap)
	_, got = e.recorded()
	if len(got) != 1 || got[0].Details[access.DetailRepeated] != "3" || !got[0].Time.Equal(last) {
		t.Fatalf("a run that ended: %+v, want its last read, of %v, with 3 folded", got, last)
	}

	// The second sitting, and a third begun at once after the gap.
	e.reset()
	sitting()
	e.clock.Set(e.clock.Now().Add(access.RepeatGap))
	e.repeated("GetStatus", "", here, true, master.OutcomeDone)
	_, got = e.recorded()
	if len(got) != 3 || stoodFor(t, got) != 6 {
		t.Fatalf("a sitting of 5 reads and the first of the next: %+v, want three entries for 6 reads", got)
	}
	// The last read of the sitting is written after the next one's first, with
	// its own, earlier time.
	slices.SortFunc(got, func(x, y master.AuditEntry) int { return x.Time.Compare(y.Time) })
	for _, i := range []int{0, 2} {
		if _, ok := got[i].Details[access.DetailRepeated]; ok {
			t.Errorf("the first read of a sitting carries a count: %+v", got[i])
		}
	}
}

// TestAReadFromAnotherAddressIsItsOwn guards that reads of one caller from two
// addresses are never folded together, so a key used on a second machine
// shows at once; the port, new with every connection, makes no difference.
func TestAReadFromAnotherAddressIsItsOwn(t *testing.T) {
	e := newEnv(t)
	e.reset()
	for _, r := range []struct {
		address string
		folded  bool
	}{
		{"192.0.2.7:51000", false}, {"192.0.2.7:51001", true}, {"192.0.2.8:51000", false},
		{"[2001:db8::1]:51000", false}, {"[2001:db8::1]:51001", true}, {"2001:db8::1", true}, {"2001:db8::2", false},
	} {
		if got := e.repeated("GetStatus", "", r.address, true, master.OutcomeDone); got != r.folded {
			t.Errorf("a read from %s: folded %v, want %v", r.address, got, r.folded)
		}
	}
	if _, got := e.recorded(); len(got) != 4 {
		t.Errorf("%d entries, want one for each of 4 addresses: %+v", len(got), got)
	}
}

// TestCloseWritesTheCountsOfRepeatedReads guards a server stopped in order
// while screens are open: the count of every run is written before the log
// closes, and a read after it is counted as dropped, not silently folded.
func TestCloseWritesTheCountsOfRepeatedReads(t *testing.T) {
	e := newEnv(t)
	e.reset()
	for range 10 {
		e.repeated("GetStatus", "", here, true, master.OutcomeDone)
	}
	if err := e.access.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, got := e.store.snapshot()
	if len(got) != 2 || stoodFor(t, got) != 10 {
		t.Fatalf("after Close: %+v, want two entries for 10 reads", got)
	}
	e.repeated("GetStatus", "", here, true, master.OutcomeDone)
	if s := e.access.AuditStats(); s.DroppedRecords != 1 {
		t.Errorf("a read after Close: %+v, want it counted as dropped", s)
	}
}

// TestRepeatedReadsPastTheBoundKeepTheirCounts guards the bound on memory: a
// caller that makes more different reads than are remembered makes the
// oldest runs end early, with their counts written, never forgotten.
func TestRepeatedReadsPastTheBoundKeepTheirCounts(t *testing.T) {
	const more = access.MaxRepeatFolds + 10
	before, _, stood := access.CountWrites(func(yield func(string) bool) {
		for i := range 3 * more {
			if !yield(strconv.Itoa(i / 3)) {
				return
			}
		}
	}, 0, access.RepeatWindow)
	if before <= more {
		t.Fatalf("%d entries for %d different reads: no run was ended early", before, more)
	}
	if stood != 3*more {
		t.Errorf("the entries stand for %d reads, want %d", stood, 3*more)
	}
}

// TestADayOfAnIdleWindow guards how much a window left open writes: its five
// reads every five seconds wrote an entry a minute each, 7,200 a day, and now
// write one an hour each and one at the end, as many when they slow to one a
// minute; every read is still counted.
func TestADayOfAnIdleWindow(t *testing.T) {
	const methods = 5
	day := 24 * time.Hour
	for _, c := range []struct {
		what          string
		every, window time.Duration
		want          int
	}{
		{"folded by the minute, every 5 s", 5 * time.Second, time.Minute, 7205},
		{"every 5 s", 5 * time.Second, access.RepeatWindow, 125},
		{"every minute", time.Minute, access.RepeatWindow, 125},
	} {
		reads := int(day / c.every)
		_, entries, stood := access.CountWrites(func(yield func(string) bool) {
			for range reads {
				if !yield("") {
					return
				}
			}
		}, c.every, c.window)
		t.Logf("%s: %d reads, %d entries a day", c.what, methods*reads, methods*entries)
		if methods*entries != c.want || stood != reads {
			t.Errorf("%s: %d entries for %d of %d reads, want %d entries for all", c.what, methods*entries, methods*stood, methods*reads, c.want)
		}
	}
}

// TestARepeatedReadNoKeyMadeIsFolded guards the folding of a read a caller
// that holds no key makes again, such as a scanner that finds its worklist
// empty: the same one is counted, from another port too, and its count is
// written when the server stops; one of another request, AE title or address
// has its own entry, and so has each that was refused or failed, which are
// never counted. One that found something, written between two of a run, does
// not end it. The digest of what was asked is in no entry.
func TestARepeatedReadNoKeyMadeIsFolded(t *testing.T) {
	e := newEnv(t)
	e.reset()
	id := ids("find-")
	asked := 0
	for _, r := range []struct {
		request, ae, address string
		outcome              master.Outcome
		folded               bool
	}{
		{"SMITH", "CT1", here, master.OutcomeDone, false},
		{"SMITH", "CT1", here, master.OutcomeDone, true},
		{"SMITH", "CT1", "192.0.2.7:51001", master.OutcomeDone, true},
		{"JONES", "CT1", here, master.OutcomeDone, false},
		{"SMITH", "CT2", here, master.OutcomeDone, false},
		{"SMITH", "CT1", "192.0.2.8:51000", master.OutcomeDone, false},
		{"SMITH", "CT1", here, master.OutcomeRefused, false},
		{"SMITH", "CT1", here, master.OutcomeRefused, false},
		{"SMITH", "CT1", here, master.OutcomeFailed, false},
		{"SMITH", "CT1", here, master.OutcomeFailed, false},
		{"SMITH", "CT1", here, master.OutcomeDone, true},
	} {
		asked++
		entry := func(matches string) master.AuditEntry {
			return master.AuditEntry{ID: id(), Time: e.clock.Now(), RemoteAddress: r.address, Method: "dimse.CFind",
				Object: "ct", Outcome: r.outcome, Details: map[string]string{"calling_ae": r.ae, "matches": matches}}
		}
		if asked == 11 {
			e.access.RecordEntryTo(nil, entry("2"))
		}
		got := e.access.RecordRepeatTo(nil, entry("0"), sha256.Sum256([]byte(r.request)))
		if got != r.folded {
			t.Errorf("query %d, %+v: folded %v", asked, r, got)
		}
	}
	if err := e.access.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, got := e.store.snapshot()
	if len(got) != 10 || stoodFor(t, got) != asked+1 {
		t.Errorf("%d entries for %d queries, want the 8 not folded, the one that found 2 and the end of the run, for all %d: %+v",
			len(got), stoodFor(t, got), asked+1, got)
	}
	for _, en := range got {
		for k := range en.Details {
			if k != "calling_ae" && k != "matches" && k != access.DetailRepeated {
				t.Errorf("an entry holds %s beside what its caller gave: %+v", k, en)
			}
		}
	}
}

// labLog is the log of the tenant with this id, as one opening of its
// database gives it.
type labLog struct {
	memSink
	id string
}

// TenantID implements access.TenantLog.
func (l *labLog) TenantID() string { return l.id }

// queries makes one query for an empty worklist after another, all the same,
// by a caller that holds no key.
func (e *env) queries() func(log access.Sink) (folded bool) {
	id := ids("find-")
	return func(log access.Sink) bool {
		return e.access.RecordRepeatTo(log, master.AuditEntry{ID: id(), Time: e.clock.Now(), RemoteAddress: here, Method: "dimse.CFind",
			TenantName: "lab", Object: "ct", Outcome: master.OutcomeDone}, sha256.Sum256([]byte("SMITH")))
	}
}

// TestATenantMadeAgainStartsItsOwnRun guards a tenant removed and made again
// under its name while a screen or a scanner reads on: the first read of the
// new one is written in the new log, and the reads of the old one are counted
// in the old log. A tenant whose database was only opened again goes on with
// its run.
func TestATenantMadeAgainStartsItsOwnRun(t *testing.T) {
	e := newEnv(t)
	ask := e.queries()
	old, made, reopened := &labLog{id: "t-1"}, &labLog{id: "t-2"}, &labLog{id: "t-2"}
	for i, r := range []struct {
		log    *labLog
		folded bool
	}{{old, false}, {old, true}, {old, true}, {made, false}, {made, true}, {reopened, true}} {
		if got := ask(r.log); got != r.folded {
			t.Errorf("read %d: folded %v, want %v", i, got, r.folded)
		}
	}
	if err := e.access.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := stoodFor(t, old.entries); n != 3 {
		t.Errorf("the old tenant's log stands for %d reads, want its 3: %+v", n, old.entries)
	}
	if n := stoodFor(t, slices.Concat(made.entries, reopened.entries)); n != 3 {
		t.Errorf("the new tenant's log stands for %d reads, want its 3: %+v %+v", n, made.entries, reopened.entries)
	}
}

// TestCountsAreWrittenBeforeALogIsHandedOver guards what an export asks
// before it seals a tenant's log: the counts of that tenant's reads are in
// the log as it is open now when WriteRepeatsInFull returns, each later read
// is written and none counted until resume, and another tenant's reads are
// counted all the while.
func TestCountsAreWrittenBeforeALogIsHandedOver(t *testing.T) {
	e := newEnv(t)
	ask := e.queries()
	before, log, other := &labLog{id: "t-1"}, &labLog{id: "t-1"}, &labLog{id: "t-2"}
	for range 4 {
		ask(before)
		ask(other)
	}
	resume, err := e.access.WriteRepeatsInFull(e.ctx, log)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.entries) != 1 || len(log.entries) != 1 || log.entries[0].Details[access.DetailRepeated] != "2" {
		t.Fatalf("the log handed over: %+v and then %+v, want the first read, and the last with the 2 between", before.entries, log.entries)
	}
	if len(other.entries) != 1 {
		t.Errorf("another tenant's run was ended: %+v", other.entries)
	}
	for range 2 {
		if ask(log) {
			t.Error("a read was counted while the log is handed over")
		}
	}
	if !ask(other) {
		t.Error("another tenant's read was not counted")
	}
	resume()
	resume()
	if ask(log) || !ask(log) {
		t.Error("after it, reads are not counted as before")
	}
}

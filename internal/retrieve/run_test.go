// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// fakeStore is the part of a tenant's database a runner reads and writes,
// in memory: one job, its studies, its node, its receiver and receptions.
type fakeStore struct {
	tenant.Retrieves
	mu         sync.Mutex
	job        tenant.RetrieveJob
	studyUIDs  []tenant.RetrieveStudy
	node       tenant.Node
	receiver   tenant.Receiver
	receptions []tenant.Reception
	answers    []tenant.RetrieveAnswer
	finished   []tenant.RetrieveArrival
	ended      tenant.JobState
	reason     string
	// begun are the times studies were begun, for the node's rate; held
	// counts the starts refused as held.
	begun []time.Time
	held  int
	// dropped is what StudyDiscards answers.
	dropped []tenant.RouteHit
}

func (f *fakeStore) StudyDiscards(context.Context, string, string) ([]tenant.RouteHit, error) {
	return f.dropped, nil
}

func (f *fakeStore) RetrieveJob(context.Context, string) (tenant.RetrieveJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.job
	if f.ended != "" {
		j.Job.State = f.ended
	}
	j.Studies = map[tenant.RetrieveStudyState]int64{}
	for _, s := range f.studyUIDs {
		j.Studies[s.State]++
	}
	return j, nil
}

// RetrieveHold answers by the domain's rule, as a store does.
func (f *fakeStore) RetrieveHold(_ context.Context, _ string, now time.Time) (tenant.RetrieveHold, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hold(now), nil
}

// hold is what holds a queued study at now; f.mu is held.
func (f *fakeStore) hold(now time.Time) tenant.RetrieveHold {
	after, before := tenant.PullsKept(now)
	var begun []time.Time
	for _, b := range f.begun {
		if b.After(after) && b.Before(before) {
			begun = append(begun, b)
		}
	}
	for _, s := range f.studyUIDs {
		if s.State == tenant.RetrieveQueued {
			return f.node.PullHold(f.job.Method, begun, now)
		}
	}
	return tenant.RetrieveHold{}
}

func (f *fakeStore) RetrieveStudies(_ context.Context, _ string, after, _ int) ([]tenant.RetrieveStudy, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tenant.RetrieveStudy
	for _, s := range f.studyUIDs {
		if s.Unit > after {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) RetrieveSelection(context.Context, string) ([]byte, error) {
	return []byte("sealed"), nil
}

func (f *fakeStore) StartRetrieveStudy(_ context.Context, _ string, unit int, _ string, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.studyUIDs[unit].State == tenant.RetrieveQueued {
		if h := f.hold(now); h.Held() {
			f.held++
			return fault.Wrap(fault.Precondition, &tenant.RetrieveHeldError{Hold: h}, "the study is "+h.Reason)
		}
		f.begun = append(f.begun, now)
	}
	f.studyUIDs[unit].State = tenant.RetrieveRetrieving
	f.studyUIDs[unit].DroppedBefore = 0
	for _, h := range f.dropped {
		f.studyUIDs[unit].DroppedBefore += h.Files
	}
	if f.studyUIDs[unit].Started.IsZero() {
		f.studyUIDs[unit].Started = now
	}
	return nil
}

func (f *fakeStore) DeferRetrieveStudy(_ context.Context, _ string, unit int, retryAfter, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := &f.studyUIDs[unit]
	s.State, s.Attempts, s.RetryAfter = tenant.RetrieveQueued, s.Attempts+1, retryAfter
	return nil
}

func (f *fakeStore) RecordRetrieveAnswer(_ context.Context, a tenant.RetrieveAnswer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, a)
	s := &f.studyUIDs[a.Unit]
	s.State, s.Answered, s.Foreign = tenant.RetrieveArriving, a.Now, a.Foreign
	if a.Failed {
		s.State, s.Detail = tenant.RetrieveFailed, a.Detail
	}
	return nil
}

func (f *fakeStore) FinishRetrieveStudy(_ context.Context, a tenant.RetrieveArrival) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := a.Validate(); err != nil {
		return err
	}
	f.finished = append(f.finished, a)
	s := &f.studyUIDs[a.Unit]
	s.State, s.Differs, s.Detail, s.ArchivedStudyUID, s.Received = tenant.RetrieveDone, a.Differs, a.Detail, a.ArchivedStudyUID, a.Received
	return nil
}

func (f *fakeStore) EndRetrieve(_ context.Context, _ string, state tenant.JobState, reason string, _ time.Time) (tenant.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended, f.reason = state, reason
	return f.job.Job, nil
}

func (f *fakeStore) Node(context.Context, string) (tenant.Node, error) { return f.node, nil }

func (f *fakeStore) Receiver(context.Context, string) (tenant.Receiver, error) {
	return f.receiver, nil
}

func (f *fakeStore) ListReceptions(_ context.Context, filter tenant.ReceptionFilter, _ master.Page) ([]tenant.Reception, string, error) {
	var out []tenant.Reception
	for _, r := range f.receptions {
		if r.StudyUID == filter.StudyUID {
			out = append(out, r)
		}
	}
	return out, "", nil
}

func (f *fakeStore) ListQuarantined(context.Context, tenant.QuarantineFilter, master.Page) ([]tenant.QuarantinedFile, string, error) {
	return nil, "", nil
}

func (f *fakeStore) FindTransferred(context.Context, []string) (map[string]tenant.TransferFound, error) {
	return map[string]tenant.TransferFound{}, nil
}

// t0 is the fake clock's start.
var t0 = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

// newFake returns a store of one job of n queued studies by method, with
// its node and an enabled receiver of the type the method needs.
func newFake(n int, method tenant.NodeMethod) *fakeStore {
	f := &fakeStore{job: tenant.RetrieveJob{Job: tenant.Job{ID: "j1", Kind: tenant.JobRetrieve, State: tenant.JobQueued}, Node: "pacs",
		Receiver: "scanner", Method: method}}
	for i := range n {
		f.studyUIDs = append(f.studyUIDs, tenant.RetrieveStudy{Unit: i, State: tenant.RetrieveQueued, Expected: tenant.UnknownExpected})
	}
	f.node = tenant.Node{Name: "pacs", Type: tenant.NodeDIMSE, MaxAssociations: 2, Receiver: "scanner",
		DIMSE: tenant.DIMSENode{Method: method}}
	f.receiver = tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Enabled: true}
	if method != tenant.NodeMove {
		f.receiver.Type = tenant.ReceiverJob
	}
	return f
}

// runner returns a runner over f whose client is made by client.
func runner(t *testing.T, f *fakeStore, client func(context.Context, tenant.Node) (*remote.Client, error), now *time.Time) *Runner {
	t.Helper()
	r, err := New(Config{Store: f, Selection: func(string, []byte) ([]string, error) {
		out := make([]string, len(f.studyUIDs))
		for i := range out {
			out[i] = "1.2.840.10." + string(rune('1'+i))
		}
		return out, nil
	}, Client: client, ArchivedUID: func(_ context.Context, _, uid string) (string, error) { return "2.25." + uid[len(uid)-1:], nil },
		Accept: func(context.Context, receive.Arrival) receive.Outcome {
			return receive.Outcome{Status: receive.Received}
		},
		Now: func() time.Time { return *now }, PassWaits: []time.Duration{}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestANodeThatCannotBeReachedForGoodFailsItsStudies guards a node whose
// client cannot be made for a reason that stays (sender.destinations no
// longer allows it): its queued studies end failed, said why, and the job
// ends failed, rather than the job asking again for ever. A failure that
// passes by itself leaves the studies queued.
func TestANodeThatCannotBeReachedForGoodFailsItsStudies(t *testing.T) {
	now := t0
	f := newFake(2, tenant.NodeMove)
	transient := runner(t, f, func(context.Context, tenant.Node) (*remote.Client, error) {
		return nil, fault.New(fault.Unavailable, "not ready")
	}, &now)
	if _, err := transient.Run(context.Background(), "j1"); err == nil || f.studyUIDs[0].State != tenant.RetrieveQueued {
		t.Fatalf("a passing failure: %v, %s", err, f.studyUIDs[0].State)
	}
	refused := runner(t, f, func(context.Context, tenant.Node) (*remote.Client, error) {
		return nil, fault.New(fault.Precondition, "the host resolves to no address sender.destinations allows")
	}, &now)
	res, err := refused.Run(context.Background(), "j1")
	if err != nil || !res.Ended || f.ended != tenant.JobFailed {
		t.Fatalf("a node refused for good: %+v, %v, ended %s", res, err, f.ended)
	}
	for _, s := range f.studyUIDs {
		if s.State != tenant.RetrieveFailed || s.Detail != tenant.RetrieveDetailUnreachable {
			t.Errorf("study %d: %s %q", s.Unit, s.State, s.Detail)
		}
	}
}

// TestTheJobsMethodDecidesTheReceiversType guards that a study is retrieved
// through a receiver of the type the job was made for: a node changed to
// C-GET since a C-MOVE job was made does not make the job's DIMSE receiver
// wrong, and a receiver of another type fails the study.
func TestTheJobsMethodDecidesTheReceiversType(t *testing.T) {
	now := t0
	f := newFake(1, tenant.NodeMove)
	f.node.DIMSE.Method = tenant.NodeGet
	f.receiver.Type = tenant.ReceiverJob
	r := runner(t, f, func(context.Context, tenant.Node) (*remote.Client, error) { return &remote.Client{}, nil }, &now)
	if _, err := r.Run(context.Background(), "j1"); err != nil {
		t.Fatal(err)
	}
	if f.studyUIDs[0].State != tenant.RetrieveFailed || f.studyUIDs[0].Detail != tenant.RetrieveDetailNoReceiver {
		t.Fatalf("a job receiver for a C-MOVE job: %s %q", f.studyUIDs[0].State, f.studyUIDs[0].Detail)
	}
}

// TestAStudyStillArrivingIsCountedPastTheBound guards the bound on a
// study's wait: a reception that never ends is counted as it stands once
// the node answered longer than MaxArriving ago, the study differing with
// RetrieveDetailWaitedTooLong; before, the study waits. Its archived UID
// is recorded only because something arrived.
func TestAStudyStillArrivingIsCountedPastTheBound(t *testing.T) {
	now := t0
	f := newFake(1, tenant.NodeMove)
	f.studyUIDs[0].State, f.studyUIDs[0].Started, f.studyUIDs[0].Answered = tenant.RetrieveArriving, t0, t0
	f.receptions = []tenant.Reception{{ID: "r1", StudyUID: "2.25.1", State: "receiving", Started: t0.Add(time.Second), LastFile: t0.Add(time.Second),
		Counts: tenant.ReceptionCounts{FilesReceived: 2}}}
	r := runner(t, f, func(context.Context, tenant.Node) (*remote.Client, error) {
		t.Error("a study arriving without a verification made a client")
		return nil, fault.New(fault.Internal, "no client")
	}, &now)
	res, err := r.Run(context.Background(), "j1")
	if err != nil || !res.Waiting || f.studyUIDs[0].State != tenant.RetrieveArriving {
		t.Fatalf("before the bound: %+v, %v, %s", res, err, f.studyUIDs[0].State)
	}
	now = t0.Add(DefaultMaxArriving + time.Minute)
	if _, err := r.Run(context.Background(), "j1"); err != nil {
		t.Fatal(err)
	}
	s := f.studyUIDs[0]
	if s.State != tenant.RetrieveDone || !s.Differs || s.Detail != tenant.RetrieveDetailWaitedTooLong || s.Received != 2 || s.ArchivedStudyUID != "2.25.1" {
		t.Fatalf("past the bound: %+v", s)
	}
}

// TestTakesFrom guards which receptions a study's count takes: those that
// opened at or after its retrieve first began, and one receiving then whose
// last file came after; not one that ended before.
func TestTakesFrom(t *testing.T) {
	cases := map[string]struct {
		rc   tenant.Reception
		want bool
	}{
		"opened after":            {tenant.Reception{Started: t0.Add(time.Second), LastFile: t0.Add(2 * time.Second)}, true},
		"receiving when it began": {tenant.Reception{Started: t0.Add(-time.Minute), LastFile: t0.Add(time.Second)}, true},
		"ended before":            {tenant.Reception{Started: t0.Add(-time.Hour), LastFile: t0.Add(-time.Minute)}, false},
	}
	for name, c := range cases {
		if got := takesFrom(c.rc, t0); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// TestLandCheckedRefusesAnotherStudy guards a C-GET or WADO-RS arrival:
// a file of the study asked is handed on, placed by its first bytes; one of
// another study is refused before anything is handed on, read to its end,
// and counted.
func TestLandCheckedRefusesAnotherStudy(t *testing.T) {
	files := testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 1)
	f := files[0]
	var handed []receive.Arrival
	accept := func(_ context.Context, a receive.Arrival) receive.Outcome {
		b, _ := io.ReadAll(a.Body)
		if len(b) != len(f.Bytes) {
			t.Errorf("handed %d bytes, the file has %d", len(b), len(f.Bytes))
		}
		handed = append(handed, a)
		return receive.Outcome{Status: receive.Received}
	}
	var foreign atomic.Int64
	if !landChecked(context.Background(), accept, "pulled", f.Study, 1<<30, remote.Arrival{Body: bytesReader(f.Bytes)}, &foreign) {
		t.Fatal("a file of the study asked was not kept")
	}
	if len(handed) != 1 || handed[0].StudyUID != f.Study || handed[0].SOPInstanceUID != f.SOP || foreign.Load() != 0 {
		t.Fatalf("handed %+v, foreign %d", handed, foreign.Load())
	}
	if landChecked(context.Background(), accept, "pulled", "1.2.3.4.5", 1<<30, remote.Arrival{Body: bytesReader(f.Bytes)}, &foreign) {
		t.Fatal("a file of another study was kept")
	}
	if len(handed) != 1 || foreign.Load() != 1 {
		t.Fatalf("another study: handed %d, foreign %d", len(handed), foreign.Load())
	}
}

// bytesReader is a reader of b that is not a *bytes.Reader, as a stream
// is.
func bytesReader(b []byte) io.Reader { return io.MultiReader(&onceReader{b: b}) }

// onceReader yields b, then io.EOF.
type onceReader struct{ b []byte }

func (o *onceReader) Read(p []byte) (int, error) {
	if len(o.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, o.b)
	o.b = o.b[n:]
	return n, nil
}

// TestAnUnreachableNodeIsAskedAgainBeforeTheStudyFails guards a node that
// cannot be reached for a moment (a restart): its study is asked again after
// each wait of Config.RetryWaits, and fails as unreachable only once the
// waits are spent; with no waits it fails at the first try, as before.
func TestAnUnreachableNodeIsAskedAgainBeforeTheStudyFails(t *testing.T) {
	for name, c := range map[string]struct {
		waits []time.Duration
		dials int32
	}{"two waits": {[]time.Duration{time.Millisecond, time.Millisecond}, 3}, "none": {[]time.Duration{}, 1}} {
		t.Run(name, func(t *testing.T) {
			now := t0
			f := newFake(1, tenant.NodeMove)
			var dials atomic.Int32
			client := func(_ context.Context, n tenant.Node) (*remote.Client, error) {
				return remote.New(remote.Config{Node: n, Dial: func(context.Context) (net.Conn, error) {
					dials.Add(1)
					return nil, errors.New("connection refused")
				}})
			}
			r := runner(t, f, client, &now)
			r.cfg.RetryWaits = c.waits
			if _, err := r.Run(context.Background(), "j1"); err != nil {
				t.Fatal(err)
			}
			if got := dials.Load(); got != c.dials {
				t.Errorf("the node was dialed %d times, want %d", got, c.dials)
			}
			if s := f.studyUIDs[0]; s.State != tenant.RetrieveFailed || s.Detail != tenant.RetrieveDetailUnreachable {
				t.Errorf("the study: %s %q", s.State, s.Detail)
			}
		})
	}
}

// TestAnUnreachableNodeIsWaitedForOncePerPass guards a node that never
// answers while many studies wait: the first study to use up its retries
// marks the node down, and every study not yet started fails at once with
// the same answer, so the dials stay near one study's retries plus one per
// other worker, not one set of retries per study, and every study ends
// failed as unreachable.
func TestAnUnreachableNodeIsWaitedForOncePerPass(t *testing.T) {
	const studies = 12
	now := t0
	f := newFake(studies, tenant.NodeMove)
	var dials atomic.Int32
	client := func(_ context.Context, n tenant.Node) (*remote.Client, error) {
		return remote.New(remote.Config{Node: n, Dial: func(context.Context) (net.Conn, error) {
			dials.Add(1)
			return nil, errors.New("connection refused")
		}})
	}
	r := runner(t, f, client, &now)
	r.cfg.RetryWaits = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}
	if _, err := r.Run(context.Background(), "j1"); err != nil {
		t.Fatal(err)
	}
	workers, tries := f.node.MaxAssociations, 1+len(r.cfg.RetryWaits)
	if got := int(dials.Load()); got > workers*tries {
		t.Errorf("the node was dialed %d times, want at most %d (one study's retries for each of %d workers), not %d", got, workers*tries, workers, studies*tries)
	}
	for i, s := range f.studyUIDs {
		if s.State != tenant.RetrieveFailed || s.Detail != tenant.RetrieveDetailUnreachable {
			t.Errorf("study %d: %s %q", i, s.State, s.Detail)
		}
	}
}

// TestAnUnreachableNodeIsAskedAgainAtLaterPasses guards a node down for
// longer than one pass's retries: its study is queued again with the pass
// counted on its row, not asked again before its wait, asked again once
// the wait passed, and failed as unreachable only once every pass of
// Config.PassWaits is used up, the job then ending failed.
func TestAnUnreachableNodeIsAskedAgainAtLaterPasses(t *testing.T) {
	now := t0
	f := newFake(1, tenant.NodeMove)
	var dials atomic.Int32
	client := func(_ context.Context, n tenant.Node) (*remote.Client, error) {
		return remote.New(remote.Config{Node: n, Dial: func(context.Context) (net.Conn, error) {
			dials.Add(1)
			return nil, errors.New("connection refused")
		}})
	}
	r := runner(t, f, client, &now)
	r.cfg.RetryWaits = []time.Duration{}
	r.cfg.PassWaits = []time.Duration{10 * time.Minute, 30 * time.Minute}
	pass := func(wantDials int32, wantState tenant.RetrieveStudyState, wantAttempts int, wantAfter time.Time) Result {
		t.Helper()
		res, err := r.Run(context.Background(), "j1")
		if err != nil {
			t.Fatal(err)
		}
		s := f.studyUIDs[0]
		if got := dials.Load(); got != wantDials || s.State != wantState || s.Attempts != wantAttempts || !s.RetryAfter.Equal(wantAfter) {
			t.Fatalf("after a pass at %s: %d dials, the study %s after %d passes, asked again at %s; want %d, %s, %d, %s",
				now.Format(time.TimeOnly), got, s.State, s.Attempts, s.RetryAfter.Format(time.TimeOnly), wantDials, wantState, wantAttempts,
				wantAfter.Format(time.TimeOnly))
		}
		return res
	}
	if res := pass(1, tenant.RetrieveQueued, 1, t0.Add(10*time.Minute)); !res.Waiting || res.Ended {
		t.Fatalf("the first pass answered %+v, want the job waiting", res)
	}
	now = t0.Add(5 * time.Minute)
	pass(1, tenant.RetrieveQueued, 1, t0.Add(10*time.Minute))
	now = t0.Add(10 * time.Minute)
	pass(2, tenant.RetrieveQueued, 2, now.Add(30*time.Minute))
	now = now.Add(30 * time.Minute)
	if res := pass(3, tenant.RetrieveFailed, 2, now); !res.Ended || f.ended != tenant.JobFailed {
		t.Fatalf("the last pass answered %+v, the job %q; want it ended failed", res, f.ended)
	}
	if f.studyUIDs[0].Detail != tenant.RetrieveDetailUnreachable {
		t.Errorf("the study failed with %q", f.studyUIDs[0].Detail)
	}
}

// TestForeignFilesOfARetryAreCountedOnce guards a retry of a study: a node
// that sends files of another study and drops the connection is asked again
// and sends them again, and the answer counts them once, not once for each
// try.
func TestForeignFilesOfARetryAreCountedOnce(t *testing.T) {
	files := testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 1)
	body := files[0].Bytes
	const boundary = "nopacs-test"
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", `multipart/related; type="application/dicom"; boundary=`+boundary)
		for range 2 {
			_, _ = fmt.Fprintf(w, "--%s\r\nContent-Type: application/dicom\r\n\r\n%s\r\n", boundary, body)
		}
		if asked.Add(1) == 1 {
			// The first answer breaks off after its two files.
			_ = http.NewResponseController(w).Flush()
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = fmt.Fprintf(w, "--%s--\r\n", boundary)
	}))
	t.Cleanup(srv.Close)
	now := t0
	f := newFake(1, tenant.NodeWADO)
	f.node = tenant.Node{Name: "pacs", Type: tenant.NodeDICOMweb, Receiver: "scanner", Web: tenant.WebNode{URL: srv.URL}}.Normalize()
	f.job.Method = tenant.NodeWADO
	client := func(_ context.Context, n tenant.Node) (*remote.Client, error) {
		return remote.New(remote.Config{Node: n, HTTP: http.DefaultClient})
	}
	r := runner(t, f, client, &now)
	r.cfg.RetryWaits = []time.Duration{time.Millisecond}
	if _, err := r.Run(context.Background(), "j1"); err != nil {
		t.Fatal(err)
	}
	if got := asked.Load(); got != 2 {
		t.Fatalf("the node was asked %d times, want 2", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.answers) != 1 || f.answers[0].Foreign != 2 {
		t.Errorf("answers %+v, want one with 2 foreign files", f.answers)
	}
}

// TestAStudyDroppedWholeEndsAtOnce guards the end of a study all of whose
// files the receiver's discard rules dropped: no reception of it will ever
// open, so it ends without the wait for one, does not differ, and reports
// how many were dropped by this retrieve alone, not before it.
func TestAStudyDroppedWholeEndsAtOnce(t *testing.T) {
	now := t0
	f := newFake(1, tenant.NodeMove)
	s := &f.studyUIDs[0]
	s.State, s.Started, s.Answered, s.Expected, s.NodeCompleted, s.DroppedBefore = tenant.RetrieveArriving, t0, t0, 3, 3, 5
	f.dropped = []tenant.RouteHit{{Rule: "localizer", Files: 6}, {Rule: "dose", Files: 2}}
	r := runner(t, f, func(context.Context, tenant.Node) (*remote.Client, error) {
		return nil, fault.New(fault.Internal, "no client")
	}, &now)
	if _, err := r.Run(context.Background(), "j1"); err != nil {
		t.Fatal(err)
	}
	if len(f.finished) != 1 || f.finished[0].Dropped != 3 || f.finished[0].Differs || f.finished[0].Detail != "" {
		t.Fatalf("the study ended %+v, want 3 dropped and nothing differing", f.finished)
	}
}

// TestAFileDroppedInEachTryIsCountedOnce guards a study the node dropped the
// connection of and was asked again for: the file a discard rule dropped in
// each try is one file of the study. Counted twice, it would explain an
// instance that is truly lost.
func TestAFileDroppedInEachTryIsCountedOnce(t *testing.T) {
	now := t0
	f := newFake(1, tenant.NodeWADO)
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		f.dropped = []tenant.RouteHit{{Rule: "localizer", Files: asked.Add(1)}}
		f.mu.Unlock()
		const boundary = "b"
		w.Header().Set("Content-Type", `multipart/related; type="application/dicom"; boundary=`+boundary)
		_, _ = fmt.Fprintf(w, "--%s\r\nContent-Type: application/dicom\r\n\r\nx\r\n", boundary)
		if asked.Load() == 1 {
			w.(http.Flusher).Flush()
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		_, _ = fmt.Fprintf(w, "--%s--\r\n", boundary)
	}))
	t.Cleanup(srv.Close)
	f.node = tenant.Node{Name: "pacs", Type: tenant.NodeDICOMweb, Receiver: "scanner", Web: tenant.WebNode{URL: srv.URL}}.Normalize()
	r := runner(t, f, func(_ context.Context, n tenant.Node) (*remote.Client, error) {
		return remote.New(remote.Config{Node: n, HTTP: http.DefaultClient})
	}, &now)
	r.cfg.RetryWaits = []time.Duration{time.Millisecond}
	if _, err := r.Run(context.Background(), "j1"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if asked.Load() != 2 || f.studyUIDs[0].DroppedBefore != 1 {
		t.Errorf("asked %d times, %d files counted as dropped before the last, want 2 and 1", asked.Load(), f.studyUIDs[0].DroppedBefore)
	}
}

// TestADroppedFileIsTakenFromTheNode guards what a node is told of a file a
// discard rule dropped, and that a pulled file says it is one: the rules
// judge what is pulled, and not what a transfer copies through the same
// kind of receiver. Answered a failure, the node would count a file it sent
// well as failed, and the study would differ.
func TestADroppedFileIsTakenFromTheNode(t *testing.T) {
	f := testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 1)[0]
	pulled := false
	accept := func(_ context.Context, a receive.Arrival) receive.Outcome {
		pulled = a.Pulled
		_, _ = io.Copy(io.Discard, a.Body)
		return receive.Outcome{Status: receive.Dropped, Rule: "localizer"}
	}
	var foreign atomic.Int64
	if !landChecked(context.Background(), accept, "pulled", f.Study, 1<<30, remote.Arrival{Body: bytesReader(f.Bytes)}, &foreign) || !pulled {
		t.Errorf("a file dropped: told failed, or not said pulled (%v)", pulled)
	}
}

// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bufio"
	"context"
	"net"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// endlessStore answers a search of studies with pages that never end, so
// a C-FIND always has another answer to hand over.
type endlessStore struct {
	tenant.Pipeline
	tenant.Events
}

func (endlessStore) Search(_ context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	from, _ := strconv.Atoi(q.Page.Cursor)
	var out tenant.SearchResult
	for i := from; i < from+q.Page.Limit; i++ {
		out.Studies = append(out.Studies, tenant.CatalogStudy{StudyUID: "1.2.3." + strconv.Itoa(i+1), PatientLabel: "S1", Series: 1})
	}
	out.Next = strconv.Itoa(from + q.Page.Limit)
	return out, nil
}

func (endlessStore) FailQRJobs(context.Context, string, string, time.Time, func(tenant.QRJob) master.AuditEntry) (int64, error) {
	return 0, nil
}

func (endlessStore) AppendEvents(_ context.Context, ev []tenant.EventAppend) (int, error) {
	return len(ev), nil
}

// openSettings are bounds no test here reaches.
type openSettings struct{}

func (openSettings) QRMaxMatches(context.Context) (int, error)           { return 1000000, nil }
func (openSettings) QRMaxRetrieves(context.Context) (int, error)         { return 4, nil }
func (openSettings) FailuresKept(context.Context) (int, error)           { return 10, nil }
func (openSettings) QRCallerAssociations(context.Context) (int, error)   { return 64, nil }
func (openSettings) QRCallerFindsPerMinute(context.Context) (int, error) { return 1000, nil }
func (openSettings) HeaderLimit(context.Context) (int64, error)          { return 256 << 20, nil }

// TestADroppedCallerEndsItsQuery guards a caller that leaves in the middle
// of a C-FIND whose answers never end (scripts/check/qr-drop.py): with an
// A-ABORT, as a viewer's stop button does, or dropping its connection
// without one, reset or closed. The DICOM library sees the caller gone and
// ends the query's context, so the query ends with its audit entry within
// seconds, far inside the stall bound (set past the test's wait, so it
// cannot be what ends it), and the listener then stops at once instead of
// holding the association until its drain bound.
func TestADroppedCallerEndsItsQuery(t *testing.T) {
	py := python(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "check", "qr-drop.py"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"abort", "rst", "fin"} {
		t.Run(mode, func(t *testing.T) {
			l, audited := endlessListener(t, 10*time.Minute)
			_, port, _ := net.SplitHostPort(l.Addr())
			out, err := command(t, py, "-I", script, port, mode).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "left after 3") {
				t.Fatalf("the caller: %v\n%s", err, out)
			}
			left := time.Now()
			waitFor(t, "the query to end with its audit entry", audited)
			if d := time.Since(left); d > 10*time.Second {
				t.Errorf("the query ended %v after its caller left", d)
			}
			start := time.Now()
			if err := l.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(start); d > 10*time.Second {
				t.Errorf("the listener took %v to stop, holding the dropped caller's association", d)
			}
		})
	}
}

// TestASilentCallerEndsItsQueryAtTheStallBound guards a caller still
// connected that stops taking anything in the middle of a C-FIND (its
// process stopped, as a hung viewer's is): the DICOM library does not see
// it gone, and its write of answers waits on the full connection; the
// query ends at the stall bound with its audit entry, not before, never
// holding the caller's count for good.
func TestASilentCallerEndsItsQueryAtTheStallBound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the caller stops its own process with SIGSTOP")
	}
	py := python(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "check", "qr-drop.py"))
	if err != nil {
		t.Fatal(err)
	}
	const stall = 3 * time.Second
	l, audited := endlessListener(t, stall)
	_, port, _ := net.SplitHostPort(l.Addr())
	cmd := command(t, py, "-I", script, port, "stop")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "stopped after 3") {
		t.Fatalf("the caller said %q: %v", line, err)
	}
	stopped := time.Now()
	waitFor(t, "the query to end with its audit entry", audited)
	if d := time.Since(stopped); d < stall/2 {
		t.Errorf("the query ended %v after its caller stopped taking answers, before the stall bound of %v", d, stall)
	}
	_ = cmd.Process.Kill()
	if err := l.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// endlessListener starts a listener whose receiver answers C-FINDs of
// VIEWER from 127.0.0.0/8 with studies that never end, its stall bound
// stall, and returns it with a report of whether a query has been audited.
func endlessListener(t *testing.T, stall time.Duration) (*dimse.Listener, func() bool) {
	t.Helper()
	var mu sync.Mutex
	var entries []master.AuditEntry
	cfg := &qr.Config{Tenant: "lab", Store: func() (tenant.Pipeline, error) { return endlessStore{}, nil },
		Stores:   func(tenant.Pipeline) *checkedread.Stores { return nil },
		Settings: func(tenant.Pipeline) qr.Settings { return openSettings{} },
		NewID:    func() string { return "id1" },
		Audit: func(_ tenant.Pipeline, e master.AuditEntry) {
			mu.Lock()
			entries = append(entries, e)
			mu.Unlock()
		}}
	q := &tenant.QueryRetrieve{Find: true, StudyRoot: true, AllowIdentified: true,
		Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}})}
	r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main", Enabled: true,
		DIMSE:       tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}}, QueryRetrieve: q},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
	l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, QR: cfg, Tenant: "lab", BindAddress: "127.0.0.1", Drain: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	dimse.SetAnyPort(l)
	dimse.SetStall(l, stall)
	if err := l.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Stop(context.Background()) })
	return l, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(entries) > 0
	}
}

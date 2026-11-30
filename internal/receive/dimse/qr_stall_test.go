package dimse_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// endlessStore answers a search of sessions with pages that never end, so
// a C-FIND always has another answer to hand over.
type endlessStore struct {
	tenant.Pipeline
	tenant.Events
}

func (endlessStore) Search(_ context.Context, q tenant.SearchQuery) (tenant.SearchResult, error) {
	from, _ := strconv.Atoi(q.Page.Cursor)
	var out tenant.SearchResult
	for i := from; i < from+q.Page.Limit; i++ {
		out.Sessions = append(out.Sessions, tenant.CatalogSession{StudyUID: "1.2.3." + strconv.Itoa(i+1), SubjectLabel: "S1", Scans: 1})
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

// dropClient is a pynetdicom caller that reads three answers of a C-FIND
// of every study and then drops its connection without an A-ABORT: reset
// (RST) or closed (FIN), as the argument says.
const dropClient = `import sys, socket, struct, os
from pynetdicom import AE
from pynetdicom.sop_class import StudyRootQueryRetrieveInformationModelFind as FIND
from pydicom.dataset import Dataset
ae = AE(ae_title="VIEWER")
ae.add_requested_context(FIND)
assoc = ae.associate("127.0.0.1", int(sys.argv[1]), ae_title="ARCHIVE")
ds = Dataset(); ds.QueryRetrieveLevel = "STUDY"; ds.StudyInstanceUID = ""
n = 0
for status, ident in assoc.send_c_find(ds, FIND):
    n += 1
    if n == 3:
        break
sock = assoc.dul.socket.socket
if sys.argv[2] == "rst":
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
sock.close()
print("dropped after", n, flush=True)
os._exit(0)
`

// TestADroppedCallerEndsItsQuery guards a caller that drops its
// connection in the middle of a C-FIND without an A-ABORT, reset or
// closed: the DICOM library never sees it gone and would wait for the
// query while the query waits for it; the query ends at the stall bound
// with its audit entry, and the listener then stops at once instead of
// holding the association until its drain bound.
func TestADroppedCallerEndsItsQuery(t *testing.T) {
	py := python(t)
	script := filepath.Join(t.TempDir(), "drop.py")
	if err := os.WriteFile(script, []byte(dropClient), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"rst", "fin"} {
		t.Run(mode, func(t *testing.T) {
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
				Callers: []tenant.CallerRule{{CallingAETitle: "VIEWER", AddressRange: "127.0.0.0/8"}}}
			r := tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "main", Enabled: true,
				DIMSE:       tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE", Callers: []tenant.CallerRule{{CallingAETitle: "STORESCU"}}, QueryRetrieve: q},
				QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}
			l, err := dimse.New(dimse.Config{Receiver: r, Sink: nopSink{}, QR: cfg, Tenant: "lab", BindAddress: "127.0.0.1", Drain: 30 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			dimse.SetAnyPort(l)
			dimse.SetStall(l, 2*time.Second)
			if err := l.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			_, port, _ := net.SplitHostPort(l.Addr())
			if out, err := command(t, py, "-I", script, port, mode).CombinedOutput(); err != nil {
				t.Fatalf("the caller: %v\n%s", err, out)
			}
			waitFor(t, "the query to end with its audit entry", func() bool {
				mu.Lock()
				defer mu.Unlock()
				return len(entries) > 0
			})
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

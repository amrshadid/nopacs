// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/driver/sqlite"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// TestADayOfEmptyQueries guards how much a scanner and a viewer that find
// nothing write to the tenant's audit log: each asks the same C-FIND (PS3.4
// K.4, C.4.1) every 30 seconds for a day, of the services as the server makes
// them, on a tenant's own database. Each query is accounted for, in an entry
// or in the count of one (PS3.15 A.5.3.10), but the log grows by an entry an
// hour, not by 2,880 a day; and no entry holds the value asked for.
func TestADayOfEmptyQueries(t *testing.T) {
	const patientID = "SYN-ZEPHYR-0042"
	ctx := t.Context()
	dir := t.TempDir()
	m, err := sqlite.OpenMaster(ctx, filepath.Join(dir, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	lab := master.Tenant{ID: "t-lab", Name: "lab", Driver: "sqlite", SealedAddress: []byte{1}, State: master.StateReady, Created: time.Now()}
	if err := m.CreateTenant(ctx, lab, master.AuditEntry{ID: randid.ID(), Time: time.Now(), LocalUser: "0", Method: "Setup",
		Outcome: master.OutcomeDone}, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.OpenTenant(ctx, filepath.Join(dir, "lab.db"), lab.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var now atomic.Int64
	now.Store(time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC).UnixNano())
	clock := func() time.Time { return time.Unix(0, now.Load()).UTC() }
	a, err := access.New(access.Config{Store: m, Clock: clock, NewID: randid.ID, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	w := qrWiring{d: Deps{Access: a, Master: m}}
	store := func() (tenant.Pipeline, error) { return st, nil }
	qc, wc := w.config("lab"), worklistConfig(w, nil, "lab")
	qc.Store, qc.Now, wc.Store, wc.Now = store, clock, store, clock
	viewer, err := qr.New(*qc)
	if err != nil {
		t.Fatal(err)
	}
	scanner, err := worklist.New(*wc)
	if err != nil {
		t.Fatal(err)
	}
	receiver := tenant.Receiver{Name: "ct", Type: tenant.ReceiverDIMSE, DIMSE: tenant.DIMSEReceiver{
		QueryRetrieve: &tenant.QueryRetrieve{Find: true, StudyRoot: true, Callers: []tenant.QRCaller{{CallerRule: tenant.CallerRule{CallingAETitle: "VIEWER", AddressRange: "192.0.2.0/24"}}}},
		Worklist:      &tenant.Worklist{Find: true, Callers: []tenant.WorklistCaller{{Rule: tenant.CallerRule{CallingAETitle: "CT1", AddressRange: "192.0.2.0/24"}}}},
	}}
	add := func(ds *dataset.Dataset, at uint32, value string) {
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(at), dataelem.VR(tag.Tag(at).GetVR()), value)); err != nil {
			t.Fatal(err)
		}
	}
	studies := dataset.NewDataset()
	add(studies, 0x00080052, "STUDY")
	add(studies, 0x00100020, patientID)
	add(studies, 0x0020000D, "")
	steps, item, items := dataset.NewDataset(), dataset.NewDataset(), sequence.New()
	add(steps, 0x00100020, patientID)
	add(item, 0x00400002, "20261118")
	if err := items.Append(item); err != nil {
		t.Fatal(err)
	}
	if err := steps.AddSequence(tag.Tag(0x00400100), items); err != nil {
		t.Fatal(err)
	}

	const every, queries = 30 * time.Second, int(24 * time.Hour / (30 * time.Second))
	address := netip.MustParseAddr("192.0.2.7")
	for i := range queries {
		// Each query on an association of its own, so from another port.
		port := uint16(40000 + i) //nolint:gosec // G115: 2,880 ports above 40000 fit.
		if err := viewer.Find(ctx, qr.Request{Receiver: receiver, Model: matching.StudyRoot, Identifier: studies,
			Caller: qr.Caller{CallingAE: "VIEWER", Address: address, Port: port}}, func(*dataset.Dataset, bool) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if err := scanner.Find(ctx, worklist.FindRequest{Receiver: receiver, Query: steps,
			Caller: worklist.Caller{CallingAE: "CT1", Address: address, Port: port}}, func(*dataset.Dataset) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if i%200 == 0 {
			// So no entry finds the writer's queue full.
			if err := a.FlushAudit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		now.Add(int64(every))
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if s := a.AuditStats(); s.Dropped() != 0 || s.Failed != 0 {
		t.Fatalf("entries lost: %+v", s)
	}

	entries, asked := map[string]int{}, map[string]int{}
	page := master.Page{Limit: 1000}
	for {
		es, next, err := st.ListAudit(ctx, master.AuditFilter{}, page)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			if strings.Contains(fmt.Sprintf("%+v", e), patientID) {
				t.Fatalf("an entry holds the value asked for: %+v", e)
			}
			who := e.Details["calling_ae"]
			entries[who]++
			folded, _ := strconv.Atoi(e.Details[access.DetailRepeated])
			asked[who] += 1 + folded
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	for _, who := range []string{"VIEWER", "CT1"} {
		t.Logf("%s: %d queries, %d entries", who, asked[who], entries[who])
		if asked[who] != queries {
			t.Errorf("%s: the log accounts for %d queries, want %d", who, asked[who], queries)
		}
		// One an hour, and the one that ends the run.
		if entries[who] != 25 {
			t.Errorf("%s: %d entries for a day of the same empty query, want 25", who, entries[who])
		}
	}
}

// SPDX-License-Identifier: Apache-2.0

package worklist_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// mppsStore is the part of a tenant's database an N-SET reaches before it
// changes anything; any other method is the embedded nil interface's and
// panics, so a request refused before the store touches nothing else.
type mppsStore struct {
	tenant.Pipeline
	held tenant.MPPSRecord
}

// SetMPPS answers the record held, with the status the N-SET set.
func (s *mppsStore) SetMPPS(_ context.Context, set tenant.MPPSSet, _ master.AuditEntry) (tenant.MPPSRecord, error) {
	r := s.held
	if set.Status != "" {
		r.Status = set.Status
	}
	return r, nil
}

// CompleteMPPS checks nothing.
func (s *mppsStore) CompleteMPPS(context.Context, string, time.Time) (int, error) { return 0, nil }

// MPPS answers the one MPPS held, by its UID.
func (s *mppsStore) MPPS(_ context.Context, uid string) (tenant.MPPSRecord, error) {
	if uid != s.held.UID {
		return tenant.MPPSRecord{}, tenant.Precondition("no such MPPS in this fake")
	}
	return s.held, nil
}

// settingsOf answers the settings an MPPS request reads, their defaults.
type settingsOf struct{}

// WorklistMaxMatches answers the default.
func (settingsOf) WorklistMaxMatches(context.Context) (int, error) { return 500, nil }

// WorklistCharset answers the default.
func (settingsOf) WorklistCharset(context.Context) (string, error) { return "ISO_IR 192", nil }

// WorklistKeep answers an hour.
func (settingsOf) WorklistKeep(context.Context) (time.Duration, error) { return time.Hour, nil }

// MPPSKeep answers an hour.
func (settingsOf) MPPSKeep(context.Context) (time.Duration, error) { return time.Hour, nil }

// QRCallerAssociations answers the default.
func (settingsOf) QRCallerAssociations(context.Context) (int, error) { return 8, nil }

// QRCallerFindsPerMinute answers the default.
func (settingsOf) QRCallerFindsPerMinute(context.Context) (int, error) { return 600, nil }

// TestMPPSRefusalsBeforeTheStore guards an admitted caller's N-CREATE and
// N-SET refused before anything is kept: a SOP Instance UID that is not a
// UID is refused 0117 (the store is not reached); an N-SET of an MPPS that
// another receiver of the tenant took is refused 0112, as one it does not
// hold; and each refusal is an audit entry naming the MPPS's record id when
// one was reached and the status, never the UID.
func TestMPPSRefusalsBeforeTheStore(t *testing.T) {
	store := &mppsStore{held: tenant.MPPSRecord{ID: "rec-of-other", UID: "2.25.7", Receiver: "other", Status: tenant.MPPSInProgress}}
	var audits []master.AuditEntry
	svc, err := worklist.New(worklist.Config{
		Tenant: "lab1", Store: func() (tenant.Pipeline, error) { return store, nil },
		ArchivedUID: func(_ context.Context, _, uid string) (string, error) { return uid, nil },
		JoinKey:     func(context.Context, string) (string, error) { return "", nil },
		TenantID:    func(context.Context) (string, error) { return "t1", nil },
		Open:        func(string, string, []byte) ([]byte, error) { return nil, nil },
		Settings:    func(tenant.Pipeline) worklist.Settings { return settingsOf{} },
		Audit:       func(_ tenant.Pipeline, e master.AuditEntry) { audits = append(audits, e) },
		NewID:       func() string { return "id1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	rcv := tenant.Receiver{Name: "wl", Type: tenant.ReceiverDIMSE, DIMSE: tenant.DIMSEReceiver{Worklist: &tenant.Worklist{MPPS: true,
		Callers: []tenant.WorklistCaller{{Rule: tenant.CallerRule{CallingAETitle: "CT1", AddressRange: "10.0.0.0/8"}}}}}}
	caller := worklist.Caller{CallingAE: "CT1", Address: netip.MustParseAddr("10.1.2.3"), Port: 4100}
	ds := dataset.NewDataset()
	_ = ds.Add(dataelem.NewDataElement(tag.New(0x0040, 0x0252), dataelem.CS, "COMPLETED"))
	ctx := context.Background()

	if a := svc.Create(ctx, worklist.MPPSRequest{Receiver: rcv, Caller: caller, Instance: "1.2.abc", DataSet: ds}); a.Status != worklist.StatusInvalidObjectInstance {
		t.Errorf("an N-CREATE of a UID that is not one answered %04X, want 0117", a.Status)
	}
	if a := svc.Set(ctx, worklist.MPPSRequest{Receiver: rcv, Caller: caller, Instance: "1.2.abc", DataSet: ds}); a.Status != worklist.StatusInvalidObjectInstance {
		t.Errorf("an N-SET of a UID that is not one answered %04X, want 0117", a.Status)
	}
	if a := svc.Set(ctx, worklist.MPPSRequest{Receiver: rcv, Caller: caller, Instance: "2.25.7", DataSet: ds}); a.Status != worklist.StatusNoSuchInstance {
		t.Errorf("an N-SET of another receiver's MPPS answered %04X, want 0112", a.Status)
	}
	if len(audits) != 3 {
		t.Fatalf("%d audit entries, want one per refusal", len(audits))
	}
	last := audits[2]
	if last.Outcome != master.OutcomeRefused || last.Details["mpps"] != "rec-of-other" || last.Details["status"] != "0112" {
		t.Errorf("the refusal's entry %+v, want refused naming the record and 0112", last)
	}
	for _, e := range audits {
		for k, v := range e.Details {
			if v == "2.25.7" || v == "1.2.abc" {
				t.Errorf("an entry holds a UID in %s", k)
			}
		}
	}
}

// TestFinalNSETNeedsASeriesForCompleted guards the final N-SET (PS3.4 Table
// F.7.2-1, Note 1: the state of the MPPS when its status is set): COMPLETED
// with no series in this N-SET and none held is refused 0120 naming the
// Performed Series Sequence; COMPLETED with only its status is accepted when
// an earlier N-SET already stored a series; a COMPLETED N-SET that sends an
// empty sequence replaces the held one and is refused; DISCONTINUED with no
// series is accepted, as the exam may have stopped before any was made.
func TestFinalNSETNeedsASeriesForCompleted(t *testing.T) {
	store := &mppsStore{}
	svc, err := worklist.New(worklist.Config{
		Tenant: "lab1", Store: func() (tenant.Pipeline, error) { return store, nil },
		ArchivedUID: func(_ context.Context, _, uid string) (string, error) { return uid, nil },
		JoinKey:     func(context.Context, string) (string, error) { return "", nil },
		TenantID:    func(context.Context) (string, error) { return "t1", nil },
		Open:        func(string, string, []byte) ([]byte, error) { return nil, nil },
		Settings:    func(tenant.Pipeline) worklist.Settings { return settingsOf{} },
		Audit:       func(tenant.Pipeline, master.AuditEntry) {},
		NewID:       func() string { return "id1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	rcv := tenant.Receiver{Name: "wl", Type: tenant.ReceiverDIMSE, DIMSE: tenant.DIMSEReceiver{Worklist: &tenant.Worklist{MPPS: true,
		Callers: []tenant.WorklistCaller{{Rule: tenant.CallerRule{CallingAETitle: "CT1", AddressRange: "10.0.0.0/8"}}}}}}
	caller := worklist.Caller{CallingAE: "CT1", Address: netip.MustParseAddr("10.1.2.3"), Port: 4100}
	status, seriesSeq := tag.New(0x0040, 0x0252), tag.New(0x0040, 0x0340)
	ds := func(state string, emptySeq bool) *dataset.Dataset {
		d := dataset.NewDataset()
		_ = d.Add(dataelem.NewDataElement(status, dataelem.CS, state))
		if emptySeq {
			if err := d.AddSequence(seriesSeq, sequence.New()); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	for _, c := range []struct {
		name   string
		series int64
		ds     *dataset.Dataset
		want   uint16
	}{
		{"COMPLETED, no series anywhere", 0, ds("COMPLETED", false), worklist.StatusMissingAttribute},
		{"COMPLETED, series held from an earlier N-SET", 2, ds("COMPLETED", false), 0},
		{"COMPLETED, an empty sequence replacing the held one", 2, ds("COMPLETED", true), worklist.StatusMissingAttribute},
		{"DISCONTINUED, no series anywhere", 0, ds("DISCONTINUED", false), 0},
	} {
		store.held = tenant.MPPSRecord{ID: "rec1", UID: "2.25.8", Receiver: "wl", Status: tenant.MPPSInProgress, Series: c.series}
		a := svc.Set(context.Background(), worklist.MPPSRequest{Receiver: rcv, Caller: caller, Instance: "2.25.8", DataSet: c.ds})
		if a.Status != c.want {
			t.Errorf("%s: answered %04X (%s), want %04X", c.name, a.Status, a.Comment, c.want)
			continue
		}
		if c.want != 0 && (len(a.Missing) != 1 || a.Missing[0] != seriesSeq) {
			t.Errorf("%s: names %v, want the Performed Series Sequence", c.name, a.Missing)
		}
	}
}

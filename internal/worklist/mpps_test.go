package worklist_test

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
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

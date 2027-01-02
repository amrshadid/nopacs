// SPDX-License-Identifier: Apache-2.0

package worklist_test

import (
	"context"
	"crypto/sha256"
	"net/netip"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// stepsStore is a tenant database of some steps, or whose read of them fails.
type stepsStore struct {
	tenant.Pipeline
	steps int
	// broken is how many more steps there are that cannot be opened.
	broken int
	err    error
}

// WorklistCandidates hands each step over, until ctx ends.
func (s *stepsStore) WorklistCandidates(ctx context.Context, _ tenant.WorklistPrefilter, each func(tenant.WorklistStep) error) error {
	if s.err != nil || ctx.Err() != nil {
		return cmpErr(s.err, ctx.Err())
	}
	for i := range s.broken + s.steps {
		id := "s1"
		if i < s.broken {
			id = brokenStep
		}
		if err := each(tenant.WorklistStep{ID: id, Status: tenant.WorklistScheduled}); err != nil {
			return err
		}
	}
	return nil
}

// brokenStep is the id of a step that cannot be opened.
const brokenStep = "broken"

// cmpErr returns the first error that is one.
func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// TestOnlyAnEmptyWorklistQueryMayBeCounted guards which worklist queries
// (PS3.4 K.4) the audit log may count instead of writing, and what makes two
// of them the same: only one that ended normally with no step is handed over
// to be counted, never one that answered a step, named a station its caller
// may not see, was refused, failed or was canceled; and its digest is another
// for another value, at the top or in the step's item, and for a caller with
// another AE title, called title, certificate or use of TLS, but not for
// another port. A step that could not be opened makes a query one that is
// written, and its entry says how many there were, whether or not others were
// answered; and so does one that lists only stations its caller may not see.
func TestOnlyAnEmptyWorklistQueryMayBeCounted(t *testing.T) {
	store := &stepsStore{}
	var written []master.AuditEntry
	var empty [][sha256.Size]byte
	svc, err := worklist.New(worklist.Config{
		Tenant: "lab1", Store: func() (tenant.Pipeline, error) { return store, nil },
		ArchivedUID: func(_ context.Context, _, uid string) (string, error) { return uid, nil },
		JoinKey:     func(context.Context, string) (string, error) { return "", nil },
		TenantID:    func(context.Context) (string, error) { return "t1", nil },
		Open: func(_, id string, _ []byte) ([]byte, error) {
			if id == brokenStep {
				return nil, fault.New(fault.Internal, "the seal does not open")
			}
			return []byte(stepJSON("2.25.7")), nil
		},
		Settings: func(tenant.Pipeline) worklist.Settings { return settingsOf{} },
		Audit:    func(_ tenant.Pipeline, e master.AuditEntry) { written = append(written, e) },
		AuditEmpty: func(_ tenant.Pipeline, e master.AuditEntry, d [sha256.Size]byte) {
			if strings.Contains(e.Details["keys"], "P004") || e.Details["matches"] != "0" {
				t.Errorf("the entry of an empty query: %+v", e)
			}
			empty = append(empty, d)
		},
		NewID: func() string { return "id1" },
	})
	if err != nil {
		t.Fatal(err)
	}
	rule := func(ae string) tenant.WorklistCaller {
		return tenant.WorklistCaller{Rule: tenant.CallerRule{CallingAETitle: ae, AddressRange: "10.0.0.0/8"}, Stations: []string{"CT1"}}
	}
	query := func(patient, station, date string) *dataset.Dataset {
		ds, item, items := dataset.NewDataset(), dataset.NewDataset(), sequence.New()
		for _, err := range []error{
			ds.Add(dataelem.NewDataElement(tag.New(0x0010, 0x0020), dataelem.LO, patient)),
			item.Add(dataelem.NewDataElement(tag.New(0x0040, 0x0001), dataelem.AE, station)),
			item.Add(dataelem.NewDataElement(tag.New(0x0040, 0x0002), dataelem.DA, date)),
			items.Append(item), ds.AddSequence(tag.New(0x0040, 0x0100), items),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		return ds
	}
	answered := 0
	ask := func(ctx context.Context, change func(*worklist.FindRequest)) {
		r := worklist.FindRequest{Query: query("P004", "CT1", "20261202"),
			Receiver: tenant.Receiver{Name: "wl", Type: tenant.ReceiverDIMSE, DIMSE: tenant.DIMSEReceiver{Worklist: &tenant.Worklist{Find: true,
				Callers: []tenant.WorklistCaller{rule("CT1"), rule("CT2")}}}},
			Caller: worklist.Caller{CallingAE: "CT1", CalledAE: "NOPACS", Address: netip.MustParseAddr("10.1.2.3"), Port: 4100}}
		change(&r)
		written, empty = nil, nil
		answered = 0
		_ = svc.Find(ctx, r, func(*dataset.Dataset) error { answered++; return nil })
	}
	same := func(*worklist.FindRequest) {}
	station := func(names string) func(*worklist.FindRequest) {
		return func(r *worklist.FindRequest) { r.Query = query("", names, "") }
	}

	ask(t.Context(), same)
	if len(written) != 0 || len(empty) != 1 {
		t.Fatalf("an empty query: %d entries written, %d that may be counted", len(written), len(empty))
	}
	first := empty[0]
	ask(t.Context(), func(r *worklist.FindRequest) { r.Caller.Port = 4101 })
	if len(empty) != 1 || empty[0] != first {
		t.Error("the same query from another port is another")
	}
	for what, change := range map[string]func(*worklist.FindRequest){
		"another Patient ID":  func(r *worklist.FindRequest) { r.Query = query("P005", "CT1", "20261202") },
		"another date":        func(r *worklist.FindRequest) { r.Query = query("P004", "CT1", "20261203") },
		"another AE title":    func(r *worklist.FindRequest) { r.Caller.CallingAE = "CT2" },
		"another called name": func(r *worklist.FindRequest) { r.Caller.CalledAE = "OTHER" },
		"TLS":                 func(r *worklist.FindRequest) { r.Caller.TLS = true },
		"a certificate":       func(r *worklist.FindRequest) { r.Caller.CertificateSHA256 = strings.Repeat("ab", 32) },
	} {
		ask(t.Context(), change)
		if len(empty) != 1 || empty[0] == first {
			t.Errorf("%s: %d empty queries, or taken as the same one", what, len(empty))
		}
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []struct {
		what     string
		ctx      context.Context //nolint:containedctx // each case has its own.
		store    stepsStore
		change   func(*worklist.FindRequest)
		answered int
		// details are what the entry says beside the keys.
		details map[string]string
	}{
		{"a step answered", t.Context(), stepsStore{steps: 1}, same, 1, map[string]string{"matches": "1", "station_refused": "false", "steps_unread": ""}},
		{"two steps not opened", t.Context(), stepsStore{broken: 2}, same, 0, map[string]string{"matches": "0", "steps_unread": "2"}},
		{"a step not opened, one answered", t.Context(), stepsStore{broken: 1, steps: 1}, same, 1, map[string]string{"matches": "1", "steps_unread": "1"}},
		{"another caller's station", t.Context(), stepsStore{}, station("MR9"), 0, map[string]string{"station_refused": "true"}},
		{"two stations of others", t.Context(), stepsStore{steps: 1}, station(`MR8\ MR9`), 0, map[string]string{"station_refused": "true"}},
		{"a refusal", t.Context(), stepsStore{}, func(r *worklist.FindRequest) { r.Receiver.DIMSE.Worklist.Find = false }, 0, nil},
		{"a failure", t.Context(), stepsStore{err: fault.New(fault.Internal, "the disk is broken")}, same, 0, nil},
		{"a cancel", canceled, stepsStore{}, same, 0, nil},
	} {
		*store = c.store
		ask(c.ctx, c.change)
		if len(written) != 1 || len(empty) != 0 {
			t.Errorf("%s: %d entries written, %d that may be counted", c.what, len(written), len(empty))
			continue
		}
		if answered != c.answered {
			t.Errorf("%s: %d steps answered, want %d", c.what, answered, c.answered)
		}
		for k, want := range c.details {
			if got := written[0].Details[k]; got != want {
				t.Errorf("%s: the entry says %s %q, want %q", c.what, k, got, want)
			}
		}
	}

	// A list with a station the caller may see is not a refused one.
	*store = stepsStore{}
	ask(t.Context(), station(`CT1\MR9`))
	if len(written) != 0 || len(empty) != 1 {
		t.Errorf("a list with the caller's own station: %d entries written, %d that may be counted", len(written), len(empty))
	}
}

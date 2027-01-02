// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// brokenSearch is a tenant database whose searches fail.
type brokenSearch struct{ *fakeStore }

// Search fails.
func (brokenSearch) Search(context.Context, tenant.SearchQuery) (tenant.SearchResult, error) {
	return tenant.SearchResult{}, fault.New(fault.Internal, "the disk is broken")
}

// TestOnlyAnEmptyFindMayBeCounted guards which C-FINDs the audit log may count
// instead of writing: only one that ended normally with no match. One that
// answered something, was refused, failed or was canceled has its own entry
// each time it is asked; and a service given no way to count writes them all.
func TestOnlyAnEmptyFindMayBeCounted(t *testing.T) {
	st := &fakeStore{}
	s := runService(t, st, 1)
	var written, empty []master.AuditEntry
	s.cfg.Audit = func(_ tenant.Pipeline, e master.AuditEntry) { written = append(written, e) }
	s.cfg.AuditEmpty = func(_ tenant.Pipeline, e master.AuditEntry, _ [sha256.Size]byte) { empty = append(empty, e) }
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	refused := findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: ""})
	refused.Caller.CallingAE = "STRANGER"
	ask := findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: ""})
	for _, c := range []struct {
		what    string
		ctx     context.Context //nolint:containedctx // each case has its own.
		r       Request
		studies int
		broken  bool
		empty   bool
		outcome master.Outcome
	}{
		{"no match", t.Context(), ask, 0, false, true, master.OutcomeDone},
		{"a match", t.Context(), ask, 1, false, false, master.OutcomeDone},
		{"a refusal", t.Context(), refused, 0, false, false, master.OutcomeRefused},
		{"a failure", t.Context(), ask, 0, true, false, master.OutcomeRefused},
		{"a cancel", canceled, ask, 0, false, false, master.OutcomeDone},
	} {
		written, empty, st.studies = nil, nil, c.studies
		s.cfg.Store = func() (tenant.Pipeline, error) { return st, nil }
		if c.broken {
			s.cfg.Store = func() (tenant.Pipeline, error) { return brokenSearch{st}, nil }
		}
		_ = s.Find(c.ctx, c.r, func(*dataset.Dataset, bool) error { return nil })
		if len(written)+len(empty) != 1 || (len(empty) == 1) != c.empty {
			t.Errorf("%s: %d entries written and %d that may be counted", c.what, len(written), len(empty))
			continue
		}
		if e := append(written, empty...)[0]; e.Outcome != c.outcome {
			t.Errorf("%s: its entry says %s, want %s", c.what, e.Outcome, c.outcome)
		}
	}

	cfg := s.cfg
	cfg.Store, cfg.AuditEmpty, written, st.studies = func() (tenant.Pipeline, error) { return st, nil }, nil, nil, 0
	plain, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := plain.Find(t.Context(), ask, func(*dataset.Dataset, bool) error { return nil }); err != nil || len(written) != 1 {
		t.Errorf("a service that cannot count wrote %d entries of an empty query: %v", len(written), err)
	}
}

// TestAnEmptyFindIsTheSameOnlyWhenAllOfItIs guards what makes two empty
// C-FINDs the same: the whole identifier, a key no row holds too, the model,
// what the association agreed to, and the caller's AE title, certificate and
// use of TLS. Another port, as each association has, makes no difference. The
// entry holds none of the values.
func TestAnEmptyFindIsTheSameOnlyWhenAllOfItIs(t *testing.T) {
	s := runService(t, &fakeStore{}, 1)
	var digests [][sha256.Size]byte
	s.cfg.AuditEmpty = func(_ tenant.Pipeline, e master.AuditEntry, d [sha256.Size]byte) {
		for k, v := range e.Details {
			if strings.Contains(v, "SYN-1") || strings.Contains(v, "HEAD") {
				t.Errorf("the entry's %s holds a value asked for: %s", k, v)
			}
		}
		digests = append(digests, d)
	}
	ask := func(change func(*Request)) [sha256.Size]byte {
		t.Helper()
		r := findRequest(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", tagPatientID: "SYN-1", 0x00180015: "HEAD"})
		r.Receiver.DIMSE.QueryRetrieve.PatientRoot = true
		r.Receiver.DIMSE.QueryRetrieve.Callers = []tenant.QRCaller{{CallerRule: tenant.CallerRule{CallingAETitle: "VIEWER"}}, {CallerRule: tenant.CallerRule{CallingAETitle: "VIEWER2"}}}
		change(&r)
		digests = nil
		if err := s.Find(t.Context(), r, func(*dataset.Dataset, bool) error { return nil }); err != nil || len(digests) != 1 {
			t.Fatalf("an empty query gave %d digests: %v", len(digests), err)
		}
		return digests[0]
	}
	first := ask(func(*Request) {})
	if ask(func(r *Request) { r.Caller.Port = 50001 }) != first {
		t.Error("the same query from another port is another")
	}
	for what, change := range map[string]func(*Request){
		"another Patient ID": func(r *Request) {
			r.Identifier = identifier(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", tagPatientID: "SYN-2", 0x00180015: "HEAD"})
		},
		"another value of a key no row holds": func(r *Request) {
			r.Identifier = identifier(t, "STUDY", map[uint32]string{tagStudyInstanceUID: "", tagPatientID: "SYN-1", 0x00180015: "KNEE"})
		},
		"the other model":      func(r *Request) { r.Model = matching.PatientRoot },
		"relational queries":   func(r *Request) { r.Agreed.Relational = true },
		"a combined date-time": func(r *Request) { r.Agreed.CombinedDateTime = true },
		"fuzzy names":          func(r *Request) { r.Agreed.FuzzyNames = true },
		"another AE title":     func(r *Request) { r.Caller.CallingAE = "VIEWER2" },
		"TLS":                  func(r *Request) { r.Caller.TLS = true },
		"a certificate":        func(r *Request) { r.Caller.CertificateSHA256 = strings.Repeat("ab", 32) },
	} {
		if ask(change) == first {
			t.Errorf("%s: taken as the same query", what)
		}
	}
}

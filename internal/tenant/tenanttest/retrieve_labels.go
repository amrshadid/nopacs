// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// retrieveClaim is the id the suite's labeled retrieves are asked with: the
// job's entry claims it, and a claim is taken once.
const retrieveClaim = "pull-of-the-day"

// retrieveLabel returns the labels a retrieve gives the study of the UID of n
// at the second given, waiting for 100000 seconds.
func (e *penv) retrieveLabel(patient, study string, n, seconds int) tenant.RetrieveLabels {
	s := newPreparedStudy(patient, study, n, seconds)
	s.Source, s.Expires = tenant.PreparedByRetrieve, at(seconds+100000)
	a := e.audit()
	a.Object = s.ID
	return tenant.RetrieveLabels{Study: s, Audit: a}
}

// labeledRetrieve returns a retrieve of n studies with the labels, whose keys
// no other seed's share, and the job's entry, which claims retrieveClaim.
func (e *penv) labeledRetrieve(n, seed, seconds int, labels ...tenant.RetrieveLabels) (tenant.RetrieveQueue, master.AuditEntry) {
	id := e.id("j")
	a := e.audit()
	a.Object = id
	return tenant.RetrieveQueue{ID: id, Node: "pacs", Receiver: "scanner", Method: tenant.NodeMove, Reason: "second reading", KeyID: preparedKey,
			Selection: []byte("sealed-selection"), Expected: make([]int64, n), StudyKeys: retrieveKeys(seed, n), Labels: labels,
			Minted: func(string) (tenant.PreparedUID, error) { return preparedUID(70), nil }, Now: at(seconds)},
		a.WithDetails(master.DetailClientRequestID, retrieveClaim)
}

// testRetrieveLabels guards that the labels of a retrieve are stored with its
// job and never without it: a refused label, a study another retrieve asks
// for, a node that is not there, a caller refused and a bound reached each
// leave no job, no record, no event and no claim; the same request corrected
// is then taken, whole; a repeated retrieve with the same labels is taken and
// stores nothing; and the labels of a study waiting for a UID the server made
// give it the retrieve's.
func testRetrieveLabels(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	p := e.penv
	taken, _, err := p.give(p.p, "pat-09", "stu-9", 9, 2)
	e.ok("the labels another study has", err)
	busy, a := p.labeledRetrieve(1, 50, 2)
	_, err = e.p.QueueRetrieve(e.ctx, busy, a.WithDetails(master.DetailClientRequestID, "another"), nil)
	e.ok("a retrieve without labels", err)
	entries := len(e.allAudit(master.AuditFilter{}))
	names, _ := p.preparedEvents()

	good := func(s int) tenant.RetrieveLabels { return p.retrieveLabel("pat-01", "stu-1", 1, s) }
	many := make([]tenant.RetrieveLabels, tenant.MaxRetrieveLabels+1)
	for i := range many {
		many[i] = p.retrieveLabel("pat-01", "", 100+i, 3)
	}
	bounded := p.retrieveLabel("pat-02", "stu-2", 2, 3)
	bounded.Study.MaxWaiting = 2
	for _, tt := range []struct {
		what   string
		kind   fault.Kind
		at     string
		labels []tenant.RetrieveLabels
		change func(q *tenant.RetrieveQueue)
		guard  tenant.Guard
	}{
		{"a label another study has", fault.Conflict, "labels[1]: ", []tenant.RetrieveLabels{good(3), p.retrieveLabel("pat-09", "stu-9", 2, 3)}, nil, nil},
		{"more labels than may wait", fault.Precondition, "labels[1]: ", []tenant.RetrieveLabels{good(3), bounded}, nil, nil},
		{"a study another retrieve asks for", fault.Precondition, "", []tenant.RetrieveLabels{good(3)},
			func(q *tenant.RetrieveQueue) { q.StudyKeys = append(retrieveKeys(3, 1), retrieveKeys(50, 1)...) }, nil},
		{"a node that is not there", fault.NotFound, "", []tenant.RetrieveLabels{good(3)}, func(q *tenant.RetrieveQueue) { q.Node = "nowhere" }, nil},
		{"a caller refused in the transaction", fault.Denied, "", []tenant.RetrieveLabels{good(3)}, nil,
			func(context.Context) error { return fault.New(fault.Denied, "refused") }},
		{"more labels than studies", fault.Invalid, "", []tenant.RetrieveLabels{good(3), p.retrieveLabel("pat-02", "", 2, 3), p.retrieveLabel("pat-03", "", 3, 3)}, nil, nil},
		{"more labels than one retrieve gives", fault.Invalid, "a retrieve gives at most 200 studies", many,
			func(q *tenant.RetrieveQueue) {
				q.Expected, q.StudyKeys = make([]int64, len(many)), retrieveKeys(3, len(many))
			}, nil},
	} {
		q, a := p.labeledRetrieve(2, 3, 3, tt.labels...)
		if tt.change != nil {
			tt.change(&q)
		}
		_, err := e.p.QueueRetrieve(e.ctx, q, a, tt.guard)
		e.wantKind(tt.what, err, tt.kind)
		if err != nil && !strings.HasPrefix(fault.Message(err), tt.at) {
			e.Errorf("%s: %q does not begin with %q", tt.what, fault.Message(err), tt.at)
		}
		if _, err := e.p.RetrieveJob(e.ctx, q.ID); fault.KindOf(err) != fault.NotFound {
			e.Errorf("%s: the refused retrieve has a job (%v)", tt.what, err)
		}
		if studies, patients := p.countPrepared(); studies != 1 || patients != 1 {
			e.Errorf("%s: %d studies and %d patients are prepared, want the one before it", tt.what, studies, patients)
		}
		if now, _ := p.preparedEvents(); !slices.Equal(now, names) {
			e.Errorf("%s: the events are %v, want %v", tt.what, now, names)
		}
		if n := len(e.allAudit(master.AuditFilter{})); n != entries {
			e.Errorf("%s: %d entries, want %d", tt.what, n, entries)
		}
	}
	p.wantStudyState("the other study after the refusals", taken, tenant.PreparedWaiting)

	first, second := good(4), p.retrieveLabel("pat-01", "", 2, 4)
	q, a := p.labeledRetrieve(3, 4, 4, first, second)
	_, err = e.p.QueueRetrieve(e.ctx, q, a, nil)
	e.ok("the retrieve corrected, asked with the same id", err)
	for i, l := range []tenant.RetrieveLabels{first, second} {
		s := p.wantStudyState("of the retrieve", l.Study.ID, tenant.PreparedWaiting)
		if s.PatientLabel != "pat-01" || s.Label != l.Study.Label || s.Source != tenant.PreparedByRetrieve || !s.UIDGiven || !s.Expires.Equal(at(100004)) {
			e.Errorf("the retrieve stored %+v", s)
		}
		if got := p.matches(joinDigest(2*(i+1)), 30); !slices.Equal(got, []string{l.Study.ID}) {
			e.Errorf("the UID of label %d finds %v, want %s", i, got, l.Study.ID)
		}
		if a, ok := p.entryOf(l.Audit.ID); !ok || a.Object != l.Study.ID || a.Details[tenant.DetailPreparedSource] != "retrieve" {
			e.Errorf("the record's entry is %+v, %v", a, ok)
		}
	}
	names = append(names, "study_prepared "+first.Study.ID, "study_prepared "+second.Study.ID)
	if now, _ := p.preparedEvents(); !slices.Equal(now, names) {
		e.Errorf("the events are %v, want %v", now, names)
	}

	again, a := p.labeledRetrieve(1, 5, 5, good(5))
	_, err = e.p.QueueRetrieve(e.ctx, again, a.WithDetails(master.DetailClientRequestID, "again"), nil)
	e.ok("a second retrieve with the labels the study has", err)
	if studies, _ := p.countPrepared(); studies != 3 {
		e.Errorf("%d studies are prepared after the repeat, want 3", studies)
	}

	made := newPreparedStudy("pat-05", "stu-5", 5, 6)
	made.UIDGiven = false
	waiting := p.prepare(made)
	bound, a := p.labeledRetrieve(1, 6, 7, p.retrieveLabel("pat-05", "stu-5", 6, 7))
	_, err = e.p.QueueRetrieve(e.ctx, bound, a.WithDetails(master.DetailClientRequestID, "bound"), nil)
	e.ok("the labels of a study waiting for the UID made for it", err)
	if s := p.wantStudyState("given the retrieve's UID", waiting.ID, tenant.PreparedWaiting); !s.UIDGiven || !slices.Equal(p.matches(joinDigest(12), 30), []string{waiting.ID}) {
		e.Errorf("the study did not take the retrieve's UID: %+v", s)
	}
}

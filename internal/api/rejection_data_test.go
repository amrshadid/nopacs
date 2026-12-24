// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// noteCertificate is the SHA-256 of the certificate the note's caller proved
// itself with: what a rejection policy names as TITLE+sha256:DIGEST.
const noteCertificate = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// noteInjector is a tenant's store that archives a rejection note with the
// first commit that holds two instances or more: the commit's first instance
// is the note and the others are the instances it names.
type noteInjector struct {
	tenant.Pipeline
	mu   sync.Mutex
	note *tenant.RejectionNote
}

func (n *noteInjector) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	n.mu.Lock()
	if n.note == nil && len(c.Instances) >= 2 {
		id, err := tenant.NewCorrectionID(time.Now())
		if err != nil {
			n.mu.Unlock()
			return tenant.Series{}, err
		}
		note := tenant.RejectionNote{ID: id, SOPInstanceUID: c.Instances[0].SOPInstanceUID, Title: tenant.TitleQuality,
			Modifiers: []string{"DCM:111207"}, Caller: tenant.Caller{CallingAETitle: "PRISMA1", Address: "10.20.0.31:50288", CertificateSHA256: noteCertificate},
			Scope: tenant.ScopeReceiver, BeforeStorage: time.Minute}
		for _, in := range c.Instances[1:] {
			note.Targets = append(note.Targets, tenant.RejectionRef{StudyUID: c.StudyUID, SeriesUID: c.SeriesUID, InstanceUID: in.SOPInstanceUID})
		}
		n.note = &note
		c.Notes = append(c.Notes, note)
	}
	n.mu.Unlock()
	return n.Pipeline.CommitSeries(ctx, c)
}

// TestRejectionAnswersWithData guards the three rejection methods against a
// rejection a reception archived (made through the store): ListRejections
// answers it with its fields, ListRejections and GetRejection agree, a page
// of targets is cut where the page size says and ends without a token,
// GetRejection answers each target's outcome and place, a reader lists and
// reads but may not undo, a key without a grant or with a grant on another
// tenant is refused, a writer's undo answers the rejection undone (and again
// the same), and the list and the targets then show the outcomes it left.
func TestRejectionAnswersWithData(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	files, _ := metaFiles(t)
	inj := &noteInjector{}
	receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline { inj.Pipeline = p; return inj })
	if inj.note == nil {
		t.Fatal("no commit held two instances: the test archived no rejection note")
	}
	note := *inj.note
	rs, ok := f.pipelineOf("lab1").(tenant.Rejections)
	if !ok {
		t.Fatal("the tenant's store keeps no rejections")
	}
	ctx := context.Background()
	if _, err := rs.StartRejection(ctx, note.ID, time.Now()); err != nil {
		t.Fatalf("StartRejection: %v", err)
	}
	var decisions []tenant.RejectionDecision
	for i := range note.Targets {
		o := tenant.RejectionHeld
		if i > 0 {
			o = tenant.RejectionOtherStudy
		}
		decisions = append(decisions, tenant.RejectionDecision{Ord: i + 1, Outcome: o})
	}
	if err := rs.DecideRejectionTargets(ctx, note.ID, decisions, time.Now()); err != nil {
		t.Fatalf("DecideRejectionTargets: %v", err)
	}
	if _, err := rs.FinishRejection(ctx, note.ID, "", time.Now(), nil); err != nil {
		t.Fatalf("FinishRejection: %v", err)
	}
	held, other := int64(1), int64(len(note.Targets)-1)
	wantCounts := func(t *testing.T, got []*v1.RejectionOutcomeCount, held, other int64) {
		t.Helper()
		want := map[v1.RejectionOutcome]int64{}
		if held > 0 {
			want[v1.RejectionOutcome_REJECTION_OUTCOME_HELD] = held
		}
		if other > 0 {
			want[v1.RejectionOutcome_REJECTION_OUTCOME_OTHER_STUDY] = other
		}
		if len(got) != len(want) {
			t.Errorf("counts %v, want %v", got, want)
			return
		}
		for _, c := range got {
			if want[c.GetOutcome()] != c.GetCount() {
				t.Errorf("counts %v, want %v", got, want)
			}
		}
	}
	wantRejection := func(t *testing.T, r *v1.Rejection, state v1.RejectionState, held, other int64) {
		t.Helper()
		if r.GetId() != note.ID || r.GetTitle() != v1.RejectionTitle_REJECTION_TITLE_QUALITY || r.GetNoteInstanceUid() != note.SOPInstanceUID ||
			r.GetReceiver() != "scanner1" || r.GetCallerAeTitle() != "PRISMA1" || r.GetCallerKeyId() != "" || r.GetCallerAddress() != "10.20.0.31:50288" || r.GetCallerCertificateSha256() != noteCertificate ||
			r.GetState() != state || r.GetIgnoredReason() != "" || len(r.GetCorrectionIds()) != 0 ||
			r.GetReceived() == nil || r.GetChanged() == nil || r.GetChanged().AsTime().Before(r.GetReceived().AsTime()) {
			t.Errorf("the rejection is %v, want %s from PRISMA1 at scanner1 with its note %s", r, state, note.SOPInstanceUID)
		}
		wantCounts(t, r.GetCounts(), held, other)
	}
	writer, _ := f.key(f.onTenant("lab1", master.RoleWriter))
	d := &catalogData{f: f}
	list := func(c clients) outcome {
		return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: "lab1"})
	}
	get := func(size int32, token string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.rejections.GetRejection, &v1.GetRejectionRequest{Tenant: "lab1", Id: note.ID, PageSize: size, PageToken: token})
		}
	}
	undo := func(c clients) outcome {
		return call(c.rejections.UndoRejection, &v1.UndoRejectionRequest{Tenant: "lab1", Id: note.ID, Reason: "sent by mistake"})
	}
	d.refusals(t, "ListRejections", func(c clients, tn string) outcome {
		return call(c.rejections.ListRejections, &v1.ListRejectionsRequest{Tenant: tn})
	})
	d.refusals(t, "GetRejection", func(c clients, tn string) outcome {
		return call(c.rejections.GetRejection, &v1.GetRejectionRequest{Tenant: tn, Id: note.ID})
	})
	d.refusals(t, "UndoRejection", func(c clients, tn string) outcome {
		return call(c.rejections.UndoRejection, &v1.UndoRejectionRequest{Tenant: tn, Id: note.ID, Reason: "x"})
	})

	var firstPage *v1.GetRejectionResponse
	f.run(t, []tcase{
		{name: "a reader lists", as: f.lab1Reader, call: list, audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.ListRejectionsResponse)
			if len(r.GetRejections()) != 1 || r.GetNextPageToken() != "" {
				t.Fatalf("the list holds %d rejections with token %q, want one and none", len(r.GetRejections()), r.GetNextPageToken())
			}
			wantRejection(t, r.GetRejections()[0], v1.RejectionState_REJECTION_STATE_APPLIED, held, other)
		}},
		{name: "a reader reads it whole", as: f.lab1Reader, call: get(0, ""), audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.GetRejectionResponse)
			wantRejection(t, r.GetRejection(), v1.RejectionState_REJECTION_STATE_APPLIED, held, other)
			if len(r.GetTargets()) != len(note.Targets) || r.GetNextPageToken() != "" {
				t.Fatalf("%d targets with token %q, want %d and none", len(r.GetTargets()), r.GetNextPageToken(), len(note.Targets))
			}
			for i, tg := range r.GetTargets() {
				want := v1.RejectionOutcome_REJECTION_OUTCOME_OTHER_STUDY
				if i == 0 {
					want = v1.RejectionOutcome_REJECTION_OUTCOME_HELD
				}
				if tg.GetLevel() != "instance" || tg.GetUid() != note.Targets[i].InstanceUID || tg.GetOutcome() != want || tg.GetCorrectionId() != "" {
					t.Errorf("target %d is %v, want instance %s with outcome %s", i, tg, note.Targets[i].InstanceUID, want)
				}
			}
		}},
		{name: "a reader reads the first page of one", as: f.lab1Reader, call: get(1, ""), check: func(t *testing.T, o outcome) {
			firstPage = o.res.(*v1.GetRejectionResponse)
			if len(firstPage.GetTargets()) != 1 || firstPage.GetTargets()[0].GetUid() != note.Targets[0].InstanceUID {
				t.Fatalf("the first page holds %v, want target 1", firstPage.GetTargets())
			}
			wantToken := "1"
			if len(note.Targets) == 1 {
				wantToken = ""
			}
			if firstPage.GetNextPageToken() != wantToken {
				t.Errorf("the first page's token is %q, want %q", firstPage.GetNextPageToken(), wantToken)
			}
		}},
		{name: "a reader may not undo", as: f.lab1Reader, call: undo, code: connect.CodePermissionDenied},
		{name: "a writer undoes", as: writer, call: undo, audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.UndoRejectionResponse)
			wantRejection(t, r.GetRejection(), v1.RejectionState_REJECTION_STATE_UNDONE, held, other)
		}},
		{name: "an undo asked again", as: writer, call: undo, audit: inTenant("lab1", master.OutcomeDone), check: func(t *testing.T, o outcome) {
			wantRejection(t, o.res.(*v1.UndoRejectionResponse).GetRejection(), v1.RejectionState_REJECTION_STATE_UNDONE, held, other)
		}},
		{name: "the list shows it undone", as: f.lab1Reader, call: list, check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.ListRejectionsResponse)
			if len(r.GetRejections()) != 1 {
				t.Fatalf("the list holds %d rejections, want 1", len(r.GetRejections()))
			}
			wantRejection(t, r.GetRejections()[0], v1.RejectionState_REJECTION_STATE_UNDONE, held, other)
		}},
	})
	if got, err := rs.Rejection(ctx, note.ID); err != nil || got.State != tenant.RejectionUndone {
		t.Errorf("the store holds the rejection as %+v (%v), want undone", got, err)
	}
}

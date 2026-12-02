package api_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestIDsAnswerAsLabels guards the stable ids on the catalog's reads: every
// subject, session and scan is answered with its id and its parents', a
// masked key's answer included (an id is never a value of the data); a
// read that names a row by its id answers what the same read by its labels
// answers, for the gets, the lists of a parent and a scan's metadata; and a
// request that gives an id and labels together, or an id of another level
// than the field takes, is refused as invalid before anything is read.
func TestIDsAnswerAsLabels(t *testing.T) {
	c := newCorrectionArchive(t)
	ctx := context.Background()
	reader := c.as(c.lab1Reader)
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleReader))
	for _, p := range c.a.scans(t) {
		byLabels, err := reader.catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", SubjectLabel: p.Subject, SessionLabel: p.Session, ScanLabel: p.Scan})
		if err != nil {
			t.Fatal(err)
		}
		sc := byLabels.GetScan()
		ids := tenant.CatalogIDs{Subject: sc.GetSubjectId(), Session: sc.GetSessionId(), Scan: sc.GetId()}
		if ids.IsZero() || ids.Validate() != nil {
			t.Fatalf("the scan %v is answered with the ids %+v", p, ids)
		}
		byID, err := reader.catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", Id: sc.GetId()})
		if err != nil || !proto.Equal(byID.GetScan(), sc) {
			t.Errorf("GetScan by id answered %v, %v; by labels %v", byID.GetScan(), err, sc)
		}
		se, err := reader.catalog.GetSession(ctx, &v1.GetSessionRequest{Tenant: "lab1", SubjectLabel: p.Subject, SessionLabel: p.Session})
		if err != nil {
			t.Fatal(err)
		}
		if se.GetSession().GetId() != ids.Session || se.GetSession().GetSubjectId() != ids.Subject {
			t.Errorf("the session answers the ids %s of %s, its scan %+v", se.GetSession().GetId(), se.GetSession().GetSubjectId(), ids)
		}
		seByID, err := reader.catalog.GetSession(ctx, &v1.GetSessionRequest{Tenant: "lab1", Id: ids.Session})
		if err != nil || !proto.Equal(seByID.GetSession(), se.GetSession()) {
			t.Errorf("GetSession by id answered %v, %v; by labels %v", seByID.GetSession(), err, se.GetSession())
		}
		sub, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", Id: ids.Subject})
		if err != nil || sub.GetSubject().GetLabel() != p.Subject || sub.GetSubject().GetId() != ids.Subject {
			t.Errorf("GetSubject by id answered %v, %v; want %s", sub.GetSubject(), err, p.Subject)
		}
		sessions, err := reader.catalog.ListSessions(ctx, &v1.ListSessionsRequest{Tenant: "lab1", SubjectId: ids.Subject})
		labeled, lerr := reader.catalog.ListSessions(ctx, &v1.ListSessionsRequest{Tenant: "lab1", SubjectLabel: p.Subject})
		if err != nil || lerr != nil || !proto.Equal(sessions, labeled) {
			t.Errorf("ListSessions by the subject's id answered %v, %v; by its label %v, %v", sessions, err, labeled, lerr)
		}
		scans, err := reader.catalog.ListScans(ctx, &v1.ListScansRequest{Tenant: "lab1", SessionId: ids.Session})
		labeledScans, lerr := reader.catalog.ListScans(ctx, &v1.ListScansRequest{Tenant: "lab1", SubjectLabel: p.Subject, SessionLabel: p.Session})
		if err != nil || lerr != nil || !proto.Equal(scans, labeledScans) {
			t.Errorf("ListScans by the session's id answered %v, %v; by its labels %v, %v", scans, err, labeledScans, lerr)
		}
		meta, err := reader.metadata.GetScanMetadata(ctx, &v1.GetScanMetadataRequest{Tenant: "lab1", Id: ids.Scan})
		metaLabels, merr := reader.metadata.GetScanMetadata(ctx, &v1.GetScanMetadataRequest{Tenant: "lab1", SubjectLabel: p.Subject,
			SessionLabel: p.Session, ScanLabel: p.Scan})
		if err != nil || merr != nil || !proto.Equal(meta, metaLabels) {
			t.Errorf("GetScanMetadata by id answered %v; by labels %v", err, merr)
		}
		// A masked key is answered the same ids.
		m, err := c.as(masked).catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", Id: ids.Scan})
		if err != nil || m.GetScan().GetId() != ids.Scan || m.GetScan().GetSessionId() != ids.Session || m.GetScan().GetSubjectId() != ids.Subject {
			t.Errorf("a masked key's GetScan by id answered %v, %v, want the ids %+v", m.GetScan(), err, ids)
		}

		// One or the other, never both; and an id of the level asked.
		for name, call := range map[string]func() error{
			"GetScan with labels and an id": func() error {
				_, err := reader.catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", SubjectLabel: p.Subject, SessionLabel: p.Session, ScanLabel: p.Scan,
					Id: ids.Scan})
				return err
			},
			"GetSubject with a label and an id": func() error {
				_, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", SubjectLabel: p.Subject, Id: ids.Subject})
				return err
			},
			"a delete's target with labels and an id": func() error {
				_, err := c.as(c.lab1Admin).corrections.Delete(ctx, &v1.DeleteRequest{Tenant: "lab1", Reason: "consent withdrawn", ValidateOnly: true,
					Target: &v1.CorrectionTarget{SubjectLabel: p.Subject, Id: ids.Subject}})
				return err
			},
			"GetScan by a session's id": func() error {
				_, err := reader.catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", Id: ids.Session})
				return err
			},
			"GetSubject by a text that is not an id": func() error {
				_, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", Id: "sub_SHORT"})
				return err
			},
		} {
			if err := call(); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("%s answered %v, want INVALID_ARGUMENT", name, err)
			}
		}
	}
}

// TestIDFollowsARelabel guards the id through a relabel: the old label
// gives a reader a bare not found (no pointer to the new one), while the
// subject's and the scan's ids, unchanged, name the data under its new
// labels.
func TestIDFollowsARelabel(t *testing.T) {
	c := newCorrectionArchive(t)
	ctx := context.Background()
	reader := c.as(c.lab1Reader)
	sub, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", SubjectLabel: c.subject})
	if err != nil {
		t.Fatal(err)
	}
	var scanID string
	for _, p := range c.a.scans(t) {
		if p.Subject == c.subject {
			sc, err := reader.catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", SubjectLabel: p.Subject, SessionLabel: p.Session, ScanLabel: p.Scan})
			if err != nil {
				t.Fatal(err)
			}
			scanID = sc.GetScan().GetId()
		}
	}
	res := mustCall[*v1.RelabelResponse](t, "relabel", relabelCall(subjectTarget(c.subject), "sub-renamed")(c.as(c.lab1Admin)))
	id := res.GetCorrection().GetId()
	c.waitCorrection(t, id, func(cor *v1.Correction) bool { return cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	_, err = reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", SubjectLabel: c.subject})
	if !bare(err, id) {
		t.Errorf("a reader's lookup by the old label answered %v, want a bare not found", err)
	}
	got, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", Id: sub.GetSubject().GetId()})
	if err != nil || got.GetSubject().GetLabel() != "sub-renamed" || got.GetSubject().GetId() != sub.GetSubject().GetId() {
		t.Errorf("a reader's lookup by the subject's id answered %v, %v, want sub-renamed with the same id", got.GetSubject(), err)
	}
	sc, err := reader.catalog.GetScan(ctx, &v1.GetScanRequest{Tenant: "lab1", Id: scanID})
	if err != nil || sc.GetScan().GetSubjectLabel() != "sub-renamed" || sc.GetScan().GetSubjectId() != sub.GetSubject().GetId() {
		t.Errorf("a reader's lookup by the scan's id answered %v, %v, want it under sub-renamed", sc.GetScan(), err)
	}
}

// TestMergedIDAnswersMerged guards the id of a subject a merge absorbed:
// asked by any caller who may read the tenant (a reader, a masked key) it
// answers NOT_FOUND with the reason MERGED, the surviving subject's id and
// the merge in its ErrorInfo; the survivor keeps its id; and once the merge
// is undone the id names the subject again.
func TestMergedIDAnswersMerged(t *testing.T) {
	c := newCorrectionArchive(t)
	ctx := context.Background()
	reader := c.as(c.lab1Reader)
	from, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", SubjectLabel: c.subject})
	if err != nil {
		t.Fatal(err)
	}
	into, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", SubjectLabel: c.other})
	if err != nil {
		t.Fatal(err)
	}
	prev := mustCall[*v1.MergeResponse](t, "merge preview", mergeCall(&v1.MergeRequest{Id: from.GetSubject().GetId(),
		IntoSubjectId: into.GetSubject().GetId(), Reason: "one patient under two ids", ValidateOnly: true})(c.as(c.lab1Admin)))
	res := mustCall[*v1.MergeResponse](t, "merge", mergeCall(&v1.MergeRequest{Id: from.GetSubject().GetId(), IntoSubjectId: into.GetSubject().GetId(),
		Reason: "one patient under two ids", Confirm: prev.GetPreview().GetConfirm()})(c.as(c.lab1Admin)))
	id := res.GetCorrection().GetId()
	c.waitCorrection(t, id, func(cor *v1.Correction) bool { return cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleReader))
	for name, who := range map[string]caller{"a reader": c.lab1Reader, "a masked key": masked} {
		_, err := c.as(who).catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", Id: from.GetSubject().GetId()})
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeNotFound || !strings.HasPrefix(ce.Message(), "MERGED: ") {
			t.Fatalf("%s: the merged id answered %v, want NOT_FOUND MERGED", name, err)
		}
		ri, ok := codes.ReasonOfError(ce)
		if !ok || ri.Reason != "MERGED" || ri.Metadata["into_id"] != into.GetSubject().GetId() || ri.Metadata["correction"] != id {
			t.Errorf("%s: the merged id's error info is %+v, want MERGED into %s by %s", name, ri, into.GetSubject().GetId(), id)
		}
	}
	got, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", Id: into.GetSubject().GetId()})
	if err != nil || got.GetSubject().GetLabel() != c.other {
		t.Errorf("the surviving subject's id answered %v, %v", got.GetSubject(), err)
	}
	mustCall[*v1.UndoCorrectionResponse](t, "undo", undoCall(id, "two patients after all")(c.as(c.lab1Admin)))
	back, err := reader.catalog.GetSubject(ctx, &v1.GetSubjectRequest{Tenant: "lab1", Id: from.GetSubject().GetId()})
	if err != nil || back.GetSubject().GetLabel() != c.subject {
		t.Errorf("after the merge's undo the merged id answered %v, %v, want %s", back.GetSubject(), err, c.subject)
	}
}

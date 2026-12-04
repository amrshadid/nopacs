// SPDX-License-Identifier: Apache-2.0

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
// patient, study and series is answered with its id and its parents', a
// masked key's answer included (an id is never a value of the data); a
// read that names a row by its id answers what the same read by its labels
// answers, for the gets, the lists of a parent and a series' metadata; and a
// request that gives an id and labels together, or an id of another level
// than the field takes, is refused as invalid before anything is read.
func TestIDsAnswerAsLabels(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	ctx := context.Background()
	reader := c.as(c.lab1Reader)
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleReader))
	for _, p := range c.a.seriesList(t) {
		byLabels, err := reader.catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series})
		if err != nil {
			t.Fatal(err)
		}
		sc := byLabels.GetSeries()
		ids := tenant.CatalogIDs{Patient: sc.GetPatientId(), Study: sc.GetStudyId(), Series: sc.GetId()}
		if ids.IsZero() || ids.Validate() != nil {
			t.Fatalf("the series %v is answered with the ids %+v", p, ids)
		}
		byID, err := reader.catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", Id: sc.GetId()})
		if err != nil || !proto.Equal(byID.GetSeries(), sc) {
			t.Errorf("GetSeries by id answered %v, %v; by labels %v", byID.GetSeries(), err, sc)
		}
		se, err := reader.catalog.GetStudy(ctx, &v1.GetStudyRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study})
		if err != nil {
			t.Fatal(err)
		}
		if se.GetStudy().GetId() != ids.Study || se.GetStudy().GetPatientId() != ids.Patient {
			t.Errorf("the study answers the ids %s of %s, its series %+v", se.GetStudy().GetId(), se.GetStudy().GetPatientId(), ids)
		}
		seByID, err := reader.catalog.GetStudy(ctx, &v1.GetStudyRequest{Tenant: "lab1", Id: ids.Study})
		if err != nil || !proto.Equal(seByID.GetStudy(), se.GetStudy()) {
			t.Errorf("GetStudy by id answered %v, %v; by labels %v", seByID.GetStudy(), err, se.GetStudy())
		}
		sub, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", Id: ids.Patient})
		if err != nil || sub.GetPatient().GetLabel() != p.Patient || sub.GetPatient().GetId() != ids.Patient {
			t.Errorf("GetPatient by id answered %v, %v; want %s", sub.GetPatient(), err, p.Patient)
		}
		studies, err := reader.catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: "lab1", PatientId: ids.Patient})
		labeled, lerr := reader.catalog.ListStudies(ctx, &v1.ListStudiesRequest{Tenant: "lab1", PatientLabel: p.Patient})
		if err != nil || lerr != nil || !proto.Equal(studies, labeled) {
			t.Errorf("ListStudies by the patient's id answered %v, %v; by its label %v, %v", studies, err, labeled, lerr)
		}
		seriesList, err := reader.catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: "lab1", StudyId: ids.Study})
		labeledSeries, lerr := reader.catalog.ListSeries(ctx, &v1.ListSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study})
		if err != nil || lerr != nil || !proto.Equal(seriesList, labeledSeries) {
			t.Errorf("ListSeries by the study's id answered %v, %v; by its labels %v, %v", seriesList, err, labeledSeries, lerr)
		}
		meta, err := reader.metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{Tenant: "lab1", Id: ids.Series})
		metaLabels, merr := reader.metadata.GetSeriesMetadata(ctx, &v1.GetSeriesMetadataRequest{Tenant: "lab1", PatientLabel: p.Patient,
			StudyLabel: p.Study, SeriesLabel: p.Series})
		if err != nil || merr != nil || !proto.Equal(meta, metaLabels) {
			t.Errorf("GetSeriesMetadata by id answered %v; by labels %v", err, merr)
		}
		// A masked key is answered the same ids.
		m, err := c.as(masked).catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", Id: ids.Series})
		if err != nil || m.GetSeries().GetId() != ids.Series || m.GetSeries().GetStudyId() != ids.Study || m.GetSeries().GetPatientId() != ids.Patient {
			t.Errorf("a masked key's GetSeries by id answered %v, %v, want the ids %+v", m.GetSeries(), err, ids)
		}

		// One or the other, never both; and an id of the level asked.
		for name, call := range map[string]func() error{
			"GetSeries with labels and an id": func() error {
				_, err := reader.catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series,
					Id: ids.Series})
				return err
			},
			"GetPatient with a label and an id": func() error {
				_, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: p.Patient, Id: ids.Patient})
				return err
			},
			"a delete's target with labels and an id": func() error {
				_, err := c.as(c.lab1Admin).corrections.Delete(ctx, &v1.DeleteRequest{Tenant: "lab1", Reason: "consent withdrawn", ValidateOnly: true,
					Target: &v1.CorrectionTarget{PatientLabel: p.Patient, Id: ids.Patient}})
				return err
			},
			"GetSeries by a study's id": func() error {
				_, err := reader.catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", Id: ids.Study})
				return err
			},
			"GetPatient by a text that is not an id": func() error {
				_, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", Id: "pat_SHORT"})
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
// patient's and the series' ids, unchanged, name the data under its new
// labels.
func TestIDFollowsARelabel(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	ctx := context.Background()
	reader := c.as(c.lab1Reader)
	sub, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: c.patient})
	if err != nil {
		t.Fatal(err)
	}
	var seriesID string
	for _, p := range c.a.seriesList(t) {
		if p.Patient == c.patient {
			sc, err := reader.catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series})
			if err != nil {
				t.Fatal(err)
			}
			seriesID = sc.GetSeries().GetId()
		}
	}
	res := mustCall[*v1.RelabelResponse](t, "relabel", relabelCall(patientTarget(c.patient), "pat-renamed")(c.as(c.lab1Admin)))
	id := res.GetCorrection().GetId()
	c.waitCorrection(t, id, func(cor *v1.Correction) bool { return cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	_, err = reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: c.patient})
	if !bare(err, id) {
		t.Errorf("a reader's lookup by the old label answered %v, want a bare not found", err)
	}
	got, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", Id: sub.GetPatient().GetId()})
	if err != nil || got.GetPatient().GetLabel() != "pat-renamed" || got.GetPatient().GetId() != sub.GetPatient().GetId() {
		t.Errorf("a reader's lookup by the patient's id answered %v, %v, want pat-renamed with the same id", got.GetPatient(), err)
	}
	sc, err := reader.catalog.GetSeries(ctx, &v1.GetSeriesRequest{Tenant: "lab1", Id: seriesID})
	if err != nil || sc.GetSeries().GetPatientLabel() != "pat-renamed" || sc.GetSeries().GetPatientId() != sub.GetPatient().GetId() {
		t.Errorf("a reader's lookup by the series' id answered %v, %v, want it under pat-renamed", sc.GetSeries(), err)
	}
}

// TestMergedIDAnswersMerged guards the id of a patient a merge absorbed:
// asked by any caller who may read the tenant (a reader, a masked key) it
// answers NOT_FOUND with the reason MERGED, the surviving patient's id and
// the merge in its ErrorInfo; the survivor keeps its id; and once the merge
// is undone the id names the patient again.
func TestMergedIDAnswersMerged(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	ctx := context.Background()
	reader := c.as(c.lab1Reader)
	from, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: c.patient})
	if err != nil {
		t.Fatal(err)
	}
	into, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", PatientLabel: c.other})
	if err != nil {
		t.Fatal(err)
	}
	prev := mustCall[*v1.MergeResponse](t, "merge preview", mergeCall(&v1.MergeRequest{Id: from.GetPatient().GetId(),
		IntoPatientId: into.GetPatient().GetId(), Reason: "one patient under two ids", ValidateOnly: true})(c.as(c.lab1Admin)))
	res := mustCall[*v1.MergeResponse](t, "merge", mergeCall(&v1.MergeRequest{Id: from.GetPatient().GetId(), IntoPatientId: into.GetPatient().GetId(),
		Reason: "one patient under two ids", Confirm: prev.GetPreview().GetConfirm()})(c.as(c.lab1Admin)))
	id := res.GetCorrection().GetId()
	c.waitCorrection(t, id, func(cor *v1.Correction) bool { return cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED })
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleReader))
	for name, who := range map[string]caller{"a reader": c.lab1Reader, "a masked key": masked} {
		_, err := c.as(who).catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", Id: from.GetPatient().GetId()})
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeNotFound || !strings.HasPrefix(ce.Message(), "MERGED: ") {
			t.Fatalf("%s: the merged id answered %v, want NOT_FOUND MERGED", name, err)
		}
		ri, ok := codes.ReasonOfError(ce)
		if !ok || ri.Reason != "MERGED" || ri.Metadata["into_id"] != into.GetPatient().GetId() || ri.Metadata["correction"] != id {
			t.Errorf("%s: the merged id's error info is %+v, want MERGED into %s by %s", name, ri, into.GetPatient().GetId(), id)
		}
	}
	got, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", Id: into.GetPatient().GetId()})
	if err != nil || got.GetPatient().GetLabel() != c.other {
		t.Errorf("the surviving patient's id answered %v, %v", got.GetPatient(), err)
	}
	mustCall[*v1.UndoCorrectionResponse](t, "undo", undoCall(id, "two patients after all")(c.as(c.lab1Admin)))
	back, err := reader.catalog.GetPatient(ctx, &v1.GetPatientRequest{Tenant: "lab1", Id: from.GetPatient().GetId()})
	if err != nil || back.GetPatient().GetLabel() != c.patient {
		t.Errorf("after the merge's undo the merged id answered %v, %v, want %s", back.GetPatient(), err, c.patient)
	}
}

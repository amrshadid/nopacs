// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedReaderGetsNoReceivedUIDFromJobFailures guards that a job's
// failures, read by a masked key, hold no instance id of an instance
// archived as received: there it is the SOP Instance UID the sender gave,
// which the catalog withholds from the same key, and each id left out is
// marked withheld. A person reading the same list gets the ids, unmarked.
func TestMaskedReaderGetsNoReceivedUIDFromJobFailures(t *testing.T) {
	t.Parallel()
	d := newJobData(t)
	f := d.f
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	job := d.makeJob(t, "pacs", d.study.GetPatientLabel())
	d.work(t, "pacs", true, true)
	list := func(as caller) []*v1.JobFailure {
		req := &v1.ListJobFailuresRequest{Tenant: "lab1", Id: job.GetId(), IncludeWarnings: true}
		return mustCall[*v1.ListJobFailuresResponse](t, "list failures", call(f.as(as).jobs.ListJobFailures, req)).GetFailures()
	}
	person := list(f.lab1Reader)
	if len(person) == 0 {
		t.Fatal("the job has no failure to read")
	}
	for _, x := range person {
		if x.GetInstanceId() == "" || x.GetWithheld() {
			t.Errorf("a person's reader is answered a failure without its instance id, or marked withheld: %v", x)
		}
	}
	got := list(masked)
	if len(got) != len(person) {
		t.Fatalf("the masked key read %d failures, a person %d", len(got), len(person))
	}
	for _, x := range got {
		if x.GetInstanceId() != "" {
			t.Errorf("the masked key is answered the received instance id %q (code %s)", x.GetInstanceId(), x.GetCode())
		}
		// The empty id is marked, so a client tells it from a failure that
		// names no instance.
		if !x.GetWithheld() {
			t.Errorf("the masked key's failure leaves its instance id empty without marking it withheld: %v", x)
		}
		if x.GetSeriesLabel() == "" || x.GetCode() == v1.JobFailureCode_JOB_FAILURE_CODE_UNSPECIFIED {
			t.Errorf("the masked key lost more than the instance id: %v", x)
		}
	}
}

// TestMaskedKeyGetsNoReceivedUIDAfterItsInstanceIsDeleted guards that a
// record naming an instance archived as received keeps its UID from a
// masked key after a person deletes that instance, though the delete of the
// last such instance of a series clears the series' mark: the correction's
// target and the UIDs it holds arrivals by, and a scrub's finding of the
// instance, are judged by the instance, which the catalog no longer holds.
func TestMaskedKeyGetsNoReceivedUIDAfterItsInstanceIsDeleted(t *testing.T) {
	t.Parallel()
	f, a, path, _ := mixedSeries(t)
	received := a.held(t, path)[1] // held[0] was given a profile by mixedSeries
	a.markDamaged(t, path, received)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	target := &v1.CorrectionTarget{PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series, InstanceId: received.SOPInstanceUID}
	prev := mustCall[*v1.DeleteResponse](t, "preview", deleteCall(target, "consent withdrawn", "", true)(f.as(f.lab1Admin)))
	made := mustCall[*v1.DeleteResponse](t, "delete", deleteCall(target, "consent withdrawn", prev.GetPreview().GetConfirm(), false)(f.as(f.lab1Admin))).GetCorrection()
	sc := mustCall[*v1.GetSeriesResponse](t, "series", call(f.as(local).catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1",
		PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series})).GetSeries()
	if sc.GetValuesWithheld() || sc.GetInstanceCount() != 1 {
		t.Fatalf("the series after the delete: %v; the test needs its mark cleared", sc)
	}
	get := func(as caller) *v1.Correction {
		return mustCall[*v1.GetCorrectionResponse](t, "get", call(f.as(as).corrections.GetCorrection,
			&v1.GetCorrectionRequest{Tenant: "lab1", Id: made.GetId()})).GetCorrection()
	}
	if p := get(f.lab1Operator); p.GetTarget().GetInstanceId() != received.SOPInstanceUID {
		t.Errorf("a person's correction: %v", p.GetTarget())
	}
	m := get(masked)
	if m.GetTarget().GetInstanceId() != "" {
		t.Errorf("the masked key is answered the deleted instance's received UID %q", m.GetTarget().GetInstanceId())
	}
	for _, h := range m.GetHolds() {
		if h.GetValue() == received.SOPInstanceUID || h.GetKind() != v1.HeldValueKind_HELD_VALUE_KIND_PATIENT {
			t.Errorf("the masked key is answered the hold %s %s", h.GetKind(), h.GetValue())
		}
	}
	findings := mustCall[*v1.ListScrubFindingsResponse](t, "findings", call(f.as(masked).corrections.ListScrubFindings,
		&v1.ListScrubFindingsRequest{Tenant: "lab1", IncludeCleared: true})).GetFindings()
	for _, fd := range findings {
		if fd.GetInstanceId() == received.SOPInstanceUID || strings.Contains(fd.GetKey(), received.SOPInstanceUID) {
			t.Errorf("the masked key's finding holds the received UID: %v", fd)
		}
	}
}

// TestMaskedKeyGetsNoReceivedUIDFromInstanceLists guards that the other
// lists that answer an instance id or a storage key withhold them from a
// masked key for a series archived as received, marking each left out
// withheld, and answer them to a person, unmarked: a scrub's findings (id
// and key), a sample of a storage (which, while the tenant's mask is off,
// draws from the objects the masked key may read alone, so it holds none
// of the series and is not marked; with the mask on it holds them, key and
// id withheld and marked), a correction's target and
// the UIDs it holds arrivals by, and a resolution
// of an instance, which answers the masked key unknown, as for a UID never
// held, so it cannot tell whether a sender's UID is in the archive.
func TestMaskedKeyGetsNoReceivedUIDFromInstanceLists(t *testing.T) {
	t.Parallel()
	c := newCorrectionArchive(t)
	masked, _ := c.maskedKey(c.onTenant("lab1", master.RoleOperator))
	// A series of the MR patient, which a person deletes below, and one of the
	// CT patient, which a scrub finds damaged; both archived as received.
	var mrPath, ctPath label.Path
	for _, p := range c.a.seriesList(t) {
		if p.Patient == c.patient {
			mrPath = p
		} else if ctPath.Patient == "" {
			ctPath = p
		}
	}
	ctHeld := c.a.held(t, ctPath)[0]
	c.a.markDamaged(t, ctPath, ctHeld)

	// Scrub findings.
	findings := func(as caller) []*v1.ScrubFinding {
		return mustCall[*v1.ListScrubFindingsResponse](t, "findings",
			call(c.as(as).corrections.ListScrubFindings, &v1.ListScrubFindingsRequest{Tenant: "lab1"})).GetFindings()
	}
	if got := findings(c.lab1Operator); len(got) != 1 || got[0].GetInstanceId() != ctHeld.SOPInstanceUID || got[0].GetKey() != ctHeld.Key ||
		got[0].GetWithheld() {
		t.Errorf("a person's findings: %v", got)
	}
	if got := findings(masked); len(got) != 1 || got[0].GetInstanceId() != "" || got[0].GetKey() != "" || got[0].GetSeriesLabel() != ctPath.Series ||
		!got[0].GetWithheld() {
		t.Errorf("the masked key's findings hold a received id or key, or do not mark them withheld: %v", got)
	}

	// A sample of the storage.
	sample := func(as caller) []*v1.SampledObject {
		return mustCall[*v1.VerifySampleResponse](t, "sample",
			call(c.as(as).replicas.VerifySample, &v1.VerifySampleRequest{Tenant: "lab1", Storage: "main", Count: 100})).GetObjects()
	}
	for _, o := range sample(c.lab1Operator) {
		if o.GetKey() == "" || o.GetInstanceId() == "" || o.GetWithheld() {
			t.Errorf("a person's sample lacks a key or an id, or is marked withheld: %v", o)
		}
	}
	if got := sample(masked); len(got) != 0 {
		t.Errorf("with the mask off, the masked key's sample holds %v, want none of what it may not read", got)
	}
	c.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOn)
	got := sample(masked)
	c.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOff)
	if len(got) == 0 {
		t.Fatal("with the mask on, the masked key's sample is empty")
	}
	for _, o := range got {
		if o.GetKey() != "" || o.GetInstanceId() != "" || o.GetSha256() == "" || !o.GetWithheld() {
			t.Errorf("the masked key's sample holds a received key or id, or does not mark them withheld: %v", o)
		}
	}

	// A resolution, before the delete: current to a person, unknown to the
	// masked key.
	resolve := func(as caller, uid string) v1.InstanceDisposition {
		r := mustCall[*v1.ResolveInstancesResponse](t, "resolve", call(c.as(as).corrections.ResolveInstances,
			&v1.ResolveInstancesRequest{Tenant: "lab1", Members: []*v1.InstanceRef{{InstanceId: uid, Revision: 1}}})).GetInstances()
		if len(r) != 1 {
			t.Fatalf("resolve answered %v", r)
		}
		if as == masked && (r[0].GetPatientLabel() != "" || r[0].GetSha256() != "") {
			t.Errorf("the masked key's resolution places the instance: %v", r[0])
		}
		return r[0].GetDisposition()
	}
	if got := resolve(c.lab1Operator, ctHeld.SOPInstanceUID); got != v1.InstanceDisposition_INSTANCE_DISPOSITION_CURRENT {
		t.Errorf("a person's resolution: %v", got)
	}
	if got := resolve(masked, ctHeld.SOPInstanceUID); got != v1.InstanceDisposition_INSTANCE_DISPOSITION_UNKNOWN {
		t.Errorf("the masked key's resolution of a received UID: %v, want unknown", got)
	}

	// A correction of one instance, made by a person.
	mrHeld := c.a.held(t, mrPath)[0]
	series := mrPath.Series
	target := &v1.CorrectionTarget{PatientLabel: mrPath.Patient, StudyLabel: mrPath.Study, SeriesLabel: series, InstanceId: mrHeld.SOPInstanceUID}
	prev := mustCall[*v1.DeleteResponse](t, "preview", deleteCall(target, "consent withdrawn", "", true)(c.as(c.lab1Admin)))
	made := mustCall[*v1.DeleteResponse](t, "delete", deleteCall(target, "consent withdrawn", prev.GetPreview().GetConfirm(), false)(c.as(c.lab1Admin))).GetCorrection()
	get := func(as caller) *v1.Correction {
		return mustCall[*v1.GetCorrectionResponse](t, "get", call(c.as(as).corrections.GetCorrection,
			&v1.GetCorrectionRequest{Tenant: "lab1", Id: made.GetId()})).GetCorrection()
	}
	uidHolds := func(cor *v1.Correction) int {
		n := 0
		for _, h := range cor.GetHolds() {
			if h.GetKind() != v1.HeldValueKind_HELD_VALUE_KIND_PATIENT {
				n++
			}
		}
		return n
	}
	if p := get(c.lab1Operator); p.GetTarget().GetInstanceId() != mrHeld.SOPInstanceUID || uidHolds(p) == 0 || p.GetTarget().GetWithheld() ||
		p.GetHoldsWithheld() {
		t.Errorf("a person's correction: target %v, holds %v, holds withheld %v", p.GetTarget(), p.GetHolds(), p.GetHoldsWithheld())
	}
	if m := get(masked); m.GetTarget().GetInstanceId() != "" || uidHolds(m) != 0 || m.GetTarget().GetSeriesLabel() != series ||
		!m.GetTarget().GetWithheld() || !m.GetHoldsWithheld() {
		t.Errorf("the masked key's correction holds a received UID, or does not mark it withheld: target %v, holds %v, holds withheld %v",
			m.GetTarget(), m.GetHolds(), m.GetHoldsWithheld())
	}
	list := mustCall[*v1.ListCorrectionsResponse](t, "list", call(c.as(masked).corrections.ListCorrections,
		&v1.ListCorrectionsRequest{Tenant: "lab1"})).GetCorrections()
	for _, cor := range list {
		if cor.GetTarget().GetInstanceId() != "" {
			t.Errorf("the masked key's list of corrections holds a received UID: %v", cor.GetTarget())
		}
		// A list answers no holds, so none is marked withheld.
		if cor.GetHoldsWithheld() {
			t.Errorf("the masked key's list of corrections marks holds withheld that it never answers: %v", cor)
		}
	}
	if got := resolve(masked, mrHeld.SOPInstanceUID); got != v1.InstanceDisposition_INSTANCE_DISPOSITION_UNKNOWN {
		t.Errorf("the masked key's resolution of a deleted received UID: %v, want unknown", got)
	}
}

// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/searchfill"
)

// addExtraReq returns a call that adds an extra search attribute.
func addExtraReq(tenant, attribute string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.search.AddSearchAttribute, &v1.AddSearchAttributeRequest{Tenant: tenant, Attribute: attribute})
	}
}

// removeExtraReq returns a call that removes an extra search attribute.
func removeExtraReq(tenant, attribute string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.search.RemoveSearchAttribute, &v1.RemoveSearchAttributeRequest{Tenant: tenant, Attribute: attribute})
	}
}

// extraListed returns the extra attribute keyword as ListSearchAttributes
// answers it to a reader of tenant, nil when it is not listed.
func extraListed(t *testing.T, f *placeFixture, as caller, tenant, keyword string) *v1.SearchAttribute {
	t.Helper()
	r := mustCall[*v1.ListSearchAttributesResponse](t, "ListSearchAttributes",
		call(f.as(as).search.ListSearchAttributes, &v1.ListSearchAttributesRequest{Tenant: tenant}))
	var out *v1.SearchAttribute
	for _, a := range r.GetAttributes() {
		if a.GetField() == keyword {
			if out != nil {
				t.Fatalf("%s is listed twice", keyword)
			}
			out = a
		}
		if !a.GetExtra() && a.GetState() != search.ExtraReady && a.GetState() != search.ExtraBuilding {
			t.Errorf("the built-in attribute %s is listed in the state %q", a.GetField(), a.GetState())
		}
	}
	return out
}

// runSearchFill takes the search backfill job id of lab1 to its end, as the
// server's runner does, reading lab1's storage.
func runSearchFill(t *testing.T, d *catalogData, id string) {
	t.Helper()
	r, err := searchfill.New(searchfill.Config{Store: d.a.p, Now: d.f.now,
		Storages: func(context.Context) (searchfill.Storages, error) { return oneStorage{s: d.a.store}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(context.Background(), id)
	if err != nil || !res.Ended {
		t.Fatalf("the job %s: %+v, %v; want it ended", id, res, err)
	}
}

// testAddSearchAttribute guards AddSearchAttribute: the refusals of every
// tenant's method; admin on the tenant (a reader, a writer and an operator
// are refused) and never a masked key, whose refusal is recorded with the
// mark; the refusals of the store, each with its kind and an entry in the
// tenant's log (an attribute the rules refuse is invalid, one built in or
// added already exists, an add while a fill runs a precondition failure);
// the entry of an add names the keyword, its tag, kind and job, and never
// the text as typed when it names no attribute. An add in a tenant that
// holds series is building, with its job, in ListSearchAttributes and
// refused by a search until the job ends, then ready and searchable; an
// add in a tenant with none is ready at once, with no job.
func testAddSearchAttribute(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "AddSearchAttribute", func(c clients, tenant string) outcome {
		return addExtraReq(tenant, "PatientPosition")(c)
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleAdmin))
	failed := func(name, attribute string, code connect.Code, msg string, details map[string]string) tcase {
		return tcase{name: name, as: d.f.lab1Admin, call: addExtraReq("lab1", attribute), code: code, msg: msg,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: details}}
	}
	added := map[string]string{"attribute": "PatientPosition", "tag": "(0018,5100)", "kind": search.KindCode, "job": "*"}
	var jobID string
	d.f.run(t, []tcase{
		{name: "a reader is refused", as: d.f.lab1Reader, call: addExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied},
		{name: "a writer is refused", as: writer, call: addExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied},
		{name: "an operator is refused", as: d.f.lab1Operator, call: addExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied},
		{name: "a masked admin is refused", as: masked, call: addExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied,
			msg: access.MessageMaskedDecision, audit: &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", object: "PatientPosition",
				details: map[string]string{access.DetailMasked: "true", "attribute": "PatientPosition", "tag": "(0018,5100)"}}},
		failed("a sequence", "ReferencedImageSequence", connect.CodeInvalidArgument, "sequence",
			map[string]string{"attribute": "ReferencedImageSequence", "tag": "(0008,1140)"}),
		failed("binary data", "PixelData", connect.CodeInvalidArgument, "binary", map[string]string{"attribute": "PixelData"}),
		failed("a private attribute", `(0019,"SIEMENS MR HEADER",08)`, connect.CodeInvalidArgument, "private",
			map[string]string{"attribute": "invalid"}),
		failed("no attribute the dictionary knows", "Real^Name", connect.CodeInvalidArgument, "data dictionary",
			map[string]string{"attribute": "invalid"}),
		failed("an attribute built in", "Modality", connect.CodeAlreadyExists, "built in", map[string]string{"attribute": "Modality", "tag": "(0008,0060)"}),
		failed("an instance's attribute", "InstanceNumber", connect.CodeAlreadyExists, "built in", map[string]string{"attribute": "InstanceNumber"}),
		{name: "added by an admin", as: d.f.lab1Admin, call: addExtraReq("lab1", "(0018,5100)"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "PatientPosition", details: added},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.AddSearchAttributeResponse)
				a, j := r.GetAttribute(), r.GetJob()
				if a.GetField() != "PatientPosition" || !a.GetExtra() || a.GetState() != search.ExtraBuilding || a.GetReady() ||
					a.GetKind() != search.KindCode || !a.GetMulti() || a.GetSortable() || !strings.Contains(a.GetDescription(), "Patient Position") {
					t.Errorf("the add answers the attribute %v", a)
				}
				if j.GetState() != v1.JobState_JOB_STATE_QUEUED || j.GetSearchBackfill() == nil ||
					len(j.GetSearchBackfill().GetFields()) != 1 || j.GetSearchBackfill().GetFields()[0] != "PatientPosition" {
					t.Errorf("the add answers the job %v, want a queued search backfill of PatientPosition", j)
				}
				jobID = j.GetId()
			}},
		failed("another while the fill has not ended", "ImagedNucleus", connect.CodeFailedPrecondition, "",
			map[string]string{"attribute": "ImagedNucleus", "kind": search.KindText}),
	})
	// The text of an entry that names no attribute is never the text typed,
	// and the entry of a failed add names no job, since none was made.
	for _, e := range d.f.tenantLog("lab1") {
		if _, ok := e.Details["job"]; ok && e.Outcome != master.OutcomeDone && strings.HasSuffix(e.Method, "/AddSearchAttribute") {
			t.Errorf("the entry of a failed add names the job %s", e.Details["job"])
		}
		for k, v := range e.Details {
			if strings.Contains(v, "Real^Name") || strings.Contains(v, "SIEMENS") {
				t.Errorf("an entry keeps the text as typed: %s=%q", k, v)
			}
		}
	}
	if a := extraListed(t, d.f, d.f.lab1Reader, "lab1", "PatientPosition"); a == nil || a.GetState() != search.ExtraBuilding || a.GetReady() || !a.GetExtra() {
		t.Fatalf("ListSearchAttributes lists %v, want PatientPosition building", a)
	}
	query := &v1.SearchRequest{Tenant: "lab1", Query: `PatientPosition = "HFS"`, Count: true}
	if o := call(d.f.as(d.f.lab1Reader).search.Search, query); o.code() != connect.CodeFailedPrecondition {
		t.Errorf("a search naming the attribute being filled: %v, want a precondition failure", o.err)
	}
	runSearchFill(t, d, jobID)
	if a := extraListed(t, d.f, d.f.lab1Reader, "lab1", "PatientPosition"); a == nil || a.GetState() != search.ExtraReady || !a.GetReady() {
		t.Fatalf("ListSearchAttributes lists %v once the job ended, want PatientPosition ready", a)
	}
	got := mustCall[*v1.SearchResponse](t, "Search", call(d.f.as(d.f.lab1Reader).search.Search, query))
	mr := 0
	for _, s := range d.seriesList {
		if s.GetModality() == "MR" {
			mr++
		}
	}
	if got.GetTotalCount() != int64(mr) || mr == 0 {
		t.Errorf("a search of PatientPosition finds %d series, want the %d MR series, each holding HFS", got.GetTotalCount(), mr)
	}
	for _, s := range got.GetSeries() {
		if s.GetModality() != "MR" {
			t.Errorf("a search of PatientPosition finds the %s series %s", s.GetModality(), s.GetLabel())
		}
	}
	d.f.run(t, []tcase{
		failed("added already", "PatientPosition", connect.CodeAlreadyExists, "already", map[string]string{"attribute": "PatientPosition"}),
		// lab2 holds no series: the attribute is ready at once.
		{name: "added in a tenant with no series", as: d.f.lab2Admin, call: addExtraReq("lab2", "ContrastBolusAgent"),
			audit: &wantAudit{log: "lab2", outcome: master.OutcomeDone, object: "ContrastBolusAgent",
				details: map[string]string{"attribute": "ContrastBolusAgent", "tag": "(0018,0010)", "kind": search.KindText}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.AddSearchAttributeResponse)
				if r.GetJob() != nil || r.GetAttribute().GetState() != search.ExtraReady || !r.GetAttribute().GetReady() {
					t.Errorf("an add in a tenant with no series answers %v, want it ready with no job", r)
				}
				// Its entry names no job, as none exists.
				found := false
				for _, e := range d.f.tenantLog("lab2") {
					if strings.HasSuffix(e.Method, "/AddSearchAttribute") && e.Outcome == master.OutcomeDone {
						found = true
						if j, ok := e.Details["job"]; ok {
							t.Errorf("the entry of an add that made no job names the job %q", j)
						}
					}
				}
				if !found {
					t.Error("lab2's log holds no entry of the add")
				}
			}},
	})
}

// testRemoveSearchAttribute guards RemoveSearchAttribute: the refusals of
// every tenant's method; admin on the tenant (a reader, a writer and an
// operator are refused), never a masked key; one not added is not found
// and text that names no attribute invalid, each with an entry in the
// tenant's log; a removal is recorded with the keyword, tag, kind and job,
// is removing at once (a search naming it is refused), and is gone from
// ListSearchAttributes once its job ends. A tenant holds at most 32 extra
// attributes: the 33rd is a precondition failure naming the bound, and a
// removal frees a place.
func testRemoveSearchAttribute(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "RemoveSearchAttribute", func(c clients, tenant string) outcome {
		return removeExtraReq(tenant, "PatientPosition")(c)
	})
	writer, _ := d.f.key(d.f.onTenant("lab1", master.RoleWriter))
	masked, _ := d.f.maskedKey(d.f.onTenant("lab1", master.RoleAdmin))
	a := mustCall[*v1.AddSearchAttributeResponse](t, "AddSearchAttribute", addExtraReq("lab1", "PatientPosition")(d.f.as(d.f.lab1Admin)))
	runSearchFill(t, d, a.GetJob().GetId())
	failed := func(name, attribute string, code connect.Code, msg string, details map[string]string) tcase {
		return tcase{name: name, as: d.f.lab1Admin, call: removeExtraReq("lab1", attribute), code: code, msg: msg,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: details}}
	}
	var jobID string
	d.f.run(t, []tcase{
		{name: "a reader is refused", as: d.f.lab1Reader, call: removeExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied},
		{name: "a writer is refused", as: writer, call: removeExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied},
		{name: "an operator is refused", as: d.f.lab1Operator, call: removeExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied},
		{name: "a masked admin is refused", as: masked, call: removeExtraReq("lab1", "PatientPosition"), code: connect.CodePermissionDenied,
			msg: access.MessageMaskedDecision, audit: &wantAudit{outcome: master.OutcomeRefused, tenant: "lab1", object: "PatientPosition",
				details: map[string]string{access.DetailMasked: "true", "attribute": "PatientPosition"}}},
		failed("one not added", "ContrastBolusAgent", connect.CodeNotFound, "ContrastBolusAgent", map[string]string{"attribute": "ContrastBolusAgent"}),
		failed("no attribute", "Real^Name", connect.CodeInvalidArgument, "attribute", map[string]string{"attribute": "invalid"}),
		{name: "removed by an admin", as: d.f.lab1Admin, call: removeExtraReq("lab1", "PatientPosition"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "PatientPosition",
				details: map[string]string{"attribute": "PatientPosition", "tag": "(0018,5100)", "kind": search.KindCode, "job": "*"}},
			check: func(t *testing.T, o outcome) {
				j := o.res.(*v1.RemoveSearchAttributeResponse).GetJob()
				if j.GetState() != v1.JobState_JOB_STATE_QUEUED || j.GetSearchBackfill() == nil {
					t.Errorf("the removal answers the job %v, want a queued search backfill", j)
				}
				jobID = j.GetId()
			}},
	})
	if a := extraListed(t, d.f, d.f.lab1Reader, "lab1", "PatientPosition"); a == nil || a.GetState() != search.ExtraRemoving || a.GetReady() {
		t.Fatalf("ListSearchAttributes lists %v, want PatientPosition removing", a)
	}
	if o := call(d.f.as(d.f.lab1Reader).search.Search, &v1.SearchRequest{Tenant: "lab1", Query: `PatientPosition = "HFS"`}); o.code() != connect.CodeInvalidArgument {
		t.Errorf("a search naming an attribute being removed: %v, want invalid", o.err)
	}
	runSearchFill(t, d, jobID)
	if a := extraListed(t, d.f, d.f.lab1Reader, "lab1", "PatientPosition"); a != nil {
		t.Errorf("ListSearchAttributes lists %v once its removal ended", a)
	}

	// The bound, in lab2, which holds no series, so each add is ready at once.
	var names []string
	for _, kw := range []string{"ContrastBolusAgent", "ContrastBolusRoute", "ContrastBolusVolume", "ContrastBolusStartTime", "ContrastBolusStopTime",
		"ContrastBolusTotalDose", "ContrastFlowRate", "ContrastFlowDuration", "ContrastBolusIngredient", "ContrastBolusIngredientConcentration",
		"KVP", "ExposureTime", "XRayTubeCurrent", "Exposure", "FilterType", "GeneratorPower", "FocalSpots", "ConvolutionKernel",
		"PatientPosition", "ReconstructionDiameter", "DistanceSourceToDetector", "DistanceSourceToPatient", "GantryDetectorTilt",
		"TableHeight", "RotationDirection", "SpacingBetweenSlices", "NumberOfAverages", "ImagingFrequency", "ImagedNucleus",
		"EchoNumbers", "NumberOfPhaseEncodingSteps", "EchoTrainLength", "PercentSampling", "PercentPhaseFieldOfView",
		"PixelBandwidth", "DeviceSerialNumber", "SoftwareVersions", "ReceiveCoilName", "TransmitCoilName", "InversionTime"} {
		if _, err := search.CheckExtra(kw); err == nil {
			names = append(names, kw)
		}
	}
	if len(names) < search.MaxExtras+1 {
		t.Fatalf("only %d of the keywords may be extra attributes, want %d", len(names), search.MaxExtras+1)
	}
	for _, kw := range names[:search.MaxExtras] {
		mustCall[*v1.AddSearchAttributeResponse](t, "AddSearchAttribute "+kw, addExtraReq("lab2", kw)(d.f.as(d.f.lab2Admin)))
	}
	over := names[search.MaxExtras]
	d.f.run(t, []tcase{
		{name: "the 33rd", as: d.f.lab2Admin, call: addExtraReq("lab2", over), code: connect.CodeFailedPrecondition, msg: "32",
			audit: &wantAudit{log: "lab2", outcome: master.OutcomeFailed, object: over}},
	})
	rm := mustCall[*v1.RemoveSearchAttributeResponse](t, "RemoveSearchAttribute", removeExtraReq("lab2", names[0])(d.f.as(d.f.lab2Admin)))
	if rm.GetJob() == nil {
		t.Fatal("a removal answers no job")
	}
	// The removal's place is free once its job ended; lab2's store reads
	// no storage for it.
	r, err := searchfill.New(searchfill.Config{Store: d.f.pipelineOf("lab2"), Now: d.f.now,
		Storages: func(context.Context) (searchfill.Storages, error) { return oneStorage{s: d.a.store}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := r.Run(context.Background(), rm.GetJob().GetId()); err != nil || !res.Ended {
		t.Fatalf("lab2's removal: %+v, %v", res, err)
	}
	mustCall[*v1.AddSearchAttributeResponse](t, "AddSearchAttribute after a removal", addExtraReq("lab2", over)(d.f.as(d.f.lab2Admin)))
}

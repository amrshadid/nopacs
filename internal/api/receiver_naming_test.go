// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/master"
)

// bidsRule is a rule with two extractors and both counters, as a study
// coordinator writes one.
func bidsRule() *v1.NamingRule {
	return &v1.NamingRule{
		Patient: "sub-{subject}",
		Study:   "ses-{@visit:2}",
		Series:  "{task:clean}_run-{@run:2}",
		Extractors: []*v1.NamingExtractor{
			{Attribute: "PatientComments", Pattern: `(?P<subject>[A-Za-z0-9]+)`},
			{Attribute: "SeriesDescription", Pattern: `(?P<task>.+)`},
		},
	}
}

// testTestNaming guards TestNaming: reader on the tenant and up; the
// labels of each sample, counters as their first number; a fault answered
// as a quarantine record names it; a rule that does not parse refused with
// its field; a plain value refused at a receiver that de-identifies;
// hashed references masked for all but an admin; parts only with
// show_values and never to a masked key; and the bound on samples.
func testTestNaming(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	sample := &v1.NamingSample{Values: map[string]string{"PatientComments": "S042", "SeriesDescription": "rest bold",
		"StudyInstanceUID": "1.2.3", "SeriesInstanceUID": "1.2.3.4", "PatientID": "P1"}}
	test := func(n *v1.NamingRule, show bool, samples ...*v1.NamingSample) func(clients) outcome {
		return func(c clients) outcome {
			// The receiver archives as received, so labels from these
			// values are kept readable on purpose; the refusal without
			// the flag is TestNamingPreviewRefusesWhatSavingRefuses's.
			return call(c.receivers.TestNaming, &v1.TestNamingRequest{Tenant: "lab1", Receiver: "scanner1", Naming: n, Samples: samples, ShowValues: show,
				AllowIdentifyingLabels: true})
		}
	}
	result := func(o outcome) *v1.NamingResult { return o.res.(*v1.TestNamingResponse).GetResults()[0] }
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: test(bidsRule(), false, sample), code: connect.CodePermissionDenied},
		{name: "reader", as: f.lab1Reader, call: test(bidsRule(), false, sample),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "scanner1"},
			check: func(t *testing.T, o outcome) {
				r := result(o)
				if r.GetPatientLabel() != "sub-S042" || r.GetStudyLabel() != "ses-01" || r.GetSeriesLabel() != "rest_bold_run-01" || r.GetFault() != "" {
					t.Errorf("labels %v", r)
				}
				if len(r.GetParts()) != 0 {
					t.Errorf("parts answered without show_values: %v", r.GetParts())
				}
			}},
		{name: "parts with show_values", as: f.lab1Reader, call: test(bidsRule(), true, sample), check: func(t *testing.T, o outcome) {
			if p := result(o).GetParts(); p["subject"] != "S042" || p["task"] != "rest bold" {
				t.Errorf("parts %v", p)
			}
		}},
		{name: "no parts to a masked key", as: masked, call: test(bidsRule(), true, sample), check: func(t *testing.T, o outcome) {
			if p := result(o).GetParts(); len(p) != 0 {
				t.Errorf("a masked key was answered parts %v", p)
			}
		}},
		{name: "a fault", as: f.lab1Reader, call: test(bidsRule(), false, &v1.NamingSample{Values: map[string]string{"SeriesDescription": "x"}}),
			check: func(t *testing.T, o outcome) {
				r := result(o)
				if r.GetFaultLabel() != "patient" || r.GetFaultAttribute() != "PatientComments" || r.GetFault() != "missing" || r.GetPatientLabel() != "" {
					t.Errorf("fault %v", r)
				}
			}},
		{name: "hashes masked for a reader", as: f.lab1Reader, call: test(nil, false, sample), check: func(t *testing.T, o outcome) {
			r := result(o)
			if !strings.Contains(r.GetPatientLabel(), "<hash>") || !strings.Contains(r.GetSeriesLabel(), "<hash>") {
				t.Errorf("the default rule's labels for a reader: %v", r)
			}
		}},
		{name: "hashes for an admin", as: f.lab1Admin, call: test(nil, false, sample), check: func(t *testing.T, o outcome) {
			r := result(o)
			if strings.Contains(r.GetPatientLabel(), "<") || len(r.GetSeriesLabel()) < naming.HashLength {
				t.Errorf("the default rule's labels for an admin: %v", r)
			}
		}},
		{name: "a preset", as: f.lab1Reader, call: test(&v1.NamingRule{Preset: naming.PresetBIDS}, false, sample), check: func(t *testing.T, o outcome) {
			if r := result(o); r.GetStudyLabel() != "ses-01" || !strings.HasSuffix(r.GetSeriesLabel(), "_run-01") {
				t.Errorf("the bids preset: %v", r)
			}
		}},
		{name: "a rule that does not parse", as: f.lab1Reader, call: test(&v1.NamingRule{Patient: "{nope}", Study: "s", Series: "x"}, false, sample),
			code: connect.CodeInvalidArgument, msg: "naming"},
		{name: "no sample", as: f.lab1Reader, call: test(bidsRule(), false), code: connect.CodeInvalidArgument, msg: "samples"},
		{name: "too many samples", as: f.lab1Reader, call: test(bidsRule(), false, make21(sample)...), code: connect.CodeInvalidArgument, msg: "samples"},
		{name: "a key that is no attribute", as: f.lab1Reader, call: test(bidsRule(), false, &v1.NamingSample{Values: map[string]string{"NoSuchKeyword": "x"}}),
			code: connect.CodeInvalidArgument, msg: "NoSuchKeyword"},
		{name: "not there", as: f.lab1Reader, call: func(c clients) outcome {
			return call(c.receivers.TestNaming, &v1.TestNamingRequest{Tenant: "lab1", Receiver: "none", Samples: []*v1.NamingSample{sample}})
		}, code: connect.CodeNotFound},
	})
}

// make21 returns 21 copies of s, one more than a test of a rule takes.
func make21(s *v1.NamingSample) []*v1.NamingSample {
	out := make([]*v1.NamingSample, 21)
	for i := range out {
		out[i] = s
	}
	return out
}

// testListNamingPresets guards ListNamingPresets: reader on the tenant and
// up, and every preset the server knows with its rule written out.
func testListNamingPresets(t *testing.T) {
	f := newPlaceFixture(t)
	list := func(c clients) outcome {
		return call(c.receivers.ListNamingPresets, &v1.ListNamingPresetsRequest{Tenant: "lab1"})
	}
	f.run(t, []tcase{
		{name: "no grant", as: f.noGrant, call: list, code: connect.CodePermissionDenied},
		{name: "reader", as: f.lab1Reader, call: list, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone}, check: func(t *testing.T, o outcome) {
			got := o.res.(*v1.ListNamingPresetsResponse).GetPresets()
			if len(got) != len(naming.Presets()) {
				t.Fatalf("%d presets, want %d", len(got), len(naming.Presets()))
			}
			for i, p := range naming.Presets() {
				if got[i].GetName() != p.Name || got[i].GetDescription() == "" || got[i].GetRule().GetSeries() != p.Spec.Series {
					t.Errorf("preset %d: %v", i, got[i])
				}
			}
		}},
	})
}

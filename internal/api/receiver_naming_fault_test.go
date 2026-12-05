// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"errors"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api/codes"
)

// TestNamingFaultDetail guards the NamingFault error detail: every refusal
// of a naming rule as written (a template, an extractor, a default, on a
// receiver's add, its validate-only check and TestNaming) carries the field,
// the byte offset, the fault and the fix as fields, so a client places the
// refusal without reading the message; a refusal that is not about a rule
// carries none; and the detail never holds a value the request carried.
func TestNamingFaultDetail(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	rule := func(patient, study, series string, ex ...*v1.NamingExtractor) *v1.NamingRule {
		return &v1.NamingRule{Patient: patient, Study: study, Series: series, Extractors: ex}
	}
	add := func(n *v1.NamingRule, validateOnly bool) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.CreateReceiver, &v1.CreateReceiverRequest{Tenant: "lab1", ValidateOnly: validateOnly,
				Receiver: receiverWith(func(r *v1.Receiver) { r.Naming = n })})
		}
	}
	test := func(n *v1.NamingRule) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.TestNaming, &v1.TestNamingRequest{Tenant: "lab1", Receiver: "scanner1", Naming: n,
				Samples: []*v1.NamingSample{{Values: map[string]string{"PatientID": "SECRET-ID-1"}}}})
		}
	}
	detail := func(t *testing.T, o outcome) *v1.NamingFault {
		t.Helper()
		var ce *connect.Error
		if !errors.As(o.err, &ce) {
			t.Fatalf("no API error: %v", o.err)
		}
		nf, ok := codes.NamingFaultOfError(ce)
		if !ok {
			t.Fatalf("no NamingFault detail on %q", ce.Message())
		}
		if strings.Contains(nf.String(), "SECRET-ID-1") {
			t.Errorf("the detail holds a value of the request: %v", nf)
		}
		return nf
	}
	want := func(field string, index int32, offset int32, hasOffset bool, in string) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			nf := detail(t, o)
			if nf.GetField() != field || nf.GetIndex() != index || nf.Offset != nil != hasOffset || (hasOffset && nf.GetOffset() != offset) || !strings.Contains(nf.GetFault()+" "+nf.GetFix(), in) {
				t.Errorf("detail %v, want field %q index %d offset %d (%v) with %q", nf, field, index, offset, hasOffset, in)
			}
		}
	}
	ok := "ser-{#SeriesInstanceUID}"
	f.run(t, []tcase{
		{name: "a bad template on add", as: f.lab1Admin, call: add(rule("pat-{#PatientID}", "x{nope}", ok), false),
			code: connect.CodeInvalidArgument, check: want("study", 0, 1, true, "nope")},
		{name: "a bad template on a validate-only add", as: f.lab1Admin, call: add(rule("pat-{#PatientID}", "x{nope}", ok), true),
			code: connect.CodeInvalidArgument, check: want("study", 0, 1, true, "nope")},
		{name: "a bad template in TestNaming", as: f.lab1Reader, call: test(rule("{nope}", "s", "x")),
			code: connect.CodeInvalidArgument, check: want("patient", 0, 0, true, "nope")},
		{name: "a bad extractor", as: f.lab1Admin, call: add(rule("pat-{#PatientID}", "stu-{#StudyInstanceUID}", ok,
			&v1.NamingExtractor{Attribute: "PatientComments", Pattern: `(?P<unused>.+)`}), false),
			code: connect.CodeInvalidArgument, check: want("extractor", 1, 0, false, "unused")},
		{name: "a bad default", as: f.lab1Admin, call: add(rule("pat-{#PatientID}", "stu-{StudyDate|a b}", ok), false),
			code: connect.CodeInvalidArgument, check: func(t *testing.T, o outcome) {
				nf := detail(t, o)
				if nf.GetField() != "study" || nf.Offset == nil || !strings.Contains(nf.GetFault(), "default") {
					t.Errorf("detail %v", nf)
				}
			}},
		{name: "a refusal that is not about a rule", as: f.lab1Admin, call: add(nil, false), code: connect.CodeAlreadyExists,
			check: func(t *testing.T, o outcome) {
				var ce *connect.Error
				if !errors.As(o.err, &ce) {
					t.Fatalf("no API error: %v", o.err)
				}
				if _, has := codes.NamingFaultOfError(ce); has {
					t.Errorf("a NamingFault came with %q", ce.Message())
				}
			}},
	})
}

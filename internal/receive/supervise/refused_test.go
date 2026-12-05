// SPDX-License-Identifier: Apache-2.0

package supervise_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRefusedLatelyNamesTheLastCallerNotListed guards what a person reads
// of a receiver to learn who it turns away: nothing before any refusal;
// then the last caller refused for not being listed, the service it was
// refused, how many times that caller was, when last, and the receiver's
// total; another caller, or the same refused another service (a viewer
// whose Query/Retrieve rule does not reach its address), starts its own
// count; a failure reported for any reason, a caller not listed among
// them, changes nothing of it: the listener names the service itself.
func TestRefusedLatelyNamesTheLastCallerNotListed(t *testing.T) {
	r := newRig(t)
	r.add("ct", 11112, true)
	r.start()
	r.waitFor("ct up", r.isUp("ct"))
	if _, ok := r.sup.RefusedLately("lab", "ct"); ok {
		t.Fatal("a receiver that refused no one answers a caller refused")
	}
	spec := r.running("ct")[0].spec
	refused, report := spec.Refused, spec.Report
	stranger := tenant.GroupCaller{CallingAETitle: "STRANGER", CalledAETitle: "ARCHIVE", Address: "192.0.2.7"}
	for range 3 {
		refused(tenant.RefusedStorage, stranger)
	}
	got, ok := r.sup.RefusedLately("lab", "ct")
	if !ok || got.CallingAETitle != "STRANGER" || got.Address != "192.0.2.7" || got.Service != tenant.RefusedStorage || got.Count != 3 || got.Total != 3 ||
		!got.Last.Equal(t0) {
		t.Fatalf("refused lately %+v (%v), want STRANGER from 192.0.2.7 refused storage, 3 times of 3, last at %v", got, ok, t0)
	}
	r.clock.advance(time.Second)
	report(tenant.FailureCalledAETitleNotRecognized, tenant.GroupCaller{CallingAETitle: "SCANNER", CalledAETitle: "OTHER", Address: "192.0.2.9"})
	report(tenant.FailureCallerNotAllowed, tenant.GroupCaller{CallingAETitle: "OTHER", Address: "192.0.2.10"})
	refused(tenant.RefusedQueryRetrieve, tenant.GroupCaller{CallingAETitle: "MR1", Address: "192.0.2.8"})
	got, _ = r.sup.RefusedLately("lab", "ct")
	if got.CallingAETitle != "MR1" || got.Address != "192.0.2.8" || got.Service != tenant.RefusedQueryRetrieve || got.Count != 1 || got.Total != 4 ||
		!got.Last.Equal(t0.Add(time.Second)) {
		t.Fatalf("refused lately %+v, want MR1 from 192.0.2.8 refused query_retrieve once, 4 in all", got)
	}
	refused(tenant.RefusedWorklist, tenant.GroupCaller{CallingAETitle: "MR1", Address: "192.0.2.8"})
	if got, _ = r.sup.RefusedLately("lab", "ct"); got.Service != tenant.RefusedWorklist || got.Count != 1 || got.Total != 5 {
		t.Fatalf("refused lately %+v, want MR1 refused worklist once, 5 in all", got)
	}
	if _, ok := r.sup.RefusedLately("lab", "other"); ok {
		t.Fatal("a receiver that refused no one answers another's caller")
	}
}

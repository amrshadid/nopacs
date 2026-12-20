// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"
)

// TestVerifyOpensFromTheBarWithAStoragePicker guards the sample's way in from
// the / bar, which names no storage: the form offers the tenant's storages to
// pick, refuses to send before one is picked, shows the command it equals as
// the fields change, and lists the sample of the storage picked.
func TestVerifyOpensFromTheBarWithAStoragePicker(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, replicaSetup)
		r.key("enter", "enter", "/")
		r.typeText("verify")
		r.key("enter")
		r.expect("Sample a storage of t000", "nopacs replica verify t000 STORAGE --count 200")
		samples := r.calls("VerifySample")
		r.submit()
		r.expect("pick the storage to sample")
		if r.calls("VerifySample") != samples {
			t.Fatalf("a sample was asked for with no storage picked")
		}
		r.focus("Storage")
		r.key("enter")
		r.expect("main", "copy", "spare")
		r.typeText("copy")
		r.key("enter")
		r.put("Seed", "7")
		r.expect("nopacs replica verify t000 copy --count 200 --seed 7")
		r.submit()
		r.expect("Sample of copy")
		if r.calls("VerifySample") != samples+1 {
			t.Fatalf("the sample was not asked for once")
		}
	})
}

// TestScrubAndRebuildFinishOnTheJobAndShowTheirCommand guards how a queued job
// ends: each form shows the command it equals, and the job's own screen opens
// with what it does and what to do next, never a bare "queued".
func TestScrubAndRebuildFinishOnTheJobAndShowTheirCommand(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, replicaSetup)
		r.key("enter", "enter", "f", "s")
		r.expect("nopacs job scrub t000")
		r.key("enter", "enter", "enter")
		r.expect("Job job_1", "Scrubs", "Next", "mismatch")
		r.key("esc")
		r.expect("Scrub findings of t000")
		r.key("b")
		r.expect("nopacs job rebuild t000 --mode compare")
		r.pick("Mode", "replace")
		r.expect("--mode replace --yes")
		r.pick("Mode", "compare")
		r.submit()
		r.expect("Job job_2", "compare", "Next", "tallies")
	})
}

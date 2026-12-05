// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestLocalOperatorMakesWithoutAKey guards how a record says who made it when
// the request came over the local socket and carried no key: the local
// operator, never a dash that reads as nobody.
func TestLocalOperatorMakesWithoutAKey(t *testing.T) {
	r := newArchiveRig(t)
	r.fake.AddHold("lab1", &v1.Hold{Id: "hold_a", Target: &v1.HoldTarget{WholeTenant: true}, Reason: "audit",
		State: v1.HoldState_HOLD_STATE_ACTIVE, PlaceTime: timestamppb.New(fixedNow)})
	if got := field(mustOut(r, "hold", "show", "lab1", "hold_a"), "Placed by"); got != "local operator" {
		t.Errorf("Placed by is %q, want the local operator", got)
	}
}

// TestDisabledHealthReadsOnce guards the health of a disabled receiver and
// sender: "down (disabled)", the reason once and not again as a sentence.
func TestDisabledHealthReadsOnce(t *testing.T) {
	r := newArchiveRig(t)
	r.must("receiver", "create", "lab1", "off", "--storage", "main", "--port", "11120", "--aet", "OFF", "--allow-aet", "A")
	if got := field(mustOut(r, "receiver", "show", "lab1", "off"), "Health"); got != "down (disabled)" {
		t.Errorf("a disabled receiver's health is %q", got)
	}
	r.must("sender", "create", "lab1", "off", "--type", "dimse", "--host", "pacs.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	if got := field(mustOut(r, "sender", "show", "lab1", "off"), "Health"); got != "down (disabled)" {
		t.Errorf("a disabled sender's health is %q", got)
	}
}

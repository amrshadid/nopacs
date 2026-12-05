// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestWorklistEventLineSaysExpired guards that an MPPS removed at its keep
// time before its study was complete is described, not left as an empty line
// as an event of another type is.
func TestWorklistEventLineSaysExpired(t *testing.T) {
	e := &v1.Event{Payload: &v1.Event_MppsExpired{MppsExpired: &v1.MppsChanged{Receiver: "rx", Mpps: "2.25.7"}}}
	got := WorklistEventLine(e)
	if !strings.Contains(got, "MPPS 2.25.7 expired") || !strings.Contains(got, "receiver rx") {
		t.Fatalf("the line is %q", got)
	}
}

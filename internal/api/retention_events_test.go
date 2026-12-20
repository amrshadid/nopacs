// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestHoldAndClockEventMessages guards that the events of a hold and of
// retention's clock reach a reader with every field the contract names, the
// state as the contract's own value.
func TestHoldAndClockEventMessages(t *testing.T) {
	t.Parallel()
	h := eventMessage("lab1", tenant.Event{Cursor: "a", Type: tenant.EventHoldChanged, Payload: &tenant.HoldChanged{Hold: "h1",
		State: tenant.HoldReleased, PatientLabel: "p", StudyLabel: "s", SeriesLabel: "r", FoundOnStorage: true}})
	if g := h.GetHoldChanged(); h.GetType() != v1.EventType_EVENT_TYPE_HOLD_CHANGED || g.GetHold() != "h1" ||
		g.GetState() != v1.HoldState_HOLD_STATE_RELEASED || g.GetPatientLabel() != "p" || g.GetStudyLabel() != "s" ||
		g.GetSeriesLabel() != "r" || g.GetWholeTenant() || !g.GetFoundOnStorage() {
		t.Errorf("a hold's event is %v", h)
	}
	last := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	c := eventMessage("lab1", tenant.Event{Cursor: "b", Type: tenant.EventRetentionClock, Payload: &tenant.RetentionClockChanged{Paused: true,
		StepMicros: time.Hour.Microseconds(), Trusted: last}})
	if g := c.GetRetentionClock(); c.GetType() != v1.EventType_EVENT_TYPE_RETENTION_CLOCK || !g.GetPaused() ||
		g.GetClockStep().AsDuration() != time.Hour || !g.GetLastPassTime().AsTime().Equal(last) {
		t.Errorf("a pause's event is %v", c)
	}
	r := eventMessage("lab1", tenant.Event{Cursor: "c", Type: tenant.EventRetentionClock, Payload: &tenant.RetentionClockChanged{}})
	if g := r.GetRetentionClock(); g == nil || g.GetPaused() || g.ClockStep != nil || g.LastPassTime != nil {
		t.Errorf("a resume's event is %v", r)
	}
}
